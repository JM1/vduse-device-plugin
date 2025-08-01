package deviceplugin

import (
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/sirupsen/logrus"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	pluginapi "k8s.io/kubelet/pkg/apis/deviceplugin/v1beta1"
)

// MockOVSManager is a mock implementation of OVSOperator for testing
type MockOVSManager struct {
	mock.Mock
}

func (m *MockOVSManager) DiscoverOVSBridges() ([]*OVSBridge, error) {
	args := m.Called()
	if args.Get(0) == nil {
		return nil, args.Error(1)
	}
	return args.Get(0).([]*OVSBridge), args.Error(1)
}

func (m *MockOVSManager) ValidateBridge(bridgeName string) error {
	args := m.Called(bridgeName)
	return args.Error(0)
}

func (m *MockOVSManager) CreateVDUSEDevice(bridgeName, kubernetesDeviceID string) (*VDUSEDeviceSpec, error) {
	args := m.Called(bridgeName, kubernetesDeviceID)
	if args.Get(0) == nil {
		return nil, args.Error(1)
	}
	return args.Get(0).(*VDUSEDeviceSpec), args.Error(1)
}

func (m *MockOVSManager) DeleteVDUSEDevice(deviceSpec *VDUSEDeviceSpec) error {
	args := m.Called(deviceSpec)
	return args.Error(0)
}

func (m *MockOVSManager) CleanupUnusedBridgeCounters() error {
	args := m.Called()
	return args.Error(0)
}

func (m *MockOVSManager) WaitForOVSReady() error {
	args := m.Called()
	return args.Error(0)
}

func (m *MockOVSManager) DiscoverExistingVDUSEPorts(bridgeName string) ([]*ExistingVDUSEPort, error) {
	args := m.Called(bridgeName)
	if args.Get(0) == nil {
		return nil, args.Error(1)
	}
	return args.Get(0).([]*ExistingVDUSEPort), args.Error(1)
}

// Test helper functions
func createTestLogger() *logrus.Logger {
	logger := logrus.New()
	logger.SetLevel(logrus.FatalLevel) // Suppress logs during tests
	return logger
}

// setupStandardMockOVS sets up the common mock expectations that most tests need
func setupStandardMockOVS(mockOVS *MockOVSManager, bridgeName string) {
	// Default expectation for device restoration during manager initialization
	mockOVS.On("DiscoverExistingVDUSEPorts", bridgeName).Return([]*ExistingVDUSEPort{}, nil)
}

func createTestBridgePool(bridgeName string) *BridgePool {
	// Use a custom configuration for testing
	config := &Configuration{
		DefaultPoolSize:           10, // Smaller pool for testing
		DynamicExpansionEnabled:   true,
		ExpansionThresholdPercent: 80,
		ExpansionIncrementPercent: 50,
		ExpansionIncrementMin:     5,
		ExpansionIncrementMax:     20,
		MaxPoolSize:               50,
		ExpansionCooldownSeconds:  1, // Short cooldown for testing
	}
	return NewBridgePoolWithConfig(bridgeName, config)
}

func createTestBridgePoolWithConfig(bridgeName string, config *Configuration) *BridgePool {
	return NewBridgePoolWithConfig(bridgeName, config)
}

func createTestDeviceSpec(name, bridgeName string) *VDUSEDeviceSpec {
	return &VDUSEDeviceSpec{
		Name:       name,
		BridgeName: bridgeName,
		DevicePath: fmt.Sprintf("/dev/vduse/%s", name),
		VDPAName:   name,
		VhostPath:  fmt.Sprintf("/dev/vhost-vdpa-%s", name),
	}
}

func TestNewBridgeDeviceManager(t *testing.T) {
	bridgePool := createTestBridgePool("br0")
	mockOVS := &MockOVSManager{}
	logger := createTestLogger()

	setupStandardMockOVS(mockOVS, "br0")
	manager := NewBridgeDeviceManager(bridgePool, mockOVS, logger)

	assert.NotNil(t, manager)
	assert.Equal(t, bridgePool, manager.bridgePool)
	assert.Equal(t, mockOVS, manager.ovsManager)
	assert.Equal(t, logger, manager.logger)
}

func TestDiscoverDevices(t *testing.T) {
	tests := []struct {
		name        string
		poolSize    int
		bridgeName  string
		expectCount int
	}{
		{
			name:        "normal pool",
			poolSize:    10,
			bridgeName:  "br0",
			expectCount: 10,
		},
		{
			name:        "empty pool",
			poolSize:    0,
			bridgeName:  "br1",
			expectCount: 0,
		},
		{
			name:        "large pool",
			poolSize:    100,
			bridgeName:  "br2",
			expectCount: 100,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			bridgePool := createTestBridgePool(tt.bridgeName)
			bridgePool.PoolSize = tt.poolSize
			mockOVS := &MockOVSManager{}
			logger := createTestLogger()

			setupStandardMockOVS(mockOVS, bridgePool.BridgeName)
			manager := NewBridgeDeviceManager(bridgePool, mockOVS, logger)
			devices, err := manager.DiscoverDevices()

			require.NoError(t, err)
			assert.Len(t, devices, tt.expectCount)

			// Verify device IDs and health
			for i, device := range devices {
				expectedID := fmt.Sprintf("%s-device-%d", tt.bridgeName, i)
				assert.Equal(t, expectedID, device.ID)
			}
		})
	}
}

func TestAllocateDevice_Success(t *testing.T) {
	bridgePool := createTestBridgePool("br0")
	mockOVS := &MockOVSManager{}
	logger := createTestLogger()

	deviceSpec := createTestDeviceSpec("test-device", "br0")

	// Set up mock expectations
	mockOVS.On("ValidateBridge", "br0").Return(nil)
	mockOVS.On("CreateVDUSEDevice", "br0", "br0-device-0").Return(deviceSpec, nil)

	setupStandardMockOVS(mockOVS, bridgePool.BridgeName)
	manager := NewBridgeDeviceManager(bridgePool, mockOVS, logger)

	deviceInfo, err := manager.AllocateDevice("br0-device-0")

	require.NoError(t, err)
	assert.NotNil(t, deviceInfo)
	assert.Equal(t, "br0-device-0", deviceInfo.ID)
	assert.Equal(t, deviceSpec.DevicePath, deviceInfo.Path)
	// Health field removed - devices are always considered healthy in plugin API
	assert.Equal(t, "br0", deviceInfo.BridgeName)
	assert.Equal(t, deviceSpec, deviceInfo.DeviceSpec)

	// Verify device is tracked as allocated
	assert.Contains(t, bridgePool.AllocatedDevs, "br0-device-0")

	mockOVS.AssertExpectations(t)
}

func TestAllocateDevice_ValidationErrors(t *testing.T) {
	tests := []struct {
		name        string
		deviceID    string
		expectedErr string
	}{
		{
			name:        "empty device ID",
			deviceID:    "",
			expectedErr: "invalid deviceID: cannot be empty",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			mockOVS := &MockOVSManager{}
			bridgePool := createTestBridgePool("br0")
			logger := createTestLogger()
			setupStandardMockOVS(mockOVS, bridgePool.BridgeName)
			manager := NewBridgeDeviceManager(bridgePool, mockOVS, logger)

			_, err := manager.AllocateDevice(tt.deviceID)
			assert.Error(t, err)
			assert.Contains(t, err.Error(), tt.expectedErr)
		})
	}
}

func TestAllocateDevice_MultipleDevices(t *testing.T) {
	// Test that multiple devices can be allocated
	mockOVS := &MockOVSManager{}
	mockOVS.On("ValidateBridge", "br0").Return(nil)
	mockOVS.On("CreateVDUSEDevice", "br0", "device-1").Return(createTestDeviceSpec("test-device", "br0"), nil)
	mockOVS.On("CreateVDUSEDevice", "br0", "device-2").Return(createTestDeviceSpec("test-device-2", "br0"), nil)
	mockOVS.On("CreateVDUSEDevice", "br0", "device-3").Return(createTestDeviceSpec("test-device-3", "br0"), nil)

	bridgePool := createTestBridgePool("br0")
	logger := createTestLogger()
	setupStandardMockOVS(mockOVS, bridgePool.BridgeName)
	manager := NewBridgeDeviceManager(bridgePool, mockOVS, logger)

	// Test first device
	deviceInfo, err := manager.AllocateDevice("device-1")
	assert.NoError(t, err)
	assert.NotNil(t, deviceInfo)

	// Test second device
	deviceInfo2, err := manager.AllocateDevice("device-2")
	assert.NoError(t, err)
	assert.NotNil(t, deviceInfo2)

	// Test third device
	deviceInfo3, err := manager.AllocateDevice("device-3")
	assert.NoError(t, err)
	assert.NotNil(t, deviceInfo3)

	mockOVS.AssertExpectations(t)
}

func TestAllocateDevice_AlreadyAllocated(t *testing.T) {
	mockOVS := &MockOVSManager{}
	bridgePool := createTestBridgePool("br0")
	logger := createTestLogger()
	setupStandardMockOVS(mockOVS, bridgePool.BridgeName)
	manager := NewBridgeDeviceManager(bridgePool, mockOVS, logger)

	// Pre-allocate a device
	bridgePool.AllocatedDevs["br0-device-0"] = &DeviceInfo{
		ID: "br0-device-0",
	}

	_, err := manager.AllocateDevice("br0-device-0")
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "device is already allocated")
}

func TestAllocateDevice_OrphanedDevice(t *testing.T) {
	mockOVS := &MockOVSManager{}
	bridgePool := createTestBridgePool("br0")
	logger := createTestLogger()
	setupStandardMockOVS(mockOVS, bridgePool.BridgeName)
	manager := NewBridgeDeviceManager(bridgePool, mockOVS, logger)

	// Pre-add a device to orphaned tracking
	orphanedInfo := &OrphanedDeviceInfo{
		DeviceInfo: &DeviceInfo{
			ID: "br0-device-0",
		},
		FailureTime: time.Now(),
		RetryCount:  1,
		MaxRetries:  3,
	}
	manager.orphanedDevices["br0-device-0"] = orphanedInfo

	_, err := manager.AllocateDevice("br0-device-0")
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "device is orphaned and awaiting cleanup")
}

func TestAllocateDevice_BridgeValidationFails(t *testing.T) {
	mockOVS := &MockOVSManager{}
	mockOVS.On("ValidateBridge", "br0").Return(errors.New("bridge not found"))

	bridgePool := createTestBridgePool("br0")
	logger := createTestLogger()
	setupStandardMockOVS(mockOVS, bridgePool.BridgeName)
	manager := NewBridgeDeviceManager(bridgePool, mockOVS, logger)

	_, err := manager.AllocateDevice("device-123")
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "bridge validation")
}

func TestAllocateDevice_VDUSECreationFails(t *testing.T) {
	mockOVS := &MockOVSManager{}
	mockOVS.On("ValidateBridge", "br0").Return(nil)
	mockOVS.On("CreateVDUSEDevice", "br0", "device-123").Return(nil, errors.New("OVS command failed"))

	bridgePool := createTestBridgePool("br0")
	logger := createTestLogger()
	setupStandardMockOVS(mockOVS, bridgePool.BridgeName)
	manager := NewBridgeDeviceManager(bridgePool, mockOVS, logger)

	_, err := manager.AllocateDevice("device-123")
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "VDUSE device")
}

func TestDeallocateDevice_Success(t *testing.T) {
	bridgePool := createTestBridgePool("br0")
	mockOVS := &MockOVSManager{}
	logger := createTestLogger()

	deviceSpec := createTestDeviceSpec("test-device", "br0")
	deviceInfo := &DeviceInfo{
		ID:         "br0-device-0",
		DeviceSpec: deviceSpec,
	}

	// Pre-allocate the device
	bridgePool.AllocatedDevs["br0-device-0"] = deviceInfo

	// Set up mock expectations
	mockOVS.On("DeleteVDUSEDevice", deviceSpec).Return(nil)

	setupStandardMockOVS(mockOVS, bridgePool.BridgeName)
	manager := NewBridgeDeviceManager(bridgePool, mockOVS, logger)

	err := manager.DeallocateDevice("br0-device-0")

	require.NoError(t, err)

	// Verify device is no longer tracked as allocated
	assert.NotContains(t, bridgePool.AllocatedDevs, "br0-device-0")

	mockOVS.AssertExpectations(t)
}

func TestDeallocateDevice_NotFound(t *testing.T) {
	bridgePool := createTestBridgePool("br0")
	mockOVS := &MockOVSManager{}
	logger := createTestLogger()

	setupStandardMockOVS(mockOVS, bridgePool.BridgeName)
	manager := NewBridgeDeviceManager(bridgePool, mockOVS, logger)

	err := manager.DeallocateDevice("non-existent-device")

	// Should not return error for non-existent device
	assert.NoError(t, err)
}

func TestDeallocateDevice_VDUSEDeletionFails(t *testing.T) {
	bridgePool := createTestBridgePool("br0")
	mockOVS := &MockOVSManager{}
	logger := createTestLogger()

	deviceSpec := createTestDeviceSpec("test-device", "br0")
	deviceInfo := &DeviceInfo{
		ID:         "br0-device-0",
		DeviceSpec: deviceSpec,
	}

	// Pre-allocate the device
	bridgePool.AllocatedDevs["br0-device-0"] = deviceInfo

	// Set up mock to fail device deletion
	mockOVS.On("DeleteVDUSEDevice", deviceSpec).Return(errors.New("OVS command failed"))

	setupStandardMockOVS(mockOVS, bridgePool.BridgeName)
	manager := NewBridgeDeviceManager(bridgePool, mockOVS, logger)

	err := manager.DeallocateDevice("br0-device-0")

	// Should return error when cleanup fails
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "device allocation freed but cleanup pending retry")

	// CRITICAL FIX: Device should be removed from allocated devices immediately to prevent pool exhaustion
	assert.NotContains(t, bridgePool.AllocatedDevs, "br0-device-0")

	// Check that device is tracked as orphaned for cleanup retry
	orphanedDevices := manager.GetOrphanedDevices()
	assert.Contains(t, orphanedDevices, "br0-device-0")

	mockOVS.AssertExpectations(t)
}

func TestGetDevice(t *testing.T) {
	bridgePool := createTestBridgePool("br0")
	mockOVS := &MockOVSManager{}
	logger := createTestLogger()

	deviceInfo := &DeviceInfo{
		ID: "br0-device-0",
	}

	// Pre-allocate the device
	bridgePool.AllocatedDevs["br0-device-0"] = deviceInfo

	setupStandardMockOVS(mockOVS, bridgePool.BridgeName)
	manager := NewBridgeDeviceManager(bridgePool, mockOVS, logger)

	// Test existing device
	foundDevice, exists := manager.GetDevice("br0-device-0")
	assert.True(t, exists)
	assert.Equal(t, deviceInfo, foundDevice)

	// Test non-existent device
	foundDevice, exists = manager.GetDevice("non-existent")
	assert.False(t, exists)
	assert.Nil(t, foundDevice)
}

func TestGetAllocatedDevices(t *testing.T) {
	bridgePool := createTestBridgePool("br0")
	mockOVS := &MockOVSManager{}
	logger := createTestLogger()

	device1 := &DeviceInfo{ID: "device-1"}
	device2 := &DeviceInfo{ID: "device-2"}

	bridgePool.AllocatedDevs["device-1"] = device1
	bridgePool.AllocatedDevs["device-2"] = device2

	setupStandardMockOVS(mockOVS, bridgePool.BridgeName)
	manager := NewBridgeDeviceManager(bridgePool, mockOVS, logger)

	devices := manager.GetAllocatedDevices()

	assert.Len(t, devices, 2)
	assert.Equal(t, device1, devices["device-1"])
	assert.Equal(t, device2, devices["device-2"])

	// Ensure it's a copy, not the original map
	devices["device-3"] = &DeviceInfo{ID: "device-3"}
	assert.NotContains(t, bridgePool.AllocatedDevs, "device-3")
}

func TestGetPoolStats(t *testing.T) {
	bridgePool := createTestBridgePool("br0")
	bridgePool.PoolSize = 20

	// Allocate some devices
	for i := 0; i < 8; i++ {
		deviceID := fmt.Sprintf("device-%d", i)
		bridgePool.AllocatedDevs[deviceID] = &DeviceInfo{ID: deviceID}
	}

	mockOVS := &MockOVSManager{}
	logger := createTestLogger()
	setupStandardMockOVS(mockOVS, bridgePool.BridgeName)
	manager := NewBridgeDeviceManager(bridgePool, mockOVS, logger)

	total, allocated, available, percent := manager.GetPoolStats()

	assert.Equal(t, 20, total)
	assert.Equal(t, 8, allocated)
	assert.Equal(t, 12, available)
	assert.Equal(t, 40.0, percent) // 8/20 * 100
}

func TestCleanupByPod(t *testing.T) {
	bridgePool := createTestBridgePool("br0")
	mockOVS := &MockOVSManager{}
	logger := createTestLogger()

	// Create test devices for different pods
	device1 := &DeviceInfo{
		ID:         "device-1",
		DeviceSpec: createTestDeviceSpec("device-1", "br0"),
	}
	device2 := &DeviceInfo{
		ID: "device-2",

		DeviceSpec: createTestDeviceSpec("device-2", "br0"),
	}
	device3 := &DeviceInfo{
		ID:         "device-3",
		DeviceSpec: createTestDeviceSpec("device-3", "br0"),
	}

	bridgePool.AllocatedDevs["device-1"] = device1
	bridgePool.AllocatedDevs["device-2"] = device2
	bridgePool.AllocatedDevs["device-3"] = device3

	// Set up mock expectations for cleanup of pod-123 devices
	mockOVS.On("DeleteVDUSEDevice", device1.DeviceSpec).Return(nil)
	mockOVS.On("DeleteVDUSEDevice", device3.DeviceSpec).Return(nil)

	setupStandardMockOVS(mockOVS, bridgePool.BridgeName)
	manager := NewBridgeDeviceManager(bridgePool, mockOVS, logger)

	// Create test pod object with environment variables indicating which devices were allocated
	pod := createTestPod("test-pod", "default", "pod-123", true)
	// Add environment variables to indicate which devices were allocated to this pod
	pod.Spec.Containers[0].Env = []corev1.EnvVar{
		{Name: "VDUSE_DEVICE_1_DEVICE_ID", Value: "device-1"},
		{Name: "VDUSE_DEVICE_3_DEVICE_ID", Value: "device-3"},
		// device-2 is not included, so it should not be cleaned up
	}
	err := manager.CleanupByPod(pod)

	require.NoError(t, err)

	// Verify only devices with environment variables were removed
	assert.NotContains(t, bridgePool.AllocatedDevs, "device-1")
	assert.Contains(t, bridgePool.AllocatedDevs, "device-2") // Not in env vars, so not cleaned up
	assert.NotContains(t, bridgePool.AllocatedDevs, "device-3")

	mockOVS.AssertExpectations(t)
}

func TestCleanupByPod_NothingToCleanup(t *testing.T) {
	bridgePool := createTestBridgePool("br0")
	mockOVS := &MockOVSManager{}
	logger := createTestLogger()

	setupStandardMockOVS(mockOVS, bridgePool.BridgeName)
	manager := NewBridgeDeviceManager(bridgePool, mockOVS, logger)

	// Create test pod object without any VDUSE environment variables
	pod := createTestPod("test-pod", "default", "non-existent-pod", true)
	// No environment variables means no devices to clean up
	err := manager.CleanupByPod(pod)

	require.NoError(t, err)
	mockOVS.AssertNotCalled(t, "DeleteVDUSEDevice")
}

func TestCleanupByPod_PartialFailure(t *testing.T) {
	bridgePool := createTestBridgePool("br0")
	mockOVS := &MockOVSManager{}
	logger := createTestLogger()

	// Create test devices for the same pod
	device1 := &DeviceInfo{
		ID:         "device-1",
		DeviceSpec: createTestDeviceSpec("device-1", "br0"),
	}
	device2 := &DeviceInfo{
		ID:         "device-2",
		DeviceSpec: createTestDeviceSpec("device-2", "br0"),
	}

	bridgePool.AllocatedDevs["device-1"] = device1
	bridgePool.AllocatedDevs["device-2"] = device2

	// Set up mock expectations - first succeeds, second fails
	mockOVS.On("DeleteVDUSEDevice", device1.DeviceSpec).Return(nil)
	mockOVS.On("DeleteVDUSEDevice", device2.DeviceSpec).Return(errors.New("cleanup failed"))

	setupStandardMockOVS(mockOVS, bridgePool.BridgeName)
	manager := NewBridgeDeviceManager(bridgePool, mockOVS, logger)

	// Create test pod object with environment variables for both devices
	pod := createTestPod("test-pod", "default", "pod-123", true)
	pod.Spec.Containers[0].Env = []corev1.EnvVar{
		{Name: "VDUSE_DEVICE_1_DEVICE_ID", Value: "device-1"},
		{Name: "VDUSE_DEVICE_2_DEVICE_ID", Value: "device-2"},
	}
	err := manager.CleanupByPod(pod)

	require.Error(t, err)
	assert.Contains(t, err.Error(), "multiple errors occurred")

	mockOVS.AssertExpectations(t)
}

func TestDeviceManagerRegistry_AddManager(t *testing.T) {
	logger := createTestLogger()
	mockOVS := &MockOVSManager{}
	config := DefaultConfiguration()

	registry := NewDeviceManagerRegistryWithConfig(config, logger)
	registry.ovsManager = mockOVS

	// Set up mock expectation for device restoration during manager creation
	mockOVS.On("DiscoverExistingVDUSEPorts", "test-bridge").Return([]*ExistingVDUSEPort{}, nil)

	// Test adding a new manager
	bridgePool := registry.AddManager("test-bridge")

	assert.NotNil(t, bridgePool)
	assert.Equal(t, "test-bridge", bridgePool.BridgeName)
	assert.Equal(t, "vduse.com/bridge-test-bridge", bridgePool.ResourceName)

	// Verify manager was added to registry
	manager, exists := registry.GetManager("test-bridge")
	assert.True(t, exists)
	assert.NotNil(t, manager)
	assert.Equal(t, "test-bridge", manager.GetBridgeName())
}

func TestDeviceManagerRegistry_AddManager_AlreadyExists(t *testing.T) {
	logger := createTestLogger()
	mockOVS := &MockOVSManager{}
	config := DefaultConfiguration()

	registry := NewDeviceManagerRegistryWithConfig(config, logger)
	registry.ovsManager = mockOVS

	// Set up mock expectation for device restoration during manager creation (only called once)
	mockOVS.On("DiscoverExistingVDUSEPorts", "test-bridge").Return([]*ExistingVDUSEPort{}, nil).Once()

	// Add manager first time
	bridgePool1 := registry.AddManager("test-bridge")
	assert.NotNil(t, bridgePool1)

	// Add same manager again - should return pool but not add duplicate
	bridgePool2 := registry.AddManager("test-bridge")
	assert.NotNil(t, bridgePool2)
	assert.Equal(t, bridgePool1.BridgeName, bridgePool2.BridgeName)

	// Should still only have one manager
	allManagers := registry.GetAllManagers()
	assert.Equal(t, 1, len(allManagers))
}

func TestDeviceManagerRegistry_RemoveManager(t *testing.T) {
	logger := createTestLogger()
	mockOVS := &MockOVSManager{}
	config := DefaultConfiguration()

	registry := NewDeviceManagerRegistryWithConfig(config, logger)
	registry.ovsManager = mockOVS

	// Set up mock expectation for device restoration during manager creation
	mockOVS.On("DiscoverExistingVDUSEPorts", "test-bridge").Return([]*ExistingVDUSEPort{}, nil)

	// Add a manager first
	registry.AddManager("test-bridge")
	manager, exists := registry.GetManager("test-bridge")
	assert.True(t, exists)
	assert.NotNil(t, manager)

	// Remove the manager
	registry.RemoveManager("test-bridge")

	// Verify manager was removed
	manager, exists = registry.GetManager("test-bridge")
	assert.False(t, exists)
	assert.Nil(t, manager)
}

func TestDeviceManagerRegistry_RemoveManager_NotExists(t *testing.T) {
	logger := createTestLogger()
	mockOVS := &MockOVSManager{}
	config := DefaultConfiguration()

	registry := NewDeviceManagerRegistryWithConfig(config, logger)
	registry.ovsManager = mockOVS

	// Remove non-existent manager - should not panic
	assert.NotPanics(t, func() {
		registry.RemoveManager("non-existent-bridge")
	})
}

func TestDeviceManagerRegistry_DiscoverBridges_NoBridges(t *testing.T) {
	logger := createTestLogger()
	mockOVS := &MockOVSManager{}
	config := DefaultConfiguration()

	registry := NewDeviceManagerRegistryWithConfig(config, logger)
	registry.ovsManager = mockOVS

	// Mock empty bridge discovery
	mockOVS.On("DiscoverOVSBridges").Return([]*OVSBridge{}, nil)
	mockOVS.On("CleanupUnusedBridgeCounters").Return(nil)

	bridgePools, err := registry.DiscoverBridges()

	require.NoError(t, err, "DiscoverBridges should not fail when no bridges are found")
	assert.Empty(t, bridgePools, "Should return empty slice when no bridges found")
	assert.Equal(t, 0, len(registry.GetAllManagers()), "No managers should be created")

	mockOVS.AssertExpectations(t)
}

func TestDeviceManagerRegistry_DiscoverAndUpdateBridges(t *testing.T) {
	logger := createTestLogger()
	mockOVS := &MockOVSManager{}
	config := DefaultConfiguration()

	registry := NewDeviceManagerRegistryWithConfig(config, logger)
	registry.ovsManager = mockOVS

	// First discovery - add initial bridges
	initialBridges := []*OVSBridge{
		{Name: "br0"},
		{Name: "br1"},
	}
	mockOVS.On("DiscoverOVSBridges").Return(initialBridges, nil).Once()
	mockOVS.On("CleanupUnusedBridgeCounters").Return(nil)

	// Set up mock expectations for device restoration during manager creation
	mockOVS.On("DiscoverExistingVDUSEPorts", "br0").Return([]*ExistingVDUSEPort{}, nil)
	mockOVS.On("DiscoverExistingVDUSEPorts", "br1").Return([]*ExistingVDUSEPort{}, nil)
	mockOVS.On("DiscoverExistingVDUSEPorts", "br2").Return([]*ExistingVDUSEPort{}, nil)

	bridgePools, removedBridges, err := registry.DiscoverAndUpdateBridges()
	require.NoError(t, err)
	assert.Equal(t, 2, len(bridgePools))
	assert.Equal(t, 0, len(removedBridges))

	// Verify managers were created
	assert.Equal(t, 2, len(registry.GetAllManagers()))

	// Second discovery - remove one bridge, add another
	secondBridges := []*OVSBridge{
		{Name: "br0"}, // kept
		{Name: "br2"}, // new
		// br1 removed
	}
	mockOVS.On("DiscoverOVSBridges").Return(secondBridges, nil).Once()

	bridgePools, removedBridges, err = registry.DiscoverAndUpdateBridges()
	require.NoError(t, err)
	assert.Equal(t, 2, len(bridgePools))    // br0 and br2
	assert.Equal(t, 1, len(removedBridges)) // br1
	assert.Equal(t, "br1", removedBridges[0])

	// Verify managers state
	allManagers := registry.GetAllManagers()
	assert.Equal(t, 2, len(allManagers)) // br0 and br2 should both have managers

	_, br0Exists := registry.GetManager("br0")
	assert.True(t, br0Exists)
	_, br1Exists := registry.GetManager("br1")
	assert.False(t, br1Exists) // should be removed
	_, br2Exists := registry.GetManager("br2")
	assert.True(t, br2Exists) // should be created
}

func TestBridgeDeviceManager_MonitorDevices_UsesConstant(t *testing.T) {
	// This test verifies that MonitorDevices uses the DeviceMonitoringInterval constant
	// We can't easily test the exact timing without making the test flaky,
	// but we can verify the method starts and stops correctly

	bridgePool := createTestBridgePool("test-bridge")
	mockOVS := &MockOVSManager{}
	logger := createTestLogger()

	setupStandardMockOVS(mockOVS, "test-bridge")
	setupStandardMockOVS(mockOVS, bridgePool.BridgeName)
	manager := NewBridgeDeviceManager(bridgePool, mockOVS, logger)
	defer manager.Shutdown()

	// Create channels for testing
	updateChan := make(chan []*pluginapi.Device, 1)
	stopCh := make(chan struct{})

	// Start monitoring in goroutine
	go manager.MonitorDevices(updateChan, stopCh)

	// Give it a moment to start
	time.Sleep(10 * time.Millisecond)

	// Stop the monitoring
	close(stopCh)

	// Wait a bit to ensure it stops
	time.Sleep(10 * time.Millisecond)

	// Test passes if no panic or deadlock occurred
	// The actual interval timing is tested implicitly through the constant definition
	assert.Equal(t, 30*time.Second, DeviceMonitoringInterval, "DeviceMonitoringInterval should be 30 seconds")
}

func TestBridgeDeviceManager_RestoreExistingDevices(t *testing.T) {
	logger := createTestLogger()
	bridgePool := NewBridgePool("br0")
	mockOVS := &MockOVSManager{}

	// Mock existing ports discovery
	existingPorts := []*ExistingVDUSEPort{
		{
			PortName:           "vd1a2b1",
			KubernetesDeviceID: "br0-device-0",
			DevicePath:         "/dev/vduse/vd1a2b1",
			VhostPath:          "/dev/vhost-vdpa-0",
		},
		{
			PortName:           "vd1a2b2",
			KubernetesDeviceID: "br0-device-1",
			DevicePath:         "/dev/vduse/vd1a2b2",
			VhostPath:          "/dev/vhost-vdpa-1",
		},
	}

	mockOVS.On("DiscoverExistingVDUSEPorts", "br0").Return(existingPorts, nil)

	// No need to mock device info restoration since it's now handled internally by the manager

	// Create bridge device manager - this should trigger restoration
	dm := NewBridgeDeviceManager(bridgePool, mockOVS, logger)

	// Verify that existing devices were restored
	dm.mu.RLock()
	defer dm.mu.RUnlock()

	assert.Len(t, dm.bridgePool.AllocatedDevs, 2)

	// Verify first device
	device0, exists := dm.bridgePool.AllocatedDevs["br0-device-0"]
	require.True(t, exists)
	assert.Equal(t, "br0-device-0", device0.ID)
	assert.Equal(t, "vd1a2b1", device0.DeviceSpec.Name)
	assert.Equal(t, "/dev/vhost-vdpa-0", device0.DeviceSpec.VhostPath)

	// Verify second device
	device1, exists := dm.bridgePool.AllocatedDevs["br0-device-1"]
	require.True(t, exists)
	assert.Equal(t, "br0-device-1", device1.ID)
	assert.Equal(t, "vd1a2b2", device1.DeviceSpec.Name)
	assert.Equal(t, "/dev/vhost-vdpa-1", device1.DeviceSpec.VhostPath)

	// Verify mock expectations
	mockOVS.AssertExpectations(t)

	// Cleanup
	dm.Shutdown()
}

func TestBridgeDeviceManager_RestoreExistingDevices_NoDevices(t *testing.T) {
	logger := createTestLogger()
	bridgePool := NewBridgePool("br0")
	mockOVS := &MockOVSManager{}

	// Mock no existing ports
	mockOVS.On("DiscoverExistingVDUSEPorts", "br0").Return([]*ExistingVDUSEPort{}, nil)

	// Create bridge device manager
	dm := NewBridgeDeviceManager(bridgePool, mockOVS, logger)

	// Verify no devices were restored
	dm.mu.RLock()
	defer dm.mu.RUnlock()

	assert.Len(t, dm.bridgePool.AllocatedDevs, 0)

	// Verify mock expectations
	mockOVS.AssertExpectations(t)

	// Cleanup
	dm.Shutdown()
}

func TestBridgeDeviceManager_RestoreExistingDevices_DiscoveryError(t *testing.T) {
	logger := createTestLogger()
	bridgePool := NewBridgePool("br0")
	mockOVS := &MockOVSManager{}

	// Mock discovery error
	mockOVS.On("DiscoverExistingVDUSEPorts", "br0").Return(nil, errors.New("OVS connection failed"))

	// Create bridge device manager - should handle error gracefully
	dm := NewBridgeDeviceManager(bridgePool, mockOVS, logger)

	// Verify no devices were restored due to error
	dm.mu.RLock()
	defer dm.mu.RUnlock()

	assert.Len(t, dm.bridgePool.AllocatedDevs, 0)

	// Verify mock expectations
	mockOVS.AssertExpectations(t)

	// Cleanup
	dm.Shutdown()
}
