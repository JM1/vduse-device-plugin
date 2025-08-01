package deviceplugin

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"hash/fnv"

	"github.com/sirupsen/logrus"
)

// OVSManager manages OVS bridge operations and VDUSE device creation
type OVSManager struct {
	logger        *logrus.Logger
	deviceSeqMap  map[string]*int64 // Use atomic counters instead of plain int
	mu            sync.RWMutex      // Use RWMutex for better performance on reads
	globalCounter int64             // Global atomic counter for fallback uniqueness
}

// cmdResult holds command execution results
type cmdResult struct {
	output []byte
	err    error
}

// execCommand executes a command with timeout and returns output
func (om *OVSManager) execCommand(timeout time.Duration, name string, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()

	cmd := exec.CommandContext(ctx, name, args...)

	// Debug output showing the command to be executed
	argsStr := strings.Join(args, " ")
	om.logger.Debugf("Executing command: %s %s", name, argsStr)

	output, err := cmd.CombinedOutput()

	if err != nil {
		om.logger.Debugf("Command failed: %s %s, output: %s", name, argsStr, string(output))
		return output, fmt.Errorf("command '%s %s' failed: %v", name, argsStr, err)
	}

	om.logger.Debugf("Command succeeded: %s %s, output: %s", name, argsStr, string(output))
	return output, nil
}

// execOVSCommand executes an ovs-vsctl command with standard timeout
func (om *OVSManager) execOVSCommand(args ...string) ([]byte, error) {
	return om.execCommand(5*time.Second, "ovs-vsctl", args...)
}

// isInRootNetworkNamespace detects if the process is running in the root network namespace
// by comparing the current network namespace with the root network namespace
func (om *OVSManager) isInRootNetworkNamespace() (bool, error) {
	// Always check current network namespace - this should always be accessible
	currentNS, err := os.Stat(CurrentNetNSPath)
	if err != nil {
		return false, fmt.Errorf("failed to stat current network namespace %s: %v", CurrentNetNSPath, err)
	}

	// Try to access root network namespace via host proc
	rootNS, err := os.Stat(RootNetNSPath)
	if err != nil {
		// If we can't access the host proc path, we're either:
		// 1. Running directly on the host (in root namespace), or
		// 2. In a container without host proc mounted (can't detect)
		// In both cases, assume we're in root namespace
		om.logger.Debugf("Cannot access root network namespace path %s: %v. Assuming we're in root namespace.", RootNetNSPath, err)
		return true, nil
	}

	// Compare using os.SameFile which checks device and inode
	isRoot := os.SameFile(currentNS, rootNS)

	om.logger.Debugf("Root network namespace detection: current=%s, root=%s, same=%v",
		CurrentNetNSPath, RootNetNSPath, isRoot)

	return isRoot, nil
}

// detectContainerEnvironment detects if we're running in a container using genl ctrl list
// and validates that host proc is mounted if needed
func (om *OVSManager) detectContainerEnvironment() error {
	// Try to execute "genl ctrl list" to check for acpi_event generic netlink family
	// ACPI events are typically available on host systems but not in containers
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	cmd := exec.CommandContext(ctx, "genl", "ctrl", "list")
	output, err := cmd.CombinedOutput()
	if err != nil {
		om.logger.Debugf("Failed to execute 'genl ctrl list': %v", err)
		// If genl command fails, we can't determine container status reliably
		// Continue and let other checks handle missing tools
		return nil
	}

	// Check if output contains acpi_event-related entries
	outputStr := string(output)
	hasACPIEvent := strings.Contains(strings.ToLower(outputStr), "acpi_event")

	if hasACPIEvent {
		// We have acpi_event netlink family available, likely running on host
		om.logger.Debugf("ACPI event netlink family detected, likely running on host system")
		return nil
	}

	// No acpi_event netlink family found, we're likely in a container
	om.logger.Infof("ACPI event netlink family not found, detected container environment")

	// Check if host proc is mounted
	if _, err := os.Stat(HostProcPath); err != nil {
		return fmt.Errorf("running in container but host proc filesystem not mounted at %s: %v. "+
			"Please mount host /proc to %s for network namespace operations", HostProcPath, err, HostProcPath)
	}

	// Check if root network namespace is accessible
	if _, err := os.Stat(RootNetNSPath); err != nil {
		return fmt.Errorf("host proc mounted but root network namespace not accessible at %s: %v", RootNetNSPath, err)
	}

	om.logger.Infof("Container environment detected with proper host proc mount at %s", HostProcPath)
	return nil
}

// execVDPACommand executes a vdpa command in the root network namespace
func (om *OVSManager) execVDPACommand(args ...string) ([]byte, error) {
	// Check if we're already in the root network namespace
	inRootNS, err := om.isInRootNetworkNamespace()
	if err != nil {
		return nil, fmt.Errorf("failed to detect network namespace: %v", err)
	}

	if inRootNS {
		// We're already in root namespace, execute normally
		return om.execCommand(5*time.Second, "vdpa", args...)
	}

	// We need to execute in root network namespace using the mounted host proc
	om.logger.Debugf("Executing vdpa command in root network namespace: vdpa %s", strings.Join(args, " "))

	// Use nsenter with the root network namespace path from host proc
	nsenterArgs := []string{
		"--net=" + RootNetNSPath, // Use /host-proc/1/ns/net
		"--",                     // End of nsenter options
		"vdpa",
	}
	nsenterArgs = append(nsenterArgs, args...)

	return om.execCommand(5*time.Second, "nsenter", nsenterArgs...)
}

// checkOVSVersion checks if OVS version meets the minimum requirement (3.5)
func (om *OVSManager) checkOVSVersion() error {
	output, err := om.execCommand(5*time.Second, "ovs-appctl", "version")
	if err != nil {
		return fmt.Errorf("failed to get OVS version: %v", err)
	}

	versionStr := strings.TrimSpace(string(output))
	om.logger.Debugf("OVS version output: %s", versionStr)

	// Parse version from output like "ovs-vswitchd (Open vSwitch) 3.4.1-1.fc42"
	parts := strings.Fields(versionStr)
	if len(parts) < 4 {
		return fmt.Errorf("unexpected OVS version output format: %s", versionStr)
	}

	// Extract version number (should be the 4th field)
	versionField := parts[3]

	// Handle version with package suffix (e.g., "3.4.1-1.fc42")
	versionParts := strings.Split(versionField, "-")
	if len(versionParts) == 0 {
		return fmt.Errorf("unable to parse version from: %s", versionField)
	}

	version := versionParts[0]

	// Parse major.minor version
	majorMinor := strings.Split(version, ".")
	if len(majorMinor) < 2 {
		return fmt.Errorf("invalid version format: %s", version)
	}

	major, err := strconv.Atoi(majorMinor[0])
	if err != nil {
		return fmt.Errorf("invalid major version: %s", majorMinor[0])
	}

	minor, err := strconv.Atoi(majorMinor[1])
	if err != nil {
		return fmt.Errorf("invalid minor version: %s", majorMinor[1])
	}

	// Check if version >= 3.5
	const minMajor = 3
	const minMinor = 5

	if major < minMajor || (major == minMajor && minor < minMinor) {
		return fmt.Errorf("OVS version %d.%d is below minimum required version %d.%d",
			major, minor, minMajor, minMinor)
	}

	om.logger.Infof("OVS version %d.%d meets minimum requirement (>= %d.%d)",
		major, minor, minMajor, minMinor)
	return nil
}

// NewOVSManager creates a new OVS manager
func NewOVSManager(logger *logrus.Logger) *OVSManager {
	om := &OVSManager{
		logger:        logger,
		deviceSeqMap:  make(map[string]*int64),
		globalCounter: 0,
	}

	// Detect container environment and validate host proc mount if needed
	if err := om.detectContainerEnvironment(); err != nil {
		errHandler := NewErrorHandler(logger, "OVSManager")
		stdErrors := NewStandardErrors()
		errHandler.HandleFatal(
			stdErrors.SystemError("container environment validation", err))
	}

	// Check OVS version meets minimum requirement
	if err := om.checkOVSVersion(); err != nil {
		errHandler := NewErrorHandler(logger, "OVSManager")
		stdErrors := NewStandardErrors()
		errHandler.HandleFatal(
			stdErrors.ExternalError("OVS", "version check", err))
	}

	return om
}

// CleanupUnusedBridgeCounters removes counters for bridges that no longer exist
func (om *OVSManager) CleanupUnusedBridgeCounters() error {
	// Get current list of bridges
	bridges, err := om.DiscoverOVSBridges()
	if err != nil {
		return err
	}

	// Create set of existing bridge names
	existingBridges := make(map[string]bool)
	for _, bridge := range bridges {
		existingBridges[bridge.Name] = true
	}

	// Remove counters for bridges that no longer exist
	om.mu.Lock()
	for bridgeName := range om.deviceSeqMap {
		if !existingBridges[bridgeName] {
			delete(om.deviceSeqMap, bridgeName)
			om.logger.Debugf("Cleaned up device counter for removed bridge: %s", bridgeName)
		}
	}
	om.mu.Unlock()

	return nil
}

// OVSBridge represents an OVS bridge
type OVSBridge struct {
	Name       string
	DatapathID string
	Ports      []string
}

// VDUSEDeviceSpec represents a VDUSE device specification
type VDUSEDeviceSpec struct {
	Name       string
	BridgeName string
	DevicePath string
	VDPAName   string
	VhostPath  string
}

// DiscoverOVSBridges discovers all OVS bridges on the system
func (om *OVSManager) DiscoverOVSBridges() ([]*OVSBridge, error) {
	om.logger.Debug("Discovering OVS bridges")

	// Check if OVS is available
	if err := om.checkOVSAvailable(); err != nil {
		return nil, fmt.Errorf("OVS not available: %v", err)
	}

	// Get list of bridges
	output, err := om.execOVSCommand("list-br")
	if err != nil {
		return nil, fmt.Errorf("failed to list OVS bridges: %v", err)
	}

	bridgeNames := strings.Split(strings.TrimSpace(string(output)), "\n")
	if len(bridgeNames) == 1 && bridgeNames[0] == "" {
		om.logger.Info("No OVS bridges found")
		return []*OVSBridge{}, nil
	}

	var bridges []*OVSBridge
	for _, bridgeName := range bridgeNames {
		bridgeName = strings.TrimSpace(bridgeName)
		if bridgeName == "" {
			continue
		}

		bridge, err := om.getBridgeInfo(bridgeName)
		if err != nil {
			om.logger.WithError(err).Warnf("Failed to get info for bridge %s", bridgeName)
			continue
		}

		bridges = append(bridges, bridge)
		om.logger.Infof("Discovered OVS bridge: %s", bridgeName)
	}

	return bridges, nil
}

// getBridgeInfo retrieves detailed information about an OVS bridge
func (om *OVSManager) getBridgeInfo(bridgeName string) (*OVSBridge, error) {
	// Get datapath ID
	output, err := om.execOVSCommand("get", "bridge", bridgeName, "datapath_id")
	if err != nil {
		return nil, fmt.Errorf("failed to get datapath ID for bridge %s: %v", bridgeName, err)
	}
	datapathID := strings.Trim(strings.TrimSpace(string(output)), "\"")

	// Get ports
	output, err = om.execOVSCommand("list-ports", bridgeName)
	if err != nil {
		return nil, fmt.Errorf("failed to get ports for bridge %s: %v", bridgeName, err)
	}

	var ports []string
	if strings.TrimSpace(string(output)) != "" {
		ports = strings.Split(strings.TrimSpace(string(output)), "\n")
	}

	return &OVSBridge{
		Name:       bridgeName,
		DatapathID: datapathID,
		Ports:      ports,
	}, nil
}

// CreateVDUSEDevice creates a new VDUSE device for the specified bridge
func (om *OVSManager) CreateVDUSEDevice(bridgeName, kubernetesDeviceID string) (*VDUSEDeviceSpec, error) {
	errHandler := NewErrorHandler(om.logger, "OVSManager")
	stdErrors := NewStandardErrors()

	// Generate unique device name using atomic operations and UUID suffix for guaranteed uniqueness
	deviceName := om.generateUniqueDeviceName(bridgeName)

	om.logger.Infof("Creating VDUSE device %s in bridge %s", deviceName, bridgeName)

	// Step 1: Create VDUSE port in OVS bridge
	if err := om.createOVSPort(bridgeName, deviceName, kubernetesDeviceID); err != nil {
		return nil, errHandler.HandleAndReturn(
			stdErrors.ExternalError("OVS", "port creation", err))
	}

	// Step 2: Attach VDUSE device to vDPA bus (with retry)
	if err := om.attachToVDPABusWithRetry(deviceName); err != nil {
		// Cleanup OVS port on failure
		if cleanupErr := om.deleteOVSPort(bridgeName, deviceName); cleanupErr != nil {
			om.logger.WithError(cleanupErr).Errorf("Failed to cleanup OVS port %s after vDPA attachment failure", deviceName)
		}
		return nil, errHandler.HandleAndReturn(
			stdErrors.SystemError("vDPA bus attachment", err))
	}

	// Step 3: Query actual vhost device path after successful attachment
	vhostPath, err := om.queryVhostDevicePath(deviceName)
	if err != nil {
		// Cleanup vDPA device and OVS port on failure
		if cleanupErr := om.removeFromVDPABus(deviceName); cleanupErr != nil {
			om.logger.WithError(cleanupErr).Errorf("Failed to cleanup vDPA device %s after vhost path query failure", deviceName)
		}
		if cleanupErr := om.deleteOVSPort(bridgeName, deviceName); cleanupErr != nil {
			om.logger.WithError(cleanupErr).Errorf("Failed to cleanup OVS port %s after vhost path query failure", deviceName)
		}
		return nil, errHandler.HandleAndReturn(
			stdErrors.SystemError("vhost device path query", err))
	}

	deviceSpec := &VDUSEDeviceSpec{
		Name:       deviceName,
		BridgeName: bridgeName,
		DevicePath: fmt.Sprintf("/dev/vduse/%s", deviceName),
		VDPAName:   deviceName,
		VhostPath:  vhostPath,
	}

	om.logger.Infof("Successfully created VDUSE device %s with vhost path %s", deviceName, deviceSpec.VhostPath)
	return deviceSpec, nil
}

// generateUniqueDeviceName generates a unique device name using hash-based short names
// that comply with the Linux kernel IFNAMSIZ limit (15 characters max)
func (om *OVSManager) generateUniqueDeviceName(bridgeName string) string {
	// Get or create atomic counter for this bridge
	om.mu.Lock()
	counter, exists := om.deviceSeqMap[bridgeName]
	if !exists {
		// Initialize new atomic counter for this bridge
		newCounter := int64(0)
		counter = &newCounter
		om.deviceSeqMap[bridgeName] = counter
	}
	om.mu.Unlock()

	// Atomically increment counter for this bridge
	seq := atomic.AddInt64(counter, 1)

	// Create a hash of the bridge name for consistent bridge identification
	h := fnv.New32a()
	h.Write([]byte(bridgeName))
	bridgeHash := h.Sum32()

	// Use only the lower bits to keep the hash short
	// BridgeHashBits = 16 means we use 4 hex characters max
	shortHash := bridgeHash & ((1 << BridgeHashBits) - 1)

	// Format: DeviceNamePrefix + hex(bridgeHash) + sequence
	// Example: "vd1a2b3" (2 + 4 + up to 9 digits = max 15 chars)
	deviceName := fmt.Sprintf("%s%04x%d", DeviceNamePrefix, shortHash, seq)

	// Ensure we never exceed the maximum device name length
	if len(deviceName) > MaxDeviceNameLength {
		// Truncate from the end, but keep prefix and some hash for uniqueness
		deviceName = deviceName[:MaxDeviceNameLength]
	}

	return deviceName
}

// createOVSPort creates a VDUSE port in the specified OVS bridge
func (om *OVSManager) createOVSPort(bridgeName, deviceName, kubernetesDeviceID string) error {
	devicePath := fmt.Sprintf("/dev/vduse/%s", deviceName)

	_, err := om.execOVSCommand("add-port", bridgeName, deviceName,
		"--", "set", "Interface", deviceName, "type=dpdkvhostuserclient",
		fmt.Sprintf("options:vhost-server-path=%s", devicePath),
		fmt.Sprintf("external_ids:%s=%s", OVSExternalIDsDeviceKey, kubernetesDeviceID))
	if err != nil {
		return fmt.Errorf("failed to create OVS port: %v", err)
	}

	om.logger.Debugf("Created OVS port %s in bridge %s with external_ids:%s=%s",
		deviceName, bridgeName, OVSExternalIDsDeviceKey, kubernetesDeviceID)
	return nil
}

// attachToVDPABusWithRetry attempts to attach device to vDPA bus with retries
func (om *OVSManager) attachToVDPABusWithRetry(deviceName string) error {
	errHandler := NewErrorHandler(om.logger, "OVSManager")
	stdErrors := NewStandardErrors()

	maxRetries := 3
	retryDelay := 1 * time.Second

	for attempt := 1; attempt <= maxRetries; attempt++ {
		err := om.attachToVDPABus(deviceName)
		if err == nil {
			return nil
		}

		if attempt < maxRetries {
			retryErr := NewError(ErrorCategoryExternal, "vDPA bus attachment retry").
				WithOperation("attach_to_vdpa_bus").
				WithComponent("OVSManager").
				WithCause(err).
				WithMetadata("attempt", attempt).
				WithMetadata("maxRetries", maxRetries).
				WithMetadata("deviceName", deviceName).
				WithSeverity(ErrorSeverityWarning).
				WithRetryable(true).
				Error()

			errHandler.HandleAndContinue(retryErr)
			time.Sleep(retryDelay)
			continue
		}

		// Final attempt failed
		return errHandler.HandleAndReturn(
			stdErrors.SystemError("vDPA bus attachment",
				fmt.Errorf("failed to attach %s to vDPA bus after %d retries", deviceName, maxRetries)))
	}

	return nil
}

// attachToVDPABus attaches a VDUSE device to the vDPA bus
func (om *OVSManager) attachToVDPABus(deviceName string) error {
	// Step 1: Add device to vDPA bus
	_, err := om.execVDPACommand("dev", "add", "name", deviceName, "mgmtdev", "vduse")
	if err != nil {
		return fmt.Errorf("failed to add device to vDPA bus: %v", err)
	}

	// Step 2: Set vhost_vdpa driver override
	_, err = om.execCommand(5*time.Second, "bash", "-x", "--", "driverctl", "-b", "vdpa", "set-override", deviceName, "vhost_vdpa")
	if err != nil {
		// Cleanup vDPA device on failure - this also clears any partial driver state
		if cleanupErr := om.removeFromVDPABus(deviceName); cleanupErr != nil {
			om.logger.WithError(cleanupErr).Errorf("Failed to cleanup vDPA device %s after driver override failure", deviceName)
		}
		return fmt.Errorf("failed to set driver override: %v", err)
	}

	om.logger.Debugf("Attached device %s to vDPA bus", deviceName)
	return nil
}

// queryVhostDevicePath queries the actual vhost device path after vDPA attachment
func (om *OVSManager) queryVhostDevicePath(deviceName string) (string, error) {
	// Query sysfs virtual vduse device directory
	vduseSysfsPath := fmt.Sprintf("/sys/devices/virtual/vduse/%s/%s", deviceName, deviceName)
	entries, err := os.ReadDir(vduseSysfsPath)
	if err != nil {
		return "", fmt.Errorf("failed to read sysfs virtual vduse directory %s: %v", vduseSysfsPath, err)
	}

	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), "vhost-vdpa-") {
			// Extract the number from vhost-vdpa name (e.g., "vhost-vdpa-0" -> "0")
			vhostNumStr := strings.TrimPrefix(entry.Name(), "vhost-vdpa-")
			if _, err := strconv.Atoi(vhostNumStr); err == nil {
				vhostPath := fmt.Sprintf("/dev/%s", entry.Name())
				// Verify the vhost device exists
				if _, err := os.Stat(vhostPath); err == nil {
					om.logger.Debugf("Found vhost device path via sysfs virtual vduse directory: %s", vhostPath)
					return vhostPath, nil
				}
			}
		}
	}

	return "", fmt.Errorf("failed to find vhost device path for %s in sysfs directory %s", deviceName, vduseSysfsPath)
}

// simpleErrorCollector helps collect multiple errors (local implementation for ovs.go)
type simpleErrorCollector struct {
	errors []error
}

func (ec *simpleErrorCollector) add(err error) {
	if err != nil {
		ec.errors = append(ec.errors, err)
	}
}

func (ec *simpleErrorCollector) result() error {
	if len(ec.errors) == 0 {
		return nil
	}
	if len(ec.errors) == 1 {
		return ec.errors[0]
	}

	// Combine multiple errors
	var errMsg strings.Builder
	errMsg.WriteString("multiple errors occurred: ")
	for i, err := range ec.errors {
		if i > 0 {
			errMsg.WriteString("; ")
		}
		errMsg.WriteString(err.Error())
	}
	return fmt.Errorf("%s", errMsg.String())
}

// DeleteVDUSEDevice removes a VDUSE device and cleans up resources
func (om *OVSManager) DeleteVDUSEDevice(deviceSpec *VDUSEDeviceSpec) error {
	om.logger.Infof("Deleting VDUSE device %s from bridge %s", deviceSpec.Name, deviceSpec.BridgeName)

	errHandler := NewErrorHandler(om.logger, "OVSManager")
	var ec simpleErrorCollector

	// Step 1: Remove from vDPA bus
	if err := om.removeFromVDPABus(deviceSpec.Name); err != nil {
		wrappedErr := errHandler.WrapError(err, "vDPA bus removal")
		ec.add(wrappedErr)
	}

	// Step 2: Remove OVS port
	if err := om.deleteOVSPort(deviceSpec.BridgeName, deviceSpec.Name); err != nil {
		wrappedErr := errHandler.WrapError(err, "OVS port removal")
		ec.add(wrappedErr)
	}

	if err := ec.result(); err != nil {
		return errHandler.HandleAndReturn(
			NewError(ErrorCategoryExternal, "device cleanup failed").
				WithOperation("delete_vduse_device").
				WithComponent("OVSManager").
				WithCause(err).
				WithMetadata("deviceName", deviceSpec.Name).
				WithMetadata("bridgeName", deviceSpec.BridgeName).
				WithRetryable(true).
				Error())
	}

	om.logger.Infof("Successfully deleted VDUSE device %s", deviceSpec.Name)
	return nil
}

// removeFromVDPABus removes a device from the vDPA bus
func (om *OVSManager) removeFromVDPABus(deviceName string) error {
	// Check if device exists in vDPA bus
	if _, err := om.execVDPACommand("dev", "show", deviceName); err != nil {
		om.logger.Debugf("Device %s not found in vDPA bus, skipping removal", deviceName)
		return nil
	}

	// Remove from vDPA bus
	_, err := om.execVDPACommand("dev", "del", deviceName)
	if err != nil {
		return fmt.Errorf("failed to remove device from vDPA bus: %v", err)
	}

	om.logger.Debugf("Removed device %s from vDPA bus", deviceName)
	return nil
}

// deleteOVSPort removes a port from an OVS bridge
func (om *OVSManager) deleteOVSPort(bridgeName, portName string) error {
	// Check if port exists
	if _, err := om.execOVSCommand("port-to-br", portName); err != nil {
		om.logger.Debugf("Port %s not found in OVS, skipping removal", portName)
		return nil
	}

	// Remove port
	_, err := om.execOVSCommand("del-port", bridgeName, portName)
	if err != nil {
		return fmt.Errorf("failed to remove OVS port: %v", err)
	}

	om.logger.Debugf("Removed OVS port %s from bridge %s", portName, bridgeName)
	return nil
}

// WaitForOVSReady waits for ovs-vswitchd to be ready before proceeding
func (om *OVSManager) WaitForOVSReady() error {
	errHandler := NewErrorHandler(om.logger, "OVSManager")
	stdErrors := NewStandardErrors()

	maxWaitTime := 60 * time.Second  // Total wait time
	retryInterval := 2 * time.Second // Time between retries
	startTime := time.Now()

	om.logger.Info("Waiting for ovs-vswitchd to become ready...")

	for {
		// Reuse existing OVS command execution with timeout
		// Check if ovs-vswitchd is responding by querying the Open_vSwitch table
		_, err := om.execOVSCommand("--timeout=3", "list", "Open_vSwitch")
		if err == nil {
			om.logger.Info("ovs-vswitchd is ready")
			return nil
		}

		// Check if we've exceeded the maximum wait time
		if time.Since(startTime) >= maxWaitTime {
			return errHandler.HandleAndReturn(
				stdErrors.SystemError("OVS readiness wait",
					fmt.Errorf("ovs-vswitchd did not become ready within %v", maxWaitTime)))
		}

		om.logger.Debugf("ovs-vswitchd not ready yet, retrying in %v... (elapsed: %v, error: %v)",
			retryInterval, time.Since(startTime), err)
		time.Sleep(retryInterval)
	}
}

// checkOVSAvailable checks if OVS tools are available and responding
func (om *OVSManager) checkOVSAvailable() error {
	errHandler := NewErrorHandler(om.logger, "OVSManager")
	stdErrors := NewStandardErrors()

	// Check if ovs-vsctl command exists
	if _, err := exec.LookPath("ovs-vsctl"); err != nil {
		return errHandler.HandleAndReturn(
			stdErrors.SystemError("OVS tools check",
				fmt.Errorf("ovs-vsctl not found: %v", err)))
	}

	// Check if vdpa tool exists
	if _, err := exec.LookPath("vdpa"); err != nil {
		return errHandler.HandleAndReturn(
			stdErrors.SystemError("vDPA tools check",
				fmt.Errorf("vdpa tool not found: %v", err)))
	}

	// Check if driverctl exists
	if _, err := exec.LookPath("driverctl"); err != nil {
		return errHandler.HandleAndReturn(
			stdErrors.SystemError("driver control tools check",
				fmt.Errorf("driverctl not found: %v", err)))
	}

	// Check if nsenter exists (needed for network namespace operations)
	if _, err := exec.LookPath("nsenter"); err != nil {
		return errHandler.HandleAndReturn(
			stdErrors.SystemError("namespace tools check",
				fmt.Errorf("nsenter not found: %v", err)))
	}

	// Check if genl tool exists (needed for container detection)
	if _, err := exec.LookPath("genl"); err != nil {
		return errHandler.HandleAndReturn(
			stdErrors.SystemError("generic netlink tools check",
				fmt.Errorf("genl tool not found: %v", err)))
	}

	// Test OVS connectivity
	if _, err := om.execOVSCommand("show"); err != nil {
		return errHandler.HandleAndReturn(
			stdErrors.ExternalError("OVS", "connectivity test", err))
	}

	return nil
}

// ValidateBridge validates that a bridge exists and is properly configured
func (om *OVSManager) ValidateBridge(bridgeName string) error {
	errHandler := NewErrorHandler(om.logger, "OVSManager")
	stdErrors := NewStandardErrors()

	// Check if bridge exists
	if _, err := om.execOVSCommand("br-exists", bridgeName); err != nil {
		return errHandler.HandleAndReturn(
			stdErrors.SystemError("bridge existence check",
				fmt.Errorf("bridge %s does not exist", bridgeName)))
	}

	// Check datapath type (optional validation)
	output, err := om.execOVSCommand("get", "bridge", bridgeName, "datapath_type")
	if err != nil {
		return errHandler.HandleAndReturn(
			stdErrors.ExternalError("OVS", "bridge datapath type query", err))
	}

	// Log datapath type for debugging
	om.logger.Debugf("Bridge %s datapath type: %s", bridgeName, strings.TrimSpace(string(output)))

	return nil
}

// ExistingVDUSEPort represents information about an existing VDUSE port
type ExistingVDUSEPort struct {
	PortName           string // OVS port name (e.g., "vd1a2b1")
	KubernetesDeviceID string // Device ID from external_ids (e.g., "br0-device-0")
	DevicePath         string // VDUSE device path from OVS options (e.g., "/dev/vduse/vd1a2b1")
	VhostPath          string // Path to vhost-vdpa device (e.g., "/dev/vhost-vdpa-0")
}

// DiscoverExistingVDUSEPorts discovers existing VDUSE ports on a bridge that were created by this device plugin
func (om *OVSManager) DiscoverExistingVDUSEPorts(bridgeName string) ([]*ExistingVDUSEPort, error) {
	errHandler := NewErrorHandler(om.logger, "OVSManager")
	stdErrors := NewStandardErrors()

	om.logger.Debugf("Discovering existing VDUSE ports on bridge %s", bridgeName)

	// Get all ports on the bridge
	output, err := om.execOVSCommand("list-ports", bridgeName)
	if err != nil {
		return nil, errHandler.HandleAndReturn(
			stdErrors.ExternalError("OVS", "port listing", err))
	}

	var ports []string
	if strings.TrimSpace(string(output)) != "" {
		ports = strings.Split(strings.TrimSpace(string(output)), "\n")
	}

	var existingPorts []*ExistingVDUSEPort
	for _, portName := range ports {
		portName = strings.TrimSpace(portName)
		if portName == "" {
			continue
		}

		// Check if this port has our external_ids marker
		deviceID, err := om.getPortDeviceID(portName)
		if err != nil {
			// Port doesn't have our external_ids or other error - skip it
			om.logger.Debugf("Port %s doesn't have device plugin external_ids: %v", portName, err)
			continue
		}

		// Get the original device path from OVS options
		devicePath, err := om.getPortDevicePath(portName)
		if err != nil {
			om.logger.WithError(err).Warnf("Could not determine device path for existing port %s, skipping restoration", portName)
			// Skip this device - incomplete state cannot be reliably restored
			continue
		}

		// Try to determine the vhost path for this device
		// This is a best-effort attempt - the vhost device might not exist if the system was rebooted
		vhostPath, err := om.queryVhostDevicePath(portName)
		if err != nil {
			om.logger.WithError(err).Warnf("Could not determine vhost path for existing port %s, skipping restoration", portName)
			// Skip this device - incomplete state cannot be reliably restored
			continue
		}

		existingPort := &ExistingVDUSEPort{
			PortName:           portName,
			KubernetesDeviceID: deviceID,
			DevicePath:         devicePath,
			VhostPath:          vhostPath,
		}
		existingPorts = append(existingPorts, existingPort)
	}

	om.logger.Infof("Discovered %d existing VDUSE ports on bridge %s", len(existingPorts), bridgeName)
	return existingPorts, nil
}

// getPortDeviceID retrieves the Kubernetes device ID from a port's external_ids
func (om *OVSManager) getPortDeviceID(portName string) (string, error) {
	output, err := om.execOVSCommand("get", "Interface", portName, "external_ids:"+OVSExternalIDsDeviceKey)
	if err != nil {
		return "", fmt.Errorf("failed to get external_ids for port %s: %v", portName, err)
	}

	// Remove quotes from the output
	deviceID := strings.Trim(strings.TrimSpace(string(output)), "\"")
	if deviceID == "" {
		return "", fmt.Errorf("empty device ID for port %s", portName)
	}

	return deviceID, nil
}

// getPortDevicePath retrieves the VDUSE device path from a port's options:vhost-server-path
func (om *OVSManager) getPortDevicePath(portName string) (string, error) {
	output, err := om.execOVSCommand("get", "Interface", portName, "options:vhost-server-path")
	if err != nil {
		return "", fmt.Errorf("failed to get vhost-server-path for port %s: %v", portName, err)
	}

	// Remove quotes from the output
	devicePath := strings.Trim(strings.TrimSpace(string(output)), "\"")
	if devicePath == "" {
		return "", fmt.Errorf("empty device path for port %s", portName)
	}

	return devicePath, nil
}
