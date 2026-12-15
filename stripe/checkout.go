package stripe

import (
	"context"
	"strings"
	"time"

	"github.com/nexssp/kernel/xerr"
	payments "github.com/nexssp/payment"
	stripego "github.com/stripe/stripe-go/v81"
)

func (p *Provider) CreateCheckoutSession(ctx context.Context, request payments.CheckoutRequest) (payments.CheckoutSession, error) {
	if ctx == nil {
		return payments.CheckoutSession{}, contextError()
	}
	if err := payments.ValidateCheckoutRequest(request); err != nil {
		return payments.CheckoutSession{}, err
	}
	params := &stripego.CheckoutSessionParams{
		Mode:                stripego.String(string(request.Mode)),
		SuccessURL:          stripego.String(request.SuccessURL),
		CancelURL:           stripego.String(request.CancelURL),
		Metadata:            copyMetadata(request.Metadata),
		AllowPromotionCodes: stripego.Bool(request.AllowPromotionCodes),
	}
	params.Context = ctx
	params.SetIdempotencyKey(request.IdempotencyKey)
	if request.ClientReferenceID != "" {
		params.ClientReferenceID = stripego.String(request.ClientReferenceID)
	}
	if request.CustomerID != "" {
		params.Customer = stripego.String(request.CustomerID)
	} else if request.CustomerEmail != "" {
		params.CustomerEmail = stripego.String(request.CustomerEmail)
	} else if request.CreateCustomerIfMissing && request.Mode == payments.CheckoutModePayment {
		params.CustomerCreation = stripego.String(string(stripego.CheckoutSessionCustomerCreationAlways))
	}
	if len(request.PaymentMethodTypes) > 0 {
		params.PaymentMethodTypes = make([]*string, 0, len(request.PaymentMethodTypes))
		for _, method := range request.PaymentMethodTypes {
			params.PaymentMethodTypes = append(params.PaymentMethodTypes, stripego.String(method))
		}
	}
	if request.Mode == payments.CheckoutModePayment && (request.PaymentIntent.Description != "" || len(request.PaymentIntent.Metadata) > 0) {
		params.PaymentIntentData = &stripego.CheckoutSessionPaymentIntentDataParams{
			Description: stripego.String(request.PaymentIntent.Description),
			Metadata:    copyMetadata(request.PaymentIntent.Metadata),
		}
	}
	if request.Mode == payments.CheckoutModeSubscription && (len(request.Subscription.Metadata) > 0 || request.Subscription.TrialPeriodDays > 0) {
		params.SubscriptionData = &stripego.CheckoutSessionSubscriptionDataParams{
			Metadata:        copyMetadata(request.Subscription.Metadata),
			TrialPeriodDays: stripego.Int64(request.Subscription.TrialPeriodDays),
		}
	}
	params.LineItems = make([]*stripego.CheckoutSessionLineItemParams, 0, len(request.LineItems))
	for _, item := range request.LineItems {
		lineItem := &stripego.CheckoutSessionLineItemParams{Quantity: stripego.Int64(item.Quantity)}
		if item.PriceID != "" {
			lineItem.Price = stripego.String(item.PriceID)
		} else {
			priceData := &stripego.CheckoutSessionLineItemPriceDataParams{
				Currency:   stripego.String(strings.ToLower(item.Currency)),
				UnitAmount: stripego.Int64(item.UnitAmountMinor),
				ProductData: &stripego.CheckoutSessionLineItemPriceDataProductDataParams{
					Name:        stripego.String(item.Name),
					Description: optionalString(item.Description),
				},
			}
			if item.RecurringInterval != "" {
				intervalCount := item.IntervalCount
				if intervalCount == 0 {
					intervalCount = 1
				}
				priceData.Recurring = &stripego.CheckoutSessionLineItemPriceDataRecurringParams{
					Interval:      stripego.String(string(item.RecurringInterval)),
					IntervalCount: stripego.Int64(intervalCount),
				}
			}
			lineItem.PriceData = priceData
		}
		params.LineItems = append(params.LineItems, lineItem)
	}
	created, err := p.sessions.New(params)
	if err != nil {
		return payments.CheckoutSession{}, p.providerError("create checkout session", err)
	}
	if created == nil || created.ID == "" || created.URL == "" {
		return payments.CheckoutSession{}, xerr.Internal("payments: Stripe returned an incomplete checkout session")
	}
	return mapCheckoutSession(created), nil
}

func optionalString(value string) *string {
	if value == "" {
		return nil
	}
	return stripego.String(value)
}

func mapCheckoutSession(session *stripego.CheckoutSession) payments.CheckoutSession {
	if session == nil {
		return payments.CheckoutSession{}
	}
	result := payments.CheckoutSession{
		ID: session.ID, URL: session.URL, Mode: payments.CheckoutMode(session.Mode),
		Status: string(session.Status), PaymentStatus: string(session.PaymentStatus),
		Currency: string(session.Currency), AmountTotalMinor: session.AmountTotal,
		ClientReferenceID: session.ClientReferenceID, Metadata: copyMetadata(session.Metadata),
	}
	if session.Customer != nil {
		result.CustomerID = session.Customer.ID
	}
	if session.Subscription != nil {
		result.SubscriptionID = session.Subscription.ID
	}
	if session.ExpiresAt > 0 {
		result.ExpiresAt = time.Unix(session.ExpiresAt, 0).UTC()
	}
	return result
}
