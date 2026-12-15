# KSeF integration boundary

The extraction target is provider plumbing currently in `actions/billing.go`, `actions/billing_checkout_credit.go`, `actions/billing_upgrade.go`, `actions/billing_subscription_cancel.go`, and `database/billing_checkout_attempt.go` in KSeF Nexss.

This module is a good fit for provider API plumbing at the checkout boundary, not a drop-in replacement for KSeF billing. The included PayPal adapter supports only one-time Orders v2 checkout and capture after buyer approval; it does not provide the subscription, catalog, discount, or webhook capabilities used by a fuller billing workflow. KSeF must keep its own persisted quotes and attempts, entitlement state, event reconciliation, and provider-specific upgrade rules.

## Move to `nexssp/payment`

- Stripe Checkout Session creation and response normalization.
- Stripe subscription retrieval, listing, updates, and cancel-at-period-end calls.
- Stripe Price and Coupon creation/retrieval where KSeF needs those operations.
- Stripe webhook signature verification, bounded raw-body handling, common event envelopes, provider error classification, and idempotency-key forwarding.

## Keep in KSeF

- PLN pricing and local product/plan catalog, feature tiers, tenant ownership, user authorization, billing attempt and order tables, durable event-ID deduplication, provider-event reconciliation, access/entitlement changes, grace periods, proration and upgrade policy, invoice/credit ledger, refunds and support policy.

## Integration shape

Construct the provider from deployment configuration and inject its capabilities into the billing service. For webhooks, route the bounded raw request through `payments.NewWebhookHandler`; the callback should transactionally claim/deduplicate the event ID, load the persisted KSeF billing attempt, compare expected tenant/amount/currency/provider identifiers, reconcile state, and only then return success. Preserve the existing persisted idempotency key for retries. Do not use metadata as the source of authority; it is a lookup hint that must agree with persisted state.

Use an application-owned quote to build `CheckoutRequest`; never accept amount, price ID, customer ID, or redirect URL directly from a browser request without server-side authorization and lookup. For asynchronous payment methods, do not finalize the order on `checkout.session.completed` alone; verify the normalized payment status and process the provider's async payment events as appropriate.

The migration should replace only the remote Stripe calls and signature/normalization code. Keep transaction boundaries, durable idempotency, database records, plan state transitions, and entitlement decisions in KSeF, then test the same event and retry cases against the application-owned integration.
