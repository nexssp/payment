package stripe

import (
	"strings"
	"time"

	"github.com/nexssp/kernel/xerr"
	payments "github.com/nexssp/payment"
)

// WebhookConfig contains settings needed only to verify Stripe webhook events.
type WebhookConfig struct {
	WebhookSecret            string
	WebhookTolerance         time.Duration
	IgnoreAPIVersionMismatch bool
}

// WebhookOnlyVerifier verifies Stripe events without requiring an API key.
type WebhookOnlyVerifier struct {
	webhookSecret            string
	webhookTolerance         time.Duration
	ignoreAPIVersionMismatch bool
}

// NewWebhookVerifier constructs a verifier for webhook-only deployments.
func NewWebhookVerifier(config WebhookConfig) (*WebhookOnlyVerifier, error) {
	secret := config.WebhookSecret
	if secret == "" || strings.TrimSpace(secret) != secret || strings.ContainsAny(secret, "\r\n\x00") {
		return nil, xerr.Validation("payments: Stripe webhook signing secret is required and must be valid", payments.ErrNotConfigured)
	}
	if err := validateWebhookTolerance(config.WebhookTolerance); err != nil {
		return nil, err
	}
	return &WebhookOnlyVerifier{
		webhookSecret: secret, webhookTolerance: config.WebhookTolerance,
		ignoreAPIVersionMismatch: config.IgnoreAPIVersionMismatch,
	}, nil
}

func (v *WebhookOnlyVerifier) Name() string { return payments.ProviderStripe }

func (v *WebhookOnlyVerifier) SignatureHeader() string { return SignatureHeader }

func (v *WebhookOnlyVerifier) VerifyWebhook(payload []byte, signature string) (payments.Event, error) {
	return verifyWebhook(payload, signature, v.webhookSecret, v.webhookTolerance, v.ignoreAPIVersionMismatch)
}

func validateWebhookTolerance(tolerance time.Duration) error {
	if tolerance < 0 || tolerance > maxWebhookTolerance {
		return xerr.Validation("payments: Stripe webhook tolerance must be between zero and five minutes", payments.ErrInvalidRequest)
	}
	return nil
}

var _ payments.WebhookVerifier = (*WebhookOnlyVerifier)(nil)
