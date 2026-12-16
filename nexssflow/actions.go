package nexssflow

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"strings"

	flowsecret "github.com/nexssp/flow/compiler/secret"
	"github.com/nexssp/kernel/action"
	"github.com/nexssp/kernel/xerr"

	payments "github.com/nexssp/payment"
)

func paymentActions(provider payments.Provider, configurationErr error, webhookRegistry *payments.Registry) []action.AnyAction {
	return []action.AnyAction{
		action.New("payments.checkout_create", func(ctx context.Context, payload map[string]any) (map[string]any, error) {
			capability, err := requireCapability[payments.CheckoutProvider](provider, configurationErr, "checkout")
			if err != nil {
				return nil, err
			}
			checkoutRequest, err := decodeExternalRequest[payments.CheckoutRequest](payload["request"])
			if err != nil {
				return nil, err
			}
			if checkoutRequest.CustomerEmail != "" {
				return nil, xerr.Validation("payments: supply customer_email through the typed secret field", payments.ErrInvalidRequest)
			}
			if rawEmail, exists := payload["customer_email"]; exists {
				email, ok := rawEmail.(flowsecret.Value)
				if !ok {
					return nil, xerr.Validation(fmt.Sprintf("payments: customer_email must be supplied as a typed secret (got %T)", rawEmail), payments.ErrInvalidRequest)
				}
				if !flowsecret.IsEmpty(email) {
					if err := flowsecret.WithValue(email, func(value []byte) error {
						defer clear(value)
						checkoutRequest.CustomerEmail = string(value)
						return nil
					}); err != nil {
						return nil, xerr.Validation("payments: customer_email secret is invalid", payments.ErrInvalidRequest)
					}
				}
			}
			if err := payments.ValidateCheckoutRequest(checkoutRequest); err != nil {
				return nil, err
			}
			session, err := capability.CreateCheckoutSession(ctx, checkoutRequest)
			if err != nil {
				return nil, err
			}
			return externalPayload(session), nil
		}).Description("Create a provider checkout session from an application-owned trusted quote").Build(),
		action.New("payments.checkout_capture", func(ctx context.Context, payload map[string]any) (map[string]any, error) {
			capability, err := requireCapability[payments.CheckoutCaptureProvider](provider, configurationErr, "checkout capture")
			if err != nil {
				return nil, err
			}
			sessionID, idOK := payload["id"].(string)
			idempotencyKey, keyOK := payload["idempotency_key"].(string)
			if !idOK || sessionID == "" || !keyOK || idempotencyKey == "" {
				return nil, xerr.Validation("payments: id and idempotency_key are required", payments.ErrInvalidRequest)
			}
			session, err := capability.CaptureCheckoutSession(ctx, sessionID, idempotencyKey)
			if err != nil {
				return nil, err
			}
			return externalPayload(session), nil
		}).Description("Capture an approved checkout using a provider-supported idempotent capture operation").Build(),
		action.New("payments.webhook_endpoint_create", func(ctx context.Context, payload map[string]any) (map[string]any, error) {
			providerName, ok := payload["provider"].(string)
			if !ok || providerName == "" {
				return nil, xerr.Validation("payments: provider is required for webhook endpoint creation", payments.ErrInvalidRequest)
			}
			capability, err := requireWebhookEndpointCapability(provider, webhookRegistry, configurationErr, providerName)
			if err != nil {
				return nil, err
			}
			request, err := decodeExternalRequest[payments.CreateWebhookEndpointRequest](payload["request"])
			if err != nil {
				return nil, err
			}
			endpoint, err := capability.CreateWebhookEndpoint(ctx, request)
			if err != nil {
				return nil, err
			}
			result := map[string]any{
				"provider": capability.Name(), "id": endpoint.ID, "url": endpoint.URL,
				"enabled_events": endpoint.EnabledEvents,
			}
			if endpoint.SigningSecret != "" {
				result["signing_secret"] = flowsecret.New(endpoint.SigningSecret)
			}
			return result, nil
		}).Description("Create a provider webhook endpoint; any signing secret is returned as a typed Secret").Build(),
		action.New("payments.webhook_verify", func(_ context.Context, payload map[string]any) (map[string]any, error) {
			capability, err := requireCapability[payments.WebhookVerifier](provider, configurationErr, "webhook verification")
			if err != nil {
				return nil, err
			}
			rawPayload, ok := payload["payload"].(flowsecret.Value)
			if !ok {
				return nil, xerr.Validation("payments: webhook payload must be supplied as a typed secret", payments.ErrInvalidWebhook)
			}
			signature, ok := payload["signature"].(flowsecret.Value)
			if !ok {
				return nil, xerr.Validation("payments: webhook signature must be supplied as a typed secret", payments.ErrInvalidWebhook)
			}
			if flowsecret.IsEmpty(rawPayload) || flowsecret.IsEmpty(signature) {
				return nil, xerr.Validation("payments: webhook payload and signature are required", payments.ErrInvalidWebhook)
			}
			var rawBody []byte
			if err := flowsecret.WithValue(rawPayload, func(value []byte) error {
				defer clear(value)
				if int64(len(value)) > payments.DefaultWebhookMaxBodyBytes {
					return xerr.Validation(fmt.Sprintf("payments: webhook payload exceeds %d bytes", payments.DefaultWebhookMaxBodyBytes), payments.ErrInvalidWebhook)
				}
				rawBody = append([]byte(nil), value...)
				return nil
			}); err != nil {
				return nil, xerr.Validation("payments: webhook payload secret is invalid", payments.ErrInvalidWebhook)
			}
			defer clear(rawBody)
			var event payments.Event
			if err := flowsecret.WithValue(signature, func(value []byte) error {
				defer clear(value)
				var verifyErr error
				event, verifyErr = capability.VerifyWebhook(rawBody, string(value))
				return verifyErr
			}); err != nil {
				return nil, err
			}
			return externalPayload(event), nil
		}).Description("Verify a raw provider webhook payload and normalize its event; it does not reconcile application state").Build(),
		action.New("payments.subscription_get", func(ctx context.Context, input map[string]any) (map[string]any, error) {
			capability, err := requireCapability[payments.SubscriptionProvider](provider, configurationErr, "subscriptions")
			if err != nil {
				return nil, err
			}
			subscriptionID, ok := input["id"].(string)
			if !ok || subscriptionID == "" {
				return nil, xerr.Validation("payments: id is required", payments.ErrInvalidRequest)
			}
			subscription, err := capability.GetSubscription(ctx, subscriptionID)
			if err != nil {
				return nil, err
			}
			return externalPayload(subscription), nil
		}).Description("Retrieve a provider subscription").Build(),
		action.New("payments.subscription_list", func(ctx context.Context, input map[string]any) (map[string]any, error) {
			capability, err := requireCapability[payments.SubscriptionProvider](provider, configurationErr, "subscriptions")
			if err != nil {
				return nil, err
			}
			request, err := decodeExternalRequest[payments.ListSubscriptionsRequest](input["request"])
			if err != nil {
				return nil, err
			}
			result, err := capability.ListSubscriptions(ctx, request)
			if err != nil {
				return nil, err
			}
			return externalPayload(result), nil
		}).Description("List a customer's provider subscriptions").Build(),
		action.New("payments.subscription_update", func(ctx context.Context, input map[string]any) (map[string]any, error) {
			capability, err := requireCapability[payments.SubscriptionProvider](provider, configurationErr, "subscriptions")
			if err != nil {
				return nil, err
			}
			subscriptionID, ok := input["id"].(string)
			if !ok || subscriptionID == "" {
				return nil, xerr.Validation("payments: id is required", payments.ErrInvalidRequest)
			}
			request, err := decodeExternalRequest[payments.UpdateSubscriptionRequest](input["request"])
			if err != nil {
				return nil, err
			}
			subscription, err := capability.UpdateSubscription(ctx, subscriptionID, request)
			if err != nil {
				return nil, err
			}
			return externalPayload(subscription), nil
		}).Description("Update application-selected subscription items or cancellation settings").Build(),
		action.New("payments.subscription_cancel", func(ctx context.Context, input map[string]any) (map[string]any, error) {
			capability, err := requireCapability[payments.SubscriptionProvider](provider, configurationErr, "subscriptions")
			if err != nil {
				return nil, err
			}
			subscriptionID, idOK := input["id"].(string)
			cancelAtPeriodEnd, cancelOK := input["cancel_at_period_end"].(bool)
			idempotencyKey, keyOK := input["idempotency_key"].(string)
			if !idOK || subscriptionID == "" || !cancelOK || !keyOK || idempotencyKey == "" {
				return nil, xerr.Validation("payments: id, cancel_at_period_end, and idempotency_key are required", payments.ErrInvalidRequest)
			}
			subscription, err := capability.SetCancelAtPeriodEnd(ctx, subscriptionID, cancelAtPeriodEnd, idempotencyKey)
			if err != nil {
				return nil, err
			}
			return externalPayload(subscription), nil
		}).Description("Set or undo cancellation at the subscription period end").Build(),
		action.New("payments.price_create", func(ctx context.Context, input map[string]any) (map[string]any, error) {
			capability, err := requireCapability[payments.PriceProvider](provider, configurationErr, "prices")
			if err != nil {
				return nil, err
			}
			request, err := decodeExternalRequest[payments.CreatePriceRequest](input["request"])
			if err != nil {
				return nil, err
			}
			price, err := capability.CreatePrice(ctx, request)
			if err != nil {
				return nil, err
			}
			return externalPayload(price), nil
		}).Description("Create a one-time or recurring provider price from trusted catalog data").Build(),
		action.New("payments.price_get", func(ctx context.Context, input map[string]any) (map[string]any, error) {
			capability, err := requireCapability[payments.PriceProvider](provider, configurationErr, "prices")
			if err != nil {
				return nil, err
			}
			priceID, ok := input["id"].(string)
			if !ok || priceID == "" {
				return nil, xerr.Validation("payments: id is required", payments.ErrInvalidRequest)
			}
			price, err := capability.GetPrice(ctx, priceID)
			if err != nil {
				return nil, err
			}
			return externalPayload(price), nil
		}).Description("Retrieve a provider price").Build(),
		action.New("payments.discount_create", func(ctx context.Context, input map[string]any) (map[string]any, error) {
			capability, err := requireCapability[payments.DiscountProvider](provider, configurationErr, "discounts")
			if err != nil {
				return nil, err
			}
			request, err := decodeExternalRequest[payments.CreateDiscountRequest](input["request"])
			if err != nil {
				return nil, err
			}
			discount, err := capability.CreateDiscount(ctx, request)
			if err != nil {
				return nil, err
			}
			return externalPayload(discount), nil
		}).Description("Create a provider coupon or equivalent discount object").Build(),
	}
}

func requireWebhookEndpointCapability(provider payments.Provider, registry *payments.Registry, configurationErr error, providerName string) (payments.WebhookEndpointProvider, error) {
	if configurationErr != nil {
		return nil, configurationErr
	}
	selected := provider
	if registry != nil {
		var err error
		selected, err = registry.Get(providerName)
		if err != nil {
			return nil, err
		}
	} else if isNilProvider(provider) {
		return nil, payments.ErrNotConfigured
	} else if provider.Name() != providerName {
		return nil, xerr.BadRequest(fmt.Sprintf("payments: provider %q is not the configured provider %q", providerName, provider.Name()), payments.ErrUnsupported)
	}
	return requireCapability[payments.WebhookEndpointProvider](selected, nil, "webhook endpoint creation")
}

func requireCapability[T any](provider payments.Provider, configurationErr error, name string) (T, error) {
	var zero T
	if configurationErr != nil {
		return zero, configurationErr
	}
	if isNilProvider(provider) {
		return zero, payments.ErrNotConfigured
	}
	capability, ok := provider.(T)
	if !ok {
		return zero, xerr.BadRequest(fmt.Sprintf("payments: provider %q does not support %s", provider.Name(), name), payments.ErrUnsupported)
	}
	return capability, nil
}

func isNilProvider(provider payments.Provider) bool {
	if provider == nil {
		return true
	}
	value := reflect.ValueOf(provider)
	switch value.Kind() {
	case reflect.Chan, reflect.Func, reflect.Interface, reflect.Map, reflect.Pointer, reflect.Slice:
		return value.IsNil()
	default:
		return false
	}
}

func decodeExternalRequest[T any](value any) (T, error) {
	var zero T
	if value == nil || containsSecret(reflect.ValueOf(value), 0) {
		return zero, xerr.Validation("payments: request must contain ordinary fields only", payments.ErrInvalidRequest)
	}
	normalized, err := normalizeExternalInput(reflect.TypeFor[T](), reflect.ValueOf(value), "request")
	if err != nil {
		return zero, xerr.Validation("payments: request payload is invalid: "+err.Error(), payments.ErrInvalidRequest)
	}
	encoded, err := json.Marshal(normalized)
	if err != nil {
		return zero, xerr.Validation("payments: request payload cannot be encoded", payments.ErrInvalidRequest)
	}
	var request T
	if err := json.Unmarshal(encoded, &request); err != nil {
		return zero, xerr.Validation("payments: request payload is invalid", payments.ErrInvalidRequest)
	}
	return request, nil
}

func normalizeExternalInput(target reflect.Type, source reflect.Value, path string) (any, error) {
	for source.IsValid() && (source.Kind() == reflect.Interface || source.Kind() == reflect.Pointer) {
		if source.IsNil() {
			return nil, nil
		}
		source = source.Elem()
	}
	if !source.IsValid() {
		return nil, nil
	}
	if target.Kind() == reflect.Pointer {
		return normalizeExternalInput(target.Elem(), source, path)
	}
	if source.Type().AssignableTo(target) {
		return source.Interface(), nil
	}

	switch target.Kind() {
	case reflect.Struct:
		fields := make(map[string]reflect.StructField, target.NumField())
		for i := 0; i < target.NumField(); i++ {
			field := target.Field(i)
			if field.IsExported() {
				fields[snakeCase(field.Name)] = field
			}
		}
		normalized := make(map[string]any, target.NumField())
		switch source.Kind() {
		case reflect.Map:
			if source.Type().Key().Kind() != reflect.String {
				return nil, fmt.Errorf("%s must use string field names", path)
			}
			iter := source.MapRange()
			for iter.Next() {
				key := iter.Key().String()
				field, ok := fields[key]
				if !ok {
					return nil, fmt.Errorf("%s.%s is not a declared snake_case field", path, key)
				}
				child, err := normalizeExternalInput(field.Type, iter.Value(), path+"."+key)
				if err != nil {
					return nil, err
				}
				normalized[field.Name] = child
			}
		case reflect.Struct:
			for i := 0; i < source.NumField(); i++ {
				sourceField := source.Type().Field(i)
				if !sourceField.IsExported() {
					continue
				}
				key := snakeCase(sourceField.Name)
				targetField, ok := fields[key]
				if !ok {
					return nil, fmt.Errorf("%s.%s is not a declared snake_case field", path, key)
				}
				child, err := normalizeExternalInput(targetField.Type, source.Field(i), path+"."+key)
				if err != nil {
					return nil, err
				}
				normalized[targetField.Name] = child
			}
		default:
			return source.Interface(), nil
		}
		return normalized, nil
	case reflect.Slice, reflect.Array:
		if source.Kind() != reflect.Slice && source.Kind() != reflect.Array {
			return source.Interface(), nil
		}
		normalized := make([]any, source.Len())
		for i := 0; i < source.Len(); i++ {
			child, err := normalizeExternalInput(target.Elem(), source.Index(i), fmt.Sprintf("%s[%d]", path, i))
			if err != nil {
				return nil, err
			}
			normalized[i] = child
		}
		return normalized, nil
	case reflect.Map:
		return source.Interface(), nil
	default:
		return source.Interface(), nil
	}
}

func externalPayload(value any) map[string]any {
	if payload, ok := externalizeValue(reflect.ValueOf(value)).(map[string]any); ok {
		return payload
	}
	return nil
}

func externalizeValue(value reflect.Value) any {
	for value.IsValid() && (value.Kind() == reflect.Interface || value.Kind() == reflect.Pointer) {
		if value.IsNil() {
			return nil
		}
		value = value.Elem()
	}
	if !value.IsValid() {
		return nil
	}

	switch value.Kind() {
	case reflect.Struct:
		payload := make(map[string]any, value.NumField())
		for i := 0; i < value.NumField(); i++ {
			field := value.Type().Field(i)
			if !field.IsExported() || field.Name == "RawData" {
				continue
			}
			fieldValue := value.Field(i)
			if fieldValue.CanInterface() {
				payload[snakeCase(field.Name)] = externalizeValue(fieldValue)
			}
		}
		if len(payload) == 0 {
			return value.Interface()
		}
		return payload
	case reflect.Slice, reflect.Array:
		if value.Kind() == reflect.Slice && value.IsNil() {
			return nil
		}
		payload := make([]any, value.Len())
		for i := 0; i < value.Len(); i++ {
			payload[i] = externalizeValue(value.Index(i))
		}
		return payload
	case reflect.Map:
		if value.IsNil() {
			return nil
		}
		return value.Interface()
	default:
		return value.Interface()
	}
}

func snakeCase(name string) string {
	if strings.HasSuffix(name, "IDs") {
		return snakeCase(name[:len(name)-1]) + "s"
	}
	var result strings.Builder
	result.Grow(len(name) + 4)
	for i := 0; i < len(name); i++ {
		character := name[i]
		if character >= 'A' && character <= 'Z' {
			if i > 0 {
				previous := name[i-1]
				nextIsLower := i+1 < len(name) && name[i+1] >= 'a' && name[i+1] <= 'z'
				previousIsLowerOrDigit := previous >= 'a' && previous <= 'z' || previous >= '0' && previous <= '9'
				previousIsUpper := previous >= 'A' && previous <= 'Z'
				if previousIsLowerOrDigit || previousIsUpper && nextIsLower {
					result.WriteByte('_')
				}
			}
			character += 'a' - 'A'
		}
		result.WriteByte(character)
	}
	return result.String()
}

func containsSecret(value reflect.Value, depth int) bool {
	if !value.IsValid() {
		return false
	}
	if value.Type() == reflect.TypeOf(flowsecret.Value{}) {
		return true
	}
	if depth >= 64 {
		return true
	}
	switch value.Kind() {
	case reflect.Interface, reflect.Pointer:
		return !value.IsNil() && containsSecret(value.Elem(), depth+1)
	case reflect.Map:
		if value.IsNil() {
			return false
		}
		iter := value.MapRange()
		for iter.Next() {
			if containsSecret(iter.Key(), depth+1) || containsSecret(iter.Value(), depth+1) {
				return true
			}
		}
	case reflect.Slice, reflect.Array:
		for i := 0; i < value.Len(); i++ {
			if containsSecret(value.Index(i), depth+1) {
				return true
			}
		}
	case reflect.Struct:
		for i := 0; i < value.NumField(); i++ {
			if containsSecret(value.Field(i), depth+1) {
				return true
			}
		}
	}
	return false
}
