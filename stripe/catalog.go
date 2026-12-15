package stripe

import (
	"context"
	"strings"

	"github.com/nexssp/kernel/xerr"
	payments "github.com/nexssp/payment"
	stripego "github.com/stripe/stripe-go/v81"
)

func (p *Provider) CreatePrice(ctx context.Context, request payments.CreatePriceRequest) (payments.Price, error) {
	if ctx == nil {
		return payments.Price{}, contextError()
	}
	if err := payments.ValidateCreatePriceRequest(request); err != nil {
		return payments.Price{}, err
	}
	params := &stripego.PriceParams{
		Currency:   stripego.String(strings.ToLower(request.Currency)),
		UnitAmount: stripego.Int64(request.UnitAmountMinor),
		Metadata:   copyMetadata(request.Metadata),
	}
	params.Context = ctx
	params.SetIdempotencyKey(request.IdempotencyKey)
	if request.ProductID != "" {
		params.Product = stripego.String(request.ProductID)
	} else {
		params.ProductData = &stripego.PriceProductDataParams{
			Name:     stripego.String(request.ProductName),
			Metadata: copyMetadata(request.ProductMetadata),
		}
	}
	if request.RecurringInterval != "" {
		intervalCount := request.IntervalCount
		if intervalCount == 0 {
			intervalCount = 1
		}
		params.Recurring = &stripego.PriceRecurringParams{
			Interval:      stripego.String(string(request.RecurringInterval)),
			IntervalCount: stripego.Int64(intervalCount),
		}
	}
	created, err := p.prices.New(params)
	if err != nil {
		return payments.Price{}, p.providerError("create price", err)
	}
	if created == nil || created.ID == "" {
		return payments.Price{}, xerr.Internal("payments: Stripe returned an incomplete price")
	}
	return mapPrice(created), nil
}

func (p *Provider) GetPrice(ctx context.Context, id string) (payments.Price, error) {
	if ctx == nil {
		return payments.Price{}, contextError()
	}
	if id == "" {
		return payments.Price{}, xerr.Validation("payments: price ID is required", payments.ErrInvalidRequest)
	}
	params := &stripego.PriceParams{}
	params.Context = ctx
	result, err := p.prices.Get(id, params)
	if err != nil {
		return payments.Price{}, p.providerError("retrieve price", err)
	}
	if result == nil || result.ID == "" {
		return payments.Price{}, xerr.Internal("payments: Stripe returned an incomplete price")
	}
	return mapPrice(result), nil
}

func (p *Provider) CreateDiscount(ctx context.Context, request payments.CreateDiscountRequest) (payments.Discount, error) {
	if ctx == nil {
		return payments.Discount{}, contextError()
	}
	if err := payments.ValidateCreateDiscountRequest(request); err != nil {
		return payments.Discount{}, err
	}
	params := &stripego.CouponParams{
		AmountOff: stripego.Int64(request.AmountOffMinor),
		Currency:  stripego.String(strings.ToLower(request.Currency)),
		Duration:  stripego.String(string(request.Duration)),
		Metadata:  copyMetadata(request.Metadata),
	}
	params.Context = ctx
	params.SetIdempotencyKey(request.IdempotencyKey)
	if request.DurationMonths > 0 {
		params.DurationInMonths = stripego.Int64(request.DurationMonths)
	}
	if request.Name != "" {
		params.Name = stripego.String(request.Name)
	}
	created, err := p.coupons.New(params)
	if err != nil {
		return payments.Discount{}, p.providerError("create discount", err)
	}
	if created == nil || created.ID == "" {
		return payments.Discount{}, xerr.Internal("payments: Stripe returned an incomplete discount")
	}
	return mapDiscount(created), nil
}

func mapPrice(price *stripego.Price) payments.Price {
	result := payments.Price{
		ID: price.ID, Active: price.Active, Currency: string(price.Currency),
		UnitAmountMinor: price.UnitAmount, Metadata: copyMetadata(price.Metadata),
	}
	if price.Product != nil {
		result.ProductID = price.Product.ID
	}
	if price.Recurring != nil {
		result.RecurringInterval = payments.BillingInterval(price.Recurring.Interval)
		result.IntervalCount = price.Recurring.IntervalCount
	}
	return result
}

func mapDiscount(discount *stripego.Coupon) payments.Discount {
	if discount == nil {
		return payments.Discount{}
	}
	return payments.Discount{
		ID: discount.ID, AmountOffMinor: discount.AmountOff,
		Currency: string(discount.Currency), Duration: payments.DiscountDuration(discount.Duration),
		DurationMonths: discount.DurationInMonths, Name: discount.Name,
		Metadata: copyMetadata(discount.Metadata),
	}
}
