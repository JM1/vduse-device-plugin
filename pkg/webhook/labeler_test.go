package webhook

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/sirupsen/logrus"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	admissionv1 "k8s.io/api/admission/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
)

// Test helper functions
func createTestLogger() *logrus.Logger {
	logger := logrus.New()
	logger.SetLevel(logrus.FatalLevel) // Suppress logs during tests
	return logger
}

func createTestPod(name, namespace string, hasVDUSEResources bool) *corev1.Pod {
	pod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name:      name,
			Namespace: namespace,
			UID:       types.UID("test-uid-" + name),
		},
		Spec: corev1.PodSpec{
			Containers: []corev1.Container{
				{
					Name:  "test-container",
					Image: "test-image",
				},
			},
		},
	}

	if hasVDUSEResources {
		pod.Spec.Containers[0].Resources = corev1.ResourceRequirements{
			Limits: corev1.ResourceList{
				corev1.ResourceName(ResourceDomain + "/bridge-br0"): resource.MustParse("1"),
			},
			Requests: corev1.ResourceList{
				corev1.ResourceName(ResourceDomain + "/bridge-br0"): resource.MustParse("1"),
			},
		}
	}

	return pod
}

func createTestPodWithLabels(name, namespace string, labels map[string]string, hasVDUSEResources bool) *corev1.Pod {
	pod := createTestPod(name, namespace, hasVDUSEResources)
	pod.Labels = labels
	return pod
}

func createTestAdmissionRequest(operation admissionv1.Operation, pod *corev1.Pod) *admissionv1.AdmissionRequest {
	podBytes, _ := json.Marshal(pod)

	return &admissionv1.AdmissionRequest{
		UID: types.UID("test-admission-uid"),
		Kind: metav1.GroupVersionKind{
			Group:   "",
			Version: "v1",
			Kind:    "Pod",
		},
		Operation: operation,
		Object: runtime.RawExtension{
			Raw: podBytes,
		},
	}
}

func createTestAdmissionReview(req *admissionv1.AdmissionRequest) *admissionv1.AdmissionReview {
	return &admissionv1.AdmissionReview{
		TypeMeta: metav1.TypeMeta{
			APIVersion: "admission.k8s.io/v1",
			Kind:       "AdmissionReview",
		},
		Request: req,
	}
}

func TestNewVDUSELabeler(t *testing.T) {
	logger := createTestLogger()
	labeler := NewVDUSELabeler(logger)

	assert.NotNil(t, labeler)
	assert.Equal(t, logger, labeler.logger)
	assert.NotNil(t, labeler.scheme)
	assert.NotNil(t, labeler.codecs)
}

func TestVDUSELabeler_Start(t *testing.T) {
	logger := createTestLogger()
	labeler := NewVDUSELabeler(logger)

	// Start server in background
	addr := ":0" // Use random available port
	done := make(chan error, 1)
	started := make(chan struct{}) // Signal when server has started

	go func() {
		// Add a small delay to ensure server field is set before we signal started
		err := labeler.Start(addr, "", "")
		if err != nil {
			// If Start failed immediately, signal that we're done
			close(started)
		}
		done <- err
	}()

	// Wait a bit longer for server to actually start and set the server field
	time.Sleep(200 * time.Millisecond)

	// Stop the server
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	err := labeler.Stop(ctx)
	assert.NoError(t, err)

	// Wait for start to complete/error
	select {
	case err := <-done:
		// Start should have failed with "bind: address already in use" or similar
		// since we're using port 0 (random port) and stopping immediately
		assert.Error(t, err)
	case <-time.After(1 * time.Second):
		t.Fatal("Start did not complete within timeout")
	}
}

func TestVDUSELabeler_HandleHealth(t *testing.T) {
	logger := createTestLogger()
	labeler := NewVDUSELabeler(logger)

	req := httptest.NewRequest(http.MethodGet, "/health", nil)
	w := httptest.NewRecorder()

	labeler.handleHealth(w, req)

	assert.Equal(t, http.StatusOK, w.Code)
	assert.Equal(t, "OK", w.Body.String())
}

func TestVDUSELabeler_HandleMutate_ValidRequest(t *testing.T) {
	logger := createTestLogger()
	labeler := NewVDUSELabeler(logger)

	// Create test pod with VDUSE resources
	pod := createTestPod("test-pod", "default", true)
	admissionReq := createTestAdmissionRequest(admissionv1.Create, pod)
	admissionReview := createTestAdmissionReview(admissionReq)

	reqBody, err := json.Marshal(admissionReview)
	require.NoError(t, err)

	req := httptest.NewRequest(http.MethodPost, "/mutate", bytes.NewReader(reqBody))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()

	labeler.handleMutate(w, req)

	assert.Equal(t, http.StatusOK, w.Code)
	assert.Equal(t, "application/json", w.Header().Get("Content-Type"))

	// Parse response
	var response admissionv1.AdmissionReview
	err = json.Unmarshal(w.Body.Bytes(), &response)
	require.NoError(t, err)

	assert.NotNil(t, response.Response)
	assert.True(t, response.Response.Allowed)
	assert.Equal(t, admissionReq.UID, response.Response.UID)
	assert.NotNil(t, response.Response.Patch)
	assert.NotNil(t, response.Response.PatchType)
}

func TestVDUSELabeler_HandleMutate_InvalidMethod(t *testing.T) {
	logger := createTestLogger()
	labeler := NewVDUSELabeler(logger)

	req := httptest.NewRequest(http.MethodGet, "/mutate", nil)
	w := httptest.NewRecorder()

	labeler.handleMutate(w, req)

	assert.Equal(t, http.StatusBadRequest, w.Code)
	assert.Contains(t, w.Body.String(), "expected POST method")
}

func TestVDUSELabeler_HandleMutate_InvalidContentType(t *testing.T) {
	logger := createTestLogger()
	labeler := NewVDUSELabeler(logger)

	req := httptest.NewRequest(http.MethodPost, "/mutate", strings.NewReader("{}"))
	req.Header.Set("Content-Type", "text/plain")
	w := httptest.NewRecorder()

	labeler.handleMutate(w, req)

	assert.Equal(t, http.StatusBadRequest, w.Code)
	assert.Contains(t, w.Body.String(), "expected application/json content type")
}

func TestVDUSELabeler_HandleMutate_InvalidJSON(t *testing.T) {
	logger := createTestLogger()
	labeler := NewVDUSELabeler(logger)

	req := httptest.NewRequest(http.MethodPost, "/mutate", strings.NewReader("invalid json"))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()

	labeler.handleMutate(w, req)

	assert.Equal(t, http.StatusBadRequest, w.Code)
}

func TestProcessAdmissionRequest_NonPodResource(t *testing.T) {
	logger := createTestLogger()
	labeler := NewVDUSELabeler(logger)

	admissionReq := &admissionv1.AdmissionRequest{
		UID: types.UID("test-uid"),
		Kind: metav1.GroupVersionKind{
			Group:   "",
			Version: "v1",
			Kind:    "Service", // Not a Pod
		},
		Operation: admissionv1.Create,
	}

	response := labeler.processAdmissionRequest(admissionReq)

	assert.NotNil(t, response)
	assert.True(t, response.Allowed)
	assert.Equal(t, admissionReq.UID, response.UID)
	assert.Nil(t, response.Patch)
}

func TestProcessAdmissionRequest_PodWithoutVDUSEResources(t *testing.T) {
	logger := createTestLogger()
	labeler := NewVDUSELabeler(logger)

	pod := createTestPod("test-pod", "default", false) // No VDUSE resources
	admissionReq := createTestAdmissionRequest(admissionv1.Create, pod)

	response := labeler.processAdmissionRequest(admissionReq)

	assert.NotNil(t, response)
	assert.True(t, response.Allowed)
	assert.Equal(t, admissionReq.UID, response.UID)
	assert.Nil(t, response.Patch)
}

func TestProcessAdmissionRequest_PodWithVDUSEResources(t *testing.T) {
	logger := createTestLogger()
	labeler := NewVDUSELabeler(logger)

	pod := createTestPod("test-pod", "default", true) // Has VDUSE resources
	admissionReq := createTestAdmissionRequest(admissionv1.Create, pod)

	response := labeler.processAdmissionRequest(admissionReq)

	assert.NotNil(t, response)
	assert.True(t, response.Allowed)
	assert.Equal(t, admissionReq.UID, response.UID)
	assert.NotNil(t, response.Patch)
	assert.NotNil(t, response.PatchType)
	assert.Equal(t, admissionv1.PatchTypeJSONPatch, *response.PatchType)

	// Parse and verify patch
	var patches []JSONPatch
	err := json.Unmarshal(response.Patch, &patches)
	require.NoError(t, err)
	assert.Len(t, patches, 1)
	assert.Equal(t, "add", patches[0].Op)
	assert.Equal(t, "/metadata/labels", patches[0].Path)
}

func TestProcessAdmissionRequest_PodAlreadyLabeled(t *testing.T) {
	logger := createTestLogger()
	labeler := NewVDUSELabeler(logger)

	// Pod with VDUSE resources and already labeled
	labels := map[string]string{
		VDUSEDeviceLabel: VDUSEDeviceLabelValue,
	}
	pod := createTestPodWithLabels("test-pod", "default", labels, true)
	admissionReq := createTestAdmissionRequest(admissionv1.Create, pod)

	response := labeler.processAdmissionRequest(admissionReq)

	assert.NotNil(t, response)
	assert.True(t, response.Allowed)
	assert.Equal(t, admissionReq.UID, response.UID)
	assert.Nil(t, response.Patch) // No patch needed
}

func TestPodRequestsVDUSEResources(t *testing.T) {
	logger := createTestLogger()
	labeler := NewVDUSELabeler(logger)

	tests := []struct {
		name     string
		pod      *corev1.Pod
		expected bool
	}{
		{
			name:     "pod with VDUSE resources in limits",
			pod:      createTestPod("test-pod", "default", true),
			expected: true,
		},
		{
			name:     "pod without VDUSE resources",
			pod:      createTestPod("test-pod", "default", false),
			expected: false,
		},
		{
			name: "pod with VDUSE resources in requests only",
			pod: &corev1.Pod{
				Spec: corev1.PodSpec{
					Containers: []corev1.Container{
						{
							Resources: corev1.ResourceRequirements{
								Requests: corev1.ResourceList{
									corev1.ResourceName(ResourceDomain + "/bridge-br0"): resource.MustParse("1"),
								},
							},
						},
					},
				},
			},
			expected: true,
		},
		{
			name: "pod with VDUSE resources in init container",
			pod: &corev1.Pod{
				Spec: corev1.PodSpec{
					InitContainers: []corev1.Container{
						{
							Resources: corev1.ResourceRequirements{
								Limits: corev1.ResourceList{
									corev1.ResourceName(ResourceDomain + "/bridge-br1"): resource.MustParse("1"),
								},
							},
						},
					},
					Containers: []corev1.Container{{Name: "main"}},
				},
			},
			expected: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := labeler.podRequestsVDUSEResources(tt.pod)
			assert.Equal(t, tt.expected, result)
		})
	}
}

func TestResourceListHasVDUSE(t *testing.T) {
	logger := createTestLogger()
	labeler := NewVDUSELabeler(logger)

	tests := []struct {
		name      string
		resources corev1.ResourceList
		expected  bool
	}{
		{
			name: "has VDUSE resource",
			resources: corev1.ResourceList{
				corev1.ResourceName(ResourceDomain + "/bridge-br0"): resource.MustParse("1"),
				"cpu": resource.MustParse("100m"),
			},
			expected: true,
		},
		{
			name: "no VDUSE resources",
			resources: corev1.ResourceList{
				"cpu":    resource.MustParse("100m"),
				"memory": resource.MustParse("128Mi"),
			},
			expected: false,
		},
		{
			name: "multiple VDUSE resources",
			resources: corev1.ResourceList{
				corev1.ResourceName(ResourceDomain + "/bridge-br0"): resource.MustParse("1"),
				corev1.ResourceName(ResourceDomain + "/bridge-br1"): resource.MustParse("2"),
			},
			expected: true,
		},
		{
			name:      "empty resource list",
			resources: corev1.ResourceList{},
			expected:  false,
		},
		{
			name:      "nil resource list",
			resources: nil,
			expected:  false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := labeler.resourceListHasVDUSE(tt.resources)
			assert.Equal(t, tt.expected, result)
		})
	}
}

func TestPodHasVDUSELabel(t *testing.T) {
	logger := createTestLogger()
	labeler := NewVDUSELabeler(logger)

	tests := []struct {
		name     string
		pod      *corev1.Pod
		expected bool
	}{
		{
			name: "pod with correct VDUSE label",
			pod: createTestPodWithLabels("test-pod", "default", map[string]string{
				VDUSEDeviceLabel: VDUSEDeviceLabelValue,
			}, false),
			expected: true,
		},
		{
			name: "pod with incorrect VDUSE label value",
			pod: createTestPodWithLabels("test-pod", "default", map[string]string{
				VDUSEDeviceLabel: "false",
			}, false),
			expected: false,
		},
		{
			name: "pod without VDUSE label",
			pod: createTestPodWithLabels("test-pod", "default", map[string]string{
				"other-label": "value",
			}, false),
			expected: false,
		},
		{
			name: "pod with no labels",
			pod: &corev1.Pod{
				ObjectMeta: metav1.ObjectMeta{
					Name: "test-pod",
				},
			},
			expected: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := labeler.podHasVDUSELabel(tt.pod)
			assert.Equal(t, tt.expected, result)
		})
	}
}

func TestGenerateLabelPatches(t *testing.T) {
	logger := createTestLogger()
	labeler := NewVDUSELabeler(logger)

	tests := []struct {
		name         string
		pod          *corev1.Pod
		expectedPath string
		expectedOp   string
	}{
		{
			name: "pod with no labels",
			pod: &corev1.Pod{
				ObjectMeta: metav1.ObjectMeta{
					Name: "test-pod",
				},
			},
			expectedPath: "/metadata/labels",
			expectedOp:   "add",
		},
		{
			name: "pod with existing labels",
			pod: createTestPodWithLabels("test-pod", "default", map[string]string{
				"existing-label": "value",
			}, false),
			expectedPath: fmt.Sprintf("/metadata/labels/%s", escapePatchKey(VDUSEDeviceLabel)),
			expectedOp:   "add",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			patches, err := labeler.generateLabelPatches(tt.pod)
			require.NoError(t, err)
			require.Len(t, patches, 1)

			patch := patches[0]
			assert.Equal(t, tt.expectedOp, patch.Op)
			assert.Equal(t, tt.expectedPath, patch.Path)

			if tt.pod.Labels == nil {
				// Should create entire labels map
				expectedValue := map[string]string{
					VDUSEDeviceLabel: VDUSEDeviceLabelValue,
				}
				assert.Equal(t, expectedValue, patch.Value)
			} else {
				// Should add just the label value
				assert.Equal(t, VDUSEDeviceLabelValue, patch.Value)
			}
		})
	}
}

func TestEscapePatchKey(t *testing.T) {
	tests := []struct {
		name     string
		input    string
		expected string
	}{
		{
			name:     "key with forward slash",
			input:    "vduse.com/uses-devices",
			expected: "vduse.com~1uses-devices", // / becomes ~1
		},
		{
			name:     "key with tilde",
			input:    "key~with~tildes",
			expected: "key~0with~0tildes",
		},
		{
			name:     "key with both slash and tilde",
			input:    "domain.com/key~value",
			expected: "domain.com~1key~0value", // ~ is escaped first, then /
		},
		{
			name:     "simple key",
			input:    "simple-key",
			expected: "simple-key",
		},
		{
			name:     "empty key",
			input:    "",
			expected: "",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := escapePatchKey(tt.input)
			assert.Equal(t, tt.expected, result)
		})
	}
}

func TestReadRequestBody(t *testing.T) {
	tests := []struct {
		name           string
		method         string
		contentType    string
		body           string
		expectedError  string
		expectedResult string
	}{
		{
			name:           "valid POST request",
			method:         http.MethodPost,
			contentType:    "application/json",
			body:           `{"test": "data"}`,
			expectedResult: `{"test": "data"}`,
		},
		{
			name:          "invalid method",
			method:        http.MethodGet,
			contentType:   "application/json",
			body:          `{}`,
			expectedError: "expected POST method",
		},
		{
			name:          "invalid content type",
			method:        http.MethodPost,
			contentType:   "text/plain",
			body:          `{}`,
			expectedError: "expected application/json content type",
		},
		{
			name:          "empty body",
			method:        http.MethodPost,
			contentType:   "application/json",
			body:          "",
			expectedError: "request body is empty", // Empty body validation
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := httptest.NewRequest(tt.method, "/test", strings.NewReader(tt.body))
			req.Header.Set("Content-Type", tt.contentType)

			result, err := readRequestBody(req)

			if tt.expectedError != "" {
				assert.Error(t, err)
				assert.Contains(t, err.Error(), tt.expectedError)
			} else {
				assert.NoError(t, err)
				assert.Equal(t, tt.expectedResult, string(result))
			}
		})
	}
}

func TestConstants(t *testing.T) {
	assert.Equal(t, "vduse.com/uses-devices", VDUSEDeviceLabel)
	assert.Equal(t, "true", VDUSEDeviceLabelValue)
	assert.Equal(t, "vduse.com", ResourceDomain)
	assert.Equal(t, "application/json-patch+json", JSONPatchType)
}

// Integration-style tests
func TestVDUSELabeler_EndToEnd(t *testing.T) {
	logger := createTestLogger()
	labeler := NewVDUSELabeler(logger)

	// Test complete workflow: pod with VDUSE resources should get labeled
	pod := createTestPod("test-pod", "default", true)
	admissionReq := createTestAdmissionRequest(admissionv1.Create, pod)
	admissionReview := createTestAdmissionReview(admissionReq)

	reqBody, err := json.Marshal(admissionReview)
	require.NoError(t, err)

	req := httptest.NewRequest(http.MethodPost, "/mutate", bytes.NewReader(reqBody))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()

	labeler.handleMutate(w, req)

	// Verify response
	assert.Equal(t, http.StatusOK, w.Code)

	var response admissionv1.AdmissionReview
	err = json.Unmarshal(w.Body.Bytes(), &response)
	require.NoError(t, err)

	assert.True(t, response.Response.Allowed)
	assert.NotNil(t, response.Response.Patch)

	// Verify patch content
	var patches []JSONPatch
	err = json.Unmarshal(response.Response.Patch, &patches)
	require.NoError(t, err)
	require.Len(t, patches, 1)

	patch := patches[0]
	assert.Equal(t, "add", patch.Op)
	assert.Equal(t, "/metadata/labels", patch.Path)

	// Verify the value structure (JSON unmarshaling creates map[string]interface{})
	value, ok := patch.Value.(map[string]interface{})
	require.True(t, ok, "Patch value should be a map")
	assert.Equal(t, VDUSEDeviceLabelValue, value[VDUSEDeviceLabel])
}

func TestVDUSELabeler_Stop_BeforeStart(t *testing.T) {
	logger := createTestLogger()
	labeler := NewVDUSELabeler(logger)

	// Should not error when stopping before starting
	ctx, cancel := context.WithTimeout(context.Background(), 1*time.Second)
	defer cancel()

	err := labeler.Stop(ctx)
	assert.NoError(t, err)
}
