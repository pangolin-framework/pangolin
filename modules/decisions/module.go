package decisions

import (
	"context"

	"github.com/pangolin-framework/pangolin/kernel/module"
)

// Module wires decisions.Service into a panGOlin Root host and runs startup
// integrity validation before traffic is served.
//
//archguard:allow-unregistered-module reason=optional engine-neutral decisions module
type Module struct {
	module.Base
	Service *Service
}

// NewModule creates a decisions Module wrapping svc.
func NewModule(svc *Service) *Module {
	return &Module{
		Base: module.Base{
			Name:    "decisions",
			Version: "0.12.0-dev",
		},
		Service: svc,
	}
}

// Start validates all registered decision declarations and providers.
func (m *Module) Start(context.Context) error {
	if m == nil || m.Service == nil {
		return ErrInvalid
	}
	return m.Service.Validate()
}
