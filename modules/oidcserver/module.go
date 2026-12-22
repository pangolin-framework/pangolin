package oidcserver

import (
	"context"

	"github.com/pangolin-framework/pangolin/kernel/module"
)

// Module constructs tenant handlers after Root DI has sealed the authentication providers.
type Module struct {
	Tenants []Config
	servers map[string]*Server
}

func (*Module) Configure(b module.RootBuilder) error {
	if e := module.AddAndExportSingleton[SessionResolver](b.Services(), func() *OPSession { return &OPSession{} }); e != nil {
		return e
	}
	if e := module.AddAndExportSingleton[ACRProvider](b.Services(), func() *NoACR { return &NoACR{} }); e != nil {
		return e
	}
	if e := module.AddAndExportSingleton[UserInfoClaimsProvider](b.Services(), func() *NoUserInfoClaims { return &NoUserInfoClaims{} }); e != nil {
		return e
	}
	return module.AddAndExportSingleton[AuthenticationProvider](b.Services(), func() *LocalAuthentication { return &LocalAuthentication{} })
}

func (m *Module) Start(ctx context.Context, r module.Runtime) error {
	if len(m.Tenants) == 0 {
		return invalid
	}
	sessions, e := module.Resolve[SessionResolver](ctx, r.Services())
	if e != nil {
		return e
	}
	auth, e := module.Resolve[AuthenticationProvider](ctx, r.Services())
	if e != nil {
		return e
	}
	acr, e := module.Resolve[ACRProvider](ctx, r.Services())
	if e != nil {
		return e
	}
	profile, e := module.Resolve[UserInfoClaimsProvider](ctx, r.Services())
	if e != nil {
		return e
	}
	servers := make(map[string]*Server, len(m.Tenants))
	for _, cfg := range m.Tenants {
		if cfg.ACR != nil || cfg.UserInfo != nil || cfg.Sessions != nil || cfg.Authentication != nil || servers[cfg.Tenant] != nil {
			return invalid
		}
		cfg.ACR, cfg.UserInfo = acr, profile
		cfg.Sessions, cfg.Authentication = sessions, auth
		s, e := New(ctx, cfg)
		if e != nil {
			return e
		}
		servers[cfg.Tenant] = s
	}
	m.servers = servers
	return nil
}

// Server is available after StartRoot succeeds.
func (m *Module) Server(tenant string) (*Server, bool) {
	s, ok := m.servers[tenant]
	return s, ok
}
