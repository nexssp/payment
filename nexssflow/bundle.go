// Package nexssflow exposes payment capabilities to Flow runners. Bundle reads
// Stripe credentials from the host environment; NewBundle accepts any
// payments.Provider.
package nexssflow

import (
	"embed"
	"os"
	"regexp"
	"strconv"
	"time"

	"github.com/nexssp/flow/compiler"
	"github.com/nexssp/kernel/action"
	"github.com/nexssp/kernel/xerr"

	payments "github.com/nexssp/payment"
	stripeprovider "github.com/nexssp/payment/stripe"
)

const (
	BundleID          = "nexssp_payments_nexssflow"
	LibraryName       = "payments"
	PaymentsModule    = "nflows/payments.nflow"
	defaultAPIKeyEnv  = "STRIPE_SECRET_KEY"
	defaultWebhookEnv = "STRIPE_WEBHOOK_SECRET"
)

var envNamePattern = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

//go:embed nflows/*.nflow
var modules embed.FS

func init() {
	compiler.Register(BundleID, Bundle)
}

// Bundle is the conventional Flow extension factory. It reads Stripe credentials
// only from host environment variables; @require options contain environment
// variable names, never secret values. It does not load .env files.
func Bundle(options map[string]string) compiler.Bundle {
	apiKeyEnv := optionOr(options, "api_key_env", defaultAPIKeyEnv)
	webhookSecretEnv := optionOr(options, "webhook_secret_env", defaultWebhookEnv)
	if !envNamePattern.MatchString(apiKeyEnv) || !envNamePattern.MatchString(webhookSecretEnv) {
		return newBundle(nil, xerr.Validation("payments: environment variable names are invalid", payments.ErrInvalidRequest), nil)
	}
	apiKey, ok := os.LookupEnv(apiKeyEnv)
	if !ok || apiKey == "" {
		return newBundle(nil, xerr.Unavailable("payments: set "+apiKeyEnv+" in the host environment", payments.ErrNotConfigured), nil)
	}
	webhookSecret, _ := os.LookupEnv(webhookSecretEnv)
	webhookTolerance, err := parseWebhookTolerance(optionOr(options, "webhook_tolerance", ""))
	if err != nil {
		return newBundle(nil, err, nil)
	}
	ignoreVersionMismatch, err := strconv.ParseBool(optionOr(options, "ignore_api_version_mismatch", "false"))
	if err != nil {
		return newBundle(nil, xerr.Validation("payments: ignore_api_version_mismatch must be true or false", payments.ErrInvalidRequest), nil)
	}
	provider, err := stripeprovider.New(stripeprovider.Config{
		APIKey: apiKey, WebhookSecret: webhookSecret,
		WebhookTolerance: webhookTolerance, IgnoreAPIVersionMismatch: ignoreVersionMismatch,
	})
	if err != nil {
		return newBundle(nil, err, nil)
	}
	return newBundle(provider, nil, nil)
}

// NewBundle exposes the capabilities implemented by provider. It is the generic
// extension point for host-configured Stripe, PayPal, or other providers.
func NewBundle(provider payments.Provider) compiler.Bundle {
	return newBundle(provider, nil, nil)
}

// NewBundleWithRegistry enables per-call provider routing for webhook endpoint
// registration while keeping the named default provider for other actions.
func NewBundleWithRegistry(registry *payments.Registry, defaultProviderName string) compiler.Bundle {
	if registry == nil {
		return newBundle(nil, xerr.Validation("payments: provider registry is required", payments.ErrNotConfigured), nil)
	}
	provider, err := registry.Get(defaultProviderName)
	if err != nil {
		return newBundle(nil, err, registry)
	}
	return newBundle(provider, nil, registry)
}

func newBundle(provider payments.Provider, configurationErr error, webhookRegistry *payments.Registry) compiler.Bundle {
	return compiler.Bundle{
		ID:              BundleID,
		Libraries:       []action.Library{{Name: LibraryName, Actions: paymentActions(provider, configurationErr, webhookRegistry)}},
		SourceModules:   modules,
		ExportedModules: []string{PaymentsModule},
		ArgSchemas: map[string][]compiler.ArgFieldSpec{
			"payments.checkout_create": {{Name: "customer_email", Kind: compiler.ArgSecret}},
			"payments.webhook_verify": {
				{Name: "payload", Kind: compiler.ArgSecret},
				{Name: "signature", Kind: compiler.ArgSecret},
			},
		},
		AcceptedOptions: []string{"api_key_env", "webhook_secret_env", "webhook_tolerance", "ignore_api_version_mismatch"},
	}
}

func optionOr(options map[string]string, name, fallback string) string {
	if value := options[name]; value != "" {
		return value
	}
	return fallback
}

func parseWebhookTolerance(value string) (time.Duration, error) {
	if value == "" {
		return 0, nil
	}
	tolerance, err := time.ParseDuration(value)
	if err != nil || tolerance <= 0 || tolerance > 5*time.Minute {
		return 0, xerr.Validation("payments: webhook_tolerance must be a positive duration no greater than 5m", payments.ErrInvalidRequest)
	}
	return tolerance, nil
}
