package aiworkspace

import (
	"strconv"
	"strings"

	"github.com/pangolin-framework/pangolin/kernel/config"
	"github.com/pangolin-framework/pangolin/kernel/module"
	"github.com/pangolin-framework/pangolin/kernel/options"
)

// Settings configures optional modules/aiworkspace startup defaults.
type Settings struct {
	Enabled               bool
	DefaultTemplateID     string
	AllowInsecureLoopback bool
}

// DefaultSettings returns safe baseline settings for modules/aiworkspace.
func DefaultSettings() Settings {
	return Settings{
		Enabled:               true,
		DefaultTemplateID:     "",
		AllowInsecureLoopback: false,
	}
}

// Clone returns an isolated copy of Settings.
func (s Settings) Clone() Settings { return s }

// Validate checks Settings invariants.
func (s Settings) Validate() error {
	if strings.ContainsAny(s.DefaultTemplateID, "\r\n\t ") {
		return options.NewFieldError("default_template_id", "must_not_contain_whitespace")
	}
	return nil
}

// BindSettings reads aiworkspace.* keys from config.Reader.
func BindSettings(r config.Reader, s *Settings) error {
	if r == nil || s == nil {
		return nil
	}
	if v, ok := r.Lookup("aiworkspace.enabled"); ok {
		b, err := strconv.ParseBool(strings.TrimSpace(v))
		if err != nil {
			return options.NewFieldError("enabled", "invalid_bool")
		}
		s.Enabled = b
	}
	if v, ok := r.Lookup("aiworkspace.default_template_id"); ok {
		s.DefaultTemplateID = strings.TrimSpace(v)
	}
	if v, ok := r.Lookup("aiworkspace.allow_insecure_loopback"); ok {
		b, err := strconv.ParseBool(strings.TrimSpace(v))
		if err != nil {
			return options.NewFieldError("allow_insecure_loopback", "invalid_bool")
		}
		s.AllowInsecureLoopback = b
	}
	return nil
}

// Module registers aiworkspace startup options for Root-composed applications.
//
//archguard:allow-unregistered-module reason=optional AI workspace module
type Module struct {
	module.Base
	ConfigureOptions []options.Configure[Settings]
}

// NewModule constructs the optional modules/aiworkspace Root module.
func NewModule(cfgOpts ...options.Configure[Settings]) *Module {
	return &Module{
		Base: module.Base{
			Name:    "aiworkspace",
			Version: "0.9.0-dev",
		},
		ConfigureOptions: append([]options.Configure[Settings](nil), cfgOpts...),
	}
}

// Configure registers typed aiworkspace.Settings via kernel/options.
func (m *Module) Configure(b module.RootBuilder) error {
	return options.Add(b, options.Spec[Settings]{
		Defaults:  DefaultSettings,
		Configure: m.ConfigureOptions,
		Bind:      BindSettings,
		Validate:  func(s Settings) error { return s.Validate() },
		Clone:     func(s Settings) Settings { return s.Clone() },
	})
}
