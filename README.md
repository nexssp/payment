# Nexss Payment

`github.com/nexssp/payment` is a reusable Go payments boundary for Go applications and Nexss Flow. It includes Stripe and PayPal adapters, with a provider-neutral core and capability interfaces so each adapter exposes only the operations it supports.

## Install

```sh
go get github.com/nexssp/payment@latest
git clone https://github.com/nexssp/payment.git
```

The root Go package remains named `payments`, so Go imports use that package name.

## What belongs here

This module owns provider API calls, normalized request/response types, provider errors, a concurrency-safe registry, and bounded webhook signature verification. Applications still own customer authorization, trusted product and price selection, orders and payment attempts, durable webhook-event deduplication, reconciliation, entitlement/plan rules, proration policy, refunds policy, and database schema. A verified webhook is not proof that an application order should be fulfilled: reconcile it against persisted, trusted state.

For the KSeF extraction boundary, see [the integration notes](docs/ksef-integration.md). Security requirements are in [SECURITY.md](SECURITY.md).

## Go quick start

```go
provider, err := stripe.New(stripe.Config{
    APIKey: os.Getenv("STRIPE_SECRET_KEY"),
})
if err != nil {
    return err
}

// order is already authenticated and loaded from the application's database.
session, err := provider.CreateCheckoutSession(ctx, payments.CheckoutRequest{
    Mode:              payments.CheckoutModePayment,
    SuccessURL:        "https://app.example/payments/success",
    CancelURL:         "https://app.example/payments/cancel",
    ClientReferenceID: order.ID,
    IdempotencyKey:    "checkout:" + order.AttemptID,
    LineItems: []payments.CheckoutLineItem{{
        PriceID: order.TrustedStripePriceID,
        Quantity: 1,
    }},
    Metadata: map[string]string{"order_id": order.ID},
})
if err != nil {
    return err
}
// Redirect the authenticated user to session.URL. Avoid persisting/logging it.
```

For inline one-time prices, use `Name`, `Currency`, and integer `UnitAmountMinor`; amounts are never floating point. Subscription checkout line items must either reference existing recurring Price IDs or include `RecurringInterval`. The application should persist the quote and attempt before creating the session and reuse the same idempotency key for retries of that attempt. A runnable-shaped example is in [`examples/go-checkout`](examples/go-checkout).

### Webhooks

```go
provider, err := stripe.New(stripe.Config{
    APIKey:        os.Getenv("STRIPE_SECRET_KEY"),
    WebhookSecret: os.Getenv("STRIPE_WEBHOOK_SECRET"),
})
if err != nil {
    return err
}
handler, err := payments.NewWebhookHandler(provider, reconcile, payments.WebhookHandlerConfig{
    MaxBodyBytes: 1 << 20,
})
if err != nil {
    return err
}
http.Handle("/webhooks/stripe", handler)
```

Create webhook destinations through the provider API instead of configuring them manually in a dashboard. Construct either a Stripe provider with its server-side API key or a PayPal provider with its client ID, client secret, and selected environment, then call the shared capability:

```go
var provisioner payments.WebhookEndpointProvider = stripeProvider // or paypalProvider
endpoint, err := provisioner.CreateWebhookEndpoint(ctx, payments.CreateWebhookEndpointRequest{
    URL: "https://example.com/webhooks/payments",
    EnabledEvents:  providerSpecificEventNames,
    IdempotencyKey: "payments-webhook-production-v1",
})
if err != nil {
    return err
}
persistEndpointID(endpoint.ID)
if endpoint.SigningSecret != "" { // Stripe only; persist securely and never log
    persistWebhookSigningSecret(endpoint.SigningSecret)
}
```

The Stripe secret API key or PayPal OAuth client credentials authorize creation; they are not the webhook verification material. Stripe returns a one-time `whsec_...` signing secret at creation, so securely persist it with the endpoint ID and do not create endpoints on every application startup. PayPal returns a webhook ID, not a shared signing secret; its signature-verification API requires that ID together with PayPal's transmission headers and event body. The PayPal adapter currently creates endpoints but does not implement signature verification. See [Stripe's create endpoint reference](https://docs.stripe.com/api/webhook_endpoints/create), [PayPal's create-webhook reference](https://developer.paypal.com/api/webhooks/v1/webhooks-post), and [PayPal's signature-verification reference](https://developer.paypal.com/api/webhooks/v1/definitions/verify_webhook_signature).

Use an application-generated stable idempotency key for provisioning retries. Stripe supports idempotent endpoint creation. PayPal's general API guidance says `PayPal-Request-Id` support varies by API, and the webhook-create reference does not document that header; deduplication for PayPal webhook creation is therefore not confirmed. See [PayPal's idempotency guidance](https://developer.paypal.com/api/rest/reference/idempotency).

PayPal webhook registration applies additional adapter validation: the idempotency key is limited to 38 characters and event names must be explicit (the `*` wildcard is rejected). These constraints are narrower than the shared request validator; PayPal Orders v2 checkout continues to use its separate 108-character key limit.

For webhook-only deployments that have a signing secret but no API key, construct `stripe.NewWebhookVerifier(stripe.WebhookConfig{WebhookSecret: ...})` and pass that verifier to the same handler. The handler reads the raw body within a configured bound and verifies the signature before invoking the app-owned callback. Callback validation errors classified by `xerr` as bad requests or validation failures return HTTP 400; set `IsPermanentError` to classify an application-specific permanent event error. Other callback errors return HTTP 500 so the provider can retry. The callback must durably deduplicate event IDs and reconcile the event against application records before acknowledging. Do not grant access from a browser redirect or merely from a `checkout.session.completed` event; delayed payment methods need their corresponding asynchronous success/failure events.

### Provider extension

Implement only the capability interfaces your provider supports: `CheckoutProvider`, `CheckoutCaptureProvider`, `WebhookVerifier`, `WebhookEndpointProvider`, `SubscriptionProvider`, `PaymentIntentProvider`, `PriceProvider`, and `DiscountProvider`. `PaymentIntentProvider` returns normalized payment summaries without client secrets. Embed `Provider` for the stable provider name and return provider-neutral models. Register adapters through `payments.NewRegistry` or pass one directly to a host integration. Keep provider-specific raw payloads inside adapters; preserve `Event.OriginalType` and verified `RawData` for app-owned reconciliation. See [provider development](docs/provider-guide.md).

### PayPal one-time checkout

The `paypal` package uses Orders v2 for one-time payment checkout with inline line-item quotes. Select exactly one environment with `Sandbox: true` or `Live: true`; the zero-value environment is rejected. It returns a buyer-approval URL; after validating the return against the application's persisted checkout attempt, capture the approved order with a stable capture idempotency key through `CheckoutCaptureProvider`. Reconcile the provider's captured amount and currency against the trusted application quote before fulfillment. PayPal supports webhook endpoint creation but not subscriptions, reusable Price IDs, discounts, or webhook signature verification in this adapter. Unsupported checkout fields return `ErrUnsupported` instead of being silently discarded. Use `nexssflow.NewBundle(paypalProvider)` to expose its supported actions to Flow.

## Nexss Flow

The `nexssflow` package offers typed actions and an importable module. `@require` options select environment variable names, never secret values. By default the bundle reads `STRIPE_SECRET_KEY` and, when webhook verification is used, `STRIPE_WEBHOOK_SECRET`; it does not load `.env` files. Hosts that construct providers themselves can use `nexssflow.NewBundle(provider)` for a fixed provider, or register several configured providers and use `nexssflow.NewBundleWithRegistry(registry, defaultProviderName)` for per-call webhook endpoint routing. The latter still binds all non-webhook actions to the explicit default provider.

Public Go structs keep exported Go field names and have no JSON tags. At the Flow boundary, schemas and action payloads use `snake_case` fields such as `success_url`, `price_id`, and `unit_amount_minor`; the adapter maps them to the Go API and returns snake_case result maps. Keys inside application metadata are preserved as supplied.

```nflow
@require github.com/nexssp/payment

# `request` must be constructed from authenticated application state.
payments.checkout_create(request: .request)
```

For an explicit environment variable mapping:

```nflow
@require github.com/nexssp/payment {
  api_key_env: "BILLING_STRIPE_SECRET",
  webhook_secret_env: "BILLING_STRIPE_WEBHOOK_SECRET"
}
```

The bundle exposes `payments.checkout_create`, `payments.checkout_capture`, `payments.webhook_endpoint_create(provider, request)`, `payments.webhook_verify`, `payments.subscription_get`, `payments.subscription_list`, `payments.subscription_update`, `payments.subscription_cancel`, `payments.price_create`, `payments.price_get`, and `payments.discount_create`. For registry-backed routing, configure each provider instance in Go and pass the registered provider name separately from the API request; treat that selector as trusted provisioning configuration. A macro is not needed because provider selection is runtime behavior already supported by the action adapter and registry. The bundle does not authenticate callers, authorize tenants, own HTTP listeners, or reconcile webhooks. The host must restrict these actions to trusted workflows and redact checkout URLs from result tracing. See [`nexssflow`](nexssflow/README.md) and [the security guide](SECURITY.md) for host requirements.

## Build and test

The Stripe adapter is a separate package in this module:

```sh
go test ./...
go vet ./...
go test -race ./...
```

The repository CI runs formatting, build, vet, lint, race-enabled tests, and a vulnerability scan with pinned action and scanner versions. Stripe calls use instance-bound SDK clients and never set the process-global `stripe.Key`.
