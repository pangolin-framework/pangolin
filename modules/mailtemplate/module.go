package mailtemplate

import (
	kcache "github.com/pangolin-framework/pangolin/kernel/cache"
	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/kernel/module"
	pmt "github.com/pangolin-framework/pangolin/platform/mailtemplate"
)

// Module wires modules/mailtemplate.Service and exports *platform/mailtemplate.Engine.
//
//archguard:allow-unregistered-module reason=optional mail template management module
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
		Name:    "mailtemplate",
		Version: "0.12.0-dev",
	}
}

// Configure builds and exports *Service and *platform/mailtemplate.Engine via Root DI.
func (m *Module) Configure(b module.RootBuilder) error {
	cfg := m.Config
	if err := module.AddSingleton(b.Services(), func(clk clock.Clock, cache kcache.Store) (*Service, error) {
		local := cfg
		if local.Clock == nil {
			local.Clock = clk
		}
		if kcache.IsNilStore(local.Cache) {
			local.Cache = cache
		}
		return NewService(local)
	}); err != nil {
		return err
	}
	if err := b.Services().Export(module.Service[*Service]()); err != nil {
		return err
	}
	if err := module.AddSingleton(b.Services(), func(svc *Service) *pmt.Engine {
		return svc.Engine()
	}); err != nil {
		return err
	}
	return b.Services().Export(module.Service[*pmt.Engine]())
}
