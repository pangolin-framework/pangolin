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
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	gooidc "github.com/coreos/go-oidc/v3/oidc"
	modid "github.com/pangolin-framework/pangolin/modules/identity"
	"github.com/pangolin-framework/pangolin/security/keyring"
	"github.com/pangolin-framework/pangolin/security/policy"
	"github.com/pangolin-framework/pangolin/security/scope"
	"golang.org/x/oauth2"
)

var (
	ErrInvalid          = errors.New("OIDC_INVALID")
	ErrProviderNotFound = errors.New("OIDC_PROVIDER_NOT_FOUND")
	ErrProviderDisabled = errors.New("OIDC_PROVIDER_DISABLED")
	ErrStateInvalid     = errors.New("OIDC_STATE_INVALID")
	ErrTicketInvalid    = errors.New("OIDC_LINK_TICKET_INVALID")
	ErrConflict         = errors.New("OIDC_CONFLICT")
)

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
	Status      CallbackStatus    `json:"status"`
	Tokens      *modid.AuthTokens `json:"tokens,omitempty"`
	LinkTicket  string            `json:"link_ticket,omitempty"`
	ProviderID  string            `json:"provider_id,omitempty"`
	Email       string            `json:"email,omitempty"`
	DisplayName string            `json:"display_name,omitempty"`
	Groups      []string          `json:"groups,omitempty"`
}

type authPendingState struct {
	TenantID     string
	ProviderID   string
	Nonce        string
	CodeVerifier string
	ExpiresAt    time.Time
}

type pendingLinkTicket struct {
	TenantID    string
	ProviderID  string
	Subject     string
	Email       string
	DisplayName string
	Groups      []string
	ExpiresAt   time.Time
}

// Config configures the OIDC Service.
type Config struct {
	Store      Store
	Identity   *modid.Service
	Encryptor  keyring.EnvelopeEncryptor
	RoleStore  policy.GrantStore
	HTTPClient *http.Client
	StateTTL   time.Duration
	TicketTTL  time.Duration
	Clock      func() time.Time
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
		cfg.HTTPClient = &http.Client{Timeout: 10 * time.Second}
	}
	if cfg.StateTTL <= 0 {
		cfg.StateTTL = 10 * time.Minute
	}
	if cfg.TicketTTL <= 0 {
		cfg.TicketTTL = 15 * time.Minute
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
	state := randomToken(24)
	nonce := randomToken(24)
	verifier := oauth2.GenerateVerifier()

	s.mu.Lock()
	s.pruneExpiredLocked(s.now())
	s.states[state] = authPendingState{
		TenantID:     tenantID,
		ProviderID:   providerID,
		Nonce:        nonce,
		CodeVerifier: verifier,
		ExpiresAt:    s.now().Add(s.cfg.StateTTL),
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
	displayName := extractStringClaim(rawClaims, "name")
	groups := extractStringSliceClaim(rawClaims, p.GroupClaim)

	link, err := s.cfg.Store.GetLink(ctx, tenantID, providerID, idToken.Subject)
	if err == nil {
		if err := s.syncGroupRoles(ctx, p, link.AccountID, groups); err != nil {
			return CallbackResult{}, err
		}
		tokens, err := s.cfg.Identity.IssueTokensForExternalLogin(ctx, tenantID, link.AccountID, providerID, clientIP, userAgent)
		if err != nil {
			return CallbackResult{}, err
		}
		return CallbackResult{
			Status:      CallbackAuthenticated,
			Tokens:      &tokens,
			ProviderID:  providerID,
			Email:       email,
			DisplayName: displayName,
			Groups:      groups,
		}, nil
	}

	// Unbound external subject: issue short-lived LinkTicket for create/bind flow.
	ticket := "olt_" + randomToken(24)
	s.mu.Lock()
	s.pruneExpiredLocked(now)
	s.tickets[ticket] = pendingLinkTicket{
		TenantID:    tenantID,
		ProviderID:  providerID,
		Subject:     idToken.Subject,
		Email:       email,
		DisplayName: displayName,
		Groups:      groups,
		ExpiresAt:   now.Add(s.cfg.TicketTTL),
	}
	s.mu.Unlock()

	return CallbackResult{
		Status:      CallbackUnbound,
		LinkTicket:  ticket,
		ProviderID:  providerID,
		Email:       email,
		DisplayName: displayName,
		Groups:      groups,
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
	acc, err := s.cfg.Identity.CreateExternalAccount(ctx, t.TenantID, t.Email, username, t.DisplayName)
	if err != nil {
		return modid.AuthTokens{}, modid.Account{}, err
	}
	if err := s.cfg.Store.CreateLink(ctx, ExternalLink{
		TenantID:        t.TenantID,
		ProviderID:      t.ProviderID,
		ExternalSubject: t.Subject,
		AccountID:       acc.ID,
		Email:           t.Email,
		LinkedAt:        s.now(),
	}); err != nil {
		return modid.AuthTokens{}, modid.Account{}, err
	}
	if err := s.syncGroupRoles(ctx, p, acc.ID, t.Groups); err != nil {
		return modid.AuthTokens{}, acc, err
	}
	if acc.State != modid.StateActive {
		return modid.AuthTokens{}, acc, modid.ErrAccountPending
	}
	tokens, err := s.cfg.Identity.IssueTokensForExternalLogin(ctx, t.TenantID, acc.ID, t.ProviderID, clientIP, userAgent)
	return tokens, acc, err
}

// CompleteUnboundBind consumes linkTicket, binds the external identity to an
// existing active panGOlin accountID, syncs group roles, and issues tokens.
func (s *Service) CompleteUnboundBind(ctx context.Context, tenantID, linkTicket, accountID, clientIP, userAgent string) (modid.AuthTokens, error) {
	t, err := s.consumeTicket(tenantID, linkTicket)
	if err != nil {
		return modid.AuthTokens{}, err
	}
	p, err := s.cfg.Store.GetProvider(ctx, t.TenantID, t.ProviderID)
	if err != nil {
		return modid.AuthTokens{}, err
	}
	if _, err := s.cfg.Identity.GetAccount(ctx, t.TenantID, accountID); err != nil {
		return modid.AuthTokens{}, err
	}
	if err := s.cfg.Store.CreateLink(ctx, ExternalLink{
		TenantID:        t.TenantID,
		ProviderID:      t.ProviderID,
		ExternalSubject: t.Subject,
		AccountID:       accountID,
		Email:           t.Email,
		LinkedAt:        s.now(),
	}); err != nil {
		return modid.AuthTokens{}, err
	}
	if err := s.syncGroupRoles(ctx, p, accountID, t.Groups); err != nil {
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

func (s *Service) syncGroupRoles(ctx context.Context, p ProviderConfig, accountID string, groups []string) error {
	if s.cfg.RoleStore == nil || len(p.GroupRoleMap) == 0 {
		return nil
	}
	tenantScope := scope.ScopeRef{TenantID: p.TenantID, Kind: "tenant", ID: p.TenantID}
	principal := scope.PrincipalRef{Kind: "user", ID: accountID}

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
	current, err := s.cfg.RoleStore.PrincipalRoleIDs(ctx, tenantScope, principal)
	if err != nil {
		return err
	}
	for roleID := range desired {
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
	for _, roleID := range current {
		if managedRoles[roleID] && !desired[roleID] {
			if err := s.cfg.RoleStore.UnassignRole(ctx, tenantScope, principal, roleID); err != nil {
				return err
			}
		}
	}
	return nil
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

func randomToken(nBytes int) string {
	b := make([]byte, nBytes)
	_, _ = rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

func randomHex(nBytes int) string {
	b := make([]byte, nBytes)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}
