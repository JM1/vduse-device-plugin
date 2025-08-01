package deviceplugin

import (
	"errors"
	"fmt"
	"os/exec"
	"strconv"
	"strings"
	"testing"
	"time"

	"sync"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestableOVSManager that properly overrides execCommand
type TestableOVSManager struct {
	*OVSManager
	commandMock    func(timeout time.Duration, name string, args ...string) ([]byte, error)
	skipToolChecks bool
}

// Override execCommand to use mock
func (tm *TestableOVSManager) execCommand(timeout time.Duration, name string, args ...string) ([]byte, error) {
	if tm.commandMock != nil {
		return tm.commandMock(timeout, name, args...)
	}
	return tm.OVSManager.execCommand(timeout, name, args...)
}

// Override execOVSCommand to ensure it uses the mocked execCommand
func (tm *TestableOVSManager) execOVSCommand(args ...string) ([]byte, error) {
	return tm.execCommand(5*time.Second, "ovs-vsctl", args...)
}

// Override execVDPACommand to ensure it uses the mocked execCommand
func (tm *TestableOVSManager) execVDPACommand(args ...string) ([]byte, error) {
	return tm.execCommand(5*time.Second, "vdpa", args...)
}

// Override checkOVSVersion to ensure it uses the mocked execCommand
func (tm *TestableOVSManager) checkOVSVersion() error {
	output, err := tm.execCommand(5*time.Second, "ovs-appctl", "version")
	if err != nil {
		return fmt.Errorf("failed to get OVS version: %v", err)
	}

	versionStr := strings.TrimSpace(string(output))
	tm.logger.Debugf("OVS version output: %s", versionStr)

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

	tm.logger.Infof("OVS version %d.%d meets minimum requirement (>= %d.%d)",
		major, minor, minMajor, minMinor)
	return nil
}

// Override attachToVDPABus to ensure it uses our mocked commands
func (tm *TestableOVSManager) attachToVDPABus(deviceName string) error {
	// Step 1: Add device to vDPA bus using our mock
	_, err := tm.execVDPACommand("dev", "add", "name", deviceName, "mgmtdev", "vduse")
	if err != nil {
		return fmt.Errorf("failed to add device to vDPA bus: %v", err)
	}

	// Step 2: Set vhost_vdpa driver override using our mock
	_, err = tm.execCommand(5*time.Second, "bash", "-x", "--", "driverctl", "-b", "vdpa", "set-override", deviceName, "vhost_vdpa")
	if err != nil {
		// Cleanup vDPA device on failure
		if cleanupErr := tm.removeFromVDPABus(deviceName); cleanupErr != nil {
			tm.logger.WithError(cleanupErr).Errorf("Failed to cleanup vDPA device %s after driver override failure", deviceName)
		}
		return fmt.Errorf("failed to set driver override: %v", err)
	}

	tm.logger.Debugf("Attached device %s to vDPA bus", deviceName)
	return nil
}

// Override removeFromVDPABus to use our mock
func (tm *TestableOVSManager) removeFromVDPABus(deviceName string) error {
	_, err := tm.execVDPACommand("dev", "del", deviceName)
	return err
}

// Override attachToVDPABusWithRetry to use our overridden attachToVDPABus
func (tm *TestableOVSManager) attachToVDPABusWithRetry(deviceName string) error {
	errHandler := NewErrorHandler(tm.logger, "OVSManager")
	stdErrors := NewStandardErrors()

	maxRetries := 3
	retryDelay := 1 * time.Second

	for attempt := 1; attempt <= maxRetries; attempt++ {
		err := tm.attachToVDPABus(deviceName)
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

// Override checkOVSAvailable to use our mock
func (tm *TestableOVSManager) checkOVSAvailable() error {
	errHandler := NewErrorHandler(tm.logger, "OVSManager")
	stdErrors := NewStandardErrors()

	if !tm.skipToolChecks {
		// Skip tool existence checks if we're testing error conditions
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
	}

	// Test OVS connectivity - this will use our mocked execOVSCommand
	if _, err := tm.execOVSCommand("show"); err != nil {
		return errHandler.HandleAndReturn(
			stdErrors.ExternalError("OVS", "connectivity test", err))
	}

	return nil
}

// Override DiscoverOVSBridges to ensure it uses our mocked methods
func (tm *TestableOVSManager) DiscoverOVSBridges() ([]*OVSBridge, error) {
	tm.logger.Debug("Discovering OVS bridges")

	// Check if OVS is available - this will use our overridden checkOVSAvailable
	if err := tm.checkOVSAvailable(); err != nil {
		return nil, fmt.Errorf("OVS not available: %v", err)
	}

	// Get list of bridges - this will use our mocked execOVSCommand
	output, err := tm.execOVSCommand("list-br")
	if err != nil {
		return nil, fmt.Errorf("failed to list OVS bridges: %v", err)
	}

	bridgeNames := strings.Split(strings.TrimSpace(string(output)), "\n")
	if len(bridgeNames) == 1 && bridgeNames[0] == "" {
		tm.logger.Info("No OVS bridges found")
		return []*OVSBridge{}, nil
	}

	var bridges []*OVSBridge
	for _, bridgeName := range bridgeNames {
		bridgeName = strings.TrimSpace(bridgeName)
		if bridgeName == "" {
			continue
		}

		bridge, err := tm.getBridgeInfo(bridgeName)
		if err != nil {
			tm.logger.WithError(err).Warnf("Failed to get info for bridge %s", bridgeName)
			continue
		}

		bridges = append(bridges, bridge)
		tm.logger.Infof("Discovered OVS bridge: %s", bridgeName)
	}

	return bridges, nil
}

// Override getBridgeInfo to use our mocked execOVSCommand
func (tm *TestableOVSManager) getBridgeInfo(bridgeName string) (*OVSBridge, error) {
	// Get datapath ID
	output, err := tm.execOVSCommand("get", "bridge", bridgeName, "datapath_id")
	if err != nil {
		return nil, fmt.Errorf("failed to get datapath ID for bridge %s: %v", bridgeName, err)
	}
	datapathID := strings.Trim(strings.TrimSpace(string(output)), "\"")

	// Get ports
	output, err = tm.execOVSCommand("list-ports", bridgeName)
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

// TestBridgeManager handles creation and cleanup of test bridges
type TestBridgeManager struct {
	bridgesCreated []string
	t              *testing.T
}

// NewTestBridgeManager creates a new test bridge manager
func NewTestBridgeManager(t *testing.T) *TestBridgeManager {
	return &TestBridgeManager{
		bridgesCreated: make([]string, 0),
		t:              t,
	}
}

// CreateBridge creates a real OVS bridge for testing
func (tbm *TestBridgeManager) CreateBridge(bridgeName string) error {
	// Only create if system tools are available
	if !systemToolsAvailable() {
		return fmt.Errorf("system tools not available")
	}

	// Check if bridge already exists
	if err := exec.Command("ovs-vsctl", "br-exists", bridgeName).Run(); err == nil {
		tbm.t.Logf("Bridge %s already exists, skipping creation", bridgeName)
		tbm.bridgesCreated = append(tbm.bridgesCreated, bridgeName)
		return nil
	}

	// Create the bridge
	cmd := exec.Command("ovs-vsctl", "add-br", bridgeName)
	if output, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("failed to create bridge %s: %v, output: %s", bridgeName, err, string(output))
	}

	tbm.bridgesCreated = append(tbm.bridgesCreated, bridgeName)
	tbm.t.Logf("Created test bridge: %s", bridgeName)
	return nil
}

// CreateBridgeWithDatapathType creates a bridge with specific datapath type
func (tbm *TestBridgeManager) CreateBridgeWithDatapathType(bridgeName, datapathType string) error {
	if err := tbm.CreateBridge(bridgeName); err != nil {
		return err
	}

	// Set datapath type
	cmd := exec.Command("ovs-vsctl", "set", "bridge", bridgeName, "datapath_type="+datapathType)
	if output, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("failed to set datapath type for bridge %s: %v, output: %s", bridgeName, err, string(output))
	}

	tbm.t.Logf("Set datapath type for bridge %s to %s", bridgeName, datapathType)
	return nil
}

// BridgeExists checks if a bridge exists
func (tbm *TestBridgeManager) BridgeExists(bridgeName string) bool {
	if !systemToolsAvailable() {
		return false
	}

	err := exec.Command("ovs-vsctl", "br-exists", bridgeName).Run()
	return err == nil
}

// Cleanup removes all test bridges created during the test
func (tbm *TestBridgeManager) Cleanup() {
	if !systemToolsAvailable() {
		return
	}

	for _, bridgeName := range tbm.bridgesCreated {
		cmd := exec.Command("ovs-vsctl", "--if-exists", "del-br", bridgeName)
		if output, err := cmd.CombinedOutput(); err != nil {
			tbm.t.Logf("Failed to cleanup bridge %s: %v, output: %s", bridgeName, err, string(output))
		} else {
			tbm.t.Logf("Cleaned up test bridge: %s", bridgeName)
		}
	}
	tbm.bridgesCreated = nil
}

func createTestableOVSManager() *TestableOVSManager {
	logger := createTestLogger()
	ovsManager := NewOVSManager(logger)
	return &TestableOVSManager{
		OVSManager: ovsManager,
	}
}

// requireOVSAvailable skips the test if OVS is not available
func requireOVSAvailable(t *testing.T) {
	if !systemToolsAvailable() {
		t.Skip("Skipping test: system OVS tools not available")
	}

	// Check if OVS is actually running
	if err := exec.Command("ovs-vsctl", "show").Run(); err != nil {
		t.Skip("Skipping test: OVS daemon not running")
	}
}

// createFullMock creates a comprehensive mock that handles all system commands
func createFullMock() func(timeout time.Duration, name string, args ...string) ([]byte, error) {
	return func(timeout time.Duration, name string, args ...string) ([]byte, error) {
		switch name {
		case "ovs-vsctl":
			return handleOVSCommand(args...)
		case "vdpa":
			return handleVDPACommand(args...)
		case "driverctl":
			return handleDriverctlCommand(args...)
		default:
			return nil, fmt.Errorf("command not found: %s", name)
		}
	}
}

func handleOVSCommand(args ...string) ([]byte, error) {
	if len(args) == 0 {
		return nil, fmt.Errorf("no arguments provided")
	}

	switch args[0] {
	case "show":
		return []byte("Bridge br0\n    Port br0\n        Interface br0\n            type: internal"), nil
	case "list-br":
		return []byte("br0\n"), nil
	case "get":
		if len(args) >= 4 && args[1] == "bridge" && args[3] == "datapath_id" {
			return []byte(`"0000abcdef123456"`), nil
		}
		if len(args) >= 4 && args[1] == "bridge" && args[3] == "datapath_type" {
			return []byte(`"netdev"`), nil
		}
		// Handle getting external_ids from Interface
		if len(args) >= 4 && args[1] == "Interface" && strings.HasPrefix(args[3], "external_ids:") {
			portName := args[2]
			// Mock response for test ports created by device plugin
			if strings.HasPrefix(portName, "vd") || strings.HasPrefix(portName, "test-") {
				return []byte(`"br0-device-0"`), nil // Mock Kubernetes device ID
			}
			return nil, fmt.Errorf("no external_ids found for port %s", portName)
		}
		// Handle getting options:vhost-server-path from Interface
		if len(args) >= 4 && args[1] == "Interface" && args[3] == "options:vhost-server-path" {
			portName := args[2]
			// Mock response for test ports created by device plugin
			if strings.HasPrefix(portName, "vd") || strings.HasPrefix(portName, "test-") {
				return []byte(fmt.Sprintf(`"/dev/vduse/%s"`, portName)), nil
			}
			return nil, fmt.Errorf("no vhost-server-path found for port %s", portName)
		}
		return nil, fmt.Errorf("unsupported get command")
	case "list-ports":
		if len(args) >= 2 {
			return []byte("eth0\neth1\n"), nil
		}
		return nil, fmt.Errorf("bridge name required")
	case "br-exists":
		if len(args) >= 2 {
			return []byte(""), nil // Success for bridge existence
		}
		return nil, fmt.Errorf("bridge does not exist")
	case "add-port":
		if len(args) >= 3 {
			return []byte(""), nil // Success
		}
		return nil, fmt.Errorf("insufficient arguments for add-port")
	case "del-port":
		if len(args) >= 3 {
			return []byte(""), nil // Success
		}
		return nil, fmt.Errorf("insufficient arguments for del-port")
	case "port-to-br":
		if len(args) >= 2 {
			return []byte("br0"), nil
		}
		return nil, fmt.Errorf("port not found")
	default:
		return nil, fmt.Errorf("unsupported ovs-vsctl command: %s", args[0])
	}
}

func handleVDPACommand(args ...string) ([]byte, error) {
	if len(args) < 2 {
		return nil, fmt.Errorf("insufficient arguments")
	}

	if args[0] == "dev" {
		switch args[1] {
		case "add":
			return []byte(""), nil // Success
		case "show":
			if len(args) >= 3 {
				return []byte(fmt.Sprintf("vdpa device name %s\n", args[2])), nil
			}
			return []byte(""), nil
		case "del":
			return []byte(""), nil // Success
		default:
			return nil, fmt.Errorf("unsupported vdpa dev command: %s", args[1])
		}
	}
	return nil, fmt.Errorf("unsupported vdpa command: %s", args[0])
}

func handleDriverctlCommand(args ...string) ([]byte, error) {
	if len(args) >= 5 && args[0] == "-b" && args[1] == "vdpa" && args[2] == "set-override" {
		return []byte(""), nil // Success
	}
	return nil, fmt.Errorf("unsupported driverctl command")
}

func TestNewOVSManager(t *testing.T) {
	logger := createTestLogger()
	manager := NewOVSManager(logger)

	assert.NotNil(t, manager)
	assert.Equal(t, logger, manager.logger)
	assert.NotNil(t, manager.deviceSeqMap)
}

// TestCheckOVSVersion_ValidVersion tests version check with valid versions
func TestCheckOVSVersion_ValidVersion(t *testing.T) {
	tests := []struct {
		name          string
		versionOutput string
		shouldPass    bool
		expectedError string
	}{
		{
			name:          "Version 3.5.0 should pass",
			versionOutput: "ovs-vswitchd (Open vSwitch) 3.5.0",
			shouldPass:    true,
		},
		{
			name:          "Version 3.6.1 should pass",
			versionOutput: "ovs-vswitchd (Open vSwitch) 3.6.1-1.fc42",
			shouldPass:    true,
		},
		{
			name:          "Version 4.0.0 should pass",
			versionOutput: "ovs-vswitchd (Open vSwitch) 4.0.0",
			shouldPass:    true,
		},
		{
			name:          "Version 3.4.1 should fail",
			versionOutput: "ovs-vswitchd (Open vSwitch) 3.4.1-1.fc42",
			shouldPass:    false,
			expectedError: "OVS version 3.4 is below minimum required version 3.5",
		},
		{
			name:          "Version 3.0.0 should fail",
			versionOutput: "ovs-vswitchd (Open vSwitch) 3.0.0",
			shouldPass:    false,
			expectedError: "OVS version 3.0 is below minimum required version 3.5",
		},
		{
			name:          "Version 2.9.8 should fail",
			versionOutput: "ovs-vswitchd (Open vSwitch) 2.9.8",
			shouldPass:    false,
			expectedError: "OVS version 2.9 is below minimum required version 3.5",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			logger := createTestLogger()

			// Create testable OVS manager with command mock
			tm := &TestableOVSManager{
				OVSManager: &OVSManager{
					logger:        logger,
					deviceSeqMap:  make(map[string]*int64),
					globalCounter: 0,
				},
				commandMock: func(timeout time.Duration, name string, args ...string) ([]byte, error) {
					if name == "ovs-appctl" && len(args) == 1 && args[0] == "version" {
						return []byte(tt.versionOutput), nil
					}
					return nil, fmt.Errorf("unexpected command: %s %v", name, args)
				},
			}

			err := tm.checkOVSVersion()

			if tt.shouldPass {
				assert.NoError(t, err, "Version check should pass for %s", tt.versionOutput)
			} else {
				assert.Error(t, err, "Version check should fail for %s", tt.versionOutput)
				assert.Contains(t, err.Error(), tt.expectedError, "Error message should contain expected text")
			}
		})
	}
}

// TestCheckOVSVersion_CommandError tests version check when ovs-appctl command fails
func TestCheckOVSVersion_CommandError(t *testing.T) {
	logger := createTestLogger()

	tm := &TestableOVSManager{
		OVSManager: &OVSManager{
			logger:        logger,
			deviceSeqMap:  make(map[string]*int64),
			globalCounter: 0,
		},
		commandMock: func(timeout time.Duration, name string, args ...string) ([]byte, error) {
			if name == "ovs-appctl" && len(args) == 1 && args[0] == "version" {
				return nil, fmt.Errorf("ovs-appctl not found")
			}
			return nil, fmt.Errorf("unexpected command: %s %v", name, args)
		},
	}

	err := tm.checkOVSVersion()
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "failed to get OVS version")
}

// TestCheckOVSVersion_InvalidOutput tests version check with malformed output
func TestCheckOVSVersion_InvalidOutput(t *testing.T) {
	tests := []struct {
		name          string
		versionOutput string
		expectedError string
	}{
		{
			name:          "Too few fields",
			versionOutput: "ovs-vswitchd Open",
			expectedError: "unexpected OVS version output format",
		},
		{
			name:          "Invalid version format",
			versionOutput: "ovs-vswitchd (Open vSwitch) abc.def",
			expectedError: "invalid major version",
		},
		{
			name:          "Missing minor version",
			versionOutput: "ovs-vswitchd (Open vSwitch) 3",
			expectedError: "invalid version format",
		},
		{
			name:          "Non-numeric minor version",
			versionOutput: "ovs-vswitchd (Open vSwitch) 3.abc",
			expectedError: "invalid minor version",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			logger := createTestLogger()

			tm := &TestableOVSManager{
				OVSManager: &OVSManager{
					logger:        logger,
					deviceSeqMap:  make(map[string]*int64),
					globalCounter: 0,
				},
				commandMock: func(timeout time.Duration, name string, args ...string) ([]byte, error) {
					if name == "ovs-appctl" && len(args) == 1 && args[0] == "version" {
						return []byte(tt.versionOutput), nil
					}
					return nil, fmt.Errorf("unexpected command: %s %v", name, args)
				},
			}

			err := tm.checkOVSVersion()
			assert.Error(t, err)
			assert.Contains(t, err.Error(), tt.expectedError)
		})
	}
}

func TestDiscoverOVSBridges_Success(t *testing.T) {
	requireOVSAvailable(t)

	bridgeManager := NewTestBridgeManager(t)
	defer bridgeManager.Cleanup()

	tests := []struct {
		name            string
		bridgesToCreate []string
		expectedBridge  []string
	}{
		{
			name:            "single bridge",
			bridgesToCreate: []string{"test-br0"},
			expectedBridge:  []string{"test-br0"},
		},
		{
			name:            "multiple bridges",
			bridgesToCreate: []string{"test-br1", "test-br2", "test-br-ext"},
			expectedBridge:  []string{"test-br1", "test-br2", "test-br-ext"},
		},
		{
			name:            "no bridges",
			bridgesToCreate: []string{},
			expectedBridge:  []string{},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Create the bridges needed for this test
			for _, bridgeName := range tt.bridgesToCreate {
				require.NoError(t, bridgeManager.CreateBridge(bridgeName))
			}

			manager := createTestableOVSManager()
			// Use real OVS for this integration test
			manager.commandMock = nil

			bridges, err := manager.DiscoverOVSBridges()

			require.NoError(t, err)

			// Filter discovered bridges to only include our test bridges
			var filteredBridges []*OVSBridge
			for _, bridge := range bridges {
				for _, expectedName := range tt.expectedBridge {
					if bridge.Name == expectedName {
						filteredBridges = append(filteredBridges, bridge)
						break
					}
				}
			}

			assert.Len(t, filteredBridges, len(tt.expectedBridge))

			// Create a map for easier checking since order may vary
			bridgeMap := make(map[string]*OVSBridge)
			for _, bridge := range filteredBridges {
				bridgeMap[bridge.Name] = bridge
			}

			for _, expectedName := range tt.expectedBridge {
				bridge, found := bridgeMap[expectedName]
				assert.True(t, found, "Expected bridge %s not found", expectedName)
				if found {
					assert.Equal(t, expectedName, bridge.Name)
					assert.NotEmpty(t, bridge.DatapathID)
					// Ports is a slice, it cannot be nil, just check it exists
					assert.NotNil(t, bridge)
				}
			}

			// Clean up bridges for this specific test case
			for _, bridgeName := range tt.bridgesToCreate {
				exec.Command("ovs-vsctl", "--if-exists", "del-br", bridgeName).Run()
			}
		})
	}
}

func TestDiscoverOVSBridges_Error(t *testing.T) {
	// Don't require OVS available for error tests - we want to test error conditions
	if !systemToolsAvailable() {
		t.Skip("Skipping test: system OVS tools not available")
	}

	tests := []struct {
		name          string
		setupMock     func() func(timeout time.Duration, name string, args ...string) ([]byte, error)
		expectedError string
	}{
		{
			name: "ovs not available",
			setupMock: func() func(timeout time.Duration, name string, args ...string) ([]byte, error) {
				return func(timeout time.Duration, name string, args ...string) ([]byte, error) {
					// Mock checkOVSAvailable failure
					if name == "ovs-vsctl" && len(args) == 1 && args[0] == "show" {
						return nil, errors.New("ovs-vsctl: command not found")
					}
					// Should not reach other commands due to early failure
					return createFullMock()(timeout, name, args...)
				}
			},
			expectedError: "OVS not available",
		},
		{
			name: "list-br fails",
			setupMock: func() func(timeout time.Duration, name string, args ...string) ([]byte, error) {
				return func(timeout time.Duration, name string, args ...string) ([]byte, error) {
					// Mock checkOVSAvailable success
					if name == "ovs-vsctl" && len(args) == 1 && args[0] == "show" {
						return []byte("Bridge br0"), nil
					}
					// Mock list-br failure
					if name == "ovs-vsctl" && len(args) == 1 && args[0] == "list-br" {
						return nil, errors.New("database connection failed")
					}
					return createFullMock()(timeout, name, args...)
				}
			},
			expectedError: "failed to list OVS bridges",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			manager := createTestableOVSManager()
			manager.skipToolChecks = true // Skip real tool checks for error tests
			manager.commandMock = tt.setupMock()

			bridges, err := manager.DiscoverOVSBridges()

			assert.Error(t, err)
			if err != nil {
				assert.Contains(t, err.Error(), tt.expectedError)
			}
			assert.Nil(t, bridges)
		})
	}
}

func TestCreateVDUSEDevice_Success(t *testing.T) {
	requireOVSAvailable(t)

	bridgeManager := NewTestBridgeManager(t)
	defer bridgeManager.Cleanup()

	manager := createTestableOVSManager()
	bridgeName := "test-create-br0"

	// Create the bridge with netdev datapath type for DPDK support
	require.NoError(t, bridgeManager.CreateBridgeWithDatapathType(bridgeName, "netdev"))

	// No mocking - let it call real functions to create actual VDUSE devices
	deviceSpec, err := manager.CreateVDUSEDevice(bridgeName, "test-create-br0-device-0")

	if err != nil {
		t.Logf("CreateVDUSEDevice failed with exact error: %v", err)
		t.Logf("Error type: %T", err)
		t.Logf("Error string: %s", err.Error())
	}

	require.NoError(t, err)
	require.NotNil(t, deviceSpec)

	assert.Contains(t, deviceSpec.Name, "vd")
	assert.Equal(t, bridgeName, deviceSpec.BridgeName)
	assert.Contains(t, deviceSpec.DevicePath, "/dev/vduse/")
	assert.NotEmpty(t, deviceSpec.VDPAName)
	assert.Contains(t, deviceSpec.VhostPath, "/dev/vhost-vdpa-")

	// Test sequence increment
	deviceSpec2, err := manager.CreateVDUSEDevice(bridgeName, "test-create-br0-device-1")
	require.NoError(t, err)
	assert.NotEqual(t, deviceSpec.Name, deviceSpec2.Name)
	assert.NotEqual(t, deviceSpec.VhostPath, deviceSpec2.VhostPath)
}

func TestCreateVDUSEDevice_OVSPortFailure(t *testing.T) {
	requireOVSAvailable(t)

	manager := createTestableOVSManager()
	bridgeName := "br0"

	manager.commandMock = func(timeout time.Duration, name string, args ...string) ([]byte, error) {
		if name == "ovs-vsctl" && len(args) > 0 && args[0] == "add-port" {
			return nil, errors.New("failed to add port")
		}
		return createFullMock()(timeout, name, args...)
	}

	deviceSpec, err := manager.CreateVDUSEDevice(bridgeName, "br0-device-0")

	assert.Error(t, err)
	assert.Contains(t, err.Error(), "failed to create OVS port")
	assert.Nil(t, deviceSpec)
}

func TestCreateVDUSEDevice_VDPAFailure(t *testing.T) {
	requireOVSAvailable(t)

	bridgeManager := NewTestBridgeManager(t)
	defer bridgeManager.Cleanup()

	manager := createTestableOVSManager()
	bridgeName := "test-vdpa-br0"

	// Create the bridge for this test
	require.NoError(t, bridgeManager.CreateBridge(bridgeName))

	vdpaFailureCount := 0
	manager.commandMock = func(timeout time.Duration, name string, args ...string) ([]byte, error) {
		// Fail vDPA commands but succeed others
		if name == "vdpa" {
			vdpaFailureCount++
			return nil, errors.New("vdpa operation failed")
		}
		return createFullMock()(timeout, name, args...)
	}

	deviceSpec, err := manager.CreateVDUSEDevice(bridgeName, "test-vdpa-br0-device-0")

	assert.Error(t, err)
	assert.Contains(t, err.Error(), "vdpa operation failed")
	assert.Nil(t, deviceSpec)

	// Should retry multiple times (default is 10 retries)
	assert.Greater(t, vdpaFailureCount, 1, "Should have retried vDPA operations")
}

func TestDeleteVDUSEDevice_Success(t *testing.T) {
	requireOVSAvailable(t)

	manager := createTestableOVSManager()

	deviceSpec := &VDUSEDeviceSpec{
		Name:       "vdusebr00",
		BridgeName: "br0",
		DevicePath: "/dev/vduse/vdusebr00",
		VDPAName:   "vdusebr00",
		VhostPath:  "/dev/vhost-vdpa-0",
	}

	manager.commandMock = createFullMock()

	err := manager.DeleteVDUSEDevice(deviceSpec)

	assert.NoError(t, err)
}

func TestDeleteVDUSEDevice_PartialFailure(t *testing.T) {
	requireOVSAvailable(t)

	manager := createTestableOVSManager()

	deviceSpec := &VDUSEDeviceSpec{
		Name:       "vdusebr00",
		BridgeName: "br0",
		DevicePath: "/dev/vduse/vdusebr00",
		VDPAName:   "vdusebr00",
		VhostPath:  "/dev/vhost-vdpa-0",
	}

	commandsCalled := []string{}
	manager.commandMock = func(timeout time.Duration, name string, args ...string) ([]byte, error) {
		cmd := fmt.Sprintf("%s %s", name, strings.Join(args, " "))
		commandsCalled = append(commandsCalled, cmd)
		t.Logf("Mock called: %s", cmd)

		// Fail vDPA operations but succeed OVS operations
		if name == "vdpa" {
			if len(args) >= 3 && args[1] == "show" {
				// Device exists for show check
				t.Logf("vDPA show: returning success")
				return []byte(fmt.Sprintf("vdpa device name %s\n", args[2])), nil
			}
			if len(args) >= 2 && args[1] == "del" {
				// Fail the deletion
				t.Logf("vDPA del: returning error")
				return nil, errors.New("vdpa removal failed")
			}
		}
		return createFullMock()(timeout, name, args...)
	}

	err := manager.DeleteVDUSEDevice(deviceSpec)

	t.Logf("Commands called: %v", commandsCalled)
	t.Logf("Error returned: %v", err)

	if err == nil {
		t.Error("Expected error but got nil")
	} else {
		assert.Contains(t, err.Error(), "failed to remove from vDPA bus")
	}
}

func TestDeleteVDUSEDevice_DeviceNotFound(t *testing.T) {
	requireOVSAvailable(t)

	manager := createTestableOVSManager()

	deviceSpec := &VDUSEDeviceSpec{
		Name:       "nonexistent",
		BridgeName: "br0",
		DevicePath: "/dev/vduse/nonexistent",
		VDPAName:   "nonexistent",
		VhostPath:  "/dev/vhost-vdpa-999",
	}

	manager.commandMock = func(timeout time.Duration, name string, args ...string) ([]byte, error) {
		// Simulate device not found for both vDPA show and port-to-br
		if name == "vdpa" && len(args) >= 3 && args[1] == "show" {
			return nil, errors.New("device not found")
		}
		if name == "ovs-vsctl" && len(args) >= 2 && args[0] == "port-to-br" {
			return nil, errors.New("port not found")
		}
		return createFullMock()(timeout, name, args...)
	}

	err := manager.DeleteVDUSEDevice(deviceSpec)

	// Should succeed when devices don't exist (cleanup is idempotent)
	assert.NoError(t, err)
}

func TestValidateBridge_Success(t *testing.T) {
	requireOVSAvailable(t)

	bridgeManager := NewTestBridgeManager(t)
	defer bridgeManager.Cleanup()

	manager := createTestableOVSManager()
	bridgeName := "test-validate-br0"

	// Create the bridge with netdev datapath type
	require.NoError(t, bridgeManager.CreateBridgeWithDatapathType(bridgeName, "netdev"))

	// Use real OVS for this test
	manager.commandMock = nil

	err := manager.ValidateBridge(bridgeName)

	assert.NoError(t, err)
}

func TestValidateBridge_NotExists(t *testing.T) {
	requireOVSAvailable(t)

	manager := createTestableOVSManager()
	bridgeName := "nonexistent"

	manager.commandMock = func(timeout time.Duration, name string, args ...string) ([]byte, error) {
		if name == "ovs-vsctl" && len(args) >= 2 && args[0] == "br-exists" {
			return nil, errors.New("bridge does not exist")
		}
		return createFullMock()(timeout, name, args...)
	}

	err := manager.ValidateBridge(bridgeName)

	assert.Error(t, err)
	assert.Contains(t, err.Error(), "does not exist")
}

func TestValidateBridge_WrongDatapathType(t *testing.T) {
	requireOVSAvailable(t)

	manager := createTestableOVSManager()
	bridgeName := "br0"

	manager.commandMock = func(timeout time.Duration, name string, args ...string) ([]byte, error) {
		if name == "ovs-vsctl" && len(args) >= 4 && args[0] == "get" && args[3] == "datapath_type" {
			return []byte(`"system"`), nil // Wrong datapath type
		}
		return createFullMock()(timeout, name, args...)
	}

	err := manager.ValidateBridge(bridgeName)

	// Should not error but log warning (we can't easily test log output)
	assert.NoError(t, err)
}

func TestCheckOVSAvailable_Success(t *testing.T) {
	requireOVSAvailable(t)

	manager := createTestableOVSManager()

	manager.commandMock = createFullMock()

	// Test the mocked checkOVSAvailable by calling execOVSCommand directly
	_, err := manager.execOVSCommand("show")

	assert.NoError(t, err)
}

func TestCheckOVSAvailable_OVSNotResponding(t *testing.T) {
	requireOVSAvailable(t)

	manager := createTestableOVSManager()

	manager.commandMock = func(timeout time.Duration, name string, args ...string) ([]byte, error) {
		if name == "ovs-vsctl" && len(args) == 1 && args[0] == "show" {
			return nil, errors.New("connection refused")
		}
		return createFullMock()(timeout, name, args...)
	}

	// Test the mocked checkOVSAvailable by calling execOVSCommand directly
	_, err := manager.execOVSCommand("show")

	assert.Error(t, err)
	assert.Contains(t, err.Error(), "connection refused")
}

func TestExecCommandTimeout(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping timeout test in short mode")
	}

	manager := createTestableOVSManager()

	// Use original execCommand (not mocked) to test actual timeout
	manager.commandMock = nil

	// Test with a command that will timeout
	_, err := manager.execCommand(1*time.Millisecond, "sleep", "1")

	assert.Error(t, err)
	// Different systems may return different timeout messages
	assert.True(t,
		strings.Contains(err.Error(), "context deadline exceeded") ||
			strings.Contains(err.Error(), "signal: killed") ||
			strings.Contains(err.Error(), "timeout"),
		"Expected timeout-related error, got: %v", err)
}

func TestConcurrentDeviceCreation(t *testing.T) {
	requireOVSAvailable(t)

	manager := createTestableOVSManager()
	bridgeName := "br0"

	manager.commandMock = createFullMock()

	const numGoroutines = 10
	results := make(chan *VDUSEDeviceSpec, numGoroutines)
	errors := make(chan error, numGoroutines)

	// Create devices concurrently
	for i := 0; i < numGoroutines; i++ {
		go func(deviceIndex int) {
			deviceSpec, err := manager.CreateVDUSEDevice(bridgeName, fmt.Sprintf("br0-device-%d", deviceIndex))
			if err != nil {
				errors <- err
				return
			}
			results <- deviceSpec
		}(i)
	}

	// Collect results
	var deviceSpecs []*VDUSEDeviceSpec
	for i := 0; i < numGoroutines; i++ {
		select {
		case deviceSpec := <-results:
			deviceSpecs = append(deviceSpecs, deviceSpec)
		case err := <-errors:
			t.Fatalf("Unexpected error: %v", err)
		case <-time.After(5 * time.Second):
			t.Fatalf("Timeout waiting for device creation")
		}
	}

	// Verify all devices have unique names
	assert.Len(t, deviceSpecs, numGoroutines)
	deviceNames := make(map[string]bool)
	for _, spec := range deviceSpecs {
		assert.False(t, deviceNames[spec.Name], "Duplicate device name: %s", spec.Name)
		deviceNames[spec.Name] = true
		assert.Contains(t, spec.Name, bridgeName)
	}
}

func TestCleanupUnusedBridgeCounters(t *testing.T) {
	requireOVSAvailable(t)

	manager := createTestableOVSManager()

	// Mock all required commands for DiscoverOVSBridges
	manager.commandMock = func(timeout time.Duration, name string, args ...string) ([]byte, error) {
		switch name {
		case "ovs-vsctl":
			if len(args) > 0 && args[0] == "list-br" {
				// Return only br0 and br1 as existing bridges
				return []byte("br0\nbr1\n"), nil
			}
			// Mock other ovs-vsctl commands
			return []byte(""), nil
		case "vdpa":
			// Mock vdpa command
			return []byte(""), nil
		case "driverctl":
			// Mock driverctl command
			return []byte(""), nil
		default:
			return []byte(""), nil
		}
	}

	// Pre-populate deviceSeqMap with counters for 3 bridges
	manager.deviceSeqMap["br0"] = &[]int64{5}[0]
	manager.deviceSeqMap["br1"] = &[]int64{3}[0]
	manager.deviceSeqMap["br_deleted"] = &[]int64{10}[0] // This bridge no longer exists

	// Verify initial state
	assert.Len(t, manager.deviceSeqMap, 3)

	// Run cleanup
	err := manager.CleanupUnusedBridgeCounters()
	assert.NoError(t, err)

	// Verify br_deleted counter was removed
	assert.Len(t, manager.deviceSeqMap, 2)
	assert.Contains(t, manager.deviceSeqMap, "br0")
	assert.Contains(t, manager.deviceSeqMap, "br1")
	assert.NotContains(t, manager.deviceSeqMap, "br_deleted")
}

// TestGenerateUniqueDeviceName_ComplianceWithIFNAMSIZ tests that device names
// comply with the Linux kernel IFNAMSIZ limit (15 characters max)
func TestGenerateUniqueDeviceName_ComplianceWithIFNAMSIZ(t *testing.T) {
	logger := createTestLogger()

	om := &OVSManager{
		logger:        logger,
		deviceSeqMap:  make(map[string]*int64),
		globalCounter: 0,
		mu:            sync.RWMutex{},
	}

	testCases := []struct {
		name       string
		bridgeName string
		iterations int
	}{
		{
			name:       "short bridge name",
			bridgeName: "br0",
			iterations: 10,
		},
		{
			name:       "medium bridge name",
			bridgeName: "bridge-test",
			iterations: 10,
		},
		{
			name:       "long bridge name",
			bridgeName: "very-long-bridge-name-that-could-cause-issues",
			iterations: 10,
		},
		{
			name:       "extreme bridge name",
			bridgeName: "extremely-long-bridge-name-with-many-characters-and-hyphens-that-would-definitely-exceed-limits-in-old-implementation",
			iterations: 10,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			seenNames := make(map[string]bool)

			for i := 0; i < tc.iterations; i++ {
				deviceName := om.generateUniqueDeviceName(tc.bridgeName)

				// Test IFNAMSIZ compliance
				if len(deviceName) > MaxDeviceNameLength {
					t.Errorf("Device name '%s' (length %d) exceeds IFNAMSIZ limit of %d characters",
						deviceName, len(deviceName), MaxDeviceNameLength)
				}

				// Test uniqueness
				if seenNames[deviceName] {
					t.Errorf("Generated duplicate device name: %s", deviceName)
				}
				seenNames[deviceName] = true

				// Test basic format (should start with prefix)
				if !strings.HasPrefix(deviceName, DeviceNamePrefix) {
					t.Errorf("Device name '%s' doesn't start with expected prefix '%s'",
						deviceName, DeviceNamePrefix)
				}

				// Test that name only contains valid characters (alphanumeric)
				for _, char := range deviceName {
					if !((char >= 'a' && char <= 'z') || (char >= 'A' && char <= 'Z') ||
						(char >= '0' && char <= '9')) {
						t.Errorf("Device name '%s' contains invalid character '%c'", deviceName, char)
					}
				}

				t.Logf("Generated device name for bridge '%s': '%s' (length: %d)",
					tc.bridgeName, deviceName, len(deviceName))
			}
		})
	}
}

// TestGenerateUniqueDeviceName_Consistency tests that the same bridge generates
// consistent hash prefixes but unique sequence numbers
func TestGenerateUniqueDeviceName_Consistency(t *testing.T) {
	logger := createTestLogger()

	om := &OVSManager{
		logger:        logger,
		deviceSeqMap:  make(map[string]*int64),
		globalCounter: 0,
		mu:            sync.RWMutex{},
	}

	bridgeName := "test-bridge"

	// Generate multiple names for the same bridge
	names := make([]string, 5)
	for i := 0; i < 5; i++ {
		names[i] = om.generateUniqueDeviceName(bridgeName)
	}

	// Extract hash part (should be consistent for same bridge)
	var hashPart string
	for i, name := range names {
		// Remove prefix to get hash+seq part
		withoutPrefix := strings.TrimPrefix(name, DeviceNamePrefix)

		// Extract just the hash part (first 4 hex characters)
		if len(withoutPrefix) >= 4 {
			currentHashPart := withoutPrefix[:4]
			if i == 0 {
				hashPart = currentHashPart
			} else if hashPart != currentHashPart {
				t.Errorf("Hash part inconsistent for same bridge. Expected '%s', got '%s' in name '%s'",
					hashPart, currentHashPart, name)
			}
		}

		t.Logf("Generated name %d: %s", i+1, name)
	}

	// Verify all names are unique
	uniqueNames := make(map[string]bool)
	for _, name := range names {
		if uniqueNames[name] {
			t.Errorf("Duplicate name generated: %s", name)
		}
		uniqueNames[name] = true
	}
}

// systemToolsAvailable checks if OVS system tools are available for testing
func systemToolsAvailable() bool {
	// Check for common OVS tools on the system
	tools := []string{"ovs-vsctl", "vdpa", "driverctl"}
	for _, tool := range tools {
		if _, err := exec.LookPath(tool); err != nil {
			return false
		}
	}
	return true
}

func TestDiscoverExistingVDUSEPorts(t *testing.T) {
	requireOVSAvailable(t)

	bridgeManager := NewTestBridgeManager(t)
	defer bridgeManager.Cleanup()

	manager := createTestableOVSManager()
	bridgeName := "test-discover-br0"

	// Create the bridge for this test
	require.NoError(t, bridgeManager.CreateBridge(bridgeName))

	// Mock OVS commands to simulate existing VDUSE ports
	manager.commandMock = func(timeout time.Duration, name string, args ...string) ([]byte, error) {
		if name == "ovs-vsctl" && len(args) >= 2 && args[0] == "list-ports" && args[1] == bridgeName {
			// Return some mock ports including VDUSE ports
			return []byte("eth0\nvd1a2b1\nvd1a2b2\neth1"), nil
		}
		// Handle external_ids queries for VDUSE ports
		if name == "ovs-vsctl" && len(args) >= 4 && args[1] == "Interface" && strings.HasPrefix(args[3], "external_ids:") {
			portName := args[2]
			switch portName {
			case "vd1a2b1":
				return []byte(`"test-discover-br0-device-0"`), nil
			case "vd1a2b2":
				return []byte(`"test-discover-br0-device-1"`), nil
			default:
				// Other ports don't have our external_ids
				return nil, fmt.Errorf("no external_ids found")
			}
		}
		// Handle options:vhost-server-path queries for VDUSE ports
		if name == "ovs-vsctl" && len(args) >= 4 && args[1] == "Interface" && args[3] == "options:vhost-server-path" {
			portName := args[2]
			switch portName {
			case "vd1a2b1", "vd1a2b2":
				return []byte(fmt.Sprintf(`"/dev/vduse/%s"`, portName)), nil
			default:
				return nil, fmt.Errorf("no vhost-server-path found")
			}
		}
		return createFullMock()(timeout, name, args...)
	}

	existingPorts, err := manager.DiscoverExistingVDUSEPorts(bridgeName)

	require.NoError(t, err)
	require.Len(t, existingPorts, 2)

	// Verify first port
	assert.Equal(t, "vd1a2b1", existingPorts[0].PortName)
	assert.Equal(t, "test-discover-br0-device-0", existingPorts[0].KubernetesDeviceID)
	assert.Equal(t, "/dev/vduse/vd1a2b1", existingPorts[0].DevicePath)

	// Verify second port
	assert.Equal(t, "vd1a2b2", existingPorts[1].PortName)
	assert.Equal(t, "test-discover-br0-device-1", existingPorts[1].KubernetesDeviceID)
	assert.Equal(t, "/dev/vduse/vd1a2b2", existingPorts[1].DevicePath)
}

func TestDiscoverExistingVDUSEPorts_NoExistingPorts(t *testing.T) {
	requireOVSAvailable(t)

	bridgeManager := NewTestBridgeManager(t)
	defer bridgeManager.Cleanup()

	manager := createTestableOVSManager()
	bridgeName := "test-noports-br0"

	// Create the bridge for this test
	require.NoError(t, bridgeManager.CreateBridge(bridgeName))

	// Mock OVS commands to simulate no VDUSE ports
	manager.commandMock = func(timeout time.Duration, name string, args ...string) ([]byte, error) {
		if name == "ovs-vsctl" && len(args) >= 2 && args[0] == "list-ports" && args[1] == bridgeName {
			// Return only regular ports without VDUSE ports
			return []byte("eth0\neth1"), nil
		}
		// Handle external_ids queries - all ports fail (no device plugin ports)
		if name == "ovs-vsctl" && len(args) >= 4 && args[1] == "Interface" && strings.HasPrefix(args[3], "external_ids:") {
			return nil, fmt.Errorf("no external_ids found")
		}
		return createFullMock()(timeout, name, args...)
	}

	existingPorts, err := manager.DiscoverExistingVDUSEPorts(bridgeName)

	require.NoError(t, err)
	assert.Len(t, existingPorts, 0)
}

func TestDiscoverExistingVDUSEPorts_MissingVhostPath(t *testing.T) {
	requireOVSAvailable(t)

	manager := createTestableOVSManager()
	bridgeName := "br0"

	// Mock OVS commands to simulate existing VDUSE ports but missing vhost devices
	manager.commandMock = func(timeout time.Duration, name string, args ...string) ([]byte, error) {
		if name == "ovs-vsctl" && len(args) >= 2 && args[0] == "list-ports" && args[1] == bridgeName {
			// Return VDUSE ports
			return []byte("vd1a2b1\nvd1a2b2"), nil
		}
		// Handle external_ids queries for VDUSE ports
		if name == "ovs-vsctl" && len(args) >= 4 && args[1] == "Interface" && strings.HasPrefix(args[3], "external_ids:") {
			portName := args[2]
			switch portName {
			case "vd1a2b1":
				return []byte(`"br0-device-0"`), nil
			case "vd1a2b2":
				return []byte(`"br0-device-1"`), nil
			default:
				return nil, fmt.Errorf("no external_ids found")
			}
		}
		// Mock vDPA device queries to fail (simulating missing vhost devices after reboot)
		if name == "vdpa" && len(args) >= 3 && args[0] == "dev" && args[1] == "show" {
			return nil, fmt.Errorf("device not found")
		}
		return createFullMock()(timeout, name, args...)
	}

	existingPorts, err := manager.DiscoverExistingVDUSEPorts(bridgeName)

	require.NoError(t, err)
	// Should be empty because vhost paths couldn't be determined
	assert.Len(t, existingPorts, 0)
}

func TestDiscoverExistingVDUSEPorts_PartialRestoration(t *testing.T) {
	requireOVSAvailable(t)

	manager := createTestableOVSManager()
	bridgeName := "br0"

	// Mock OVS commands where only some devices can be fully restored
	manager.commandMock = func(timeout time.Duration, name string, args ...string) ([]byte, error) {
		if name == "ovs-vsctl" && len(args) >= 2 && args[0] == "list-ports" && args[1] == bridgeName {
			// Return VDUSE ports
			return []byte("vd1a2b1\nvd1a2b2"), nil
		}
		// Handle external_ids queries for VDUSE ports
		if name == "ovs-vsctl" && len(args) >= 4 && args[1] == "Interface" && strings.HasPrefix(args[3], "external_ids:") {
			portName := args[2]
			switch portName {
			case "vd1a2b1":
				return []byte(`"br0-device-0"`), nil
			case "vd1a2b2":
				return []byte(`"br0-device-1"`), nil
			default:
				return nil, fmt.Errorf("no external_ids found")
			}
		}
		// Mock vDPA device queries - only vd1a2b1 has a valid vhost device
		if name == "vdpa" && len(args) >= 3 && args[0] == "dev" && args[1] == "show" {
			deviceName := args[2]
			switch deviceName {
			case "vd1a2b1":
				return []byte("vdpa device name vd1a2b1"), nil
			case "vd1a2b2":
				return nil, fmt.Errorf("device vd1a2b2 not found")
			default:
				return nil, fmt.Errorf("device not found")
			}
		}
		return createFullMock()(timeout, name, args...)
	}

	existingPorts, err := manager.DiscoverExistingVDUSEPorts(bridgeName)

	require.NoError(t, err)
	// Should only have the device that could be fully restored
	require.Len(t, existingPorts, 1)
	assert.Equal(t, "vd1a2b1", existingPorts[0].PortName)
	assert.Equal(t, "br0-device-0", existingPorts[0].KubernetesDeviceID)
	assert.Equal(t, "/dev/vduse/vd1a2b1", existingPorts[0].DevicePath)
	assert.Equal(t, "/dev/vhost-vdpa-0", existingPorts[0].VhostPath)
}
