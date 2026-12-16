package payments

import (
	"bytes"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"testing"
)

func TestValidateCreateWebhookEndpointRequest(t *testing.T) {
	valid := CreateWebhookEndpointRequest{
		URL:            "https://app.example.test/webhooks/payments",
		EnabledEvents:  []string{"invoice.paid", "payment_intent.succeeded"},
		IdempotencyKey: "webhook-setup-v1",
	}
	cases := []struct {
		name   string
		mutate func(*CreateWebhookEndpointRequest)
	}{
		{name: "missing URL", mutate: func(request *CreateWebhookEndpointRequest) { request.URL = "" }},
		{name: "public HTTP URL", mutate: func(request *CreateWebhookEndpointRequest) { request.URL = "http://example.test/webhook" }},
		{name: "fragment URL", mutate: func(request *CreateWebhookEndpointRequest) { request.URL = "https://app.example.test/webhook#fragment" }},
		{name: "whitespace URL", mutate: func(request *CreateWebhookEndpointRequest) { request.URL = "https://app.example.test/my webhook" }},
		{name: "no events", mutate: func(request *CreateWebhookEndpointRequest) { request.EnabledEvents = nil }},
		{name: "duplicate event", mutate: func(request *CreateWebhookEndpointRequest) {
			request.EnabledEvents = []string{"invoice.paid", "invoice.paid"}
		}},
		{name: "empty event", mutate: func(request *CreateWebhookEndpointRequest) { request.EnabledEvents = []string{""} }},
		{name: "wildcard mixed with events", mutate: func(request *CreateWebhookEndpointRequest) { request.EnabledEvents = []string{"*", "invoice.paid"} }},
		{name: "missing idempotency key", mutate: func(request *CreateWebhookEndpointRequest) { request.IdempotencyKey = "" }},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			request := valid
			request.EnabledEvents = append([]string(nil), valid.EnabledEvents...)
			testCase.mutate(&request)
			if err := ValidateCreateWebhookEndpointRequest(request); !errors.Is(err, ErrInvalidRequest) {
				t.Fatalf("ValidateCreateWebhookEndpointRequest() error = %v, want ErrInvalidRequest", err)
			}
		})
	}

	for _, request := range []CreateWebhookEndpointRequest{
		{URL: "http://localhost:4242/webhook", EnabledEvents: []string{"invoice.paid"}, IdempotencyKey: "local-test"},
		{URL: "https://app.example.test/webhook", EnabledEvents: []string{"*"}, IdempotencyKey: "wildcard-test"},
	} {
		if err := ValidateCreateWebhookEndpointRequest(request); err != nil {
			t.Errorf("ValidateCreateWebhookEndpointRequest(%+v) error = %v", request, err)
		}
	}
}

func TestWebhookEndpointLoggingRedactsSigningSecret(t *testing.T) {
	endpoint := WebhookEndpoint{
		ID: "we_test_123", URL: "https://app.example.test/webhooks/payments",
		EnabledEvents: []string{"invoice.paid"}, SigningSecret: "whsec_sensitive_value",
	}
	for _, output := range []string{
		fmt.Sprintf("%v", endpoint), fmt.Sprintf("%+v", endpoint), fmt.Sprintf("%#v", endpoint),
	} {
		if strings.Contains(output, endpoint.SigningSecret) || !strings.Contains(output, "[REDACTED]") {
			t.Errorf("fmt output = %q, want redacted signing secret", output)
		}
	}

	var output bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&output, nil))
	logger.Info("registered webhook", "endpoint", endpoint)
	if strings.Contains(output.String(), endpoint.SigningSecret) || !strings.Contains(output.String(), "[REDACTED]") {
		t.Fatalf("slog output = %q, want redacted signing secret", output.String())
	}
}
