package deviceplugin

import (
	"context"
	"fmt"
	"net"
	"os"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/fsnotify/fsnotify"
	"github.com/sirupsen/logrus"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	corev1 "k8s.io/api/core/v1"
	pluginapi "k8s.io/kubelet/pkg/apis/deviceplugin/v1beta1"
)

// DeviceManager defines the interface for device management operations
type DeviceManager interface {
	DiscoverDevices() ([]*pluginapi.Device, error)
	AllocateDevice(deviceID string) (*DeviceInfo, error)
	DeallocateDevice(deviceID string) error
	GetDevice(deviceID string) (*DeviceInfo, bool)
	GetAllocatedDevices() map[string]*DeviceInfo
	GetBridgeName() string
	GetResourceName() string
	MonitorDevices(updateChan chan<- []*pluginapi.Device, stopCh <-chan struct{})
	CleanupByPod(pod *corev1.Pod) error
	GetPoolStats() (total, allocated, available int, allocationPercent float64)
}

// Channel configuration constants
const (
	// DeviceUpdateChannelBuffer is the buffer size for device update channels
	// Increased buffer size to handle bursts better (fix overflow risk)
	DeviceUpdateChannelBuffer = 50

	// DeviceUpdateTimeout is the maximum time to wait when sending critical updates
	DeviceUpdateTimeout = 5 * time.Second

	// DeviceUpdateDropThreshold is the number of dropped updates before logging warning
	DeviceUpdateDropThreshold = 5

	// DeviceUpdateCriticalTimeout for critical updates that should not be dropped
	DeviceUpdateCriticalTimeout = 10 * time.Second
)

// BridgeDevicePlugin implements the Kubernetes device plugin interface for a specific bridge
type BridgeDevicePlugin struct {
	pluginapi.UnimplementedDevicePluginServer

	deviceManager DeviceManager
	bridgePool    *BridgePool
	logger        *logrus.Entry
	server        *grpc.Server
	stop          chan struct{}
	deviceUpdates chan []*pluginapi.Device

	// Metrics for monitoring channel health
	updatesSent    int64
	updatesDropped int64
}

// NewBridgeDevicePlugin creates a new bridge device plugin
func NewBridgeDevicePlugin(bridgePool *BridgePool, deviceManager DeviceManager, logger *logrus.Logger) *BridgeDevicePlugin {
	return &BridgeDevicePlugin{
		deviceManager: deviceManager,
		bridgePool:    bridgePool,
		logger:        logger.WithField("bridge", bridgePool.BridgeName),
		stop:          make(chan struct{}),
		// Buffered channel with proper sizing
		deviceUpdates: make(chan []*pluginapi.Device, DeviceUpdateChannelBuffer),
	}
}

// GetDevicePluginOptions returns options to be communicated with Device Manager
func (m *BridgeDevicePlugin) GetDevicePluginOptions(context.Context, *pluginapi.Empty) (*pluginapi.DevicePluginOptions, error) {
	return &pluginapi.DevicePluginOptions{}, nil
}

// ListAndWatch returns a stream of List of Devices
func (m *BridgeDevicePlugin) ListAndWatch(e *pluginapi.Empty, s pluginapi.DevicePlugin_ListAndWatchServer) error {
	m.logger.Info("Starting ListAndWatch")
	errHandler := NewErrorHandler(m.logger.Logger, "BridgeDevicePlugin")
	stdErrors := NewStandardErrors()

	// Send initial device list
	devices, err := m.deviceManager.DiscoverDevices()
	if err != nil {
		discoveryErr := stdErrors.InternalError("device discovery", "failed to discover devices")
		return errHandler.HandleAndReturn(discoveryErr)
	}

	resp := &pluginapi.ListAndWatchResponse{Devices: devices}
	if err := s.Send(resp); err != nil {
		sendErr := stdErrors.APIError("kubernetes", "send initial device list", err)
		return errHandler.HandleAndReturn(sendErr)
	}

	// Start device monitoring in the background
	go m.deviceManager.MonitorDevices(m.deviceUpdates, m.stop)

	// Start channel health monitoring
	go m.logChannelHealth()

	for {
		select {
		case <-m.stop:
			m.logger.Info("Stopping ListAndWatch - sending final empty device list")

			// Send final update with empty device list to notify Kubernetes all devices are removed
			emptyResp := &pluginapi.ListAndWatchResponse{Devices: []*pluginapi.Device{}}
			if err := s.Send(emptyResp); err != nil {
				m.logger.WithError(err).Warn("Failed to send final empty device list during shutdown")
				// Continue with shutdown even if final update fails
			} else {
				m.logger.Info("Successfully sent final empty device list to Kubernetes")
			}

			return nil
		case devices := <-m.deviceUpdates:
			m.logger.Debug("Sending device update")
			resp := &pluginapi.ListAndWatchResponse{Devices: devices}
			if err := s.Send(resp); err != nil {
				updateErr := stdErrors.APIError("kubernetes", "send device update", err)
				return errHandler.HandleAndReturn(updateErr)
			}
			// Update sent counter
			atomic.AddInt64(&m.updatesSent, 1)
		}
	}
}

// Allocate is called during container creation
func (m *BridgeDevicePlugin) Allocate(ctx context.Context, reqs *pluginapi.AllocateRequest) (*pluginapi.AllocateResponse, error) {
	m.logger.Info("Allocate request received")
	errHandler := NewErrorHandler(m.logger.Logger, "BridgeDevicePlugin")
	stdErrors := NewStandardErrors()

	var responses []*pluginapi.ContainerAllocateResponse

	for _, req := range reqs.ContainerRequests {
		m.logger.Infof("Allocating devices: %v", req.DevicesIDs)

		for _, deviceID := range req.DevicesIDs {
			// Validate device ID format and range
			if err := m.validateDeviceID(deviceID); err != nil {
				return nil, errHandler.HandleAndReturn(
					stdErrors.ValidationError("deviceID", fmt.Sprintf("invalid device ID %s: %v", deviceID, err)))
			}

			// Allocate device (creates real VDUSE device)
			deviceInfo, err := m.deviceManager.AllocateDevice(deviceID)
			if err != nil {
				return nil, errHandler.HandleAndReturn(
					stdErrors.ResourceError(deviceID, "allocate", err))
			}

			// Build device specs for the container - only expose vhost device
			devices := []*pluginapi.DeviceSpec{{
				ContainerPath: deviceInfo.DeviceSpec.VhostPath,
				HostPath:      deviceInfo.DeviceSpec.VhostPath,
				Permissions:   "rw",
			}}

			// Sanitize device ID for use in environment variable names
			// Replace any invalid characters (not letters, numbers, or underscores) with underscores
			sanitizedDeviceID := ""
			for _, char := range deviceID {
				if (char >= 'A' && char <= 'Z') || (char >= 'a' && char <= 'z') || (char >= '0' && char <= '9') || char == '_' {
					sanitizedDeviceID += string(char)
				} else {
					sanitizedDeviceID += "_"
				}
			}
			sanitizedDeviceID = strings.ToUpper(sanitizedDeviceID)

			// Simplified environment variables - only expose vhost path, device ID, and bridge name
			responses = append(responses, &pluginapi.ContainerAllocateResponse{
				Devices: devices,
				Envs: map[string]string{
					fmt.Sprintf("VDUSE_%s_DEVICE_ID", sanitizedDeviceID):   deviceID,
					fmt.Sprintf("VDUSE_%s_VHOST_PATH", sanitizedDeviceID):  deviceInfo.DeviceSpec.VhostPath,
					fmt.Sprintf("VDUSE_%s_BRIDGE_NAME", sanitizedDeviceID): deviceInfo.BridgeName,
				},
			})

			m.logger.Infof("Allocated device %s (VDUSE: %s) with vhost path %s for bridge %s",
				deviceID, deviceInfo.DeviceSpec.Name, deviceInfo.DeviceSpec.VhostPath, deviceInfo.BridgeName)
		}
	}

	return &pluginapi.AllocateResponse{ContainerResponses: responses}, nil
}

// GetPreferredAllocation returns a preferred set of devices to allocate
func (m *BridgeDevicePlugin) GetPreferredAllocation(ctx context.Context, req *pluginapi.PreferredAllocationRequest) (*pluginapi.PreferredAllocationResponse, error) {
	response := &pluginapi.PreferredAllocationResponse{}

	for _, containerReq := range req.ContainerRequests {
		containerResp := &pluginapi.ContainerPreferredAllocationResponse{}

		// Simply return the first available devices up to the allocation size
		allocationSize := int(containerReq.AllocationSize)
		availableDevices := containerReq.AvailableDeviceIDs

		for i := 0; i < allocationSize && i < len(availableDevices); i++ {
			containerResp.DeviceIDs = append(containerResp.DeviceIDs, availableDevices[i])
		}

		response.ContainerResponses = append(response.ContainerResponses, containerResp)
	}

	return response, nil
}

// PreStartContainer is called before each container start
func (m *BridgeDevicePlugin) PreStartContainer(ctx context.Context, req *pluginapi.PreStartContainerRequest) (*pluginapi.PreStartContainerResponse, error) {
	m.logger.Info("PreStartContainer called")
	return &pluginapi.PreStartContainerResponse{}, nil
}

// Start starts the gRPC server
func (m *BridgeDevicePlugin) Start() error {
	errHandler := NewErrorHandler(m.logger.Logger, "BridgeDevicePlugin")
	stdErrors := NewStandardErrors()

	if err := m.cleanup(); err != nil {
		return errHandler.HandleAndReturn(
			stdErrors.SystemError("socket cleanup", err))
	}

	sock, err := net.Listen("unix", m.bridgePool.SocketPath)
	if err != nil {
		return errHandler.HandleAndReturn(
			stdErrors.SystemError("socket creation", err))
	}

	m.server = grpc.NewServer()
	pluginapi.RegisterDevicePluginServer(m.server, m)

	go func() {
		defer func() {
			if r := recover(); r != nil {
				panicErr := NewError(ErrorCategoryInternal, "GRPC server panic").
					WithComponent("BridgeDevicePlugin").
					WithOperation("serve").
					WithSeverity(ErrorSeverityFatal).
					WithMetadata("panic", r).
					Error()
				errHandler.Handle(panicErr)
			}
		}()

		m.logger.Infof("Starting gRPC server on socket: %s", m.bridgePool.SocketPath)
		if err := m.server.Serve(sock); err != nil {
			serverErr := stdErrors.SystemError("gRPC server", err)
			errHandler.HandleAndContinue(serverErr)
		}
	}()

	// Wait for server to start
	conn, err := m.dial(m.bridgePool.SocketPath, 5*time.Second)
	if err != nil {
		return errHandler.HandleAndReturn(
			stdErrors.SystemError("server connection test", err))
	}
	defer conn.Close()

	return nil
}

// Stop stops the gRPC server
func (m *BridgeDevicePlugin) Stop() error {
	if m.server == nil {
		return nil
	}

	m.logger.Info("Stopping bridge device plugin")
	close(m.stop)
	m.server.Stop()

	return m.cleanup()
}

// Register registers the device plugin with kubelet
func (m *BridgeDevicePlugin) Register() error {
	errHandler := NewErrorHandler(m.logger.Logger, "BridgeDevicePlugin")
	stdErrors := NewStandardErrors()

	conn, err := m.dial(KubeletSocket, 5*time.Second)
	if err != nil {
		return errHandler.HandleAndReturn(
			stdErrors.APIError("kubelet", "dial", err))
	}
	defer conn.Close()

	client := pluginapi.NewRegistrationClient(conn)

	socketName := SocketName(m.bridgePool.BridgeName)
	request := &pluginapi.RegisterRequest{
		Version:      pluginapi.Version,
		Endpoint:     socketName,
		ResourceName: m.bridgePool.ResourceName,
	}

	m.logger.Infof("Registering device plugin with kubelet, resource: %s", m.bridgePool.ResourceName)
	_, err = client.Register(context.Background(), request)
	if err != nil {
		return errHandler.HandleAndReturn(
			stdErrors.APIError("kubelet", "register", err))
	}

	m.logger.Info("Device plugin registered successfully")
	return nil
}

// cleanup removes the device plugin socket
func (m *BridgeDevicePlugin) cleanup() error {
	if err := os.Remove(m.bridgePool.SocketPath); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

// dial establishes a gRPC connection
func (m *BridgeDevicePlugin) dial(unixSocketPath string, timeout time.Duration) (*grpc.ClientConn, error) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()

	return grpc.DialContext(ctx, "unix://"+unixSocketPath,
		grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithReturnConnectionError())
}

// watchKubeletRestart monitors kubelet restarts and re-registers the plugin
func (m *BridgeDevicePlugin) watchKubeletRestart() {
	m.logger.Info("Starting kubelet restart watcher")

	watcher, err := NewFileWatcher(DevicePluginPath)
	if err != nil {
		m.logger.WithError(err).Error("Failed to create file watcher")
		return
	}
	defer watcher.Close()

	for {
		select {
		case <-m.stop:
			return
		case event := <-watcher.Events:
			if event.Name == KubeletSocket && event.Op&fsnotify.Create != 0 {
				m.logger.Info("Kubelet restarted, re-registering device plugin")
				if err := m.Register(); err != nil {
					m.logger.WithError(err).Error("Failed to re-register after kubelet restart")
				}
			}
		case err := <-watcher.Errors:
			m.logger.WithError(err).Error("File watcher error")
		}
	}
}

// Run starts the device plugin and blocks until it should stop
func (m *BridgeDevicePlugin) Run() error {
	// Start the gRPC server
	if err := m.Start(); err != nil {
		return fmt.Errorf("failed to start device plugin server: %v", err)
	}

	// Register with kubelet
	if err := m.Register(); err != nil {
		return fmt.Errorf("failed to register device plugin: %v", err)
	}

	// Start kubelet restart watcher
	go m.watchKubeletRestart()

	m.logger.Infof("VDUSE device plugin for bridge %s is running", m.bridgePool.BridgeName)

	// Wait for stop signal
	<-m.stop

	return nil
}

// MultiPluginManager manages multiple device plugins (one per bridge)
type MultiPluginManager struct {
	plugins  map[string]*BridgeDevicePlugin // bridgeName -> plugin
	registry *DeviceManagerRegistry
	logger   *logrus.Logger
	config   *Configuration // Immutable configuration
	stop     chan struct{}
}

// NewMultiPluginManager creates a new multi-plugin manager
func NewMultiPluginManager(logger *logrus.Logger) *MultiPluginManager {
	// Use default configuration for backwards compatibility
	config := DefaultConfiguration()
	return &MultiPluginManager{
		plugins:  make(map[string]*BridgeDevicePlugin),
		registry: NewDeviceManagerRegistryWithConfig(config, logger),
		logger:   logger,
		config:   config,
		stop:     make(chan struct{}),
	}
}

// NewMultiPluginManagerWithConfig creates a new multi-plugin manager with configuration
func NewMultiPluginManagerWithConfig(config *Configuration, logger *logrus.Logger) *MultiPluginManager {
	return &MultiPluginManager{
		plugins:  make(map[string]*BridgeDevicePlugin),
		registry: NewDeviceManagerRegistryWithConfig(config, logger),
		logger:   logger,
		config:   config,
		stop:     make(chan struct{}),
	}
}

// GetConfig returns the current configuration (immutable)
func (mpm *MultiPluginManager) GetConfig() *Configuration {
	return mpm.config
}

// Start discovers bridges and starts a device plugin for each
func (mpm *MultiPluginManager) Start() error {
	mpm.logger.Info("Starting multi-plugin manager")
	errHandler := NewErrorHandler(mpm.logger, "MultiPluginManager")
	stdErrors := NewStandardErrors()

	// Wait for ovs-vswitchd to be ready before discovering bridges
	if err := mpm.registry.WaitForOVSReady(); err != nil {
		return errHandler.HandleAndReturn(
			stdErrors.ExternalError("OVS", "readiness check", err))
	}

	// Perform initial bridge discovery and plugin setup
	if err := mpm.updateBridgePlugins(); err != nil {
		return errHandler.HandleAndReturn(
			stdErrors.InternalError("initial bridge setup", "failed to setup initial bridge plugins"))
	}

	// Log the number of plugins started (may be 0 initially)
	if len(mpm.plugins) == 0 {
		mpm.logger.Info("No OVS bridges found initially - will continue monitoring for bridges to be added later")
	} else {
		mpm.logger.Infof("Started %d device plugins", len(mpm.plugins))
	}

	// Start periodic bridge discovery
	go mpm.periodicBridgeDiscovery()

	return nil
}

// periodicBridgeDiscovery periodically checks for bridge changes and updates plugins accordingly
func (mpm *MultiPluginManager) periodicBridgeDiscovery() {
	ticker := time.NewTicker(BridgeDiscoveryInterval)
	defer ticker.Stop()

	mpm.logger.Info("Starting periodic bridge discovery")

	for {
		select {
		case <-mpm.stop:
			mpm.logger.Info("Stopping periodic bridge discovery")
			return
		case <-ticker.C:
			if err := mpm.updateBridgePlugins(); err != nil {
				mpm.logger.WithError(err).Error("Failed to update bridge plugins during periodic discovery")
			}
		}
	}
}

// updateBridgePlugins discovers current bridges and manages plugin lifecycle
func (mpm *MultiPluginManager) updateBridgePlugins() error {
	// Discover current bridges and get list of removed bridges
	bridgePools, removedBridges, err := mpm.registry.DiscoverAndUpdateBridges()
	if err != nil {
		// Log error but continue to handle any partial results
		mpm.logger.WithError(err).Warn("Failed to discover bridges during periodic update")
		bridgePools = []*BridgePool{}
		removedBridges = []string{}
	}

	// Remove plugins for deleted bridges (removedBridges comes from registry)
	for _, bridgeName := range removedBridges {
		if err := mpm.removeBridgePlugin(bridgeName); err != nil {
			mpm.logger.WithError(err).Errorf("Failed to remove plugin for deleted bridge %s", bridgeName)
		}
	}

	// Add plugins for new bridges
	for _, bridgePool := range bridgePools {
		if _, exists := mpm.plugins[bridgePool.BridgeName]; !exists {
			if err := mpm.addBridgePlugin(bridgePool); err != nil {
				mpm.logger.WithError(err).Errorf("Failed to add plugin for new bridge %s", bridgePool.BridgeName)
			}
		}
	}

	return nil
}

// addBridgePlugin creates and starts a new device plugin for the specified bridge
func (mpm *MultiPluginManager) addBridgePlugin(bridgePool *BridgePool) error {
	errHandler := NewErrorHandler(mpm.logger, "MultiPluginManager")
	stdErrors := NewStandardErrors()

	manager, exists := mpm.registry.GetManager(bridgePool.BridgeName)
	if !exists {
		return errHandler.HandleAndReturn(
			stdErrors.InternalError("bridge management",
				fmt.Sprintf("no device manager found for bridge %s", bridgePool.BridgeName)))
	}

	plugin := NewBridgeDevicePlugin(bridgePool, manager, mpm.logger)
	mpm.plugins[bridgePool.BridgeName] = plugin

	// Start plugin in goroutine
	go func(p *BridgeDevicePlugin, bridgeName string) {
		if err := p.Run(); err != nil {
			pluginErr := stdErrors.InternalError("device plugin", "plugin execution failed")
			errHandler.HandleAndContinue(pluginErr)
		}
	}(plugin, bridgePool.BridgeName)

	mpm.logger.Infof("Added device plugin for new bridge %s", bridgePool.BridgeName)
	return nil
}

// removeBridgePlugin stops and removes the device plugin for the specified bridge
func (mpm *MultiPluginManager) removeBridgePlugin(bridgeName string) error {
	plugin, exists := mpm.plugins[bridgeName]
	if !exists {
		return nil // Already removed
	}

	mpm.logger.Infof("Removing device plugin for deleted bridge %s", bridgeName)

	// Stop the plugin (ListAndWatch will send final empty device list automatically)
	if err := plugin.Stop(); err != nil {
		mpm.logger.WithError(err).Errorf("Error stopping plugin for bridge %s", bridgeName)
		// Continue with removal even if stop failed
	}

	// Remove from our map
	delete(mpm.plugins, bridgeName)

	// Also remove from registry to keep everything in sync
	mpm.registry.RemoveManager(bridgeName)

	mpm.logger.Infof("Removed device plugin for deleted bridge %s", bridgeName)
	return nil
}

// Stop stops all device plugins
func (mpm *MultiPluginManager) Stop() error {
	mpm.logger.Info("Stopping multi-plugin manager")
	close(mpm.stop)

	var ec errorCollector

	// First, shutdown the registry to cancel cleanup operations
	if mpm.registry != nil {
		mpm.registry.Shutdown()
	}

	// Then stop all plugins
	for bridgeName, plugin := range mpm.plugins {
		if err := plugin.Stop(); err != nil {
			ec.add(fmt.Errorf("bridge %s: %v", bridgeName, err))
		}
	}

	return ec.result()
}

// GetRegistry returns the device manager registry
func (mpm *MultiPluginManager) GetRegistry() *DeviceManagerRegistry {
	return mpm.registry
}

// validateDeviceID validates that deviceID has correct format and is within pool range
func (m *BridgeDevicePlugin) validateDeviceID(deviceID string) error {
	// Expected format: {bridgeName}-device-{index}
	expectedPrefix := fmt.Sprintf("%s-device-", m.bridgePool.BridgeName)

	if !strings.HasPrefix(deviceID, expectedPrefix) {
		return fmt.Errorf("device ID must start with '%s'", expectedPrefix)
	}

	// Extract device index
	indexStr := strings.TrimPrefix(deviceID, expectedPrefix)
	deviceIndex, err := strconv.Atoi(indexStr)
	if err != nil {
		return fmt.Errorf("invalid device index '%s': must be a number", indexStr)
	}

	// Check if index is within valid range
	if deviceIndex < 0 || deviceIndex >= m.bridgePool.PoolSize {
		return fmt.Errorf("device index %d out of range [0, %d)", deviceIndex, m.bridgePool.PoolSize)
	}

	return nil
}

// sendDeviceUpdateSafe safely sends device updates with backpressure handling
func (m *BridgeDevicePlugin) sendDeviceUpdateSafe(devices []*pluginapi.Device, critical bool) bool {
	timeout := DeviceUpdateTimeout
	if critical {
		timeout = DeviceUpdateCriticalTimeout
	}

	select {
	case m.deviceUpdates <- devices:
		atomic.AddInt64(&m.updatesSent, 1)
		m.logger.Debugf("Sent device update (%d devices) - sent: %d, dropped: %d",
			len(devices), atomic.LoadInt64(&m.updatesSent), atomic.LoadInt64(&m.updatesDropped))
		return true
	case <-time.After(timeout):
		dropped := atomic.AddInt64(&m.updatesDropped, 1)

		// Log warning if we're dropping too many updates
		if dropped%DeviceUpdateDropThreshold == 0 {
			m.logger.Warnf("Device update channel congestion - dropped %d updates (sent: %d). Consider investigating consumer lag.",
				dropped, atomic.LoadInt64(&m.updatesSent))
		}

		if critical {
			m.logger.Errorf("Critical device update dropped after %v timeout - this may cause stale device state", timeout)
		} else {
			m.logger.Debugf("Device update dropped after %v timeout", timeout)
		}
		return false
	}
}

// GetUpdateMetrics returns channel health metrics
func (m *BridgeDevicePlugin) GetUpdateMetrics() (sent, dropped int64) {
	return atomic.LoadInt64(&m.updatesSent), atomic.LoadInt64(&m.updatesDropped)
}

// logChannelHealth periodically logs channel health metrics
func (m *BridgeDevicePlugin) logChannelHealth() {
	ticker := time.NewTicker(5 * time.Minute)
	defer ticker.Stop()

	for {
		select {
		case <-m.stop:
			return
		case <-ticker.C:
			sent, dropped := m.GetUpdateMetrics()
			if sent > 0 || dropped > 0 {
				dropRate := float64(dropped) / float64(sent+dropped) * 100
				m.logger.Infof("Device update channel health: sent=%d, dropped=%d (%.1f%% drop rate), buffer=%d/%d",
					sent, dropped, dropRate, len(m.deviceUpdates), cap(m.deviceUpdates))

				if dropRate > 10.0 { // More than 10% drop rate
					m.logger.Warnf("High device update drop rate (%.1f%%) indicates consumer overload", dropRate)
				}
			}
		}
	}
}
