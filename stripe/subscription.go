package stripe

import (
	"context"
	"time"

	"github.com/nexssp/kernel/xerr"
	payments "github.com/nexssp/payment"
	stripego "github.com/stripe/stripe-go/v81"
)

func (p *Provider) GetSubscription(ctx context.Context, id string) (payments.Subscription, error) {
	if ctx == nil {
		return payments.Subscription{}, contextError()
	}
	if id == "" {
		return payments.Subscription{}, xerr.Validation("payments: subscription ID is required", payments.ErrInvalidRequest)
	}
	params := &stripego.SubscriptionParams{Expand: stripego.StringSlice(expandWithDefaults(nil, "items.data.price", "latest_invoice", "discounts"))}
	params.Context = ctx
	result, err := p.subscriptions.Get(id, params)
	if err != nil {
		return payments.Subscription{}, p.providerError("retrieve subscription", err)
	}
	if result == nil || result.ID == "" {
		return payments.Subscription{}, xerr.Internal("payments: Stripe returned an incomplete subscription")
	}
	return mapSubscription(result), nil
}

func (p *Provider) ListSubscriptions(ctx context.Context, request payments.ListSubscriptionsRequest) (payments.ListSubscriptionsResult, error) {
	if ctx == nil {
		return payments.ListSubscriptionsResult{}, contextError()
	}
	if request.CustomerID == "" {
		return payments.ListSubscriptionsResult{}, xerr.Validation("payments: CustomerID is required", payments.ErrInvalidRequest)
	}
	limit := request.Limit
	if limit == 0 {
		limit = 100
	}
	if limit < 1 || limit > 100 {
		return payments.ListSubscriptionsResult{}, xerr.Validation("payments: subscription list limit must be between 1 and 100", payments.ErrInvalidRequest)
	}
	params := &stripego.SubscriptionListParams{
		Customer: stripego.String(request.CustomerID),
		Expand:   stripego.StringSlice(expandWithDefaults(nil, "data.items.data.price", "data.latest_invoice", "data.discounts")),
	}
	params.Context = ctx
	params.Limit = stripego.Int64(limit)
	params.Single = true
	if request.Status != "" {
		params.Status = stripego.String(request.Status)
	}
	if request.StartingAfter != "" {
		params.StartingAfter = stripego.String(request.StartingAfter)
	}
	iterator := p.subscriptions.List(params)
	result := payments.ListSubscriptionsResult{Data: make([]payments.Subscription, 0, limit)}
	for iterator.Next() {
		result.Data = append(result.Data, mapSubscription(iterator.Subscription()))
	}
	if err := iterator.Err(); err != nil {
		return payments.ListSubscriptionsResult{}, p.providerError("list subscriptions", err)
	}
	list := iterator.SubscriptionList()
	if list != nil {
		result.HasMore = list.HasMore
	}
	return result, nil
}

func (p *Provider) UpdateSubscription(ctx context.Context, id string, request payments.UpdateSubscriptionRequest) (payments.Subscription, error) {
	if ctx == nil {
		return payments.Subscription{}, contextError()
	}
	if id == "" {
		return payments.Subscription{}, xerr.Validation("payments: subscription ID is required", payments.ErrInvalidRequest)
	}
	if err := payments.ValidateUpdateSubscriptionRequest(request); err != nil {
		return payments.Subscription{}, err
	}
	params := &stripego.SubscriptionParams{}
	params.Context = ctx
	params.SetIdempotencyKey(request.IdempotencyKey)
	if request.CancelAtPeriodEnd != nil {
		params.CancelAtPeriodEnd = stripego.Bool(*request.CancelAtPeriodEnd)
	}
	if request.ProrationBehavior != "" {
		params.ProrationBehavior = stripego.String(request.ProrationBehavior)
	}
	if request.PaymentBehavior != "" {
		params.PaymentBehavior = stripego.String(request.PaymentBehavior)
	}
	if request.BillingCycleAnchor == "now" {
		params.BillingCycleAnchorNow = stripego.Bool(true)
	}
	if len(request.Metadata) > 0 {
		params.Metadata = copyMetadata(request.Metadata)
	}
	params.Expand = stripego.StringSlice(expandWithDefaults(request.Expand, "items.data.price", "latest_invoice", "discounts"))
	for _, item := range request.Items {
		change := &stripego.SubscriptionItemsParams{}
		if item.ItemID != "" {
			change.ID = stripego.String(item.ItemID)
		}
		if item.PriceID != "" {
			change.Price = stripego.String(item.PriceID)
		}
		if item.Quantity > 0 {
			change.Quantity = stripego.Int64(item.Quantity)
		}
		params.Items = append(params.Items, change)
	}
	for _, discountID := range request.DiscountIDs {
		params.Discounts = append(params.Discounts, &stripego.SubscriptionDiscountParams{Coupon: stripego.String(discountID)})
	}
	updated, err := p.subscriptions.Update(id, params)
	if err != nil {
		return payments.Subscription{}, p.providerError("update subscription", err)
	}
	if updated == nil || updated.ID == "" {
		return payments.Subscription{}, xerr.Internal("payments: Stripe returned an incomplete updated subscription")
	}
	return mapSubscription(updated), nil
}

func (p *Provider) SetCancelAtPeriodEnd(ctx context.Context, id string, cancel bool, idempotencyKey string) (payments.Subscription, error) {
	return p.UpdateSubscription(ctx, id, payments.UpdateSubscriptionRequest{
		CancelAtPeriodEnd: &cancel,
		IdempotencyKey:    idempotencyKey,
	})
}

func mapSubscription(subscription *stripego.Subscription) payments.Subscription {
	if subscription == nil {
		return payments.Subscription{}
	}
	result := payments.Subscription{
		ID: subscription.ID, Status: string(subscription.Status),
		CollectionMethod:  string(subscription.CollectionMethod),
		CancelAtPeriodEnd: subscription.CancelAtPeriodEnd,
		HasPendingUpdate:  subscription.PendingUpdate != nil,
		Metadata:          copyMetadata(subscription.Metadata),
		DiscountIDs:       mapSubscriptionDiscountIDs(subscription),
	}
	if subscription.LatestInvoice != nil {
		result.LatestInvoice = &payments.Invoice{
			ID: subscription.LatestInvoice.ID, Status: string(subscription.LatestInvoice.Status),
			HostedInvoiceURL: subscription.LatestInvoice.HostedInvoiceURL,
		}
	}
	if subscription.Customer != nil {
		result.CustomerID = subscription.Customer.ID
	}
	if subscription.CurrentPeriodStart > 0 {
		result.CurrentPeriodStart = time.Unix(subscription.CurrentPeriodStart, 0).UTC()
	}
	if subscription.CurrentPeriodEnd > 0 {
		result.CurrentPeriodEnd = time.Unix(subscription.CurrentPeriodEnd, 0).UTC()
	}
	if subscription.Items != nil {
		result.Items = make([]payments.SubscriptionItem, 0, len(subscription.Items.Data))
		for _, item := range subscription.Items.Data {
			if item == nil {
				continue
			}
			normalized := payments.SubscriptionItem{ID: item.ID, Quantity: item.Quantity}
			if item.Price != nil {
				normalized.PriceID = item.Price.ID
				normalized.Metadata = copyMetadata(item.Price.Metadata)
				normalized.Currency = string(item.Price.Currency)
				normalized.UnitAmountMinor = item.Price.UnitAmount
				if item.Price.Recurring != nil {
					normalized.RecurringInterval = payments.BillingInterval(item.Price.Recurring.Interval)
					normalized.IntervalCount = item.Price.Recurring.IntervalCount
				}
			}
			result.Items = append(result.Items, normalized)
		}
	}
	return result
}

func mapSubscriptionDiscountIDs(subscription *stripego.Subscription) []string {
	if subscription == nil {
		return nil
	}
	ids := make([]string, 0, len(subscription.Discounts)+1)
	seen := make(map[string]struct{}, len(subscription.Discounts)+1)
	appendID := func(discount *stripego.Discount) {
		if discount == nil || discount.Coupon == nil || discount.Coupon.ID == "" {
			return
		}
		couponID := discount.Coupon.ID
		if _, ok := seen[couponID]; ok {
			return
		}
		seen[couponID] = struct{}{}
		ids = append(ids, couponID)
	}
	appendID(subscription.Discount)
	for _, discount := range subscription.Discounts {
		appendID(discount)
	}
	if len(ids) == 0 {
		return nil
	}
	return ids
}

func expandWithDefaults(expansions []string, defaults ...string) []string {
	result := make([]string, 0, len(defaults)+len(expansions))
	seen := make(map[string]struct{}, len(defaults)+len(expansions))
	appendExpansion := func(value string) {
		if value == "" {
			return
		}
		if _, ok := seen[value]; ok {
			return
		}
		seen[value] = struct{}{}
		result = append(result, value)
	}
	for _, value := range defaults {
		appendExpansion(value)
	}
	for _, value := range expansions {
		appendExpansion(value)
	}
	return result
}
