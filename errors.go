package payments

import (
	"errors"
	"fmt"

	"github.com/nexssp/kernel/xerr"
)

var (
	ErrInvalidRequest     = xerr.Validation("payments: invalid request")
	ErrNotConfigured      = xerr.Unavailable("payments: provider is not configured")
	ErrUnsupported        = xerr.BadRequest("payments: provider does not support this operation")
	ErrInvalidWebhook     = xerr.Validation("payments: invalid webhook")
	ErrProviderNotFound   = xerr.NotFound("payments: provider not found")
	ErrProviderRegistered = xerr.Conflict("payments: provider already registered")
)

// ProviderError carries safe request details. Error omits raw provider responses;
// Unwrap preserves the cause and its category.
type ProviderError struct {
	Provider   string
	Operation  string
	StatusCode int
	RequestID  string
	Retryable  bool
	Kind       xerr.Kind
	Cause      error
}

func (e *ProviderError) Error() string {
	if e == nil {
		return "payments: provider request failed"
	}
	message := fmt.Sprintf("payments: %s %s failed", e.Provider, e.Operation)
	if e.StatusCode != 0 {
		message += fmt.Sprintf(" (HTTP %d)", e.StatusCode)
	}
	if e.RequestID != "" {
		message += fmt.Sprintf(" (request ID %s)", e.RequestID)
	}
	return message
}

func (e *ProviderError) Unwrap() error {
	if e == nil {
		return nil
	}
	if e.Kind == "" {
		return e.Cause
	}
	return &xerr.AppError{
		Kind:    e.Kind,
		Message: "payments: provider request failed",
		Cause:   e.Cause,
	}
}

// IsRetryable reports whether the provider explicitly classified an operation
// failure as safe to retry with the same idempotency key.
func IsRetryable(err error) bool {
	var providerErr *ProviderError
	return errors.As(err, &providerErr) && providerErr.Retryable
}
