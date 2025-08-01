package webhook

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"

	"github.com/sirupsen/logrus"
	admissionv1 "k8s.io/api/admission/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/serializer"
)

const (
	// VDUSEDeviceLabel is the label added to pods that use VDUSE devices
	VDUSEDeviceLabel = "vduse.com/uses-devices"
	// VDUSEDeviceLabelValue is the value for the VDUSE device label
	VDUSEDeviceLabelValue = "true"
	// ResourceDomain is the domain for VDUSE resources
	ResourceDomain = "vduse.com"
	// JSONPatchType is the type for JSON patch operations
	JSONPatchType = "application/json-patch+json"
	// MaxRequestBodySize limits the size of admission request bodies to prevent memory exhaustion
	MaxRequestBodySize = 1024 * 1024 // 1MB should be sufficient for admission requests
)

// VDUSELabeler handles mutating admission requests to label VDUSE-using pods
type VDUSELabeler struct {
	server *http.Server
	logger *logrus.Logger
	scheme *runtime.Scheme
	codecs serializer.CodecFactory
	mu     sync.Mutex
}

// JSONPatch represents a JSON patch operation
type JSONPatch struct {
	Op    string      `json:"op"`
	Path  string      `json:"path"`
	Value interface{} `json:"value,omitempty"`
}

// NewVDUSELabeler creates a new VDUSE labeling admission controller
func NewVDUSELabeler(logger *logrus.Logger) *VDUSELabeler {
	scheme := runtime.NewScheme()
	corev1.AddToScheme(scheme)
	admissionv1.AddToScheme(scheme)
	codecs := serializer.NewCodecFactory(scheme)

	return &VDUSELabeler{
		logger: logger,
		scheme: scheme,
		codecs: codecs,
	}
}

// Start starts the admission webhook server
func (vl *VDUSELabeler) Start(addr string, certFile, keyFile string) error {
	vl.mu.Lock()
	mux := http.NewServeMux()
	mux.HandleFunc("/mutate", vl.handleMutate)
	mux.HandleFunc("/health", vl.handleHealth)

	vl.server = &http.Server{
		Addr:    addr,
		Handler: mux,
	}
	vl.mu.Unlock()

	vl.logger.Infof("Starting VDUSE labeling webhook server on %s", addr)

	if certFile != "" && keyFile != "" {
		return vl.server.ListenAndServeTLS(certFile, keyFile)
	}
	return vl.server.ListenAndServe()
}

// Stop stops the admission webhook server
func (vl *VDUSELabeler) Stop(ctx context.Context) error {
	vl.mu.Lock()
	defer vl.mu.Unlock()
	if vl.server != nil {
		return vl.server.Shutdown(ctx)
	}
	return nil
}

// handleHealth handles health check requests
func (vl *VDUSELabeler) handleHealth(w http.ResponseWriter, r *http.Request) {
	w.WriteHeader(http.StatusOK)
	w.Write([]byte("OK"))
}

// handleMutate handles mutating admission requests
func (vl *VDUSELabeler) handleMutate(w http.ResponseWriter, r *http.Request) {
	vl.logger.Debug("Received admission request")

	// Read the request body
	body, err := readRequestBody(r)
	if err != nil {
		vl.logger.WithError(err).Error("Failed to read request body")
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	// Decode the admission request
	admissionReview := &admissionv1.AdmissionReview{}
	if _, _, err := vl.codecs.UniversalDeserializer().Decode(body, nil, admissionReview); err != nil {
		vl.logger.WithError(err).Error("Failed to decode admission review")
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	// Process the admission request
	response := vl.processAdmissionRequest(admissionReview.Request)

	// Create the admission response
	admissionResponse := &admissionv1.AdmissionReview{
		TypeMeta: metav1.TypeMeta{
			APIVersion: "admission.k8s.io/v1",
			Kind:       "AdmissionReview",
		},
		Response: response,
	}

	// Encode and send the response
	respBytes, err := json.Marshal(admissionResponse)
	if err != nil {
		vl.logger.WithError(err).Error("Failed to marshal admission response")
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	if _, err := w.Write(respBytes); err != nil {
		vl.logger.WithError(err).Error("Failed to write admission response")
	}
}

// processAdmissionRequest processes an admission request and returns the response
func (vl *VDUSELabeler) processAdmissionRequest(req *admissionv1.AdmissionRequest) *admissionv1.AdmissionResponse {
	// Create default response (allow with no changes)
	response := &admissionv1.AdmissionResponse{
		UID:     req.UID,
		Allowed: true,
	}

	// Only process Pod resources
	if req.Kind.Group != "" || req.Kind.Version != "v1" || req.Kind.Kind != "Pod" {
		vl.logger.Debugf("Skipping non-Pod resource: %s/%s/%s", req.Kind.Group, req.Kind.Version, req.Kind.Kind)
		return response
	}

	// Decode the pod from the request
	pod := &corev1.Pod{}
	if err := json.Unmarshal(req.Object.Raw, pod); err != nil {
		vl.logger.WithError(err).Error("Failed to unmarshal pod from admission request")
		return response
	}

	logFields := logrus.Fields{
		"pod_name":      pod.Name,
		"pod_namespace": pod.Namespace,
		"operation":     req.Operation,
	}

	vl.logger.WithFields(logFields).Debug("Processing pod admission request")

	// Check if the pod requests VDUSE resources
	if !vl.podRequestsVDUSEResources(pod) {
		vl.logger.WithFields(logFields).Debug("Pod does not request VDUSE resources, no labeling needed")
		return response
	}

	// Check if the pod already has the VDUSE label
	if vl.podHasVDUSELabel(pod) {
		vl.logger.WithFields(logFields).Debug("Pod already has VDUSE label, no changes needed")
		return response
	}

	// Generate JSON patch to add the VDUSE label
	patches, err := vl.generateLabelPatches(pod)
	if err != nil {
		vl.logger.WithFields(logFields).WithError(err).Error("Failed to generate label patches")
		return response
	}

	if len(patches) > 0 {
		patchBytes, err := json.Marshal(patches)
		if err != nil {
			vl.logger.WithFields(logFields).WithError(err).Error("Failed to marshal patches")
			return response
		}

		response.Patch = patchBytes
		patchType := admissionv1.PatchTypeJSONPatch
		response.PatchType = &patchType

		vl.logger.WithFields(logFields).Infof("Added VDUSE device label to pod requesting VDUSE resources")
	}

	return response
}

// podRequestsVDUSEResources checks if a pod requests any VDUSE resources
func (vl *VDUSELabeler) podRequestsVDUSEResources(pod *corev1.Pod) bool {
	for _, container := range pod.Spec.Containers {
		if vl.resourceListHasVDUSE(container.Resources.Requests) ||
			vl.resourceListHasVDUSE(container.Resources.Limits) {
			return true
		}
	}

	for _, container := range pod.Spec.InitContainers {
		if vl.resourceListHasVDUSE(container.Resources.Requests) ||
			vl.resourceListHasVDUSE(container.Resources.Limits) {
			return true
		}
	}

	return false
}

// resourceListHasVDUSE checks if a resource list contains any VDUSE resources
func (vl *VDUSELabeler) resourceListHasVDUSE(resources corev1.ResourceList) bool {
	for resourceName := range resources {
		resourceStr := string(resourceName)
		if strings.HasPrefix(resourceStr, ResourceDomain+"/") {
			vl.logger.Debugf("Found VDUSE resource: %s", resourceStr)
			return true
		}
	}
	return false
}

// podHasVDUSELabel checks if a pod already has the VDUSE device label
func (vl *VDUSELabeler) podHasVDUSELabel(pod *corev1.Pod) bool {
	if pod.Labels == nil {
		return false
	}
	value, exists := pod.Labels[VDUSEDeviceLabel]
	return exists && value == VDUSEDeviceLabelValue
}

// generateLabelPatches generates JSON patches to add the VDUSE label to a pod
func (vl *VDUSELabeler) generateLabelPatches(pod *corev1.Pod) ([]JSONPatch, error) {
	var patches []JSONPatch

	if pod.Labels == nil {
		// Pod has no labels, add the entire labels map
		patches = append(patches, JSONPatch{
			Op:   "add",
			Path: "/metadata/labels",
			Value: map[string]string{
				VDUSEDeviceLabel: VDUSEDeviceLabelValue,
			},
		})
	} else {
		// Pod has labels, add just our label
		patches = append(patches, JSONPatch{
			Op:    "add",
			Path:  fmt.Sprintf("/metadata/labels/%s", escapePatchKey(VDUSEDeviceLabel)),
			Value: VDUSEDeviceLabelValue,
		})
	}

	return patches, nil
}

// escapePatchKey escapes special characters in JSON patch keys
func escapePatchKey(key string) string {
	// Replace special characters according to RFC 6901 (JSON Pointer)
	// Must escape ~ first, then /
	key = strings.ReplaceAll(key, "~", "~0")
	key = strings.ReplaceAll(key, "/", "~1")
	return key
}

// readRequestBody reads and validates the HTTP request body
func readRequestBody(r *http.Request) ([]byte, error) {
	if r.Method != http.MethodPost {
		return nil, fmt.Errorf("expected POST method, got %s", r.Method)
	}

	if contentType := r.Header.Get("Content-Type"); contentType != "application/json" {
		return nil, fmt.Errorf("expected application/json content type, got %s", contentType)
	}

	// Check Content-Length header if present to reject oversized requests early
	if r.ContentLength > MaxRequestBodySize {
		return nil, fmt.Errorf("request body too large: %d bytes (max: %d)", r.ContentLength, MaxRequestBodySize)
	}

	// Use LimitReader to prevent memory exhaustion even if Content-Length is not set
	limitedReader := io.LimitReader(r.Body, MaxRequestBodySize+1) // +1 to detect oversized requests

	body, err := io.ReadAll(limitedReader)
	if err != nil {
		return nil, fmt.Errorf("failed to read request body: %v", err)
	}

	// Check if the body was truncated (indicating it exceeded our limit)
	if len(body) > MaxRequestBodySize {
		return nil, fmt.Errorf("request body too large: exceeds %d bytes", MaxRequestBodySize)
	}

	// Validate that we got some content
	if len(body) == 0 {
		return nil, fmt.Errorf("request body is empty")
	}

	// Additional validation: ensure it's valid JSON structure
	var jsonCheck interface{}
	if err := json.Unmarshal(body, &jsonCheck); err != nil {
		return nil, fmt.Errorf("request body is not valid JSON: %v", err)
	}

	return body, nil
}
