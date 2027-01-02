package mail

import (
	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/kernel/module"
)

// Module wires modules/mail.Service into a panGOlin Root host, injecting the
// host's clock.Clock when unset in Config. Supply Config.TransportFactory (for
// example gomail.NewFactory()) or Config.StaticMailer; otherwise sends fail
// closed with mail.ErrTransportUnavailable.
//
//archguard:allow-unregistered-module reason=optional mail management module
type Module struct {
	module.Base
	Config Config
}

var (
	_ module.MetadataProvider = (*Module)(nil)
	_ module.Configurer       = (*Module)(nil)
)

// ModuleMetadata implements module.MetadataProvider.
func (*Module) ModuleMetadata() module.Metadata {
	return module.Metadata{
		Name:    "mail",
		Version: "0.12.0-dev",
	}
}

// Configure constructs and exports *Service via Root DI.
func (m *Module) Configure(b module.RootBuilder) error {
	cfg := m.Config
	if err := module.AddSingleton(b.Services(), func(clk clock.Clock) (*Service, error) {
		local := cfg
		if local.Clock == nil {
			local.Clock = clk
		}
		return NewService(local)
	}); err != nil {
		return err
	}
	return b.Services().Export(module.Service[*Service]())
}
