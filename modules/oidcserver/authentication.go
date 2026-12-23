package oidcserver

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"
	"time"

	g "github.com/luikyv/go-oidc/pkg/goidc"
)

// Identity is the local session authority for a tenant. CheckSession is
// read-only and must not extend a session's idle deadline.
type Identity interface {
	VerifySession(context.Context, string) (Session, error)
	CheckSession(context.Context, string, string, string) error
	RevokeSession(context.Context, string, string, string) error
}

// Session exposes only the claims used by the OP.
type Session struct {
	ID, TenantID, AccountID, Username string
	CreatedAt, ExpiresAt              time.Time
	MFAVerified                       bool
}

// PasswordAuthenticator is optional for hosts using external login only.
type PasswordAuthenticator interface {
	Login(context.Context, LoginRequest) (string, error)
}

// MFAAuthenticator delegates both steps to the same login authority.
// BeginLogin returns exactly one of a session token or a pending challenge.
type MFAAuthenticator interface {
	BeginLogin(context.Context, LoginRequest) (sessionToken, challenge string, err error)
	CompleteLogin(context.Context, FactorRequest) (string, error)
}

type FactorRequest struct {
	TenantID, Challenge, Code, RecoveryCode string
}

type LoginRequest struct {
	TenantID, Identifier, Password, TOTPCode, RecoveryCode string
}

// ErrInvalidFactor allows retrying the existing challenge with a new browser proof.
var ErrInvalidFactor = errors.New("oidc: invalid second factor")

// ErrFactorRequired is returned only when the login authority requests it.
var ErrFactorRequired = errors.New("oidc: additional authentication required")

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
	MFA      MFAAuthenticator
	Password func(context.Context, LoginRequest) (string, error)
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
	var methods LoginMethods
	if auth, ok := in.Identity.(PasswordAuthenticator); ok {
		methods.Password = auth.Login
	}
	methods.MFA, _ = in.Identity.(MFAAuthenticator)
	return methods, nil
}

// A supplied challenge provider owns both staged and single-request logins.
// An inline factor must never select a different password-only authority.
func (m LoginMethods) begin(ctx context.Context, in LoginRequest) (token, challenge string, err error) {
	if m.MFA == nil {
		if m.Password == nil {
			return "", "", denied
		}
		token, err = m.Password(ctx, in)
		return token, "", err
	}
	proof := FactorRequest{TenantID: in.TenantID, Code: in.TOTPCode, RecoveryCode: in.RecoveryCode}
	in.TOTPCode, in.RecoveryCode = "", ""
	token, challenge, err = m.MFA.BeginLogin(ctx, in)
	if err != nil || challenge == "" || token != "" || proof.Code == "" && proof.RecoveryCode == "" {
		return token, challenge, err
	}
	proof.Challenge = challenge
	token, err = m.MFA.CompleteLogin(ctx, proof)
	return token, "", err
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
	if m.Password == nil && m.MFA == nil && len(m.External) == 0 {
		return LoginMethods{}, denied
	}
	return m, nil
}

func (s *Server) verify(ctx context.Context, token string) (Session, bool) {
	if token == "" {
		return Session{}, false
	}
	sess, err := s.cfg.Identity.VerifySession(ctx, token)
	valid := err == nil && sess.ID != "" && sess.AccountID != "" && sess.TenantID == s.cfg.Tenant && (!s.cfg.RequireMFA || sess.MFAVerified)
	return sess, valid
}
