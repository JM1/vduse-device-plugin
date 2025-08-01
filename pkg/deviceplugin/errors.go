package deviceplugin

import (
	"errors"
	"fmt"
	"strings"

	"github.com/sirupsen/logrus"
)

// ErrorCategory represents different categories of errors for consistent handling
type ErrorCategory string

const (
	// ErrorCategoryValidation represents input validation errors
	ErrorCategoryValidation ErrorCategory = "validation"
	// ErrorCategoryConfiguration represents configuration-related errors
	ErrorCategoryConfiguration ErrorCategory = "configuration"
	// ErrorCategorySystem represents system-level errors (file system, network, etc.)
	ErrorCategorySystem ErrorCategory = "system"
	// ErrorCategoryAPI represents API call errors (Kubernetes, OVS, etc.)
	ErrorCategoryAPI ErrorCategory = "api"
	// ErrorCategoryResource represents resource management errors
	ErrorCategoryResource ErrorCategory = "resource"
	// ErrorCategoryInternal represents internal logic errors
	ErrorCategoryInternal ErrorCategory = "internal"
	// ErrorCategoryExternal represents errors from external dependencies
	ErrorCategoryExternal ErrorCategory = "external"
)

// ErrorSeverity represents the severity level of an error
type ErrorSeverity string

const (
	// ErrorSeverityFatal represents errors that should cause immediate termination
	ErrorSeverityFatal ErrorSeverity = "fatal"
	// ErrorSeverityRecoverable represents errors that can be recovered from
	ErrorSeverityRecoverable ErrorSeverity = "recoverable"
	// ErrorSeverityWarning represents non-critical errors that should be logged
	ErrorSeverityWarning ErrorSeverity = "warning"
)

// VDUSEError represents a standardized error with category, severity, and context
type VDUSEError struct {
	Category  ErrorCategory
	Severity  ErrorSeverity
	Operation string
	Component string
	Message   string
	Cause     error
	Retryable bool
	Metadata  map[string]interface{}
}

// Error implements the error interface
func (e *VDUSEError) Error() string {
	var parts []string

	if e.Component != "" {
		parts = append(parts, fmt.Sprintf("[%s]", e.Component))
	}

	if e.Operation != "" {
		parts = append(parts, fmt.Sprintf("%s:", e.Operation))
	}

	parts = append(parts, e.Message)

	if e.Cause != nil {
		parts = append(parts, fmt.Sprintf("(cause: %v)", e.Cause))
	}

	return strings.Join(parts, " ")
}

// Unwrap returns the underlying cause error for error wrapping
func (e *VDUSEError) Unwrap() error {
	return e.Cause
}

// IsFatal returns true if the error should cause immediate termination
func (e *VDUSEError) IsFatal() bool {
	return e.Severity == ErrorSeverityFatal
}

// IsRetryable returns true if the operation can be retried
func (e *VDUSEError) IsRetryable() bool {
	return e.Retryable
}

// WithMetadata adds metadata to the error
func (e *VDUSEError) WithMetadata(key string, value interface{}) *VDUSEError {
	if e.Metadata == nil {
		e.Metadata = make(map[string]interface{})
	}
	e.Metadata[key] = value
	return e
}

// ErrorBuilder provides a fluent interface for building errors
type ErrorBuilder struct {
	error *VDUSEError
}

// NewError creates a new error builder
func NewError(category ErrorCategory, message string) *ErrorBuilder {
	return &ErrorBuilder{
		error: &VDUSEError{
			Category: category,
			Severity: ErrorSeverityRecoverable, // Default severity
			Message:  message,
			Metadata: make(map[string]interface{}),
		},
	}
}

// WithSeverity sets the error severity
func (eb *ErrorBuilder) WithSeverity(severity ErrorSeverity) *ErrorBuilder {
	eb.error.Severity = severity
	return eb
}

// WithOperation sets the operation context
func (eb *ErrorBuilder) WithOperation(operation string) *ErrorBuilder {
	eb.error.Operation = operation
	return eb
}

// WithComponent sets the component context
func (eb *ErrorBuilder) WithComponent(component string) *ErrorBuilder {
	eb.error.Component = component
	return eb
}

// WithCause sets the underlying cause error
func (eb *ErrorBuilder) WithCause(cause error) *ErrorBuilder {
	eb.error.Cause = cause
	return eb
}

// WithRetryable marks the error as retryable
func (eb *ErrorBuilder) WithRetryable(retryable bool) *ErrorBuilder {
	eb.error.Retryable = retryable
	return eb
}

// WithMetadata adds metadata to the error
func (eb *ErrorBuilder) WithMetadata(key string, value interface{}) *ErrorBuilder {
	eb.error.Metadata[key] = value
	return eb
}

// Build returns the constructed error
func (eb *ErrorBuilder) Build() *VDUSEError {
	return eb.error
}

// Error returns the constructed error as a standard error interface
func (eb *ErrorBuilder) Error() error {
	return eb.error
}

// StandardErrors provides common standardized errors
type StandardErrors struct{}

// NewStandardErrors creates a new instance of standard errors
func NewStandardErrors() *StandardErrors {
	return &StandardErrors{}
}

// ValidationError creates a validation error
func (se *StandardErrors) ValidationError(field, message string) error {
	return NewError(ErrorCategoryValidation, fmt.Sprintf("invalid %s: %s", field, message)).
		WithSeverity(ErrorSeverityRecoverable).
		WithMetadata("field", field).
		Error()
}

// ConfigurationError creates a configuration error
func (se *StandardErrors) ConfigurationError(setting, message string) error {
	return NewError(ErrorCategoryConfiguration, fmt.Sprintf("configuration error for %s: %s", setting, message)).
		WithSeverity(ErrorSeverityFatal).
		WithMetadata("setting", setting).
		Error()
}

// SystemError creates a system-level error
func (se *StandardErrors) SystemError(operation string, cause error) error {
	return NewError(ErrorCategorySystem, fmt.Sprintf("system operation failed: %s", operation)).
		WithCause(cause).
		WithSeverity(ErrorSeverityRecoverable).
		WithRetryable(true).
		WithMetadata("operation", operation).
		Error()
}

// APIError creates an API call error
func (se *StandardErrors) APIError(api, operation string, cause error) error {
	return NewError(ErrorCategoryAPI, fmt.Sprintf("%s API call failed: %s", api, operation)).
		WithCause(cause).
		WithSeverity(ErrorSeverityRecoverable).
		WithRetryable(true).
		WithMetadata("api", api).
		WithMetadata("operation", operation).
		Error()
}

// ResourceError creates a resource management error
func (se *StandardErrors) ResourceError(resource, operation string, cause error) error {
	return NewError(ErrorCategoryResource, fmt.Sprintf("resource operation failed: %s %s", operation, resource)).
		WithCause(cause).
		WithSeverity(ErrorSeverityRecoverable).
		WithRetryable(false).
		WithMetadata("resource", resource).
		WithMetadata("operation", operation).
		Error()
}

// InternalError creates an internal logic error
func (se *StandardErrors) InternalError(component, message string) error {
	return NewError(ErrorCategoryInternal, fmt.Sprintf("internal error in %s: %s", component, message)).
		WithSeverity(ErrorSeverityRecoverable).
		WithComponent(component).
		WithRetryable(false).
		Error()
}

// ExternalError creates an external dependency error
func (se *StandardErrors) ExternalError(service, operation string, cause error) error {
	return NewError(ErrorCategoryExternal, fmt.Sprintf("external service error: %s %s", service, operation)).
		WithCause(cause).
		WithSeverity(ErrorSeverityRecoverable).
		WithRetryable(true).
		WithMetadata("service", service).
		WithMetadata("operation", operation).
		Error()
}

// ErrorHandler provides standardized error handling patterns
type ErrorHandler struct {
	logger    *logrus.Logger
	component string
}

// NewErrorHandler creates a new error handler
func NewErrorHandler(logger *logrus.Logger, component string) *ErrorHandler {
	return &ErrorHandler{
		logger:    logger,
		component: component,
	}
}

// Handle processes an error according to standardized patterns
func (eh *ErrorHandler) Handle(err error) error {
	if err == nil {
		return nil
	}

	// Convert to VDUSEError if it's not already
	var vduseErr *VDUSEError
	if !errors.As(err, &vduseErr) {
		// Wrap unknown errors as internal errors
		vduseErr = NewError(ErrorCategoryInternal, err.Error()).
			WithComponent(eh.component).
			WithCause(err).
			Build()
	}

	// Log according to severity
	logFields := logrus.Fields{
		"category":  vduseErr.Category,
		"severity":  vduseErr.Severity,
		"component": vduseErr.Component,
		"operation": vduseErr.Operation,
		"retryable": vduseErr.Retryable,
	}

	// Add metadata to log fields
	for k, v := range vduseErr.Metadata {
		logFields[fmt.Sprintf("meta_%s", k)] = v
	}

	switch vduseErr.Severity {
	case ErrorSeverityFatal:
		eh.logger.WithFields(logFields).WithError(vduseErr.Cause).Fatal(vduseErr.Message)
	case ErrorSeverityRecoverable:
		eh.logger.WithFields(logFields).WithError(vduseErr.Cause).Error(vduseErr.Message)
	case ErrorSeverityWarning:
		eh.logger.WithFields(logFields).WithError(vduseErr.Cause).Warn(vduseErr.Message)
	}

	return vduseErr
}

// HandleAndReturn logs an error and returns it (for functions that need to return errors)
func (eh *ErrorHandler) HandleAndReturn(err error) error {
	return eh.Handle(err)
}

// HandleAndContinue logs an error but doesn't return it (for cases where execution continues)
func (eh *ErrorHandler) HandleAndContinue(err error) {
	eh.Handle(err)
}

// HandleFatal logs an error and terminates the program
func (eh *ErrorHandler) HandleFatal(err error) {
	if err == nil {
		return
	}

	// Force fatal severity
	var vduseErr *VDUSEError
	if !errors.As(err, &vduseErr) {
		vduseErr = NewError(ErrorCategoryInternal, err.Error()).
			WithSeverity(ErrorSeverityFatal).
			WithComponent(eh.component).
			WithCause(err).
			Build()
	} else {
		vduseErr.Severity = ErrorSeverityFatal
	}

	eh.Handle(vduseErr)
}

// WrapError wraps an existing error with additional context
func (eh *ErrorHandler) WrapError(err error, operation string) error {
	if err == nil {
		return nil
	}

	var vduseErr *VDUSEError
	if errors.As(err, &vduseErr) {
		// Already a VDUSEError, just add operation context
		if vduseErr.Operation == "" {
			vduseErr.Operation = operation
		}
		if vduseErr.Component == "" {
			vduseErr.Component = eh.component
		}
		return vduseErr
	}

	// Wrap as new VDUSEError
	return NewError(ErrorCategoryInternal, fmt.Sprintf("operation failed: %s", operation)).
		WithComponent(eh.component).
		WithOperation(operation).
		WithCause(err).
		Error()
}

// IsRetryableError checks if an error is retryable
func IsRetryableError(err error) bool {
	var vduseErr *VDUSEError
	if errors.As(err, &vduseErr) {
		return vduseErr.IsRetryable()
	}
	return false
}

// IsFatalError checks if an error is fatal
func IsFatalError(err error) bool {
	var vduseErr *VDUSEError
	if errors.As(err, &vduseErr) {
		return vduseErr.IsFatal()
	}
	return false
}

// GetErrorCategory returns the category of an error
func GetErrorCategory(err error) ErrorCategory {
	var vduseErr *VDUSEError
	if errors.As(err, &vduseErr) {
		return vduseErr.Category
	}
	return ErrorCategoryInternal
}

// GetErrorMetadata returns metadata from an error
func GetErrorMetadata(err error, key string) (interface{}, bool) {
	var vduseErr *VDUSEError
	if errors.As(err, &vduseErr) {
		value, exists := vduseErr.Metadata[key]
		return value, exists
	}
	return nil, false
}
