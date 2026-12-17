// Package oidc implements external OpenID Connect (Google / OIDC) login as an
// independent Go sub-module isolated from the root panGOlin go.mod.
//
// It supports Auth-Code + PKCE (S256), dynamic provider management with
// KeyRing envelope-encrypted client secrets, enterprise private-network &
// per-provider CA TLS configuration, pluggable multi-replica StateStore,
// unbound-account create/bind completion flows, and IdP group-to-role sync.
package oidc

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	gooidc "github.com/coreos/go-oidc/v3/oidc"
	"github.com/pangolin-framework/pangolin/kernel/clock"
	modid "github.com/pangolin-framework/pangolin/modules/identity"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	secid "github.com/pangolin-framework/pangolin/security/identity"
	"github.com/pangolin-framework/pangolin/security/keyring"
	"github.com/pangolin-framework/pangolin/security/policy"
	"github.com/pangolin-framework/pangolin/security/scope"
	"golang.org/x/oauth2"
)

var (
	ErrInvalid              = errors.New("OIDC_INVALID")
	ErrProviderNotFound     = errors.New("OIDC_PROVIDER_NOT_FOUND")
	ErrProviderDisabled     = errors.New("OIDC_PROVIDER_DISABLED")
	ErrLinkNotFound         = errors.New("OIDC_LINK_NOT_FOUND")
	ErrStateInvalid         = errors.New("OIDC_STATE_INVALID")
	ErrTicketInvalid        = errors.New("OIDC_LINK_TICKET_INVALID")
	ErrConflict             = errors.New("OIDC_CONFLICT")
	ErrGroupNotAllowed      = errors.New("OIDC_GROUP_NOT_ALLOWED")
	ErrRegistrationDisabled = errors.New("OIDC_REGISTRATION_DISABLED")
	ErrIssuerChangeDenied   = errors.New("OIDC_ISSUER_CHANGE_DENIED")
)

const (
	RegistrationDefault  = ""
	RegistrationAuto     = "auto"
	RegistrationApproval = "approval"
	RegistrationDisabled = "disabled"
)

const (
	defaultMaxPendingStates  = 4096
	defaultMaxPendingTickets = 4096
)

var cgnatPrefix = netip.MustParsePrefix("100.64.0.0/10")

// ProviderConfig stores dynamic OIDC provider settings for one tenant.
// ClientSecret is accepted on writes, encrypted at rest via EnvelopeEncryptor
// (keyring.PurposeOIDCSecret), and omitted from JSON serialization.
//
// Revision is the optimistic-concurrency token of the whole configuration: it
// increases on every successful write, and updates must echo the Revision they
// read. Generation changes only on a trust (issuer/client) rotation. Incarnation
// is a random identity assigned when the provider row is created and never
// reused, so a provider deleted and re-created under the same ID is distinct.
type ProviderConfig struct {
	TenantID string `json:"tenant_id"`
	ID       string `json:"id"`
	Name     string `json:"name"`
	// IssuerURL is stored verbatim after trimming surrounding whitespace;
	// trailing slashes are preserved because OpenID Connect Discovery 1.0 §4.3
	// requires exact issuer matching.
	IssuerURL          string            `json:"issuer_url"`
	ClientID           string            `json:"client_id"`
	ClientSecret       string            `json:"-"`
	ClientSecretEnc    string            `json:"-"`
	RedirectURL        string            `json:"redirect_url"`
	Scopes             []string          `json:"scopes"`
	GroupClaim         string            `json:"group_claim,omitempty"`
	GroupRoleMap       map[string]string `json:"group_role_map,omitempty"`
	CAPEM              string            `json:"ca_pem,omitempty"`
	InsecureSkipVerify bool              `json:"insecure_skip_verify,omitempty"`
	AllowedGroups      []string          `json:"allowed_groups,omitempty"`
	RegistrationMode   string            `json:"registration_mode,omitempty"`
	Generation         int64             `json:"generation,omitempty"`
	Revision           int64             `json:"revision"`
	Incarnation        string            `json:"incarnation"`
	Enabled            bool              `json:"enabled"`
	CreatedAt          time.Time         `json:"created_at"`
	UpdatedAt          time.Time         `json:"updated_at"`
}

// ExternalLink maps one external IdP subject within an immutable
// (provider_id, provider_generation, issuer_url) namespace to a panGOlin account.
// LinkID is an immutable random identity generated when the link row is created
// and never reused if the natural key is unbound and re-bound.
type ExternalLink struct {
	LinkID             string    `json:"link_id"`
	TenantID           string    `json:"tenant_id"`
	ProviderID         string    `json:"provider_id"`
	ProviderGeneration int64     `json:"provider_generation,omitempty"`
	IssuerURL          string    `json:"issuer_url,omitempty"`
	ExternalSubject    string    `json:"external_subject"`
	AccountID          string    `json:"account_id"`
	Email              string    `json:"email,omitempty"`
	SyncedRoles        []string  `json:"synced_roles,omitempty"`
	LinkedAt           time.Time `json:"linked_at"`
}

// RoleOrigin returns the policy role origin owned exclusively by this link
// instance. Historical rows upgraded from pre-4920009 schemas carry a
// "legacy_" LinkID prefix and retain LinkRoleOrigin(ProviderID,
// ProviderGeneration, ExternalSubject) so reconciled grants continue to sync
// and revoke cleanly; all newly created links bind their origin to LinkID so
// stale callbacks or compensations from an unbound link can never touch a
// re-linked account's grants.
func (l ExternalLink) RoleOrigin() string {
	base := LinkRoleOrigin(l.ProviderID, l.ProviderGeneration, l.ExternalSubject)
	id := strings.TrimSpace(l.LinkID)
	if id == "" || strings.HasPrefix(id, "legacy_") {
		return base
	}
	linkHash := sha256.Sum256([]byte(id))
	return fmt.Sprintf("%s:l:%x", base, linkHash[:12])
}

// Store persists dynamic OIDC providers and account external links.
type Store interface {
	// UpsertProvider is an administrative write that does not check a caller
	// snapshot; it still advances Revision and never reuses Generation.
	UpsertProvider(ctx context.Context, p ProviderConfig) error
	// CompareAndSwapProvider is the linearization point of provider writes.
	// expectedRevision 0 inserts a new provider (p.Revision must be 1); otherwise
	// the stored row must hold (expectedRevision, p.Incarnation), p.Revision must
	// be expectedRevision+1 and p.Generation the stored generation or one more.
	// Any mismatch, including a concurrent write, returns ErrConflict.
	CompareAndSwapProvider(ctx context.Context, p ProviderConfig, expectedRevision int64) error
	GetProvider(ctx context.Context, tenantID, providerID string) (ProviderConfig, error)
	ListProviders(ctx context.Context, tenantID string) ([]ProviderConfig, error)
	DeleteProvider(ctx context.Context, tenantID, providerID string) error
	CountProviderLinks(ctx context.Context, tenantID, providerID string) (int64, error)

	GetLink(ctx context.Context, tenantID, providerID string, generation int64, subject string) (ExternalLink, error)
	CreateLink(ctx context.Context, link ExternalLink) error
	// VerifyLink locks (inside a transaction) and verifies that the exact link
	// instance (TenantID, ProviderID, ProviderGeneration, ExternalSubject,
	// LinkID, AccountID) still exists, returning ErrLinkNotFound when unbound or
	// replaced by a newer link instance.
	VerifyLink(ctx context.Context, link ExternalLink) error
	// UpdateLinkSyncedRoles records roles on the exact link instance (matching
	// TenantID, ProviderID, ProviderGeneration, ExternalSubject, LinkID, and
	// AccountID) and is the link fence of role sync: it returns ErrLinkNotFound
	// when that exact link instance is gone, judged by a current (locking) read
	// inside a transaction.
	UpdateLinkSyncedRoles(ctx context.Context, link ExternalLink, roles []string) error
	ListAccountLinks(ctx context.Context, tenantID, accountID string) ([]ExternalLink, error)
	// DeleteLink deletes the exact link instance (matching TenantID, ProviderID,
	// ProviderGeneration, ExternalSubject, LinkID, and AccountID), returning
	// ErrLinkNotFound if that exact link instance no longer exists.
	DeleteLink(ctx context.Context, link ExternalLink) error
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

// CreateStatus identifies whether CompleteUnboundCreate finished login or
// persisted a pending-approval account and ExternalLink awaiting admin review.
type CreateStatus string

const (
	CreateAuthenticated   CreateStatus = "authenticated"
	CreatePendingApproval CreateStatus = "pending_approval"
)

// CreateResult is returned by CompleteUnboundCreate. When Status is
// CreatePendingApproval, Account (in StatePending) and ExternalLink have both
// been persisted and err is nil so callers wrapping CompleteUnboundCreate in
// persistence/uow commit cleanly instead of rolling back.
type CreateResult struct {
	Status  CreateStatus      `json:"status"`
	Account modid.Account     `json:"account"`
	Tokens  *modid.AuthTokens `json:"tokens,omitempty"`
}

// AuthState stores ephemeral CSRF state, nonce, PKCE verifier, and bound
// provider trust generation between BeginAuth and HandleCallback.
type AuthState struct {
	TenantID            string    `json:"tenant_id"`
	ProviderID          string    `json:"provider_id"`
	ProviderGeneration  int64     `json:"provider_generation"`
	ProviderIncarnation string    `json:"provider_incarnation"`
	IssuerURL           string    `json:"issuer_url"`
	ClientID            string    `json:"client_id"`
	Nonce               string    `json:"nonce"`
	CodeVerifier        string    `json:"code_verifier"`
	ExpiresAt           time.Time `json:"expires_at"`
}

// LinkTicket stores ephemeral external identity claims and bound provider trust
// generation between HandleCallback (CallbackUnbound) and
// CompleteUnboundCreate / CompleteUnboundBind.
type LinkTicket struct {
	TenantID            string    `json:"tenant_id"`
	ProviderID          string    `json:"provider_id"`
	ProviderGeneration  int64     `json:"provider_generation"`
	ProviderIncarnation string    `json:"provider_incarnation"`
	IssuerURL           string    `json:"issuer_url"`
	ClientID            string    `json:"client_id"`
	Subject             string    `json:"subject"`
	Email               string    `json:"email,omitempty"`
	EmailVerified       bool      `json:"email_verified"`
	DisplayName         string    `json:"display_name,omitempty"`
	Groups              []string  `json:"groups,omitempty"`
	ExpiresAt           time.Time `json:"expires_at"`
}

// LinkTicketInfo is the non-secret read-only preview returned by PeekLinkTicket
// for account-linking confirmation UIs. It omits the raw external subject.
type LinkTicketInfo struct {
	TenantID      string    `json:"tenant_id"`
	ProviderID    string    `json:"provider_id"`
	Email         string    `json:"email,omitempty"`
	EmailVerified bool      `json:"email_verified"`
	DisplayName   string    `json:"display_name,omitempty"`
	Groups        []string  `json:"groups,omitempty"`
	ExpiresAt     time.Time `json:"expires_at"`
}

// BindRequest binds a pending LinkTicket to an existing account after the caller
// has independently authenticated account ownership (for example via password + MFA).
type BindRequest struct {
	TenantID       string
	LinkTicket     string
	AccountID      string
	ClientIP       string
	UserAgent      string
	SkipEmailMatch bool
}

// StateStore persists short-lived OIDC AuthStates and LinkTickets.
// Implementations backing multi-replica deployments (e.g. Redis) MUST ensure
// TakeState and TakeTicket are atomic get-and-delete operations to prevent
// concurrent replay.
type StateStore interface {
	PutState(ctx context.Context, state string, val AuthState) error
	TakeState(ctx context.Context, state string) (AuthState, bool, error)
	PutTicket(ctx context.Context, ticket string, val LinkTicket) error
	PeekTicket(ctx context.Context, ticket string) (LinkTicket, bool, error)
	TakeTicket(ctx context.Context, ticket string) (LinkTicket, bool, error)
}

type memoryStateStore struct {
	mu                sync.Mutex
	states            map[string]AuthState
	tickets           map[string]LinkTicket
	maxPendingStates  int
	maxPendingTickets int
	clock             clock.Clock
}

func newMemoryStateStore(maxStates, maxTickets int, c clock.Clock) *memoryStateStore {
	return &memoryStateStore{
		states:            map[string]AuthState{},
		tickets:           map[string]LinkTicket{},
		maxPendingStates:  maxStates,
		maxPendingTickets: maxTickets,
		clock:             clock.Effective(c),
	}
}

func (m *memoryStateStore) pruneLocked(now time.Time) {
	for k, v := range m.states {
		if !v.ExpiresAt.After(now) {
			delete(m.states, k)
		}
	}
	for k, v := range m.tickets {
		if !v.ExpiresAt.After(now) {
			delete(m.tickets, k)
		}
	}
}

func (m *memoryStateStore) PutState(_ context.Context, state string, val AuthState) error {
	now := clock.Effective(m.clock).Now().UTC()
	m.mu.Lock()
	defer m.mu.Unlock()
	m.pruneLocked(now)
	if len(m.states) >= m.maxPendingStates {
		return fmt.Errorf("%w: pending auth state capacity exceeded", ErrConflict)
	}
	m.states[state] = val
	return nil
}

func (m *memoryStateStore) TakeState(_ context.Context, state string) (AuthState, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	val, ok := m.states[state]
	delete(m.states, state)
	return val, ok, nil
}

func (m *memoryStateStore) PutTicket(_ context.Context, ticket string, val LinkTicket) error {
	now := clock.Effective(m.clock).Now().UTC()
	m.mu.Lock()
	defer m.mu.Unlock()
	m.pruneLocked(now)
	if len(m.tickets) >= m.maxPendingTickets {
		return fmt.Errorf("%w: pending link ticket capacity exceeded", ErrConflict)
	}
	m.tickets[ticket] = val
	return nil
}

func (m *memoryStateStore) PeekTicket(_ context.Context, ticket string) (LinkTicket, bool, error) {
	now := clock.Effective(m.clock).Now().UTC()
	m.mu.Lock()
	defer m.mu.Unlock()
	m.pruneLocked(now)
	val, ok := m.tickets[ticket]
	return val, ok, nil
}

func (m *memoryStateStore) TakeTicket(_ context.Context, ticket string) (LinkTicket, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	val, ok := m.tickets[ticket]
	delete(m.tickets, ticket)
	return val, ok, nil
}

// Config configures the OIDC Service.
type Config struct {
	Store     Store
	Identity  *modid.Service
	Encryptor keyring.EnvelopeEncryptor
	RoleStore policy.GrantStore
	// StateStore optionally replaces the default in-memory state/ticket store
	// for multi-replica deployments (e.g. Redis).
	StateStore StateStore
	HTTPClient *http.Client
	// HTTPClientForProvider optionally supplies a per-provider *http.Client
	// (taking precedence over HTTPClient and per-provider CAPEM/InsecureSkipVerify).
	HTTPClientForProvider func(ctx context.Context, p ProviderConfig) (*http.Client, error)
	StateTTL              time.Duration
	TicketTTL             time.Duration
	MaxPendingStates      int
	MaxPendingTickets     int
	// AllowPrivateNetworks permits HTTPS OIDC providers hosted on RFC1918,
	// IPv6 ULA (fc00::/7), and CGNAT (100.64.0.0/10) private addresses while
	// continuing to block link-local (including cloud metadata 169.254.169.254
	// and fe80::/10), loopback, multicast, and unspecified addresses.
	AllowPrivateNetworks bool
	// AllowLoopback permits HTTPS OIDC providers on loopback addresses
	// (127.0.0.0/8, ::1, localhost) without permitting plaintext HTTP.
	AllowLoopback bool
	// AllowInsecureLoopbackForTesting permits HTTP and HTTPS loopback URLs in tests.
	AllowInsecureLoopbackForTesting bool
	Clock                           clock.Clock
	// LinkTx runs each link/role critical section in one database transaction
	// shared by Store and RoleStore (for example persistence/uow Within with a
	// tenant-bound scope). IdP HTTP I/O always happens before it. When ctx
	// already carries an active UOW, the section joins it and LinkTx is not
	// called. Without either, the Service uses a compensating protocol that is
	// safe for every interleaving but not for a process crash in between; see
	// ADR18. Production deployments with SQL stores should set LinkTx.
	LinkTx func(ctx context.Context, tenantID string, fn func(context.Context) error) error
}

// Service orchestrates OIDC Auth-Code + PKCE login, dynamic provider
// management, unbound create/bind flows, and group-to-role sync.
type Service struct {
	cfg        Config
	stateStore StateStore
}

// NewService constructs an OIDC Service.
func NewService(cfg Config) (*Service, error) {
	if cfg.Store == nil || cfg.Identity == nil || cfg.Encryptor == nil {
		return nil, ErrInvalid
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
	cfg.Clock = clock.Effective(cfg.Clock)
	pol := networkPolicy{
		allowPrivateNetworks:  cfg.AllowPrivateNetworks,
		allowLoopbackHTTPS:    cfg.AllowLoopback,
		allowInsecureLoopback: cfg.AllowInsecureLoopbackForTesting,
	}
	if cfg.HTTPClient == nil {
		cli, _, err := safeHTTPClientWithOptions(pol, "", false)
		if err != nil {
			return nil, err
		}
		cfg.HTTPClient = cli
	}
	st := cfg.StateStore
	if st == nil {
		st = newMemoryStateStore(cfg.MaxPendingStates, cfg.MaxPendingTickets, cfg.Clock)
	}
	return &Service{
		cfg:        cfg,
		stateStore: st,
	}, nil
}

type networkPolicy struct {
	allowPrivateNetworks  bool
	allowLoopbackHTTPS    bool
	allowInsecureLoopback bool
}

func (s *Service) netPolicy() networkPolicy {
	return networkPolicy{
		allowPrivateNetworks:  s.cfg.AllowPrivateNetworks,
		allowLoopbackHTTPS:    s.cfg.AllowLoopback,
		allowInsecureLoopback: s.cfg.AllowInsecureLoopbackForTesting,
	}
}

func isAllowedRemoteIP(ip netip.Addr, allowLoopback bool) bool {
	return isAllowedRemoteIPWithPolicy(ip, networkPolicy{allowInsecureLoopback: allowLoopback})
}

func isAllowedRemoteIPWithPolicy(ip netip.Addr, pol networkPolicy) bool {
	if !ip.IsValid() {
		return false
	}
	ip = ip.Unmap()
	// Always block link-local (including cloud metadata 169.254.169.254 and fe80::/10),
	// multicast, and unspecified addresses regardless of network policy.
	if ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsMulticast() || ip.IsUnspecified() || ip.IsInterfaceLocalMulticast() {
		return false
	}
	if ip.IsLoopback() {
		return pol.allowLoopbackHTTPS || pol.allowInsecureLoopback
	}
	if ip.IsPrivate() || cgnatPrefix.Contains(ip) {
		return pol.allowPrivateNetworks
	}
	return true
}

func validateProviderURL(raw string, allowLoopback bool) error {
	return validateProviderURLWithPolicy(raw, networkPolicy{allowInsecureLoopback: allowLoopback})
}

func validateProviderURLWithPolicy(raw string, pol networkPolicy) error {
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
		if !pol.allowInsecureLoopback || !isLoopbackHost {
			return fmt.Errorf("%w: provider url must use https", ErrInvalid)
		}
	default:
		return fmt.Errorf("%w: unsupported url scheme %q", ErrInvalid, u.Scheme)
	}
	if isLocalHost && !(pol.allowLoopbackHTTPS || pol.allowInsecureLoopback) {
		return fmt.Errorf("%w: loopback host not allowed", ErrInvalid)
	}
	if ipErr == nil && !isAllowedRemoteIPWithPolicy(ip, pol) {
		return fmt.Errorf("%w: non-public ip host not allowed", ErrInvalid)
	}
	return nil
}

func safeHTTPClient(allowLoopback bool) *http.Client {
	cli, _, _ := safeHTTPClientWithOptions(networkPolicy{allowInsecureLoopback: allowLoopback}, "", false)
	return cli
}

func safeHTTPClientWithOptions(pol networkPolicy, caPEM string, insecureSkipVerify bool) (*http.Client, func(), error) {
	var tlsCfg *tls.Config
	trimmedCA := strings.TrimSpace(caPEM)
	if trimmedCA != "" || insecureSkipVerify {
		tlsCfg = &tls.Config{
			MinVersion:         tls.VersionTLS12,
			InsecureSkipVerify: insecureSkipVerify, //nolint:gosec // explicitly configured per provider
		}
		if trimmedCA != "" {
			pool, err := x509.SystemCertPool()
			if err != nil || pool == nil {
				pool = x509.NewCertPool()
			}
			if !pool.AppendCertsFromPEM([]byte(trimmedCA)) {
				return nil, nil, fmt.Errorf("%w: invalid ca_pem", ErrInvalid)
			}
			tlsCfg.RootCAs = pool
		}
	}
	dialer := &net.Dialer{Timeout: 5 * time.Second, KeepAlive: 30 * time.Second}
	tr := &http.Transport{
		Proxy:           nil,
		TLSClientConfig: tlsCfg,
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
				if !isAllowedRemoteIPWithPolicy(ip, pol) {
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
			return validateProviderURLWithPolicy(req.URL.String(), pol)
		},
	}, tr.CloseIdleConnections, nil
}

func (s *Service) httpClientFor(ctx context.Context, p ProviderConfig) (*http.Client, func(), error) {
	if s.cfg.HTTPClientForProvider != nil {
		cli, err := s.cfg.HTTPClientForProvider(ctx, p)
		if err != nil {
			return nil, nil, err
		}
		if cli == nil {
			return nil, nil, fmt.Errorf("%w: nil http client from provider factory", ErrInvalid)
		}
		return cli, func() {}, nil
	}
	if strings.TrimSpace(p.CAPEM) != "" || p.InsecureSkipVerify {
		return safeHTTPClientWithOptions(s.netPolicy(), p.CAPEM, p.InsecureSkipVerify)
	}
	return s.cfg.HTTPClient, func() {}, nil
}

func (s *Service) now() time.Time { return clock.Effective(s.cfg.Clock).Now().UTC() }

func providerSecretAAD(tenantID, providerID string) []byte {
	return []byte("oidc:client_secret:" + tenantID + ":" + providerID)
}

func validateRegistrationMode(mode string) (string, error) {
	norm := strings.ToLower(strings.TrimSpace(mode))
	switch norm {
	case RegistrationDefault, RegistrationAuto, RegistrationApproval, RegistrationDisabled:
		return norm, nil
	default:
		return "", fmt.Errorf("%w: unsupported registration_mode %q", ErrInvalid, mode)
	}
}

func normalizeAllowedGroups(groups []string) []string {
	if len(groups) == 0 {
		return nil
	}
	out := make([]string, 0, len(groups))
	for _, g := range groups {
		g = strings.TrimSpace(g)
		if g != "" && !slices.Contains(out, g) {
			out = append(out, g)
		}
	}
	return out
}

func hasAllowedGroup(userGroups, allowed []string) bool {
	for _, g := range userGroups {
		if slices.Contains(allowed, g) {
			return true
		}
	}
	return false
}

func (s *Service) normalizeAndSealProvider(ctx context.Context, p ProviderConfig, existing *ProviderConfig) (ProviderConfig, error) {
	p.TenantID = strings.TrimSpace(p.TenantID)
	p.ID = strings.TrimSpace(p.ID)
	p.Name = strings.TrimSpace(p.Name)
	p.IssuerURL = strings.TrimSpace(p.IssuerURL)
	p.ClientID = strings.TrimSpace(p.ClientID)
	p.RedirectURL = strings.TrimSpace(p.RedirectURL)
	p.CAPEM = strings.TrimSpace(p.CAPEM)
	if p.TenantID == "" || p.ID == "" || p.Name == "" || p.IssuerURL == "" || p.ClientID == "" || p.RedirectURL == "" {
		return ProviderConfig{}, ErrInvalid
	}
	pol := s.netPolicy()
	if err := validateProviderURLWithPolicy(p.IssuerURL, pol); err != nil {
		return ProviderConfig{}, err
	}
	if err := validateProviderURLWithPolicy(p.RedirectURL, pol); err != nil {
		return ProviderConfig{}, err
	}
	if p.CAPEM != "" {
		if !x509.NewCertPool().AppendCertsFromPEM([]byte(p.CAPEM)) {
			return ProviderConfig{}, fmt.Errorf("%w: invalid ca_pem", ErrInvalid)
		}
	}
	regMode, err := validateRegistrationMode(p.RegistrationMode)
	if err != nil {
		return ProviderConfig{}, err
	}
	p.RegistrationMode = regMode
	p.AllowedGroups = normalizeAllowedGroups(p.AllowedGroups)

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
		if existing == nil || existing.ClientSecretEnc == "" {
			return ProviderConfig{}, fmt.Errorf("%w: client_secret is required", ErrInvalid)
		}
		p.ClientSecretEnc = existing.ClientSecretEnc
	}
	now := s.now()
	if existing != nil && !existing.CreatedAt.IsZero() {
		p.CreatedAt = existing.CreatedAt
	} else if p.CreatedAt.IsZero() {
		p.CreatedAt = now
	}
	p.UpdatedAt = now
	return p, nil
}

// UpsertProvider creates or updates a dynamic OIDC provider for tenant,
// encrypting ClientSecret with KeyRing EnvelopeEncryptor (PurposeOIDCSecret).
//
// Writes use optimistic concurrency on the whole configuration: a create must
// carry Revision 0 and no Incarnation; an update must echo the Revision and
// Incarnation it read. A stale snapshot (any setting changed meanwhile, or the
// provider was deleted and re-created) returns ErrConflict instead of silently
// overwriting another administrator's decision; reload and decide again.
//
// Changing IssuerURL or ClientID on a provider that already has bound
// ExternalLinks is rejected with ErrIssuerChangeDenied so subjects from a new
// IdP can never inherit old links; use RotateProviderTrust to intentionally
// start a new isolated trust generation while preserving historical links.
func (s *Service) UpsertProvider(ctx context.Context, p ProviderConfig) (ProviderConfig, error) {
	tid := strings.TrimSpace(p.TenantID)
	pid := strings.TrimSpace(p.ID)
	var existing *ProviderConfig
	if tid != "" && pid != "" {
		cur, err := s.cfg.Store.GetProvider(ctx, tid, pid)
		if err == nil {
			existing = &cur
		} else if !errors.Is(err, ErrProviderNotFound) {
			return ProviderConfig{}, err
		}
	}
	p, err := s.normalizeAndSealProvider(ctx, p, existing)
	if err != nil {
		return ProviderConfig{}, err
	}
	if existing == nil {
		if p.Revision != 0 || p.Incarnation != "" {
			// The caller edits a provider that no longer exists.
			return ProviderConfig{}, fmt.Errorf("%w: provider %q no longer exists", ErrConflict, p.ID)
		}
		incarnation, err := newIncarnation()
		if err != nil {
			return ProviderConfig{}, err
		}
		p.Generation, p.Revision, p.Incarnation = 1, 1, incarnation
		if err := s.cfg.Store.CompareAndSwapProvider(ctx, p, 0); err != nil {
			return ProviderConfig{}, err
		}
		p.ClientSecret = ""
		return p, nil
	}
	if err := checkSnapshot(p, *existing); err != nil {
		return ProviderConfig{}, err
	}
	gen := existing.Generation
	if gen <= 0 {
		gen = 1
	}
	if existing.IssuerURL != p.IssuerURL || existing.ClientID != p.ClientID {
		linkCount, err := s.cfg.Store.CountProviderLinks(ctx, p.TenantID, p.ID)
		if err != nil {
			return ProviderConfig{}, err
		}
		if linkCount > 0 {
			return ProviderConfig{}, fmt.Errorf("%w: provider %q has %d existing external link(s); use RotateProviderTrust to start a new isolated generation", ErrIssuerChangeDenied, p.ID, linkCount)
		}
		if gen == math.MaxInt64 {
			return ProviderConfig{}, ErrConflict
		}
		gen++
	}
	p.Generation = gen
	return s.swapProvider(ctx, p, *existing)
}

// RotateProviderTrust explicitly advances an existing provider to a new
// immutable trust generation (incrementing Generation by 1), isolating all
// future logins from historical ExternalLinks and invalidating any pending
// AuthStates or LinkTickets issued under previous generations. Historical links
// remain preserved for audit and are never silently transferred. Like
// UpsertProvider, it requires the Revision and Incarnation the caller read.
func (s *Service) RotateProviderTrust(ctx context.Context, p ProviderConfig) (ProviderConfig, error) {
	tid := strings.TrimSpace(p.TenantID)
	pid := strings.TrimSpace(p.ID)
	if tid == "" || pid == "" {
		return ProviderConfig{}, ErrInvalid
	}
	cur, err := s.cfg.Store.GetProvider(ctx, tid, pid)
	if err != nil {
		return ProviderConfig{}, err
	}
	p, err = s.normalizeAndSealProvider(ctx, p, &cur)
	if err != nil {
		return ProviderConfig{}, err
	}
	if err := checkSnapshot(p, cur); err != nil {
		return ProviderConfig{}, err
	}
	gen := cur.Generation
	if gen <= 0 {
		gen = 1
	}
	if gen == math.MaxInt64 {
		return ProviderConfig{}, ErrConflict
	}
	p.Generation = gen + 1
	return s.swapProvider(ctx, p, cur)
}

// checkSnapshot rejects writes based on another revision or incarnation.
func checkSnapshot(p, current ProviderConfig) error {
	if p.Revision != current.Revision || p.Incarnation != current.Incarnation {
		return fmt.Errorf("%w: provider %q changed since revision %d; reload before saving", ErrConflict, p.ID, p.Revision)
	}
	return nil
}

func (s *Service) swapProvider(ctx context.Context, p, current ProviderConfig) (ProviderConfig, error) {
	if current.Revision == math.MaxInt64 {
		return ProviderConfig{}, ErrConflict // fail closed instead of wrapping
	}
	p.Revision, p.Incarnation = current.Revision+1, current.Incarnation
	if err := s.cfg.Store.CompareAndSwapProvider(ctx, p, current.Revision); err != nil {
		return ProviderConfig{}, err
	}
	p.ClientSecret = ""
	return p, nil
}

func newIncarnation() (string, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return fmt.Sprintf("%x", b), nil
}

// ListProviders lists configured providers for tenant (secrets never populated).
func (s *Service) ListProviders(ctx context.Context, tenantID string) ([]ProviderConfig, error) {
	return s.cfg.Store.ListProviders(ctx, tenantID)
}

// DeleteProvider removes a dynamic OIDC provider.
func (s *Service) DeleteProvider(ctx context.Context, tenantID, providerID string) error {
	// Bound links carry independently revocable grants. Require explicit unbind
	// first so a cascade can never discard their sole revocation evidence.
	count, err := s.cfg.Store.CountProviderLinks(ctx, tenantID, providerID)
	if err != nil {
		return err
	}
	if count != 0 {
		return fmt.Errorf("%w: unbind provider links before deleting trust", ErrConflict)
	}
	return s.cfg.Store.DeleteProvider(ctx, tenantID, providerID)
}

// ListAccountLinks returns all external OIDC links bound to accountID in tenantID.
func (s *Service) ListAccountLinks(ctx context.Context, tenantID, accountID string) ([]ExternalLink, error) {
	if ctx == nil || strings.TrimSpace(tenantID) == "" || strings.TrimSpace(accountID) == "" {
		return nil, ErrInvalid
	}
	return s.cfg.Store.ListAccountLinks(ctx, strings.TrimSpace(tenantID), strings.TrimSpace(accountID))
}

// UnbindAccountLink verifies that (providerID, subject) belongs to accountID
// within tenantID and deletes the external link for the provider's current
// generation (or the sole matching historical generation if rotated). When
// multiple historical generations hold the same (providerID, subject) for
// accountID, ErrConflict is returned; use UnbindAccountLinkForGeneration to
// target a specific generation explicitly. subject is an exact identifier:
// it is never trimmed, and a malformed subject (see ValidateSubject) is
// rejected with ErrInvalid.
func (s *Service) UnbindAccountLink(ctx context.Context, tenantID, accountID, providerID, subject string) error {
	if ctx == nil || strings.TrimSpace(tenantID) == "" || strings.TrimSpace(accountID) == "" || strings.TrimSpace(providerID) == "" {
		return ErrInvalid
	}
	if err := ValidateSubject(subject); err != nil {
		return err
	}
	tenantID = strings.TrimSpace(tenantID)
	accountID = strings.TrimSpace(accountID)
	providerID = strings.TrimSpace(providerID)
	return s.linkSection(ctx, tenantID, func(ctx context.Context) error {
		return s.unbindCurrentOrSoleLink(ctx, tenantID, accountID, providerID, subject)
	})
}

func (s *Service) unbindCurrentOrSoleLink(ctx context.Context, tenantID, accountID, providerID, subject string) error {
	gen := int64(1)
	if p, err := s.cfg.Store.GetProvider(ctx, tenantID, providerID); err == nil && p.Generation > 0 {
		gen = p.Generation
	}
	link, err := s.cfg.Store.GetLink(ctx, tenantID, providerID, gen, subject)
	currentOwnedByOther := err == nil && link.AccountID != accountID
	if errors.Is(err, ErrLinkNotFound) || currentOwnedByOther {
		links, listErr := s.cfg.Store.ListAccountLinks(ctx, tenantID, accountID)
		if listErr != nil {
			return listErr
		}
		var matches []ExternalLink
		for _, l := range links {
			if l.ProviderID == providerID && l.ExternalSubject == subject {
				matches = append(matches, l)
			}
		}
		switch len(matches) {
		case 0:
			if currentOwnedByOther {
				return scope.ErrDenied
			}
			return ErrLinkNotFound
		case 1:
			link = matches[0]
			err = nil
		default:
			return fmt.Errorf("%w: multiple generations bound for provider %q subject %q; use UnbindAccountLinkForGeneration", ErrConflict, providerID, subject)
		}
	}
	if err != nil {
		return err
	}
	return s.deleteAccountLinkAndRevokeRoles(ctx, tenantID, accountID, link)
}

// UnbindAccountLinkForGeneration verifies that (providerID, generation, subject)
// belongs to accountID within tenantID, deletes that exact link, and revokes any
// roles sourced exclusively from that provider generation. subject is never
// trimmed; a malformed subject is rejected with ErrInvalid.
func (s *Service) UnbindAccountLinkForGeneration(ctx context.Context, tenantID, accountID, providerID string, generation int64, subject string) error {
	if ctx == nil || strings.TrimSpace(tenantID) == "" || strings.TrimSpace(accountID) == "" || strings.TrimSpace(providerID) == "" || generation <= 0 {
		return ErrInvalid
	}
	if err := ValidateSubject(subject); err != nil {
		return err
	}
	tenantID = strings.TrimSpace(tenantID)
	accountID = strings.TrimSpace(accountID)
	providerID = strings.TrimSpace(providerID)
	return s.linkSection(ctx, tenantID, func(ctx context.Context) error {
		link, err := s.cfg.Store.GetLink(ctx, tenantID, providerID, generation, subject)
		if err != nil {
			return err
		}
		return s.deleteAccountLinkAndRevokeRoles(ctx, tenantID, accountID, link)
	})
}

// deleteAccountLinkAndRevokeRoles revokes the link's role origin, deletes the
// link and revokes the origin once more. Inside one transaction the origin and
// link row locks serialize it against a concurrent fenced sync (same lock
// order: origin, then link). Without a transaction the second revocation
// removes roles a concurrent callback granted after the first one but fenced
// before the delete; until the first revocation succeeds the link is kept as
// the retry evidence.
func (s *Service) deleteAccountLinkAndRevokeRoles(ctx context.Context, tenantID, accountID string, link ExternalLink) error {
	if link.AccountID != accountID {
		return scope.ErrDenied
	}
	origin := link.RoleOrigin()
	revoke := func() error {
		if s.cfg.RoleStore == nil {
			return nil
		}
		tenantScope := scope.ScopeRef{TenantID: tenantID, Kind: "tenant", ID: tenantID}
		principal := scope.PrincipalRef{Kind: "user", ID: accountID}
		return s.cfg.RoleStore.SyncOriginRoles(ctx, tenantScope, principal, origin, nil)
	}
	if err := revoke(); err != nil {
		return uow.Fail(ctx, err)
	}
	if err := s.cfg.Store.DeleteLink(ctx, link); err != nil {
		return uow.Fail(ctx, err)
	}
	if err := revoke(); err != nil {
		return uow.Fail(ctx, err)
	}
	return nil
}

// linkSection runs fn as one link/role critical section: inside the caller's
// active UOW, else inside Config.LinkTx, else directly (compensating mode).
func (s *Service) linkSection(ctx context.Context, tenantID string, fn func(context.Context) error) error {
	if _, active := uow.Current(ctx); active || s.cfg.LinkTx == nil {
		return fn(ctx)
	}
	return s.cfg.LinkTx(ctx, tenantID, fn)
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
	cli, cleanup, err := s.httpClientFor(ctx, p)
	if err != nil {
		return AuthStartResult{}, err
	}
	defer cleanup()

	oidcCtx := gooidc.ClientContext(ctx, cli)
	provider, err := gooidc.NewProvider(oidcCtx, p.IssuerURL)
	if err != nil {
		return AuthStartResult{}, err
	}
	if err := validateProviderURLWithPolicy(provider.Endpoint().AuthURL, s.netPolicy()); err != nil {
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
	gen := p.Generation
	if gen <= 0 {
		gen = 1
	}
	if err := s.stateStore.PutState(ctx, state, AuthState{
		TenantID:            tenantID,
		ProviderID:          providerID,
		ProviderGeneration:  gen,
		ProviderIncarnation: p.Incarnation,
		IssuerURL:           p.IssuerURL,
		ClientID:            p.ClientID,
		Nonce:               nonce,
		CodeVerifier:        verifier,
		ExpiresAt:           now.Add(s.cfg.StateTTL),
	}); err != nil {
		return AuthStartResult{}, err
	}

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
// verifies the OIDC ID Token and nonce, enforces AllowedGroups, syncs mapped
// group roles, and either issues panGOlin tokens (if linked) or returns an
// unbound LinkTicket for create/bind completion.
//
// The IdP exchange runs first and outside any transaction. The provider trust
// and the link are then re-read inside the link critical section (see
// Config.LinkTx), which syncs roles behind the link fence and issues tokens
// only if the link still exists at that point.
func (s *Service) HandleCallback(ctx context.Context, tenantID, providerID, state, code, clientIP, userAgent string) (CallbackResult, error) {
	if strings.TrimSpace(state) == "" || strings.TrimSpace(code) == "" {
		return CallbackResult{}, ErrStateInvalid
	}
	now := s.now()
	pending, ok, err := s.stateStore.TakeState(ctx, state)
	if err != nil {
		return CallbackResult{}, err
	}
	if !ok || pending.TenantID != tenantID || pending.ProviderID != providerID || !pending.ExpiresAt.After(now) {
		return CallbackResult{}, ErrStateInvalid
	}

	p, err := s.cfg.Store.GetProvider(ctx, tenantID, providerID)
	if err != nil {
		return CallbackResult{}, err
	}
	if err := validateStateAgainstProvider(pending, p); err != nil {
		return CallbackResult{}, err
	}
	gen := p.Generation
	if gen <= 0 {
		gen = 1
	}
	secretPlain, err := s.cfg.Encryptor.Decrypt(ctx, keyring.PurposeOIDCSecret, []byte(p.ClientSecretEnc), providerSecretAAD(p.TenantID, p.ID))
	if err != nil {
		return CallbackResult{}, err
	}

	cli, cleanup, err := s.httpClientFor(ctx, p)
	if err != nil {
		return CallbackResult{}, err
	}
	defer cleanup()

	oidcCtx := gooidc.ClientContext(ctx, cli)
	provider, err := gooidc.NewProvider(oidcCtx, p.IssuerURL)
	if err != nil {
		return CallbackResult{}, err
	}
	if err := validateProviderURLWithPolicy(provider.Endpoint().TokenURL, s.netPolicy()); err != nil {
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
	if err := ValidateSubject(idToken.Subject); err != nil {
		return CallbackResult{}, err
	}

	var rawClaims map[string]json.RawMessage
	if err := idToken.Claims(&rawClaims); err != nil {
		return CallbackResult{}, err
	}
	email := extractStringClaim(rawClaims, "email")
	emailVerified := extractBoolClaim(rawClaims, "email_verified")
	displayName := extractStringClaim(rawClaims, "name")
	groups := extractStringSliceClaim(rawClaims, p.GroupClaim)

	if len(p.AllowedGroups) > 0 && !hasAllowedGroup(groups, p.AllowedGroups) {
		return CallbackResult{}, ErrGroupNotAllowed
	}

	result := CallbackResult{
		ProviderID:    providerID,
		Email:         email,
		EmailVerified: emailVerified,
		DisplayName:   displayName,
		Groups:        groups,
	}
	unbound := false
	err = s.linkSection(ctx, tenantID, func(ctx context.Context) error {
		// The exchange may have taken a while: re-validate the trust it used.
		cur, err := s.cfg.Store.GetProvider(ctx, tenantID, providerID)
		if err != nil {
			return err
		}
		if err := validateStateAgainstProvider(pending, cur); err != nil {
			return err
		}
		if len(cur.AllowedGroups) > 0 && !hasAllowedGroup(groups, cur.AllowedGroups) {
			return ErrGroupNotAllowed
		}
		link, err := s.cfg.Store.GetLink(ctx, tenantID, providerID, gen, idToken.Subject)
		if errors.Is(err, ErrLinkNotFound) {
			unbound = true
			return nil
		}
		if err != nil {
			return err
		}
		if link.IssuerURL != "" && link.IssuerURL != cur.IssuerURL {
			return ErrIssuerChangeDenied
		}
		acc, err := s.cfg.Identity.GetAccount(ctx, tenantID, link.AccountID)
		if err != nil {
			return err
		}
		switch acc.State {
		case modid.StatePending:
			return modid.ErrAccountPending
		case modid.StateSuspended, modid.StateRejected:
			return modid.ErrAccountSuspended
		}
		if err := s.syncGroupRoles(ctx, cur, link, groups); err != nil {
			return err
		}
		tokens, err := s.cfg.Identity.IssueTokensForExternalLogin(ctx, tenantID, link.AccountID, providerID, clientIP, userAgent)
		if err != nil {
			return err
		}
		result.Status, result.Tokens = CallbackAuthenticated, &tokens
		return nil
	})
	if err != nil {
		return CallbackResult{}, err
	}
	if !unbound {
		return result, nil
	}

	// Unbound external subject: issue short-lived LinkTicket for create/bind flow.
	rawTicket, err := randomToken(24)
	if err != nil {
		return CallbackResult{}, err
	}
	ticket := "olt_" + rawTicket
	if err := s.stateStore.PutTicket(ctx, ticket, LinkTicket{
		TenantID:            tenantID,
		ProviderID:          providerID,
		ProviderGeneration:  gen,
		ProviderIncarnation: p.Incarnation,
		IssuerURL:           p.IssuerURL,
		ClientID:            p.ClientID,
		Subject:             idToken.Subject,
		Email:               email,
		EmailVerified:       emailVerified,
		DisplayName:         displayName,
		Groups:              groups,
		ExpiresAt:           now.Add(s.cfg.TicketTTL),
	}); err != nil {
		return CallbackResult{}, err
	}
	result.Status, result.LinkTicket = CallbackUnbound, ticket
	return result, nil
}

// validateStateAgainstProvider binds a pending AuthState to the exact provider
// incarnation, trust generation, issuer and client it was issued for.
func validateStateAgainstProvider(pending AuthState, p ProviderConfig) error {
	if !p.Enabled {
		return ErrProviderDisabled
	}
	gen := p.Generation
	if gen <= 0 {
		gen = 1
	}
	if p.Incarnation == "" || pending.ProviderIncarnation != p.Incarnation || pending.ProviderGeneration != gen || pending.IssuerURL != p.IssuerURL || pending.ClientID != p.ClientID {
		return ErrStateInvalid
	}
	return nil
}

// PeekLinkTicket returns a read-only preview of an unconsumed LinkTicket for
// tenantID without consuming it.
func (s *Service) PeekLinkTicket(ctx context.Context, tenantID, linkTicket string) (LinkTicketInfo, error) {
	if ctx == nil || strings.TrimSpace(tenantID) == "" || strings.TrimSpace(linkTicket) == "" {
		return LinkTicketInfo{}, ErrTicketInvalid
	}
	t, ok, err := s.stateStore.PeekTicket(ctx, linkTicket)
	if err != nil {
		return LinkTicketInfo{}, err
	}
	if !ok || t.TenantID != tenantID || !t.ExpiresAt.After(s.now()) {
		return LinkTicketInfo{}, ErrTicketInvalid
	}
	return LinkTicketInfo{
		TenantID:      t.TenantID,
		ProviderID:    t.ProviderID,
		Email:         t.Email,
		EmailVerified: t.EmailVerified,
		DisplayName:   t.DisplayName,
		Groups:        slices.Clone(t.Groups),
		ExpiresAt:     t.ExpiresAt,
	}, nil
}

func validateTicketAgainstProvider(t LinkTicket, p ProviderConfig) error {
	if !p.Enabled {
		return ErrProviderDisabled
	}
	gen := p.Generation
	if gen <= 0 {
		gen = 1
	}
	if p.Incarnation == "" || t.ProviderIncarnation != p.Incarnation || t.ProviderGeneration != gen {
		return ErrTicketInvalid
	}
	if t.IssuerURL != p.IssuerURL {
		return ErrTicketInvalid
	}
	if t.ClientID != p.ClientID {
		return ErrTicketInvalid
	}
	if len(p.AllowedGroups) > 0 && !hasAllowedGroup(t.Groups, p.AllowedGroups) {
		return ErrGroupNotAllowed
	}
	return nil
}

// CompleteUnboundCreate validates ProviderConfig.RegistrationMode, trust
// generation, and current AllowedGroups before atomically consuming linkTicket,
// creates a new external account, persists the ExternalLink (even when the new
// account enters StatePending), and for active accounts syncs group roles and
// issues panGOlin tokens.
//
// When approval is required, CompleteUnboundCreate returns
// CreateResult{Status: CreatePendingApproval, Account: acc}, nil so wrapping
// callers using a ReadWrite persistence/uow commit Account and ExternalLink
// atomically rather than rolling back on an error return.
func (s *Service) CompleteUnboundCreate(ctx context.Context, tenantID, linkTicket, username, clientIP, userAgent string) (CreateResult, error) {
	if ctx == nil || strings.TrimSpace(tenantID) == "" || strings.TrimSpace(linkTicket) == "" {
		return CreateResult{}, ErrTicketInvalid
	}
	// Pre-validate ticket and provider policy before burning the LinkTicket so
	// disabled-provider, group-policy, or registration-disabled rejections do not
	// destroy a ticket that the caller may still use for CompleteUnboundBind.
	peeked, ok, err := s.stateStore.PeekTicket(ctx, linkTicket)
	if err != nil {
		return CreateResult{}, err
	}
	if !ok || peeked.TenantID != tenantID || !peeked.ExpiresAt.After(s.now()) {
		return CreateResult{}, ErrTicketInvalid
	}
	pPre, err := s.cfg.Store.GetProvider(ctx, peeked.TenantID, peeked.ProviderID)
	if err != nil {
		return CreateResult{}, err
	}
	if err := validateTicketAgainstProvider(peeked, pPre); err != nil {
		return CreateResult{}, err
	}
	if pPre.RegistrationMode == RegistrationDisabled {
		return CreateResult{}, ErrRegistrationDisabled
	}

	t, err := s.consumeTicket(ctx, tenantID, linkTicket)
	if err != nil {
		return CreateResult{}, err
	}
	var result CreateResult
	err = s.linkSection(ctx, t.TenantID, func(ctx context.Context) error {
		p, err := s.cfg.Store.GetProvider(ctx, t.TenantID, t.ProviderID)
		if err != nil {
			return err
		}
		if err := validateTicketAgainstProvider(t, p); err != nil {
			return err
		}
		var initialState modid.AccountState
		switch p.RegistrationMode {
		case RegistrationDisabled:
			return ErrRegistrationDisabled
		case RegistrationAuto:
			initialState = modid.StateActive
		case RegistrationApproval:
			initialState = modid.StatePending
		}
		acc, err := s.cfg.Identity.CreateExternalAccountWithOptions(ctx, modid.ExternalAccountRequest{
			TenantID:     t.TenantID,
			Email:        t.Email,
			Username:     username,
			DisplayName:  t.DisplayName,
			InitialState: initialState,
		})
		if err != nil {
			return err
		}
		gen := p.Generation
		if gen <= 0 {
			gen = 1
		}
		linkID, err := newIncarnation()
		if err != nil {
			return err
		}
		link := ExternalLink{
			LinkID:             linkID,
			TenantID:           t.TenantID,
			ProviderID:         t.ProviderID,
			ProviderGeneration: gen,
			IssuerURL:          p.IssuerURL,
			ExternalSubject:    t.Subject,
			AccountID:          acc.ID,
			Email:              t.Email,
			LinkedAt:           s.now(),
		}
		if err := s.cfg.Store.CreateLink(ctx, link); err != nil {
			return err
		}
		switch acc.State {
		case modid.StatePending:
			result = CreateResult{Status: CreatePendingApproval, Account: acc}
			return nil
		case modid.StateSuspended, modid.StateRejected:
			return modid.ErrAccountSuspended
		}
		if err := s.syncGroupRoles(ctx, p, link, t.Groups); err != nil {
			return err
		}
		tokens, err := s.cfg.Identity.IssueTokensForExternalLogin(ctx, t.TenantID, acc.ID, t.ProviderID, clientIP, userAgent)
		if err != nil {
			return err
		}
		result = CreateResult{Status: CreateAuthenticated, Account: acc, Tokens: &tokens}
		return nil
	})
	if err != nil {
		return CreateResult{}, err
	}
	return result, nil
}

// CompleteUnboundBind consumes linkTicket, binds the external identity to an
// existing active panGOlin accountID owned by the authenticated caller with a
// verified matching email, syncs group roles, and issues tokens.
func (s *Service) CompleteUnboundBind(ctx context.Context, tenantID, linkTicket, accountID, clientIP, userAgent string) (modid.AuthTokens, error) {
	if ctx == nil || strings.TrimSpace(accountID) == "" {
		return modid.AuthTokens{}, ErrInvalid
	}
	if _, _, delegated := secid.DelegatedKey(ctx); delegated || secid.IsImpersonating(ctx) {
		return modid.AuthTokens{}, secid.ErrImpersonationDenied
	}
	b, ok := scope.Current(ctx)
	if !ok || b.Ref.TenantID != tenantID || b.Principal.Kind != secid.PrincipalUser || b.Principal.ID != accountID {
		return modid.AuthTokens{}, scope.ErrDenied
	}
	return s.CompleteUnboundBindForAccount(ctx, BindRequest{
		TenantID:       tenantID,
		LinkTicket:     linkTicket,
		AccountID:      accountID,
		ClientIP:       clientIP,
		UserAgent:      userAgent,
		SkipEmailMatch: false,
	})
}

// CompleteUnboundBindForAccount consumes req.LinkTicket and binds the external
// identity to req.AccountID after the caller has independently proven ownership
// of req.AccountID (for example via local password + MFA verification on an
// unauthenticated account-linking page).
//
// Security requirement: callers MUST strongly authenticate req.AccountID before
// calling this method, especially when SkipEmailMatch is true.
func (s *Service) CompleteUnboundBindForAccount(ctx context.Context, req BindRequest) (modid.AuthTokens, error) {
	if ctx == nil || strings.TrimSpace(req.TenantID) == "" || strings.TrimSpace(req.AccountID) == "" {
		return modid.AuthTokens{}, ErrInvalid
	}
	if _, _, delegated := secid.DelegatedKey(ctx); delegated || secid.IsImpersonating(ctx) {
		return modid.AuthTokens{}, secid.ErrImpersonationDenied
	}
	tenantID := strings.TrimSpace(req.TenantID)
	accountID := strings.TrimSpace(req.AccountID)
	if strings.TrimSpace(req.LinkTicket) == "" {
		return modid.AuthTokens{}, ErrTicketInvalid
	}
	// Pre-validate ticket and current provider trust/group policy before burning
	// the LinkTicket.
	peeked, ok, err := s.stateStore.PeekTicket(ctx, req.LinkTicket)
	if err != nil {
		return modid.AuthTokens{}, err
	}
	if !ok || peeked.TenantID != tenantID || !peeked.ExpiresAt.After(s.now()) {
		return modid.AuthTokens{}, ErrTicketInvalid
	}
	pPre, err := s.cfg.Store.GetProvider(ctx, peeked.TenantID, peeked.ProviderID)
	if err != nil {
		return modid.AuthTokens{}, err
	}
	if err := validateTicketAgainstProvider(peeked, pPre); err != nil {
		return modid.AuthTokens{}, err
	}

	t, err := s.consumeTicket(ctx, tenantID, req.LinkTicket)
	if err != nil {
		return modid.AuthTokens{}, err
	}
	if !req.SkipEmailMatch && (!t.EmailVerified || strings.TrimSpace(t.Email) == "") {
		return modid.AuthTokens{}, fmt.Errorf("%w: verified external email is required to bind account", ErrInvalid)
	}
	var tokens modid.AuthTokens
	err = s.linkSection(ctx, t.TenantID, func(ctx context.Context) error {
		p, err := s.cfg.Store.GetProvider(ctx, t.TenantID, t.ProviderID)
		if err != nil {
			return err
		}
		if err := validateTicketAgainstProvider(t, p); err != nil {
			return err
		}
		acc, err := s.cfg.Identity.GetAccount(ctx, t.TenantID, accountID)
		if err != nil {
			return err
		}
		switch acc.State {
		case modid.StatePending:
			return modid.ErrAccountPending
		case modid.StateSuspended, modid.StateRejected:
			return modid.ErrAccountSuspended
		}
		if !req.SkipEmailMatch && !strings.EqualFold(strings.TrimSpace(acc.Email), strings.TrimSpace(t.Email)) {
			return scope.ErrDenied
		}
		gen := p.Generation
		if gen <= 0 {
			gen = 1
		}
		linkID, err := newIncarnation()
		if err != nil {
			return err
		}
		link := ExternalLink{
			LinkID:             linkID,
			TenantID:           t.TenantID,
			ProviderID:         t.ProviderID,
			ProviderGeneration: gen,
			IssuerURL:          p.IssuerURL,
			ExternalSubject:    t.Subject,
			AccountID:          accountID,
			Email:              t.Email,
			LinkedAt:           s.now(),
		}
		if err := s.cfg.Store.CreateLink(ctx, link); err != nil {
			return err
		}
		if err := s.syncGroupRoles(ctx, p, link, t.Groups); err != nil {
			return err
		}
		tokens, err = s.cfg.Identity.IssueTokensForExternalLogin(ctx, t.TenantID, accountID, t.ProviderID, req.ClientIP, req.UserAgent)
		return err
	})
	if err != nil {
		return modid.AuthTokens{}, err
	}
	return tokens, nil
}

func (s *Service) consumeTicket(ctx context.Context, tenantID, ticket string) (LinkTicket, error) {
	if strings.TrimSpace(ticket) == "" {
		return LinkTicket{}, ErrTicketInvalid
	}
	now := s.now()
	t, ok, err := s.stateStore.TakeTicket(ctx, ticket)
	if err != nil {
		return LinkTicket{}, err
	}
	if !ok || t.TenantID != tenantID || !t.ExpiresAt.After(now) {
		return LinkTicket{}, ErrTicketInvalid
	}
	// A ticket read back from an external StateStore is untrusted input: its
	// subject must still be an exact, well-formed identifier.
	if err := ValidateSubject(t.Subject); err != nil {
		return LinkTicket{}, errors.Join(ErrTicketInvalid, err)
	}
	return t, nil
}

// MaxSubjectLength bounds an external subject; OpenID Connect Core 1.0 §2
// limits sub to 255 ASCII characters.
const MaxSubjectLength = 255

// ValidateSubject rejects an external IdP subject that is empty, longer than
// MaxSubjectLength bytes, padded with leading or trailing whitespace, or that
// contains control characters (including NUL, tab, CR and LF) or invalid UTF-8.
// A subject is an exact, case-sensitive identifier: panGOlin never trims or
// rewrites it, so storage keys, login lookups and role-origin hashes always
// agree. Interior spaces and printable UTF-8 are accepted for IdPs that use them.
func ValidateSubject(subject string) error {
	if subject == "" || len(subject) > MaxSubjectLength {
		return fmt.Errorf("%w: external subject must be 1..%d bytes", ErrInvalid, MaxSubjectLength)
	}
	if !utf8.ValidString(subject) {
		return fmt.Errorf("%w: external subject is not valid UTF-8", ErrInvalid)
	}
	if strings.TrimSpace(subject) != subject {
		return fmt.Errorf("%w: external subject has leading or trailing whitespace", ErrInvalid)
	}
	for _, r := range subject {
		if unicode.IsControl(r) {
			return fmt.Errorf("%w: external subject contains a control character", ErrInvalid)
		}
	}
	return nil
}

// LinkRoleOrigin identifies exactly one external identity contribution. Hashes
// keep the origin bounded, ASCII and distinct even under SQL text collations.
// Upgrade reconciliation must use this same public function for historical links.
func LinkRoleOrigin(providerID string, generation int64, subject string) string {
	if generation <= 0 {
		generation = 1
	}
	providerHash := sha256.Sum256([]byte(providerID))
	subjectHash := sha256.Sum256([]byte(subject))
	return fmt.Sprintf("oidc:g%d:sha256:%x:s:%x", generation, providerHash[:16], subjectHash[:16])
}

// syncGroupRoles replaces the link's origin roles (when RoleStore is wired) and
// always passes the exact-identity link fence before tokens are issued. If the
// link was unbound or replaced concurrently, any roles just granted are
// withdrawn again, the active UOW (if any) is marked rollback-only and
// ErrLinkNotFound is returned, so no token is issued.
func (s *Service) syncGroupRoles(ctx context.Context, p ProviderConfig, link ExternalLink, groups []string) error {
	if s.cfg.RoleStore == nil {
		if verifyErr := s.cfg.Store.VerifyLink(ctx, link); verifyErr != nil {
			return uow.Fail(ctx, verifyErr)
		}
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
	desiredList := make([]string, 0, len(desired))
	for roleID := range desired {
		desiredList = append(desiredList, roleID)
	}
	slices.Sort(desiredList)
	origin := link.RoleOrigin()
	if err := s.cfg.RoleStore.SyncOriginRoles(ctx, tenantScope, principal, origin, desiredList); err != nil {
		return err
	}
	err := s.cfg.Store.UpdateLinkSyncedRoles(ctx, link, desiredList)
	if err == nil {
		return nil
	}
	if errors.Is(err, ErrLinkNotFound) {
		err = errors.Join(err, s.cfg.RoleStore.SyncOriginRoles(ctx, tenantScope, principal, origin, nil))
	}
	return uow.Fail(ctx, err)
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
