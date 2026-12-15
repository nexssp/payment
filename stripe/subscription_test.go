package stripe

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	payments "github.com/nexssp/payment"
	stripego "github.com/stripe/stripe-go/v81"
)

func TestGetSubscriptionExpandsDiscountsAndNormalizesUpgradeState(t *testing.T) {
	var expansions url.Values
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.Method != http.MethodGet || request.URL.Path != "/v1/subscriptions/sub_1" {
			t.Errorf("request = %s %s, want GET /v1/subscriptions/sub_1", request.Method, request.URL.Path)
		}
		expansions = request.URL.Query()
		writer.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(writer).Encode(map[string]any{
			"id": "sub_1", "object": "subscription", "status": "active",
			"collection_method": "charge_automatically",
			"pending_update":    map[string]any{"expires_at": 1_800_000_000},
			"discount": map[string]any{
				"id": "di_legacy", "object": "discount",
				"coupon": map[string]any{"id": "coupon_legacy", "object": "coupon"},
			},
			"discounts": func() []any {
				if !hasExpansion(request.URL.Query(), "discounts") {
					return []any{"di_current"}
				}
				return []any{map[string]any{
					"id": "di_current", "object": "discount",
					"coupon": map[string]any{"id": "coupon_current", "object": "coupon"},
				}}
			}(),
			"latest_invoice": map[string]any{
				"id": "in_latest", "object": "invoice", "status": "open",
				"hosted_invoice_url": "https://invoice.example.test/in_latest",
			},
			"items": map[string]any{"object": "list", "data": []any{map[string]any{
				"id": "si_1", "quantity": 1,
				"price": map[string]any{
					"id": "price_pro", "currency": "pln", "unit_amount": 32989,
					"metadata": map[string]string{"plan_id": "PRO_2026", "billing_interval": "year"},
				},
			}}},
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
	subscription, err := provider.GetSubscription(t.Context(), "sub_1")
	if err != nil {
		t.Fatalf("GetSubscription: %v", err)
	}
	if subscription.CollectionMethod != "charge_automatically" || !subscription.HasPendingUpdate {
		t.Fatalf("subscription state = %+v", subscription)
	}
	if strings.Join(subscription.DiscountIDs, ",") != "coupon_legacy,coupon_current" {
		t.Fatalf("DiscountIDs = %v", subscription.DiscountIDs)
	}
	if subscription.LatestInvoice == nil || subscription.LatestInvoice.ID != "in_latest" ||
		subscription.LatestInvoice.Status != "open" || subscription.LatestInvoice.HostedInvoiceURL != "https://invoice.example.test/in_latest" {
		t.Fatalf("LatestInvoice = %+v", subscription.LatestInvoice)
	}
	if len(subscription.Items) != 1 || subscription.Items[0].Metadata["plan_id"] != "PRO_2026" ||
		subscription.Items[0].Metadata["billing_interval"] != "year" {
		t.Fatalf("subscription item metadata = %+v, want normalized Price metadata", subscription.Items)
	}
	for _, required := range []string{"items.data.price", "latest_invoice", "discounts"} {
		if !hasExpansion(expansions, required) {
			t.Errorf("GetSubscription expansions = %v, missing %q", expansions, required)
		}
	}
}

func TestUpdateSubscriptionExpandsDiscountsAndMapsLatestInvoice(t *testing.T) {
	var form url.Values
	var idempotencyKey string
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.Method != http.MethodPost || request.URL.Path != "/v1/subscriptions/sub_1" {
			t.Errorf("request = %s %s, want POST /v1/subscriptions/sub_1", request.Method, request.URL.Path)
		}
		if err := request.ParseForm(); err != nil {
			t.Errorf("ParseForm: %v", err)
			writer.WriteHeader(http.StatusBadRequest)
			return
		}
		form = request.Form
		idempotencyKey = request.Header.Get("Idempotency-Key")
		writer.Header().Set("Content-Type", "application/json")
		var discounts []any
		if hasExpansion(request.Form, "discounts") {
			discounts = []any{map[string]any{
				"id": "di_updated", "object": "discount",
				"coupon": map[string]any{"id": "coupon_updated", "object": "coupon"},
			}}
		} else {
			discounts = []any{"di_updated"}
		}
		_ = json.NewEncoder(writer).Encode(map[string]any{
			"id": "sub_1", "object": "subscription", "status": "active",
			"collection_method": "charge_automatically",
			"discounts":         discounts,
			"latest_invoice": map[string]any{
				"id": "in_paid", "object": "invoice", "status": "paid",
				"hosted_invoice_url": "https://invoice.example.test/in_paid",
			},
			"items": map[string]any{"object": "list", "data": []any{map[string]any{
				"id": "si_1", "quantity": 2,
				"price": map[string]any{
					"id": "price_pro", "currency": "pln", "unit_amount": 32989,
					"recurring": map[string]any{"interval": "year", "interval_count": 1},
				},
			}}},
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
	updated, err := provider.UpdateSubscription(t.Context(), "sub_1", payments.UpdateSubscriptionRequest{
		Items:             []payments.SubscriptionItemChange{{ItemID: "si_1", PriceID: "price_pro", Quantity: 2}},
		ProrationBehavior: "none", PaymentBehavior: "pending_if_incomplete", BillingCycleAnchor: "now",
		DiscountIDs: []string{"coupon_credit"}, Expand: []string{"latest_invoice.payment_intent"},
		IdempotencyKey: "upgrade-attempt-1",
	})
	if err != nil {
		t.Fatalf("UpdateSubscription: %v", err)
	}
	if form.Get("items[0][id]") != "si_1" || form.Get("items[0][price]") != "price_pro" || form.Get("items[0][quantity]") != "2" {
		t.Errorf("subscription item form fields = %v", form)
	}
	if form.Get("proration_behavior") != "none" || form.Get("payment_behavior") != "pending_if_incomplete" || form.Get("billing_cycle_anchor") != "now" {
		t.Errorf("upgrade behavior form fields = %v", form)
	}
	if form.Get("discounts[0][coupon]") != "coupon_credit" || idempotencyKey != "upgrade-attempt-1" {
		t.Errorf("discount=%q idempotency=%q", form.Get("discounts[0][coupon]"), idempotencyKey)
	}
	for _, required := range []string{"items.data.price", "latest_invoice", "latest_invoice.payment_intent", "discounts"} {
		if !hasExpansion(form, required) {
			t.Errorf("expansion %q missing from form %v", required, form)
		}
	}
	if updated.LatestInvoice == nil || updated.LatestInvoice.Status != "paid" || updated.LatestInvoice.HostedInvoiceURL != "https://invoice.example.test/in_paid" {
		t.Fatalf("updated LatestInvoice = %+v", updated.LatestInvoice)
	}
	if updated.HasPendingUpdate || len(updated.Items) != 1 || updated.Items[0].PriceID != "price_pro" {
		t.Fatalf("updated subscription = %+v", updated)
	}
	if strings.Join(updated.DiscountIDs, ",") != "coupon_updated" {
		t.Fatalf("updated DiscountIDs = %v", updated.DiscountIDs)
	}
}

func hasExpansion(values url.Values, expected string) bool {
	for key, entries := range values {
		if key != "expand[]" && !strings.HasPrefix(key, "expand[") {
			continue
		}
		for _, entry := range entries {
			if entry == expected {
				return true
			}
		}
	}
	return false
}

func TestListSubscriptionsReturnsSinglePageAndHasMore(t *testing.T) {
	requests := 0
	var expansions url.Values
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		requests++
		if request.Method != http.MethodGet || request.URL.Path != "/v1/subscriptions" {
			t.Errorf("request = %s %s, want GET /v1/subscriptions", request.Method, request.URL.Path)
		}
		if request.URL.Query().Get("customer") != "cus_1" || request.URL.Query().Get("limit") != "2" {
			t.Errorf("subscription list query = %s", request.URL.RawQuery)
		}
		expansions = request.URL.Query()
		writer.Header().Set("Content-Type", "application/json")
		if requests == 1 {
			var discounts []any
			if hasExpansion(expansions, "data.discounts") {
				discounts = []any{map[string]any{
					"id": "di_list", "object": "discount",
					"coupon": map[string]any{"id": "coupon_list", "object": "coupon"},
				}}
			} else {
				discounts = []any{"di_list"}
			}
			_ = json.NewEncoder(writer).Encode(map[string]any{
				"object": "list", "has_more": true,
				"data": []any{
					map[string]any{"id": "sub_1", "object": "subscription", "status": "active", "discounts": discounts},
					map[string]any{"id": "sub_2", "object": "subscription", "status": "active"},
				},
			})
			return
		}
		_ = json.NewEncoder(writer).Encode(map[string]any{
			"object": "list", "has_more": false,
			"data": []any{map[string]any{"id": "sub_3", "object": "subscription", "status": "active"}},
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
	result, err := provider.ListSubscriptions(t.Context(), payments.ListSubscriptionsRequest{
		CustomerID: "cus_1", Limit: 2,
	})
	if err != nil {
		t.Fatalf("ListSubscriptions: %v", err)
	}
	if requests != 1 || len(result.Data) != 2 || !result.HasMore || result.Data[1].ID != "sub_2" {
		t.Fatalf("requests=%d result=%+v, want one page with HasMore", requests, result)
	}
	if !hasExpansion(expansions, "data.discounts") {
		t.Errorf("ListSubscriptions expansions = %v, missing %q", expansions, "data.discounts")
	}
	if strings.Join(result.Data[0].DiscountIDs, ",") != "coupon_list" {
		t.Errorf("listed subscription DiscountIDs = %v", result.Data[0].DiscountIDs)
	}
}
