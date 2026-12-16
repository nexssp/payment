// Package stripe implements payment capabilities using Stripe's Go SDK. Each
// Provider uses its own API key and leaves stripe.Key unchanged.
package stripe

import (
	"errors"
	"strings"
	"time"

	"github.com/nexssp/kernel/xerr"
	payments "github.com/nexssp/payment"
	stripego "github.com/stripe/stripe-go/v81"
	"github.com/stripe/stripe-go/v81/checkout/session"
	"github.com/stripe/stripe-go/v81/coupon"
	"github.com/stripe/stripe-go/v81/paymentintent"
	"github.com/stripe/stripe-go/v81/price"
	"github.com/stripe/stripe-go/v81/subscription"
	"github.com/stripe/stripe-go/v81/webhookendpoint"
)

const maxWebhookTolerance = 5 * time.Minute

// Config contains credentials and transport options for a Stripe account.
// WebhookSecret is optional when the process only creates provider-side objects;
// webhook verification fails closed until one is configured.
type Config struct {
	APIKey                   string
	WebhookSecret            string
	WebhookTolerance         time.Duration
	IgnoreAPIVersionMismatch bool
	Backend                  stripego.Backend
}

// Provider implements checkout, webhooks, subscription and catalog capabilities.
type Provider struct {
	apiKey                   string
	webhookSecret            string
	webhookTolerance         time.Duration
	ignoreAPIVersionMismatch bool
	sessions                 session.Client
	webhookEndpoints         webhookendpoint.Client
	paymentIntents           paymentintent.Client
	subscriptions            subscription.Client
	prices                   price.Client
	coupons                  coupon.Client
}

func New(config Config) (*Provider, error) {
	apiKey := strings.TrimSpace(config.APIKey)
	if apiKey == "" || strings.ContainsAny(apiKey, " \t\r\n\x00") || (!strings.HasPrefix(apiKey, "sk_") && !strings.HasPrefix(apiKey, "rk_")) {
		return nil, xerr.Validation("payments: Stripe API key must be a server-side sk_ or rk_ key", payments.ErrNotConfigured)
	}
	if config.WebhookSecret != "" && (strings.TrimSpace(config.WebhookSecret) != config.WebhookSecret || strings.ContainsAny(config.WebhookSecret, "\r\n\x00")) {
		return nil, xerr.Validation("payments: Stripe webhook signing secret is invalid", payments.ErrNotConfigured)
	}
	if err := validateWebhookTolerance(config.WebhookTolerance); err != nil {
		return nil, err
	}
	backend := config.Backend
	if backend == nil {
		backend = stripego.GetBackend(stripego.APIBackend)
	}
	if backend == nil {
		return nil, xerr.Unavailable("payments: Stripe API backend is unavailable")
	}
	return &Provider{
		apiKey:                   apiKey,
		webhookSecret:            config.WebhookSecret,
		webhookTolerance:         config.WebhookTolerance,
		ignoreAPIVersionMismatch: config.IgnoreAPIVersionMismatch,
		sessions:                 session.Client{B: backend, Key: apiKey},
		webhookEndpoints:         webhookendpoint.Client{B: backend, Key: apiKey},
		paymentIntents:           paymentintent.Client{B: backend, Key: apiKey},
		subscriptions:            subscription.Client{B: backend, Key: apiKey},
		prices:                   price.Client{B: backend, Key: apiKey},
		coupons:                  coupon.Client{B: backend, Key: apiKey},
	}, nil
}

func (p *Provider) Name() string { return payments.ProviderStripe }

func (p *Provider) providerError(operation string, err error) error {
	if err == nil {
		return nil
	}
	var stripeError *stripego.Error
	var statusCode int
	var requestID string
	if errors.As(err, &stripeError) && stripeError != nil {
		statusCode = stripeError.HTTPStatusCode
		requestID = stripeError.RequestID
	}
	retryable := statusCode == 0 || statusCode == 408 || statusCode == 429 || statusCode >= 500
	kind := xerr.KindUnavailable
	switch statusCode {
	case 400:
		kind = xerr.KindBadRequest
	case 401:
		kind = xerr.KindUnauthorized
	case 403:
		kind = xerr.KindForbidden
	case 404:
		kind = xerr.KindNotFound
	case 408:
		kind = xerr.KindTimeout
	case 409:
		kind = xerr.KindConflict
	case 422:
		kind = xerr.KindValidation
	case 429:
		kind = xerr.KindTooManyRequests
	default:
		if statusCode >= 400 && statusCode < 500 {
			kind = xerr.KindBadRequest
		}
	}
	return &payments.ProviderError{
		Provider: payments.ProviderStripe, Operation: operation,
		StatusCode: statusCode, RequestID: requestID, Retryable: retryable, Kind: kind, Cause: err,
	}
}

func contextError() error {
	return xerr.BadRequest("payments: request context is required")
}

func copyMetadata(source map[string]string) map[string]string {
	if len(source) == 0 {
		return nil
	}
	result := make(map[string]string, len(source))
	for key, value := range source {
		result[key] = value
	}
	return result
}

var (
	_ payments.WebhookEndpointProvider = (*Provider)(nil)
	_ payments.CheckoutProvider        = (*Provider)(nil)
	_ payments.WebhookVerifier         = (*Provider)(nil)
	_ payments.SubscriptionProvider    = (*Provider)(nil)
	_ payments.PaymentIntentProvider   = (*Provider)(nil)
	_ payments.PriceProvider           = (*Provider)(nil)
	_ payments.DiscountProvider        = (*Provider)(nil)
)
