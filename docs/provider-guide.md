# Adding a payment provider

## Capability-oriented design

A provider implements the root `payments.Provider` contract (`Name() string`) and whichever optional capability interfaces it supports:

- `CheckoutProvider` creates checkout sessions from provider-neutral, validated requests.
- `WebhookVerifier` verifies provider signatures over the exact raw request body and normalizes events.
- `SubscriptionProvider` retrieves, lists, updates, and schedules cancellation.
- `PaymentIntentProvider` lists safe, normalized payment summaries with a provider-neutral cursor.
- `PriceProvider` creates and retrieves catalog prices.
- `DiscountProvider` creates provider discount objects.

A provider can implement fewer capabilities than Stripe. Callers should type-assert or receive an explicit `ErrUnsupported`; they must not assume that all registered providers support every operation. The root `Registry` uses case-normalized, unique names and is concurrency-safe.

## Adapter rules

Keep provider SDKs, raw statuses, signature formats, parameter conversion, and pagination inside each adapter. Use per-instance credentials and clients; do not mutate SDK globals. Propagate `context.Context` to all network calls. Mutating calls should require and forward a caller-generated, stable idempotency key. Wrap remote failures in `ProviderError` with operation, HTTP status, safe request ID, and an explicit retry classification; never include API keys or full provider response bodies in the public error string.

Normalize equivalent events into stable `Event.Type` values and retain the provider's exact event name in `OriginalType`. Preserve provider-reported account identifiers in `ProviderAccountID` and capture identifiers in `CheckoutSession.CaptureIDs` when returned. These values are reconciliation evidence, not authorization: the host must compare them with its expected account and persisted attempt before fulfillment. Stripe's connected-account ID is taken from the signed event envelope and appears as `Event.ProviderAccountID`; it is not copied onto `Event.Checkout.ProviderAccountID`, and Stripe checkout creation does not populate that field. If an account ID is absent, bind the provider instance to its expected account in host configuration. Subscription item `Metadata` is copied from the provider Price when present. Stripe API subscription operations request the Price expansion; webhook normalization can expose only Price metadata included in the signed event payload and does not fetch additional data. `RawData` contains only the signature-verified provider object and is excluded from JSON serialization by default. Keep webhook verification separate from application event processing. A webhook-only Stripe installation can use `stripe.NewWebhookVerifier` without configuring an API key. Permanent callback validation failures should be distinguished from reconciliation failures so the handler returns HTTP 400 for the former and HTTP 500 for the latter. Never decide entitlements, order validity, or refunds inside an adapter.

The PayPal adapter creates one purchase unit, rejects create responses with multiple units, and requires exactly one unit in a capture response. On capture, `ClientReferenceID` is the unit's `custom_id` and remains empty when PayPal omits it; `CaptureIDs` contains each non-empty capture ID returned, regardless of status, while amount and payment-state calculations use only `COMPLETED` and `PENDING` captures. Hosts must treat a missing or mismatched reference as unmatched and reconcile every returned capture ID against the persisted attempt.

Adding these exported fields also expands the normalized JSON shape. Downstream Go code using unkeyed struct literals and consumers requiring an exact JSON shape must account for the compatibility change in the release.

Use integer minor-unit amounts and three-letter ASCII currency codes. Core validation checks the code's shape; each adapter must enforce its provider's supported-currency rules. Validate adapter requests before network access where the provider's rules are available locally. Tests should use an injected fake backend or `httptest.Server`, never live credentials. Cover successful response mapping, context cancellation, validation, idempotency-key forwarding, provider API errors, signature tampering, timestamp tolerance, and unknown event types.

## PayPal path

The `paypal/` package uses Orders v2 for one-time inline-price checkout and implements `CheckoutCaptureProvider` for capture after buyer approval. It does not expose subscription, reusable price, discount, or webhook-verification capabilities. Unsupported request fields return `ErrUnsupported`; they are not silently dropped. The adapter validates supported currencies and monetary precision locally and uses caller-supplied idempotency keys for create and capture.

Construct it with exactly one explicit environment, such as `paypal.New(paypal.Config{ClientID: ..., ClientSecret: ..., Sandbox: true})` for sandbox or `Live: true` for production. The zero value is rejected, so live credentials cannot silently select the production API. An injected HTTP client needs a finite timeout of at most two minutes; the adapter blocks redirects and checks standard transports for disabled TLS verification. Custom transports, roots, and proxies must preserve certificate verification and use trusted roots.

Pass the provider to `nexssflow.NewBundle(paypalProvider)`; the Flow bundle exposes `payments.checkout_create` and `payments.checkout_capture` only when the provider implements those capabilities. Validate the buyer's return against the application's persisted checkout attempt before capture, and reconcile the order ID, returned capture IDs, payee account ID when present, exact captured amount, currency, order reference, and attempt state against the trusted application quote before fulfillment. If PayPal omits its account ID, bind the provider instance to the expected account in host configuration. If `custom_id` is absent, the returned reference is empty and must not be treated as a match.
