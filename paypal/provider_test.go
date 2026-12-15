package paypal

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"io"
	"math"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	payments "github.com/nexssp/payment"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (function roundTripFunc) RoundTrip(request *http.Request) (*http.Response, error) {
	return function(request)
}

func response(request *http.Request, status int, body string, headers http.Header) *http.Response {
	if headers == nil {
		headers = make(http.Header)
	}
	return &http.Response{
		StatusCode: status, Header: headers, Body: io.NopCloser(strings.NewReader(body)), Request: request,
	}
}

func providerWithCaptureResponse(t *testing.T, captureBody string) *Provider {
	t.Helper()
	client := &http.Client{Timeout: time.Second, Transport: roundTripFunc(func(request *http.Request) (*http.Response, error) {
		switch request.URL.Path {
		case "/v1/oauth2/token":
			return response(request, http.StatusOK, `{"access_token":"test-token","expires_in":3600}`, nil), nil
		case "/v2/checkout/orders/ORDER123/capture":
			return response(request, http.StatusCreated, captureBody, nil), nil
		default:
			return nil, errors.New("unexpected request")
		}
	})}
	provider, err := New(Config{ClientID: "client-id", ClientSecret: "client-secret", Sandbox: true, HTTPClient: client})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return provider
}

func providerWithCreateResponse(t *testing.T, createBody string) *Provider {
	t.Helper()
	client := &http.Client{Timeout: time.Second, Transport: roundTripFunc(func(request *http.Request) (*http.Response, error) {
		switch request.URL.Path {
		case "/v1/oauth2/token":
			return response(request, http.StatusOK, `{"access_token":"test-token","expires_in":3600}`, nil), nil
		case "/v2/checkout/orders":
			return response(request, http.StatusCreated, createBody, nil), nil
		default:
			return nil, errors.New("unexpected request")
		}
	})}
	provider, err := New(Config{ClientID: "client-id", ClientSecret: "client-secret", Sandbox: true, HTTPClient: client})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return provider
}

func TestCreateCheckoutAndCaptureApprovedOrder(t *testing.T) {
	tokenCalls := 0
	createCalls := 0
	captureCalls := 0
	client := &http.Client{Timeout: time.Second, Transport: roundTripFunc(func(request *http.Request) (*http.Response, error) {
		switch request.URL.Path {
		case "/v1/oauth2/token":
			tokenCalls++
			username, password, ok := request.BasicAuth()
			if !ok || username != "client-id" || password != "client-secret" {
				t.Fatalf("OAuth basic auth = %q, %q, %v", username, password, ok)
			}
			if request.Header.Get("Content-Type") != "application/x-www-form-urlencoded" {
				t.Fatalf("OAuth Content-Type = %q", request.Header.Get("Content-Type"))
			}
			body, err := io.ReadAll(request.Body)
			if err != nil || string(body) != "grant_type=client_credentials" {
				t.Fatalf("OAuth body = %q, error = %v", body, err)
			}
			return response(request, http.StatusOK, `{"access_token":"test-access-token","expires_in":3600}`, nil), nil
		case "/v2/checkout/orders":
			createCalls++
			if request.Header.Get("Authorization") != "Bearer test-access-token" || request.Header.Get("PayPal-Request-Id") != "checkout-attempt-1" {
				t.Fatalf("create headers = %#v", request.Header)
			}
			var payload createOrderRequest
			if err := json.NewDecoder(request.Body).Decode(&payload); err != nil {
				t.Fatalf("decode create request: %v", err)
			}
			if payload.Intent != "CAPTURE" || payload.PaymentSource.PayPal.ExperienceContext.ReturnURL != "https://app.example.test/return" || payload.PaymentSource.PayPal.ExperienceContext.CancelURL != "https://app.example.test/cancel" {
				t.Fatalf("create request intent/context = %#v", payload)
			}
			if len(payload.PurchaseUnits) != 1 || payload.PurchaseUnits[0].CustomID != "invoice_123" || payload.PurchaseUnits[0].Amount.Value != "24.68" || payload.PurchaseUnits[0].Amount.Breakdown.ItemTotal.Value != "24.68" {
				t.Fatalf("purchase unit = %#v", payload.PurchaseUnits)
			}
			if len(payload.PurchaseUnits[0].Items) != 1 || payload.PurchaseUnits[0].Items[0].UnitAmount.Value != "12.34" || payload.PurchaseUnits[0].Items[0].Quantity != "2" {
				t.Fatalf("purchase items = %#v", payload.PurchaseUnits[0].Items)
			}
			return response(request, http.StatusCreated, `{"id":"ORDER123","status":"PAYER_ACTION_REQUIRED","purchase_units":[{"custom_id":"invoice_123","payee":{"merchant_id":"QYR5Z8XDVJNXQ"}}],"links":[{"rel":"self","href":"https://api-m.sandbox.paypal.com/v2/checkout/orders/ORDER123"},{"rel":"payer-action","href":"https://www.sandbox.paypal.com/checkoutnow?token=ORDER123"}]}`, nil), nil
		case "/v2/checkout/orders/ORDER123/capture":
			captureCalls++
			if request.Header.Get("Authorization") != "Bearer test-access-token" || request.Header.Get("PayPal-Request-Id") != "capture-attempt-1" || request.Header.Get("Prefer") != "return=representation" {
				t.Fatalf("capture headers = %#v", request.Header)
			}
			body, err := io.ReadAll(request.Body)
			if err != nil || string(body) != "{}" {
				t.Fatalf("capture body = %q, error = %v", body, err)
			}
			return response(request, http.StatusCreated, `{"id":"ORDER123","status":"COMPLETED","purchase_units":[{"custom_id":"invoice_123","payee":{"merchant_id":"QYR5Z8XDVJNXQ"},"payments":{"captures":[{"id":"3C679366HH908993F","status":"COMPLETED","amount":{"currency_code":"PLN","value":"24.68"}}]}}]}`, nil), nil
		default:
			t.Fatalf("unexpected PayPal request: %s %s", request.Method, request.URL)
			return nil, errors.New("unexpected request")
		}
	})}
	provider, err := New(Config{ClientID: "client-id", ClientSecret: "client-secret", Sandbox: true, HTTPClient: client})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if provider.Name() != payments.ProviderPayPal {
		t.Fatalf("provider name = %q", provider.Name())
	}

	checkout, err := provider.CreateCheckoutSession(context.Background(), payments.CheckoutRequest{
		Mode: payments.CheckoutModePayment, SuccessURL: "https://app.example.test/return", CancelURL: "https://app.example.test/cancel",
		ClientReferenceID: "invoice_123", IdempotencyKey: "checkout-attempt-1",
		LineItems: []payments.CheckoutLineItem{{Name: "KSeF plan", Description: "Annual license", Currency: "PLN", UnitAmountMinor: 1234, Quantity: 2}},
	})
	if err != nil {
		t.Fatalf("CreateCheckoutSession: %v", err)
	}
	if checkout.ID != "ORDER123" || checkout.URL != "https://www.sandbox.paypal.com/checkoutnow?token=ORDER123" || checkout.Status != "requires_action" || checkout.PaymentStatus != "unpaid" || checkout.AmountTotalMinor != 2468 || checkout.Currency != "PLN" || checkout.ProviderAccountID != "QYR5Z8XDVJNXQ" {
		t.Fatalf("checkout = %+v", checkout)
	}

	captured, err := provider.CaptureCheckoutSession(context.Background(), checkout.ID, "capture-attempt-1")
	if err != nil {
		t.Fatalf("CaptureCheckoutSession: %v", err)
	}
	if captured.ID != checkout.ID || captured.Status != "complete" || captured.PaymentStatus != "paid" || captured.AmountTotalMinor != 2468 || captured.Currency != "PLN" || captured.ClientReferenceID != "invoice_123" || captured.ProviderAccountID != "QYR5Z8XDVJNXQ" || !slices.Equal(captured.CaptureIDs, []string{"3C679366HH908993F"}) {
		t.Fatalf("captured checkout = %+v", captured)
	}
	if tokenCalls != 1 || createCalls != 1 || captureCalls != 1 {
		t.Fatalf("calls: token=%d create=%d capture=%d", tokenCalls, createCalls, captureCalls)
	}
}

func TestCreateCheckoutRejectsUnexpectedPurchaseUnitCount(t *testing.T) {
	provider := providerWithCreateResponse(t, `{"id":"ORDER123","status":"PAYER_ACTION_REQUIRED","purchase_units":[{},{}],"links":[{"rel":"payer-action","href":"https://www.sandbox.paypal.com/checkoutnow?token=ORDER123"}]}`)
	_, err := provider.CreateCheckoutSession(context.Background(), payments.CheckoutRequest{
		Mode: payments.CheckoutModePayment, SuccessURL: "https://app.example.test/return", CancelURL: "https://app.example.test/cancel",
		IdempotencyKey: "checkout-attempt-1", LineItems: []payments.CheckoutLineItem{{Name: "Plan", Currency: "PLN", UnitAmountMinor: 100, Quantity: 1}},
	})
	if err == nil {
		t.Fatal("CreateCheckoutSession accepted multiple purchase units")
	}
}

func TestProviderErrorDoesNotMarkContextCancellationRetryable(t *testing.T) {
	provider, err := New(Config{ClientID: "client-id", ClientSecret: "client-secret", Live: true})
	if err != nil {
		t.Fatal(err)
	}

	if got := provider.providerError("create order", 0, "", context.Canceled); got.(*payments.ProviderError).Retryable {
		t.Fatal("context cancellation was marked retryable")
	}
	if got := provider.providerError("create order", 0, "", errors.New("connection reset")); !got.(*payments.ProviderError).Retryable {
		t.Fatal("transport failure was not marked retryable")
	}
}

func TestPayPalEnvironmentMustBeExplicit(t *testing.T) {
	for _, testCase := range []struct {
		name    string
		sandbox bool
		live    bool
	}{
		{name: "unset"},
		{name: "both", sandbox: true, live: true},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			_, err := New(Config{ClientID: "client-id", ClientSecret: "client-secret", Sandbox: testCase.sandbox, Live: testCase.live})
			if !errors.Is(err, payments.ErrInvalidRequest) {
				t.Fatalf("New() error = %v, want ErrInvalidRequest", err)
			}
		})
	}
	provider, err := New(Config{ClientID: "client-id", ClientSecret: "client-secret", Live: true})
	if err != nil {
		t.Fatalf("New(live): %v", err)
	}
	if provider.apiURL != liveAPIURL {
		t.Fatalf("live API URL = %q, want %q", provider.apiURL, liveAPIURL)
	}
}

func TestConfiguredHTTPClientRequiresBoundedTimeoutAndVerifiedTLS(t *testing.T) {
	for _, testCase := range []struct {
		name   string
		client *http.Client
	}{
		{name: "no timeout", client: &http.Client{}},
		{name: "timeout over limit", client: &http.Client{Timeout: maxHTTPClientTimeout + time.Second}},
		{name: "insecure standard transport", client: &http.Client{Timeout: time.Second, Transport: &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true}}}},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			if _, err := configuredHTTPClient(testCase.client); !errors.Is(err, payments.ErrInvalidRequest) {
				t.Fatalf("configuredHTTPClient() error = %v, want ErrInvalidRequest", err)
			}
		})
	}

	defaultClient, err := configuredHTTPClient(nil)
	if err != nil {
		t.Fatalf("configuredHTTPClient(nil): %v", err)
	}
	if defaultClient.Timeout != defaultHTTPClientTime {
		t.Fatalf("default timeout = %s, want %s", defaultClient.Timeout, defaultHTTPClientTime)
	}
}

func TestInjectedClientDoesNotFollowRedirects(t *testing.T) {
	calls := 0
	client := &http.Client{Timeout: time.Second, Transport: roundTripFunc(func(request *http.Request) (*http.Response, error) {
		calls++
		headers := make(http.Header)
		headers.Set("Location", "https://attacker.example/collect")
		return response(request, http.StatusFound, "redirect", headers), nil
	})}
	provider, err := New(Config{ClientID: "client-id", ClientSecret: "client-secret", Sandbox: true, HTTPClient: client})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if _, err := provider.oauthToken(context.Background()); err == nil {
		t.Fatal("oauthToken() accepted a redirect response")
	}
	if calls != 1 {
		t.Fatalf("round trips = %d, want one request with no redirect", calls)
	}
}

func TestApprovalLinkRequiresPayPalHostEnvironmentAndOrderToken(t *testing.T) {
	for _, testCase := range []struct {
		name         string
		relation     string
		href         string
		expectedHost string
		want         bool
	}{
		{name: "sandbox payer action", relation: "payer-action", href: "https://www.sandbox.paypal.com/checkoutnow?token=ORDER123", expectedHost: "www.sandbox.paypal.com", want: true},
		{name: "host case normalization", relation: "payer-action", href: "https://WWW.SANDBOX.PAYPAL.COM/checkoutnow?token=ORDER123", expectedHost: "www.sandbox.paypal.com", want: true},
		{name: "live approval relation", relation: "approve", href: "https://www.paypal.com/checkoutnow?token=ORDER123", expectedHost: "www.paypal.com", want: true},
		{name: "untrusted host", relation: "payer-action", href: "https://attacker.example/checkoutnow?token=ORDER123", expectedHost: "www.sandbox.paypal.com"},
		{name: "wrong environment", relation: "payer-action", href: "https://www.paypal.com/checkoutnow?token=ORDER123", expectedHost: "www.sandbox.paypal.com"},
		{name: "user information", relation: "payer-action", href: "https://www.sandbox.paypal.com@attacker.example/checkoutnow?token=ORDER123", expectedHost: "www.sandbox.paypal.com"},
		{name: "unexpected port", relation: "payer-action", href: "https://www.sandbox.paypal.com:444/checkoutnow?token=ORDER123", expectedHost: "www.sandbox.paypal.com"},
		{name: "wrong order token", relation: "payer-action", href: "https://www.sandbox.paypal.com/checkoutnow?token=OTHER", expectedHost: "www.sandbox.paypal.com"},
		{name: "duplicate order token", relation: "payer-action", href: "https://www.sandbox.paypal.com/checkoutnow?token=ORDER123&token=ORDER123", expectedHost: "www.sandbox.paypal.com"},
		{name: "wrong path", relation: "payer-action", href: "https://www.sandbox.paypal.com/redirect?token=ORDER123", expectedHost: "www.sandbox.paypal.com"},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			got := linkFor([]paypalLink{{Rel: testCase.relation, Href: testCase.href}}, testCase.relation, "ORDER123", testCase.expectedHost)
			if (got != "") != testCase.want {
				t.Fatalf("linkFor() = %q, want valid=%v", got, testCase.want)
			}
		})
	}
}

func TestCreateCheckoutRejectsUnsupportedFieldsAndAmounts(t *testing.T) {
	base := payments.CheckoutRequest{
		Mode: payments.CheckoutModePayment, SuccessURL: "https://app.example.test/return", CancelURL: "https://app.example.test/cancel",
		IdempotencyKey: "attempt-1", LineItems: []payments.CheckoutLineItem{{Name: "Plan", Currency: "PLN", UnitAmountMinor: 100, Quantity: 1}},
	}
	for _, testCase := range []struct {
		name    string
		request payments.CheckoutRequest
		wantErr error
	}{
		{name: "subscription mode", request: withMode(base, payments.CheckoutModeSubscription), wantErr: payments.ErrUnsupported},
		{name: "price ID without inline quote", request: withPriceID(base), wantErr: payments.ErrUnsupported},
		{name: "unsupported currency", request: withCurrency(base, "BHD"), wantErr: payments.ErrInvalidRequest},
		{name: "overflow", request: withItem(base, math.MaxInt64, 2), wantErr: payments.ErrInvalidRequest},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			if _, _, _, err := orderPayload(testCase.request); !errors.Is(err, testCase.wantErr) {
				t.Fatalf("orderPayload error = %v, want %v", err, testCase.wantErr)
			}
		})
	}
}

func TestCaptureRejectsInvalidOrderAndIdempotencyIDs(t *testing.T) {
	provider, err := New(Config{ClientID: "client-id", ClientSecret: "client-secret", Sandbox: true, HTTPClient: &http.Client{Timeout: time.Second, Transport: roundTripFunc(func(request *http.Request) (*http.Response, error) {
		t.Fatalf("unexpected request: %s %s", request.Method, request.URL)
		return nil, errors.New("unexpected request")
	})}})
	if err != nil {
		t.Fatal(err)
	}
	for _, testCase := range []struct {
		orderID       string
		idempotencyID string
	}{
		{orderID: "lowercase", idempotencyID: "attempt-1"},
		{orderID: "ORDER123", idempotencyID: "bad\nkey"},
	} {
		if _, err := provider.CaptureCheckoutSession(context.Background(), testCase.orderID, testCase.idempotencyID); !errors.Is(err, payments.ErrInvalidRequest) {
			t.Errorf("CaptureCheckoutSession(%q, %q) error = %v, want ErrInvalidRequest", testCase.orderID, testCase.idempotencyID, err)
		}
	}
}

func TestCaptureRejectsCompletedOrdersWithoutValidCaptureEvidence(t *testing.T) {
	for _, testCase := range []struct {
		name string
		body string
	}{
		{name: "no purchase units", body: `{"id":"ORDER123","status":"COMPLETED"}`},
		{name: "pending capture only", body: `{"id":"ORDER123","status":"COMPLETED","purchase_units":[{"payments":{"captures":[{"id":"CAPTURE123","status":"PENDING","amount":{"currency_code":"PLN","value":"1.00"}}]}}]}`},
		{name: "zero completed amount", body: `{"id":"ORDER123","status":"COMPLETED","purchase_units":[{"payments":{"captures":[{"id":"CAPTURE123","status":"COMPLETED","amount":{"currency_code":"PLN","value":"0.00"}}]}}]}`},
		{name: "mixed capture currencies", body: `{"id":"ORDER123","status":"COMPLETED","purchase_units":[{"payments":{"captures":[{"id":"CAPTURE123","status":"COMPLETED","amount":{"currency_code":"PLN","value":"1.00"}},{"id":"CAPTURE456","status":"COMPLETED","amount":{"currency_code":"USD","value":"1.00"}}]}}]}`},
		{name: "different returned order ID", body: `{"id":"OTHER123","status":"COMPLETED","purchase_units":[{"payments":{"captures":[{"id":"CAPTURE123","status":"COMPLETED","amount":{"currency_code":"PLN","value":"1.00"}}]}}]}`},
		{name: "completed capture missing ID", body: `{"id":"ORDER123","status":"COMPLETED","purchase_units":[{"payments":{"captures":[{"status":"COMPLETED","amount":{"currency_code":"PLN","value":"1.00"}}]}}]}`},
		{name: "duplicate capture ID", body: `{"id":"ORDER123","status":"COMPLETED","purchase_units":[{"payments":{"captures":[{"id":"CAPTURE123","status":"COMPLETED","amount":{"currency_code":"PLN","value":"1.00"}},{"id":"CAPTURE123","status":"COMPLETED","amount":{"currency_code":"PLN","value":"1.00"}}]}}]}`},
		{name: "multiple units with same custom ID", body: `{"id":"ORDER123","status":"COMPLETED","purchase_units":[{"custom_id":"invoice_123","payments":{"captures":[{"id":"CAPTURE123","status":"COMPLETED","amount":{"currency_code":"PLN","value":"1.00"}}]}},{"custom_id":"invoice_123","payments":{"captures":[{"id":"CAPTURE456","status":"COMPLETED","amount":{"currency_code":"PLN","value":"1.00"}}]}}]}`},
		{name: "multiple units with conflicting custom IDs", body: `{"id":"ORDER123","status":"COMPLETED","purchase_units":[{"custom_id":"invoice_123","payments":{"captures":[{"id":"CAPTURE123","status":"COMPLETED","amount":{"currency_code":"PLN","value":"1.00"}}]}},{"custom_id":"invoice_456","payments":{"captures":[{"id":"CAPTURE456","status":"COMPLETED","amount":{"currency_code":"PLN","value":"1.00"}}]}}]}`},
		{name: "multiple units with missing custom ID", body: `{"id":"ORDER123","status":"COMPLETED","purchase_units":[{"custom_id":"invoice_123","payments":{"captures":[{"id":"CAPTURE123","status":"COMPLETED","amount":{"currency_code":"PLN","value":"1.00"}}]},{}]}`},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			provider := providerWithCaptureResponse(t, testCase.body)
			if _, err := provider.CaptureCheckoutSession(context.Background(), "ORDER123", "capture-attempt-1"); err == nil {
				t.Fatal("CaptureCheckoutSession accepted an incomplete or inconsistent response")
			}
		})
	}
}

func TestCapturePreservesMissingCustomIDAsMissing(t *testing.T) {
	provider := providerWithCaptureResponse(t, `{"id":"ORDER123","status":"COMPLETED","purchase_units":[{"payments":{"captures":[{"id":"CAPTURE123","status":"COMPLETED","amount":{"currency_code":"PLN","value":"1.00"}}]}}]}`)
	captured, err := provider.CaptureCheckoutSession(context.Background(), "ORDER123", "capture-attempt-1")
	if err != nil {
		t.Fatalf("CaptureCheckoutSession: %v", err)
	}
	if captured.ClientReferenceID != "" {
		t.Fatalf("missing PayPal custom_id was mapped as %q", captured.ClientReferenceID)
	}
}

func TestCaptureIncludesIDsForEveryReturnedCaptureStatus(t *testing.T) {
	provider := providerWithCaptureResponse(t, `{"id":"ORDER123","status":"COMPLETED","purchase_units":[{"custom_id":"invoice_123","payments":{"captures":[{"id":"CAPTURE123","status":"COMPLETED","amount":{"currency_code":"PLN","value":"1.00"}},{"id":"CAPTURE456","status":"DECLINED"}]}}]}`)
	captured, err := provider.CaptureCheckoutSession(context.Background(), "ORDER123", "capture-attempt-1")
	if err != nil {
		t.Fatalf("CaptureCheckoutSession: %v", err)
	}
	if !slices.Equal(captured.CaptureIDs, []string{"CAPTURE123", "CAPTURE456"}) {
		t.Fatalf("CaptureIDs = %#v", captured.CaptureIDs)
	}
	if captured.AmountTotalMinor != 100 || captured.Currency != "PLN" {
		t.Fatalf("non-final capture changed amount: %+v", captured)
	}
}

func TestCaptureRejectsCompletedCaptureForNonCompletedOrder(t *testing.T) {
	provider := providerWithCaptureResponse(t, `{"id":"ORDER123","status":"APPROVED","purchase_units":[{"payments":{"captures":[{"id":"CAPTURE123","status":"COMPLETED","amount":{"currency_code":"PLN","value":"24.68"}}]}}]}`)
	if _, err := provider.CaptureCheckoutSession(context.Background(), "ORDER123", "capture-attempt-1"); err == nil {
		t.Fatal("CaptureCheckoutSession accepted a completed capture for a non-completed order")
	}
}

func TestProviderErrorOmitsPayPalResponseText(t *testing.T) {
	client := &http.Client{Timeout: time.Second, Transport: roundTripFunc(func(request *http.Request) (*http.Response, error) {
		if request.URL.Path == "/v1/oauth2/token" {
			return response(request, http.StatusOK, `{"access_token":"test-token","expires_in":3600}`, nil), nil
		}
		headers := make(http.Header)
		headers.Set("Paypal-Debug-Id", "DEBUG123")
		return response(request, http.StatusInternalServerError, `{"name":"INTERNAL_SERVER_ERROR","message":"private provider details"}`, headers), nil
	})}
	provider, err := New(Config{ClientID: "client-id", ClientSecret: "client-secret", Sandbox: true, HTTPClient: client})
	if err != nil {
		t.Fatal(err)
	}
	_, err = provider.CreateCheckoutSession(context.Background(), payments.CheckoutRequest{
		Mode: payments.CheckoutModePayment, SuccessURL: "https://app.example.test/return", CancelURL: "https://app.example.test/cancel",
		IdempotencyKey: "attempt-1", LineItems: []payments.CheckoutLineItem{{Name: "Plan", Currency: "PLN", UnitAmountMinor: 100, Quantity: 1}},
	})
	var providerError *payments.ProviderError
	if !errors.As(err, &providerError) || providerError.StatusCode != http.StatusInternalServerError || providerError.RequestID != "DEBUG123" || !providerError.Retryable {
		t.Fatalf("provider error = %#v, error = %v", providerError, err)
	}
	if strings.Contains(err.Error(), "private provider details") {
		t.Fatalf("error leaked provider response: %v", err)
	}
}

func TestCurrencyAmountConversions(t *testing.T) {
	for _, testCase := range []struct {
		currency string
		minor    int64
		value    string
	}{
		{currency: "PLN", minor: 1234, value: "12.34"},
		{currency: "JPY", minor: 12, value: "12"},
	} {
		formatted, err := formatAmount(testCase.minor, testCase.currency)
		if err != nil || formatted != testCase.value {
			t.Fatalf("formatAmount(%d, %q) = %q, %v", testCase.minor, testCase.currency, formatted, err)
		}
		parsed, err := parseAmount(testCase.value, testCase.currency)
		if err != nil || parsed != testCase.minor {
			t.Fatalf("parseAmount(%q, %q) = %d, %v", testCase.value, testCase.currency, parsed, err)
		}
	}
	if _, err := parseAmount("12.34", "JPY"); err == nil {
		t.Fatal("accepted a fractional zero-decimal currency")
	}
}

func withMode(request payments.CheckoutRequest, mode payments.CheckoutMode) payments.CheckoutRequest {
	request.Mode = mode
	request.LineItems = slices.Clone(request.LineItems)
	if mode == payments.CheckoutModeSubscription {
		request.LineItems[0].RecurringInterval = payments.IntervalMonth
	}
	return request
}

func withPriceID(request payments.CheckoutRequest) payments.CheckoutRequest {
	request.LineItems = slices.Clone(request.LineItems)
	request.LineItems[0] = payments.CheckoutLineItem{PriceID: "price_1", Quantity: 1}
	return request
}

func withCurrency(request payments.CheckoutRequest, currency string) payments.CheckoutRequest {
	request.LineItems = slices.Clone(request.LineItems)
	request.LineItems[0].Currency = currency
	return request
}

func withItem(request payments.CheckoutRequest, amount, quantity int64) payments.CheckoutRequest {
	request.LineItems = slices.Clone(request.LineItems)
	request.LineItems[0].UnitAmountMinor = amount
	request.LineItems[0].Quantity = quantity
	return request
}
