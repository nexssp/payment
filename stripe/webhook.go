package stripe

import (
	"encoding/json"
	"time"

	"github.com/nexssp/kernel/xerr"
	payments "github.com/nexssp/payment"
	stripego "github.com/stripe/stripe-go/v81"
	"github.com/stripe/stripe-go/v81/webhook"
)

const SignatureHeader = "Stripe-Signature"

func (p *Provider) SignatureHeader() string { return SignatureHeader }

func (p *Provider) VerifyWebhook(payload []byte, signature string) (payments.Event, error) {
	return verifyWebhook(payload, signature, p.webhookSecret, p.webhookTolerance, p.ignoreAPIVersionMismatch)
}

func verifyWebhook(payload []byte, signature, secret string, tolerance time.Duration, ignoreAPIVersionMismatch bool) (payments.Event, error) {
	if secret == "" {
		return payments.Event{}, xerr.Unavailable("payments: Stripe webhook signing secret is required", payments.ErrNotConfigured)
	}
	if len(payload) == 0 || signature == "" {
		return payments.Event{}, xerr.Validation("payments: webhook payload and signature are required", payments.ErrInvalidWebhook)
	}
	if tolerance == 0 {
		tolerance = webhook.DefaultTolerance
	}
	event, err := webhook.ConstructEventWithOptions(payload, signature, secret, webhook.ConstructEventOptions{
		Tolerance: tolerance, IgnoreAPIVersionMismatch: ignoreAPIVersionMismatch,
	})
	if err != nil {
		return payments.Event{}, xerr.Validation("payments: Stripe signature or event payload is invalid", payments.ErrInvalidWebhook)
	}
	if event.ID == "" || event.Data == nil || len(event.Data.Raw) == 0 {
		return payments.Event{}, xerr.Validation("payments: Stripe event is missing its ID or object data", payments.ErrInvalidWebhook)
	}
	result := payments.Event{
		Provider: payments.ProviderStripe, ProviderAccountID: event.Account,
		ID: event.ID, Type: normalizeEventType(string(event.Type)),
		OriginalType: string(event.Type), LiveMode: event.Livemode,
		RawData: append([]byte(nil), event.Data.Raw...),
	}
	if event.Created > 0 {
		result.CreatedAt = time.Unix(event.Created, 0).UTC()
	}
	var object struct {
		ID       string
		Object   string
		Customer json.RawMessage
		Metadata map[string]string
	}
	if err := json.Unmarshal(event.Data.Raw, &object); err != nil {
		return payments.Event{}, xerr.Validation("payments: Stripe event object is malformed", payments.ErrInvalidWebhook)
	}
	result.ObjectType = object.Object
	result.ObjectID = object.ID
	result.CustomerID = stripeObjectID(object.Customer)
	result.Metadata = copyMetadata(object.Metadata)
	switch string(event.Type) {
	case "checkout.session.completed", "checkout.session.async_payment_succeeded", "checkout.session.async_payment_failed", "checkout.session.expired":
		var session stripego.CheckoutSession
		if err := json.Unmarshal(event.Data.Raw, &session); err != nil {
			return payments.Event{}, xerr.Validation("payments: Stripe checkout session is malformed", payments.ErrInvalidWebhook)
		}
		result.Checkout = ptrCheckoutSession(mapCheckoutSession(&session))
		result.ObjectType = "checkout.session"
		result.ObjectID = session.ID
		result.CustomerID = ""
		if session.Customer != nil {
			result.CustomerID = session.Customer.ID
		}
		result.Metadata = copyMetadata(session.Metadata)
	case "customer.subscription.created", "customer.subscription.updated", "customer.subscription.pending_update_applied", "customer.subscription.deleted":
		var subscription stripego.Subscription
		if err := json.Unmarshal(event.Data.Raw, &subscription); err != nil {
			return payments.Event{}, xerr.Validation("payments: Stripe subscription is malformed", payments.ErrInvalidWebhook)
		}
		result.Subscription = ptrSubscription(mapSubscription(&subscription))
		result.ObjectType = "subscription"
		result.ObjectID = subscription.ID
		result.CustomerID = ""
		if subscription.Customer != nil {
			result.CustomerID = subscription.Customer.ID
		}
		result.Metadata = copyMetadata(subscription.Metadata)
	}
	return result, nil
}

func normalizeEventType(original string) string {
	switch original {
	case "checkout.session.completed":
		return "checkout.completed"
	case "checkout.session.async_payment_succeeded":
		return "checkout.async_succeeded"
	case "checkout.session.async_payment_failed":
		return "checkout.async_failed"
	case "checkout.session.expired":
		return "checkout.expired"
	case "customer.subscription.created":
		return "subscription.created"
	case "customer.subscription.updated", "customer.subscription.pending_update_applied":
		return "subscription.updated"
	case "customer.subscription.deleted":
		return "subscription.deleted"
	case "payment_intent.succeeded":
		return "payment.succeeded"
	case "payment_intent.payment_failed":
		return "payment.failed"
	case "invoice.paid":
		return "invoice.paid"
	case "invoice.payment_failed":
		return "invoice.payment_failed"
	default:
		return "provider.event"
	}
}

func stripeObjectID(raw json.RawMessage) string {
	if len(raw) == 0 || string(raw) == "null" {
		return ""
	}
	var id string
	if err := json.Unmarshal(raw, &id); err == nil {
		return id
	}
	var object struct {
		ID string
	}
	if err := json.Unmarshal(raw, &object); err != nil {
		return ""
	}
	return object.ID
}

func ptrCheckoutSession(value payments.CheckoutSession) *payments.CheckoutSession { return &value }
func ptrSubscription(value payments.Subscription) *payments.Subscription          { return &value }
