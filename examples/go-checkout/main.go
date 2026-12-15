// Example: create a Stripe Checkout Session for a persisted application order.
// The caller must authenticate the buyer and load the amount/price from trusted
// server-side state; never build this request from browser-supplied price data.
package main

import (
	"context"
	"log"
	"os"
	"strings"

	payments "github.com/nexssp/payment"
	stripeprovider "github.com/nexssp/payment/stripe"
)

func main() {
	apiKey := os.Getenv("STRIPE_SECRET_KEY")
	priceID := os.Getenv("STRIPE_PRICE_ID")    // configured by the application, not taken from a request
	orderID := os.Getenv("PERSISTED_ORDER_ID") // loaded from the authenticated user's pending order
	successURL := os.Getenv("CHECKOUT_SUCCESS_URL")
	cancelURL := os.Getenv("CHECKOUT_CANCEL_URL")
	if apiKey == "" || priceID == "" || orderID == "" || successURL == "" || cancelURL == "" {
		log.Fatal("set STRIPE_SECRET_KEY, STRIPE_PRICE_ID, PERSISTED_ORDER_ID, CHECKOUT_SUCCESS_URL, and CHECKOUT_CANCEL_URL")
	}
	if strings.TrimSpace(orderID) != orderID {
		log.Fatal("PERSISTED_ORDER_ID must not contain surrounding whitespace")
	}

	provider, err := stripeprovider.New(stripeprovider.Config{APIKey: apiKey})
	if err != nil {
		log.Fatal(err)
	}
	result, err := provider.CreateCheckoutSession(context.Background(), payments.CheckoutRequest{
		Mode:              payments.CheckoutModePayment,
		SuccessURL:        successURL,
		CancelURL:         cancelURL,
		ClientReferenceID: orderID,
		IdempotencyKey:    "checkout:" + orderID,
		LineItems:         []payments.CheckoutLineItem{{PriceID: priceID, Quantity: 1}},
		Metadata:          map[string]string{"order_id": orderID},
	})
	if err != nil {
		log.Fatal(err)
	}
	if result.URL == "" {
		log.Fatal("Stripe did not return a checkout URL")
	}
	// An authenticated application handler should return this URL only to the
	// buyer. This standalone example deliberately does not print or log it.
}
