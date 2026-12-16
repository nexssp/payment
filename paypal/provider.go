// Package paypal implements PayPal one-time checkout through the Orders v2 REST API.
package paypal

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/nexssp/kernel/xerr"
	payments "github.com/nexssp/payment"
)

const (
	sandboxAPIURL         = "https://api-m.sandbox.paypal.com"
	liveAPIURL            = "https://api-m.paypal.com"
	maxBodyBytes          = 2 << 20
	defaultHTTPClientTime = 20 * time.Second
	maxHTTPClientTimeout  = 2 * time.Minute
	tokenSkew             = 30 * time.Second
)

// Config contains PayPal REST API credentials and transport settings.
type Config struct {
	ClientID     string
	ClientSecret string
	Sandbox      bool
	Live         bool
	// HTTPClient, when set, must have a finite timeout. Standard transports are
	// cloned and checked for disabled TLS verification; custom RoundTrippers
	// remain the caller's responsibility to configure securely.
	HTTPClient *http.Client
}

// Provider implements one-time checkout and approval-based order capture.
type Provider struct {
	clientID     string
	clientSecret string
	apiURL       string
	httpClient   *http.Client

	tokenMu     sync.Mutex
	accessToken string
	tokenExpiry time.Time
}

type accessTokenResponse struct {
	AccessToken string `json:"access_token"`
	ExpiresIn   int64  `json:"expires_in"`
}

type createOrderRequest struct {
	Intent        string              `json:"intent"`
	PaymentSource paypalPaymentSource `json:"payment_source"`
	PurchaseUnits []purchaseUnit      `json:"purchase_units"`
}

type paypalPaymentSource struct {
	PayPal paypalWalletSource `json:"paypal"`
}

type paypalWalletSource struct {
	ExperienceContext paypalExperienceContext `json:"experience_context"`
}

type paypalExperienceContext struct {
	ReturnURL  string `json:"return_url"`
	CancelURL  string `json:"cancel_url"`
	UserAction string `json:"user_action"`
}

type purchaseUnit struct {
	CustomID    string       `json:"custom_id,omitempty"`
	Description string       `json:"description,omitempty"`
	Amount      paypalAmount `json:"amount"`
	Items       []paypalItem `json:"items,omitempty"`
}

type paypalAmount struct {
	CurrencyCode string                 `json:"currency_code"`
	Value        string                 `json:"value"`
	Breakdown    *paypalAmountBreakdown `json:"breakdown,omitempty"`
}

type paypalAmountBreakdown struct {
	ItemTotal paypalMoney `json:"item_total"`
}

type paypalMoney struct {
	CurrencyCode string `json:"currency_code"`
	Value        string `json:"value"`
}

type paypalItem struct {
	Name        string      `json:"name"`
	Description string      `json:"description,omitempty"`
	Quantity    string      `json:"quantity"`
	UnitAmount  paypalMoney `json:"unit_amount"`
}

type orderResponse struct {
	ID            string                 `json:"id"`
	Status        string                 `json:"status"`
	Links         []paypalLink           `json:"links"`
	PurchaseUnits []purchaseUnitResponse `json:"purchase_units"`
}

type paypalLink struct {
	Href string `json:"href"`
	Rel  string `json:"rel"`
}

type purchaseUnitResponse struct {
	CustomID string `json:"custom_id"`
	Payee    struct {
		MerchantID string `json:"merchant_id"`
	} `json:"payee"`
	Payments struct {
		Captures []captureResponse `json:"captures"`
	} `json:"payments"`
}

type captureResponse struct {
	ID     string      `json:"id"`
	Status string      `json:"status"`
	Amount paypalMoney `json:"amount"`
}

type paypalErrorResponse struct {
	Name    string `json:"name"`
	DebugID string `json:"debug_id"`
}

// New validates server credentials and selects PayPal's sandbox or live API.
func New(config Config) (*Provider, error) {
	if config.ClientID == "" || config.ClientSecret == "" ||
		strings.TrimSpace(config.ClientID) != config.ClientID || strings.TrimSpace(config.ClientSecret) != config.ClientSecret ||
		strings.ContainsAny(config.ClientID+config.ClientSecret, " \t\r\n\x00") {
		return nil, xerr.Validation("payments: PayPal client credentials are invalid", payments.ErrNotConfigured)
	}
	if config.Sandbox == config.Live {
		return nil, xerr.Validation("payments: select exactly one PayPal environment with Sandbox or Live", payments.ErrInvalidRequest)
	}
	client, err := configuredHTTPClient(config.HTTPClient)
	if err != nil {
		return nil, err
	}
	apiURL := liveAPIURL
	if config.Sandbox {
		apiURL = sandboxAPIURL
	}
	return &Provider{clientID: config.ClientID, clientSecret: config.ClientSecret, apiURL: apiURL, httpClient: client}, nil
}

func configuredHTTPClient(client *http.Client) (*http.Client, error) {
	if client == nil {
		client = &http.Client{Timeout: defaultHTTPClientTime}
	}
	if client.Timeout <= 0 || client.Timeout > maxHTTPClientTimeout {
		return nil, xerr.Validation("payments: PayPal HTTP client timeout must be positive and no greater than 2m", payments.ErrInvalidRequest)
	}

	configured := *client
	transport := configured.Transport
	if transport == nil {
		defaultTransport, ok := http.DefaultTransport.(*http.Transport)
		if !ok {
			return nil, xerr.Internal("payments: default HTTP transport is unsupported")
		}
		transport = defaultTransport
	}
	if standardTransport, ok := transport.(*http.Transport); ok {
		standardTransport = standardTransport.Clone()
		if standardTransport.TLSClientConfig != nil && standardTransport.TLSClientConfig.InsecureSkipVerify {
			return nil, xerr.Validation("payments: PayPal HTTP client transport must verify TLS certificates", payments.ErrInvalidRequest)
		}
		configured.Transport = standardTransport
	} else {
		configured.Transport = transport
	}
	configured.CheckRedirect = func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}
	return &configured, nil
}

func (provider *Provider) Name() string { return payments.ProviderPayPal }

func (provider *Provider) CreateCheckoutSession(ctx context.Context, request payments.CheckoutRequest) (payments.CheckoutSession, error) {
	if ctx == nil {
		return payments.CheckoutSession{}, xerr.BadRequest("payments: request context is required")
	}
	payload, total, currency, err := orderPayload(request)
	if err != nil {
		return payments.CheckoutSession{}, err
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return payments.CheckoutSession{}, xerr.Internal("payments: PayPal order request cannot be encoded")
	}
	var order orderResponse
	if err := provider.apiRequest(ctx, "create order", http.MethodPost, "/v2/checkout/orders", request.IdempotencyKey, body, &order); err != nil {
		return payments.CheckoutSession{}, err
	}
	if !validOrderID(order.ID) || order.Status == "" {
		return payments.CheckoutSession{}, xerr.Internal("payments: PayPal returned an incomplete order")
	}
	approvalHost := "www.paypal.com"
	if provider.apiURL == sandboxAPIURL {
		approvalHost = "www.sandbox.paypal.com"
	}
	approvalURL := linkFor(order.Links, "payer-action", order.ID, approvalHost)
	if approvalURL == "" {
		approvalURL = linkFor(order.Links, "approve", order.ID, approvalHost)
	}
	if approvalURL == "" {
		return payments.CheckoutSession{}, xerr.Internal("payments: PayPal order has no payer approval link")
	}
	if len(order.PurchaseUnits) > 1 {
		return payments.CheckoutSession{}, xerr.Internal("payments: PayPal returned an unexpected number of purchase units")
	}
	providerAccountID := ""
	if len(order.PurchaseUnits) == 1 {
		providerAccountID = order.PurchaseUnits[0].Payee.MerchantID
	}
	return payments.CheckoutSession{
		ID: order.ID, ProviderAccountID: providerAccountID, URL: approvalURL, Mode: payments.CheckoutModePayment,
		Status: "requires_action", PaymentStatus: "unpaid", Currency: currency,
		AmountTotalMinor: total, ClientReferenceID: request.ClientReferenceID,
	}, nil
}

// CaptureCheckoutSession captures an order after the buyer returns from PayPal approval.
func (provider *Provider) CaptureCheckoutSession(ctx context.Context, sessionID, idempotencyKey string) (payments.CheckoutSession, error) {
	if ctx == nil {
		return payments.CheckoutSession{}, xerr.BadRequest("payments: request context is required")
	}
	if !validOrderID(sessionID) {
		return payments.CheckoutSession{}, xerr.Validation("payments: PayPal order ID is invalid", payments.ErrInvalidRequest)
	}
	if !validRequestID(idempotencyKey) {
		return payments.CheckoutSession{}, xerr.Validation("payments: PayPal capture idempotency key must contain 1 to 108 visible ASCII characters", payments.ErrInvalidRequest)
	}
	var order orderResponse
	path := "/v2/checkout/orders/" + url.PathEscape(sessionID) + "/capture"
	if err := provider.apiRequest(ctx, "capture order", http.MethodPost, path, idempotencyKey, []byte("{}"), &order); err != nil {
		return payments.CheckoutSession{}, err
	}
	if order.ID != sessionID || order.Status == "" {
		return payments.CheckoutSession{}, xerr.Internal("payments: PayPal returned an incomplete capture result")
	}
	if len(order.PurchaseUnits) != 1 {
		return payments.CheckoutSession{}, xerr.Internal("payments: PayPal returned an unexpected number of purchase units")
	}
	unit := order.PurchaseUnits[0]
	result := payments.CheckoutSession{
		ID: order.ID, ProviderAccountID: unit.Payee.MerchantID,
		Mode: payments.CheckoutModePayment, Status: orderStatus(order.Status),
		ClientReferenceID: unit.CustomID,
	}
	seenCaptureIDs := make(map[string]struct{})
	completedCapture := false
	pendingCapture := false
	for _, capture := range unit.Payments.Captures {
		if capture.ID != "" {
			if _, exists := seenCaptureIDs[capture.ID]; exists {
				return payments.CheckoutSession{}, xerr.Internal("payments: PayPal returned a duplicate capture ID")
			}
			seenCaptureIDs[capture.ID] = struct{}{}
			result.CaptureIDs = append(result.CaptureIDs, capture.ID)
		}
		if capture.Status != "COMPLETED" && capture.Status != "PENDING" {
			continue
		}
		if capture.ID == "" {
			return payments.CheckoutSession{}, xerr.Internal("payments: PayPal returned a capture without an ID")
		}
		minor, err := parseAmount(capture.Amount.Value, capture.Amount.CurrencyCode)
		if err != nil || minor <= 0 {
			return payments.CheckoutSession{}, xerr.Internal("payments: PayPal returned an invalid capture amount")
		}
		if result.Currency != "" && result.Currency != capture.Amount.CurrencyCode {
			return payments.CheckoutSession{}, xerr.Internal("payments: PayPal returned captures in multiple currencies")
		}
		if minor > math.MaxInt64-result.AmountTotalMinor {
			return payments.CheckoutSession{}, xerr.Internal("payments: PayPal returned an overflowing capture amount")
		}
		result.Currency = capture.Amount.CurrencyCode
		result.AmountTotalMinor += minor
		if capture.Status == "COMPLETED" {
			completedCapture = true
		} else {
			pendingCapture = true
		}
	}
	if order.Status == "COMPLETED" {
		if !completedCapture || pendingCapture || result.Currency == "" || result.AmountTotalMinor <= 0 {
			return payments.CheckoutSession{}, xerr.Internal("payments: PayPal returned a completed order without complete capture evidence")
		}
		result.Status = "complete"
		result.PaymentStatus = "paid"
	} else if completedCapture {
		return payments.CheckoutSession{}, xerr.Internal("payments: PayPal returned a completed capture for a non-completed order")
	} else if pendingCapture {
		result.PaymentStatus = "pending"
	}
	if result.PaymentStatus == "" {
		result.PaymentStatus = "unpaid"
	}
	return result, nil
}

func orderPayload(request payments.CheckoutRequest) (createOrderRequest, int64, string, error) {
	if err := payments.ValidateCheckoutRequest(request); err != nil {
		return createOrderRequest{}, 0, "", err
	}
	if request.Mode != payments.CheckoutModePayment {
		return createOrderRequest{}, 0, "", xerr.BadRequest("payments: PayPal Orders v2 supports one-time payment checkout only", payments.ErrUnsupported)
	}
	if request.CustomerID != "" || request.CustomerEmail != "" || request.CreateCustomerIfMissing || len(request.PaymentMethodTypes) > 0 || request.AllowPromotionCodes || len(request.Metadata) > 0 || len(request.PaymentIntent.Metadata) > 0 {
		return createOrderRequest{}, 0, "", xerr.BadRequest("payments: checkout request uses fields not supported by PayPal Orders v2", payments.ErrUnsupported)
	}
	if !validRequestID(request.IdempotencyKey) {
		return createOrderRequest{}, 0, "", xerr.Validation("payments: PayPal order idempotency key must contain 1 to 108 visible ASCII characters", payments.ErrInvalidRequest)
	}
	if len(request.ClientReferenceID) > 127 {
		return createOrderRequest{}, 0, "", xerr.Validation("payments: PayPal client reference ID exceeds 127 bytes", payments.ErrInvalidRequest)
	}

	items := make([]paypalItem, 0, len(request.LineItems))
	var total int64
	currency := ""
	for _, item := range request.LineItems {
		if item.PriceID != "" {
			return createOrderRequest{}, 0, "", xerr.BadRequest("payments: PayPal checkout requires inline price data", payments.ErrUnsupported)
		}
		itemCurrency := strings.ToUpper(item.Currency)
		if _, ok := currencyExponent(itemCurrency); !ok {
			return createOrderRequest{}, 0, "", xerr.Validation("payments: currency is not supported by PayPal Orders v2", payments.ErrInvalidRequest)
		}
		if currency != "" && currency != itemCurrency {
			return createOrderRequest{}, 0, "", xerr.Validation("payments: PayPal order items must use one currency", payments.ErrInvalidRequest)
		}
		currency = itemCurrency
		if item.UnitAmountMinor > math.MaxInt64/item.Quantity {
			return createOrderRequest{}, 0, "", xerr.Validation("payments: PayPal order total exceeds the supported amount", payments.ErrInvalidRequest)
		}
		lineTotal := item.UnitAmountMinor * item.Quantity
		if lineTotal > math.MaxInt64-total {
			return createOrderRequest{}, 0, "", xerr.Validation("payments: PayPal order total exceeds the supported amount", payments.ErrInvalidRequest)
		}
		total += lineTotal
		unitAmount, err := formatAmount(item.UnitAmountMinor, itemCurrency)
		if err != nil {
			return createOrderRequest{}, 0, "", xerr.Validation("payments: PayPal line item amount is invalid", payments.ErrInvalidRequest)
		}
		items = append(items, paypalItem{
			Name: item.Name, Description: item.Description,
			Quantity:   strconv.FormatInt(item.Quantity, 10),
			UnitAmount: paypalMoney{CurrencyCode: itemCurrency, Value: unitAmount},
		})
	}
	totalAmount, err := formatAmount(total, currency)
	if err != nil {
		return createOrderRequest{}, 0, "", xerr.Validation("payments: PayPal order total is invalid", payments.ErrInvalidRequest)
	}
	purchase := purchaseUnit{
		CustomID: request.ClientReferenceID, Description: request.PaymentIntent.Description,
		Amount: paypalAmount{
			CurrencyCode: currency, Value: totalAmount,
			Breakdown: &paypalAmountBreakdown{ItemTotal: paypalMoney{CurrencyCode: currency, Value: totalAmount}},
		},
		Items: items,
	}
	return createOrderRequest{
		Intent: "CAPTURE",
		PaymentSource: paypalPaymentSource{PayPal: paypalWalletSource{ExperienceContext: paypalExperienceContext{
			ReturnURL: request.SuccessURL, CancelURL: request.CancelURL, UserAction: "PAY_NOW",
		}}},
		PurchaseUnits: []purchaseUnit{purchase},
	}, total, currency, nil
}

func (provider *Provider) apiRequest(ctx context.Context, operation, method, path, requestID string, body []byte, result any) error {
	return provider.apiRequestWithScope(ctx, operation, method, path, requestID, "", body, result)
}

func (provider *Provider) apiRequestWithScope(ctx context.Context, operation, method, path, requestID, scope string, body []byte, result any) error {
	token, err := provider.oauthTokenWithScope(ctx, scope)
	if err != nil {
		return err
	}
	request, err := http.NewRequestWithContext(ctx, method, provider.apiURL+path, bytes.NewReader(body))
	if err != nil {
		return xerr.Internal("payments: PayPal request cannot be created")
	}
	request.Header.Set("Accept", "application/json")
	request.Header.Set("Authorization", "Bearer "+token)
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Prefer", "return=representation")
	if requestID != "" {
		request.Header.Set("PayPal-Request-Id", requestID)
	}
	response, err := provider.httpClient.Do(request)
	if err != nil {
		return provider.providerError(operation, 0, "", err)
	}
	defer func() { _ = response.Body.Close() }()
	payload, err := readBody(response.Body)
	if err != nil {
		return provider.providerError(operation, response.StatusCode, response.Header.Get("Paypal-Debug-Id"), err)
	}
	if response.StatusCode < http.StatusOK || response.StatusCode >= http.StatusMultipleChoices {
		return provider.providerError(operation, response.StatusCode, response.Header.Get("Paypal-Debug-Id"), apiError(payload))
	}
	if err := json.Unmarshal(payload, result); err != nil {
		return xerr.Internal("payments: PayPal response cannot be decoded")
	}
	return nil
}

func (provider *Provider) oauthToken(ctx context.Context) (string, error) {
	return provider.oauthTokenWithScope(ctx, "")
}

func (provider *Provider) oauthTokenWithScope(ctx context.Context, scope string) (string, error) {
	if scope == "" {
		provider.tokenMu.Lock()
		defer provider.tokenMu.Unlock()
		if provider.accessToken != "" && time.Until(provider.tokenExpiry) > tokenSkew {
			return provider.accessToken, nil
		}
	}
	form := url.Values{"grant_type": {"client_credentials"}}
	if scope != "" {
		form.Set("scope", scope)
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, provider.apiURL+"/v1/oauth2/token", strings.NewReader(form.Encode()))
	if err != nil {
		return "", xerr.Internal("payments: PayPal token request cannot be created")
	}
	request.SetBasicAuth(provider.clientID, provider.clientSecret)
	request.Header.Set("Accept", "application/json")
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	response, err := provider.httpClient.Do(request)
	if err != nil {
		return "", provider.providerError("request access token", 0, "", err)
	}
	defer func() { _ = response.Body.Close() }()
	payload, err := readBody(response.Body)
	if err != nil {
		return "", provider.providerError("request access token", response.StatusCode, response.Header.Get("Paypal-Debug-Id"), err)
	}
	if response.StatusCode < http.StatusOK || response.StatusCode >= http.StatusMultipleChoices {
		return "", provider.providerError("request access token", response.StatusCode, response.Header.Get("Paypal-Debug-Id"), apiError(payload))
	}
	var token accessTokenResponse
	if err := json.Unmarshal(payload, &token); err != nil || token.AccessToken == "" || token.ExpiresIn <= 0 {
		return "", xerr.Internal("payments: PayPal returned an invalid access token")
	}
	if scope == "" {
		provider.accessToken = token.AccessToken
		provider.tokenExpiry = time.Now().Add(time.Duration(token.ExpiresIn) * time.Second)
	}
	return token.AccessToken, nil
}

func (provider *Provider) providerError(operation string, statusCode int, requestID string, cause error) error {
	kind := xerr.KindUnavailable
	switch statusCode {
	case http.StatusBadRequest:
		kind = xerr.KindBadRequest
	case http.StatusUnauthorized:
		kind = xerr.KindUnauthorized
	case http.StatusForbidden:
		kind = xerr.KindForbidden
	case http.StatusNotFound:
		kind = xerr.KindNotFound
	case http.StatusRequestTimeout:
		kind = xerr.KindTimeout
	case http.StatusConflict:
		kind = xerr.KindConflict
	case http.StatusUnprocessableEntity:
		kind = xerr.KindValidation
	case http.StatusTooManyRequests:
		kind = xerr.KindTooManyRequests
	default:
		if statusCode >= 400 && statusCode < 500 {
			kind = xerr.KindBadRequest
		}
	}
	return &payments.ProviderError{
		Provider: payments.ProviderPayPal, Operation: operation, StatusCode: statusCode,
		RequestID: requestID, Retryable: statusCode == 0 && !errors.Is(cause, context.Canceled) || statusCode == http.StatusRequestTimeout || statusCode == http.StatusTooManyRequests || statusCode >= 500,
		Kind: kind, Cause: cause,
	}
}

func readBody(body io.Reader) ([]byte, error) {
	payload, err := io.ReadAll(io.LimitReader(body, maxBodyBytes+1))
	if err != nil {
		return nil, err
	}
	if len(payload) > maxBodyBytes {
		return nil, errors.New("PayPal response exceeds the configured size limit")
	}
	return payload, nil
}

func apiError(payload []byte) error {
	var response paypalErrorResponse
	if err := json.Unmarshal(payload, &response); err != nil || response.Name == "" {
		return errors.New("PayPal API request failed")
	}
	return errors.New(response.Name)
}

func linkFor(links []paypalLink, relation, orderID, expectedHost string) string {
	for _, link := range links {
		if link.Rel != relation {
			continue
		}
		parsed, err := url.Parse(link.Href)
		if err != nil || parsed.Scheme != "https" || !strings.EqualFold(parsed.Hostname(), expectedHost) || parsed.Port() != "" || parsed.User != nil || parsed.Path != "/checkoutnow" || parsed.Fragment != "" {
			continue
		}
		query, err := url.ParseQuery(parsed.RawQuery)
		tokens := query["token"]
		if err == nil && len(tokens) == 1 && tokens[0] == orderID {
			return link.Href
		}
	}
	return ""
}

func orderStatus(status string) string {
	switch status {
	case "COMPLETED":
		return "complete"
	case "PAYER_ACTION_REQUIRED":
		return "requires_action"
	default:
		return strings.ToLower(status)
	}
}

func validOrderID(value string) bool {
	if len(value) == 0 || len(value) > 36 {
		return false
	}
	for i := 0; i < len(value); i++ {
		if value[i] < 'A' || value[i] > 'Z' {
			if value[i] < '0' || value[i] > '9' {
				return false
			}
		}
	}
	return true
}

func validRequestID(value string) bool {
	if len(value) == 0 || len(value) > 108 {
		return false
	}
	for i := 0; i < len(value); i++ {
		if value[i] < 0x21 || value[i] > 0x7e {
			return false
		}
	}
	return true
}

func currencyExponent(currency string) (int, bool) {
	switch currency {
	case "AUD", "BRL", "CAD", "CNY", "CZK", "DKK", "EUR", "HKD", "ILS", "MYR", "MXN", "NZD", "NOK", "PHP", "PLN", "GBP", "SGD", "SEK", "CHF", "THB", "USD":
		return 2, true
	case "HUF", "JPY", "TWD":
		return 0, true
	default:
		return 0, false
	}
}

func formatAmount(minor int64, currency string) (string, error) {
	exponent, ok := currencyExponent(currency)
	if !ok || minor < 0 {
		return "", errors.New("unsupported amount or currency")
	}
	if exponent == 0 {
		return strconv.FormatInt(minor, 10), nil
	}
	return fmt.Sprintf("%d.%02d", minor/100, minor%100), nil
}

func parseAmount(value, currency string) (int64, error) {
	exponent, ok := currencyExponent(currency)
	if !ok || value == "" || strings.HasPrefix(value, "-") || strings.HasPrefix(value, "+") {
		return 0, errors.New("invalid PayPal amount")
	}
	whole, fraction, hasFraction := strings.Cut(value, ".")
	if whole == "" || hasFraction && (exponent == 0 || len(fraction) == 0 || len(fraction) > exponent) {
		return 0, errors.New("invalid PayPal amount precision")
	}
	major, err := strconv.ParseInt(whole, 10, 64)
	if err != nil || major < 0 {
		return 0, errors.New("invalid PayPal amount")
	}
	fractionMinor := int64(0)
	if hasFraction {
		for len(fraction) < exponent {
			fraction += "0"
		}
		fractionMinor, err = strconv.ParseInt(fraction, 10, 64)
		if err != nil {
			return 0, errors.New("invalid PayPal amount fraction")
		}
	}
	factor := int64(1)
	for range exponent {
		factor *= 10
	}
	if major > (math.MaxInt64-fractionMinor)/factor {
		return 0, errors.New("PayPal amount overflows int64")
	}
	return major*factor + fractionMinor, nil
}

var (
	_ payments.CheckoutProvider        = (*Provider)(nil)
	_ payments.CheckoutCaptureProvider = (*Provider)(nil)
)
