package paypal

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/nexssp/kernel/xerr"
	payments "github.com/nexssp/payment"
)

func TestCreateWebhookEndpointUsesOAuthAndReturnsPayPalWebhookID(t *testing.T) {
	tokenCalls := 0
	createCalls := 0
	client := &http.Client{Timeout: time.Second, Transport: roundTripFunc(func(request *http.Request) (*http.Response, error) {
		switch request.URL.Path {
		case "/v1/oauth2/token":
			tokenCalls++
			username, password, ok := request.BasicAuth()
			if !ok || username != "client-id" || password != "client-secret" {
				t.Fatalf("OAuth basic auth = %q, %q, %v", username, password, ok)
			}
			body, err := io.ReadAll(request.Body)
			form, parseErr := url.ParseQuery(string(body))
			if err != nil || parseErr != nil || form.Get("grant_type") != "client_credentials" || form.Get("scope") != paypalWebhookScope {
				t.Fatalf("OAuth body = %q, error = %v", body, err)
			}
			return response(request, http.StatusOK, `{"access_token":"test-access-token","expires_in":3600}`, nil), nil
		case "/v1/notifications/webhooks":
			createCalls++
			if request.Method != http.MethodPost || request.Header.Get("Authorization") != "Bearer test-access-token" ||
				request.Header.Get("PayPal-Request-Id") != "paypal-webhook-setup-v1" {
				t.Fatalf("webhook request = %s %s headers=%v", request.Method, request.URL, request.Header)
			}
			var payload struct {
				URL        string `json:"url"`
				EventTypes []struct {
					Name string `json:"name"`
				} `json:"event_types"`
			}
			if err := json.NewDecoder(request.Body).Decode(&payload); err != nil {
				t.Fatalf("decode webhook request: %v", err)
			}
			if payload.URL != "https://app.example.test/webhooks/paypal" || len(payload.EventTypes) != 2 ||
				payload.EventTypes[0].Name != "PAYMENT.CAPTURE.COMPLETED" || payload.EventTypes[1].Name != "PAYMENT.CAPTURE.DENIED" {
				t.Fatalf("webhook request payload = %+v", payload)
			}
			return response(request, http.StatusCreated, `{"id":"WH-12345","url":"https://app.example.test/webhooks/paypal","event_types":[{"name":"PAYMENT.CAPTURE.COMPLETED"},{"name":"PAYMENT.CAPTURE.DENIED"}]}`, nil), nil
		default:
			t.Fatalf("unexpected PayPal request: %s %s", request.Method, request.URL)
			return nil, errors.New("unexpected request")
		}
	})}
	provider, err := New(Config{ClientID: "client-id", ClientSecret: "client-secret", Sandbox: true, HTTPClient: client})
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	endpoint, err := provider.CreateWebhookEndpoint(t.Context(), payments.CreateWebhookEndpointRequest{
		URL: "https://app.example.test/webhooks/paypal",
		EnabledEvents: []string{
			"PAYMENT.CAPTURE.COMPLETED", "PAYMENT.CAPTURE.DENIED",
		},
		IdempotencyKey: "paypal-webhook-setup-v1",
	})
	if err != nil {
		t.Fatalf("CreateWebhookEndpoint: %v", err)
	}
	if tokenCalls != 1 || createCalls != 1 {
		t.Fatalf("token calls=%d webhook calls=%d, want one each", tokenCalls, createCalls)
	}
	if endpoint.ID != "WH-12345" || endpoint.URL != "https://app.example.test/webhooks/paypal" || endpoint.SigningSecret != "" {
		t.Fatalf("created endpoint = %+v, want PayPal ID and no Stripe signing secret", endpoint)
	}
	if len(endpoint.EnabledEvents) != 2 || endpoint.EnabledEvents[0] != "PAYMENT.CAPTURE.COMPLETED" || endpoint.EnabledEvents[1] != "PAYMENT.CAPTURE.DENIED" {
		t.Fatalf("enabled events = %v", endpoint.EnabledEvents)
	}
}

func TestCreateWebhookEndpointRequiresPayPalSizedRequestID(t *testing.T) {
	requests := 0
	client := &http.Client{Timeout: time.Second, Transport: roundTripFunc(func(request *http.Request) (*http.Response, error) {
		requests++
		return nil, errors.New("request should not be made")
	})}
	provider, err := New(Config{ClientID: "client-id", ClientSecret: "client-secret", Sandbox: true, HTTPClient: client})
	if err != nil {
		t.Fatal(err)
	}
	_, err = provider.CreateWebhookEndpoint(t.Context(), payments.CreateWebhookEndpointRequest{
		URL: "https://app.example.test/webhooks/paypal", EnabledEvents: []string{"PAYMENT.CAPTURE.COMPLETED"},
		IdempotencyKey: "this-idempotency-key-is-longer-than-thirty-eight-characters",
	})
	if !errors.Is(err, payments.ErrInvalidRequest) || requests != 0 {
		t.Fatalf("CreateWebhookEndpoint error=%v requests=%d; want local validation and no request", err, requests)
	}
}

func TestCreateWebhookEndpointRejectsWildcardEvents(t *testing.T) {
	requests := 0
	client := &http.Client{Timeout: time.Second, Transport: roundTripFunc(func(request *http.Request) (*http.Response, error) {
		requests++
		return nil, errors.New("request should not be made")
	})}
	provider, err := New(Config{ClientID: "client-id", ClientSecret: "client-secret", Sandbox: true, HTTPClient: client})
	if err != nil {
		t.Fatal(err)
	}
	_, err = provider.CreateWebhookEndpoint(t.Context(), payments.CreateWebhookEndpointRequest{
		URL: "https://app.example.test/webhooks/paypal", EnabledEvents: []string{"*"}, IdempotencyKey: "paypal-webhook-setup-v1",
	})
	if !errors.Is(err, payments.ErrInvalidRequest) || requests != 0 {
		t.Fatalf("CreateWebhookEndpoint error=%v requests=%d; want local validation and no request", err, requests)
	}
}

func TestCreateWebhookEndpointRejectsNilContextAndInvalidRequestsBeforeHTTP(t *testing.T) {
	var requests int
	provider := webhookEndpointTestProvider(t, http.StatusCreated, `{"id":"WH-12345","url":"https://app.example.test/webhooks/paypal"}`, &requests)
	valid := payments.CreateWebhookEndpointRequest{
		URL: "https://app.example.test/webhooks/paypal", EnabledEvents: []string{"PAYMENT.CAPTURE.COMPLETED"},
		IdempotencyKey: "paypal-webhook-setup-v1",
	}
	var nilContext context.Context
	if _, err := provider.CreateWebhookEndpoint(nilContext, valid); err == nil {
		t.Fatal("CreateWebhookEndpoint accepted a nil context")
	}
	for _, testCase := range []struct {
		name   string
		mutate func(*payments.CreateWebhookEndpointRequest)
	}{
		{name: "invalid URL", mutate: func(request *payments.CreateWebhookEndpointRequest) { request.URL = "http://example.test/webhook" }},
		{name: "empty enabled events", mutate: func(request *payments.CreateWebhookEndpointRequest) { request.EnabledEvents = nil }},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			request := valid
			request.EnabledEvents = append([]string(nil), valid.EnabledEvents...)
			testCase.mutate(&request)
			if _, err := provider.CreateWebhookEndpoint(t.Context(), request); !errors.Is(err, payments.ErrInvalidRequest) {
				t.Fatalf("CreateWebhookEndpoint error = %v, want ErrInvalidRequest", err)
			}
		})
	}
	if requests != 0 {
		t.Fatalf("HTTP requests = %d, want none for nil context or invalid input", requests)
	}
}

func TestCreateWebhookEndpointWrapsAndSanitizesProviderErrors(t *testing.T) {
	for _, testCase := range []struct {
		name      string
		status    int
		kind      xerr.Kind
		retryable bool
	}{
		{name: "client error", status: http.StatusBadRequest, kind: xerr.KindBadRequest},
		{name: "server error", status: http.StatusServiceUnavailable, kind: xerr.KindUnavailable, retryable: true},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			var requests int
			provider := webhookEndpointTestProvider(t, testCase.status, `{"name":"API_FAILURE","message":"private provider response details"}`, &requests)
			_, err := provider.CreateWebhookEndpoint(t.Context(), payments.CreateWebhookEndpointRequest{
				URL: "https://app.example.test/webhooks/paypal", EnabledEvents: []string{"PAYMENT.CAPTURE.COMPLETED"},
				IdempotencyKey: "paypal-webhook-setup-v1",
			})
			var providerErr *payments.ProviderError
			if !errors.As(err, &providerErr) || providerErr.StatusCode != testCase.status || providerErr.Kind != testCase.kind || providerErr.Retryable != testCase.retryable {
				t.Fatalf("CreateWebhookEndpoint error = %#v (%v), want status=%d kind=%q retryable=%v", providerErr, err, testCase.status, testCase.kind, testCase.retryable)
			}
			if strings.Contains(err.Error(), "private provider response details") {
				t.Fatalf("provider error exposed raw response body: %v", err)
			}
			if requests != 2 {
				t.Fatalf("HTTP requests = %d, want token and endpoint requests", requests)
			}
		})
	}
}

func TestCreateWebhookEndpointRejectsIncompleteResponses(t *testing.T) {
	for _, testCase := range []struct {
		name string
		body string
	}{
		{name: "missing ID", body: `{"url":"https://app.example.test/webhooks/paypal"}`},
		{name: "missing URL", body: `{"id":"WH-12345"}`},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			provider := webhookEndpointTestProvider(t, http.StatusCreated, testCase.body, nil)
			if endpoint, err := provider.CreateWebhookEndpoint(t.Context(), payments.CreateWebhookEndpointRequest{
				URL: "https://app.example.test/webhooks/paypal", EnabledEvents: []string{"PAYMENT.CAPTURE.COMPLETED"},
				IdempotencyKey: "paypal-webhook-setup-v1",
			}); err == nil || endpoint.ID != "" || endpoint.SigningSecret != "" {
				t.Fatalf("CreateWebhookEndpoint = %+v, %v; want incomplete-response error", endpoint, err)
			}
		})
	}
}

func TestScopedOAuthRequestDoesNotBlockUnscopedTokenRequest(t *testing.T) {
	scopedStarted := make(chan struct{})
	releaseScoped := make(chan struct{})
	released := false
	defer func() {
		if !released {
			close(releaseScoped)
		}
	}()
	client := &http.Client{Timeout: time.Second, Transport: roundTripFunc(func(request *http.Request) (*http.Response, error) {
		body, err := io.ReadAll(request.Body)
		if err != nil {
			return nil, err
		}
		form, err := url.ParseQuery(string(body))
		if err != nil {
			return nil, err
		}
		if form.Get("scope") != "" {
			close(scopedStarted)
			<-releaseScoped
		}
		return response(request, http.StatusOK, `{"access_token":"test-token","expires_in":3600}`, nil), nil
	})}
	provider, err := New(Config{ClientID: "client-id", ClientSecret: "client-secret", Sandbox: true, HTTPClient: client})
	if err != nil {
		t.Fatal(err)
	}
	scopedDone := make(chan error, 1)
	go func() {
		_, err := provider.oauthTokenWithScope(context.Background(), paypalWebhookScope)
		scopedDone <- err
	}()
	select {
	case <-scopedStarted:
	case <-time.After(time.Second):
		t.Fatal("scoped OAuth request did not start")
	}
	unscopedDone := make(chan error, 1)
	go func() {
		_, err := provider.oauthToken(context.Background())
		unscopedDone <- err
	}()
	select {
	case err := <-unscopedDone:
		if err != nil {
			t.Fatalf("unscoped oauthToken: %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("scoped OAuth request blocked the unscoped token request")
	}
	close(releaseScoped)
	released = true
	if err := <-scopedDone; err != nil {
		t.Fatalf("scoped oauthTokenWithScope: %v", err)
	}
}

func webhookEndpointTestProvider(t *testing.T, status int, body string, requests *int) *Provider {
	t.Helper()
	client := &http.Client{Timeout: time.Second, Transport: roundTripFunc(func(request *http.Request) (*http.Response, error) {
		if requests != nil {
			*requests++
		}
		if request.URL.Path == "/v1/oauth2/token" {
			return response(request, http.StatusOK, `{"access_token":"test-token","expires_in":3600}`, nil), nil
		}
		if request.URL.Path == "/v1/notifications/webhooks" {
			return response(request, status, body, nil), nil
		}
		return nil, errors.New("unexpected request")
	})}
	provider, err := New(Config{ClientID: "client-id", ClientSecret: "client-secret", Sandbox: true, HTTPClient: client})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return provider
}
