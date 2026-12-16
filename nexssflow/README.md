# `nexssflow`: payment actions for Flow

`nexssflow.Bundle(options)` is registered as the Flow extension for `@require github.com/nexssp/payment`. It provides typed `payments.*` actions and exports the optional [`nflows/payments.nflow`](nflows/payments.nflow) wrapper module. The package does not start an HTTP server, load a `.env` file, or own webhook reconciliation. It does not authenticate callers or authorize tenants; hosts must restrict its actions and redact checkout URLs from result traces.

## Credentials

The default factory reads Stripe's server secret from `STRIPE_SECRET_KEY` and the webhook signing secret from `STRIPE_WEBHOOK_SECRET`. Use `@require` options only to select environment variable names, for example:

```nflow
@require github.com/nexssp/payment {
  api_key_env: "BILLING_STRIPE_SECRET",
  webhook_secret_env: "BILLING_STRIPE_WEBHOOK_SECRET",
  webhook_tolerance: "5m"
}
```

Optional settings are `ignore_api_version_mismatch` (default `false`) and `webhook_tolerance` (a positive Go duration up to five minutes). Stripe's default tolerance is retained when unset; the option can only reduce it. Keep durable webhook-event deduplication even with signature verification. Store values in the host environment or a secret manager. Do not hardcode credentials in source, pass them as Flow arguments, or add them to traces. A missing/invalid Stripe key fails closed when an action runs.

Hosts that create provider instances themselves may call `nexssflow.NewBundle(provider)` and pass any implementation of the root `payments.Provider` contract. This keeps all actions bound to that provider; the webhook action's `provider` argument must match its name. For per-call webhook routing, register configured providers with `payments.NewRegistry(...)` and use `nexssflow.NewBundleWithRegistry(registry, defaultProviderName)`. Webhook creation resolves its `provider` argument from the registry on each call, while other actions remain bound to the named default provider. The conventional `@require` factory still constructs Stripe; registry-backed routing is configured by the Go host. Providers can implement supported optional capabilities; unsupported operations return `payments.ErrUnsupported`.

```go
registry, err := payments.NewRegistry(stripeProvider, paypalProvider)
if err != nil {
	return err
}
bundle := nexssflow.NewBundleWithRegistry(registry, "stripe")
```

## Actions

- `payments.checkout_create(request)` creates a checkout session from `payments.CheckoutRequest`.
- `payments.checkout_capture(id, idempotency_key)` captures a provider checkout after buyer approval when the provider supports capture.
- `payments.webhook_endpoint_create(provider, request)` creates a provider webhook destination through its API; `provider` is resolved from the registry when using `NewBundleWithRegistry`, and Stripe's returned signing secret is a typed Secret while PayPal returns its webhook ID.
- `payments.webhook_verify(payload, signature)` verifies and normalizes one raw webhook event.
- `payments.subscription_get(id)` and `payments.subscription_list(request)` read subscriptions.
- `payments.subscription_update(id, request)` updates supported subscription attributes.
- `payments.subscription_cancel(id, cancel_at_period_end, idempotency_key)` schedules or reverses end-of-period cancellation.
- `payments.price_create(request)`, `payments.price_get(id)`, and `payments.discount_create(request)` access the catalog.

The [runnable webhook registration fixture](../examples/nflow-webhook-endpoint.nflow) calls the shared action with `provider` separate from the provider API `request`. Supply a provider name and a request containing `url`, provider-specific `enabled_events`, and a stable `idempotency_key`; source the selector from trusted host/application configuration. Register configured Stripe and PayPal instances in the host registry; adding another provider requires implementing `WebhookEndpointProvider` and registering its instance, not a new Flow action or a change to Flow core. A macro is not the right routing mechanism: it expands source at compile time and cannot choose a runtime provider; the existing action plus registry lookup provides the runtime switch. The exported module also provides `payments.pipeline.payments_webhook_endpoint_create` with `provider` and `request` as separate input fields.

PayPal supports one-time Orders v2 checkout with inline prices and post-approval capture, plus API-based webhook endpoint creation using the webhook OAuth scope. Its adapter does not implement subscriptions, catalog prices, discounts, or webhook signature verification. PayPal returns a webhook ID rather than a signing secret, and endpoint-creation idempotency support is not confirmed by its API reference. Webhook creation has additional adapter validation: the idempotency key must be at most 38 characters and `enabled_events` must list explicit event names rather than `*`; the separate Orders v2 checkout path accepts keys up to 108 characters. Use `payments.checkout_capture` or `payments.pipeline.payments_checkout_capture` only after the application has validated the buyer's return and matched the order to its persisted checkout attempt; pass a stable capture idempotency key.

The public Go structs retain exported Go field names and have no JSON tags. The Flow adapter maps external `snake_case` fields (including nested fields such as `unit_amount_minor`) to those Go types and maps action results back to snake_case. Action arguments are `id`, `request`, `cancel_at_period_end`, and `idempotency_key` where applicable. Keys inside application metadata are preserved. The optional `customer_email` checkout argument, webhook `payload`, webhook `signature`, and Stripe's returned `signing_secret` use Flow's typed Secret boundary and are redacted in traces. The runner also redacts typed Secrets in its final output, so connect `signing_secret` to a Secret-aware sink in the same workflow or provision through the Go API when you need to persist it. The checkout request may include application metadata, so keep it free of credentials and unnecessary personal data. The application must still authenticate the caller and construct the checkout request from trusted persisted quote data. `payments.webhook_verify` requires non-empty payload and signature Secrets and caps the raw payload at 1 MiB. It only verifies the signature and returns a normalized event; it does not deduplicate, reconcile, grant entitlements, or acknowledge an HTTP webhook request.

For checkout with a customer email, use the exported input schema at the application pipeline boundary and pass the Secret explicitly to the action. Do not put the email in the ordinary checkout request:

```nflow
@include payments:nflows/payments.nflow AS payments

@pipeline create_checkout(checkout: payments.PaymentsCheckoutWithEmailInput)
  payments.checkout_create(request: (checkout.request), customer_email: (checkout.customer_email))
@end
pipeline.create_checkout
```

The secret does not need to be supplied when the application has no customer email; in that case the application can use the `payments.PaymentsCheckoutRequest` schema and `payments.pipeline.payments_checkout`. For webhook verification, use `payments.PaymentsWebhookInput` and pass both values explicitly to `payments.webhook_verify` in the same way.

For HTTP webhooks, mount `payments.NewWebhookHandler` in the host's HTTP server and implement an application-owned callback that durably deduplicates and reconciles the verified event. See the root [security guide](../SECURITY.md) and [provider guide](../docs/provider-guide.md).
