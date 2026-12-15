# Adding a payment provider

## Capability-oriented design

A provider implements the root `payments.Provider` contract (`Name() string`) and whichever optional capability interfaces it supports:

- `CheckoutProvider` creates checkout sessions from provider-neutral, validated requests.
- `WebhookVerifier` verifies provider signatures over the exact raw request body and normalizes events.
- `SubscriptionProvider` retrieves, lists, updates, and schedules cancellation.
- `PriceProvider` creates and retrieves catalog prices.
- `DiscountProvider` creates provider discount objects.

A provider can implement fewer capabilities than Stripe. Callers should type-assert or receive an explicit `ErrUnsupported`; they must not assume that all registered providers support every operation. The root `Registry` uses case-normalized, unique names and is concurrency-safe.

## Adapter rules

Keep provider SDKs, raw statuses, signature formats, parameter conversion, and pagination inside each adapter. Use per-instance credentials and clients; do not mutate SDK globals. Propagate `context.Context` to all network calls. Mutating calls should require and forward a caller-generated, stable idempotency key. Wrap remote failures in `ProviderError` with operation, HTTP status, safe request ID, and an explicit retry classification; never include API keys or full provider response bodies in the public error string.

Normalize equivalent events into stable `Event.Type` values and retain the provider's exact event name in `OriginalType`. `RawData` contains only the signature-verified provider object and is excluded from JSON serialization by default. Keep webhook verification separate from application event processing. Never decide entitlements, order validity, or refunds inside an adapter.

Use integer minor-unit amounts and three-letter ASCII currency codes. Core validation checks the code's shape; each adapter must enforce its provider's supported-currency rules. Validate adapter requests before network access where the provider's rules are available locally. Tests should use an injected fake backend or `httptest.Server`, never live credentials. Cover successful response mapping, context cancellation, validation, idempotency-key forwarding, provider API errors, signature tampering, timestamp tolerance, and unknown event types.

## PayPal path

The `paypal/` package uses Orders v2 for one-time inline-price checkout and implements `CheckoutCaptureProvider` for capture after buyer approval. It does not expose subscription, reusable price, discount, or webhook-verification capabilities. Unsupported request fields return `ErrUnsupported`; they are not silently dropped. The adapter validates supported currencies and monetary precision locally and uses caller-supplied idempotency keys for create and capture.

Construct it with exactly one explicit environment, such as `paypal.New(paypal.Config{ClientID: ..., ClientSecret: ..., Sandbox: true})` for sandbox or `Live: true` for production. The zero value is rejected, so live credentials cannot silently select the production API. An injected HTTP client needs a finite timeout of at most two minutes; the adapter blocks redirects and checks standard transports for disabled TLS verification. Custom transports, roots, and proxies must preserve certificate verification and use trusted roots.

Pass the provider to `nexssflow.NewBundle(paypalProvider)`; the Flow bundle exposes `payments.checkout_create` and `payments.checkout_capture` only when the provider implements those capabilities. Validate the buyer's return against the application's persisted checkout attempt before capture, and reconcile the exact captured amount, currency, merchant/account, order reference, and attempt state against the trusted application quote before fulfillment.
