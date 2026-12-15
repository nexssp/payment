package payments

import (
	"errors"
	"io"
	"net/http"
	"strings"

	"github.com/nexssp/kernel/xerr"
)

type WebhookHandlerConfig struct {
	MaxBodyBytes int64
}

// NewWebhookHandler verifies the signature against the unmodified request body,
// then calls the application handler. Applications own durable event
// deduplication and reconciliation.
func NewWebhookHandler(verifier WebhookVerifier, handle EventHandler, config WebhookHandlerConfig) (http.Handler, error) {
	if verifier == nil {
		return nil, xerr.Validation("payments: webhook verifier is required")
	}
	if handle == nil {
		return nil, xerr.Validation("payments: webhook event handler is required")
	}
	header := strings.TrimSpace(verifier.SignatureHeader())
	if header == "" || strings.ContainsAny(header, " \t\r\n:") || http.CanonicalHeaderKey(header) == "" {
		return nil, xerr.Validation("payments: provider returned an invalid webhook signature header name")
	}
	providerName := verifier.Name()
	if strings.TrimSpace(providerName) == "" {
		return nil, xerr.Validation("payments: webhook verifier provider name is required")
	}
	maxBodyBytes := config.MaxBodyBytes
	if maxBodyBytes == 0 {
		maxBodyBytes = DefaultWebhookMaxBodyBytes
	}
	if maxBodyBytes < 1 || maxBodyBytes > MaxWebhookBodyBytes {
		return nil, xerr.Validation("payments: webhook body limit must be between 1 byte and 16 MiB")
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", http.MethodPost)
			writeWebhookResponse(w, http.StatusMethodNotAllowed, "method not allowed")
			return
		}
		if r.Body == nil {
			writeWebhookResponse(w, http.StatusBadRequest, "missing request body")
			return
		}
		body := http.MaxBytesReader(w, r.Body, maxBodyBytes)
		payload, err := io.ReadAll(body)
		if err != nil {
			var tooLarge *http.MaxBytesError
			if errors.As(err, &tooLarge) {
				writeWebhookResponse(w, http.StatusRequestEntityTooLarge, "webhook payload too large")
				return
			}
			writeWebhookResponse(w, http.StatusBadRequest, "could not read webhook payload")
			return
		}
		signature := r.Header.Get(header)
		if strings.TrimSpace(signature) == "" {
			writeWebhookResponse(w, http.StatusBadRequest, "missing webhook signature")
			return
		}
		event, err := verifier.VerifyWebhook(payload, signature)
		if err != nil {
			switch {
			case errors.Is(err, ErrNotConfigured):
				writeWebhookResponse(w, http.StatusServiceUnavailable, "webhook verification is not configured")
			case errors.Is(err, ErrInvalidWebhook):
				writeWebhookResponse(w, http.StatusBadRequest, "invalid webhook signature or payload")
			default:
				writeWebhookResponse(w, http.StatusInternalServerError, "webhook verification failed")
			}
			return
		}
		if event.ID == "" {
			writeWebhookResponse(w, http.StatusInternalServerError, "webhook event is incomplete")
			return
		}
		if event.Provider == "" {
			event.Provider = providerName
		} else if event.Provider != providerName {
			writeWebhookResponse(w, http.StatusInternalServerError, "webhook provider mismatch")
			return
		}
		if err := handle(r.Context(), event); err != nil {
			writeWebhookResponse(w, http.StatusInternalServerError, "webhook processing failed")
			return
		}
		writeWebhookResponse(w, http.StatusOK, "received")
	}), nil
}

func writeWebhookResponse(w http.ResponseWriter, status int, message string) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_, _ = io.WriteString(w, message+"\n")
}
