package deviceplugin

import (
	"fmt"
	"os"
	"strconv"
	"time"
)

// Kubernetes device plugin paths
const (
	// DevicePluginPath is the directory where device plugin sockets are created
	DevicePluginPath = "/var/lib/kubelet/device-plugins"
	// KubeletSocket is the socket used to register with kubelet
	KubeletSocket = DevicePluginPath + "/kubelet.sock"
)

// Timing constants for periodic operations
const (
	// BridgeDiscoveryInterval is how often to check for new/removed OVS bridges
	BridgeDiscoveryInterval = 60 * time.Second
	// DeviceMonitoringInterval is how often to check device health and send updates
	DeviceMonitoringInterval = 30 * time.Second
)

// VDUSE and vDPA device paths
const (
	// VDUSEDeviceDir is the directory where VDUSE devices are created
	VDUSEDeviceDir = "/dev/vduse"
	// VDUSEControlDevice is the control device for VDUSE
	VDUSEControlDevice = "/dev/vduse/control"
	// VhostVDPAPrefix is the prefix for vhost-vdpa device paths
	VhostVDPAPrefix = "/dev/vhost-vdpa-"
	// VirtioVDPAClassPath is the sysfs path for virtio-vdpa devices
	VirtioVDPAClassPath = "/sys/class/virtio"
	// VDPAClassPath is the sysfs path for vDPA devices
	VDPAClassPath = "/sys/class/vdpa"
)

// Network namespace paths
const (
	// HostProcPath is the mounted proc filesystem of the host
	HostProcPath = "/host-proc"
	// RootNetNSPath is the path to the root network namespace
	RootNetNSPath = HostProcPath + "/1/ns/net"
	// CurrentNetNSPath is the path to the current process network namespace
	CurrentNetNSPath = "/proc/self/ns/net"
)

// Device naming constraints
const (
	// MaxDeviceNameLength is the maximum length for network device names (IFNAMSIZ - 1)
	// Linux kernel defines IFNAMSIZ as 16, allowing 15 printable characters + null terminator
	MaxDeviceNameLength = 15
	// DeviceNamePrefix is the prefix used for VDUSE device names
	DeviceNamePrefix = "vd"
	// BridgeHashBits determines how many bits of the bridge name hash to use (4 bits = 1 hex char)
	BridgeHashBits = 16 // Results in up to 4 hex characters
)

// OVS configuration
const (
	// OVSExternalIDsDeviceKey is the external_ids key used to identify VDUSE device plugin managed ports
	OVSExternalIDsDeviceKey = "vduse-device-plugin-device-id"
)

// Resource naming
const (
	// ResourceDomain is the domain for VDUSE resources
	ResourceDomain = "vduse.com"
)

// Device states and types
const (
	// Device health states
	DeviceHealthy   = "Healthy"
	DeviceUnhealthy = "Unhealthy"
	DeviceOrphaned  = "Orphaned" // Device failed cleanup, needs manual intervention
)

// Configuration represents immutable plugin configuration
type Configuration struct {
	// Pool configuration
	DefaultPoolSize           int  `json:"default_pool_size"`
	DynamicExpansionEnabled   bool `json:"dynamic_expansion_enabled"`
	ExpansionThresholdPercent int  `json:"expansion_threshold_percent"`
	ExpansionIncrementPercent int  `json:"expansion_increment_percent"`
	ExpansionIncrementMin     int  `json:"expansion_increment_min"`
	ExpansionIncrementMax     int  `json:"expansion_increment_max"`
	MaxPoolSize               int  `json:"max_pool_size"`
	ExpansionCooldownSeconds  int  `json:"expansion_cooldown_seconds"`
}

// DefaultConfiguration returns the default configuration values
func DefaultConfiguration() *Configuration {
	return &Configuration{
		DefaultPoolSize:           50,   // Default number of virtual devices per bridge pool
		DynamicExpansionEnabled:   true, // Enable dynamic pool expansion by default
		ExpansionThresholdPercent: 80,   // Expand when 80% of pool is allocated
		ExpansionIncrementPercent: 50,   // Increase pool size by 50% when expanding
		ExpansionIncrementMin:     25,   // Minimum devices to add in each expansion
		ExpansionIncrementMax:     100,  // Maximum devices to add in each expansion
		MaxPoolSize:               500,  // Maximum pool size limit
		ExpansionCooldownSeconds:  60,   // Minimum time between expansions
	}
}

// LoadConfigurationFromEnv loads configuration from environment variables
// This function is thread-safe and returns an immutable configuration
func LoadConfigurationFromEnv() (*Configuration, error) {
	config := DefaultConfiguration()

	// Integer configuration mappings
	intConfigs := map[string]*int{
		"VDUSE_DEFAULT_POOL_SIZE":           &config.DefaultPoolSize,
		"VDUSE_EXPANSION_THRESHOLD_PERCENT": &config.ExpansionThresholdPercent,
		"VDUSE_EXPANSION_INCREMENT_PERCENT": &config.ExpansionIncrementPercent,
		"VDUSE_EXPANSION_INCREMENT_MIN":     &config.ExpansionIncrementMin,
		"VDUSE_EXPANSION_INCREMENT_MAX":     &config.ExpansionIncrementMax,
		"VDUSE_MAX_POOL_SIZE":               &config.MaxPoolSize,
		"VDUSE_EXPANSION_COOLDOWN_SECONDS":  &config.ExpansionCooldownSeconds,
	}

	// Boolean configuration mappings
	boolConfigs := map[string]*bool{
		"VDUSE_EXPANSION_ENABLED": &config.DynamicExpansionEnabled,
	}

	// Load and validate integer configurations
	for envVar, target := range intConfigs {
		if val := os.Getenv(envVar); val != "" {
			parsed, err := strconv.Atoi(val)
			if err != nil {
				return nil, fmt.Errorf("invalid integer value for %s: %v", envVar, err)
			}
			if parsed <= 0 {
				return nil, fmt.Errorf("value for %s must be positive, got: %d", envVar, parsed)
			}
			*target = parsed
		}
	}

	// Load boolean configurations
	for envVar, target := range boolConfigs {
		if val := os.Getenv(envVar); val != "" {
			parsed, err := strconv.ParseBool(val)
			if err != nil {
				return nil, fmt.Errorf("invalid boolean value for %s: %v", envVar, err)
			}
			*target = parsed
		}
	}

	// Validate and fix configuration values
	if err := config.Validate(); err != nil {
		return nil, fmt.Errorf("configuration validation failed: %v", err)
	}

	return config, nil
}

// Validate performs comprehensive validation and normalization of configuration
func (c *Configuration) Validate() error {
	// Create a local copy of values to avoid modifying the original during validation
	expansionThreshold := c.ExpansionThresholdPercent

	// Validate and normalize threshold percentage
	if expansionThreshold > 100 {
		expansionThreshold = 100
	}
	if expansionThreshold < 1 {
		return fmt.Errorf("expansion threshold must be at least 1%%, got: %d%%", c.ExpansionThresholdPercent)
	}

	// Only update the original after validation passes
	c.ExpansionThresholdPercent = expansionThreshold

	// Validate pool sizes
	if c.DefaultPoolSize > c.MaxPoolSize {
		return fmt.Errorf("default pool size (%d) cannot exceed max pool size (%d)", c.DefaultPoolSize, c.MaxPoolSize)
	}

	// Validate expansion increments
	if c.ExpansionIncrementMin > c.ExpansionIncrementMax {
		return fmt.Errorf("expansion increment min (%d) cannot exceed max (%d)", c.ExpansionIncrementMin, c.ExpansionIncrementMax)
	}

	// Validate increment percentage
	if c.ExpansionIncrementPercent < 1 || c.ExpansionIncrementPercent > 1000 {
		return fmt.Errorf("expansion increment percentage must be between 1%% and 1000%%, got: %d%%", c.ExpansionIncrementPercent)
	}

	// Validate cooldown
	if c.ExpansionCooldownSeconds < 1 {
		return fmt.Errorf("expansion cooldown must be at least 1 second, got: %d", c.ExpansionCooldownSeconds)
	}

	return nil
}

// String returns a string representation of the configuration
func (c *Configuration) String() string {
	return fmt.Sprintf("Configuration{DefaultPoolSize:%d, DynamicExpansionEnabled:%v, ExpansionThresholdPercent:%d%%, "+
		"ExpansionIncrementPercent:%d%%, ExpansionIncrementMin:%d, ExpansionIncrementMax:%d, "+
		"MaxPoolSize:%d, ExpansionCooldownSeconds:%ds}",
		c.DefaultPoolSize, c.DynamicExpansionEnabled, c.ExpansionThresholdPercent,
		c.ExpansionIncrementPercent, c.ExpansionIncrementMin, c.ExpansionIncrementMax,
		c.MaxPoolSize, c.ExpansionCooldownSeconds)
}

// Pool expansion defaults (DEPRECATED: Use Configuration struct instead)
// These are kept for backwards compatibility but should not be used in new code
var (
	DefaultPoolSize           = 50   // Default number of virtual devices per bridge pool
	DynamicExpansionEnabled   = true // Enable dynamic pool expansion by default
	ExpansionThresholdPercent = 80   // Expand when 80% of pool is allocated
	ExpansionIncrementPercent = 50   // Increase pool size by 50% when expanding
	ExpansionIncrementMin     = 25   // Minimum devices to add in each expansion
	ExpansionIncrementMax     = 100  // Maximum devices to add in each expansion
	MaxPoolSize               = 500  // Maximum pool size limit
	ExpansionCooldownSeconds  = 60   // Minimum time between expansions
)

// Resource name helpers
func BridgeResourceName(bridgeName string) string {
	return ResourceDomain + "/bridge-" + bridgeName
}

func SocketName(bridgeName string) string {
	return "vduse-bridge-" + bridgeName + ".sock"
}

// SocketPath returns the full path to the device plugin socket
func SocketPath(bridgeName string) string {
	return DevicePluginPath + "/" + SocketName(bridgeName)
}

// DeviceInfo represents information about a VDUSE device
type DeviceInfo struct {
	ID         string
	Path       string
	BridgeName string           // OVS bridge this device belongs to
	DeviceSpec *VDUSEDeviceSpec // Only set for allocated devices
}

// BridgePool represents a virtual device pool for an OVS bridge
type BridgePool struct {
	BridgeName    string
	ResourceName  string
	SocketPath    string
	PoolSize      int
	AllocatedDevs map[string]*DeviceInfo // deviceID -> DeviceInfo
	DeviceCounter int                    // Counter for generating device IDs

	// Dynamic expansion configuration
	ExpansionEnabled          bool
	ExpansionThreshold        int   // Threshold percentage for triggering expansion
	ExpansionIncrementPercent int   // Percentage increase for expansion
	ExpansionIncrementMin     int   // Minimum devices to add
	ExpansionIncrementMax     int   // Maximum devices to add
	MaxPoolSize               int   // Maximum allowed pool size
	ExpansionCooldown         int   // Cooldown period in seconds
	LastExpansionTime         int64 // Unix timestamp of last expansion
}

// NewBridgePool creates a new bridge pool with default configuration
func NewBridgePool(bridgeName string) *BridgePool {
	return &BridgePool{
		BridgeName:    bridgeName,
		ResourceName:  BridgeResourceName(bridgeName),
		SocketPath:    SocketPath(bridgeName),
		PoolSize:      DefaultPoolSize,
		AllocatedDevs: make(map[string]*DeviceInfo),
		DeviceCounter: 0,

		// Initialize dynamic expansion settings
		ExpansionEnabled:          DynamicExpansionEnabled,
		ExpansionThreshold:        ExpansionThresholdPercent,
		ExpansionIncrementPercent: ExpansionIncrementPercent,
		ExpansionIncrementMin:     ExpansionIncrementMin,
		ExpansionIncrementMax:     ExpansionIncrementMax,
		MaxPoolSize:               MaxPoolSize,
		ExpansionCooldown:         ExpansionCooldownSeconds,
		LastExpansionTime:         0,
	}
}

// NewBridgePoolWithConfig creates a new bridge pool with the specified configuration
func NewBridgePoolWithConfig(bridgeName string, config *Configuration) *BridgePool {
	return &BridgePool{
		BridgeName:    bridgeName,
		ResourceName:  BridgeResourceName(bridgeName),
		SocketPath:    SocketPath(bridgeName),
		PoolSize:      config.DefaultPoolSize,
		AllocatedDevs: make(map[string]*DeviceInfo),
		DeviceCounter: 0,

		// Initialize dynamic expansion settings from configuration
		ExpansionEnabled:          config.DynamicExpansionEnabled,
		ExpansionThreshold:        config.ExpansionThresholdPercent,
		ExpansionIncrementPercent: config.ExpansionIncrementPercent,
		ExpansionIncrementMin:     config.ExpansionIncrementMin,
		ExpansionIncrementMax:     config.ExpansionIncrementMax,
		MaxPoolSize:               config.MaxPoolSize,
		ExpansionCooldown:         config.ExpansionCooldownSeconds,
		LastExpansionTime:         0,
	}
}
