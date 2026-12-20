package oidcserver

import (
	"context"
	"net/http"
	"slices"
	"strings"

	g "github.com/luikyv/go-oidc/pkg/goidc"
	"github.com/pangolin-framework/pangolin/modules/identity"
)

// SessionResolver returns a candidate local Identity session token. An empty
// token means no session. An error means the authority could not be consulted.
type SessionResolver interface {
	Resolve(context.Context, SessionRequest) (string, error)
}

type SessionRequest struct {
	Tenant, ClientID string
	Request          *http.Request
}

type OPSession struct{}

func (OPSession) Resolve(_ context.Context, in SessionRequest) (string, error) {
	return cookie(in.Request, "sid"), nil
}

// AuthenticationProvider chooses methods for the current trusted tenant/client.
// The provider must not retain request data or a UOW beyond this call.
type AuthenticationProvider interface {
	Methods(context.Context, LoginContext) (LoginMethods, error)
}
type LoginContext struct {
	Tenant, ClientID string
	Identity         Identity
}
type LoginMethods struct {
	Password func(context.Context, identity.LoginRequest) (string, error)
	External map[string]ExternalMethod
}

// Begin and Complete run outside any OP transaction. Complete may return only
// a newly issued local Identity session token after verified account linking.
type ExternalMethod struct {
	Label    string
	Begin    func(ctx context.Context) (redirect, state string, err error)
	Complete func(ctx context.Context, state, code string) (sessionToken string, err error)
}

type LocalAuthentication struct{}

func (LocalAuthentication) Methods(_ context.Context, in LoginContext) (LoginMethods, error) {
	return LoginMethods{Password: func(ctx context.Context, req identity.LoginRequest) (string, error) {
		result, err := in.Identity.Login(ctx, req)
		if err != nil {
			return "", err
		}
		if result.Account.TenantID != in.Tenant {
			return "", invalid
		}
		return result.SessionToken, nil
	}}, nil
}

func (s *Server) methods(ctx context.Context, x *g.AuthnSession) (LoginMethods, error) {
	m, err := s.cfg.Authentication.Methods(ctx, LoginContext{s.cfg.Tenant, x.ClientID, s.cfg.Identity})
	if err != nil {
		return LoginMethods{}, err
	}
	// The upstream adapter does not attest the upstream auth_time or MFA.
	if x.MaxAuthnAgeSecs != nil || slices.Contains(strings.Fields(string(x.Prompt)), "login") || s.cfg.RequireMFA {
		m.External = nil
	}
	for id, ext := range m.External {
		if !identifier.MatchString(id) || strings.TrimSpace(ext.Label) == "" || ext.Begin == nil || ext.Complete == nil {
			return LoginMethods{}, invalid
		}
	}
	if m.Password == nil && len(m.External) == 0 {
		return LoginMethods{}, denied
	}
	return m, nil
}

func (s *Server) verify(ctx context.Context, token string) (identity.Session, identity.Account, bool) {
	if token == "" {
		return identity.Session{}, identity.Account{}, false
	}
	sess, acc, err := s.cfg.Identity.VerifySession(ctx, token)
	valid := err == nil && sess.ID != "" && sess.TenantID == s.cfg.Tenant && acc.TenantID == s.cfg.Tenant && acc.ID != "" && acc.ID == sess.AccountID && (!s.cfg.RequireMFA && !acc.TOTPEnabled || sess.MFAVerified)
	// Recheck the Identity tenant's current MFA policy, including sessions
	// issued by an external login or before MFA became mandatory.
	if valid && !sess.MFAVerified {
		valid = s.cfg.Identity.CheckSession(ctx, s.cfg.Tenant, acc.ID, sess.ID) == nil
	}
	return sess, acc, valid
}
