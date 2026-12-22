package aitools

import (
	"strconv"
	"strings"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/config"
	"github.com/pangolin-framework/pangolin/kernel/module"
	"github.com/pangolin-framework/pangolin/kernel/options"
)

// Settings configures bounded tool payload limits and approval durability.
type Settings struct {
	MaxInputBytes           int64
	MaxOutputBytes          int64
	DefaultApprovalTTL      time.Duration
	RequireDurableApprovals bool
}

// DefaultSettings returns safe baseline runtime defaults for aitools.
func DefaultSettings() Settings {
	return Settings{
		MaxInputBytes:           1 << 20,
		MaxOutputBytes:          4 << 20,
		DefaultApprovalTTL:      24 * time.Hour,
		RequireDurableApprovals: false,
	}
}

// Clone returns an isolated copy of Settings.
func (s Settings) Clone() Settings { return s }

// Validate enforces positive finite limits on Settings.
func (s Settings) Validate() error {
	if s.MaxInputBytes <= 0 {
		return options.NewFieldError("max_input_bytes", "must_be_positive")
	}
	if s.MaxOutputBytes <= 0 {
		return options.NewFieldError("max_output_bytes", "must_be_positive")
	}
	if s.DefaultApprovalTTL <= 0 {
		return options.NewFieldError("default_approval_ttl", "must_be_positive")
	}
	return nil
}

// BindSettings reads aitools.* keys from config.Reader without exposing raw values.
func BindSettings(r config.Reader, s *Settings) error {
	if r == nil || s == nil {
		return nil
	}
	if v, ok := r.Lookup("aitools.max_input_bytes"); ok {
		n, err := strconv.ParseInt(strings.TrimSpace(v), 10, 64)
		if err != nil {
			return options.NewFieldError("max_input_bytes", "invalid_integer")
		}
		s.MaxInputBytes = n
	}
	if v, ok := r.Lookup("aitools.max_output_bytes"); ok {
		n, err := strconv.ParseInt(strings.TrimSpace(v), 10, 64)
		if err != nil {
			return options.NewFieldError("max_output_bytes", "invalid_integer")
		}
		s.MaxOutputBytes = n
	}
	if v, ok := r.Lookup("aitools.default_approval_ttl"); ok {
		d, err := time.ParseDuration(strings.TrimSpace(v))
		if err != nil {
			return options.NewFieldError("default_approval_ttl", "invalid_duration")
		}
		s.DefaultApprovalTTL = d
	}
	if v, ok := r.Lookup("aitools.require_durable_approvals"); ok {
		b, err := strconv.ParseBool(strings.TrimSpace(v))
		if err != nil {
			return options.NewFieldError("require_durable_approvals", "invalid_bool")
		}
		s.RequireDurableApprovals = b
	}
	return nil
}

// Module registers aitools startup options for Root-composed applications.
//
//archguard:allow-unregistered-module reason=optional AI tools module
type Module struct {
	module.Base
	ConfigureOptions []options.Configure[Settings]
}

// NewModule returns an aitools Root module configured with safe defaults.
func NewModule(cfgOpts ...options.Configure[Settings]) *Module {
	return &Module{
		Base: module.Base{
			Name:    "aitools",
			Version: "0.9.0-dev",
		},
		ConfigureOptions: append([]options.Configure[Settings](nil), cfgOpts...),
	}
}

// Configure registers typed aitools.Settings via kernel/options.
func (m *Module) Configure(b module.RootBuilder) error {
	return options.Add(b, options.Spec[Settings]{
		Defaults:  DefaultSettings,
		Configure: m.ConfigureOptions,
		Bind:      BindSettings,
		Validate:  func(s Settings) error { return s.Validate() },
		Clone:     func(s Settings) Settings { return s.Clone() },
	})
}
