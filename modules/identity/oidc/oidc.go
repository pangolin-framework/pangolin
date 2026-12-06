// Package oidc implements external OpenID Connect (Google / OIDC) login as an
// independent Go sub-module isolated from the root panGOlin go.mod.
//
// It supports Auth-Code + PKCE (S256), dynamic provider management with
// KeyRing envelope-encrypted client secrets, unbound-account create/bind
// completion flows, and IdP group-to-role synchronization.
package oidc

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	gooidc "github.com/coreos/go-oidc/v3/oidc"
	modid "github.com/pangolin-framework/pangolin/modules/identity"
	secid "github.com/pangolin-framework/pangolin/security/identity"
	"github.com/pangolin-framework/pangolin/security/keyring"
	"github.com/pangolin-framework/pangolin/security/policy"
	"github.com/pangolin-framework/pangolin/security/scope"
	"golang.org/x/oauth2"
)

var (
	ErrInvalid          = errors.New("OIDC_INVALID")
	ErrProviderNotFound = errors.New("OIDC_PROVIDER_NOT_FOUND")
	ErrProviderDisabled = errors.New("OIDC_PROVIDER_DISABLED")
	ErrLinkNotFound     = errors.New("OIDC_LINK_NOT_FOUND")
	ErrStateInvalid     = errors.New("OIDC_STATE_INVALID")
	ErrTicketInvalid    = errors.New("OIDC_LINK_TICKET_INVALID")
	ErrConflict         = errors.New("OIDC_CONFLICT")
)

const (
	defaultMaxPendingStates  = 4096
	defaultMaxPendingTickets = 4096
)

var cgnatPrefix = netip.MustParsePrefix("100.64.0.0/10")

// ProviderConfig stores dynamic OIDC provider settings for one tenant.
// ClientSecret is accepted on writes, encrypted at rest via EnvelopeEncryptor
// (keyring.PurposeOIDCSecret), and omitted from JSON serialization.
type ProviderConfig struct {
	TenantID        string            `json:"tenant_id"`
	ID              string            `json:"id"`
	Name            string            `json:"name"`
	IssuerURL       string            `json:"issuer_url"`
	ClientID        string            `json:"client_id"`
	ClientSecret    string            `json:"-"`
	ClientSecretEnc string            `json:"-"`
	RedirectURL     string            `json:"redirect_url"`
	Scopes          []string          `json:"scopes"`
	GroupClaim      string            `json:"group_claim,omitempty"`
	GroupRoleMap    map[string]string `json:"group_role_map,omitempty"`
	Enabled         bool              `json:"enabled"`
	CreatedAt       time.Time         `json:"created_at"`
	UpdatedAt       time.Time         `json:"updated_at"`
}

// ExternalLink maps one external IdP subject to a panGOlin account.
type ExternalLink struct {
	TenantID        string    `json:"tenant_id"`
	ProviderID      string    `json:"provider_id"`
	ExternalSubject string    `json:"external_subject"`
	AccountID       string    `json:"account_id"`
	Email           string    `json:"email,omitempty"`
	SyncedRoles     []string  `json:"synced_roles,omitempty"`
	LinkedAt        time.Time `json:"linked_at"`
}

// Store persists dynamic OIDC providers and account external links.
type Store interface {
	UpsertProvider(ctx context.Context, p ProviderConfig) error
	GetProvider(ctx context.Context, tenantID, providerID string) (ProviderConfig, error)
	ListProviders(ctx context.Context, tenantID string) ([]ProviderConfig, error)
	DeleteProvider(ctx context.Context, tenantID, providerID string) error

	GetLink(ctx context.Context, tenantID, providerID, subject string) (ExternalLink, error)
	CreateLink(ctx context.Context, link ExternalLink) error
	UpdateLinkSyncedRoles(ctx context.Context, tenantID, providerID, subject string, roles []string) error
	ListAccountLinks(ctx context.Context, tenantID, accountID string) ([]ExternalLink, error)
	DeleteLink(ctx context.Context, tenantID, providerID, subject string) error
}

// AuthStartResult carries the authorization redirect URL and CSRF state token.
type AuthStartResult struct {
	AuthURL string `json:"auth_url"`
	State   string `json:"state"`
}

// CallbackStatus identifies whether an OIDC callback finished login or requires
// the caller to create or bind a panGOlin account.
type CallbackStatus string

const (
	CallbackAuthenticated CallbackStatus = "authenticated"
	CallbackUnbound       CallbackStatus = "unbound"
)

// CallbackResult is returned by HandleCallback.
type CallbackResult struct {
	Status        CallbackStatus    `json:"status"`
	Tokens        *modid.AuthTokens `json:"tokens,omitempty"`
	LinkTicket    string            `json:"link_ticket,omitempty"`
	ProviderID    string            `json:"provider_id,omitempty"`
	Email         string            `json:"email,omitempty"`
	EmailVerified bool              `json:"email_verified"`
	DisplayName   string            `json:"display_name,omitempty"`
	Groups        []string          `json:"groups,omitempty"`
}

type authPendingState struct {
	TenantID     string
	ProviderID   string
	Nonce        string
	CodeVerifier string
	ExpiresAt    time.Time
}

type pendingLinkTicket struct {
	TenantID      string
	ProviderID    string
	Subject       string
	Email         string
	EmailVerified bool
	DisplayName   string
	Groups        []string
	ExpiresAt     time.Time
}

// Config configures the OIDC Service.
type Config struct {
	Store                           Store
	Identity                        *modid.Service
	Encryptor                       keyring.EnvelopeEncryptor
	RoleStore                       policy.GrantStore
	HTTPClient                      *http.Client
	StateTTL                        time.Duration
	TicketTTL                       time.Duration
	MaxPendingStates                int
	MaxPendingTickets               int
	AllowInsecureLoopbackForTesting bool
	Clock                           func() time.Time
}

// Service orchestrates OIDC Auth-Code + PKCE login, dynamic provider
// management, unbound create/bind flows, and group-to-role sync.
type Service struct {
	cfg     Config
	mu      sync.Mutex
	states  map[string]authPendingState
	tickets map[string]pendingLinkTicket
}

// NewService constructs an OIDC Service.
func NewService(cfg Config) (*Service, error) {
	if cfg.Store == nil || cfg.Identity == nil || cfg.Encryptor == nil {
		return nil, ErrInvalid
	}
	if cfg.HTTPClient == nil {
		cfg.HTTPClient = safeHTTPClient(cfg.AllowInsecureLoopbackForTesting)
	}
	if cfg.StateTTL <= 0 {
		cfg.StateTTL = 10 * time.Minute
	}
	if cfg.TicketTTL <= 0 {
		cfg.TicketTTL = 15 * time.Minute
	}
	if cfg.MaxPendingStates <= 0 {
		cfg.MaxPendingStates = defaultMaxPendingStates
	}
	if cfg.MaxPendingTickets <= 0 {
		cfg.MaxPendingTickets = defaultMaxPendingTickets
	}
	if cfg.Clock == nil {
		cfg.Clock = func() time.Time { return time.Now().UTC() }
	}
	return &Service{
		cfg:     cfg,
		states:  map[string]authPendingState{},
		tickets: map[string]pendingLinkTicket{},
	}, nil
}

func isAllowedRemoteIP(ip netip.Addr, allowLoopback bool) bool {
	if !ip.IsValid() {
		return false
	}
	ip = ip.Unmap()
	if ip.IsLoopback() {
		return allowLoopback
	}
	if ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsMulticast() || ip.IsUnspecified() || ip.IsInterfaceLocalMulticast() {
		return false
	}
	if cgnatPrefix.Contains(ip) {
		return false
	}
	return true
}

func validateProviderURL(raw string, allowLoopback bool) error {
	if raw == "" || strings.ContainsAny(raw, " \t\r\n") {
		return fmt.Errorf("%w: invalid provider url", ErrInvalid)
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || u.User != nil {
		return fmt.Errorf("%w: invalid provider url", ErrInvalid)
	}
	host := strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
	if host == "" {
		return fmt.Errorf("%w: invalid provider url host", ErrInvalid)
	}
	scheme := strings.ToLower(u.Scheme)
	isLocalHost := host == "localhost" || strings.HasSuffix(host, ".localhost")
	ip, ipErr := netip.ParseAddr(host)
	isLoopbackHost := isLocalHost || (ipErr == nil && ip.Unmap().IsLoopback())

	switch scheme {
	case "https":
	case "http":
		if !allowLoopback || !isLoopbackHost {
			return fmt.Errorf("%w: provider url must use https", ErrInvalid)
		}
	default:
		return fmt.Errorf("%w: unsupported url scheme %q", ErrInvalid, u.Scheme)
	}
	if isLocalHost && !allowLoopback {
		return fmt.Errorf("%w: loopback host not allowed", ErrInvalid)
	}
	if ipErr == nil && !isAllowedRemoteIP(ip, allowLoopback) {
		return fmt.Errorf("%w: non-public ip host not allowed", ErrInvalid)
	}
	return nil
}

func safeHTTPClient(allowLoopback bool) *http.Client {
	dialer := &net.Dialer{Timeout: 5 * time.Second, KeepAlive: 30 * time.Second}
	tr := &http.Transport{
		Proxy: nil,
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			host, port, err := net.SplitHostPort(addr)
			if err != nil {
				return nil, fmt.Errorf("%w: invalid dial address", ErrInvalid)
			}
			ips, err := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
			if err != nil {
				return nil, err
			}
			if len(ips) == 0 {
				return nil, fmt.Errorf("%w: no ips resolved for %q", ErrInvalid, host)
			}
			for _, ip := range ips {
				if !isAllowedRemoteIP(ip, allowLoopback) {
					return nil, fmt.Errorf("%w: blocked remote ip %s", ErrInvalid, ip)
				}
			}
			return dialer.DialContext(ctx, network, net.JoinHostPort(ips[0].Unmap().String(), port))
		},
	}
	return &http.Client{
		Timeout:   10 * time.Second,
		Transport: tr,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 5 {
				return fmt.Errorf("%w: too many redirects", ErrInvalid)
			}
			return validateProviderURL(req.URL.String(), allowLoopback)
		},
	}
}

func (s *Service) now() time.Time { return s.cfg.Clock().UTC() }

func providerSecretAAD(tenantID, providerID string) []byte {
	return []byte("oidc:client_secret:" + tenantID + ":" + providerID)
}

// UpsertProvider creates or updates a dynamic OIDC provider for tenant,
// encrypting ClientSecret with KeyRing EnvelopeEncryptor (PurposeOIDCSecret).
func (s *Service) UpsertProvider(ctx context.Context, p ProviderConfig) (ProviderConfig, error) {
	p.TenantID = strings.TrimSpace(p.TenantID)
	p.ID = strings.TrimSpace(p.ID)
	p.Name = strings.TrimSpace(p.Name)
	p.IssuerURL = strings.TrimRight(strings.TrimSpace(p.IssuerURL), "/")
	p.ClientID = strings.TrimSpace(p.ClientID)
	p.RedirectURL = strings.TrimSpace(p.RedirectURL)
	if p.TenantID == "" || p.ID == "" || p.Name == "" || p.IssuerURL == "" || p.ClientID == "" || p.RedirectURL == "" {
		return ProviderConfig{}, ErrInvalid
	}
	if err := validateProviderURL(p.IssuerURL, s.cfg.AllowInsecureLoopbackForTesting); err != nil {
		return ProviderConfig{}, err
	}
	if err := validateProviderURL(p.RedirectURL, s.cfg.AllowInsecureLoopbackForTesting); err != nil {
		return ProviderConfig{}, err
	}
	if len(p.Scopes) == 0 {
		p.Scopes = []string{gooidc.ScopeOpenID, "email", "profile"}
	} else if !slices.Contains(p.Scopes, gooidc.ScopeOpenID) {
		p.Scopes = append([]string{gooidc.ScopeOpenID}, p.Scopes...)
	}
	if strings.TrimSpace(p.GroupClaim) == "" {
		p.GroupClaim = "groups"
	}
	if p.GroupRoleMap == nil {
		p.GroupRoleMap = map[string]string{}
	}

	if p.ClientSecret != "" {
		sealed, err := s.cfg.Encryptor.Encrypt(ctx, keyring.PurposeOIDCSecret, []byte(p.ClientSecret), providerSecretAAD(p.TenantID, p.ID))
		if err != nil {
			return ProviderConfig{}, err
		}
		p.ClientSecretEnc = string(sealed)
	} else if p.ClientSecretEnc == "" {
		existing, err := s.cfg.Store.GetProvider(ctx, p.TenantID, p.ID)
		if err != nil || existing.ClientSecretEnc == "" {
			return ProviderConfig{}, fmt.Errorf("%w: client_secret is required", ErrInvalid)
		}
		p.ClientSecretEnc = existing.ClientSecretEnc
	}
	now := s.now()
	if p.CreatedAt.IsZero() {
		p.CreatedAt = now
	}
	p.UpdatedAt = now
	if err := s.cfg.Store.UpsertProvider(ctx, p); err != nil {
		return ProviderConfig{}, err
	}
	p.ClientSecret = ""
	return p, nil
}

// ListProviders lists configured providers for tenant (secrets never populated).
func (s *Service) ListProviders(ctx context.Context, tenantID string) ([]ProviderConfig, error) {
	return s.cfg.Store.ListProviders(ctx, tenantID)
}

// DeleteProvider removes a dynamic OIDC provider.
func (s *Service) DeleteProvider(ctx context.Context, tenantID, providerID string) error {
	return s.cfg.Store.DeleteProvider(ctx, tenantID, providerID)
}

// BeginAuth initiates Auth-Code + PKCE (S256) login against providerID.
func (s *Service) BeginAuth(ctx context.Context, tenantID, providerID string) (AuthStartResult, error) {
	p, err := s.cfg.Store.GetProvider(ctx, tenantID, providerID)
	if err != nil {
		return AuthStartResult{}, err
	}
	if !p.Enabled {
		return AuthStartResult{}, ErrProviderDisabled
	}
	oidcCtx := gooidc.ClientContext(ctx, s.cfg.HTTPClient)
	provider, err := gooidc.NewProvider(oidcCtx, p.IssuerURL)
	if err != nil {
		return AuthStartResult{}, err
	}
	if err := validateProviderURL(provider.Endpoint().AuthURL, s.cfg.AllowInsecureLoopbackForTesting); err != nil {
		return AuthStartResult{}, err
	}
	state, err := randomToken(24)
	if err != nil {
		return AuthStartResult{}, err
	}
	nonce, err := randomToken(24)
	if err != nil {
		return AuthStartResult{}, err
	}
	verifier := oauth2.GenerateVerifier()

	now := s.now()
	s.mu.Lock()
	s.pruneExpiredLocked(now)
	if len(s.states) >= s.cfg.MaxPendingStates {
		s.mu.Unlock()
		return AuthStartResult{}, fmt.Errorf("%w: pending auth state capacity exceeded", ErrConflict)
	}
	s.states[state] = authPendingState{
		TenantID:     tenantID,
		ProviderID:   providerID,
		Nonce:        nonce,
		CodeVerifier: verifier,
		ExpiresAt:    now.Add(s.cfg.StateTTL),
	}
	s.mu.Unlock()

	oauthCfg := &oauth2.Config{
		ClientID:    p.ClientID,
		RedirectURL: p.RedirectURL,
		Endpoint:    provider.Endpoint(),
		Scopes:      p.Scopes,
	}
	authURL := oauthCfg.AuthCodeURL(
		state,
		oauth2.S256ChallengeOption(verifier),
		gooidc.Nonce(nonce),
	)
	return AuthStartResult{AuthURL: authURL, State: state}, nil
}

// HandleCallback validates state, exchanges the authorization code with PKCE,
// verifies the OIDC ID Token and nonce, syncs mapped group roles, and either
// issues panGOlin tokens (if linked) or returns an unbound LinkTicket for
// create/bind completion.
func (s *Service) HandleCallback(ctx context.Context, tenantID, providerID, state, code, clientIP, userAgent string) (CallbackResult, error) {
	if strings.TrimSpace(state) == "" || strings.TrimSpace(code) == "" {
		return CallbackResult{}, ErrStateInvalid
	}
	now := s.now()
	s.mu.Lock()
	pending, ok := s.states[state]
	delete(s.states, state)
	s.mu.Unlock()
	if !ok || pending.TenantID != tenantID || pending.ProviderID != providerID || !pending.ExpiresAt.After(now) {
		return CallbackResult{}, ErrStateInvalid
	}

	p, err := s.cfg.Store.GetProvider(ctx, tenantID, providerID)
	if err != nil {
		return CallbackResult{}, err
	}
	if !p.Enabled {
		return CallbackResult{}, ErrProviderDisabled
	}
	secretPlain, err := s.cfg.Encryptor.Decrypt(ctx, keyring.PurposeOIDCSecret, []byte(p.ClientSecretEnc), providerSecretAAD(p.TenantID, p.ID))
	if err != nil {
		return CallbackResult{}, err
	}

	oidcCtx := gooidc.ClientContext(ctx, s.cfg.HTTPClient)
	provider, err := gooidc.NewProvider(oidcCtx, p.IssuerURL)
	if err != nil {
		return CallbackResult{}, err
	}
	if err := validateProviderURL(provider.Endpoint().TokenURL, s.cfg.AllowInsecureLoopbackForTesting); err != nil {
		return CallbackResult{}, err
	}
	oauthCfg := &oauth2.Config{
		ClientID:     p.ClientID,
		ClientSecret: string(secretPlain),
		RedirectURL:  p.RedirectURL,
		Endpoint:     provider.Endpoint(),
		Scopes:       p.Scopes,
	}
	token, err := oauthCfg.Exchange(oidcCtx, code, oauth2.VerifierOption(pending.CodeVerifier))
	if err != nil {
		return CallbackResult{}, err
	}
	rawIDToken, ok := token.Extra("id_token").(string)
	if !ok || rawIDToken == "" {
		return CallbackResult{}, fmt.Errorf("%w: missing id_token", ErrInvalid)
	}
	verifier := provider.Verifier(&gooidc.Config{ClientID: p.ClientID, Now: s.now})
	idToken, err := verifier.Verify(oidcCtx, rawIDToken)
	if err != nil {
		return CallbackResult{}, err
	}
	if idToken.Nonce != pending.Nonce {
		return CallbackResult{}, ErrStateInvalid
	}

	var rawClaims map[string]json.RawMessage
	if err := idToken.Claims(&rawClaims); err != nil {
		return CallbackResult{}, err
	}
	email := extractStringClaim(rawClaims, "email")
	emailVerified := extractBoolClaim(rawClaims, "email_verified")
	displayName := extractStringClaim(rawClaims, "name")
	groups := extractStringSliceClaim(rawClaims, p.GroupClaim)

	link, err := s.cfg.Store.GetLink(ctx, tenantID, providerID, idToken.Subject)
	if err == nil {
		acc, err := s.cfg.Identity.GetAccount(ctx, tenantID, link.AccountID)
		if err != nil {
			return CallbackResult{}, err
		}
		switch acc.State {
		case modid.StatePending:
			return CallbackResult{}, modid.ErrAccountPending
		case modid.StateSuspended, modid.StateRejected:
			return CallbackResult{}, modid.ErrAccountSuspended
		}
		if err := s.syncGroupRoles(ctx, p, link, groups); err != nil {
			return CallbackResult{}, err
		}
		tokens, err := s.cfg.Identity.IssueTokensForExternalLogin(ctx, tenantID, link.AccountID, providerID, clientIP, userAgent)
		if err != nil {
			return CallbackResult{}, err
		}
		return CallbackResult{
			Status:        CallbackAuthenticated,
			Tokens:        &tokens,
			ProviderID:    providerID,
			Email:         email,
			EmailVerified: emailVerified,
			DisplayName:   displayName,
			Groups:        groups,
		}, nil
	}
	if !errors.Is(err, ErrLinkNotFound) {
		return CallbackResult{}, err
	}

	// Unbound external subject: issue short-lived LinkTicket for create/bind flow.
	rawTicket, err := randomToken(24)
	if err != nil {
		return CallbackResult{}, err
	}
	ticket := "olt_" + rawTicket
	s.mu.Lock()
	s.pruneExpiredLocked(now)
	if len(s.tickets) >= s.cfg.MaxPendingTickets {
		s.mu.Unlock()
		return CallbackResult{}, fmt.Errorf("%w: pending link ticket capacity exceeded", ErrConflict)
	}
	s.tickets[ticket] = pendingLinkTicket{
		TenantID:      tenantID,
		ProviderID:    providerID,
		Subject:       idToken.Subject,
		Email:         email,
		EmailVerified: emailVerified,
		DisplayName:   displayName,
		Groups:        groups,
		ExpiresAt:     now.Add(s.cfg.TicketTTL),
	}
	s.mu.Unlock()

	return CallbackResult{
		Status:        CallbackUnbound,
		LinkTicket:    ticket,
		ProviderID:    providerID,
		Email:         email,
		EmailVerified: emailVerified,
		DisplayName:   displayName,
		Groups:        groups,
	}, nil
}

// CompleteUnboundCreate consumes linkTicket, creates a new external account,
// persists the OIDC link, syncs group roles, and issues panGOlin tokens.
func (s *Service) CompleteUnboundCreate(ctx context.Context, tenantID, linkTicket, username, clientIP, userAgent string) (modid.AuthTokens, modid.Account, error) {
	t, err := s.consumeTicket(tenantID, linkTicket)
	if err != nil {
		return modid.AuthTokens{}, modid.Account{}, err
	}
	p, err := s.cfg.Store.GetProvider(ctx, t.TenantID, t.ProviderID)
	if err != nil {
		return modid.AuthTokens{}, modid.Account{}, err
	}
	if !p.Enabled {
		return modid.AuthTokens{}, modid.Account{}, ErrProviderDisabled
	}
	acc, err := s.cfg.Identity.CreateExternalAccount(ctx, t.TenantID, t.Email, username, t.DisplayName)
	if err != nil {
		return modid.AuthTokens{}, modid.Account{}, err
	}
	if acc.State != modid.StateActive {
		return modid.AuthTokens{}, acc, modid.ErrAccountPending
	}
	link := ExternalLink{
		TenantID:        t.TenantID,
		ProviderID:      t.ProviderID,
		ExternalSubject: t.Subject,
		AccountID:       acc.ID,
		Email:           t.Email,
		LinkedAt:        s.now(),
	}
	if err := s.cfg.Store.CreateLink(ctx, link); err != nil {
		return modid.AuthTokens{}, modid.Account{}, err
	}
	if err := s.syncGroupRoles(ctx, p, link, t.Groups); err != nil {
		return modid.AuthTokens{}, acc, err
	}
	tokens, err := s.cfg.Identity.IssueTokensForExternalLogin(ctx, t.TenantID, acc.ID, t.ProviderID, clientIP, userAgent)
	return tokens, acc, err
}

// CompleteUnboundBind consumes linkTicket, binds the external identity to an
// existing active panGOlin accountID owned by the authenticated caller with a
// verified matching email, syncs group roles, and issues tokens.
func (s *Service) CompleteUnboundBind(ctx context.Context, tenantID, linkTicket, accountID, clientIP, userAgent string) (modid.AuthTokens, error) {
	if ctx == nil || strings.TrimSpace(accountID) == "" {
		return modid.AuthTokens{}, ErrInvalid
	}
	if secid.IsImpersonating(ctx) {
		return modid.AuthTokens{}, secid.ErrImpersonationDenied
	}
	b, ok := scope.Current(ctx)
	if !ok || b.Ref.TenantID != tenantID || b.Principal.Kind != secid.PrincipalUser || b.Principal.ID != accountID {
		return modid.AuthTokens{}, scope.ErrDenied
	}
	t, err := s.consumeTicket(tenantID, linkTicket)
	if err != nil {
		return modid.AuthTokens{}, err
	}
	if !t.EmailVerified || strings.TrimSpace(t.Email) == "" {
		return modid.AuthTokens{}, fmt.Errorf("%w: verified external email is required to bind account", ErrInvalid)
	}
	p, err := s.cfg.Store.GetProvider(ctx, t.TenantID, t.ProviderID)
	if err != nil {
		return modid.AuthTokens{}, err
	}
	if !p.Enabled {
		return modid.AuthTokens{}, ErrProviderDisabled
	}
	acc, err := s.cfg.Identity.GetAccount(ctx, t.TenantID, accountID)
	if err != nil {
		return modid.AuthTokens{}, err
	}
	switch acc.State {
	case modid.StatePending:
		return modid.AuthTokens{}, modid.ErrAccountPending
	case modid.StateSuspended, modid.StateRejected:
		return modid.AuthTokens{}, modid.ErrAccountSuspended
	}
	if !strings.EqualFold(strings.TrimSpace(acc.Email), strings.TrimSpace(t.Email)) {
		return modid.AuthTokens{}, scope.ErrDenied
	}
	link := ExternalLink{
		TenantID:        t.TenantID,
		ProviderID:      t.ProviderID,
		ExternalSubject: t.Subject,
		AccountID:       accountID,
		Email:           t.Email,
		LinkedAt:        s.now(),
	}
	if err := s.cfg.Store.CreateLink(ctx, link); err != nil {
		return modid.AuthTokens{}, err
	}
	if err := s.syncGroupRoles(ctx, p, link, t.Groups); err != nil {
		return modid.AuthTokens{}, err
	}
	return s.cfg.Identity.IssueTokensForExternalLogin(ctx, t.TenantID, accountID, t.ProviderID, clientIP, userAgent)
}

func (s *Service) consumeTicket(tenantID, ticket string) (pendingLinkTicket, error) {
	now := s.now()
	s.mu.Lock()
	t, ok := s.tickets[ticket]
	delete(s.tickets, ticket)
	s.mu.Unlock()
	if !ok || t.TenantID != tenantID || !t.ExpiresAt.After(now) {
		return pendingLinkTicket{}, ErrTicketInvalid
	}
	return t, nil
}

func (s *Service) syncGroupRoles(ctx context.Context, p ProviderConfig, link ExternalLink, groups []string) error {
	if s.cfg.RoleStore == nil {
		return nil
	}
	if len(p.GroupRoleMap) == 0 && len(link.SyncedRoles) == 0 {
		return nil
	}
	tenantScope := scope.ScopeRef{TenantID: p.TenantID, Kind: "tenant", ID: p.TenantID}
	principal := scope.PrincipalRef{Kind: "user", ID: link.AccountID}

	desired := map[string]bool{}
	for _, g := range groups {
		if roleID, ok := p.GroupRoleMap[g]; ok && roleID != "" {
			desired[roleID] = true
		}
	}
	managedRoles := map[string]bool{}
	for _, roleID := range p.GroupRoleMap {
		if roleID != "" {
			managedRoles[roleID] = true
		}
	}
	for _, roleID := range link.SyncedRoles {
		if roleID != "" {
			managedRoles[roleID] = true
		}
	}
	current, err := s.cfg.RoleStore.PrincipalRoleIDs(ctx, tenantScope, principal)
	if err != nil {
		return err
	}
	// Unassign removed or unmapped OIDC roles BEFORE assigning newly granted ones.
	for _, roleID := range current {
		if managedRoles[roleID] && !desired[roleID] {
			if err := s.cfg.RoleStore.UnassignRole(ctx, tenantScope, principal, roleID); err != nil {
				return err
			}
		}
	}
	desiredList := make([]string, 0, len(desired))
	for roleID := range desired {
		desiredList = append(desiredList, roleID)
	}
	slices.Sort(desiredList)
	for _, roleID := range desiredList {
		if !slices.Contains(current, roleID) {
			if err := s.cfg.RoleStore.AssignRole(ctx, policy.RoleAssignment{
				Scope:     tenantScope,
				Principal: principal,
				RoleID:    roleID,
			}); err != nil {
				return err
			}
		}
	}
	return s.cfg.Store.UpdateLinkSyncedRoles(ctx, link.TenantID, link.ProviderID, link.ExternalSubject, desiredList)
}

func (s *Service) pruneExpiredLocked(now time.Time) {
	for k, v := range s.states {
		if !v.ExpiresAt.After(now) {
			delete(s.states, k)
		}
	}
	for k, v := range s.tickets {
		if !v.ExpiresAt.After(now) {
			delete(s.tickets, k)
		}
	}
}

func extractBoolClaim(claims map[string]json.RawMessage, key string) bool {
	raw, ok := claims[key]
	if !ok {
		return false
	}
	var b bool
	if err := json.Unmarshal(raw, &b); err != nil {
		return false
	}
	return b
}

func extractStringClaim(claims map[string]json.RawMessage, key string) string {
	raw, ok := claims[key]
	if !ok {
		return ""
	}
	var s string
	_ = json.Unmarshal(raw, &s)
	return strings.TrimSpace(s)
}

func extractStringSliceClaim(claims map[string]json.RawMessage, key string) []string {
	if key == "" {
		return nil
	}
	raw, ok := claims[key]
	if !ok {
		return nil
	}
	var list []string
	if json.Unmarshal(raw, &list) == nil {
		return list
	}
	var single string
	if json.Unmarshal(raw, &single) == nil && single != "" {
		return []string{single}
	}
	return nil
}

func randomToken(nBytes int) (string, error) {
	b := make([]byte, nBytes)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}
