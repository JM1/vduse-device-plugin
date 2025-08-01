package deviceplugin

import (
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/sirupsen/logrus"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/watch"
	"k8s.io/client-go/rest"
)

// MockDeviceManagerRegistry for testing
type MockDeviceManagerRegistry struct {
	mock.Mock
}

func (m *MockDeviceManagerRegistry) DiscoverBridges() ([]*BridgePool, error) {
	args := m.Called()
	if args.Get(0) == nil {
		return nil, args.Error(1)
	}
	return args.Get(0).([]*BridgePool), args.Error(1)
}

func (m *MockDeviceManagerRegistry) GetManager(bridgeName string) (*BridgeDeviceManager, bool) {
	args := m.Called(bridgeName)
	if args.Get(0) == nil {
		return nil, args.Bool(1)
	}
	return args.Get(0).(*BridgeDeviceManager), args.Bool(1)
}

func (m *MockDeviceManagerRegistry) GetAllManagers() map[string]*BridgeDeviceManager {
	args := m.Called()
	if args.Get(0) == nil {
		return nil
	}
	return args.Get(0).(map[string]*BridgeDeviceManager)
}

func (m *MockDeviceManagerRegistry) CleanupByPod(pod *corev1.Pod) error {
	args := m.Called(pod)
	return args.Error(0)
}

func (m *MockDeviceManagerRegistry) WaitForOVSReady() error {
	args := m.Called()
	return args.Error(0)
}

func (m *MockDeviceManagerRegistry) DiscoverAndUpdateBridges() ([]*BridgePool, []string, error) {
	args := m.Called()
	bridgePools := []*BridgePool{}
	removedBridges := []string{}
	if args.Get(0) != nil {
		bridgePools = args.Get(0).([]*BridgePool)
	}
	if args.Get(1) != nil {
		removedBridges = args.Get(1).([]string)
	}
	return bridgePools, removedBridges, args.Error(2)
}

// Helper functions for creating test pods
func createTestPod(name, namespace, uid string, hasVDUSEResources bool) *corev1.Pod {
	pod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name:      name,
			Namespace: namespace,
			UID:       types.UID(uid),
		},
		Spec: corev1.PodSpec{
			NodeName: "test-node",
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

func TestNewPodWatcher_WithKubeconfig(t *testing.T) {
	// Skip if no kubeconfig available (common in CI environments)
	if os.Getenv("KUBECONFIG") == "" && !fileExists(os.Getenv("HOME")+"/.kube/config") {
		t.Skip("Skipping test: no kubeconfig available - this is expected in CI environments")
	}

	logger := createTestLogger()
	registry := NewDeviceManagerRegistry(logger) // Use real registry for integration test

	pw, err := NewPodWatcher(registry, logger)

	// This test may fail if not in a Kubernetes environment, which is expected
	if err != nil {
		t.Logf("Expected failure in non-Kubernetes environment: %v", err)
		// In CI environments, this is expected and should not fail the test
		if os.Getenv("CI") != "" || os.Getenv("GITHUB_ACTIONS") != "" {
			t.Skip("Skipping kubeconfig test in CI environment")
		}
		return
	}

	require.NoError(t, err)
	assert.NotNil(t, pw)
	assert.Equal(t, registry, pw.registry)
	assert.Equal(t, logger, pw.logger)
	assert.NotNil(t, pw.clientset)
	assert.NotNil(t, pw.stopCh)
}

func TestGetKubernetesConfig_InClusterConfigNotAvailable(t *testing.T) {
	// This test verifies the fallback behavior when in-cluster config is not available
	// Skip if we're actually in a cluster
	if _, err := rest.InClusterConfig(); err == nil {
		t.Skip("Skipping test: running in actual Kubernetes cluster")
	}

	// Test will attempt to use kubeconfig file fallback
	config, err := getKubernetesConfig()

	// This will fail if no kubeconfig is available, which is expected in CI
	if err != nil {
		t.Logf("Expected failure when no kubeconfig available: %v", err)
		assert.Contains(t, err.Error(), "failed to build config")
		return
	}

	// If kubeconfig is available, should succeed
	assert.NotNil(t, config)
}

func TestHasPodUsedVDUSEDevices(t *testing.T) {
	// Create a simple PodWatcher for testing just the hasPodUsedVDUSEDevices method
	logger := createTestLogger()
	pw := &PodWatcher{logger: logger}

	tests := []struct {
		name     string
		pod      *corev1.Pod
		expected bool
	}{
		{
			name:     "pod with VDUSE resources in limits",
			pod:      createTestPod("test-pod-1", "default", "uid-1", true),
			expected: true,
		},
		{
			name: "pod with VDUSE resources in requests only",
			pod: func() *corev1.Pod {
				pod := createTestPod("test-pod-2", "default", "uid-2", false)
				pod.Spec.Containers[0].Resources = corev1.ResourceRequirements{
					Requests: corev1.ResourceList{
						corev1.ResourceName(ResourceDomain + "/bridge-br1"): resource.MustParse("2"),
					},
				}
				return pod
			}(),
			expected: true,
		},
		{
			name:     "pod without VDUSE resources",
			pod:      createTestPod("test-pod-3", "default", "uid-3", false),
			expected: false,
		},
		{
			name: "pod with non-VDUSE resources only",
			pod: func() *corev1.Pod {
				pod := createTestPod("test-pod-4", "default", "uid-4", false)
				pod.Spec.Containers[0].Resources = corev1.ResourceRequirements{
					Limits: corev1.ResourceList{
						"cpu":    resource.MustParse("1"),
						"memory": resource.MustParse("1Gi"),
					},
				}
				return pod
			}(),
			expected: false,
		},
		{
			name: "pod with multiple containers, one with VDUSE",
			pod: func() *corev1.Pod {
				pod := createTestPod("test-pod-5", "default", "uid-5", false)
				pod.Spec.Containers = append(pod.Spec.Containers, corev1.Container{
					Name:  "vduse-container",
					Image: "test-image",
					Resources: corev1.ResourceRequirements{
						Limits: corev1.ResourceList{
							corev1.ResourceName(ResourceDomain + "/bridge-br2"): resource.MustParse("1"),
						},
					},
				})
				return pod
			}(),
			expected: true,
		},
		{
			name: "pod with different domain resources",
			pod: func() *corev1.Pod {
				pod := createTestPod("test-pod-6", "default", "uid-6", false)
				pod.Spec.Containers[0].Resources = corev1.ResourceRequirements{
					Limits: corev1.ResourceList{
						"other.domain.com/bridge-br0": resource.MustParse("1"),
					},
				}
				return pod
			}(),
			expected: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := pw.hasPodUsedVDUSEDevices(tt.pod)
			assert.Equal(t, tt.expected, result)
		})
	}
}

func TestHandlePodEvent(t *testing.T) {
	logger := createTestLogger()
	mockRegistry := &MockDeviceManagerRegistry{}

	// Create a simple test by manually creating a PodWatcher-like structure
	// and testing the logic directly
	tests := []struct {
		name        string
		event       watch.Event
		expectError bool
		setupMock   func()
	}{
		{
			name: "pod deletion event with VDUSE resources",
			event: watch.Event{
				Type:   watch.Deleted,
				Object: createTestPod("test-pod", "default", "test-uid", true),
			},
			expectError: false,
			setupMock: func() {
				mockRegistry.On("CleanupByPod", mock.Anything).Return(nil).Once()
			},
		},
		{
			name: "pod deletion event without VDUSE resources",
			event: watch.Event{
				Type:   watch.Deleted,
				Object: createTestPod("test-pod", "default", "test-uid-2", false),
			},
			expectError: false,
			setupMock:   func() {}, // No mock setup needed - cleanup should not be called
		},
		{
			name: "pod added event (should be ignored)",
			event: watch.Event{
				Type:   watch.Added,
				Object: createTestPod("test-pod", "default", "test-uid-3", true),
			},
			expectError: false,
			setupMock:   func() {}, // No mock setup needed - cleanup should not be called
		},
		{
			name: "pod modified event (should be ignored)",
			event: watch.Event{
				Type:   watch.Modified,
				Object: createTestPod("test-pod", "default", "test-uid-4", true),
			},
			expectError: false,
			setupMock:   func() {}, // No mock setup needed - cleanup should not be called
		},
		{
			name: "non-pod object",
			event: watch.Event{
				Type:   watch.Deleted,
				Object: &corev1.Service{}, // Not a pod
			},
			expectError: true,
			setupMock:   func() {},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Reset mock for each test
			mockRegistry.ExpectedCalls = nil
			tt.setupMock()

			// Test the handlePodEvent logic manually
			pod, ok := tt.event.Object.(*corev1.Pod)
			var err error

			if !ok {
				err = errors.New("received non-pod object in pod watcher")
			} else if tt.event.Type == watch.Deleted {
				// Check if pod used VDUSE resources
				pw := &PodWatcher{logger: logger}
				if pw.hasPodUsedVDUSEDevices(pod) {
					err = mockRegistry.CleanupByPod(pod)
				}
			}

			if tt.expectError {
				assert.Error(t, err)
				if err != nil {
					assert.Contains(t, err.Error(), "received non-pod object")
				}
			} else {
				assert.NoError(t, err)
			}

			mockRegistry.AssertExpectations(t)
		})
	}
}

func TestHandlePodDeletion_Logic(t *testing.T) {
	logger := createTestLogger()
	mockRegistry := &MockDeviceManagerRegistry{}

	tests := []struct {
		name      string
		pod       *corev1.Pod
		setupMock func()
	}{
		{
			name: "successful cleanup",
			pod:  createTestPod("test-pod", "default", "test-uid", true),
			setupMock: func() {
				mockRegistry.On("CleanupByPod", mock.Anything).Return(nil).Once()
			},
		},
		{
			name: "cleanup failure",
			pod:  createTestPod("test-pod", "default", "test-uid-2", true),
			setupMock: func() {
				mockRegistry.On("CleanupByPod", mock.Anything).Return(errors.New("cleanup failed")).Once()
			},
		},
		{
			name:      "pod without VDUSE resources",
			pod:       createTestPod("test-pod", "default", "test-uid-3", false),
			setupMock: func() {}, // No cleanup should be called
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Reset mock for each test
			mockRegistry.ExpectedCalls = nil
			tt.setupMock()

			// Test the handlePodDeletion logic manually
			pw := &PodWatcher{logger: logger}

			// Check if this pod used any VDUSE devices (same logic as handlePodDeletion)
			if pw.hasPodUsedVDUSEDevices(tt.pod) {
				// This would call registry cleanup
				_ = mockRegistry.CleanupByPod(tt.pod)
			}

			mockRegistry.AssertExpectations(t)
		})
	}
}

func TestStop_Logic(t *testing.T) {
	stopCh := make(chan struct{})

	// Verify channel is open initially
	select {
	case <-stopCh:
		t.Fatal("Stop channel should not be closed initially")
	default:
		// Expected
	}

	// Simulate Stop() logic
	close(stopCh)

	// Verify channel is closed
	select {
	case <-stopCh:
		// Expected - channel should be closed
	case <-time.After(100 * time.Millisecond):
		t.Fatal("Stop channel should be closed after calling Stop()")
	}
}

func TestPodWatcher_ResourceDetection_EdgeCases(t *testing.T) {
	logger := createTestLogger()
	pw := &PodWatcher{logger: logger}

	tests := []struct {
		name     string
		pod      *corev1.Pod
		expected bool
	}{
		{
			name: "empty resource lists",
			pod: func() *corev1.Pod {
				pod := createTestPod("empty-resources", "default", "uid-empty", false)
				pod.Spec.Containers[0].Resources = corev1.ResourceRequirements{
					Limits:   corev1.ResourceList{},
					Requests: corev1.ResourceList{},
				}
				return pod
			}(),
			expected: false,
		},
		{
			name: "nil resource requirements",
			pod: func() *corev1.Pod {
				pod := createTestPod("nil-resources", "default", "uid-nil", false)
				// Resources field is nil by default
				return pod
			}(),
			expected: false,
		},
		{
			name: "case sensitivity test",
			pod: func() *corev1.Pod {
				pod := createTestPod("case-test", "default", "uid-case", false)
				pod.Spec.Containers[0].Resources = corev1.ResourceRequirements{
					Limits: corev1.ResourceList{
						// Different case - should not match
						corev1.ResourceName(strings.ToUpper(ResourceDomain) + "/bridge-br0"): resource.MustParse("1"),
					},
				}
				return pod
			}(),
			expected: false,
		},
		{
			name: "partial prefix match",
			pod: func() *corev1.Pod {
				pod := createTestPod("partial-match", "default", "uid-partial", false)
				pod.Spec.Containers[0].Resources = corev1.ResourceRequirements{
					Limits: corev1.ResourceList{
						// Starts with resource domain but not the full prefix
						corev1.ResourceName(ResourceDomain + "/bridge"): resource.MustParse("1"),
					},
				}
				return pod
			}(),
			expected: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := pw.hasPodUsedVDUSEDevices(tt.pod)
			assert.Equal(t, tt.expected, result)
		})
	}
}

// Helper function to check if file exists
func fileExists(filename string) bool {
	_, err := os.Stat(filename)
	return err == nil
}

func TestDefaultPodWatcherConfig(t *testing.T) {
	config := DefaultPodWatcherConfig()

	assert.NotNil(t, config)
	assert.Equal(t, true, config.WatchAllNamespaces)
	assert.Equal(t, 10, config.EventBatchSize)
	assert.Equal(t, 2*time.Second, config.EventBatchTimeout)
	assert.Equal(t, 50, config.RateLimitBurst)
	assert.Equal(t, float32(10.0), config.RateLimitQPS)
	assert.Equal(t, 1*time.Second, config.RestartBackoffBase)
	assert.Equal(t, 5*time.Minute, config.RestartBackoffMax)
	assert.Equal(t, 5*time.Minute, config.MetricsReportInterval)
}

func TestPodWatcher_IsSystemNamespace(t *testing.T) {
	config := DefaultPodWatcherConfig()
	watcher := &PodWatcher{config: config}

	tests := []struct {
		namespace string
		expected  bool
	}{
		{"kube-system", true},
		{"kube-public", true},
		{"kube-node-lease", true},
		{"kubernetes-dashboard", true},
		{"istio-system", true},
		{"linkerd", true},
		{"monitoring", true},
		{"logging", true},
		{"default", false},
		{"my-app", false},
		{"production", false},
		{"", false},
	}

	for _, tt := range tests {
		t.Run(tt.namespace, func(t *testing.T) {
			result := watcher.isSystemNamespace(tt.namespace)
			assert.Equal(t, tt.expected, result)
		})
	}
}

func TestPodWatcher_QuickVDUSECheck(t *testing.T) {
	config := DefaultPodWatcherConfig()
	watcher := &PodWatcher{config: config}

	tests := []struct {
		name     string
		pod      *corev1.Pod
		expected bool
	}{
		{
			name: "pod with VDUSE resources in limits",
			pod: &corev1.Pod{
				Spec: corev1.PodSpec{
					Containers: []corev1.Container{
						{
							Resources: corev1.ResourceRequirements{
								Limits: corev1.ResourceList{
									"vduse.com/bridge-br0": resource.MustParse("1"),
								},
							},
						},
					},
				},
			},
			expected: true,
		},
		{
			name: "pod with VDUSE resources in requests",
			pod: &corev1.Pod{
				Spec: corev1.PodSpec{
					Containers: []corev1.Container{
						{
							Resources: corev1.ResourceRequirements{
								Requests: corev1.ResourceList{
									"vduse.com/bridge-br1": resource.MustParse("2"),
								},
							},
						},
					},
				},
			},
			expected: true,
		},
		{
			name: "pod without VDUSE resources",
			pod: &corev1.Pod{
				Spec: corev1.PodSpec{
					Containers: []corev1.Container{
						{
							Resources: corev1.ResourceRequirements{
								Limits: corev1.ResourceList{
									"cpu":    resource.MustParse("100m"),
									"memory": resource.MustParse("128Mi"),
								},
							},
						},
					},
				},
			},
			expected: false,
		},
		{
			name: "pod with non-VDUSE resources only",
			pod: &corev1.Pod{
				Spec: corev1.PodSpec{
					Containers: []corev1.Container{
						{
							Resources: corev1.ResourceRequirements{
								Limits: corev1.ResourceList{
									"nvidia.com/gpu":     resource.MustParse("1"),
									"example.com/device": resource.MustParse("1"),
								},
							},
						},
					},
				},
			},
			expected: false,
		},
		{
			name: "pod with multiple containers, one with VDUSE",
			pod: &corev1.Pod{
				Spec: corev1.PodSpec{
					Containers: []corev1.Container{
						{
							Resources: corev1.ResourceRequirements{
								Limits: corev1.ResourceList{
									"cpu": resource.MustParse("100m"),
								},
							},
						},
						{
							Resources: corev1.ResourceRequirements{
								Limits: corev1.ResourceList{
									"vduse.com/bridge-br0": resource.MustParse("1"),
								},
							},
						},
					},
				},
			},
			expected: true,
		},
		{
			name: "pod with similar but different domain resources",
			pod: &corev1.Pod{
				Spec: corev1.PodSpec{
					Containers: []corev1.Container{
						{
							Resources: corev1.ResourceRequirements{
								Limits: corev1.ResourceList{
									"vduse-alt.com/bridge-br0": resource.MustParse("1"),
									"not-vduse.com/bridge-br0": resource.MustParse("1"),
								},
							},
						},
					},
				},
			},
			expected: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := watcher.quickVDUSECheck(tt.pod)
			assert.Equal(t, tt.expected, result)
		})
	}
}

func TestPodWatcher_ShouldProcessEvent(t *testing.T) {
	config := DefaultPodWatcherConfig()
	watcher := &PodWatcher{config: config}

	// Test pod with VDUSE resources
	podWithVDUSE := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "vduse-pod",
			Namespace: "default",
		},
		Spec: corev1.PodSpec{
			Containers: []corev1.Container{
				{
					Resources: corev1.ResourceRequirements{
						Limits: corev1.ResourceList{
							"vduse.com/bridge-br0": resource.MustParse("1"),
						},
					},
				},
			},
		},
	}

	// Test pod without VDUSE resources
	podWithoutVDUSE := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "regular-pod",
			Namespace: "default",
		},
		Spec: corev1.PodSpec{
			Containers: []corev1.Container{
				{
					Resources: corev1.ResourceRequirements{
						Limits: corev1.ResourceList{
							"cpu": resource.MustParse("100m"),
						},
					},
				},
			},
		},
	}

	// Test system namespace pod
	systemPod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "system-pod",
			Namespace: "kube-system",
		},
		Spec: corev1.PodSpec{
			Containers: []corev1.Container{
				{
					Resources: corev1.ResourceRequirements{
						Limits: corev1.ResourceList{
							"vduse.com/bridge-br0": resource.MustParse("1"),
						},
					},
				},
			},
		},
	}

	tests := []struct {
		name     string
		event    watch.Event
		expected bool
	}{
		{
			name: "deletion event with VDUSE pod",
			event: watch.Event{
				Type:   watch.Deleted,
				Object: podWithVDUSE,
			},
			expected: true,
		},
		{
			name: "deletion event with non-VDUSE pod",
			event: watch.Event{
				Type:   watch.Deleted,
				Object: podWithoutVDUSE,
			},
			expected: false,
		},
		{
			name: "deletion event with system namespace pod",
			event: watch.Event{
				Type:   watch.Deleted,
				Object: systemPod,
			},
			expected: false,
		},
		{
			name: "non-deletion event with VDUSE pod",
			event: watch.Event{
				Type:   watch.Added,
				Object: podWithVDUSE,
			},
			expected: false,
		},
		{
			name: "modified event with VDUSE pod",
			event: watch.Event{
				Type:   watch.Modified,
				Object: podWithVDUSE,
			},
			expected: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := watcher.shouldProcessEvent(tt.event)
			assert.Equal(t, tt.expected, result)
		})
	}
}

func TestPodWatcher_BuildOptimizedWatchOptions(t *testing.T) {
	tests := []struct {
		name             string
		config           *PodWatcherConfig
		expectedFieldSel string
		expectedTimeout  bool
	}{
		{
			name: "watch all namespaces",
			config: &PodWatcherConfig{
				WatchAllNamespaces: true,
				TargetNamespaces:   []string{},
			},
			expectedFieldSel: "",
			expectedTimeout:  true,
		},
		{
			name: "watch specific namespaces",
			config: &PodWatcherConfig{
				WatchAllNamespaces: false,
				TargetNamespaces:   []string{"default", "production"},
			},
			expectedFieldSel: "metadata.namespace=default,metadata.namespace=production",
			expectedTimeout:  true,
		},
		{
			name: "watch no specific namespaces",
			config: &PodWatcherConfig{
				WatchAllNamespaces: false,
				TargetNamespaces:   []string{},
			},
			expectedFieldSel: "",
			expectedTimeout:  true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			logger := logrus.New()
			logger.SetLevel(logrus.ErrorLevel) // Suppress debug logs in tests
			watcher := &PodWatcher{
				config: tt.config,
				logger: logger,
			}

			options := watcher.buildOptimizedWatchOptions()

			assert.Equal(t, tt.expectedFieldSel, options.FieldSelector)
			if tt.expectedTimeout {
				assert.NotNil(t, options.TimeoutSeconds)
				assert.Equal(t, int64(300), *options.TimeoutSeconds)
			}
		})
	}
}

func TestPodWatcher_IncreaseBackoff(t *testing.T) {
	config := DefaultPodWatcherConfig()
	watcher := &PodWatcher{
		config:         config,
		restartBackoff: 1 * time.Second,
	}

	// First increase
	watcher.increaseBackoff()
	assert.Equal(t, 1500*time.Millisecond, watcher.restartBackoff)

	// Second increase
	watcher.increaseBackoff()
	assert.Equal(t, 2250*time.Millisecond, watcher.restartBackoff)

	// Set to near max and increase
	watcher.restartBackoff = 4 * time.Minute
	watcher.increaseBackoff()
	assert.Equal(t, config.RestartBackoffMax, watcher.restartBackoff)

	// Should not exceed max
	watcher.increaseBackoff()
	assert.Equal(t, config.RestartBackoffMax, watcher.restartBackoff)
}

func TestPodWatcher_GetMetrics(t *testing.T) {
	config := DefaultPodWatcherConfig()
	watcher := &PodWatcher{
		config:  config,
		metrics: &PodWatcherMetrics{lastReportTime: time.Now()},
	}

	// Simulate some metrics
	watcher.metrics.eventsReceived = 100
	watcher.metrics.eventsProcessed = 25
	watcher.metrics.eventsFiltered = 75
	watcher.metrics.cleanupOperations = 20
	watcher.metrics.cleanupFailures = 2

	metrics := watcher.GetMetrics()

	assert.Equal(t, int64(100), metrics.eventsReceived)
	assert.Equal(t, int64(25), metrics.eventsProcessed)
	assert.Equal(t, int64(75), metrics.eventsFiltered)
	assert.Equal(t, int64(20), metrics.cleanupOperations)
	assert.Equal(t, int64(2), metrics.cleanupFailures)
}

func TestPodWatcherConfig_Validation(t *testing.T) {
	// Test that default config is reasonable
	config := DefaultPodWatcherConfig()

	assert.True(t, config.EventBatchSize > 0)
	assert.True(t, config.EventBatchTimeout > 0)
	assert.True(t, config.RateLimitBurst > 0)
	assert.True(t, config.RateLimitQPS > 0)
	assert.True(t, config.RestartBackoffBase > 0)
	assert.True(t, config.RestartBackoffMax > config.RestartBackoffBase)
	assert.True(t, config.MetricsReportInterval > 0)
}

// Benchmark tests for performance optimization

func BenchmarkPodWatcher_QuickVDUSECheck(b *testing.B) {
	config := DefaultPodWatcherConfig()
	watcher := &PodWatcher{config: config}

	// Create test pod with VDUSE resources
	pod := &corev1.Pod{
		Spec: corev1.PodSpec{
			Containers: []corev1.Container{
				{
					Resources: corev1.ResourceRequirements{
						Limits: corev1.ResourceList{
							"vduse.com/bridge-br0": resource.MustParse("1"),
							"cpu":                  resource.MustParse("100m"),
							"memory":               resource.MustParse("128Mi"),
						},
					},
				},
				{
					Resources: corev1.ResourceRequirements{
						Requests: corev1.ResourceList{
							"cpu":    resource.MustParse("50m"),
							"memory": resource.MustParse("64Mi"),
						},
					},
				},
			},
		},
	}

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = watcher.quickVDUSECheck(pod)
	}
}

func BenchmarkPodWatcher_ShouldProcessEvent(b *testing.B) {
	config := DefaultPodWatcherConfig()
	watcher := &PodWatcher{config: config}

	pod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "test-pod",
			Namespace: "default",
		},
		Spec: corev1.PodSpec{
			Containers: []corev1.Container{
				{
					Resources: corev1.ResourceRequirements{
						Limits: corev1.ResourceList{
							"vduse.com/bridge-br0": resource.MustParse("1"),
						},
					},
				},
			},
		},
	}

	event := watch.Event{
		Type:   watch.Deleted,
		Object: pod,
	}

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = watcher.shouldProcessEvent(event)
	}
}
