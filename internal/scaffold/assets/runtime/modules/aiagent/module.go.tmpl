package aiagent

import (
	"strconv"
	"strings"

	"github.com/pangolin-framework/pangolin/kernel/config"
	"github.com/pangolin-framework/pangolin/kernel/module"
	"github.com/pangolin-framework/pangolin/kernel/options"
)

// Settings configures bounded multi-turn agent limits.
type Settings struct {
	MaxSteps           int
	MaxToolCalls       int
	MaxTokenBudget     int64
	MaxToolOutputBytes int
	RequireDurable     bool
}

// DefaultSettings returns safe baseline defaults for modules/aiagent.
func DefaultSettings() Settings {
	return Settings{
		MaxSteps:           12,
		MaxToolCalls:       24,
		MaxTokenBudget:     200_000,
		MaxToolOutputBytes: 64 << 10,
	}
}

// Clone returns an isolated copy of Settings.
func (s Settings) Clone() Settings { return s }

// Validate checks positive finite limits.
func (s Settings) Validate() error {
	if s.MaxSteps <= 0 {
		return options.NewFieldError("max_steps", "must_be_positive")
	}
	if s.MaxToolCalls <= 0 {
		return options.NewFieldError("max_tool_calls", "must_be_positive")
	}
	if s.MaxTokenBudget <= 0 {
		return options.NewFieldError("max_token_budget", "must_be_positive")
	}
	if s.MaxToolOutputBytes <= 0 {
		return options.NewFieldError("max_tool_output_bytes", "must_be_positive")
	}
	return nil
}

// BindSettings reads aiagent.* keys from config.Reader.
func BindSettings(r config.Reader, s *Settings) error {
	if r == nil || s == nil {
		return nil
	}
	if v, ok := r.Lookup("aiagent.max_steps"); ok {
		n, err := strconv.Atoi(strings.TrimSpace(v))
		if err != nil {
			return options.NewFieldError("max_steps", "invalid_integer")
		}
		s.MaxSteps = n
	}
	if v, ok := r.Lookup("aiagent.max_tool_calls"); ok {
		n, err := strconv.Atoi(strings.TrimSpace(v))
		if err != nil {
			return options.NewFieldError("max_tool_calls", "invalid_integer")
		}
		s.MaxToolCalls = n
	}
	if v, ok := r.Lookup("aiagent.max_token_budget"); ok {
		n, err := strconv.ParseInt(strings.TrimSpace(v), 10, 64)
		if err != nil {
			return options.NewFieldError("max_token_budget", "invalid_integer")
		}
		s.MaxTokenBudget = n
	}
	if v, ok := r.Lookup("aiagent.max_tool_output_bytes"); ok {
		n, err := strconv.Atoi(strings.TrimSpace(v))
		if err != nil {
			return options.NewFieldError("max_tool_output_bytes", "invalid_integer")
		}
		s.MaxToolOutputBytes = n
	}
	if v, ok := r.Lookup("aiagent.require_durable"); ok {
		b, err := strconv.ParseBool(strings.TrimSpace(v))
		if err != nil {
			return options.NewFieldError("require_durable", "invalid_bool")
		}
		s.RequireDurable = b
	}
	return nil
}

// Module registers aiagent startup options for Root-composed applications.
//
//archguard:allow-unregistered-module reason=optional AI agent module
type Module struct {
	module.Base
	ConfigureOptions []options.Configure[Settings]
}

// NewModule constructs the optional modules/aiagent Root module.
func NewModule(cfgOpts ...options.Configure[Settings]) *Module {
	return &Module{
		Base: module.Base{
			Name:    "aiagent",
			Version: "0.9.0-dev",
		},
		ConfigureOptions: append([]options.Configure[Settings](nil), cfgOpts...),
	}
}

// Configure registers typed aiagent.Settings via kernel/options.
func (m *Module) Configure(b module.RootBuilder) error {
	return options.Add(b, options.Spec[Settings]{
		Defaults:  DefaultSettings,
		Configure: m.ConfigureOptions,
		Bind:      BindSettings,
		Validate:  func(s Settings) error { return s.Validate() },
		Clone:     func(s Settings) Settings { return s.Clone() },
	})
}
