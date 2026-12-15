package payments

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/nexssp/kernel/xerr"
)

type testProvider struct{ name string }

func (p testProvider) Name() string { return p.name }

type nilTestProvider struct{}

func (p *nilTestProvider) Name() string {
	if p == nil {
		panic("nil receiver")
	}
	return "nil-test"
}

type testVerifier struct {
	name      string
	valid     bool
	configure bool
	event     *Event
}

func (v testVerifier) Name() string            { return v.name }
func (v testVerifier) SignatureHeader() string { return "X-Test-Signature" }
func (v testVerifier) VerifyWebhook(payload []byte, signature string) (Event, error) {
	if !v.configure {
		return Event{}, ErrNotConfigured
	}
	if !v.valid || signature != "signed" || string(payload) != `{"ok":true}` {
		return Event{}, ErrInvalidWebhook
	}
	if v.event != nil {
		return *v.event, nil
	}
	return Event{ID: "evt_1", Type: "payment.succeeded"}, nil
}

func TestValidateCheckoutRequestRequiresTrustedCompleteQuote(t *testing.T) {
	request := CheckoutRequest{
		Mode: CheckoutModePayment, SuccessURL: "https://shop.example/success",
		CancelURL: "https://shop.example/cancel", IdempotencyKey: "order-123-attempt-1",
		LineItems: []CheckoutLineItem{{Name: "Plan", Currency: "PLN", UnitAmountMinor: 1000, Quantity: 1}},
	}
	if err := ValidateCheckoutRequest(request); err != nil {
		t.Fatalf("valid request rejected: %v", err)
	}
	request.SuccessURL = "http://public.example/success"
	if err := ValidateCheckoutRequest(request); !errors.Is(err, ErrInvalidRequest) {
		t.Fatalf("remote insecure success URL error = %v, want ErrInvalidRequest", err)
	}
	request.SuccessURL = "https://shop.example/success"
	request.IdempotencyKey = ""
	if err := ValidateCheckoutRequest(request); !errors.Is(err, ErrInvalidRequest) {
		t.Fatalf("missing idempotency key error = %v, want ErrInvalidRequest", err)
	}
}

func TestPublicStructsUseGoFieldNamesInJSON(t *testing.T) {
	request, err := json.Marshal(CheckoutRequest{
		Mode: CheckoutModePayment, SuccessURL: "https://shop.example/success", CustomerID: "cus_1",
	})
	if err != nil {
		t.Fatal(err)
	}
	var requestFields map[string]json.RawMessage
	if err := json.Unmarshal(request, &requestFields); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"Mode", "SuccessURL", "CustomerID"} {
		if _, ok := requestFields[name]; !ok {
			t.Errorf("CheckoutRequest JSON is missing Go field %q: %s", name, request)
		}
	}
	for _, name := range []string{"mode", "success_url", "customer_id"} {
		if _, ok := requestFields[name]; ok {
			t.Errorf("CheckoutRequest JSON unexpectedly contains tagged field %q: %s", name, request)
		}
	}

	checkout, err := json.Marshal(CheckoutSession{ProviderAccountID: "merchant_1", CaptureIDs: []string{"capture_1"}})
	if err != nil {
		t.Fatal(err)
	}
	var checkoutFields map[string]json.RawMessage
	if err := json.Unmarshal(checkout, &checkoutFields); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"ProviderAccountID", "CaptureIDs"} {
		if _, ok := checkoutFields[name]; !ok {
			t.Errorf("CheckoutSession JSON is missing Go field %q: %s", name, checkout)
		}
	}

	event, err := json.Marshal(Event{ID: "evt_1", ProviderAccountID: "acct_1", RawData: []byte("sensitive")})
	if err != nil {
		t.Fatal(err)
	}
	var eventFields map[string]json.RawMessage
	if err := json.Unmarshal(event, &eventFields); err != nil {
		t.Fatal(err)
	}
	if _, ok := eventFields["ID"]; !ok {
		t.Errorf("Event JSON is missing Go field ID: %s", event)
	}
	if eventFields["ProviderAccountID"] == nil {
		t.Errorf("Event JSON is missing provider account ID: %s", event)
	}
	if _, ok := eventFields["RawData"]; ok {
		t.Errorf("Event JSON must omit RawData: %s", event)
	}

	if err := ValidateCheckoutRequest(CheckoutRequest{}); xerr.KindFrom(err) != xerr.KindValidation {
		t.Fatalf("validation kind = %q, want %q", xerr.KindFrom(err), xerr.KindValidation)
	}
}

func TestValidateCheckoutRequestChecksCurrencyCodeShape(t *testing.T) {
	request := CheckoutRequest{
		Mode: CheckoutModePayment, SuccessURL: "https://shop.example/success",
		CancelURL: "https://shop.example/cancel", IdempotencyKey: "order-123-attempt-1",
		LineItems: []CheckoutLineItem{{Name: "Plan", Currency: "PLN", UnitAmountMinor: 1000, Quantity: 1}},
	}
	if err := ValidateCheckoutRequest(request); err != nil {
		t.Fatalf("valid three-letter currency code rejected: %v", err)
	}
	for _, currency := range []string{"US", "US1", "PŁN"} {
		request.LineItems[0].Currency = currency
		if err := ValidateCheckoutRequest(request); !errors.Is(err, ErrInvalidRequest) {
			t.Errorf("currency %q error = %v, want ErrInvalidRequest", currency, err)
		}
	}
}

func TestRegistryRejectsDuplicatesAndListsNamesDeterministically(t *testing.T) {
	registry, err := NewRegistry(testProvider{name: "stripe"}, testProvider{name: "paypal"})
	if err != nil {
		t.Fatal(err)
	}
	if err := registry.Register(testProvider{name: "stripe"}); !errors.Is(err, ErrProviderRegistered) {
		t.Fatalf("duplicate registration error = %v", err)
	}
	if got := strings.Join(registry.Names(), ","); got != "paypal,stripe" {
		t.Fatalf("Names() = %q", got)
	}
	if _, err := registry.Get("missing"); !errors.Is(err, ErrProviderNotFound) {
		t.Fatalf("missing provider error = %v", err)
	}
}

func TestRegistryRejectsTypedNilProvider(t *testing.T) {
	var provider *nilTestProvider
	if err := (&Registry{}).Register(provider); err == nil {
		t.Fatal("Register accepted a typed-nil provider")
	}
	if _, err := NewRegistry(provider); err == nil {
		t.Fatal("NewRegistry accepted a typed-nil provider")
	}
}

func TestWebhookHandlerVerifiesBoundedRawPayloadAndAcknowledgesOnlyHandledEvents(t *testing.T) {
	var handled Event
	verifier := testVerifier{name: "fake", valid: true, configure: true}
	handler, err := NewWebhookHandler(verifier, func(_ context.Context, event Event) error {
		handled = event
		return nil
	}, WebhookHandlerConfig{MaxBodyBytes: 32})
	if err != nil {
		t.Fatal(err)
	}
	request := httptest.NewRequest(http.MethodPost, "/webhook", strings.NewReader(`{"ok":true}`))
	request.Header.Set("X-Test-Signature", "signed")
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusOK || handled.Provider != "fake" || handled.ID != "evt_1" {
		t.Fatalf("status=%d event=%+v body=%q", response.Code, handled, response.Body.String())
	}

	oversized := httptest.NewRequest(http.MethodPost, "/webhook", strings.NewReader(strings.Repeat("x", 33)))
	oversized.Header.Set("X-Test-Signature", "signed")
	response = httptest.NewRecorder()
	handler.ServeHTTP(response, oversized)
	if response.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversized status = %d, want 413", response.Code)
	}
}

func TestWebhookHandlerDoesNotAcknowledgeInvalidOrFailedEvents(t *testing.T) {
	verifier := testVerifier{name: "fake", valid: false, configure: true}
	handler, err := NewWebhookHandler(verifier, func(context.Context, Event) error { return nil }, WebhookHandlerConfig{})
	if err != nil {
		t.Fatal(err)
	}
	request := httptest.NewRequest(http.MethodPost, "/webhook", strings.NewReader(`{"ok":true}`))
	request.Header.Set("X-Test-Signature", "bad")
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusBadRequest {
		t.Fatalf("invalid signature status = %d, want 400", response.Code)
	}

	verifier.valid = true
	handler, err = NewWebhookHandler(verifier, func(context.Context, Event) error { return errors.New("db unavailable") }, WebhookHandlerConfig{})
	if err != nil {
		t.Fatal(err)
	}
	request = httptest.NewRequest(http.MethodPost, "/webhook", strings.NewReader(`{"ok":true}`))
	request.Header.Set("X-Test-Signature", "signed")
	response = httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusInternalServerError {
		t.Fatalf("failed reconciliation status = %d, want 500", response.Code)
	}
}

func TestWebhookHandlerClassifiesPermanentCallbackErrors(t *testing.T) {
	verifier := testVerifier{name: "fake", valid: true, configure: true}
	permanentErr := errors.New("quote does not match")
	handler, err := NewWebhookHandler(verifier, func(context.Context, Event) error {
		return permanentErr
	}, WebhookHandlerConfig{IsPermanentError: func(err error) bool {
		return errors.Is(err, permanentErr)
	}})
	if err != nil {
		t.Fatal(err)
	}
	request := httptest.NewRequest(http.MethodPost, "/webhook", strings.NewReader(`{"ok":true}`))
	request.Header.Set("X-Test-Signature", "signed")
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusBadRequest {
		t.Fatalf("custom permanent callback error status = %d, want 400", response.Code)
	}

	handler, err = NewWebhookHandler(verifier, func(context.Context, Event) error {
		return xerr.BadRequest("invalid event")
	}, WebhookHandlerConfig{})
	if err != nil {
		t.Fatal(err)
	}
	request = httptest.NewRequest(http.MethodPost, "/webhook", strings.NewReader(`{"ok":true}`))
	request.Header.Set("X-Test-Signature", "signed")
	response = httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusBadRequest {
		t.Fatalf("classified validation callback error status = %d, want 400", response.Code)
	}

	handler, err = NewWebhookHandler(verifier, func(context.Context, Event) error {
		return &ProviderError{
			Provider: ProviderStripe, Operation: "retrieve customer", StatusCode: http.StatusBadRequest,
			Retryable: true, Kind: xerr.KindBadRequest,
		}
	}, WebhookHandlerConfig{})
	if err != nil {
		t.Fatal(err)
	}
	request = httptest.NewRequest(http.MethodPost, "/webhook", strings.NewReader(`{"ok":true}`))
	request.Header.Set("X-Test-Signature", "signed")
	response = httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusInternalServerError {
		t.Fatalf("provider callback error status = %d, want 500 to preserve retries", response.Code)
	}
}

func TestWebhookHandlerRequiresStableEventIdentity(t *testing.T) {
	if _, err := NewWebhookHandler(testVerifier{valid: true, configure: true}, func(context.Context, Event) error {
		return nil
	}, WebhookHandlerConfig{}); err == nil {
		t.Fatal("NewWebhookHandler accepted a verifier without a provider name")
	}

	verifier := testVerifier{
		name: "fake", valid: true, configure: true,
		event: &Event{Type: "payment.succeeded"},
	}
	handled := false
	handler, err := NewWebhookHandler(verifier, func(context.Context, Event) error {
		handled = true
		return nil
	}, WebhookHandlerConfig{})
	if err != nil {
		t.Fatal(err)
	}
	request := httptest.NewRequest(http.MethodPost, "/webhook", strings.NewReader(`{"ok":true}`))
	request.Header.Set("X-Test-Signature", "signed")
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusBadRequest || handled {
		t.Fatalf("incomplete event status=%d handled=%v body=%q", response.Code, handled, response.Body.String())
	}

	verifier.event = &Event{Provider: "different-provider", ID: "evt_2"}
	handler, err = NewWebhookHandler(verifier, func(context.Context, Event) error {
		handled = true
		return nil
	}, WebhookHandlerConfig{})
	if err != nil {
		t.Fatal(err)
	}
	request = httptest.NewRequest(http.MethodPost, "/webhook", strings.NewReader(`{"ok":true}`))
	request.Header.Set("X-Test-Signature", "signed")
	response = httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusBadRequest || handled {
		t.Fatalf("provider mismatch status=%d handled=%v body=%q", response.Code, handled, response.Body.String())
	}
}

func TestProviderErrorRetryClassification(t *testing.T) {
	if !IsRetryable(&ProviderError{StatusCode: 503, Retryable: true}) {
		t.Fatal("expected provider error to be retryable")
	}
	if IsRetryable(errors.New("plain application error")) {
		t.Fatal("plain application error must not be retryable")
	}
}
