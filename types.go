package payments

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/nexssp/kernel/xerr"
)

const (
	ProviderStripe = "stripe"
	ProviderPayPal = "paypal"

	CheckoutModePayment      CheckoutMode = "payment"
	CheckoutModeSubscription CheckoutMode = "subscription"

	IntervalDay   BillingInterval = "day"
	IntervalWeek  BillingInterval = "week"
	IntervalMonth BillingInterval = "month"
	IntervalYear  BillingInterval = "year"

	DiscountOnce      DiscountDuration = "once"
	DiscountRepeating DiscountDuration = "repeating"
	DiscountForever   DiscountDuration = "forever"

	DefaultWebhookMaxBodyBytes int64 = 1 << 20
	MaxWebhookBodyBytes        int64 = 16 << 20
)

type CheckoutMode string

type BillingInterval string

type DiscountDuration string

// Provider is the base registration contract. Operations are split into
// capability interfaces so gateways only implement the features they support.
type Provider interface {
	Name() string
}

type CheckoutProvider interface {
	Provider
	CreateCheckoutSession(ctx context.Context, request CheckoutRequest) (CheckoutSession, error)
}

// CheckoutCaptureProvider captures a checkout after the buyer approves it.
// Providers that collect payment during session creation need not implement it.
type CheckoutCaptureProvider interface {
	Provider
	CaptureCheckoutSession(ctx context.Context, sessionID, idempotencyKey string) (CheckoutSession, error)
}

type WebhookVerifier interface {
	Provider
	SignatureHeader() string
	VerifyWebhook(payload []byte, signature string) (Event, error)
}

// WebhookEndpointProvider creates provider-side webhook destinations. It is an
// optional capability; the endpoint's verification material is provider-specific.
type WebhookEndpointProvider interface {
	Provider
	CreateWebhookEndpoint(ctx context.Context, request CreateWebhookEndpointRequest) (WebhookEndpoint, error)
}

type SubscriptionProvider interface {
	Provider
	GetSubscription(ctx context.Context, id string) (Subscription, error)
	ListSubscriptions(ctx context.Context, request ListSubscriptionsRequest) (ListSubscriptionsResult, error)
	UpdateSubscription(ctx context.Context, id string, request UpdateSubscriptionRequest) (Subscription, error)
	SetCancelAtPeriodEnd(ctx context.Context, id string, cancel bool, idempotencyKey string) (Subscription, error)
}

type PriceProvider interface {
	Provider
	CreatePrice(ctx context.Context, request CreatePriceRequest) (Price, error)
	GetPrice(ctx context.Context, id string) (Price, error)
}

type DiscountProvider interface {
	Provider
	CreateDiscount(ctx context.Context, request CreateDiscountRequest) (Discount, error)
}

type CreateWebhookEndpointRequest struct {
	URL            string
	EnabledEvents  []string
	IdempotencyKey string
}

// WebhookEndpoint is the common result of provider-side endpoint creation.
// Stripe returns SigningSecret once at creation; PayPal uses ID for later
// signature verification and does not return a signing secret. The secret is
// retained in JSON for persistence, so do not JSON-marshal this value into logs.
type WebhookEndpoint struct {
	ID            string
	URL           string
	EnabledEvents []string
	SigningSecret string
}

// LogValue excludes the one-time signing secret from structured logs.
func (endpoint WebhookEndpoint) LogValue() slog.Value {
	return slog.GroupValue(
		slog.String("id", endpoint.ID),
		slog.String("url", endpoint.URL),
		slog.Any("enabled_events", endpoint.EnabledEvents),
		slog.String("signing_secret", "[REDACTED]"),
	)
}

// Format prevents the signing secret from appearing in fmt output.
func (endpoint WebhookEndpoint) Format(state fmt.State, _ rune) {
	_, _ = fmt.Fprintf(state, "WebhookEndpoint{ID:%q, URL:%q, EnabledEvents:%q, SigningSecret:[REDACTED]}", endpoint.ID, endpoint.URL, endpoint.EnabledEvents)
}

// PaymentIntentProvider lists normalized payment intents for administrative or
// reconciliation workflows without exposing provider confirmation secrets.
type PaymentIntentProvider interface {
	Provider
	ListPaymentIntents(ctx context.Context, request ListPaymentIntentsRequest) (ListPaymentIntentsResult, error)
}

// CheckoutRequest is the caller-owned quote sent to a provider. Amounts are
// integer minor units (for example, grosze or cents); the application must
// derive them from trusted server-side pricing data, never from a browser form.
type CheckoutRequest struct {
	Mode                    CheckoutMode
	SuccessURL              string
	CancelURL               string
	LineItems               []CheckoutLineItem
	ClientReferenceID       string
	CustomerID              string
	CustomerEmail           string
	CreateCustomerIfMissing bool
	PaymentMethodTypes      []string
	AllowPromotionCodes     bool
	Metadata                map[string]string
	PaymentIntent           PaymentIntentOptions
	Subscription            SubscriptionOptions
	IdempotencyKey          string
}

type CheckoutLineItem struct {
	PriceID           string
	Name              string
	Description       string
	Currency          string
	UnitAmountMinor   int64
	Quantity          int64
	RecurringInterval BillingInterval
	IntervalCount     int64
}

type PaymentIntentOptions struct {
	Description string
	Metadata    map[string]string
}

type SubscriptionOptions struct {
	Metadata        map[string]string
	TrialPeriodDays int64
}

// CheckoutSession contains normalized provider session details. ProviderAccountID
// and CaptureIDs are populated when the provider returns those identifiers.
type CheckoutSession struct {
	ID                string
	URL               string
	Mode              CheckoutMode
	Status            string
	PaymentStatus     string
	Currency          string
	AmountTotalMinor  int64
	CustomerID        string
	SubscriptionID    string
	ClientReferenceID string
	Metadata          map[string]string
	ExpiresAt         time.Time
	ProviderAccountID string
	CaptureIDs        []string
}

type Subscription struct {
	ID                 string
	CustomerID         string
	Status             string
	CollectionMethod   string
	CancelAtPeriodEnd  bool
	HasPendingUpdate   bool
	CurrentPeriodStart time.Time
	CurrentPeriodEnd   time.Time
	Metadata           map[string]string
	// DiscountIDs are applied provider discount IDs; Stripe returns coupon IDs accepted by updates.
	// Stripe subscription webhook payloads may omit unexpanded discounts, so use GetSubscription
	// when a complete list is required.
	DiscountIDs   []string
	LatestInvoice *Invoice
	Items         []SubscriptionItem
}

// Invoice contains the reconciliation fields commonly needed from a
// subscription's latest invoice.
type Invoice struct {
	ID               string
	Status           string
	HostedInvoiceURL string
}

type SubscriptionItem struct {
	ID      string
	PriceID string
	// Metadata contains the provider Price's metadata in normalized form.
	Metadata          map[string]string
	Currency          string
	UnitAmountMinor   int64
	Quantity          int64
	RecurringInterval BillingInterval
	IntervalCount     int64
}

type ListSubscriptionsRequest struct {
	CustomerID    string
	Status        string
	Limit         int64
	StartingAfter string
}

type ListSubscriptionsResult struct {
	Data    []Subscription
	HasMore bool
}

// PaymentIntent is a provider-neutral payment summary. It intentionally omits
// client secrets and other confirmation data.
type PaymentIntent struct {
	ID                  string
	CustomerID          string
	AmountMinor         int64
	AmountReceivedMinor int64
	Currency            string
	Status              string
	PaymentMethodTypes  []string
	Description         string
	InvoiceID           string
	CreatedAt           time.Time
	Metadata            map[string]string
}

type ListPaymentIntentsRequest struct {
	Limit         int64
	StartingAfter string
}

type ListPaymentIntentsResult struct {
	Data       []PaymentIntent
	HasMore    bool
	NextCursor string
}

type UpdateSubscriptionRequest struct {
	CancelAtPeriodEnd  *bool
	Items              []SubscriptionItemChange
	ProrationBehavior  string
	PaymentBehavior    string
	BillingCycleAnchor string
	DiscountIDs        []string // Provider discount IDs to apply; Stripe expects coupon IDs.
	Metadata           map[string]string
	Expand             []string
	IdempotencyKey     string
}

type SubscriptionItemChange struct {
	ItemID   string
	PriceID  string
	Quantity int64
}

type CreatePriceRequest struct {
	ProductID         string
	ProductName       string
	Currency          string
	UnitAmountMinor   int64
	RecurringInterval BillingInterval
	IntervalCount     int64
	ProductMetadata   map[string]string
	Metadata          map[string]string
	IdempotencyKey    string
}

type Price struct {
	ID                string
	ProductID         string
	Active            bool
	Currency          string
	UnitAmountMinor   int64
	RecurringInterval BillingInterval
	IntervalCount     int64
	Metadata          map[string]string
}

type CreateDiscountRequest struct {
	AmountOffMinor int64
	Currency       string
	Duration       DiscountDuration
	DurationMonths int64
	Name           string
	Metadata       map[string]string
	IdempotencyKey string
}

type Discount struct {
	ID             string
	AmountOffMinor int64
	Currency       string
	Duration       DiscountDuration
	DurationMonths int64
	Name           string
	Metadata       map[string]string
}

// Event is the provider-neutral webhook envelope. Type is normalized when
// possible; OriginalType preserves the provider's exact event name. RawData
// contains the verified object payload and is omitted from JSON to reduce
// accidental exposure of personal or payment data. ProviderAccountID carries
// the account identified by the verified event envelope when the provider supplies it.
type Event struct {
	Provider          string
	ID                string
	Type              string
	OriginalType      string
	CreatedAt         time.Time
	LiveMode          bool
	ObjectType        string
	ObjectID          string
	CustomerID        string
	Metadata          map[string]string
	Checkout          *CheckoutSession
	Subscription      *Subscription
	RawData           []byte
	ProviderAccountID string
}

type eventJSON struct {
	Provider          string
	ID                string
	Type              string
	OriginalType      string
	CreatedAt         time.Time
	LiveMode          bool
	ObjectType        string
	ObjectID          string
	CustomerID        string
	Metadata          map[string]string
	Checkout          *CheckoutSession
	Subscription      *Subscription
	ProviderAccountID string
}

func (event Event) MarshalJSON() ([]byte, error) {
	return json.Marshal(eventJSON{
		Provider: event.Provider, ID: event.ID, Type: event.Type,
		OriginalType: event.OriginalType, CreatedAt: event.CreatedAt,
		LiveMode: event.LiveMode, ObjectType: event.ObjectType, ObjectID: event.ObjectID,
		CustomerID: event.CustomerID, Metadata: event.Metadata,
		Checkout: event.Checkout, Subscription: event.Subscription,
		ProviderAccountID: event.ProviderAccountID,
	})
}

// EventHandler applies a verified provider event to application-owned state.
type EventHandler func(context.Context, Event) error

func ValidateCheckoutRequest(request CheckoutRequest) error {
	if request.Mode != CheckoutModePayment && request.Mode != CheckoutModeSubscription {
		return invalid("Mode must be payment or subscription")
	}
	if err := validateRedirectURL(request.SuccessURL, "SuccessURL"); err != nil {
		return err
	}
	if err := validateRedirectURL(request.CancelURL, "CancelURL"); err != nil {
		return err
	}
	if err := validateIdempotencyKey(request.IdempotencyKey); err != nil {
		return err
	}
	if len(request.LineItems) == 0 || len(request.LineItems) > 100 {
		return invalid("LineItems must contain between 1 and 100 items")
	}
	for i, item := range request.LineItems {
		if item.Quantity <= 0 {
			return invalid(fmt.Sprintf("LineItems[%d].Quantity must be positive", i))
		}
		if item.PriceID != "" {
			if strings.TrimSpace(item.PriceID) != item.PriceID || item.Name != "" || item.Description != "" || item.Currency != "" || item.UnitAmountMinor != 0 || item.RecurringInterval != "" || item.IntervalCount != 0 {
				return invalid(fmt.Sprintf("LineItems[%d] must use either PriceID or inline price fields, not both", i))
			}
			continue
		}
		if strings.TrimSpace(item.Name) == "" {
			return invalid(fmt.Sprintf("LineItems[%d].Name is required for an inline price", i))
		}
		if !validCurrency(item.Currency) {
			return invalid(fmt.Sprintf("LineItems[%d].Currency must be a three-letter ASCII currency code", i))
		}
		if item.UnitAmountMinor <= 0 {
			return invalid(fmt.Sprintf("LineItems[%d].UnitAmountMinor must be positive", i))
		}
		if request.Mode == CheckoutModePayment && item.RecurringInterval != "" {
			return invalid(fmt.Sprintf("LineItems[%d] cannot recur in payment mode", i))
		}
		if request.Mode == CheckoutModeSubscription && !validInterval(item.RecurringInterval) {
			return invalid(fmt.Sprintf("LineItems[%d].RecurringInterval is required and must be day, week, month, or year for subscription mode", i))
		}
		if item.RecurringInterval == "" && item.IntervalCount != 0 {
			return invalid(fmt.Sprintf("LineItems[%d].IntervalCount requires RecurringInterval", i))
		}
		if item.RecurringInterval != "" && item.IntervalCount < 0 {
			return invalid(fmt.Sprintf("LineItems[%d].IntervalCount cannot be negative", i))
		}
		if item.IntervalCount > 99 {
			return invalid(fmt.Sprintf("LineItems[%d].IntervalCount cannot exceed 99", i))
		}
	}
	if request.CustomerID != "" && strings.TrimSpace(request.CustomerID) != request.CustomerID {
		return invalid("CustomerID must not have surrounding whitespace")
	}
	if request.CustomerEmail != "" && (strings.TrimSpace(request.CustomerEmail) != request.CustomerEmail || !strings.Contains(request.CustomerEmail, "@")) {
		return invalid("CustomerEmail is invalid")
	}
	if request.CustomerID != "" && request.CustomerEmail != "" {
		return invalid("CustomerID and CustomerEmail cannot both be set")
	}
	if request.Subscription.TrialPeriodDays < 0 {
		return invalid("TrialPeriodDays cannot be negative")
	}
	if request.Mode != CheckoutModeSubscription && (len(request.Subscription.Metadata) > 0 || request.Subscription.TrialPeriodDays != 0) {
		return invalid("Subscription options are only valid in subscription mode")
	}
	if request.Mode != CheckoutModePayment && (request.PaymentIntent.Description != "" || len(request.PaymentIntent.Metadata) > 0) {
		return invalid("PaymentIntent options are only valid in payment mode")
	}
	if err := validateMetadata(request.Metadata); err != nil {
		return err
	}
	if err := validateMetadata(request.PaymentIntent.Metadata); err != nil {
		return err
	}
	return validateMetadata(request.Subscription.Metadata)
}

func ValidateUpdateSubscriptionRequest(request UpdateSubscriptionRequest) error {
	if err := validateIdempotencyKey(request.IdempotencyKey); err != nil {
		return err
	}
	if request.CancelAtPeriodEnd == nil && len(request.Items) == 0 && len(request.DiscountIDs) == 0 && len(request.Metadata) == 0 {
		return invalid("at least one subscription change is required")
	}
	if request.ProrationBehavior != "" && request.ProrationBehavior != "create_prorations" && request.ProrationBehavior != "none" && request.ProrationBehavior != "always_invoice" {
		return invalid("ProrationBehavior is unsupported")
	}
	if request.PaymentBehavior != "" && request.PaymentBehavior != "allow_incomplete" && request.PaymentBehavior != "default_incomplete" && request.PaymentBehavior != "error_if_incomplete" && request.PaymentBehavior != "pending_if_incomplete" {
		return invalid("PaymentBehavior is unsupported")
	}
	if request.BillingCycleAnchor != "" && request.BillingCycleAnchor != "now" && request.BillingCycleAnchor != "unchanged" {
		return invalid("BillingCycleAnchor must be now or unchanged")
	}
	seenItems := make(map[string]struct{}, len(request.Items))
	for i, item := range request.Items {
		if item.ItemID == "" && item.PriceID == "" {
			return invalid(fmt.Sprintf("Items[%d] must identify an existing item or a replacement price", i))
		}
		if item.ItemID != "" {
			if _, ok := seenItems[item.ItemID]; ok {
				return invalid("Items contains a duplicate ItemID")
			}
			seenItems[item.ItemID] = struct{}{}
		}
		if item.Quantity < 0 {
			return invalid(fmt.Sprintf("Items[%d].Quantity cannot be negative", i))
		}
	}
	for _, id := range request.DiscountIDs {
		if strings.TrimSpace(id) != id || id == "" {
			return invalid("DiscountIDs must not contain empty values or surrounding whitespace")
		}
	}
	if err := validateMetadata(request.Metadata); err != nil {
		return err
	}
	return nil
}

func ValidateCreatePriceRequest(request CreatePriceRequest) error {
	if request.ProductID == "" && strings.TrimSpace(request.ProductName) == "" {
		return invalid("ProductID or ProductName is required")
	}
	if request.ProductID != "" && request.ProductName != "" {
		return invalid("ProductID and ProductName cannot both be set")
	}
	if !validCurrency(request.Currency) {
		return invalid("Currency must be a three-letter ASCII currency code")
	}
	if request.UnitAmountMinor <= 0 {
		return invalid("UnitAmountMinor must be positive")
	}
	if request.RecurringInterval != "" && !validInterval(request.RecurringInterval) {
		return invalid("RecurringInterval must be day, week, month, or year")
	}
	if request.RecurringInterval == "" && request.IntervalCount != 0 {
		return invalid("IntervalCount requires RecurringInterval")
	}
	if request.RecurringInterval != "" && request.IntervalCount < 0 {
		return invalid("IntervalCount cannot be negative")
	}
	if request.IntervalCount > 99 {
		return invalid("IntervalCount cannot exceed 99")
	}
	if err := validateIdempotencyKey(request.IdempotencyKey); err != nil {
		return err
	}
	if err := validateMetadata(request.ProductMetadata); err != nil {
		return err
	}
	return validateMetadata(request.Metadata)
}

func ValidateCreateDiscountRequest(request CreateDiscountRequest) error {
	if request.AmountOffMinor <= 0 {
		return invalid("AmountOffMinor must be positive")
	}
	if !validCurrency(request.Currency) {
		return invalid("Currency must be a three-letter ASCII currency code")
	}
	switch request.Duration {
	case DiscountOnce, DiscountForever:
		if request.DurationMonths != 0 {
			return invalid("DurationMonths is only valid for repeating discounts")
		}
	case DiscountRepeating:
		if request.DurationMonths < 1 || request.DurationMonths > 36 {
			return invalid("repeating discount DurationMonths must be between 1 and 36")
		}
	default:
		return invalid("Duration must be once, repeating, or forever")
	}
	if err := validateIdempotencyKey(request.IdempotencyKey); err != nil {
		return err
	}
	return validateMetadata(request.Metadata)
}

func ValidateCreateWebhookEndpointRequest(request CreateWebhookEndpointRequest) error {
	if err := validateRedirectURL(request.URL, "URL"); err != nil {
		return err
	}
	parsed, err := url.Parse(request.URL)
	if err != nil || parsed.Fragment != "" || strings.Contains(request.URL, "#") || strings.Contains(request.URL, " ") {
		return invalid("URL must not contain whitespace or a fragment")
	}
	if len(request.EnabledEvents) == 0 || len(request.EnabledEvents) > 500 {
		return invalid("EnabledEvents must contain between 1 and 500 event names")
	}
	seen := make(map[string]struct{}, len(request.EnabledEvents))
	for _, event := range request.EnabledEvents {
		if event == "" || strings.TrimSpace(event) != event || strings.ContainsAny(event, " \t\r\n\x00") {
			return invalid("EnabledEvents must contain non-empty event names without whitespace")
		}
		if event == "*" && len(request.EnabledEvents) != 1 || event != "*" && strings.Contains(event, "*") {
			return invalid("the wildcard event must be selected by itself")
		}
		if _, exists := seen[event]; exists {
			return invalid("EnabledEvents must not contain duplicate event names")
		}
		seen[event] = struct{}{}
	}
	return validateIdempotencyKey(request.IdempotencyKey)
}

func validCurrency(value string) bool {
	// Core validation checks only the provider-neutral code shape. Each adapter
	// remains responsible for determining which currencies its provider supports.
	if len(value) != 3 {
		return false
	}
	for _, r := range value {
		if r < 'A' || r > 'Z' {
			if r < 'a' || r > 'z' {
				return false
			}
		}
	}
	return true
}

func validInterval(interval BillingInterval) bool {
	switch interval {
	case IntervalDay, IntervalWeek, IntervalMonth, IntervalYear:
		return true
	default:
		return false
	}
}

func validateMetadata(metadata map[string]string) error {
	if len(metadata) > 50 {
		return invalid("Metadata must not contain more than 50 entries")
	}
	for key, value := range metadata {
		if key == "" || len(key) > 40 || utf8.RuneCountInString(value) > 500 || strings.ContainsAny(key, "\r\n\x00") || strings.ContainsAny(value, "\r\n\x00") {
			return invalid("Metadata contains an invalid key or value")
		}
	}
	return nil
}

func validateIdempotencyKey(value string) error {
	if len(value) == 0 || len(value) > 255 {
		return invalid("IdempotencyKey must contain between 1 and 255 visible ASCII characters")
	}
	for i := 0; i < len(value); i++ {
		if value[i] < 0x21 || value[i] > 0x7e {
			return invalid("IdempotencyKey must contain visible ASCII characters without spaces")
		}
	}
	return nil
}

func validateRedirectURL(value, field string) error {
	parsed, err := url.Parse(value)
	if err != nil || !parsed.IsAbs() || parsed.Hostname() == "" || parsed.User != nil || parsed.Scheme != "https" && parsed.Scheme != "http" {
		return invalid(field + " must be an absolute HTTP or HTTPS URL without user information")
	}
	if parsed.Scheme == "http" {
		host := strings.ToLower(parsed.Hostname())
		loopback := host == "localhost"
		if ip := net.ParseIP(host); ip != nil && ip.IsLoopback() {
			loopback = true
		}
		if !loopback {
			return invalid(field + " must use HTTPS except on localhost or a loopback IP")
		}
	}
	if strings.ContainsAny(value, "\r\n\x00") {
		return invalid(field + " contains invalid control characters")
	}
	return nil
}

func invalid(message string) error {
	return xerr.Validation("payments: "+message, ErrInvalidRequest)
}
