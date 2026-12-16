package nexssflow

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/nexssp/flow/compiler"
	flowsecret "github.com/nexssp/flow/compiler/secret"
	"github.com/nexssp/flow/native"
	"github.com/nexssp/flow/runner"
	"github.com/nexssp/kernel/action"

	payments "github.com/nexssp/payment"
)

type fakeCheckoutProvider struct {
	request payments.CheckoutRequest
	called  bool
}

func (provider *fakeCheckoutProvider) Name() string { return "fake-checkout" }
func (provider *fakeCheckoutProvider) CreateCheckoutSession(_ context.Context, request payments.CheckoutRequest) (payments.CheckoutSession, error) {
	provider.called = true
	provider.request = request
	return payments.CheckoutSession{ID: "cs_test", URL: "https://checkout.example.test/session"}, nil
}

type fakeCheckoutCaptureProvider struct {
	sessionID      string
	idempotencyKey string
	called         bool
}

func (provider *fakeCheckoutCaptureProvider) Name() string { return "fake-capture" }
func (provider *fakeCheckoutCaptureProvider) CaptureCheckoutSession(_ context.Context, sessionID, idempotencyKey string) (payments.CheckoutSession, error) {
	provider.sessionID = sessionID
	provider.idempotencyKey = idempotencyKey
	provider.called = true
	return payments.CheckoutSession{
		ID: sessionID, ProviderAccountID: "merchant_1", CaptureIDs: []string{"capture_1"},
		Status: "complete", PaymentStatus: "paid",
	}, nil
}

type fakeWebhookProvider struct {
	payload   []byte
	signature string
	called    bool
}

func (provider *fakeWebhookProvider) Name() string            { return "fake-webhook" }
func (provider *fakeWebhookProvider) SignatureHeader() string { return "X-Fake-Signature" }
func (provider *fakeWebhookProvider) VerifyWebhook(payload []byte, signature string) (payments.Event, error) {
	provider.called = true
	provider.payload = append([]byte(nil), payload...)
	provider.signature = signature
	if signature != "sig_test" || string(payload) != `{"type":"ping"}` {
		return payments.Event{}, payments.ErrInvalidWebhook
	}
	return payments.Event{Provider: "fake-webhook", ID: "evt_test", Type: "test.event"}, nil
}

type fakeWebhookEndpointProvider struct {
	name          string
	request       payments.CreateWebhookEndpointRequest
	called        bool
	signingSecret string
}

func (provider *fakeWebhookEndpointProvider) Name() string {
	if provider.name != "" {
		return provider.name
	}
	return "fake-webhook-endpoint"
}
func (provider *fakeWebhookEndpointProvider) CreateWebhookEndpoint(_ context.Context, request payments.CreateWebhookEndpointRequest) (payments.WebhookEndpoint, error) {
	provider.request = request
	provider.called = true
	return payments.WebhookEndpoint{
		ID: "endpoint_123", URL: request.URL,
		EnabledEvents: append([]string(nil), request.EnabledEvents...), SigningSecret: provider.signingSecret,
	}, nil
}

type fakeRoutedProvider struct {
	name     string
	checkout *fakeCheckoutProvider
	endpoint *fakeWebhookEndpointProvider
}

func (provider *fakeRoutedProvider) Name() string { return provider.name }
func (provider *fakeRoutedProvider) CreateCheckoutSession(ctx context.Context, request payments.CheckoutRequest) (payments.CheckoutSession, error) {
	return provider.checkout.CreateCheckoutSession(ctx, request)
}
func (provider *fakeRoutedProvider) CreateWebhookEndpoint(ctx context.Context, request payments.CreateWebhookEndpointRequest) (payments.WebhookEndpoint, error) {
	return provider.endpoint.CreateWebhookEndpoint(ctx, request)
}

type fakeSubscriptionProvider struct {
	id           string
	cancel       bool
	idempotency  string
	called       bool
	update       payments.UpdateSubscriptionRequest
	updateCalled bool
}

func (provider *fakeSubscriptionProvider) Name() string { return "fake-subscriptions" }
func (provider *fakeSubscriptionProvider) GetSubscription(_ context.Context, id string) (payments.Subscription, error) {
	return payments.Subscription{ID: id}, nil
}
func (provider *fakeSubscriptionProvider) ListSubscriptions(context.Context, payments.ListSubscriptionsRequest) (payments.ListSubscriptionsResult, error) {
	return payments.ListSubscriptionsResult{}, nil
}
func (provider *fakeSubscriptionProvider) UpdateSubscription(_ context.Context, id string, request payments.UpdateSubscriptionRequest) (payments.Subscription, error) {
	provider.update = request
	provider.updateCalled = true
	return payments.Subscription{ID: id, CancelAtPeriodEnd: request.CancelAtPeriodEnd != nil && *request.CancelAtPeriodEnd}, nil
}
func (provider *fakeSubscriptionProvider) SetCancelAtPeriodEnd(_ context.Context, id string, cancel bool, idempotencyKey string) (payments.Subscription, error) {
	provider.id = id
	provider.cancel = cancel
	provider.idempotency = idempotencyKey
	provider.called = true
	return payments.Subscription{ID: id, CancelAtPeriodEnd: cancel}, nil
}

type fakePriceProvider struct {
	request payments.CreatePriceRequest
	called  bool
}

func (provider *fakePriceProvider) Name() string { return "fake-prices" }
func (provider *fakePriceProvider) CreatePrice(_ context.Context, request payments.CreatePriceRequest) (payments.Price, error) {
	provider.request = request
	provider.called = true
	return payments.Price{ID: "price_created", ProductID: request.ProductID}, nil
}
func (provider *fakePriceProvider) GetPrice(_ context.Context, id string) (payments.Price, error) {
	return payments.Price{ID: id}, nil
}

func TestNewBundleHasTypedActionsAndValidModuleExport(t *testing.T) {
	provider := &fakeCheckoutProvider{}
	bundle := NewBundle(provider)
	if err := compiler.ValidateBundle(bundle); err != nil {
		t.Fatalf("ValidateBundle: %v", err)
	}
	if bundle.ID != BundleID || len(bundle.Libraries) != 1 || bundle.Libraries[0].Name != LibraryName {
		t.Fatalf("bundle identity or library = %#v", bundle)
	}
	want := map[string]bool{
		"payments.checkout_create":         false,
		"payments.checkout_capture":        false,
		"payments.webhook_endpoint_create": false,
		"payments.webhook_verify":          false,
		"payments.subscription_get":        false,
		"payments.subscription_list":       false,
		"payments.subscription_update":     false,
		"payments.subscription_cancel":     false,
		"payments.price_create":            false,
		"payments.price_get":               false,
		"payments.discount_create":         false,
	}
	for _, mounted := range bundle.Libraries[0].Actions {
		name := mounted.Describe().Name
		if _, ok := want[name]; ok {
			want[name] = true
		}
		if _, ok := mounted.(action.TypedPayload); !ok {
			t.Errorf("action %q has no typed payload", name)
		}
	}
	for name, mounted := range want {
		if !mounted {
			t.Errorf("expected action %q was not registered", name)
		}
	}
	if len(bundle.ExportedModules) != 1 || bundle.ExportedModules[0] != PaymentsModule {
		t.Fatalf("exported modules = %v", bundle.ExportedModules)
	}
	if _, err := fs.ReadFile(bundle.SourceModules, PaymentsModule); err != nil {
		t.Fatalf("read exported Flow module: %v", err)
	}
	if _, ok := compiler.Lookup(BundleID); !ok {
		t.Fatalf("bundle factory %q is not registered", BundleID)
	}
}

func TestNFlowCheckoutSchemasMatchGoRequestFields(t *testing.T) {
	source, err := fs.ReadFile(modules, PaymentsModule)
	if err != nil {
		t.Fatalf("read embedded payments module: %v", err)
	}
	for _, testCase := range []struct {
		schema   string
		goType   reflect.Type
		excluded map[string]struct{}
	}{
		{schema: "PaymentsCheckoutLineItem", goType: reflect.TypeFor[payments.CheckoutLineItem]()},
		{schema: "PaymentsPaymentIntentOptions", goType: reflect.TypeFor[payments.PaymentIntentOptions]()},
		{schema: "PaymentsSubscriptionOptions", goType: reflect.TypeFor[payments.SubscriptionOptions]()},
		{schema: "PaymentsCheckoutRequest", goType: reflect.TypeFor[payments.CheckoutRequest](), excluded: map[string]struct{}{"CustomerEmail": {}}},
		{schema: "PaymentsWebhookEndpointRequest", goType: reflect.TypeFor[payments.CreateWebhookEndpointRequest]()},
	} {
		actual, ok := nflowSchemaFields(string(source), testCase.schema)
		if !ok {
			t.Fatalf("schema %q is missing or malformed", testCase.schema)
		}
		if expected := goSchemaFields(testCase.goType, testCase.excluded); !reflect.DeepEqual(actual, expected) {
			t.Errorf("schema %q fields = %v, Go fields = %v", testCase.schema, actual, expected)
		}
	}
	if actual, ok := nflowSchemaFields(string(source), "PaymentsCheckoutWithEmailInput"); !ok || !reflect.DeepEqual(actual, map[string]struct{}{"request": {}, "customer_email": {}}) {
		t.Errorf("PaymentsCheckoutWithEmailInput fields = %v, valid=%v", actual, ok)
	}
	if actual, ok := nflowSchemaFields(string(source), "PaymentsWebhookEndpointInput"); !ok || !reflect.DeepEqual(actual, map[string]struct{}{"provider": {}, "request": {}}) {
		t.Errorf("PaymentsWebhookEndpointInput fields = %v, valid=%v", actual, ok)
	}
}

func nflowSchemaFields(source, schemaName string) (map[string]struct{}, bool) {
	inside := false
	var fields map[string]struct{}
	for _, line := range strings.Split(source, "\n") {
		line = strings.TrimSpace(line)
		if !inside {
			if line == "@schema "+schemaName+" {" {
				inside = true
				fields = make(map[string]struct{})
			}
			continue
		}
		if line == "}" {
			return fields, true
		}
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		parts := strings.Fields(line)
		if len(parts) == 0 {
			return nil, false
		}
		fields[strings.TrimRight(parts[0], "!?")] = struct{}{}
	}
	return nil, false
}

func goSchemaFields(goType reflect.Type, excluded map[string]struct{}) map[string]struct{} {
	fields := make(map[string]struct{}, goType.NumField())
	for i := 0; i < goType.NumField(); i++ {
		field := goType.Field(i)
		if _, omit := excluded[field.Name]; !omit {
			fields[snakeCase(field.Name)] = struct{}{}
		}
	}
	return fields
}

func TestCheckoutActionUsesInjectedProviderAndPreservesTrustedRequest(t *testing.T) {
	provider := &fakeCheckoutProvider{}
	bundle := NewBundle(provider)
	var checkout action.AnyAction
	for _, candidate := range bundle.Libraries[0].Actions {
		if candidate.Describe().Name == "payments.checkout_create" {
			checkout = candidate
			break
		}
	}
	if checkout == nil {
		t.Fatal("checkout action is missing")
	}
	request := payments.CheckoutRequest{
		Mode: payments.CheckoutModePayment, SuccessURL: "https://app.example.test/success",
		CancelURL: "https://app.example.test/cancel", IdempotencyKey: "order-1-attempt-1",
		LineItems: []payments.CheckoutLineItem{{PriceID: "price_trusted", Quantity: 1}},
	}
	result, err := action.InvokeAny(context.Background(), checkout, map[string]any{
		"request": request, "customer_email": flowsecret.New("billing@example.test"),
	})
	if err != nil {
		t.Fatalf("invoke checkout action: %v", err)
	}
	if !provider.called || provider.request.IdempotencyKey != request.IdempotencyKey || provider.request.LineItems[0].PriceID != "price_trusted" || provider.request.CustomerEmail != "billing@example.test" {
		t.Fatalf("provider request = %#v, called=%v", provider.request, provider.called)
	}
	if result.(map[string]any)["id"] != "cs_test" {
		t.Fatalf("checkout response = %#v", result)
	}
	_, err = action.InvokeAny(context.Background(), checkout, map[string]any{
		"request": request, "customer_email": "billing@example.test",
	})
	if !errors.Is(err, payments.ErrInvalidRequest) {
		t.Fatalf("plain customer email error = %v, want ErrInvalidRequest", err)
	}
}

func TestCheckoutCaptureActionUsesInjectedProvider(t *testing.T) {
	provider := &fakeCheckoutCaptureProvider{}
	capture := findAction(t, NewBundle(provider).Libraries[0].Actions, "payments.checkout_capture")
	result, err := action.InvokeAny(context.Background(), capture, map[string]any{
		"id": "ORDER123", "idempotency_key": "capture-attempt-1",
	})
	if err != nil {
		t.Fatalf("invoke checkout capture action: %v", err)
	}
	if !provider.called || provider.sessionID != "ORDER123" || provider.idempotencyKey != "capture-attempt-1" {
		t.Fatalf("capture provider call = id:%q idempotency:%q called:%v", provider.sessionID, provider.idempotencyKey, provider.called)
	}
	response, ok := result.(map[string]any)
	if !ok || response["id"] != "ORDER123" || response["payment_status"] != "paid" || response["provider_account_id"] != "merchant_1" || !reflect.DeepEqual(response["capture_ids"], []any{"capture_1"}) {
		t.Fatalf("capture result = %#v", result)
	}
	_, err = action.InvokeAny(context.Background(), capture, map[string]any{"id": "ORDER123"})
	if !errors.Is(err, payments.ErrInvalidRequest) {
		t.Fatalf("missing idempotency key error = %v, want ErrInvalidRequest", err)
	}
}

func TestWebhookEndpointCreateActionPreservesProviderIDAndRedactsTypedSecret(t *testing.T) {
	provider := &fakeWebhookEndpointProvider{signingSecret: "whsec_once_only"}
	create := findAction(t, NewBundle(provider).Libraries[0].Actions, "payments.webhook_endpoint_create")
	result, err := action.InvokeAny(context.Background(), create, map[string]any{
		"provider": provider.Name(),
		"request": map[string]any{
			"url":             "https://app.example.test/webhooks/payments",
			"enabled_events":  []any{"invoice.paid", "payment_intent.succeeded"},
			"idempotency_key": "webhook-setup-prod-v1",
		},
	})
	if err != nil {
		t.Fatalf("invoke webhook endpoint action: %v", err)
	}
	response, ok := result.(map[string]any)
	if !ok || response["provider"] != provider.Name() || response["id"] != "endpoint_123" || response["url"] != provider.request.URL {
		t.Fatalf("webhook endpoint result = %#v", result)
	}
	if !provider.called || provider.request.IdempotencyKey != "webhook-setup-prod-v1" || !reflect.DeepEqual(provider.request.EnabledEvents, []string{"invoice.paid", "payment_intent.succeeded"}) {
		t.Fatalf("webhook endpoint provider request = %#v, called=%v", provider.request, provider.called)
	}
	secret, ok := response["signing_secret"].(flowsecret.Value)
	if !ok {
		t.Fatalf("signing_secret type = %T, want typed Secret", response["signing_secret"])
	}
	if err := flowsecret.WithValue(secret, func(value []byte) error {
		defer clear(value)
		if string(value) != "whsec_once_only" {
			t.Errorf("signing secret = %q", value)
		}
		return nil
	}); err != nil {
		t.Fatalf("read typed signing secret: %v", err)
	}
	encoded, err := json.Marshal(response)
	if err != nil {
		t.Fatalf("marshal endpoint response: %v", err)
	}
	if strings.Contains(string(encoded), "whsec_once_only") {
		t.Fatalf("endpoint response JSON exposed the signing secret: %s", encoded)
	}
}

func TestWebhookEndpointActionRejectsTypedNilProvider(t *testing.T) {
	var provider *fakeWebhookEndpointProvider
	create := findAction(t, NewBundle(provider).Libraries[0].Actions, "payments.webhook_endpoint_create")
	_, err := action.InvokeAny(context.Background(), create, map[string]any{"provider": "fake-webhook-endpoint"})
	if !errors.Is(err, payments.ErrNotConfigured) {
		t.Fatalf("typed-nil provider error = %v, want ErrNotConfigured", err)
	}
}

func TestWebhookEndpointActionRoutesByRegistryAndKeepsDefaultForOtherActions(t *testing.T) {
	defaultCheckout := &fakeCheckoutProvider{}
	defaultEndpoint := &fakeWebhookEndpointProvider{name: "stripe"}
	defaultProvider := &fakeRoutedProvider{name: "stripe", checkout: defaultCheckout, endpoint: defaultEndpoint}
	selectedProvider := &fakeWebhookEndpointProvider{name: "paypal"}
	registry, err := payments.NewRegistry(defaultProvider, selectedProvider)
	if err != nil {
		t.Fatalf("create provider registry: %v", err)
	}
	bundle := NewBundleWithRegistry(registry, "stripe")
	create := findAction(t, bundle.Libraries[0].Actions, "payments.webhook_endpoint_create")
	result, err := action.InvokeAny(context.Background(), create, map[string]any{
		"provider": "paypal",
		"request": map[string]any{
			"url":             "https://app.example.test/webhooks/payments",
			"enabled_events":  []any{"PAYMENT.CAPTURE.COMPLETED"},
			"idempotency_key": "webhook-route-test-v1",
		},
	})
	if err != nil {
		t.Fatalf("invoke routed webhook endpoint action: %v", err)
	}
	response, ok := result.(map[string]any)
	if !ok || response["provider"] != "paypal" || !selectedProvider.called || defaultEndpoint.called {
		t.Fatalf("routed result=%#v paypal_called=%v stripe_called=%v", result, selectedProvider.called, defaultEndpoint.called)
	}
	if _, exists := response["signing_secret"]; exists {
		t.Fatalf("PayPal endpoint result included signing_secret: %#v", response)
	}

	checkout := findAction(t, bundle.Libraries[0].Actions, "payments.checkout_create")
	request := payments.CheckoutRequest{
		Mode: payments.CheckoutModePayment, SuccessURL: "https://app.example.test/success",
		CancelURL: "https://app.example.test/cancel", IdempotencyKey: "checkout-default-test-v1",
		LineItems: []payments.CheckoutLineItem{{PriceID: "price_trusted", Quantity: 1}},
	}
	if _, err := action.InvokeAny(context.Background(), checkout, map[string]any{"request": request}); err != nil {
		t.Fatalf("invoke default-provider checkout action: %v", err)
	}
	if !defaultCheckout.called {
		t.Fatal("non-webhook action did not use the configured default provider")
	}
}

func TestSnakeCaseCheckoutPayloadMapsToGoTypesAndPreservesMetadata(t *testing.T) {
	request, err := decodeExternalRequest[payments.CheckoutRequest](map[string]any{
		"mode": "subscription", "success_url": "https://app.example.test/success",
		"cancel_url": "https://app.example.test/cancel", "client_reference_id": "order_5",
		"customer_id": "cus_5", "create_customer_if_missing": true,
		"payment_method_types": []any{"card"}, "allow_promotion_codes": true,
		"metadata":        map[string]string{"order_id": "order_5"},
		"payment_intent":  map[string]any{"description": "checkout", "metadata": map[string]string{"source_key": "source_value"}},
		"subscription":    map[string]any{"metadata": map[string]string{"plan_key": "plan_value"}, "trial_period_days": 14},
		"idempotency_key": "order-5-attempt-1",
		"line_items": []any{map[string]any{
			"name": "Monthly plan", "currency": "PLN", "unit_amount_minor": 1299,
			"quantity": 2, "recurring_interval": "month", "interval_count": 3,
		}},
	})
	if err != nil {
		t.Fatalf("decode snake_case checkout request: %v", err)
	}
	item := request.LineItems[0]
	if request.ClientReferenceID != "order_5" || request.CustomerID != "cus_5" || !request.CreateCustomerIfMissing || !request.AllowPromotionCodes || request.IdempotencyKey != "order-5-attempt-1" {
		t.Fatalf("checkout scalar fields = %#v", request)
	}
	if item.UnitAmountMinor != 1299 || item.RecurringInterval != payments.IntervalMonth || item.IntervalCount != 3 || item.Quantity != 2 {
		t.Fatalf("checkout line item = %#v", item)
	}
	if request.Metadata["order_id"] != "order_5" || request.PaymentIntent.Metadata["source_key"] != "source_value" || request.Subscription.Metadata["plan_key"] != "plan_value" || request.Subscription.TrialPeriodDays != 14 {
		t.Fatalf("checkout nested metadata/options = %#v", request)
	}
	if _, err := decodeExternalRequest[payments.CheckoutRequest](map[string]any{
		"line_items": []any{map[string]any{"unitAmountMinor": 1299}},
	}); err == nil {
		t.Fatal("decoder accepted lowerCamelCase instead of the external snake_case field")
	}
}

func TestOtherExternalRequestsMapSnakeCaseFields(t *testing.T) {
	list, err := decodeExternalRequest[payments.ListSubscriptionsRequest](map[string]any{
		"customer_id": "cus_1", "status": "active", "limit": 10, "starting_after": "sub_1",
	})
	if err != nil || list.CustomerID != "cus_1" || list.StartingAfter != "sub_1" || list.Limit != 10 {
		t.Fatalf("list request = %#v, error = %v", list, err)
	}

	update, err := decodeExternalRequest[payments.UpdateSubscriptionRequest](map[string]any{
		"cancel_at_period_end": true, "items": []any{map[string]any{"item_id": "si_1", "price_id": "price_1", "quantity": 3}},
		"proration_behavior": "none", "payment_behavior": "allow_incomplete", "billing_cycle_anchor": "unchanged",
		"discount_ids": []any{"discount_1"}, "expand": []any{"latest_invoice"}, "idempotency_key": "sub-attempt-1",
	})
	if err != nil || update.CancelAtPeriodEnd == nil || !*update.CancelAtPeriodEnd || update.Items[0].ItemID != "si_1" || update.Items[0].PriceID != "price_1" || update.IdempotencyKey != "sub-attempt-1" {
		t.Fatalf("update request = %#v, error = %v", update, err)
	}

	price, err := decodeExternalRequest[payments.CreatePriceRequest](map[string]any{
		"product_id": "prod_1", "product_name": "", "currency": "PLN", "unit_amount_minor": 990,
		"recurring_interval": "month", "interval_count": 1, "product_metadata": map[string]string{"catalog_key": "catalog_value"},
		"metadata": map[string]string{"price_key": "price_value"}, "idempotency_key": "price-attempt-1",
	})
	if err != nil || price.ProductID != "prod_1" || price.UnitAmountMinor != 990 || price.RecurringInterval != payments.IntervalMonth || price.ProductMetadata["catalog_key"] != "catalog_value" {
		t.Fatalf("price request = %#v, error = %v", price, err)
	}

	discount, err := decodeExternalRequest[payments.CreateDiscountRequest](map[string]any{
		"amount_off_minor": 250, "currency": "PLN", "duration": "repeating", "duration_months": 3,
		"name": "Spring", "metadata": map[string]string{"campaign_id": "spring"}, "idempotency_key": "discount-attempt-1",
	})
	if err != nil || discount.AmountOffMinor != 250 || discount.DurationMonths != 3 || discount.Metadata["campaign_id"] != "spring" {
		t.Fatalf("discount request = %#v, error = %v", discount, err)
	}
}

func TestTypedActionsMapNestedSnakeCaseRequestsToGoTypes(t *testing.T) {
	priceProvider := &fakePriceProvider{}
	priceAction := findAction(t, NewBundle(priceProvider).Libraries[0].Actions, "payments.price_create")
	priceResult, err := action.InvokeAny(context.Background(), priceAction, map[string]any{
		"request": map[string]any{
			"product_id": "prod_1", "currency": "PLN", "unit_amount_minor": 1299,
			"recurring_interval": "month", "interval_count": 3,
			"product_metadata": map[string]string{"catalog_key": "catalog_value"},
			"metadata":         map[string]string{"price_key": "price_value"}, "idempotency_key": "price-attempt-1",
		},
	})
	if err != nil {
		t.Fatalf("invoke price action: %v", err)
	}
	if !priceProvider.called || priceProvider.request.ProductID != "prod_1" || priceProvider.request.UnitAmountMinor != 1299 || priceProvider.request.RecurringInterval != payments.IntervalMonth || priceProvider.request.ProductMetadata["catalog_key"] != "catalog_value" || priceProvider.request.Metadata["price_key"] != "price_value" {
		t.Fatalf("price provider request = %#v, called=%v", priceProvider.request, priceProvider.called)
	}
	if priceResult.(map[string]any)["product_id"] != "prod_1" {
		t.Fatalf("price action result = %#v", priceResult)
	}

	subscriptionProvider := &fakeSubscriptionProvider{}
	subscriptionAction := findAction(t, NewBundle(subscriptionProvider).Libraries[0].Actions, "payments.subscription_update")
	_, err = action.InvokeAny(context.Background(), subscriptionAction, map[string]any{
		"id": "sub_1",
		"request": map[string]any{
			"cancel_at_period_end": true,
			"items":                []any{map[string]any{"item_id": "si_1", "price_id": "price_1", "quantity": 4}},
			"discount_ids":         []any{"discount_1"}, "metadata": map[string]string{"source_key": "source_value"},
			"idempotency_key": "subscription-attempt-1",
		},
	})
	if err != nil {
		t.Fatalf("invoke subscription action: %v", err)
	}
	update := subscriptionProvider.update
	if !subscriptionProvider.updateCalled || update.CancelAtPeriodEnd == nil || !*update.CancelAtPeriodEnd || update.Items[0].ItemID != "si_1" || update.Items[0].PriceID != "price_1" || update.Items[0].Quantity != 4 || update.DiscountIDs[0] != "discount_1" || update.Metadata["source_key"] != "source_value" || update.IdempotencyKey != "subscription-attempt-1" {
		t.Fatalf("subscription provider request = %#v, called=%v", update, subscriptionProvider.updateCalled)
	}
}

func findAction(t *testing.T, actions []action.AnyAction, name string) action.AnyAction {
	t.Helper()
	for _, candidate := range actions {
		if candidate.Describe().Name == name {
			return candidate
		}
	}
	t.Fatalf("action %q is missing", name)
	return nil
}

func TestActionResultsUseSnakeCaseAndOmitRawWebhookData(t *testing.T) {
	price := externalPayload(payments.Price{
		ID: "price_1", ProductID: "prod_1", Currency: "PLN", UnitAmountMinor: 1299,
		RecurringInterval: payments.IntervalMonth, IntervalCount: 3,
		Metadata: map[string]string{"catalog_key": "catalog_value"},
	})
	if price["product_id"] != "prod_1" || price["unit_amount_minor"] != int64(1299) || price["recurring_interval"] != payments.IntervalMonth {
		t.Fatalf("external price fields = %#v", price)
	}
	if _, ok := price["UnitAmountMinor"]; ok || price["metadata"].(map[string]string)["catalog_key"] != "catalog_value" {
		t.Fatalf("price result naming or metadata changed: %#v", price)
	}

	event := externalPayload(payments.Event{ID: "evt_1", ProviderAccountID: "acct_1", ObjectID: "cs_1", RawData: []byte("private")})
	if event["id"] != "evt_1" || event["object_id"] != "cs_1" {
		t.Fatalf("external event fields = %#v", event)
	}
	if event["provider_account_id"] != "acct_1" {
		t.Fatalf("external provider account ID = %#v", event["provider_account_id"])
	}
	if _, ok := event["raw_data"]; ok {
		t.Fatalf("event result exposed raw_data: %#v", event)
	}
}

func TestNewBundleIsProviderNeutralAndReturnsUnsupportedForMissingCapability(t *testing.T) {
	bundle := NewBundle(&fakeCheckoutProvider{})
	for _, candidate := range bundle.Libraries[0].Actions {
		if candidate.Describe().Name != "payments.subscription_get" && candidate.Describe().Name != "payments.checkout_capture" {
			continue
		}
		_, err := action.InvokeAny(context.Background(), candidate, map[string]any{"id": "sub_123"})
		if !errors.Is(err, payments.ErrUnsupported) {
			t.Fatalf("missing subscription capability error = %v, want ErrUnsupported", err)
		}
		return
	}
	t.Fatal("subscription action is missing")
}

func TestBundleFactoryDoesNotAcceptSecretValuesInOptions(t *testing.T) {
	const missingEnv = "NEXSS_PAYMENTS_TESTING_UNSET_KEY"
	t.Setenv(missingEnv, "")
	bundle := Bundle(map[string]string{"api_key_env": missingEnv})
	if err := compiler.ValidateBundle(bundle); err != nil {
		t.Fatalf("ValidateBundle with unset environment key: %v", err)
	}
	for _, candidate := range bundle.Libraries[0].Actions {
		if candidate.Describe().Name != "payments.checkout_create" {
			continue
		}
		_, err := action.InvokeAny(context.Background(), candidate, map[string]any{})
		if !errors.Is(err, payments.ErrNotConfigured) {
			t.Fatalf("missing env key error = %v, want ErrNotConfigured", err)
		}
		return
	}
	t.Fatal("checkout action is missing")
}

func TestWebhookToleranceDoesNotExceedDefaultWindow(t *testing.T) {
	for _, testCase := range []struct {
		value   string
		wantErr bool
	}{
		{value: "1m"},
		{value: "5m"},
		{value: "5m1s", wantErr: true},
		{value: "24h", wantErr: true},
		{value: "0s", wantErr: true},
		{value: "invalid", wantErr: true},
	} {
		t.Run(testCase.value, func(t *testing.T) {
			_, err := parseWebhookTolerance(testCase.value)
			if (err != nil) != testCase.wantErr {
				t.Fatalf("parseWebhookTolerance(%q) error = %v, want error=%v", testCase.value, err, testCase.wantErr)
			}
		})
	}
}

func TestCheckoutActionRunsThroughFlowRunner(t *testing.T) {
	provider := &fakeCheckoutProvider{}
	bundle := NewBundle(provider)
	config, err := runner.BuildConfig(append(native.Bundles(), bundle))
	if err != nil {
		t.Fatalf("BuildConfig: %v", err)
	}
	const source = `payments.checkout_create(request: .request)`
	input := map[string]any{"request": map[string]any{
		"mode": "payment", "success_url": "https://app.example.test/success",
		"cancel_url": "https://app.example.test/cancel", "idempotency_key": "order-2-attempt-1",
		"line_items": []any{map[string]any{"price_id": "price_trusted", "quantity": 1}},
	}}
	execution, err := runner.Execute(context.Background(), config, source, "payments_test.nflow", input)
	if err != nil {
		t.Fatalf("runner.Execute: %v", err)
	}
	response, ok := execution.Output.(map[string]any)
	if !ok || response["id"] != "cs_test" {
		t.Fatalf("Flow output = %#v (%T)", execution.Output, execution.Output)
	}
	if !provider.called || provider.request.LineItems[0].PriceID != "price_trusted" {
		t.Fatalf("Flow provider input = %#v, called=%v", provider.request, provider.called)
	}
}

func TestExportedPaymentsModuleRunsThroughFlowRunner(t *testing.T) {
	provider := &fakeCheckoutProvider{}
	bundle := NewBundle(provider)
	bundle.Alias = "payments"
	config, err := runner.BuildConfig(append(native.Bundles(), bundle))
	if err != nil {
		t.Fatalf("BuildConfig: %v", err)
	}
	const source = `@include payments:nflows/payments.nflow AS billing
	billing.pipeline.payments_checkout`
	input := map[string]any{
		"mode": "payment", "success_url": "https://app.example.test/success",
		"cancel_url": "https://app.example.test/cancel", "idempotency_key": "order-3-attempt-1",
		"line_items": []any{map[string]any{"price_id": "price_trusted", "quantity": 1}},
	}
	execution, err := runner.Execute(context.Background(), config, source, "payments_module_test.nflow", input)
	if err != nil {
		t.Fatalf("runner.Execute exported module: %v", err)
	}
	response, ok := execution.Output.(map[string]any)
	if !ok || response["id"] != "cs_test" {
		t.Fatalf("module output = %#v (%T)", execution.Output, execution.Output)
	}
	if !provider.called || provider.request.LineItems[0].PriceID != "price_trusted" || provider.request.CustomerEmail != "" {
		t.Fatalf("module provider input = %#v, called=%v", provider.request, provider.called)
	}
}

func TestExportedCancelPipelineUsesSnakeCaseFields(t *testing.T) {
	provider := &fakeSubscriptionProvider{}
	bundle := NewBundle(provider)
	bundle.Alias = "payments"
	config, err := runner.BuildConfig(append(native.Bundles(), bundle))
	if err != nil {
		t.Fatalf("BuildConfig: %v", err)
	}
	const source = `@include payments:nflows/payments.nflow AS billing
billing.pipeline.payments_cancel_at_period_end`
	_, err = runner.Execute(context.Background(), config, source, "payments_cancel_test.nflow", map[string]any{
		"id": "sub_123", "cancel_at_period_end": true, "idempotency_key": "cancel-attempt-1",
	})
	if err != nil {
		t.Fatalf("runner.Execute cancel pipeline: %v", err)
	}
	if !provider.called || provider.id != "sub_123" || !provider.cancel || provider.idempotency != "cancel-attempt-1" {
		t.Fatalf("subscription cancellation = id:%q cancel:%v idempotency:%q called:%v", provider.id, provider.cancel, provider.idempotency, provider.called)
	}
}

func TestExportedCheckoutCapturePipelineUsesSnakeCaseFields(t *testing.T) {
	provider := &fakeCheckoutCaptureProvider{}
	bundle := NewBundle(provider)
	bundle.Alias = "payments"
	config, err := runner.BuildConfig(append(native.Bundles(), bundle))
	if err != nil {
		t.Fatalf("BuildConfig: %v", err)
	}
	const source = `@include payments:nflows/payments.nflow AS billing
billing.pipeline.payments_checkout_capture`
	execution, err := runner.Execute(context.Background(), config, source, "payments_capture_test.nflow", map[string]any{
		"id": "ORDER123", "idempotency_key": "capture-attempt-1",
	})
	if err != nil {
		t.Fatalf("runner.Execute capture pipeline: %v", err)
	}
	response, ok := execution.Output.(map[string]any)
	if !ok || response["payment_status"] != "paid" {
		t.Fatalf("capture pipeline output = %#v (%T)", execution.Output, execution.Output)
	}
	if !provider.called || provider.sessionID != "ORDER123" || provider.idempotencyKey != "capture-attempt-1" {
		t.Fatalf("capture pipeline provider call = id:%q idempotency:%q called:%v", provider.sessionID, provider.idempotencyKey, provider.called)
	}
}

func TestExportedWebhookEndpointPipelineRoutesSelectedProviderAndReturnsTypedSecret(t *testing.T) {
	defaultEndpoint := &fakeWebhookEndpointProvider{name: "stripe"}
	defaultProvider := &fakeRoutedProvider{name: "stripe", checkout: &fakeCheckoutProvider{}, endpoint: defaultEndpoint}
	provider := &fakeWebhookEndpointProvider{name: "paypal"}
	registry, err := payments.NewRegistry(defaultProvider, provider)
	if err != nil {
		t.Fatalf("create provider registry: %v", err)
	}
	bundle := NewBundleWithRegistry(registry, "stripe")
	bundle.Alias = "payments"
	config, err := runner.BuildConfig(append(native.Bundles(), bundle))
	if err != nil {
		t.Fatalf("BuildConfig: %v", err)
	}
	const source = `@include payments:nflows/payments.nflow AS billing
	billing.pipeline.payments_webhook_endpoint_create`
	execution, err := runner.Execute(context.Background(), config, source, "payments_webhook_endpoint_test.nflow", map[string]any{
		"provider": "paypal",
		"request": map[string]any{
			"url":             "https://app.example.test/webhooks/payments",
			"enabled_events":  []any{"invoice.paid"},
			"idempotency_key": "webhook-setup-pipeline-v1",
		},
	})
	if err != nil {
		t.Fatalf("runner.Execute webhook endpoint pipeline: %v", err)
	}
	response, ok := execution.Output.(map[string]any)
	if !ok || response["id"] != "endpoint_123" || response["provider"] != "paypal" {
		t.Fatalf("webhook endpoint pipeline output = %#v (%T)", execution.Output, execution.Output)
	}
	if _, exists := response["signing_secret"]; exists {
		t.Fatalf("PayPal pipeline output included signing_secret: %#v", response)
	}
	encoded, err := json.Marshal(execution.Output)
	if err != nil {
		t.Fatalf("marshal webhook endpoint pipeline output: %v", err)
	}
	if strings.Contains(string(encoded), "whsec_once_only") {
		t.Fatalf("webhook endpoint pipeline output exposed signing secret: %s", encoded)
	}
	if !provider.called || defaultEndpoint.called || provider.request.IdempotencyKey != "webhook-setup-pipeline-v1" {
		t.Fatalf("selected provider request = %#v, paypal_called=%v stripe_called=%v", provider.request, provider.called, defaultEndpoint.called)
	}
}

func TestWebhookEndpointExampleRoutesSelectedProvider(t *testing.T) {
	defaultEndpoint := &fakeWebhookEndpointProvider{name: "stripe"}
	defaultProvider := &fakeRoutedProvider{name: "stripe", checkout: &fakeCheckoutProvider{}, endpoint: defaultEndpoint}
	provider := &fakeWebhookEndpointProvider{name: "paypal"}
	registry, err := payments.NewRegistry(defaultProvider, provider)
	if err != nil {
		t.Fatalf("create provider registry: %v", err)
	}
	config, err := runner.BuildConfig(append(native.Bundles(), NewBundleWithRegistry(registry, "stripe")))
	if err != nil {
		t.Fatalf("BuildConfig: %v", err)
	}
	source, err := os.ReadFile("../examples/nflow-webhook-endpoint.nflow")
	if err != nil {
		t.Fatalf("read webhook endpoint example: %v", err)
	}
	execution, err := runner.Execute(context.Background(), config, string(source), "nflow-webhook-endpoint.nflow", map[string]any{
		"provider": "paypal",
		"request": map[string]any{
			"url":             "https://app.example.test/webhooks/payments",
			"enabled_events":  []any{"PAYMENT.CAPTURE.COMPLETED"},
			"idempotency_key": "webhook-setup-example-v1",
		},
	})
	if err != nil {
		t.Fatalf("runner.Execute webhook endpoint example: %v", err)
	}
	response, ok := execution.Output.(map[string]any)
	if !ok || response["id"] != "endpoint_123" || response["provider"] != "paypal" {
		t.Fatalf("webhook endpoint example output = %#v (%T)", execution.Output, execution.Output)
	}
	if _, exists := response["signing_secret"]; exists {
		t.Fatalf("PayPal example output included signing_secret: %#v", response)
	}
	if !provider.called || defaultEndpoint.called || provider.request.EnabledEvents[0] != "PAYMENT.CAPTURE.COMPLETED" || provider.request.IdempotencyKey != "webhook-setup-example-v1" {
		t.Fatalf("selected provider request = %#v, paypal_called=%v stripe_called=%v", provider.request, provider.called, defaultEndpoint.called)
	}
}

func TestSubscriptionCancelRejectsLegacyGoFieldNames(t *testing.T) {
	provider := &fakeSubscriptionProvider{}
	bundle := NewBundle(provider)
	var cancel action.AnyAction
	for _, candidate := range bundle.Libraries[0].Actions {
		if candidate.Describe().Name == "payments.subscription_cancel" {
			cancel = candidate
			break
		}
	}
	if cancel == nil {
		t.Fatal("subscription cancellation action is missing")
	}
	_, err := action.InvokeAny(context.Background(), cancel, map[string]any{
		"ID": "sub_123", "CancelAtPeriodEnd": true, "IdempotencyKey": "cancel-attempt-1",
	})
	if !errors.Is(err, payments.ErrInvalidRequest) || provider.called {
		t.Fatalf("legacy Go field names error=%v called=%v", err, provider.called)
	}
}

func TestCheckoutActionAcceptsCustomerEmailAsTypedSecret(t *testing.T) {
	provider := &fakeCheckoutProvider{}
	bundle := NewBundle(provider)
	bundle.Alias = "payments"
	config, err := runner.BuildConfig(append(native.Bundles(), bundle))
	if err != nil {
		t.Fatalf("BuildConfig: %v", err)
	}
	const source = `@include payments:nflows/payments.nflow AS payments
@pipeline checkout_with_email(checkout: payments.PaymentsCheckoutWithEmailInput)
  payments.checkout_create(request: (checkout.request), customer_email: (checkout.customer_email))
@end
pipeline.checkout_with_email`
	input := map[string]any{
		"request": map[string]any{
			"mode": "payment", "success_url": "https://app.example.test/success",
			"cancel_url": "https://app.example.test/cancel", "idempotency_key": "order-4-attempt-1",
			"line_items": []any{map[string]any{"price_id": "price_trusted", "quantity": 1}},
		},
		"customer_email": "billing@example.test",
	}
	execution, err := runner.Execute(context.Background(), config, source, "payments_secret_test.nflow", input)
	if err != nil {
		t.Fatalf("runner.Execute checkout with typed customer email: %v", err)
	}
	response, ok := execution.Output.(map[string]any)
	if !ok || response["id"] != "cs_test" {
		t.Fatalf("Flow output = %#v (%T)", execution.Output, execution.Output)
	}
	if !provider.called || provider.request.CustomerEmail != "billing@example.test" {
		t.Fatalf("provider customer email = %q, called=%v", provider.request.CustomerEmail, provider.called)
	}
}

func TestWebhookActionAcceptsRawPayloadAndSignatureAsTypedSecrets(t *testing.T) {
	provider := &fakeWebhookProvider{}
	bundle := NewBundle(provider)
	bundle.Alias = "payments"
	config, err := runner.BuildConfig(append(native.Bundles(), bundle))
	if err != nil {
		t.Fatalf("BuildConfig: %v", err)
	}
	const source = `@include payments:nflows/payments.nflow AS billing
 billing.pipeline.payments_verify_webhook`
	const rawPayload = `{"type":"ping"}`
	execution, err := runner.Execute(context.Background(), config, source, "payments_webhook_test.nflow", map[string]any{
		"payload": rawPayload, "signature": "sig_test",
	})
	if err != nil {
		t.Fatalf("runner.Execute webhook verification: %v", err)
	}
	response, ok := execution.Output.(map[string]any)
	if !ok || response["id"] != "evt_test" {
		t.Fatalf("Flow output = %#v (%T)", execution.Output, execution.Output)
	}
	if string(provider.payload) != rawPayload || provider.signature != "sig_test" {
		t.Fatalf("webhook verifier received payload=%q signature=%q", provider.payload, provider.signature)
	}
}

func TestWebhookActionRejectsEmptyAndOversizedSecrets(t *testing.T) {
	provider := &fakeWebhookProvider{}
	bundle := NewBundle(provider)
	var verifier action.AnyAction
	for _, candidate := range bundle.Libraries[0].Actions {
		if candidate.Describe().Name == "payments.webhook_verify" {
			verifier = candidate
			break
		}
	}
	if verifier == nil {
		t.Fatal("webhook verification action is missing")
	}
	for _, testCase := range []struct {
		name      string
		payload   string
		signature string
	}{
		{name: "empty payload", signature: "sig_test"},
		{name: "empty signature", payload: `{"type":"ping"}`},
		{name: "oversized payload", payload: strings.Repeat("x", int(payments.DefaultWebhookMaxBodyBytes)+1), signature: "sig_test"},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			provider.called = false
			_, err := action.InvokeAny(context.Background(), verifier, map[string]any{
				"payload": flowsecret.New(testCase.payload), "signature": flowsecret.New(testCase.signature),
			})
			if !errors.Is(err, payments.ErrInvalidWebhook) {
				t.Fatalf("webhook error = %v, want ErrInvalidWebhook", err)
			}
			if provider.called {
				t.Fatal("provider verifier was called with an invalid payload")
			}
		})
	}
}
