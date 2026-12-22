package openai

import (
	"strconv"
	"strings"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/config"
	"github.com/pangolin-framework/pangolin/kernel/module"
	"github.com/pangolin-framework/pangolin/kernel/options"
)

// Settings configures the optional OpenAI Root module (excluding raw secrets).
type Settings struct {
	BaseURL              string
	AllowInsecureBaseURL bool
	Organization         string
	Project              string
	DefaultModel         string
	Timeout              time.Duration
	MaxRetries           int
}

// DefaultSettings returns safe baseline settings for modules/ai/openai.
func DefaultSettings() Settings {
	return Settings{
		Timeout:    60 * time.Second,
		MaxRetries: 2,
	}
}

// Clone returns an isolated copy of Settings.
func (s Settings) Clone() Settings { return s }

// Validate checks positive timeout and non-negative retry bounds.
func (s Settings) Validate() error {
	if s.Timeout <= 0 {
		return options.NewFieldError("timeout", "must_be_positive")
	}
	if s.MaxRetries < 0 {
		return options.NewFieldError("max_retries", "must_be_non_negative")
	}
	return nil
}

// BindSettings reads ai.openai.* settings from config.Reader.
func BindSettings(r config.Reader, s *Settings) error {
	if r == nil || s == nil {
		return nil
	}
	if v, ok := r.Lookup("ai.openai.base_url"); ok {
		s.BaseURL = strings.TrimSpace(v)
	}
	if v, ok := r.Lookup("ai.openai.default_model"); ok {
		s.DefaultModel = strings.TrimSpace(v)
	}
	if v, ok := r.Lookup("ai.openai.timeout"); ok {
		d, err := time.ParseDuration(strings.TrimSpace(v))
		if err != nil {
			return options.NewFieldError("timeout", "invalid_duration")
		}
		s.Timeout = d
	}
	if v, ok := r.Lookup("ai.openai.max_retries"); ok {
		n, err := strconv.Atoi(strings.TrimSpace(v))
		if err != nil {
			return options.NewFieldError("max_retries", "invalid_integer")
		}
		s.MaxRetries = n
	}
	return nil
}

// Module registers OpenAI adapter startup options.
//
//archguard:allow-unregistered-module reason=optional OpenAI sub-module
type Module struct {
	module.Base
	ConfigureOptions []options.Configure[Settings]
}

// NewModule creates the optional OpenAI Root module.
func NewModule(cfgOpts ...options.Configure[Settings]) *Module {
	return &Module{
		Base: module.Base{
			Name:    "ai.openai",
			Version: "0.9.0-dev",
		},
		ConfigureOptions: append([]options.Configure[Settings](nil), cfgOpts...),
	}
}

// Configure registers typed openai.Settings via kernel/options.
func (m *Module) Configure(b module.RootBuilder) error {
	return options.Add(b, options.Spec[Settings]{
		Defaults:  DefaultSettings,
		Configure: m.ConfigureOptions,
		Bind:      BindSettings,
		Validate:  func(s Settings) error { return s.Validate() },
		Clone:     func(s Settings) Settings { return s.Clone() },
	})
}
