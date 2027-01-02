package gomail

import (
	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/kernel/module"
	pmail "github.com/pangolin-framework/pangolin/platform/mail"
)

// Module exports platform/mail.TransportFactory backed by wneessen/go-mail.
// When Options is non-nil, it also constructs and exports a singleton
// platform/mail.Mailer (injecting the host's clock.Clock when Options.Clock is nil).
//
//archguard:allow-unregistered-module reason=optional SMTP transport sub-module
type Module struct {
	module.Base
	Options *pmail.TransportOptions
}

var (
	_ module.MetadataProvider = (*Module)(nil)
	_ module.Configurer       = (*Module)(nil)
)

// ModuleMetadata implements module.MetadataProvider.
func (*Module) ModuleMetadata() module.Metadata {
	return module.Metadata{
		Name:    "platform/mail/gomail",
		Version: "0.12.0-dev",
	}
}

// Configure registers and exports mail.TransportFactory (and optionally mail.Mailer).
func (m *Module) Configure(b module.RootBuilder) error {
	if err := module.AddAndExportSingleton[pmail.TransportFactory](b.Services(), func() *Factory {
		return NewFactory()
	}); err != nil {
		return err
	}
	if m != nil && m.Options != nil {
		opts := *m.Options
		if err := module.AddAndExportSingleton[pmail.Mailer](b.Services(), func(clk clock.Clock) (*Mailer, error) {
			local := opts
			if local.Clock == nil {
				local.Clock = clk
			}
			return New(local)
		}); err != nil {
			return err
		}
	}
	return nil
}
