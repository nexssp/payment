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
	params := &stripego.SubscriptionParams{Expand: stripego.StringSlice([]string{"items.data.price"})}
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
		Expand:   stripego.StringSlice([]string{"data.items.data.price"}),
	}
	params.Context = ctx
	params.Limit = stripego.Int64(limit)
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
	if len(request.Expand) > 0 {
		params.Expand = stripego.StringSlice(request.Expand)
	}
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
		CancelAtPeriodEnd: subscription.CancelAtPeriodEnd,
		Metadata:          copyMetadata(subscription.Metadata),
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
