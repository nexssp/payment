package stripe

import (
	"encoding/json"
	"errors"
	"testing"
	"time"

	payments "github.com/nexssp/payment"
	stripego "github.com/stripe/stripe-go/v81"
	"github.com/stripe/stripe-go/v81/webhook"
)

func TestNewWebhookVerifierWorksWithoutStripeAPIKey(t *testing.T) {
	verifier, err := NewWebhookVerifier(WebhookConfig{WebhookSecret: testWebhookSecret})
	if err != nil {
		t.Fatalf("NewWebhookVerifier: %v", err)
	}
	if verifier.Name() != payments.ProviderStripe || verifier.SignatureHeader() != SignatureHeader {
		t.Fatalf("verifier identity = %q / %q", verifier.Name(), verifier.SignatureHeader())
	}
	payload, err := json.Marshal(map[string]any{
		"id": "evt_webhook_only", "object": "event", "api_version": stripego.APIVersion,
		"created": time.Now().Unix(), "type": "payment_intent.succeeded",
		"data": map[string]any{"object": map[string]any{"id": "pi_1", "object": "payment_intent"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	signed := webhook.GenerateTestSignedPayload(&webhook.UnsignedPayload{Payload: payload, Secret: testWebhookSecret})
	event, err := verifier.VerifyWebhook(payload, signed.Header)
	if err != nil {
		t.Fatalf("VerifyWebhook: %v", err)
	}
	if event.ID != "evt_webhook_only" || event.ObjectID != "pi_1" {
		t.Fatalf("verified event = %+v", event)
	}
}

func TestNewWebhookVerifierValidatesSecretAndTolerance(t *testing.T) {
	for _, testCase := range []struct {
		name   string
		config WebhookConfig
		want   error
	}{
		{name: "missing secret", want: payments.ErrNotConfigured},
		{name: "invalid secret", config: WebhookConfig{WebhookSecret: " secret "}, want: payments.ErrNotConfigured},
		{name: "negative tolerance", config: WebhookConfig{WebhookSecret: testWebhookSecret, WebhookTolerance: -time.Second}, want: payments.ErrInvalidRequest},
		{name: "excessive tolerance", config: WebhookConfig{WebhookSecret: testWebhookSecret, WebhookTolerance: maxWebhookTolerance + time.Second}, want: payments.ErrInvalidRequest},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			if _, err := NewWebhookVerifier(testCase.config); !errors.Is(err, testCase.want) {
				t.Fatalf("NewWebhookVerifier error = %v, want %v", err, testCase.want)
			}
		})
	}
}
