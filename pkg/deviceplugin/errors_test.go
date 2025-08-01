package deviceplugin

import (
	"errors"
	"testing"

	"github.com/sirupsen/logrus"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestVDUSEError_Error(t *testing.T) {
	tests := []struct {
		name     string
		vdErr    *VDUSEError
		expected string
	}{
		{
			name: "full error with all fields",
			vdErr: &VDUSEError{
				Category:  ErrorCategoryValidation,
				Severity:  ErrorSeverityRecoverable,
				Operation: "device_allocation",
				Component: "DeviceManager",
				Message:   "invalid device ID",
				Cause:     errors.New("original error"),
			},
			expected: "[DeviceManager] device_allocation: invalid device ID (cause: original error)",
		},
		{
			name: "error without component",
			vdErr: &VDUSEError{
				Operation: "test_operation",
				Message:   "test message",
			},
			expected: "test_operation: test message",
		},
		{
			name: "error without operation",
			vdErr: &VDUSEError{
				Component: "TestComponent",
				Message:   "test message",
			},
			expected: "[TestComponent] test message",
		},
		{
			name: "minimal error",
			vdErr: &VDUSEError{
				Message: "simple error",
			},
			expected: "simple error",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := tt.vdErr.Error()
			assert.Equal(t, tt.expected, result)
		})
	}
}

func TestVDUSEError_Unwrap(t *testing.T) {
	originalErr := errors.New("original error")
	vdErr := &VDUSEError{
		Message: "wrapped error",
		Cause:   originalErr,
	}

	unwrapped := vdErr.Unwrap()
	assert.Equal(t, originalErr, unwrapped)
}

func TestVDUSEError_IsFatal(t *testing.T) {
	tests := []struct {
		name     string
		severity ErrorSeverity
		expected bool
	}{
		{"fatal error", ErrorSeverityFatal, true},
		{"recoverable error", ErrorSeverityRecoverable, false},
		{"warning error", ErrorSeverityWarning, false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			vdErr := &VDUSEError{Severity: tt.severity}
			assert.Equal(t, tt.expected, vdErr.IsFatal())
		})
	}
}

func TestVDUSEError_IsRetryable(t *testing.T) {
	tests := []struct {
		name      string
		retryable bool
		expected  bool
	}{
		{"retryable error", true, true},
		{"non-retryable error", false, false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			vdErr := &VDUSEError{Retryable: tt.retryable}
			assert.Equal(t, tt.expected, vdErr.IsRetryable())
		})
	}
}

func TestVDUSEError_WithMetadata(t *testing.T) {
	vdErr := &VDUSEError{Message: "test error"}

	result := vdErr.WithMetadata("key1", "value1")

	assert.Equal(t, vdErr, result) // Should return same instance
	assert.Equal(t, "value1", vdErr.Metadata["key1"])
}

func TestErrorBuilder_FluentInterface(t *testing.T) {
	originalErr := errors.New("original error")

	err := NewError(ErrorCategoryValidation, "test message").
		WithSeverity(ErrorSeverityFatal).
		WithOperation("test_operation").
		WithComponent("TestComponent").
		WithCause(originalErr).
		WithRetryable(true).
		WithMetadata("key", "value").
		Build()

	assert.Equal(t, ErrorCategoryValidation, err.Category)
	assert.Equal(t, ErrorSeverityFatal, err.Severity)
	assert.Equal(t, "test_operation", err.Operation)
	assert.Equal(t, "TestComponent", err.Component)
	assert.Equal(t, "test message", err.Message)
	assert.Equal(t, originalErr, err.Cause)
	assert.True(t, err.Retryable)
	assert.Equal(t, "value", err.Metadata["key"])
}

func TestErrorBuilder_Error(t *testing.T) {
	err := NewError(ErrorCategoryValidation, "test message").Error()

	var vdErr *VDUSEError
	assert.True(t, errors.As(err, &vdErr))
	assert.Equal(t, "test message", vdErr.Message)
}

func TestStandardErrors_ValidationError(t *testing.T) {
	stdErrors := NewStandardErrors()

	err := stdErrors.ValidationError("deviceID", "cannot be empty")

	var vdErr *VDUSEError
	require.True(t, errors.As(err, &vdErr))
	assert.Equal(t, ErrorCategoryValidation, vdErr.Category)
	assert.Equal(t, ErrorSeverityRecoverable, vdErr.Severity)
	assert.Contains(t, vdErr.Message, "invalid deviceID")
	assert.Contains(t, vdErr.Message, "cannot be empty")
	assert.Equal(t, "deviceID", vdErr.Metadata["field"])
}

func TestStandardErrors_ConfigurationError(t *testing.T) {
	stdErrors := NewStandardErrors()

	err := stdErrors.ConfigurationError("log-level", "invalid value")

	var vdErr *VDUSEError
	require.True(t, errors.As(err, &vdErr))
	assert.Equal(t, ErrorCategoryConfiguration, vdErr.Category)
	assert.Equal(t, ErrorSeverityFatal, vdErr.Severity)
	assert.Contains(t, vdErr.Message, "log-level")
	assert.Equal(t, "log-level", vdErr.Metadata["setting"])
}

func TestStandardErrors_SystemError(t *testing.T) {
	stdErrors := NewStandardErrors()
	originalErr := errors.New("file not found")

	err := stdErrors.SystemError("file operation", originalErr)

	var vdErr *VDUSEError
	require.True(t, errors.As(err, &vdErr))
	assert.Equal(t, ErrorCategorySystem, vdErr.Category)
	assert.Equal(t, ErrorSeverityRecoverable, vdErr.Severity)
	assert.Equal(t, originalErr, vdErr.Cause)
	assert.True(t, vdErr.Retryable)
	assert.Equal(t, "file operation", vdErr.Metadata["operation"])
}

func TestStandardErrors_APIError(t *testing.T) {
	stdErrors := NewStandardErrors()
	originalErr := errors.New("connection refused")

	err := stdErrors.APIError("kubernetes", "pod list", originalErr)

	var vdErr *VDUSEError
	require.True(t, errors.As(err, &vdErr))
	assert.Equal(t, ErrorCategoryAPI, vdErr.Category)
	assert.Equal(t, originalErr, vdErr.Cause)
	assert.True(t, vdErr.Retryable)
	assert.Equal(t, "kubernetes", vdErr.Metadata["api"])
	assert.Equal(t, "pod list", vdErr.Metadata["operation"])
}

func TestStandardErrors_ResourceError(t *testing.T) {
	stdErrors := NewStandardErrors()
	originalErr := errors.New("allocation failed")

	err := stdErrors.ResourceError("device-123", "allocate", originalErr)

	var vdErr *VDUSEError
	require.True(t, errors.As(err, &vdErr))
	assert.Equal(t, ErrorCategoryResource, vdErr.Category)
	assert.Equal(t, originalErr, vdErr.Cause)
	assert.False(t, vdErr.Retryable)
	assert.Equal(t, "device-123", vdErr.Metadata["resource"])
	assert.Equal(t, "allocate", vdErr.Metadata["operation"])
}

func TestStandardErrors_InternalError(t *testing.T) {
	stdErrors := NewStandardErrors()

	err := stdErrors.InternalError("DeviceManager", "unexpected state")

	var vdErr *VDUSEError
	require.True(t, errors.As(err, &vdErr))
	assert.Equal(t, ErrorCategoryInternal, vdErr.Category)
	assert.Equal(t, "DeviceManager", vdErr.Component)
	assert.False(t, vdErr.Retryable)
}

func TestStandardErrors_ExternalError(t *testing.T) {
	stdErrors := NewStandardErrors()
	originalErr := errors.New("service unavailable")

	err := stdErrors.ExternalError("OVS", "bridge discovery", originalErr)

	var vdErr *VDUSEError
	require.True(t, errors.As(err, &vdErr))
	assert.Equal(t, ErrorCategoryExternal, vdErr.Category)
	assert.Equal(t, originalErr, vdErr.Cause)
	assert.True(t, vdErr.Retryable)
	assert.Equal(t, "OVS", vdErr.Metadata["service"])
	assert.Equal(t, "bridge discovery", vdErr.Metadata["operation"])
}

func TestErrorHandler_Handle(t *testing.T) {
	logger := logrus.New()
	logger.SetLevel(logrus.FatalLevel) // Suppress output during tests

	errHandler := NewErrorHandler(logger, "TestComponent")

	// Test handling nil error
	result := errHandler.Handle(nil)
	assert.Nil(t, result)

	// Test handling VDUSEError
	vdErr := NewError(ErrorCategoryValidation, "test error").
		WithSeverity(ErrorSeverityRecoverable).
		Build()

	result = errHandler.Handle(vdErr)
	assert.Equal(t, vdErr, result)

	// Test handling regular error (should be wrapped)
	regularErr := errors.New("regular error")
	result = errHandler.Handle(regularErr)

	var wrappedErr *VDUSEError
	require.True(t, errors.As(result, &wrappedErr))
	assert.Equal(t, ErrorCategoryInternal, wrappedErr.Category)
	assert.Equal(t, "TestComponent", wrappedErr.Component)
	assert.Equal(t, regularErr, wrappedErr.Cause)
}

func TestErrorHandler_WrapError(t *testing.T) {
	logger := logrus.New()
	logger.SetLevel(logrus.FatalLevel)

	errHandler := NewErrorHandler(logger, "TestComponent")

	// Test wrapping nil error
	result := errHandler.WrapError(nil, "test_operation")
	assert.Nil(t, result)

	// Test wrapping VDUSEError
	vdErr := NewError(ErrorCategoryValidation, "test error").Build()
	result = errHandler.WrapError(vdErr, "test_operation")

	var resultVdErr *VDUSEError
	require.True(t, errors.As(result, &resultVdErr))
	assert.Equal(t, "test_operation", resultVdErr.Operation)
	assert.Equal(t, "TestComponent", resultVdErr.Component)

	// Test wrapping regular error
	regularErr := errors.New("regular error")
	result = errHandler.WrapError(regularErr, "test_operation")

	require.True(t, errors.As(result, &resultVdErr))
	assert.Equal(t, ErrorCategoryInternal, resultVdErr.Category)
	assert.Equal(t, "test_operation", resultVdErr.Operation)
	assert.Equal(t, regularErr, resultVdErr.Cause)
}

func TestIsRetryableError(t *testing.T) {
	tests := []struct {
		name     string
		err      error
		expected bool
	}{
		{
			name:     "retryable VDUSE error",
			err:      NewError(ErrorCategorySystem, "test").WithRetryable(true).Error(),
			expected: true,
		},
		{
			name:     "non-retryable VDUSE error",
			err:      NewError(ErrorCategorySystem, "test").WithRetryable(false).Error(),
			expected: false,
		},
		{
			name:     "regular error",
			err:      errors.New("regular error"),
			expected: false,
		},
		{
			name:     "nil error",
			err:      nil,
			expected: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := IsRetryableError(tt.err)
			assert.Equal(t, tt.expected, result)
		})
	}
}

func TestIsFatalError(t *testing.T) {
	tests := []struct {
		name     string
		err      error
		expected bool
	}{
		{
			name:     "fatal VDUSE error",
			err:      NewError(ErrorCategoryConfiguration, "test").WithSeverity(ErrorSeverityFatal).Error(),
			expected: true,
		},
		{
			name:     "non-fatal VDUSE error",
			err:      NewError(ErrorCategoryValidation, "test").WithSeverity(ErrorSeverityRecoverable).Error(),
			expected: false,
		},
		{
			name:     "regular error",
			err:      errors.New("regular error"),
			expected: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := IsFatalError(tt.err)
			assert.Equal(t, tt.expected, result)
		})
	}
}

func TestGetErrorCategory(t *testing.T) {
	tests := []struct {
		name     string
		err      error
		expected ErrorCategory
	}{
		{
			name:     "validation error",
			err:      NewError(ErrorCategoryValidation, "test").Error(),
			expected: ErrorCategoryValidation,
		},
		{
			name:     "regular error",
			err:      errors.New("regular error"),
			expected: ErrorCategoryInternal,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := GetErrorCategory(tt.err)
			assert.Equal(t, tt.expected, result)
		})
	}
}

func TestGetErrorMetadata(t *testing.T) {
	err := NewError(ErrorCategoryValidation, "test").
		WithMetadata("key1", "value1").
		WithMetadata("key2", 42).
		Error()

	// Test existing metadata
	value, exists := GetErrorMetadata(err, "key1")
	assert.True(t, exists)
	assert.Equal(t, "value1", value)

	value, exists = GetErrorMetadata(err, "key2")
	assert.True(t, exists)
	assert.Equal(t, 42, value)

	// Test non-existing metadata
	value, exists = GetErrorMetadata(err, "nonexistent")
	assert.False(t, exists)
	assert.Nil(t, value)

	// Test regular error
	regularErr := errors.New("regular error")
	value, exists = GetErrorMetadata(regularErr, "key1")
	assert.False(t, exists)
	assert.Nil(t, value)
}

func TestErrorHandler_HandleAndReturn(t *testing.T) {
	logger := logrus.New()
	logger.SetLevel(logrus.FatalLevel)

	errHandler := NewErrorHandler(logger, "TestComponent")
	testErr := errors.New("test error")

	result := errHandler.HandleAndReturn(testErr)
	assert.Error(t, result)

	var vdErr *VDUSEError
	assert.True(t, errors.As(result, &vdErr))
}

func TestErrorHandler_HandleAndContinue(t *testing.T) {
	logger := logrus.New()
	logger.SetLevel(logrus.FatalLevel)

	errHandler := NewErrorHandler(logger, "TestComponent")
	testErr := errors.New("test error")

	// Should not panic or return anything
	errHandler.HandleAndContinue(testErr)
}

// Benchmark tests for performance validation
func BenchmarkVDUSEError_Error(b *testing.B) {
	vdErr := &VDUSEError{
		Category:  ErrorCategoryValidation,
		Severity:  ErrorSeverityRecoverable,
		Operation: "device_allocation",
		Component: "DeviceManager",
		Message:   "invalid device ID",
		Cause:     errors.New("original error"),
	}

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = vdErr.Error()
	}
}

func BenchmarkErrorBuilder_FluentInterface(b *testing.B) {
	originalErr := errors.New("original error")

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = NewError(ErrorCategoryValidation, "test message").
			WithSeverity(ErrorSeverityRecoverable).
			WithOperation("test_operation").
			WithComponent("TestComponent").
			WithCause(originalErr).
			WithRetryable(true).
			WithMetadata("key", "value").
			Error()
	}
}

func BenchmarkErrorHandler_Handle(b *testing.B) {
	logger := logrus.New()
	logger.SetLevel(logrus.FatalLevel)

	errHandler := NewErrorHandler(logger, "TestComponent")
	testErr := errors.New("test error")

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = errHandler.Handle(testErr)
	}
}
