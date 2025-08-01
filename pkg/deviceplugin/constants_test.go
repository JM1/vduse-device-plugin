package deviceplugin

import (
	"os"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestTimingConstants verifies the timing constants have expected values
func TestTimingConstants(t *testing.T) {
	assert.Equal(t, 60*time.Second, BridgeDiscoveryInterval, "BridgeDiscoveryInterval should be 60 seconds")
	assert.Equal(t, 30*time.Second, DeviceMonitoringInterval, "DeviceMonitoringInterval should be 30 seconds")
}

func TestDefaultConfiguration(t *testing.T) {
	config := DefaultConfiguration()

	assert.NotNil(t, config)
	assert.Equal(t, 50, config.DefaultPoolSize)
	assert.Equal(t, true, config.DynamicExpansionEnabled)
	assert.Equal(t, 80, config.ExpansionThresholdPercent)
	assert.Equal(t, 50, config.ExpansionIncrementPercent)
	assert.Equal(t, 25, config.ExpansionIncrementMin)
	assert.Equal(t, 100, config.ExpansionIncrementMax)
	assert.Equal(t, 500, config.MaxPoolSize)
	assert.Equal(t, 60, config.ExpansionCooldownSeconds)
}

func TestLoadConfigurationFromEnv_Defaults(t *testing.T) {
	// Clear any existing environment variables
	clearConfigEnvVars()
	defer clearConfigEnvVars()

	config, err := LoadConfigurationFromEnv()
	require.NoError(t, err)

	// Should match default configuration
	defaultConfig := DefaultConfiguration()
	assert.Equal(t, defaultConfig.DefaultPoolSize, config.DefaultPoolSize)
	assert.Equal(t, defaultConfig.DynamicExpansionEnabled, config.DynamicExpansionEnabled)
	assert.Equal(t, defaultConfig.ExpansionThresholdPercent, config.ExpansionThresholdPercent)
}

func TestLoadConfigurationFromEnv_CustomValues(t *testing.T) {
	// Clear any existing environment variables
	clearConfigEnvVars()
	defer clearConfigEnvVars()

	// Set custom environment variables
	os.Setenv("VDUSE_DEFAULT_POOL_SIZE", "100")
	os.Setenv("VDUSE_EXPANSION_ENABLED", "false")
	os.Setenv("VDUSE_EXPANSION_THRESHOLD_PERCENT", "90")
	os.Setenv("VDUSE_MAX_POOL_SIZE", "1000")

	config, err := LoadConfigurationFromEnv()
	require.NoError(t, err)

	assert.Equal(t, 100, config.DefaultPoolSize)
	assert.Equal(t, false, config.DynamicExpansionEnabled)
	assert.Equal(t, 90, config.ExpansionThresholdPercent)
	assert.Equal(t, 1000, config.MaxPoolSize)
}

func TestLoadConfigurationFromEnv_InvalidValues(t *testing.T) {
	tests := []struct {
		name   string
		envVar string
		value  string
		errMsg string
	}{
		{
			name:   "invalid integer",
			envVar: "VDUSE_DEFAULT_POOL_SIZE",
			value:  "not-a-number",
			errMsg: "invalid integer value",
		},
		{
			name:   "negative integer",
			envVar: "VDUSE_DEFAULT_POOL_SIZE",
			value:  "-10",
			errMsg: "must be positive",
		},
		{
			name:   "zero integer",
			envVar: "VDUSE_DEFAULT_POOL_SIZE",
			value:  "0",
			errMsg: "must be positive",
		},
		{
			name:   "invalid boolean",
			envVar: "VDUSE_EXPANSION_ENABLED",
			value:  "maybe",
			errMsg: "invalid boolean value",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			clearConfigEnvVars()
			defer clearConfigEnvVars()

			os.Setenv(tt.envVar, tt.value)

			config, err := LoadConfigurationFromEnv()
			assert.Nil(t, config)
			assert.Error(t, err)
			assert.Contains(t, err.Error(), tt.errMsg)
		})
	}
}

func TestConfiguration_Validate(t *testing.T) {
	tests := []struct {
		name      string
		config    *Configuration
		expectErr bool
		errMsg    string
	}{
		{
			name:      "valid default config",
			config:    DefaultConfiguration(),
			expectErr: false,
		},
		{
			name: "threshold too low",
			config: &Configuration{
				DefaultPoolSize:           50,
				ExpansionThresholdPercent: 0,
				ExpansionIncrementPercent: 50,
				ExpansionIncrementMin:     10,
				ExpansionIncrementMax:     100,
				MaxPoolSize:               500,
				ExpansionCooldownSeconds:  60,
			},
			expectErr: true,
			errMsg:    "expansion threshold must be at least 1%",
		},
		{
			name: "default pool size exceeds max",
			config: &Configuration{
				DefaultPoolSize:           600,
				ExpansionThresholdPercent: 80,
				ExpansionIncrementPercent: 50,
				ExpansionIncrementMin:     10,
				ExpansionIncrementMax:     100,
				MaxPoolSize:               500,
				ExpansionCooldownSeconds:  60,
			},
			expectErr: true,
			errMsg:    "default pool size (600) cannot exceed max pool size (500)",
		},
		{
			name: "min increment exceeds max",
			config: &Configuration{
				DefaultPoolSize:           50,
				ExpansionThresholdPercent: 80,
				ExpansionIncrementPercent: 50,
				ExpansionIncrementMin:     150,
				ExpansionIncrementMax:     100,
				MaxPoolSize:               500,
				ExpansionCooldownSeconds:  60,
			},
			expectErr: true,
			errMsg:    "expansion increment min (150) cannot exceed max (100)",
		},
		{
			name: "threshold over 100% gets normalized",
			config: &Configuration{
				DefaultPoolSize:           50,
				ExpansionThresholdPercent: 150,
				ExpansionIncrementPercent: 50,
				ExpansionIncrementMin:     10,
				ExpansionIncrementMax:     100,
				MaxPoolSize:               500,
				ExpansionCooldownSeconds:  60,
			},
			expectErr: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := tt.config.Validate()
			if tt.expectErr {
				assert.Error(t, err)
				if tt.errMsg != "" {
					assert.Contains(t, err.Error(), tt.errMsg)
				}
			} else {
				assert.NoError(t, err)
				// Check that threshold over 100% gets normalized
				if tt.config.ExpansionThresholdPercent > 100 {
					assert.Equal(t, 100, tt.config.ExpansionThresholdPercent)
				}
			}
		})
	}
}

func TestConfiguration_String(t *testing.T) {
	config := DefaultConfiguration()
	str := config.String()

	assert.Contains(t, str, "DefaultPoolSize:50")
	assert.Contains(t, str, "DynamicExpansionEnabled:true")
	assert.Contains(t, str, "ExpansionThresholdPercent:80%")
	assert.Contains(t, str, "MaxPoolSize:500")
}

func TestNewBridgePoolWithConfig(t *testing.T) {
	config := &Configuration{
		DefaultPoolSize:           100,
		DynamicExpansionEnabled:   false,
		ExpansionThresholdPercent: 90,
		ExpansionIncrementPercent: 25,
		ExpansionIncrementMin:     5,
		ExpansionIncrementMax:     50,
		MaxPoolSize:               1000,
		ExpansionCooldownSeconds:  30,
	}

	pool := NewBridgePoolWithConfig("test-bridge", config)

	assert.NotNil(t, pool)
	assert.Equal(t, "test-bridge", pool.BridgeName)
	assert.Equal(t, config.DefaultPoolSize, pool.PoolSize)
	assert.Equal(t, config.DynamicExpansionEnabled, pool.ExpansionEnabled)
	assert.Equal(t, config.ExpansionThresholdPercent, pool.ExpansionThreshold)
	assert.Equal(t, config.ExpansionIncrementPercent, pool.ExpansionIncrementPercent)
	assert.Equal(t, config.ExpansionIncrementMin, pool.ExpansionIncrementMin)
	assert.Equal(t, config.ExpansionIncrementMax, pool.ExpansionIncrementMax)
	assert.Equal(t, config.MaxPoolSize, pool.MaxPoolSize)
	assert.Equal(t, config.ExpansionCooldownSeconds, pool.ExpansionCooldown)
}

func TestLoadConfigurationFromEnv_ValidationErrors(t *testing.T) {
	// Clear any existing environment variables
	clearConfigEnvVars()
	defer clearConfigEnvVars()

	// Set values that will pass parsing but fail validation
	os.Setenv("VDUSE_DEFAULT_POOL_SIZE", "1000") // Exceeds max pool size
	os.Setenv("VDUSE_MAX_POOL_SIZE", "500")      // Less than default pool size

	config, err := LoadConfigurationFromEnv()
	assert.Nil(t, config)
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "configuration validation failed")
}

// Helper function to clear all configuration environment variables
func clearConfigEnvVars() {
	envVars := []string{
		"VDUSE_DEFAULT_POOL_SIZE",
		"VDUSE_EXPANSION_ENABLED",
		"VDUSE_EXPANSION_THRESHOLD_PERCENT",
		"VDUSE_EXPANSION_INCREMENT_PERCENT",
		"VDUSE_EXPANSION_INCREMENT_MIN",
		"VDUSE_EXPANSION_INCREMENT_MAX",
		"VDUSE_MAX_POOL_SIZE",
		"VDUSE_EXPANSION_COOLDOWN_SECONDS",
	}

	for _, envVar := range envVars {
		os.Unsetenv(envVar)
	}
}
