package deviceplugin

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/sirupsen/logrus"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/watch"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/clientcmd"
	"k8s.io/client-go/util/workqueue"
)

// PodWatcherConfig represents configuration for the pod watcher
type PodWatcherConfig struct {
	// WatchAllNamespaces determines if we should watch all namespaces or specific ones
	WatchAllNamespaces bool
	// TargetNamespaces specifies namespaces to watch (if WatchAllNamespaces is false)
	TargetNamespaces []string
	// EventBatchSize controls batching of pod events for efficiency
	EventBatchSize int
	// EventBatchTimeout controls how long to wait before processing a partial batch
	EventBatchTimeout time.Duration
	// RateLimitBurst controls burst capacity for rate limiting
	RateLimitBurst int
	// RateLimitQPS controls queries per second for rate limiting
	RateLimitQPS float32
	// RestartBackoffBase is the base backoff time for watcher restarts
	RestartBackoffBase time.Duration
	// RestartBackoffMax is the maximum backoff time for watcher restarts
	RestartBackoffMax time.Duration
	// MetricsReportInterval controls how often to log metrics
	MetricsReportInterval time.Duration
}

// DefaultPodWatcherConfig returns default configuration for the pod watcher
func DefaultPodWatcherConfig() *PodWatcherConfig {
	return &PodWatcherConfig{
		WatchAllNamespaces:    true,
		TargetNamespaces:      []string{},
		EventBatchSize:        10,
		EventBatchTimeout:     2 * time.Second,
		RateLimitBurst:        50,
		RateLimitQPS:          10.0,
		RestartBackoffBase:    1 * time.Second,
		RestartBackoffMax:     5 * time.Minute,
		MetricsReportInterval: 5 * time.Minute,
	}
}

// PodWatcherMetrics tracks efficiency and performance metrics
type PodWatcherMetrics struct {
	// Total events received from API server
	eventsReceived int64
	// Events processed (after filtering)
	eventsProcessed int64
	// Events filtered out (efficiency gain)
	eventsFiltered int64
	// Watch restarts
	watchRestarts int64
	// Cleanup operations performed
	cleanupOperations int64
	// Failed cleanup operations
	cleanupFailures int64
	// API errors
	apiErrors int64
	// Last metrics report time
	lastReportTime time.Time
}

// PodWatcher watches for pod deletion events with optimized efficiency
type PodWatcher struct {
	clientset      *kubernetes.Clientset
	registry       *DeviceManagerRegistry
	logger         *logrus.Logger
	config         *PodWatcherConfig
	metrics        *PodWatcherMetrics
	stopCh         chan struct{}
	eventQueue     workqueue.RateLimitingInterface
	watcherMutex   sync.RWMutex
	currentWatcher watch.Interface
	restartBackoff time.Duration
}

// NewPodWatcher creates a new optimized pod watcher
func NewPodWatcher(registry *DeviceManagerRegistry, logger *logrus.Logger) (*PodWatcher, error) {
	return NewPodWatcherWithConfig(registry, DefaultPodWatcherConfig(), logger)
}

// NewPodWatcherWithConfig creates a new pod watcher with custom configuration
func NewPodWatcherWithConfig(registry *DeviceManagerRegistry, config *PodWatcherConfig, logger *logrus.Logger) (*PodWatcher, error) {
	kubeConfig, err := getKubernetesConfig()
	if err != nil {
		return nil, fmt.Errorf("failed to get kubernetes config: %v", err)
	}

	clientset, err := kubernetes.NewForConfig(kubeConfig)
	if err != nil {
		return nil, fmt.Errorf("failed to create kubernetes client: %v", err)
	}

	// Create rate-limited work queue for efficient event processing
	rateLimiter := workqueue.NewItemExponentialFailureRateLimiter(
		config.RestartBackoffBase,
		config.RestartBackoffMax,
	)
	eventQueue := workqueue.NewRateLimitingQueue(rateLimiter)

	return &PodWatcher{
		clientset:      clientset,
		registry:       registry,
		logger:         logger,
		config:         config,
		metrics:        &PodWatcherMetrics{lastReportTime: time.Now()},
		stopCh:         make(chan struct{}),
		eventQueue:     eventQueue,
		restartBackoff: config.RestartBackoffBase,
	}, nil
}

// getKubernetesConfig attempts to get Kubernetes configuration
// First tries in-cluster config, then falls back to kubeconfig file
func getKubernetesConfig() (*rest.Config, error) {
	// Try in-cluster config first (when running inside a pod)
	config, err := rest.InClusterConfig()
	if err == nil {
		return config, nil
	}

	// Fall back to kubeconfig file
	kubeconfig := filepath.Join(os.Getenv("HOME"), ".kube", "config")
	if kubeconfigPath := os.Getenv("KUBECONFIG"); kubeconfigPath != "" {
		kubeconfig = kubeconfigPath
	}

	config, err = clientcmd.BuildConfigFromFlags("", kubeconfig)
	if err != nil {
		return nil, fmt.Errorf("failed to build config from kubeconfig: %v", err)
	}

	return config, nil
}

// Run starts watching for pod deletion events with optimized efficiency
func (pw *PodWatcher) Run(ctx context.Context) error {
	pw.logger.Info("Starting optimized pod deletion watcher")

	// Start metrics reporting
	go pw.reportMetricsPeriodically(ctx)

	// Start event processor
	go pw.processEventQueue(ctx)

	// Start optimized pod watching
	for {
		select {
		case <-ctx.Done():
			pw.logger.Info("Pod watcher context cancelled, stopping")
			pw.cleanup()
			return nil
		case <-pw.stopCh:
			pw.logger.Info("Pod watcher stop signal received, stopping")
			pw.cleanup()
			return nil
		default:
			if err := pw.watchPodsOptimized(ctx); err != nil {
				atomic.AddInt64(&pw.metrics.apiErrors, 1)
				pw.logger.WithError(err).Errorf("Error watching pods, retrying in %v", pw.restartBackoff)

				// Exponential backoff with jitter
				select {
				case <-ctx.Done():
					return nil
				case <-time.After(pw.restartBackoff):
					pw.increaseBackoff()
				}
			} else {
				// Reset backoff on successful watch
				pw.restartBackoff = pw.config.RestartBackoffBase
			}
		}
	}
}

// watchPodsOptimized watches pods with advanced filtering and optimization
func (pw *PodWatcher) watchPodsOptimized(ctx context.Context) error {
	atomic.AddInt64(&pw.metrics.watchRestarts, 1)
	pw.logger.Debug("Starting optimized pod watch session")

	// Build efficient watch options
	watchOptions := pw.buildOptimizedWatchOptions()

	var watcher watch.Interface
	var err error

	if pw.config.WatchAllNamespaces {
		watcher, err = pw.clientset.CoreV1().Pods("").Watch(ctx, watchOptions)
	} else {
		// Watch specific namespaces if configured
		// Implement proper per-namespace watching for better performance
		if len(pw.config.TargetNamespaces) == 0 {
			// If no specific namespaces configured, fall back to all namespaces
			pw.logger.Warn("No target namespaces configured, falling back to all-namespace watching")
			watcher, err = pw.clientset.CoreV1().Pods("").Watch(ctx, watchOptions)
		} else if len(pw.config.TargetNamespaces) == 1 {
			// Single namespace - direct watch
			namespace := pw.config.TargetNamespaces[0]
			pw.logger.Infof("Watching single namespace: %s", namespace)
			watcher, err = pw.clientset.CoreV1().Pods(namespace).Watch(ctx, watchOptions)
		} else {
			// Multiple namespaces - use aggregated watcher
			pw.logger.Infof("Watching multiple namespaces: %v", pw.config.TargetNamespaces)
			watcher, err = pw.createMultiNamespaceWatcher(ctx, watchOptions)
		}
	}

	if err != nil {
		return fmt.Errorf("failed to create pod watcher: %v", err)
	}

	// Store watcher for potential cleanup
	pw.watcherMutex.Lock()
	pw.currentWatcher = watcher
	pw.watcherMutex.Unlock()

	defer func() {
		pw.watcherMutex.Lock()
		if pw.currentWatcher != nil {
			pw.currentWatcher.Stop()
			pw.currentWatcher = nil
		}
		pw.watcherMutex.Unlock()
	}()

	pw.logger.Debug("Successfully created optimized pod watcher")

	return pw.processWatchEvents(ctx, watcher)
}

// buildOptimizedWatchOptions creates efficient watch options using field selectors
func (pw *PodWatcher) buildOptimizedWatchOptions() metav1.ListOptions {
	// Use a combination of strategies for efficiency:
	// 1. Label selectors to identify VDUSE-using pods
	// 2. Field selectors for namespace filtering
	// 3. Optimize for common deletion patterns

	watchOptions := metav1.ListOptions{
		TimeoutSeconds: &[]int64{300}[0], // 5-minute timeout for long-polling efficiency
	}

	// Add label selector for VDUSE-related pods
	// We'll look for pods that either:
	// 1. Have been labeled by a mutating admission controller
	// 2. Are known to request VDUSE resources (requires labeling at creation)
	// 3. Use a standard label pattern for device plugin pods
	labelSelectors := []string{}

	// Standard label for pods using VDUSE devices
	labelSelectors = append(labelSelectors, "vduse.com/uses-devices=true")

	// Alternative label patterns that might be used
	labelSelectors = append(labelSelectors, "device-plugin.vduse.com/enabled=true")

	// If we have multiple patterns, use OR logic with separate watches
	// For now, use the primary label selector pattern
	if len(labelSelectors) > 0 {
		// Use the primary selector - this requires pods to be labeled appropriately
		// Note: This is an optimization; we still need to handle unlabeled pods
		watchOptions.LabelSelector = labelSelectors[0]
		pw.logger.Debugf("Using label selector optimization: %s", labelSelectors[0])
	}

	// Build a field selector for namespace filtering when watching specific namespaces
	if !pw.config.WatchAllNamespaces && len(pw.config.TargetNamespaces) > 0 {
		// Build field selector for multiple namespaces
		var fieldSelectors []string
		for _, namespace := range pw.config.TargetNamespaces {
			fieldSelectors = append(fieldSelectors, fmt.Sprintf("metadata.namespace=%s", namespace))
		}
		watchOptions.FieldSelector = strings.Join(fieldSelectors, ",")
		pw.logger.Debugf("Using namespace field selector: %s", watchOptions.FieldSelector)
	}

	pw.logger.Debugf("Built watch options: LabelSelector=%s, FieldSelector=%s",
		watchOptions.LabelSelector, watchOptions.FieldSelector)
	return watchOptions
}

// processWatchEvents efficiently processes watch events
func (pw *PodWatcher) processWatchEvents(ctx context.Context, watcher watch.Interface) error {
	eventBatch := make([]watch.Event, 0, pw.config.EventBatchSize)
	batchTimer := time.NewTimer(pw.config.EventBatchTimeout)
	defer batchTimer.Stop()

	for {
		select {
		case <-ctx.Done():
			return nil
		case event, ok := <-watcher.ResultChan():
			if !ok {
				pw.logger.Debug("Pod watcher channel closed, restarting")
				return nil // Will cause restart
			}

			atomic.AddInt64(&pw.metrics.eventsReceived, 1)

			// Quick pre-filter to avoid processing irrelevant events
			if pw.shouldProcessEvent(event) {
				eventBatch = append(eventBatch, event)

				// Process batch when full
				if len(eventBatch) >= pw.config.EventBatchSize {
					pw.processBatch(eventBatch)
					eventBatch = eventBatch[:0] // Reset slice
					batchTimer.Reset(pw.config.EventBatchTimeout)
				}
			} else {
				atomic.AddInt64(&pw.metrics.eventsFiltered, 1)
			}

		case <-batchTimer.C:
			// Process partial batch on timeout
			if len(eventBatch) > 0 {
				pw.processBatch(eventBatch)
				eventBatch = eventBatch[:0]
			}
			batchTimer.Reset(pw.config.EventBatchTimeout)
		}
	}
}

// shouldProcessEvent quickly determines if an event is worth processing
func (pw *PodWatcher) shouldProcessEvent(event watch.Event) bool {
	// Only process deletion events
	if event.Type != watch.Deleted {
		return false
	}

	pod, ok := event.Object.(*corev1.Pod)
	if !ok {
		return false
	}

	// Skip system namespaces for efficiency
	if pw.isSystemNamespace(pod.Namespace) {
		return false
	}

	// Quick check if pod might have VDUSE resources
	// This is a fast pre-filter before detailed checking
	return pw.quickVDUSECheck(pod)
}

// isSystemNamespace checks if a namespace should be skipped for efficiency
func (pw *PodWatcher) isSystemNamespace(namespace string) bool {
	systemNamespaces := map[string]bool{
		"kube-system":          true,
		"kube-public":          true,
		"kube-node-lease":      true,
		"kubernetes-dashboard": true,
		"istio-system":         true,
		"linkerd":              true,
		"monitoring":           true,
		"logging":              true,
	}
	return systemNamespaces[namespace]
}

// quickVDUSECheck performs a fast check if pod might use VDUSE resources
func (pw *PodWatcher) quickVDUSECheck(pod *corev1.Pod) bool {
	// Quick string search in pod spec
	// This is much faster than full resource parsing
	resourcePrefix := ResourceDomain + "/bridge-"

	for _, container := range pod.Spec.Containers {
		// Check limits
		for resourceName := range container.Resources.Limits {
			if strings.HasPrefix(string(resourceName), resourcePrefix) {
				return true
			}
		}
		// Check requests
		for resourceName := range container.Resources.Requests {
			if strings.HasPrefix(string(resourceName), resourcePrefix) {
				return true
			}
		}
	}
	return false
}

// processBatch efficiently processes a batch of events
func (pw *PodWatcher) processBatch(events []watch.Event) {
	for _, event := range events {
		// Add the whole pod object to rate-limited queue for processing
		pod, ok := event.Object.(*corev1.Pod)
		if !ok {
			continue
		}
		pw.eventQueue.Add(pod)
	}
}

// processEventQueue processes events from the rate-limited queue
func (pw *PodWatcher) processEventQueue(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		default:
			item, quit := pw.eventQueue.Get()
			if quit {
				return
			}

			err := pw.processQueueItem(ctx, item.(*corev1.Pod))
			if err != nil {
				pw.logger.WithError(err).Error("Failed to process queue item")
				pw.eventQueue.AddRateLimited(item)
			} else {
				pw.eventQueue.Forget(item)
			}
			pw.eventQueue.Done(item)
		}
	}
}

// processQueueItem processes a single queued pod deletion
func (pw *PodWatcher) processQueueItem(ctx context.Context, pod *corev1.Pod) error {
	atomic.AddInt64(&pw.metrics.eventsProcessed, 1)

	logFields := logrus.Fields{
		"pod_name":      pod.Name,
		"pod_namespace": pod.Namespace,
		"pod_uid":       string(pod.UID),
		"node_name":     pod.Spec.NodeName,
	}

	// Verify pod uses VDUSE resources (we already did quick check in shouldProcessEvent)
	if !pw.hasPodUsedVDUSEDevices(pod) {
		pw.logger.WithFields(logFields).Debug("Pod does not use VDUSE resources, skipping")
		return nil
	}

	// Perform cleanup directly with the pod object we have
	return pw.performCleanup(pod)
}

// performCleanup performs the actual cleanup for a pod
func (pw *PodWatcher) performCleanup(pod *corev1.Pod) error {
	atomic.AddInt64(&pw.metrics.cleanupOperations, 1)

	logFields := logrus.Fields{
		"pod_name":      pod.Name,
		"pod_namespace": pod.Namespace,
		"pod_uid":       string(pod.UID),
		"node_name":     pod.Spec.NodeName,
	}

	pw.logger.WithFields(logFields).Info("Pod deletion detected - performing optimized VDUSE device cleanup")

	// Clean up VDUSE devices allocated to this pod - pass full pod object for better context
	if err := pw.registry.CleanupByPod(pod); err != nil {
		atomic.AddInt64(&pw.metrics.cleanupFailures, 1)
		pw.logger.WithFields(logFields).WithError(err).Error("Failed to cleanup VDUSE devices for deleted pod")
		return err
	}

	pw.logger.WithFields(logFields).Info("Successfully cleaned up VDUSE devices for deleted pod")
	return nil
}

// hasPodUsedVDUSEDevices checks if a pod used any VDUSE devices
func (pw *PodWatcher) hasPodUsedVDUSEDevices(pod *corev1.Pod) bool {
	resourcePrefix := ResourceDomain + "/bridge-"

	checkResources := func(resources corev1.ResourceList) bool {
		for resourceName := range resources {
			if strings.HasPrefix(string(resourceName), resourcePrefix) {
				return true
			}
		}
		return false
	}

	// Check if any containers requested VDUSE resources
	for _, container := range pod.Spec.Containers {
		if checkResources(container.Resources.Limits) || checkResources(container.Resources.Requests) {
			return true
		}
	}
	return false
}

// reportMetricsPeriodically logs efficiency metrics
func (pw *PodWatcher) reportMetricsPeriodically(ctx context.Context) {
	ticker := time.NewTicker(pw.config.MetricsReportInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			pw.reportMetrics()
		}
	}
}

// reportMetrics logs current efficiency metrics
func (pw *PodWatcher) reportMetrics() {
	received := atomic.LoadInt64(&pw.metrics.eventsReceived)
	processed := atomic.LoadInt64(&pw.metrics.eventsProcessed)
	filtered := atomic.LoadInt64(&pw.metrics.eventsFiltered)
	restarts := atomic.LoadInt64(&pw.metrics.watchRestarts)
	cleanups := atomic.LoadInt64(&pw.metrics.cleanupOperations)
	failures := atomic.LoadInt64(&pw.metrics.cleanupFailures)
	apiErrors := atomic.LoadInt64(&pw.metrics.apiErrors)

	if received > 0 {
		efficiency := float64(filtered) / float64(received) * 100
		pw.logger.Infof("Pod watcher efficiency metrics: received=%d, processed=%d, filtered=%d (%.1f%% efficiency), restarts=%d, cleanups=%d, failures=%d, api_errors=%d",
			received, processed, filtered, efficiency, restarts, cleanups, failures, apiErrors)

		if efficiency < 80.0 {
			pw.logger.Warnf("Low filtering efficiency (%.1f%%) - consider improving pod targeting", efficiency)
		}
	}
}

// increaseBackoff increases the backoff time for retries
func (pw *PodWatcher) increaseBackoff() {
	pw.restartBackoff = time.Duration(float64(pw.restartBackoff) * 1.5)
	if pw.restartBackoff > pw.config.RestartBackoffMax {
		pw.restartBackoff = pw.config.RestartBackoffMax
	}
}

// GetMetrics returns current pod watcher metrics
func (pw *PodWatcher) GetMetrics() *PodWatcherMetrics {
	return &PodWatcherMetrics{
		eventsReceived:    atomic.LoadInt64(&pw.metrics.eventsReceived),
		eventsProcessed:   atomic.LoadInt64(&pw.metrics.eventsProcessed),
		eventsFiltered:    atomic.LoadInt64(&pw.metrics.eventsFiltered),
		watchRestarts:     atomic.LoadInt64(&pw.metrics.watchRestarts),
		cleanupOperations: atomic.LoadInt64(&pw.metrics.cleanupOperations),
		cleanupFailures:   atomic.LoadInt64(&pw.metrics.cleanupFailures),
		apiErrors:         atomic.LoadInt64(&pw.metrics.apiErrors),
		lastReportTime:    pw.metrics.lastReportTime,
	}
}

// cleanup performs cleanup when stopping the watcher
func (pw *PodWatcher) cleanup() {
	pw.watcherMutex.Lock()
	defer pw.watcherMutex.Unlock()

	if pw.currentWatcher != nil {
		pw.currentWatcher.Stop()
		pw.currentWatcher = nil
	}

	if pw.eventQueue != nil {
		pw.eventQueue.ShutDown()
	}
}

// Stop stops the pod watcher
func (pw *PodWatcher) Stop() {
	pw.logger.Info("Stopping optimized pod deletion watcher")
	close(pw.stopCh)
}

// createMultiNamespaceWatcher creates a watcher that aggregates events from multiple namespaces
func (pw *PodWatcher) createMultiNamespaceWatcher(ctx context.Context, watchOptions metav1.ListOptions) (watch.Interface, error) {
	// For multiple namespaces, we'll create a custom aggregating watcher
	// This is more complex but provides better performance than watching all namespaces

	// Use a multiplexed approach with channels
	aggregatedWatcher := &multiNamespaceWatcher{
		result: make(chan watch.Event, 100), // Buffer to handle bursts
		errors: make(chan error, 10),
		stop:   make(chan struct{}),
		logger: pw.logger,
	}

	// Start watchers for each namespace
	var watchers []watch.Interface

	for _, namespace := range pw.config.TargetNamespaces {
		nsWatcher, err := pw.clientset.CoreV1().Pods(namespace).Watch(ctx, watchOptions)
		if err != nil {
			// Clean up any already created watchers safely
			for _, w := range watchers {
				w.Stop()
			}
			// Don't close channels here - let the aggregatedWatcher handle cleanup properly
			aggregatedWatcher.Stop()
			return nil, fmt.Errorf("failed to create watcher for namespace %s: %v", namespace, err)
		}
		watchers = append(watchers, nsWatcher)

		// Start goroutine to forward events from this namespace watcher
		aggregatedWatcher.wg.Add(1) // Add to WaitGroup before starting goroutine
		go func(nsWatcher watch.Interface, namespace string) {
			defer aggregatedWatcher.wg.Done() // Ensure Done is called
			defer func() {
				if r := recover(); r != nil {
					pw.logger.Errorf("Panic in namespace watcher for %s: %v", namespace, r)
					// Try to send error to error channel if possible
					select {
					case aggregatedWatcher.errors <- fmt.Errorf("panic in namespace %s watcher: %v", namespace, r):
					default:
						// Error channel full, just log
						pw.logger.Errorf("Failed to send panic error to channel for namespace %s", namespace)
					}
				}
			}()

			for {
				select {
				case event, ok := <-nsWatcher.ResultChan():
					if !ok {
						pw.logger.Debugf("Namespace watcher for %s closed", namespace)
						return
					}
					// Safe write to channel - check if aggregated watcher is still running
					select {
					case aggregatedWatcher.result <- event:
					case <-aggregatedWatcher.stop:
						return
					case <-ctx.Done():
						return
					}
				case <-aggregatedWatcher.stop:
					nsWatcher.Stop()
					return
				case <-ctx.Done():
					nsWatcher.Stop()
					return
				}
			}
		}(nsWatcher, namespace)
	}

	// Store watchers for cleanup
	aggregatedWatcher.watchers = watchers

	return aggregatedWatcher, nil
}

// multiNamespaceWatcher implements watch.Interface for multiple namespaces
type multiNamespaceWatcher struct {
	result   chan watch.Event
	errors   chan error
	stop     chan struct{}
	watchers []watch.Interface
	logger   *logrus.Logger
	stopped  bool
	mu       sync.Mutex
	wg       sync.WaitGroup // Add WaitGroup to track goroutines
}

func (w *multiNamespaceWatcher) Stop() {
	w.mu.Lock()
	defer w.mu.Unlock()

	if w.stopped {
		return
	}
	w.stopped = true

	// Signal all goroutines to stop
	close(w.stop)

	// Stop all individual namespace watchers
	for _, watcher := range w.watchers {
		watcher.Stop()
	}

	// Wait for all goroutines to finish before closing channels
	w.wg.Wait()

	// Now safe to close channels
	close(w.result)
	close(w.errors)
}

func (w *multiNamespaceWatcher) ResultChan() <-chan watch.Event {
	return w.result
}
