package deviceplugin

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/sirupsen/logrus"
	corev1 "k8s.io/api/core/v1"
	pluginapi "k8s.io/kubelet/pkg/apis/deviceplugin/v1beta1"
)

// OVSOperator defines the interface for OVS operations
type OVSOperator interface {
	DiscoverOVSBridges() ([]*OVSBridge, error)
	ValidateBridge(bridgeName string) error
	CreateVDUSEDevice(bridgeName, kubernetesDeviceID string) (*VDUSEDeviceSpec, error)
	DeleteVDUSEDevice(deviceSpec *VDUSEDeviceSpec) error
	CleanupUnusedBridgeCounters() error
	WaitForOVSReady() error
	DiscoverExistingVDUSEPorts(bridgeName string) ([]*ExistingVDUSEPort, error)
}

// BridgeDeviceManager manages VDUSE devices for a specific OVS bridge
type BridgeDeviceManager struct {
	bridgePool *BridgePool
	ovsManager OVSOperator
	mu         sync.RWMutex
	logger     *logrus.Logger
	errHandler *ErrorHandler
	stdErrors  *StandardErrors
	// Add cleanup cancellation context
	cleanupCtx    context.Context
	cleanupCancel context.CancelFunc
	// Track orphaned devices separately (completely separate from AllocatedDevs)
	orphanedDevices map[string]*OrphanedDeviceInfo
}

// OrphanedDeviceInfo tracks devices that failed cleanup with retry metadata
type OrphanedDeviceInfo struct {
	DeviceInfo    *DeviceInfo
	FailureTime   time.Time
	RetryCount    int
	LastRetryTime time.Time
	MaxRetries    int
}

// NewBridgeDeviceManager creates a new bridge device manager
func NewBridgeDeviceManager(bridgePool *BridgePool, ovsManager OVSOperator, logger *logrus.Logger) *BridgeDeviceManager {
	cleanupCtx, cleanupCancel := context.WithCancel(context.Background())
	dm := &BridgeDeviceManager{
		bridgePool:      bridgePool,
		ovsManager:      ovsManager,
		logger:          logger,
		errHandler:      NewErrorHandler(logger, "BridgeDeviceManager"),
		stdErrors:       NewStandardErrors(),
		cleanupCtx:      cleanupCtx,
		cleanupCancel:   cleanupCancel,
		orphanedDevices: make(map[string]*OrphanedDeviceInfo),
	}

	// Restore existing devices from OVS bridge state
	dm.restoreExistingDevices()

	// Start periodic cleanup of permanently failed orphaned devices
	go dm.periodicOrphanCleanup()

	return dm
}

// restoreExistingDevices discovers and restores existing VDUSE devices from the OVS bridge
func (dm *BridgeDeviceManager) restoreExistingDevices() {
	dm.logger.Infof("Restoring existing devices for bridge %s", dm.bridgePool.BridgeName)

	existingPorts, err := dm.ovsManager.DiscoverExistingVDUSEPorts(dm.bridgePool.BridgeName)
	if err != nil {
		dm.logger.WithError(err).Errorf("Failed to discover existing VDUSE ports on bridge %s", dm.bridgePool.BridgeName)
		return
	}

	if len(existingPorts) == 0 {
		dm.logger.Infof("No existing VDUSE devices found on bridge %s", dm.bridgePool.BridgeName)
		return
	}

	dm.mu.Lock()
	defer dm.mu.Unlock()

	restoredCount := 0
	for _, existingPort := range existingPorts {
		// Check if this device ID is already in our allocated devices (shouldn't happen, but be safe)
		if _, exists := dm.bridgePool.AllocatedDevs[existingPort.KubernetesDeviceID]; exists {
			dm.logger.Warnf("Device %s already exists in allocated devices, skipping restoration", existingPort.KubernetesDeviceID)
			continue
		}

		// Restore the device info
		deviceInfo := dm.restoreDeviceInfo(existingPort)

		// Add to allocated devices
		dm.bridgePool.AllocatedDevs[existingPort.KubernetesDeviceID] = deviceInfo
		restoredCount++

		dm.logger.Infof("Restored device %s (VDUSE: %s, vhost: %s) to allocated devices",
			existingPort.KubernetesDeviceID, existingPort.PortName, existingPort.VhostPath)
	}

	dm.logger.Infof("Successfully restored %d existing devices for bridge %s", restoredCount, dm.bridgePool.BridgeName)
}

// restoreDeviceInfo creates a DeviceInfo from an existing VDUSE port
func (dm *BridgeDeviceManager) restoreDeviceInfo(existingPort *ExistingVDUSEPort) *DeviceInfo {
	deviceSpec := &VDUSEDeviceSpec{
		Name:       existingPort.PortName,
		BridgeName: dm.bridgePool.BridgeName,
		DevicePath: existingPort.DevicePath,
		VDPAName:   existingPort.PortName,
		VhostPath:  existingPort.VhostPath,
	}

	deviceInfo := &DeviceInfo{
		ID:         existingPort.KubernetesDeviceID,
		Path:       existingPort.DevicePath,
		BridgeName: dm.bridgePool.BridgeName,
		DeviceSpec: deviceSpec,
	}

	return deviceInfo
}

// DiscoverDevices returns virtual devices for this bridge pool
func (dm *BridgeDeviceManager) DiscoverDevices() ([]*pluginapi.Device, error) {
	dm.mu.Lock()
	defer dm.mu.Unlock()

	dm.logger.Debugf("Discovering devices for bridge %s", dm.bridgePool.BridgeName)

	var devices []*pluginapi.Device

	// Generate virtual devices for this bridge pool
	for i := 0; i < dm.bridgePool.PoolSize; i++ {
		deviceID := fmt.Sprintf("%s-device-%d", dm.bridgePool.BridgeName, i)

		devices = append(devices, &pluginapi.Device{
			ID:     deviceID,
			Health: DeviceHealthy,
		})
	}

	// Include orphaned devices that are outside the regular pool range
	// These might be from previous configurations with larger pool sizes
	for deviceID := range dm.orphanedDevices {
		// Check if this device ID is outside the current pool range
		if !dm.isDeviceInPool(deviceID) {
			devices = append(devices, &pluginapi.Device{
				ID:     deviceID,
				Health: DeviceHealthy,
			})
		}
	}

	dm.logger.Infof("Discovered %d VDUSE devices for bridge %s",
		len(devices), dm.bridgePool.BridgeName)
	return devices, nil
}

// isDeviceInPool checks if a device ID is within the current pool range
func (dm *BridgeDeviceManager) isDeviceInPool(deviceID string) bool {
	expectedPrefix := fmt.Sprintf("%s-device-", dm.bridgePool.BridgeName)
	if !strings.HasPrefix(deviceID, expectedPrefix) {
		return false
	}

	indexStr := strings.TrimPrefix(deviceID, expectedPrefix)
	deviceIndex, err := strconv.Atoi(indexStr)
	if err != nil {
		return false
	}

	return deviceIndex >= 0 && deviceIndex < dm.bridgePool.PoolSize
}

// AllocateDevice allocates a device by creating a real VDUSE device in OVS
func (dm *BridgeDeviceManager) AllocateDevice(deviceID string) (*DeviceInfo, error) {
	dm.mu.Lock()
	defer dm.mu.Unlock()

	// Input validation with standardized errors
	if deviceID == "" {
		return nil, dm.errHandler.HandleAndReturn(
			dm.stdErrors.ValidationError("deviceID", "cannot be empty"))
	}

	// Check if device is already allocated
	if _, exists := dm.bridgePool.AllocatedDevs[deviceID]; exists {
		return nil, dm.errHandler.HandleAndReturn(
			dm.stdErrors.ResourceError(deviceID, "allocate",
				fmt.Errorf("device is already allocated")))
	}

	// Check if device is orphaned (waiting for cleanup)
	if orphanedDevice, exists := dm.orphanedDevices[deviceID]; exists {
		return nil, dm.errHandler.HandleAndReturn(
			dm.stdErrors.ResourceError(deviceID, "allocate",
				fmt.Errorf("device is orphaned and awaiting cleanup (failed at %v)", orphanedDevice.FailureTime)))
	}

	dm.logger.Infof("Allocating device %s", deviceID)

	// Validate bridge exists
	if err := dm.ovsManager.ValidateBridge(dm.bridgePool.BridgeName); err != nil {
		return nil, dm.errHandler.HandleAndReturn(
			dm.stdErrors.SystemError("bridge validation", err))
	}

	// Create VDUSE device in OVS
	deviceSpec, err := dm.ovsManager.CreateVDUSEDevice(dm.bridgePool.BridgeName, deviceID)
	if err != nil {
		return nil, dm.errHandler.HandleAndReturn(
			dm.stdErrors.ResourceError("VDUSE device", "create", err))
	}

	// Create device info
	deviceInfo := &DeviceInfo{
		ID:         deviceID,
		Path:       deviceSpec.DevicePath,
		BridgeName: dm.bridgePool.BridgeName,
		DeviceSpec: deviceSpec,
	}

	// Track allocated device
	dm.bridgePool.AllocatedDevs[deviceID] = deviceInfo

	dm.logger.Infof("Successfully allocated device %s (VDUSE: %s)",
		deviceID, deviceSpec.Name)

	// Log pool statistics after allocation (compute while holding mutex for atomicity)
	total := dm.bridgePool.PoolSize
	allocated := len(dm.bridgePool.AllocatedDevs)
	available := total - allocated
	var percent float64
	if total > 0 {
		percent = (float64(allocated) / float64(total)) * 100
	}
	dm.logger.Debugf("Pool stats for bridge %s: %d/%d allocated (%.1f%%), %d available",
		dm.bridgePool.BridgeName, allocated, total, percent, available)

	return deviceInfo, nil
}

// DeallocateDevice deallocates a device and cleans up the VDUSE device
func (dm *BridgeDeviceManager) DeallocateDevice(deviceID string) error {
	dm.mu.Lock()
	defer dm.mu.Unlock()

	return dm.deallocateDeviceUnsafe(deviceID)
}

// deallocateDeviceUnsafe deallocates a device without acquiring the mutex.
// This method assumes the caller already holds the mutex.
func (dm *BridgeDeviceManager) deallocateDeviceUnsafe(deviceID string) error {
	deviceInfo, exists := dm.bridgePool.AllocatedDevs[deviceID]
	if !exists {
		// Check if it's an orphaned device
		if orphaned, orphanExists := dm.orphanedDevices[deviceID]; orphanExists {
			dm.logger.Warnf("Device %s found in orphaned list, attempting cleanup", deviceID)
			return dm.cleanupOrphanedDevice(deviceID, orphaned)
		}
		// Log warning but don't return error for idempotent behavior
		dm.logger.Warnf("Device %s not found in allocated devices, skipping deallocation", deviceID)
		return nil
	}

	dm.logger.Infof("Deallocating device %s (VDUSE: %s)",
		deviceID, deviceInfo.DeviceSpec.Name)

	// Delete VDUSE device from OVS
	cleanupErr := dm.ovsManager.DeleteVDUSEDevice(deviceInfo.DeviceSpec)
	if cleanupErr != nil {
		// CRITICAL FIX: Immediately remove from AllocatedDevs to prevent pool exhaustion
		// Move to orphaned tracking for retry, but free up the allocation slot
		delete(dm.bridgePool.AllocatedDevs, deviceID)

		// Track as orphaned device for cleanup retry
		orphanedInfo := &OrphanedDeviceInfo{
			DeviceInfo:    deviceInfo,
			FailureTime:   time.Now(),
			RetryCount:    0,
			LastRetryTime: time.Time{},
			MaxRetries:    3,
		}
		dm.orphanedDevices[deviceID] = orphanedInfo

		dm.logger.Warnf("Device %s cleanup failed, moved to orphaned tracking (freed allocation slot): %v", deviceID, cleanupErr)

		// Start cleanup retry in background without holding mutex
		go dm.scheduleCleanupRetryAsync(deviceID, orphanedInfo)

		// Return error to indicate partial success (device freed but cleanup pending)
		return dm.errHandler.HandleAndReturn(
			NewError(ErrorCategoryResource, "device allocation freed but cleanup pending retry").
				WithOperation("deallocate").
				WithComponent("BridgeDeviceManager").
				WithCause(cleanupErr).
				WithMetadata("deviceID", deviceID).
				WithMetadata("vduseDeviceName", deviceInfo.DeviceSpec.Name).
				WithMetadata("status", "freed_allocation_cleanup_pending").
				WithRetryable(false). // Don't retry deallocation, cleanup is handled separately
				Error())
	}

	// Successful cleanup - remove from allocated devices
	delete(dm.bridgePool.AllocatedDevs, deviceID)
	// Also remove from orphaned devices if it was there
	delete(dm.orphanedDevices, deviceID)

	dm.logger.Infof("Successfully deallocated device %s", deviceID)
	return nil
}

// scheduleCleanupRetryAsync schedules background cleanup retry without holding mutex
func (dm *BridgeDeviceManager) scheduleCleanupRetryAsync(deviceID string, orphanedInfo *OrphanedDeviceInfo) {
	retryDelay := 30 * time.Second

	for retry := 1; retry <= orphanedInfo.MaxRetries; retry++ {
		// Check for cancellation before each retry
		select {
		case <-dm.cleanupCtx.Done():
			dm.logger.Infof("Cleanup retry cancelled for orphaned device %s", deviceID)
			return
		case <-time.After(retryDelay):
			// Continue with retry
		}

		dm.logger.Infof("Attempting cleanup retry %d/%d for orphaned device %s",
			retry, orphanedInfo.MaxRetries, orphanedInfo.DeviceInfo.DeviceSpec.Name)

		// Update retry metadata (with proper locking)
		dm.mu.Lock()
		if currentOrphaned, exists := dm.orphanedDevices[deviceID]; exists {
			currentOrphaned.RetryCount = retry
			currentOrphaned.LastRetryTime = time.Now()
		}
		dm.mu.Unlock()

		// Attempt cleanup without holding mutex
		if err := dm.ovsManager.DeleteVDUSEDevice(orphanedInfo.DeviceInfo.DeviceSpec); err != nil {
			dm.logger.Warnf("Cleanup retry %d/%d failed for orphaned device %s: %v",
				retry, orphanedInfo.MaxRetries, orphanedInfo.DeviceInfo.DeviceSpec.Name, err)

			if retry == orphanedInfo.MaxRetries {
				// Final failure - log error and mark for manual intervention
				dm.logger.Errorf("All cleanup retries failed for orphaned device %s - manual intervention required",
					orphanedInfo.DeviceInfo.DeviceSpec.Name)

				// Update orphaned device with final failure status
				// Check for cancellation before accessing shared state
				select {
				case <-dm.cleanupCtx.Done():
					dm.logger.Infof("Cleanup cancelled during final failure update for device %s", deviceID)
					return
				default:
				}

				// Device failed cleanup - it's already tracked as orphaned
			}
			continue
		}

		// Success - remove from orphaned tracking
		// Check for cancellation before accessing shared state
		select {
		case <-dm.cleanupCtx.Done():
			dm.logger.Infof("Cleanup cancelled during success cleanup for device %s", deviceID)
			return
		default:
		}

		dm.mu.Lock()
		delete(dm.orphanedDevices, deviceID)
		dm.mu.Unlock()

		dm.logger.Infof("Successfully cleaned up orphaned device %s on retry %d",
			orphanedInfo.DeviceInfo.DeviceSpec.Name, retry)
		return
	}
}

// cleanupOrphanedDevice attempts to cleanup a device from orphaned list
func (dm *BridgeDeviceManager) cleanupOrphanedDevice(deviceID string, orphanedInfo *OrphanedDeviceInfo) error {
	dm.logger.Infof("Attempting cleanup of orphaned device %s", deviceID)

	if err := dm.ovsManager.DeleteVDUSEDevice(orphanedInfo.DeviceInfo.DeviceSpec); err != nil {
		dm.logger.Warnf("Cleanup of orphaned device %s failed: %v", deviceID, err)
		return err
	}

	// Success - remove from orphaned tracking
	delete(dm.orphanedDevices, deviceID)
	dm.logger.Infof("Successfully cleaned up orphaned device %s", deviceID)
	return nil
}

// GetDevice returns information about a specific device
func (dm *BridgeDeviceManager) GetDevice(deviceID string) (*DeviceInfo, bool) {
	dm.mu.RLock()
	defer dm.mu.RUnlock()

	device, exists := dm.bridgePool.AllocatedDevs[deviceID]
	return device, exists
}

// GetAllocatedDevices returns all allocated devices for this bridge
func (dm *BridgeDeviceManager) GetAllocatedDevices() map[string]*DeviceInfo {
	dm.mu.RLock()
	defer dm.mu.RUnlock()

	result := make(map[string]*DeviceInfo)
	for k, v := range dm.bridgePool.AllocatedDevs {
		result[k] = v
	}
	return result
}

// GetBridgeName returns the bridge name this manager is responsible for
func (dm *BridgeDeviceManager) GetBridgeName() string {
	return dm.bridgePool.BridgeName
}

// GetResourceName returns the Kubernetes resource name for this bridge
func (dm *BridgeDeviceManager) GetResourceName() string {
	return dm.bridgePool.ResourceName
}

// DeviceUpdateSender defines the interface for sending device updates with backpressure handling
type DeviceUpdateSender interface {
	SendDeviceUpdate(devices []*pluginapi.Device, critical bool) bool
}

// MonitorDevices monitors device health and sends updates
func (dm *BridgeDeviceManager) MonitorDevices(updateChan chan<- []*pluginapi.Device, stopCh <-chan struct{}) {
	ticker := time.NewTicker(DeviceMonitoringInterval)
	defer ticker.Stop()

	for {
		select {
		case <-stopCh:
			dm.logger.Debug("Device monitoring stopped")
			return
		case <-dm.cleanupCtx.Done():
			dm.logger.Debug("Device monitoring stopped due to cleanup context cancellation")
			return
		case <-ticker.C:
			devices, err := dm.DiscoverDevices()
			if err != nil {
				// Use standardized error handling
				dm.errHandler.HandleAndContinue(
					dm.stdErrors.InternalError("device monitoring", "failed to discover devices"))
				continue
			}

			// Send update with non-blocking send to prevent channel overflow
			select {
			case updateChan <- devices:
				dm.logger.Debug("Sent device update")
			case <-time.After(5 * time.Second): // Reduced timeout to prevent blocking
				// Log warning using standardized error handling - channel is congested
				dm.errHandler.HandleAndContinue(
					NewError(ErrorCategoryInternal, "device update channel congestion").
						WithOperation("monitor_devices").
						WithComponent("BridgeDeviceManager").
						WithSeverity(ErrorSeverityWarning).
						WithMetadata("timeout", "5s").
						WithMetadata("deviceCount", len(devices)).
						WithMetadata("channelBuffer", cap(updateChan)).
						WithRetryable(false).
						Error())

				// Try one more time with immediate timeout (non-blocking)
				select {
				case updateChan <- devices:
					dm.logger.Debug("Sent device update on retry")
				default:
					dm.logger.Warn("Device update dropped due to channel congestion - consumer may be slow")
				}
			case <-stopCh:
				return
			case <-dm.cleanupCtx.Done():
				return
			}
		}
	}
}

// GetPoolStats returns current pool statistics for monitoring
func (dm *BridgeDeviceManager) GetPoolStats() (total, allocated, available int, allocationPercent float64) {
	dm.mu.RLock()
	defer dm.mu.RUnlock()

	total = dm.bridgePool.PoolSize
	allocated = len(dm.bridgePool.AllocatedDevs)
	available = total - allocated
	if total > 0 {
		allocationPercent = (float64(allocated) / float64(total)) * 100
	}

	return
}

// errorCollector helps collect multiple errors with standardized handling
type errorCollector struct {
	errors     []error
	errHandler *ErrorHandler
}

func newErrorCollector(errHandler *ErrorHandler) *errorCollector {
	return &errorCollector{
		errors:     make([]error, 0),
		errHandler: errHandler,
	}
}

func (ec *errorCollector) add(err error) {
	if err != nil {
		// Wrap error with proper context if it's not already a VDUSEError
		wrappedErr := ec.errHandler.WrapError(err, "error_collection")
		ec.errors = append(ec.errors, wrappedErr)
	}
}

func (ec *errorCollector) result() error {
	if len(ec.errors) == 0 {
		return nil
	}

	// Create standardized multiple errors
	return NewError(ErrorCategoryInternal, "multiple errors occurred").
		WithOperation("batch_operation").
		WithComponent("errorCollector").
		WithMetadata("errorCount", len(ec.errors)).
		WithMetadata("errors", ec.errors).
		WithRetryable(false).
		Error()
}

// CleanupByPod cleans up all devices allocated to a specific pod by scanning the pod's environment variables for VDUSE device IDs
func (dm *BridgeDeviceManager) CleanupByPod(pod *corev1.Pod) error {
	dm.mu.Lock()
	defer dm.mu.Unlock()

	podUID := string(pod.UID)
	if podUID == "" {
		return dm.errHandler.HandleAndReturn(
			dm.stdErrors.ValidationError("pod.UID", "cannot be empty"))
	}

	logFields := logrus.Fields{
		"pod_name":      pod.Name,
		"pod_namespace": pod.Namespace,
		"pod_uid":       podUID,
		"node_name":     pod.Spec.NodeName,
		"bridge_name":   dm.bridgePool.BridgeName,
	}

	dm.logger.WithFields(logFields).Info("Cleaning up devices for deleted pod")

	var devicesToCleanup []*DeviceInfo

	// Find devices to cleanup by scanning the pod's environment variables
	// Look for VDUSE_*_DEVICE_ID environment variables that contain the actual device IDs
	for _, container := range pod.Spec.Containers {
		for _, envVar := range container.Env {
			// Look for environment variables matching the pattern VDUSE_*_DEVICE_ID
			if strings.HasPrefix(envVar.Name, "VDUSE_") && strings.HasSuffix(envVar.Name, "_DEVICE_ID") {
				deviceID := envVar.Value
				if deviceID == "" {
					continue
				}

				// Check if this device is allocated in our bridge and belongs to this manager
				if deviceInfo, exists := dm.bridgePool.AllocatedDevs[deviceID]; exists {
					devicesToCleanup = append(devicesToCleanup, deviceInfo)
					dm.logger.WithFields(logFields).WithField("device_id", deviceID).Debug("Found device allocated to pod via environment variables")
				}
			}
		}
	}

	if len(devicesToCleanup) == 0 {
		dm.logger.WithFields(logFields).Debug("No devices found for pod in this bridge")
		return nil
	}

	// Use standardized error collection
	ec := newErrorCollector(dm.errHandler)

	// Clean up each device with enhanced logging
	for _, deviceInfo := range devicesToCleanup {
		deviceLogFields := logrus.Fields{
			"pod_name":      pod.Name,
			"pod_namespace": pod.Namespace,
			"pod_uid":       podUID,
			"node_name":     pod.Spec.NodeName,
			"bridge_name":   dm.bridgePool.BridgeName,
			"device_id":     deviceInfo.ID,
			"vduse_name":    deviceInfo.DeviceSpec.Name,
		}

		dm.logger.WithFields(deviceLogFields).Info("Cleaning up device for deleted pod")
		err := dm.deallocateDeviceUnsafe(deviceInfo.ID)
		if err != nil {
			dm.logger.WithFields(deviceLogFields).WithError(err).Error("Failed to cleanup device")
		} else {
			dm.logger.WithFields(deviceLogFields).Info("Successfully cleaned up device")
		}
		ec.add(err)
	}

	finalErr := ec.result()
	if finalErr != nil {
		dm.logger.WithFields(logFields).WithError(finalErr).Error("Device cleanup completed with errors")
		return dm.errHandler.HandleAndReturn(finalErr)
	}

	dm.logger.WithFields(logFields).Infof("Successfully cleaned up %d devices for pod", len(devicesToCleanup))
	return nil
}

// DeviceManagerRegistry manages multiple bridge device managers
type DeviceManagerRegistry struct {
	managers   map[string]*BridgeDeviceManager // bridgeName -> manager
	ovsManager OVSOperator
	logger     *logrus.Logger
	config     *Configuration // Immutable configuration
	mu         sync.RWMutex
}

// NewDeviceManagerRegistry creates a new device manager registry
func NewDeviceManagerRegistry(logger *logrus.Logger) *DeviceManagerRegistry {
	// Use default configuration for backwards compatibility
	config := DefaultConfiguration()
	return &DeviceManagerRegistry{
		managers:   make(map[string]*BridgeDeviceManager),
		ovsManager: NewOVSManager(logger),
		logger:     logger,
		config:     config,
	}
}

// NewDeviceManagerRegistryWithConfig creates a new device manager registry with configuration
func NewDeviceManagerRegistryWithConfig(config *Configuration, logger *logrus.Logger) *DeviceManagerRegistry {
	return &DeviceManagerRegistry{
		managers:   make(map[string]*BridgeDeviceManager),
		ovsManager: NewOVSManager(logger),
		logger:     logger,
		config:     config,
	}
}

// DiscoverBridges discovers OVS bridges and creates managers for each
func (dmr *DeviceManagerRegistry) DiscoverBridges() ([]*BridgePool, error) {
	dmr.mu.Lock()
	defer dmr.mu.Unlock()

	errHandler := NewErrorHandler(dmr.logger, "DeviceManagerRegistry")
	stdErrors := NewStandardErrors()

	bridges, err := dmr.ovsManager.DiscoverOVSBridges()
	if err != nil {
		return nil, errHandler.HandleAndReturn(
			stdErrors.ExternalError("OVS", "bridge discovery", err))
	}

	// Clean up counters for bridges that no longer exist (should happen even if no bridges found)
	if cleanupErr := dmr.ovsManager.CleanupUnusedBridgeCounters(); cleanupErr != nil {
		dmr.logger.WithError(cleanupErr).Warn("Failed to cleanup unused bridge counters")
	}

	if len(bridges) == 0 {
		dmr.logger.Info("No OVS bridges found during discovery")
		return []*BridgePool{}, nil
	}

	var bridgePools []*BridgePool
	for _, bridge := range bridges {
		// Add manager and get its bridge pool
		bridgePool := dmr.addManagerUnsafe(bridge.Name)
		bridgePools = append(bridgePools, bridgePool)
	}

	return bridgePools, nil
}

// GetManager returns the device manager for a specific bridge
func (dmr *DeviceManagerRegistry) GetManager(bridgeName string) (*BridgeDeviceManager, bool) {
	dmr.mu.RLock()
	defer dmr.mu.RUnlock()

	manager, exists := dmr.managers[bridgeName]
	return manager, exists
}

// GetAllManagers returns all device managers
func (dmr *DeviceManagerRegistry) GetAllManagers() map[string]*BridgeDeviceManager {
	dmr.mu.RLock()
	defer dmr.mu.RUnlock()

	result := make(map[string]*BridgeDeviceManager)
	for k, v := range dmr.managers {
		result[k] = v
	}
	return result
}

// CleanupByPod cleans up devices allocated to a pod across all bridges with enhanced logging
func (dmr *DeviceManagerRegistry) CleanupByPod(pod *corev1.Pod) error {
	dmr.mu.RLock()
	managers := make(map[string]*BridgeDeviceManager)
	for k, v := range dmr.managers {
		managers[k] = v
	}
	dmr.mu.RUnlock()

	podUID := string(pod.UID)
	logFields := logrus.Fields{
		"pod_name":      pod.Name,
		"pod_namespace": pod.Namespace,
		"pod_uid":       podUID,
		"node_name":     pod.Spec.NodeName,
	}

	var ec errorCollector
	for bridgeName, manager := range managers {
		if err := manager.CleanupByPod(pod); err != nil {
			ec.add(fmt.Errorf("bridge %s: %v", bridgeName, err))
		}
	}

	finalErr := ec.result()
	if finalErr != nil {
		// Log with full pod context on error
		logrus.WithFields(logFields).WithError(finalErr).Error("Device cleanup failed across some bridges")
	} else {
		logrus.WithFields(logFields).Info("Successfully completed device cleanup across all bridges")
	}

	return finalErr
}

// GetConfig returns the current configuration (immutable)
func (dmr *DeviceManagerRegistry) GetConfig() *Configuration {
	dmr.mu.RLock()
	defer dmr.mu.RUnlock()
	return dmr.config
}

// Shutdown gracefully shuts down all bridge device managers
func (dmr *DeviceManagerRegistry) Shutdown() {
	dmr.mu.Lock()
	defer dmr.mu.Unlock()

	dmr.logger.Info("Shutting down device manager registry")

	// Shutdown all managers to cancel cleanup operations
	for bridgeName, manager := range dmr.managers {
		dmr.logger.Infof("Shutting down manager for bridge %s", bridgeName)
		manager.Shutdown()
	}
}

// Shutdown gracefully shuts down the bridge device manager
func (dm *BridgeDeviceManager) Shutdown() {
	dm.logger.Info("Shutting down bridge device manager")
	dm.cleanupCancel() // Cancel any running cleanup operations
}

// GetOrphanedDevices returns the currently orphaned devices
func (dm *BridgeDeviceManager) GetOrphanedDevices() map[string]*OrphanedDeviceInfo {
	dm.mu.RLock()
	defer dm.mu.RUnlock()

	result := make(map[string]*OrphanedDeviceInfo)
	for k, v := range dm.orphanedDevices {
		result[k] = v
	}
	return result
}

// GetOrphanedDevicesInfo returns detailed information about orphaned devices
func (dm *BridgeDeviceManager) GetOrphanedDevicesInfo() map[string]*OrphanedDeviceInfo {
	dm.mu.RLock()
	defer dm.mu.RUnlock()

	result := make(map[string]*OrphanedDeviceInfo)
	for k, v := range dm.orphanedDevices {
		// Create a copy to avoid race conditions
		result[k] = &OrphanedDeviceInfo{
			DeviceInfo:    v.DeviceInfo,
			FailureTime:   v.FailureTime,
			RetryCount:    v.RetryCount,
			LastRetryTime: v.LastRetryTime,
			MaxRetries:    v.MaxRetries,
		}
	}
	return result
}

// CleanupStaleOrphanedDevices removes orphaned devices that are too old (for maintenance)
func (dm *BridgeDeviceManager) CleanupStaleOrphanedDevices(maxAge time.Duration) int {
	dm.mu.Lock()
	defer dm.mu.Unlock()

	now := time.Now()
	removed := 0

	for deviceID, orphanedInfo := range dm.orphanedDevices {
		if now.Sub(orphanedInfo.FailureTime) > maxAge {
			dm.logger.Warnf("Removing stale orphaned device %s (age: %v)", deviceID, now.Sub(orphanedInfo.FailureTime))
			delete(dm.orphanedDevices, deviceID)
			removed++
		}
	}

	if removed > 0 {
		dm.logger.Infof("Cleaned up %d stale orphaned devices", removed)
	}

	return removed
}

// periodicOrphanCleanup periodically cleans up permanently failed orphaned devices
func (dm *BridgeDeviceManager) periodicOrphanCleanup() {
	ticker := time.NewTicker(24 * time.Hour) // Check every 24 hours
	defer ticker.Stop()

	for {
		select {
		case <-dm.cleanupCtx.Done():
			dm.logger.Debug("Orphan cleanup stopped due to cleanup context cancellation")
			return
		case <-ticker.C:
			dm.mu.Lock()
			orphanedDevices := make(map[string]*OrphanedDeviceInfo)
			for k, v := range dm.orphanedDevices {
				orphanedDevices[k] = v
			}
			dm.mu.Unlock()

			removed := 0
			for deviceID, orphanedInfo := range orphanedDevices {
				// Remove orphaned devices that have failed all retries and are old enough
				if orphanedInfo.RetryCount >= orphanedInfo.MaxRetries &&
					time.Since(orphanedInfo.FailureTime) > 24*time.Hour {
					dm.logger.Warnf("Removing permanently failed orphaned device %s (age: %v, retries: %d/%d)",
						deviceID, time.Since(orphanedInfo.FailureTime), orphanedInfo.RetryCount, orphanedInfo.MaxRetries)

					dm.mu.Lock()
					delete(dm.orphanedDevices, deviceID)
					dm.mu.Unlock()
					removed++
				}
			}

			if removed > 0 {
				dm.logger.Infof("Cleaned up %d permanently failed orphaned devices", removed)
			}
		}
	}
}

// AddManager adds a bridge device manager to the registry
func (dmr *DeviceManagerRegistry) AddManager(bridgeName string) *BridgePool {
	dmr.mu.Lock()
	defer dmr.mu.Unlock()
	return dmr.addManagerUnsafe(bridgeName)
}

// addManagerUnsafe adds a bridge device manager to the registry (caller must hold mutex)
func (dmr *DeviceManagerRegistry) addManagerUnsafe(bridgeName string) *BridgePool {
	// Check if manager already exists
	if _, exists := dmr.managers[bridgeName]; exists {
		dmr.logger.Warnf("Manager for bridge %s already exists in registry", bridgeName)
		return NewBridgePoolWithConfig(bridgeName, dmr.config)
	}

	// Create bridge pool with configuration
	bridgePool := NewBridgePoolWithConfig(bridgeName, dmr.config)

	// Create device manager for this bridge
	manager := NewBridgeDeviceManager(bridgePool, dmr.ovsManager, dmr.logger)
	dmr.managers[bridgeName] = manager

	dmr.logger.Infof("Added manager for bridge %s to registry with resource name %s (config: %s)",
		bridgeName, bridgePool.ResourceName, dmr.config.String())

	return bridgePool
}

// RemoveManager removes a bridge device manager from the registry
func (dmr *DeviceManagerRegistry) RemoveManager(bridgeName string) {
	dmr.mu.Lock()
	defer dmr.mu.Unlock()
	dmr.removeManagerUnsafe(bridgeName)
}

// removeManagerUnsafe removes a bridge device manager from the registry (caller must hold mutex)
func (dmr *DeviceManagerRegistry) removeManagerUnsafe(bridgeName string) {
	if manager, exists := dmr.managers[bridgeName]; exists {
		dmr.logger.Infof("Removing manager for bridge %s from registry", bridgeName)
		manager.Shutdown()
		delete(dmr.managers, bridgeName)
	}
}

// DiscoverAndUpdateBridges discovers bridges and updates the registry, handling both additions and removals
func (dmr *DeviceManagerRegistry) DiscoverAndUpdateBridges() ([]*BridgePool, []string, error) {
	dmr.mu.Lock()
	defer dmr.mu.Unlock()

	errHandler := NewErrorHandler(dmr.logger, "DeviceManagerRegistry")
	stdErrors := NewStandardErrors()

	bridges, err := dmr.ovsManager.DiscoverOVSBridges()
	if err != nil {
		return nil, nil, errHandler.HandleAndReturn(
			stdErrors.ExternalError("OVS", "bridge discovery", err))
	}

	// Clean up counters for bridges that no longer exist
	if cleanupErr := dmr.ovsManager.CleanupUnusedBridgeCounters(); cleanupErr != nil {
		dmr.logger.WithError(cleanupErr).Warn("Failed to cleanup unused bridge counters")
	}

	// Create a map of discovered bridges
	discoveredBridges := make(map[string]*OVSBridge)
	for _, bridge := range bridges {
		discoveredBridges[bridge.Name] = bridge
	}

	// Find bridges to remove (exist in registry but not discovered)
	var bridgesToRemove []string
	for bridgeName := range dmr.managers {
		if _, exists := discoveredBridges[bridgeName]; !exists {
			bridgesToRemove = append(bridgesToRemove, bridgeName)
		}
	}

	// Remove managers for deleted bridges
	for _, bridgeName := range bridgesToRemove {
		dmr.removeManagerUnsafe(bridgeName)
	}

	// Create bridge pools and managers for new bridges
	var bridgePools []*BridgePool
	for _, bridge := range bridges {
		if _, exists := dmr.managers[bridge.Name]; !exists {
			// Add new manager and get its bridge pool
			bridgePool := dmr.addManagerUnsafe(bridge.Name)
			bridgePools = append(bridgePools, bridgePool)
		} else {
			// Bridge already exists, just add its pool to the result
			bridgePool := NewBridgePoolWithConfig(bridge.Name, dmr.config)
			bridgePools = append(bridgePools, bridgePool)
		}
	}

	return bridgePools, bridgesToRemove, nil
}

// WaitForOVSReady waits for ovs-vswitchd to become ready
func (dmr *DeviceManagerRegistry) WaitForOVSReady() error {
	return dmr.ovsManager.WaitForOVSReady()
}
