package stripe

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	payments "github.com/nexssp/payment"
	stripego "github.com/stripe/stripe-go/v81"
)

func TestCreateCheckoutSessionCustomerCreationIsPaymentOnly(t *testing.T) {
	for _, testCase := range []struct {
		name                 string
		mode                 payments.CheckoutMode
		recurringInterval    payments.BillingInterval
		wantCustomerCreation string
	}{
		{name: "payment", mode: payments.CheckoutModePayment, wantCustomerCreation: "always"},
		{name: "subscription", mode: payments.CheckoutModeSubscription, recurringInterval: payments.IntervalMonth},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			customerCreation := ""
			server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
				if err := request.ParseForm(); err != nil {
					t.Errorf("ParseForm: %v", err)
					writer.WriteHeader(http.StatusBadRequest)
					return
				}
				customerCreation = request.Form.Get("customer_creation")
				writer.Header().Set("Content-Type", "application/json")
				if err := json.NewEncoder(writer).Encode(map[string]string{
					"id": "cs_test_123", "object": "checkout.session",
					"url": "https://checkout.stripe.test/session", "mode": string(testCase.mode),
					"status": "open", "payment_status": "unpaid",
				}); err != nil {
					t.Errorf("encode Stripe response: %v", err)
				}
			}))
			defer server.Close()

			backend := stripego.GetBackendWithConfig(stripego.APIBackend, &stripego.BackendConfig{URL: stripego.String(server.URL)})
			provider, err := New(Config{APIKey: "sk_test_unit_test", Backend: backend})
			if err != nil {
				t.Fatalf("New: %v", err)
			}
			item := payments.CheckoutLineItem{
				Name: "Plan", Currency: "USD", UnitAmountMinor: 1000, Quantity: 1,
				RecurringInterval: testCase.recurringInterval,
			}
			if _, err := provider.CreateCheckoutSession(t.Context(), payments.CheckoutRequest{
				Mode: testCase.mode, SuccessURL: "https://app.example.test/success",
				CancelURL: "https://app.example.test/cancel", IdempotencyKey: "attempt-1",
				CreateCustomerIfMissing: true, LineItems: []payments.CheckoutLineItem{item},
			}); err != nil {
				t.Fatalf("CreateCheckoutSession: %v", err)
			}
			if customerCreation != testCase.wantCustomerCreation {
				t.Errorf("customer_creation = %q, want %q", customerCreation, testCase.wantCustomerCreation)
			}
		})
	}
}
