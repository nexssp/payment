package stripe

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/nexssp/kernel/xerr"
	payments "github.com/nexssp/payment"
	stripego "github.com/stripe/stripe-go/v81"
)

func TestListPaymentIntentsReturnsOnePageOfSafeNormalizedSummaries(t *testing.T) {
	requests := 0
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		requests++
		if request.Method != http.MethodGet || request.URL.Path != "/v1/payment_intents" {
			t.Errorf("request = %s %s, want GET /v1/payment_intents", request.Method, request.URL.Path)
		}
		if request.URL.Query().Get("limit") != "2" || request.URL.Query().Get("starting_after") != "pi_before" {
			t.Errorf("pagination query = %s", request.URL.RawQuery)
		}
		writer.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(writer).Encode(map[string]any{
			"object": "list", "has_more": true,
			"data": []any{
				map[string]any{
					"id": "pi_1", "object": "payment_intent", "customer": "cus_1", "invoice": "in_1",
					"amount": 1200, "amount_received": 1200, "currency": "pln", "status": "succeeded",
					"payment_method_types": []string{"card"}, "description": "annual plan", "created": 1_700_000_000,
					"metadata": map[string]string{"tenant_id": "tenant_1"}, "client_secret": "pi_1_secret_private",
				},
				map[string]any{
					"id": "pi_2", "object": "payment_intent", "customer": map[string]string{"id": "cus_2"},
					"amount": 2500, "amount_received": 0, "currency": "pln", "status": "requires_payment_method",
					"payment_method_types": []string{"card", "blik"},
				},
			},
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
	result, err := provider.ListPaymentIntents(t.Context(), payments.ListPaymentIntentsRequest{Limit: 2, StartingAfter: "pi_before"})
	if err != nil {
		t.Fatalf("ListPaymentIntents: %v", err)
	}
	if requests != 1 {
		t.Fatalf("Stripe requests = %d, want one page", requests)
	}
	if len(result.Data) != 2 || !result.HasMore || result.NextCursor != "pi_2" {
		t.Fatalf("pagination result = %+v", result)
	}
	if !result.Data[1].CreatedAt.IsZero() {
		t.Fatalf("missing Created timestamp = %v, want zero time", result.Data[1].CreatedAt)
	}
	first := result.Data[0]
	if first.ID != "pi_1" || first.CustomerID != "cus_1" || first.InvoiceID != "in_1" ||
		first.AmountMinor != 1200 || first.AmountReceivedMinor != 1200 || first.Currency != "pln" ||
		first.Status != "succeeded" || first.Description != "annual plan" || first.Metadata["tenant_id"] != "tenant_1" ||
		len(first.PaymentMethodTypes) != 1 || first.PaymentMethodTypes[0] != "card" ||
		!first.CreatedAt.Equal(time.Unix(1_700_000_000, 0).UTC()) {
		t.Fatalf("normalized PaymentIntent = %+v", first)
	}
	encoded, err := json.Marshal(result)
	if err != nil {
		t.Fatal(err)
	}
	if string(encoded) == "" || strings.Contains(string(encoded), "client_secret") || strings.Contains(string(encoded), "pi_1_secret_private") {
		t.Fatalf("normalized result should not expose client secrets: %s", encoded)
	}
	if _, err := provider.ListPaymentIntents(t.Context(), payments.ListPaymentIntentsRequest{Limit: 101}); xerr.KindFrom(err) != xerr.KindValidation {
		t.Fatalf("invalid limit error = %v, want validation error", err)
	}
}

func TestListPaymentIntentsRejectsMissingIDOnPaginatedPage(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
		writer.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(writer).Encode(map[string]any{
			"object": "list", "has_more": true,
			"data": []any{map[string]any{"object": "payment_intent", "amount": 100}},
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
	result, err := provider.ListPaymentIntents(t.Context(), payments.ListPaymentIntentsRequest{Limit: 1})
	if err == nil || len(result.Data) != 0 {
		t.Fatalf("ListPaymentIntents result = %+v, error = %v; want malformed-page error", result, err)
	}
}
