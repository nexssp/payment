package stripe

import (
	"context"

	"github.com/nexssp/kernel/xerr"
	payments "github.com/nexssp/payment"
	stripego "github.com/stripe/stripe-go/v81"
)

// CreateWebhookEndpoint registers a destination with Stripe. Store the returned
// SigningSecret securely; Stripe does not include it in later endpoint reads.
func (p *Provider) CreateWebhookEndpoint(ctx context.Context, request payments.CreateWebhookEndpointRequest) (payments.WebhookEndpoint, error) {
	if ctx == nil {
		return payments.WebhookEndpoint{}, contextError()
	}
	if err := payments.ValidateCreateWebhookEndpointRequest(request); err != nil {
		return payments.WebhookEndpoint{}, err
	}

	params := &stripego.WebhookEndpointParams{
		URL:           stripego.String(request.URL),
		EnabledEvents: stripego.StringSlice(append([]string(nil), request.EnabledEvents...)),
		APIVersion:    stripego.String(stripego.APIVersion),
	}
	params.Context = ctx
	params.SetIdempotencyKey(request.IdempotencyKey)

	created, err := p.webhookEndpoints.New(params)
	if err != nil {
		return payments.WebhookEndpoint{}, p.providerError("create webhook endpoint", err)
	}
	if created == nil || created.ID == "" || created.URL == "" || created.Secret == "" {
		return payments.WebhookEndpoint{}, xerr.Internal("payments: Stripe returned an incomplete webhook endpoint")
	}
	return payments.WebhookEndpoint{
		ID: created.ID, URL: created.URL,
		EnabledEvents: append([]string(nil), created.EnabledEvents...),
		SigningSecret: created.Secret,
	}, nil
}
