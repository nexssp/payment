package stripe

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	payments "github.com/nexssp/payment"
	stripego "github.com/stripe/stripe-go/v81"
)

func TestCreateWebhookEndpointSendsConfiguredRequestAndReturnsSigningSecret(t *testing.T) {
	var requests int
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		requests++
		if request.Method != http.MethodPost || request.URL.Path != "/v1/webhook_endpoints" {
			t.Errorf("request = %s %s, want POST /v1/webhook_endpoints", request.Method, request.URL.Path)
		}
		if authorization := request.Header.Get("Authorization"); authorization != "Bearer sk_test_unit_test" {
			t.Errorf("Stripe Authorization = %q, want configured Bearer API key", authorization)
		}
		if err := request.ParseForm(); err != nil {
			t.Errorf("ParseForm: %v", err)
			writer.WriteHeader(http.StatusBadRequest)
			return
		}
		if request.Form.Get("url") != "https://app.example.test/webhooks/payments" {
			t.Errorf("url form value = %q", request.Form.Get("url"))
		}
		if got := []string{request.Form.Get("enabled_events[0]"), request.Form.Get("enabled_events[1]")}; !reflect.DeepEqual(got, []string{"checkout.session.completed", "customer.subscription.updated"}) {
			t.Errorf("enabled_events = %v (all form values: %v)", got, request.Form)
		}
		if version := request.Form.Get("api_version"); version != stripego.APIVersion {
			t.Errorf("api_version = %q, want %q", version, stripego.APIVersion)
		}
		if key := request.Header.Get("Idempotency-Key"); key != "provision-webhook-prod-v1" {
			t.Errorf("Idempotency-Key = %q", key)
		}
		writer.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(writer).Encode(map[string]any{
			"id": "we_test_123", "object": "webhook_endpoint", "url": "https://app.example.test/webhooks/payments",
			"enabled_events": []string{"checkout.session.completed", "customer.subscription.updated"},
			"secret":         "whsec_generated_once",
		})
	}))
	defer server.Close()

	provider, err := New(Config{
		APIKey:  "sk_test_unit_test",
		Backend: stripego.GetBackendWithConfig(stripego.APIBackend, &stripego.BackendConfig{URL: stripego.String(server.URL)}),
	})
	if err != nil {
		t.Fatal(err)
	}
	endpoint, err := provider.CreateWebhookEndpoint(t.Context(), payments.CreateWebhookEndpointRequest{
		URL: "https://app.example.test/webhooks/payments",
		EnabledEvents: []string{
			"checkout.session.completed", "customer.subscription.updated",
		},
		IdempotencyKey: "provision-webhook-prod-v1",
	})
	if err != nil {
		t.Fatalf("CreateWebhookEndpoint: %v", err)
	}
	if requests != 1 {
		t.Fatalf("Stripe requests = %d, want one", requests)
	}
	if endpoint.ID != "we_test_123" || endpoint.URL != "https://app.example.test/webhooks/payments" || endpoint.SigningSecret != "whsec_generated_once" {
		t.Fatalf("created endpoint = %+v", endpoint)
	}
	if !reflect.DeepEqual(endpoint.EnabledEvents, []string{"checkout.session.completed", "customer.subscription.updated"}) {
		t.Fatalf("enabled events = %v", endpoint.EnabledEvents)
	}
}

func TestCreateWebhookEndpointWrapsAPIErrorWithoutExposingResponseBody(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
		writer.Header().Set("Content-Type", "application/json")
		writer.WriteHeader(http.StatusBadRequest)
		_, _ = writer.Write([]byte(`{"error":{"type":"invalid_request_error","message":"provider rejected request"}}`))
	}))
	defer server.Close()
	provider, err := New(Config{
		APIKey:  "sk_test_unit_test",
		Backend: stripego.GetBackendWithConfig(stripego.APIBackend, &stripego.BackendConfig{URL: stripego.String(server.URL)}),
	})
	if err != nil {
		t.Fatal(err)
	}
	_, err = provider.CreateWebhookEndpoint(t.Context(), payments.CreateWebhookEndpointRequest{
		URL: "https://app.example.test/webhooks/payments", EnabledEvents: []string{"invoice.paid"}, IdempotencyKey: "create-webhook-1",
	})
	var providerErr *payments.ProviderError
	if !errors.As(err, &providerErr) || providerErr.StatusCode != http.StatusBadRequest {
		t.Fatalf("CreateWebhookEndpoint error = %v, want provider HTTP 400 error", err)
	}
	if strings.Contains(err.Error(), "provider rejected request") {
		t.Fatalf("provider error exposed raw response body: %v", err)
	}
}

func TestCreateWebhookEndpointRejectsMissingOneTimeSecret(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
		writer.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(writer).Encode(map[string]string{
			"id": "we_test_123", "url": "https://app.example.test/webhooks/payments",
		})
	}))
	defer server.Close()
	provider, err := New(Config{
		APIKey:  "sk_test_unit_test",
		Backend: stripego.GetBackendWithConfig(stripego.APIBackend, &stripego.BackendConfig{URL: stripego.String(server.URL)}),
	})
	if err != nil {
		t.Fatal(err)
	}
	if endpoint, err := provider.CreateWebhookEndpoint(t.Context(), payments.CreateWebhookEndpointRequest{
		URL: "https://app.example.test/webhooks/payments", EnabledEvents: []string{"invoice.paid"}, IdempotencyKey: "create-webhook-2",
	}); err == nil || endpoint.SigningSecret != "" {
		t.Fatalf("CreateWebhookEndpoint = %+v, %v; want incomplete-response error", endpoint, err)
	}
}
