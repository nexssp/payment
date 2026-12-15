package stripe

import (
	"context"
	"strings"
	"time"

	"github.com/nexssp/kernel/xerr"
	payments "github.com/nexssp/payment"
	stripego "github.com/stripe/stripe-go/v81"
)

func (p *Provider) ListPaymentIntents(ctx context.Context, request payments.ListPaymentIntentsRequest) (payments.ListPaymentIntentsResult, error) {
	if ctx == nil {
		return payments.ListPaymentIntentsResult{}, contextError()
	}
	limit := request.Limit
	if limit == 0 {
		limit = 100
	}
	if limit < 1 || limit > 100 {
		return payments.ListPaymentIntentsResult{}, xerr.Validation("payments: PaymentIntent list limit must be between 1 and 100", payments.ErrInvalidRequest)
	}
	if request.StartingAfter != "" && strings.TrimSpace(request.StartingAfter) != request.StartingAfter {
		return payments.ListPaymentIntentsResult{}, xerr.Validation("payments: StartingAfter must not have surrounding whitespace", payments.ErrInvalidRequest)
	}

	params := &stripego.PaymentIntentListParams{}
	params.Context = ctx
	params.Limit = stripego.Int64(limit)
	params.Single = true
	if request.StartingAfter != "" {
		params.StartingAfter = stripego.String(request.StartingAfter)
	}

	iterator := p.paymentIntents.List(params)
	result := payments.ListPaymentIntentsResult{Data: make([]payments.PaymentIntent, 0, limit)}
	for iterator.Next() {
		intent := iterator.PaymentIntent()
		if intent == nil || intent.ID == "" {
			return payments.ListPaymentIntentsResult{}, xerr.Internal("payments: Stripe returned a PaymentIntent without an ID")
		}
		result.Data = append(result.Data, mapPaymentIntent(intent))
	}
	if err := iterator.Err(); err != nil {
		return payments.ListPaymentIntentsResult{}, p.providerError("list PaymentIntents", err)
	}
	if list := iterator.PaymentIntentList(); list != nil {
		result.HasMore = list.HasMore
	}
	if result.HasMore {
		if len(result.Data) == 0 {
			return payments.ListPaymentIntentsResult{}, xerr.Internal("payments: Stripe returned a PaymentIntent page without a cursor")
		}
		result.NextCursor = result.Data[len(result.Data)-1].ID
	}
	return result, nil
}

func mapPaymentIntent(intent *stripego.PaymentIntent) payments.PaymentIntent {
	if intent == nil {
		return payments.PaymentIntent{}
	}
	result := payments.PaymentIntent{
		ID: intent.ID, AmountMinor: intent.Amount, AmountReceivedMinor: intent.AmountReceived,
		Currency: string(intent.Currency), Status: string(intent.Status),
		PaymentMethodTypes: append([]string(nil), intent.PaymentMethodTypes...),
		Description:        intent.Description,
		Metadata:           copyMetadata(intent.Metadata),
	}
	if intent.Created > 0 {
		result.CreatedAt = time.Unix(intent.Created, 0).UTC()
	}
	if intent.Customer != nil {
		result.CustomerID = intent.Customer.ID
	}
	if intent.Invoice != nil {
		result.InvoiceID = intent.Invoice.ID
	}
	return result
}
