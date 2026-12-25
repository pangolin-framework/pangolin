// Package propagation implements cryptographically signed downstream HTTP
// context propagation (Principal, Impersonator Actor, Tenant, ScopeRef, Locale,
// Timezone, and TraceParent) using security/keyring (HMAC-SHA256 or EdDSA),
// short-lived replay windows, and trusted caller service allowlists. Unsigned
// internal headers are never trusted.
package propagation

import (
	"context"
	"crypto/ed25519"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/ambient"
	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/observability"
	"github.com/pangolin-framework/pangolin/platform/i18n"
	"github.com/pangolin-framework/pangolin/security/identity"
	"github.com/pangolin-framework/pangolin/security/keyring"
	"github.com/pangolin-framework/pangolin/security/scope"
)

const (
	// HeaderContext carries the signed propagation token between internal services.
	HeaderContext = "X-Pangolin-Context"
	// DefaultTTL is the default short-lived propagation token lifetime (60s).
	DefaultTTL = 60 * time.Second
	// DefaultClockSkew tolerates bounded clock drift between services.
	DefaultClockSkew = 5 * time.Second
	// PurposePropagation is the default security/keyring purpose for signing propagation tokens.
	PurposePropagation = keyring.PurposeRequestSigning
)

var (
	ErrInvalidConfig   = errors.New("PROPAGATION_INVALID_CONFIG")
	ErrMissingHeader   = errors.New("PROPAGATION_MISSING_HEADER")
	ErrInvalidToken    = errors.New("PROPAGATION_INVALID_TOKEN")
	ErrExpiredToken    = errors.New("PROPAGATION_EXPIRED_TOKEN")
	ErrUntrustedCaller = errors.New("PROPAGATION_UNTRUSTED_CALLER")
	ErrAuthorityFailed = errors.New("PROPAGATION_AUTHORITY_FAILED")
)

type tokenHeader struct {
	Alg string `json:"alg"`
	Kid string `json:"kid"`
}

// Claims represents the signed downstream context payload.
type Claims struct {
	CallerService string              `json:"iss"`
	IssuedAt      int64               `json:"iat"`
	ExpiresAt     int64               `json:"exp"`
	Principal     scope.PrincipalRef  `json:"sub"`
	Actor         *scope.PrincipalRef `json:"act,omitempty"`
	TenantID      string              `json:"tid"`
	Scope         scope.ScopeRef      `json:"scp"`
	Locale        string              `json:"loc,omitempty"`
	Timezone      string              `json:"tz,omitempty"`
	TraceParent    string              `json:"tp,omitempty"`
	OperationID    string              `json:"op,omitempty"`
	ShareLinkID    string              `json:"sl,omitempty"`
	ShareHolderKey string              `json:"shk,omitempty"`
}

// Signer signs and verifies short-lived context propagation tokens via KeyRing.
type Signer struct {
	ring                keyring.KeyRing
	purpose             string
	serviceName         string
	allowedCallers      []string
	allowlistConfigured bool
	ttl                 time.Duration
	clockSkew           time.Duration
	clock               clock.Clock
}

func (s *Signer) now() time.Time { return clock.Effective(s.clock).Now().UTC() }

// Option customizes Signer.
type Option func(*Signer)

func WithPurpose(purpose string) Option {
	return func(s *Signer) {
		if strings.TrimSpace(purpose) != "" {
			s.purpose = strings.TrimSpace(purpose)
		}
	}
}
func WithAllowedCallers(services ...string) Option {
	return func(s *Signer) {
		s.allowlistConfigured = true
		for _, svc := range services {
			if t := strings.TrimSpace(svc); t != "" && !slices.Contains(s.allowedCallers, t) {
				s.allowedCallers = append(s.allowedCallers, t)
			}
		}
	}
}
func WithTTL(ttl time.Duration) Option {
	return func(s *Signer) {
		if ttl > 0 {
			s.ttl = ttl
		}
	}
}
func WithClockSkew(skew time.Duration) Option {
	return func(s *Signer) {
		if skew >= 0 {
			s.clockSkew = skew
		}
	}
}
func WithClock(c clock.Clock) Option {
	return func(s *Signer) {
		if c != nil {
			s.clock = c
		}
	}
}

// NewSigner creates a Signer using ring for serviceName.
func NewSigner(ring keyring.KeyRing, serviceName string, opts ...Option) (*Signer, error) {
	if ring == nil || strings.TrimSpace(serviceName) == "" {
		return nil, ErrInvalidConfig
	}
	s := &Signer{
		ring:        ring,
		purpose:     PurposePropagation,
		serviceName: strings.TrimSpace(serviceName),
		ttl:         DefaultTTL,
		clockSkew:   DefaultClockSkew,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(s)
		}
	}
	s.clock = clock.Effective(s.clock)
	if s.allowlistConfigured && len(s.allowedCallers) == 0 {
		return nil, ErrInvalidConfig
	}
	return s, nil
}

// SignFromContext extracts verified ambient identity, impersonator actor,
// scope binding, locale, timezone, and trace/operation metadata from ctx and
// signs a short-lived propagation token using the active HS256 or EdDSA key.
func (s *Signer) SignFromContext(ctx context.Context) (string, error) {
	if s == nil || ctx == nil {
		return "", ErrInvalidConfig
	}
	b, hasScope := scope.Current(ctx)
	principal, tenant, hasID := identity.Identity(ctx)
	if !hasScope && !hasID {
		return "", ErrInvalidToken
	}
	if hasScope && hasID {
		if b.Principal != principal || b.Ref.TenantID != tenant {
			return "", ErrInvalidToken
		}
	}
	if !hasID {
		principal = b.Principal
		tenant = b.Ref.TenantID
	}
	ref := b.Ref
	if !hasScope {
		ref = scope.ScopeRef{TenantID: tenant, Kind: "tenant", ID: tenant}
	}
	var actorPtr *scope.PrincipalRef
	if actor, ok := identity.Actor(ctx); ok {
		ac := actor
		actorPtr = &ac
	}
	shareLinkID, shareHolderKey, _ := ShareClaimsFromContext(ctx)
	loc, _ := i18n.LocaleFromContext(ctx)
	tz := ""
	if z := i18n.TimezoneFromContext(ctx); z != nil {
		tz = z.String()
	}
	now := s.now().UTC()
	claims := Claims{
		CallerService:  s.serviceName,
		IssuedAt:       now.Unix(),
		ExpiresAt:      now.Add(s.ttl).Unix(),
		Principal:      principal,
		Actor:          actorPtr,
		TenantID:       tenant,
		Scope:          ref,
		Locale:         loc,
		Timezone:       tz,
		TraceParent:    observability.TraceParent(ctx),
		OperationID:    observability.OperationID(ctx),
		ShareLinkID:    shareLinkID,
		ShareHolderKey: shareHolderKey,
	}
	return s.Sign(ctx, claims)
}

// Sign signs claims using the active HS256 or EdDSA key in KeyRing.
func (s *Signer) Sign(ctx context.Context, claims Claims) (string, error) {
	if s == nil || ctx == nil {
		return "", ErrInvalidConfig
	}
	key, err := s.ring.Active(ctx, s.purpose)
	if err != nil {
		return "", err
	}
	if key.Algorithm != keyring.AlgHS256 && key.Algorithm != keyring.AlgEd25519 {
		return "", fmt.Errorf("%w: unsupported algorithm %s", ErrInvalidConfig, key.Algorithm)
	}
	hdrBytes, _ := json.Marshal(tokenHeader{Alg: string(key.Algorithm), Kid: key.ID})
	payBytes, err := json.Marshal(claims)
	if err != nil {
		return "", err
	}
	signingInput := base64.RawURLEncoding.EncodeToString(hdrBytes) + "." + base64.RawURLEncoding.EncodeToString(payBytes)
	sig, err := signBytes(key, []byte(signingInput), s.now().UTC())
	if err != nil {
		return "", err
	}
	return signingInput + "." + base64.RawURLEncoding.EncodeToString(sig), nil
}

func validPrincipalKind(kind string) bool {
	return kind == identity.PrincipalUser || kind == identity.PrincipalService
}

// Verify checks signature, expiry, replay window, and allowed caller service allowlist.
func (s *Signer) Verify(ctx context.Context, token string) (Claims, error) {
	if s == nil || ctx == nil {
		return Claims{}, ErrInvalidConfig
	}
	parts := strings.Split(strings.TrimSpace(token), ".")
	if len(parts) != 3 {
		return Claims{}, ErrInvalidToken
	}
	hdrRaw, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return Claims{}, ErrInvalidToken
	}
	payRaw, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return Claims{}, ErrInvalidToken
	}
	sigRaw, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil {
		return Claims{}, ErrInvalidToken
	}
	var hdr tokenHeader
	if err := json.Unmarshal(hdrRaw, &hdr); err != nil || hdr.Kid == "" {
		return Claims{}, ErrInvalidToken
	}
	key, err := s.ring.Get(ctx, s.purpose, hdr.Kid)
	if err != nil {
		return Claims{}, fmt.Errorf("%w: %v", ErrInvalidToken, err)
	}
	if string(key.Algorithm) != hdr.Alg {
		return Claims{}, ErrInvalidToken
	}
	now := s.now().UTC()
	if err := verifyBytes(key, []byte(parts[0]+"."+parts[1]), sigRaw, now); err != nil {
		return Claims{}, ErrInvalidToken
	}

	var claims Claims
	if err := json.Unmarshal(payRaw, &claims); err != nil {
		return Claims{}, ErrInvalidToken
	}
	if strings.TrimSpace(claims.CallerService) == "" {
		return Claims{}, ErrInvalidToken
	}
	if len(s.allowedCallers) > 0 && !slices.Contains(s.allowedCallers, claims.CallerService) {
		return Claims{}, fmt.Errorf("%w: caller %q not allowlisted", ErrUntrustedCaller, claims.CallerService)
	}
	if claims.IssuedAt <= 0 || claims.ExpiresAt <= claims.IssuedAt {
		return Claims{}, ErrInvalidToken
	}
	maxTTL := int64(math.Ceil(s.ttl.Seconds()))
	if claims.ExpiresAt-claims.IssuedAt > maxTTL {
		return Claims{}, ErrInvalidToken
	}
	nowUnix := now.Unix()
	skew := int64(math.Ceil(s.clockSkew.Seconds()))
	if claims.ExpiresAt+skew < nowUnix || claims.IssuedAt-skew > nowUnix {
		return Claims{}, ErrExpiredToken
	}
	if claims.Principal.ID == "" || !validPrincipalKind(claims.Principal.Kind) ||
		claims.TenantID == "" || scope.Validate(claims.Scope) != nil || claims.Scope.TenantID != claims.TenantID {
		return Claims{}, ErrInvalidToken
	}
	if claims.Actor != nil {
		if claims.Actor.ID == "" || !validPrincipalKind(claims.Actor.Kind) || *claims.Actor == claims.Principal {
			return Claims{}, ErrInvalidToken
		}
	}
	if (claims.ShareLinkID == "") != (claims.ShareHolderKey == "") {
		return Claims{}, ErrInvalidToken
	}
	if len(claims.ShareLinkID) > 256 || len(claims.ShareHolderKey) > 256 {
		return Claims{}, ErrInvalidToken
	}
	return claims, nil
}

func signBytes(key keyring.Key, msg []byte, now time.Time) ([]byte, error) {
	if key.State == keyring.StateRevoked {
		return nil, fmt.Errorf("%w: %v", ErrInvalidConfig, keyring.ErrKeyRevoked)
	}
	if key.ExpiresAt != nil && !now.Before(*key.ExpiresAt) {
		return nil, fmt.Errorf("%w: key expired", ErrInvalidConfig)
	}
	switch key.Algorithm {
	case keyring.AlgHS256:
		raw, err := key.SymmetricKey()
		if err != nil {
			return nil, fmt.Errorf("%w: %v", ErrInvalidConfig, err)
		}
		mac := hmac.New(sha256.New, raw)
		mac.Write(msg)
		return mac.Sum(nil), nil
	case keyring.AlgEd25519:
		raw := key.Material.Bytes()
		if len(raw) != ed25519.PrivateKeySize {
			return nil, ErrInvalidConfig
		}
		return ed25519.Sign(ed25519.PrivateKey(raw), msg), nil
	default:
		return nil, ErrInvalidConfig
	}
}

func verifyBytes(key keyring.Key, msg, sig []byte, now time.Time) error {
	if key.State == keyring.StateRevoked {
		return ErrInvalidToken
	}
	if key.ExpiresAt != nil && !now.Before(*key.ExpiresAt) {
		return ErrInvalidToken
	}
	switch key.Algorithm {
	case keyring.AlgHS256:
		raw, err := key.SymmetricKey()
		if err != nil {
			return ErrInvalidToken
		}
		mac := hmac.New(sha256.New, raw)
		mac.Write(msg)
		expected := mac.Sum(nil)
		if subtle.ConstantTimeCompare(expected, sig) != 1 {
			return ErrInvalidToken
		}
		return nil
	case keyring.AlgEd25519:
		raw := key.Material.Bytes()
		var pub ed25519.PublicKey
		switch len(raw) {
		case ed25519.PublicKeySize:
			pub = ed25519.PublicKey(raw)
		case ed25519.PrivateKeySize:
			pub = ed25519.PrivateKey(raw).Public().(ed25519.PublicKey)
		default:
			return ErrInvalidToken
		}
		if !ed25519.Verify(pub, msg, sig) {
			return ErrInvalidToken
		}
		return nil
	default:
		return ErrInvalidToken
	}
}

// RoundTripper is an outbound http.RoundTripper that signs the caller's ambient
// context onto HeaderContext (and W3C traceparent when present).
type RoundTripper struct {
	Base   http.RoundTripper
	Signer *Signer
}

func (rt *RoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	if rt == nil || rt.Signer == nil {
		return nil, ErrInvalidConfig
	}
	tok, err := rt.Signer.SignFromContext(req.Context())
	if err != nil {
		return nil, err
	}
	cloned := req.Clone(req.Context())
	cloned.Header.Set(HeaderContext, tok)
	if tp := observability.TraceParent(req.Context()); tp != "" {
		cloned.Header.Set("traceparent", tp)
	}
	base := rt.Base
	if base == nil {
		base = http.DefaultTransport
	}
	return base.RoundTrip(cloned)
}

// AuthorityValidator optionally revalidates propagated tenant/principal status
// against local authoritative state (e.g. tenancy.Authority).
type AuthorityValidator func(ctx context.Context, claims Claims) error

// MiddlewareConfig configures the inbound context verification middleware.
type MiddlewareConfig struct {
	Signer        *Signer
	ScopeResolver scope.ScopeResolver
	Validate      AuthorityValidator
	// AllowMissingHeader opts in to passing requests without HeaderContext
	// through to next. The zero value (false) fails closed with HTTP 401.
	AllowMissingHeader bool
	// RequireHeader is retained for source compatibility; missing headers are
	// rejected by default unless AllowMissingHeader is explicitly set to true
	// (and RequireHeader is false).
	RequireHeader bool
}

type shareClaims struct {
	linkID    string
	holderKey string
}

var (
	verifiedClaimsVar = ambient.New[Claims]()
	shareClaimsVar    = ambient.New[shareClaims]()
)

// WithShareClaims attaches verified ShareLink delegation claims for signed downstream propagation.
func WithShareClaims(ctx context.Context, shareLinkID, holderKey string) context.Context {
	linkID := strings.TrimSpace(shareLinkID)
	hk := strings.TrimSpace(holderKey)
	if linkID == "" || hk == "" {
		return shareClaimsVar.Clear(ctx)
	}
	return shareClaimsVar.With(ctx, shareClaims{linkID: linkID, holderKey: hk})
}

// ShareClaimsFromContext returns verified ShareLink delegation claims propagated via HeaderContext.
func ShareClaimsFromContext(ctx context.Context) (shareLinkID, holderKey string, ok bool) {
	sc, found := shareClaimsVar.Current(ctx)
	if !found || sc.linkID == "" || sc.holderKey == "" {
		return "", "", false
	}
	return sc.linkID, sc.holderKey, true
}

type propagatedVerifier struct{}

func (propagatedVerifier) Kind() string { return identity.ServiceKind }

func (propagatedVerifier) Verify(ctx context.Context, _ identity.Credential) (identity.Result, error) {
	claims, ok := verifiedClaimsVar.Current(ctx)
	if !ok {
		return identity.Result{}, ErrInvalidToken
	}
	assurances := []string{"propagated:" + claims.CallerService}
	method := identity.MethodService
	var actorCopy *scope.PrincipalRef
	if claims.Actor != nil {
		method = identity.MethodImpersonation
		assurances = append(assurances, "impersonated")
		ac := *claims.Actor
		actorCopy = &ac
	}
	return identity.Result{
		Status:     identity.StatusAuthenticated,
		Principal:  claims.Principal,
		Actor:      actorCopy,
		Tenant:     claims.TenantID,
		Method:     method,
		Assurances: assurances,
	}, nil
}

// Middleware verifies the signed HeaderContext token, optionally revalidates
// authority, installs verified identity (including Impersonator Actor) through
// security/identity.Pipeline, binds ScopeRef via ScopeResolver, and restores
// Locale, Timezone, TraceParent, and OperationID onto the request context.
func Middleware(cfg MiddlewareConfig) (func(http.Handler) http.Handler, error) {
	if cfg.Signer == nil || cfg.ScopeResolver == nil {
		return nil, ErrInvalidConfig
	}
	pipe, err := identity.NewPipeline(propagatedVerifier{})
	if err != nil {
		return nil, err
	}
	allowMissing := cfg.AllowMissingHeader && !cfg.RequireHeader
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			vals := r.Header.Values(HeaderContext)
			if len(vals) == 0 {
				if !allowMissing {
					http.Error(w, ErrMissingHeader.Error(), http.StatusUnauthorized)
					return
				}
				r2 := r.Clone(r.Context())
				r2.Header.Del(HeaderContext)
				next.ServeHTTP(w, r2)
				return
			}
			if len(vals) > 1 {
				http.Error(w, ErrInvalidToken.Error(), http.StatusUnauthorized)
				return
			}
			rawTok := strings.TrimSpace(vals[0])
			if rawTok == "" {
				http.Error(w, ErrInvalidToken.Error(), http.StatusUnauthorized)
				return
			}
			claims, err := cfg.Signer.Verify(r.Context(), rawTok)
			if err != nil {
				switch {
				case errors.Is(err, ErrUntrustedCaller):
					http.Error(w, ErrUntrustedCaller.Error(), http.StatusForbidden)
				case errors.Is(err, ErrExpiredToken):
					http.Error(w, ErrExpiredToken.Error(), http.StatusUnauthorized)
				default:
					http.Error(w, ErrInvalidToken.Error(), http.StatusUnauthorized)
				}
				return
			}
			if cfg.Validate != nil {
				if err := cfg.Validate(r.Context(), claims); err != nil {
					http.Error(w, ErrAuthorityFailed.Error(), http.StatusForbidden)
					return
				}
			}
			authCtx := verifiedClaimsVar.With(r.Context(), claims)
			ctx, err := pipe.AuthenticateCredential(authCtx, identity.Credential{Kind: identity.ServiceKind, Value: rawTok})
			if err != nil {
				http.Error(w, ErrInvalidToken.Error(), http.StatusUnauthorized)
				return
			}
			ctx = verifiedClaimsVar.Clear(ctx)
			ctx, err = cfg.ScopeResolver.Bind(ctx, claims.Scope)
			if err != nil {
				http.Error(w, ErrAuthorityFailed.Error(), http.StatusForbidden)
				return
			}
			if claims.Locale != "" {
				ctx = i18n.WithLocale(ctx, claims.Locale)
			}
			if claims.Timezone != "" {
				if loc, err := i18n.ParseLocation(claims.Timezone); err == nil {
					ctx = i18n.WithTimezone(ctx, loc)
				}
			}
			if claims.TraceParent != "" {
				ctx = observability.Restore(ctx, claims.TraceParent)
			}
			if claims.OperationID != "" {
				ctx = observability.WithOperation(ctx, claims.OperationID)
			}
			if claims.ShareLinkID != "" && claims.ShareHolderKey != "" {
				ctx = WithShareClaims(ctx, claims.ShareLinkID, claims.ShareHolderKey)
			}
			r2 := r.Clone(ctx)
			r2.Header.Del(HeaderContext)
			next.ServeHTTP(w, r2)
		})
	}, nil
}
