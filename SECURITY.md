# Security

This library moves money-related provider plumbing; the application remains the security and business-policy boundary.

## Credentials and client data

- Keep Stripe secret and webhook-signing keys in the deployment secret manager or host environment. Never place them in source, NFlow literals, client code, URLs, logs, telemetry, or exception messages.
- `WebhookEndpoint.SigningSecret` is returned once for secure persistence. Its `fmt` and `slog` representations redact it, but JSON serialization intentionally retains it; never JSON-marshal the endpoint into logs or telemetry.
- Use server-side `sk_` or restricted `rk_` keys. The Stripe adapter binds a key to each SDK client and does not set a global key.
- Never treat browser-supplied amounts, Stripe Price IDs, customer IDs, tenant IDs, redirect URLs, or metadata as trusted. Authenticate the user, authorize the tenant, load a persisted quote/order, and use application-allowlisted redirect URLs before creating a session.
- Use integer minor units for inline prices. Do not use floating-point amounts. Prefer server-owned provider Price IDs for products managed in Stripe.

## Authorization, checkout, and fulfillment

- The Flow bundle exposes payment and administrative actions but does not authenticate callers or authorize tenants and provider objects. Mount them only in trusted flows or behind narrow host-owned actions that enforce per-operation authorization. Keep price/discount creation and subscription administration privileged.
- Authenticate the buyer and load the pending order from server-owned storage. Build amounts, currency, products, quantities, customer/provider IDs, metadata, and redirect URLs from trusted data; use exact application allowlists for success and cancel URLs. Treat metadata and `ClientReferenceID` as lookup hints, not authorization evidence.
- Persist each checkout attempt before the provider call and reuse its stable idempotency key on retries. Resolve provider IDs through tenant-owned records.
- Before capture or fulfillment, match the buyer return and provider order to the persisted attempt. Compare returned capture IDs, capture status, exact total in minor units, currency, provider account/payee ID when present, order reference, and current attempt state; bind the provider instance to the expected account when no ID is returned. A missing or mismatched reference is not a match. Apply reconciliation and fulfillment atomically. Quarantine mismatches and never fulfill from a redirect alone.
- Flow action results include the checkout URL as an ordinary string. Deliver it only to the authenticated buyer and configure host tracing/telemetry to omit or redact it and other sensitive payment data.

## Webhooks

- Enforce TLS and a request body limit at the edge and in `NewWebhookHandler`.
- Verify the exact raw request body and signature before parsing or processing. Keep the default timestamp tolerance unless operations require a documented change.
- `NewWebhookHandler` verifies and dispatches; it does not persist event IDs or provide exactly-once processing. In one durable transaction, claim each event ID, load the matching persisted attempt, verify `Event.ProviderAccountID` when present (and bind the verifier to the expected account when absent), tenant, `Event.LiveMode`, amount, currency, object IDs, and current state, then apply the allowed transition and mark the event processed. For Stripe, account identity is on the signed event envelope, not the nested checkout session.
- Return non-2xx when durable processing fails so the provider can retry. Make reconciliation idempotent. Do not grant access based on a success redirect or metadata alone.
- Handle delayed/asynchronous payment methods and out-of-order events according to their final provider state; checkout completion can precede settlement. Stripe's Flow option can reduce the default tolerance but cannot raise it above five minutes; durable deduplication is still required.

## Operations and observability

- Reuse the same idempotency key for retries of one logical mutation; create a new key for a new attempt.
- Respect request contexts and classify retries; do not blindly retry non-idempotent operations.
- PayPal requires an explicit environment: set exactly one of `Sandbox: true` or `Live: true`. An injected HTTP client must have a finite timeout no greater than two minutes. Standard transports are cloned and reject `InsecureSkipVerify`; custom RoundTrippers, custom root pools, and proxies must preserve certificate verification and use trusted roots. Redirects are not followed.
- Return sanitized errors to users. `ProviderError` retains an unwrap-able cause; keep diagnostic causes and request IDs in access-controlled operational logs.
- Log safe operation names, provider request IDs, and event IDs. Avoid raw bodies, signatures, checkout URLs, customer PII, payment methods, and provider response dumps.
- Keep PCI-sensitive card data out of this library and application servers; use provider-hosted checkout or provider-approved tokenization.

Report suspected vulnerabilities privately to the repository maintainers rather than opening a public issue with exploit details.
