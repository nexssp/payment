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

const testWebhookSecret = "whsec_test_only"

func TestNewRequiresServerSideAPIKey(t *testing.T) {
	for _, key := range []string{"", "pk_test_public", "sk_test_with whitespace", "rk_live_bad\nkey"} {
		if _, err := New(Config{APIKey: key}); !errors.Is(err, payments.ErrNotConfigured) {
			t.Errorf("New(%q) error = %v, want ErrNotConfigured", key, err)
		}
	}
	provider, err := New(Config{APIKey: "sk_test_unit_test"})
	if err != nil {
		t.Fatalf("New with test secret key: %v", err)
	}
	if provider.Name() != payments.ProviderStripe {
		t.Fatalf("provider name = %q", provider.Name())
	}
}

func TestNewCapsWebhookToleranceAtFiveMinutes(t *testing.T) {
	for _, testCase := range []struct {
		name      string
		tolerance time.Duration
		wantErr   bool
	}{
		{name: "default", tolerance: 0},
		{name: "maximum", tolerance: maxWebhookTolerance},
		{name: "negative", tolerance: -time.Second, wantErr: true},
		{name: "above maximum", tolerance: maxWebhookTolerance + time.Second, wantErr: true},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			provider, err := New(Config{APIKey: "sk_test_unit_test", WebhookTolerance: testCase.tolerance})
			if (err != nil) != testCase.wantErr {
				t.Fatalf("New() error = %v, want error=%v", err, testCase.wantErr)
			}
			if err == nil && provider.webhookTolerance != testCase.tolerance {
				t.Fatalf("stored tolerance = %s, want %s", provider.webhookTolerance, testCase.tolerance)
			}
		})
	}
}

func TestVerifyWebhookNormalizesCheckoutAndKeepsRawDataOutOfJSON(t *testing.T) {
	provider, err := New(Config{APIKey: "sk_test_unit_test", WebhookSecret: testWebhookSecret})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Truncate(time.Second)
	payload, err := json.Marshal(map[string]any{
		"id": "evt_checkout_test", "object": "event", "api_version": stripego.APIVersion,
		"account": "acct_connected_test",
		"created": now.Unix(), "livemode": false,
		"type": "checkout.session.async_payment_succeeded",
		"data": map[string]any{"object": map[string]any{
			"id": "cs_123", "object": "checkout.session", "mode": "payment",
			"status": "complete", "payment_status": "paid", "amount_total": 4599,
			"currency": "pln", "client_reference_id": "account-1", "customer": "cus_1",
			"metadata": map[string]string{"attempt_id": "attempt-1"},
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	signed := webhook.GenerateTestSignedPayload(&webhook.UnsignedPayload{Payload: payload, Secret: testWebhookSecret})
	event, err := provider.VerifyWebhook(payload, signed.Header)
	if err != nil {
		t.Fatalf("VerifyWebhook: %v", err)
	}
	if event.ID != "evt_checkout_test" || event.Type != "checkout.async_succeeded" || event.OriginalType != "checkout.session.async_payment_succeeded" || event.ProviderAccountID != "acct_connected_test" {
		t.Fatalf("normalized event = %+v", event)
	}
	if event.Checkout == nil || event.Checkout.ID != "cs_123" || event.Checkout.AmountTotalMinor != 4599 || event.CustomerID != "cus_1" {
		t.Fatalf("checkout event = %+v", event)
	}
	if event.Checkout.ProviderAccountID != "" {
		t.Fatalf("Stripe account ID must remain on the event envelope, checkout account ID = %q", event.Checkout.ProviderAccountID)
	}
	if len(event.RawData) == 0 {
		t.Fatal("expected verified raw object data for app-owned reconciliation")
	}
	encoded, err := json.Marshal(event)
	if err != nil {
		t.Fatal(err)
	}
	if contains := string(encoded); contains == "" || hasRawDataField(encoded) {
		t.Fatalf("event JSON should omit raw object payload: %s", encoded)
	}
}

func TestVerifyWebhookNormalizesSubscriptionItemPriceMetadata(t *testing.T) {
	provider, err := New(Config{APIKey: "sk_test_unit_test", WebhookSecret: testWebhookSecret})
	if err != nil {
		t.Fatal(err)
	}
	payload, err := json.Marshal(map[string]any{
		"id": "evt_subscription_test", "object": "event", "api_version": stripego.APIVersion,
		"created": time.Now().Unix(), "livemode": false, "type": "customer.subscription.updated",
		"data": map[string]any{"object": map[string]any{
			"id": "sub_123", "object": "subscription", "customer": "cus_123", "status": "active",
			"items": map[string]any{"object": "list", "data": []any{map[string]any{
				"id": "si_123", "object": "subscription_item", "quantity": 1,
				"price": map[string]any{
					"id": "price_pro", "object": "price", "currency": "pln", "unit_amount": 32989,
					"metadata": map[string]string{"plan_id": "PRO_2026", "billing_interval": "year"},
				},
			}}},
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	signed := webhook.GenerateTestSignedPayload(&webhook.UnsignedPayload{Payload: payload, Secret: testWebhookSecret})
	event, err := provider.VerifyWebhook(payload, signed.Header)
	if err != nil {
		t.Fatalf("VerifyWebhook: %v", err)
	}
	if event.Subscription == nil || len(event.Subscription.Items) != 1 {
		t.Fatalf("normalized subscription = %+v", event.Subscription)
	}
	metadata := event.Subscription.Items[0].Metadata
	if metadata["plan_id"] != "PRO_2026" || metadata["billing_interval"] != "year" {
		t.Fatalf("normalized item metadata = %v, want Stripe Price metadata", metadata)
	}
}

func TestVerifyWebhookRejectsTamperedPayloadAndMissingSecret(t *testing.T) {
	provider, err := New(Config{APIKey: "sk_test_unit_test", WebhookSecret: testWebhookSecret})
	if err != nil {
		t.Fatal(err)
	}
	payload := []byte(`{"id":"evt_1","object":"event","api_version":"` + stripego.APIVersion + `","created":` + json.Number("0").String() + `,"type":"payment_intent.succeeded","data":{"object":{"id":"pi_1","object":"payment_intent"}}}`)
	signed := webhook.GenerateTestSignedPayload(&webhook.UnsignedPayload{Payload: payload, Secret: testWebhookSecret})
	if _, err := provider.VerifyWebhook(append(payload, ' '), signed.Header); !errors.Is(err, payments.ErrInvalidWebhook) {
		t.Fatalf("tampered payload error = %v, want ErrInvalidWebhook", err)
	}
	unconfigured, err := New(Config{APIKey: "sk_test_unit_test"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := unconfigured.VerifyWebhook(payload, signed.Header); !errors.Is(err, payments.ErrNotConfigured) {
		t.Fatalf("missing webhook secret error = %v, want ErrNotConfigured", err)
	}
}

func hasRawDataField(payload []byte) bool {
	var value map[string]any
	if json.Unmarshal(payload, &value) != nil {
		return true
	}
	_, exists := value["RawData"]
	return exists
}
