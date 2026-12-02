package access

import (
	"fmt"
	"math"
	"strings"
)

// AccessConfig groups request authentication providers.
type AccessConfig struct {
	// Providers lists configured authentication providers.
	Providers []AccessProvider `yaml:"providers,omitempty" json:"providers,omitempty"`
}

// BillingMode selects how usage and spending limits are accounted for a client API key.
type BillingMode string

const (
	// BillingModeUnlimited allows unrestricted usage while still recording spend.
	BillingModeUnlimited BillingMode = "unlimited"
	// BillingModePostpaid grants a monthly credit limit that resets each calendar month,
	// while consuming any prepaid wallet balance first.
	BillingModePostpaid BillingMode = "postpaid"
	// BillingModePrepaid deducts usage from the prepaid wallet balance, optionally up to
	// an overdraft protection limit.
	BillingModePrepaid BillingMode = "prepaid"
)

// BillingPolicy is the validated, normalized billing policy for an APIKeyEntry.
type BillingPolicy struct {
	Mode               BillingMode
	MonthlyCreditLimit float64
	OverdraftLimit     float64
}

// APIKeyEntry describes a client API key accepted by the proxy.
//
// BillingMode selects between "unlimited", "postpaid", and "prepaid".
//   - postpaid requires MonthlyCreditLimit > 0 and forbids OverdraftLimit.
//   - prepaid allows optional OverdraftLimit >= 0 (default 0) and forbids MonthlyCreditLimit.
//   - unlimited forbids both limits.
//
// When BillingMode is omitted, setting MonthlyCreditLimit infers postpaid,
// setting OverdraftLimit infers prepaid, and omitting both infers unlimited.
//
// Models is an optional allowlist of client-visible model patterns. When it is
// non-empty, the key may only use models matching at least one pattern.
// ExcludedModels is an optional denylist applied after Models; a matching model
// is always rejected. Patterns use case-insensitive '*' wildcards. When both
// lists are empty, the key may use every model.
type APIKeyEntry struct {
	Key                string      `yaml:"key" json:"key"`
	Name               string      `yaml:"name,omitempty" json:"name,omitempty"`
	BillingMode        BillingMode `yaml:"billing-mode,omitempty" json:"billing-mode,omitempty"`
	MonthlyCreditLimit *float64    `yaml:"monthly-credit-limit,omitempty" json:"monthly-credit-limit,omitempty"`
	OverdraftLimit     *float64    `yaml:"overdraft-limit,omitempty" json:"overdraft-limit,omitempty"`
	Models             []string    `yaml:"models,omitempty" json:"models,omitempty"`
	ExcludedModels     []string    `yaml:"excluded-models,omitempty" json:"excluded-models,omitempty"`
}

// ResolveBillingPolicy validates and normalizes the billing configuration of an APIKeyEntry.
func (e APIKeyEntry) ResolveBillingPolicy() (BillingPolicy, error) {
	if e.MonthlyCreditLimit != nil && (math.IsNaN(*e.MonthlyCreditLimit) || math.IsInf(*e.MonthlyCreditLimit, 0)) {
		return BillingPolicy{}, fmt.Errorf("monthly-credit-limit must be a finite number")
	}
	if e.OverdraftLimit != nil && (math.IsNaN(*e.OverdraftLimit) || math.IsInf(*e.OverdraftLimit, 0)) {
		return BillingPolicy{}, fmt.Errorf("overdraft-limit must be a finite number")
	}

	mode := BillingMode(strings.ToLower(strings.TrimSpace(string(e.BillingMode))))
	if mode == "" {
		switch {
		case e.MonthlyCreditLimit != nil && e.OverdraftLimit != nil:
			return BillingPolicy{}, fmt.Errorf("monthly-credit-limit and overdraft-limit cannot both be set")
		case e.MonthlyCreditLimit != nil:
			mode = BillingModePostpaid
		case e.OverdraftLimit != nil:
			mode = BillingModePrepaid
		default:
			mode = BillingModeUnlimited
		}
	}

	switch mode {
	case BillingModeUnlimited:
		if e.MonthlyCreditLimit != nil {
			return BillingPolicy{}, fmt.Errorf("unlimited billing-mode cannot set monthly-credit-limit")
		}
		if e.OverdraftLimit != nil {
			return BillingPolicy{}, fmt.Errorf("unlimited billing-mode cannot set overdraft-limit")
		}
		return BillingPolicy{Mode: BillingModeUnlimited}, nil

	case BillingModePostpaid:
		if e.OverdraftLimit != nil {
			return BillingPolicy{}, fmt.Errorf("postpaid billing-mode cannot set overdraft-limit")
		}
		if e.MonthlyCreditLimit == nil || *e.MonthlyCreditLimit <= 0 {
			return BillingPolicy{}, fmt.Errorf("postpaid billing-mode requires monthly-credit-limit > 0")
		}
		return BillingPolicy{
			Mode:               BillingModePostpaid,
			MonthlyCreditLimit: *e.MonthlyCreditLimit,
		}, nil

	case BillingModePrepaid:
		if e.MonthlyCreditLimit != nil {
			return BillingPolicy{}, fmt.Errorf("prepaid billing-mode cannot set monthly-credit-limit")
		}
		overdraft := 0.0
		if e.OverdraftLimit != nil {
			if *e.OverdraftLimit < 0 {
				return BillingPolicy{}, fmt.Errorf("prepaid billing-mode requires overdraft-limit >= 0")
			}
			overdraft = *e.OverdraftLimit
		}
		return BillingPolicy{
			Mode:           BillingModePrepaid,
			OverdraftLimit: overdraft,
		}, nil

	default:
		return BillingPolicy{}, fmt.Errorf("invalid billing-mode %q", e.BillingMode)
	}
}

// AccessProvider describes a request authentication provider entry.
type AccessProvider struct {
	// Name is the instance identifier for the provider.
	Name string `yaml:"name" json:"name"`

	// Type selects the provider implementation registered via the SDK.
	Type string `yaml:"type" json:"type"`

	// SDK optionally names a third-party SDK module providing this provider.
	SDK string `yaml:"sdk,omitempty" json:"sdk,omitempty"`

	// APIKeys lists inline keys for providers that require them.
	APIKeys []string `yaml:"api-keys,omitempty" json:"api-keys,omitempty"`

	// Config passes provider-specific options to the implementation.
	Config map[string]any `yaml:"config,omitempty" json:"config,omitempty"`
}

const (
	// AccessProviderTypeConfigAPIKey is the built-in provider validating inline API keys.
	AccessProviderTypeConfigAPIKey = "config-api-key"

	// DefaultAccessProviderName is applied when no provider name is supplied.
	DefaultAccessProviderName = "config-inline"
)

// MakeInlineAPIKeyProvider constructs an inline API key provider configuration.
// It returns nil when no keys are supplied.
func MakeInlineAPIKeyProvider(keys []string) *AccessProvider {
	if len(keys) == 0 {
		return nil
	}
	provider := &AccessProvider{
		Name:    DefaultAccessProviderName,
		Type:    AccessProviderTypeConfigAPIKey,
		APIKeys: append([]string(nil), keys...),
	}
	return provider
}
