package ai

import (
	"strconv"
	"strings"

	"github.com/pangolin-framework/pangolin/kernel/config"
	"github.com/pangolin-framework/pangolin/kernel/module"
	"github.com/pangolin-framework/pangolin/kernel/options"
)

// Settings holds provider-neutral startup limits for AI operations.
type Settings struct {
	DefaultModel       string
	MaxOutputBytes     int64
}

// DefaultSettings returns baseline settings for modules/ai.
func DefaultSettings() Settings {
	return Settings{
		MaxOutputBytes: 1 << 20,
	}
}

// Clone returns an isolated copy of Settings.
func (s Settings) Clone() Settings { return s }

// Validate checks positive finite bounds without leaking raw config values.
func (s Settings) Validate() error {
	if s.MaxOutputBytes <= 0 {
		return options.NewFieldError("max_output_bytes", "must_be_positive")
	}
	return nil
}

// BindSettings reads ai.* configuration keys into Settings.
func BindSettings(r config.Reader, s *Settings) error {
	if r == nil || s == nil {
		return nil
	}
	if v, ok := r.Lookup("ai.default_model"); ok {
		s.DefaultModel = strings.TrimSpace(v)
	}
	if v, ok := r.Lookup("ai.max_output_bytes"); ok {
		n, err := strconv.ParseInt(strings.TrimSpace(v), 10, 64)
		if err != nil {
			return options.NewFieldError("max_output_bytes", "invalid_integer")
		}
		s.MaxOutputBytes = n
	}
	return nil
}

// Module registers modules/ai startup options for Root-composed applications.
//
//archguard:allow-unregistered-module reason=optional provider-neutral AI module
type Module struct {
	module.Base
	ConfigureOptions []options.Configure[Settings]
}

// NewModule constructs an optional modules/ai Root module.
func NewModule(cfgOpts ...options.Configure[Settings]) *Module {
	return &Module{
		Base: module.Base{
			Name:    "ai",
			Version: "0.9.0-dev",
		},
		ConfigureOptions: append([]options.Configure[Settings](nil), cfgOpts...),
	}
}

// Configure registers typed ai.Settings via kernel/options.
func (m *Module) Configure(b module.RootBuilder) error {
	return options.Add(b, options.Spec[Settings]{
		Defaults:  DefaultSettings,
		Configure: m.ConfigureOptions,
		Bind:      BindSettings,
		Validate:  func(s Settings) error { return s.Validate() },
		Clone:     func(s Settings) Settings { return s.Clone() },
	})
}
