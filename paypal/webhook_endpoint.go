package paypal

import (
	"context"
	"encoding/json"
	"net/http"

	"github.com/nexssp/kernel/xerr"
	payments "github.com/nexssp/payment"
)

const paypalWebhookScope = "https://uri.paypal.com/services/applications/webhooks"

type paypalWebhookEventType struct {
	Name string `json:"name"`
}

type createWebhookRequest struct {
	URL        string                   `json:"url"`
	EventTypes []paypalWebhookEventType `json:"event_types"`
}

type webhookResponse struct {
	ID         string                   `json:"id"`
	URL        string                   `json:"url"`
	EventTypes []paypalWebhookEventType `json:"event_types"`
}

// CreateWebhookEndpoint registers a PayPal webhook using the app's OAuth
// credentials. PayPal returns a webhook ID, not a shared signing secret.
func (provider *Provider) CreateWebhookEndpoint(ctx context.Context, request payments.CreateWebhookEndpointRequest) (payments.WebhookEndpoint, error) {
	if ctx == nil {
		return payments.WebhookEndpoint{}, xerr.BadRequest("payments: request context is required")
	}
	if err := payments.ValidateCreateWebhookEndpointRequest(request); err != nil {
		return payments.WebhookEndpoint{}, err
	}
	for _, event := range request.EnabledEvents {
		if event == "*" {
			return payments.WebhookEndpoint{}, xerr.Validation("payments: PayPal webhook event types must be explicit names", payments.ErrInvalidRequest)
		}
	}
	// PayPal recommends a UUID-sized request ID; its webhook creation reference
	// does not explicitly document idempotency support for this endpoint.
	if len(request.IdempotencyKey) > 38 {
		return payments.WebhookEndpoint{}, xerr.Validation("payments: PayPal webhook idempotency key must not exceed 38 characters", payments.ErrInvalidRequest)
	}

	payload := createWebhookRequest{URL: request.URL, EventTypes: make([]paypalWebhookEventType, len(request.EnabledEvents))}
	for index, event := range request.EnabledEvents {
		payload.EventTypes[index] = paypalWebhookEventType{Name: event}
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return payments.WebhookEndpoint{}, xerr.Internal("payments: PayPal webhook request cannot be encoded")
	}
	var response webhookResponse
	if err := provider.apiRequestWithScope(ctx, "create webhook endpoint", http.MethodPost, "/v1/notifications/webhooks", request.IdempotencyKey, paypalWebhookScope, body, &response); err != nil {
		return payments.WebhookEndpoint{}, err
	}
	if response.ID == "" || response.URL == "" {
		return payments.WebhookEndpoint{}, xerr.Internal("payments: PayPal returned an incomplete webhook endpoint")
	}
	events := make([]string, len(response.EventTypes))
	for index, event := range response.EventTypes {
		events[index] = event.Name
	}
	return payments.WebhookEndpoint{ID: response.ID, URL: response.URL, EnabledEvents: events}, nil
}

var _ payments.WebhookEndpointProvider = (*Provider)(nil)
