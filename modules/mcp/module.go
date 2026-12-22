package mcp

import (
	"strconv"
	"strings"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/config"
	"github.com/pangolin-framework/pangolin/kernel/module"
	"github.com/pangolin-framework/pangolin/kernel/options"
)

// Settings configures the optional modules/mcp Root module.
type Settings struct {
	Mode              ScopeMode
	EnvelopeField     string
	PageSize          int
	RequestTimeout    time.Duration
	AllowPrivateHosts bool
	AllowInsecureHTTP bool
}

// DefaultSettings returns safe baseline settings (MultiOrg ready, SSRF closed).
func DefaultSettings() Settings {
	return Settings{
		Mode:           ScopeModeMultiOrg,
		EnvelopeField:  "_pangolin_scope",
		PageSize:       50,
		RequestTimeout: 15 * time.Second,
	}
}

// Clone returns an isolated copy of Settings.
func (s Settings) Clone() Settings { return s }

// Validate checks positive bounds and valid scope mode.
func (s Settings) Validate() error {
	if s.Mode > ScopeModeFixedOwner {
		return options.NewFieldError("mode", "invalid_scope_mode")
	}
	if s.PageSize <= 0 || s.PageSize > 500 {
		return options.NewFieldError("page_size", "out_of_range")
	}
	if s.RequestTimeout <= 0 {
		return options.NewFieldError("request_timeout", "must_be_positive")
	}
	return nil
}

// BindSettings reads mcp.* keys from config.Reader.
func BindSettings(r config.Reader, s *Settings) error {
	if r == nil || s == nil {
		return nil
	}
	if v, ok := r.Lookup("mcp.envelope_field"); ok {
		s.EnvelopeField = strings.TrimSpace(v)
	}
	if v, ok := r.Lookup("mcp.page_size"); ok {
		n, err := strconv.Atoi(strings.TrimSpace(v))
		if err != nil {
			return options.NewFieldError("page_size", "invalid_integer")
		}
		s.PageSize = n
	}
	if v, ok := r.Lookup("mcp.request_timeout"); ok {
		d, err := time.ParseDuration(strings.TrimSpace(v))
		if err != nil {
			return options.NewFieldError("request_timeout", "invalid_duration")
		}
		s.RequestTimeout = d
	}
	if v, ok := r.Lookup("mcp.mode"); ok {
		switch strings.ToLower(strings.TrimSpace(v)) {
		case "tenant_only":
			s.Mode = ScopeModeTenantOnly
		case "multi_org":
			s.Mode = ScopeModeMultiOrg
		case "fixed_owner":
			s.Mode = ScopeModeFixedOwner
		default:
			return options.NewFieldError("mode", "invalid_scope_mode")
		}
	}
	return nil
}

// Module registers MCP startup options for Root-composed applications.
//
//archguard:allow-unregistered-module reason=optional MCP sub-module
type Module struct {
	module.Base
	ConfigureOptions []options.Configure[Settings]
}

// NewModule constructs the optional modules/mcp Root module.
func NewModule(cfgOpts ...options.Configure[Settings]) *Module {
	return &Module{
		Base: module.Base{
			Name:    "mcp",
			Version: "0.9.0-dev",
		},
		ConfigureOptions: append([]options.Configure[Settings](nil), cfgOpts...),
	}
}

// Configure registers typed mcp.Settings via kernel/options.
func (m *Module) Configure(b module.RootBuilder) error {
	return options.Add(b, options.Spec[Settings]{
		Defaults:  DefaultSettings,
		Configure: m.ConfigureOptions,
		Bind:      BindSettings,
		Validate:  func(s Settings) error { return s.Validate() },
		Clone:     func(s Settings) Settings { return s.Clone() },
	})
}
