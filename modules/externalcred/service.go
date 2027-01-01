package externalcred

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/platform/audit"
	"github.com/pangolin-framework/pangolin/platform/lock"
	"github.com/pangolin-framework/pangolin/security/keyring"
	"github.com/pangolin-framework/pangolin/security/scope"
)

const (
	DefaultRefreshLeadTime = 60 * time.Second
	DefaultLockTTL         = 15 * time.Second
	DefaultStateTTL        = 10 * time.Minute
)

// Config configures a Service managing external connections and encrypted tokens.
type Config struct {
	Store             Store
	Encryptor         keyring.EnvelopeEncryptor
	Locker            lock.Locker
	Audit             *audit.Recorder
	Clock             clock.Clock
	TokenExchanger    TokenExchanger
	HTTPClientFactory func(allowPrivate bool, caPEM string) (*http.Client, error)
	RefreshLeadTime   time.Duration
	LockTTL           time.Duration
	StateSigningKey   [32]byte
	StateTTL          time.Duration
	// StateStore must be shared together with StateSigningKey across replicas.
	// The default stores up to 4096 pending authorizations per Service.
	StateStore OAuthStateStore
}

// ConnectionInput describes connection creation/update parameters carrying
// optional plaintext secrets that are envelope-encrypted before persistence.
type ConnectionInput struct {
	TenantID        string
	ConnectionID    string
	Name            string
	AuthType        AuthType
	AuthorizeURL    string
	TokenURL        string
	APIBaseURL      string
	ClientID        string
	ClientSecret    keyring.SecretBytes
	RedirectURL     string
	DefaultScopes   string
	AllowPrivateNet bool
	CAPEM           string
	Enabled         bool
}

// OAuthStartResult contains the browser redirect URL and signed state token.
type OAuthStartResult struct {
	AuthorizeURL string
	State        string
	ExpiresAt    time.Time
}

// BindTokenInput manually stores an encrypted token (e.g. PAT or test token).
type BindTokenInput struct {
	TenantID          string
	ConnectionID      string
	Principal         scope.PrincipalRef
	ExternalAccountID string
	AccessToken       keyring.SecretBytes
	RefreshToken      keyring.SecretBytes
	TokenType         string
	Scopes            string
	ExpiresAt         *time.Time
}

type refreshFlight struct {
	done chan struct{}
	tok  AccessToken
	err  error
}

// Service coordinates external connection CRUD, S256 PKCE OAuth2 without
// id_token, encrypted storage, singleflight + distributed-lock refresh, and
// account deletion revocation hooks.
type Service struct {
	cfg      Config
	clk      clock.Clock
	locker   lock.Locker
	stateKey [32]byte

	mu      sync.Mutex
	flights map[string]*refreshFlight
	onShare func() // deterministic test hook
}

// NewService validates cfg and creates a Service.
func NewService(cfg Config) (*Service, error) {
	if cfg.Store == nil || cfg.Encryptor == nil {
		return nil, fmt.Errorf("%w: Store and Encryptor are required", ErrInvalid)
	}
	clk := clock.Effective(cfg.Clock)
	locker := cfg.Locker
	if locker == nil {
		locker = lock.NewMemory(lock.WithClock(clk))
	}
	if cfg.RefreshLeadTime <= 0 {
		cfg.RefreshLeadTime = DefaultRefreshLeadTime
	}
	if cfg.LockTTL <= 0 {
		cfg.LockTTL = DefaultLockTTL
	}
	if cfg.StateTTL <= 0 {
		cfg.StateTTL = DefaultStateTTL
	}
	if cfg.StateStore == nil {
		cfg.StateStore = &memoryOAuthStates{clk: clk, pending: make(map[string]pendingAuthorization)}
	}
	if cfg.HTTPClientFactory == nil {
		cfg.HTTPClientFactory = defaultHTTPClient
	}
	key := cfg.StateSigningKey
	if key == ([32]byte{}) {
		if _, err := rand.Read(key[:]); err != nil {
			return nil, err
		}
	}
	return &Service{
		cfg:      cfg,
		clk:      clk,
		locker:   locker,
		stateKey: key,
		flights:  make(map[string]*refreshFlight),
	}, nil
}

func (s *Service) emitAudit(ctx context.Context, action, resource, result string) {
	if s.cfg.Audit == nil {
		return
	}
	if uow.Check(ctx, true) != nil {
		return
	}
	_ = s.cfg.Audit.Record(ctx, audit.Record{
		Action:   action,
		Resource: resource,
		Result:   result,
		Trace:    "externalcred",
	})
}

func (s *Service) encryptSecret(ctx context.Context, aad []byte, secret keyring.SecretBytes) (string, error) {
	if secret.IsEmpty() {
		return "", nil
	}
	raw := secret.Bytes()
	defer clear(raw)
	ct, err := s.cfg.Encryptor.Encrypt(ctx, keyring.PurposeExternalCred, raw, aad)
	if err != nil {
		return "", err
	}
	return string(ct), nil
}

func (s *Service) decryptSecret(ctx context.Context, aad []byte, encoded string) (keyring.SecretBytes, error) {
	if encoded == "" {
		return keyring.SecretBytes{}, nil
	}
	pt, err := s.cfg.Encryptor.Decrypt(ctx, keyring.PurposeExternalCred, []byte(encoded), aad)
	if err != nil {
		return keyring.SecretBytes{}, err
	}
	sec := keyring.NewSecretBytes(pt)
	clear(pt)
	return sec, nil
}

// CreateConnection encrypts any ClientSecret and persists a new Connection.
func (s *Service) CreateConnection(ctx context.Context, in ConnectionInput) (Connection, error) {
	if ctx == nil {
		return Connection{}, ErrInvalid
	}
	conn := Connection{
		TenantID:        in.TenantID,
		ConnectionID:    in.ConnectionID,
		Name:            strings.TrimSpace(in.Name),
		AuthType:        in.AuthType,
		AuthorizeURL:    strings.TrimSpace(in.AuthorizeURL),
		TokenURL:        strings.TrimSpace(in.TokenURL),
		APIBaseURL:      strings.TrimSpace(in.APIBaseURL),
		ClientID:        strings.TrimSpace(in.ClientID),
		RedirectURL:     strings.TrimSpace(in.RedirectURL),
		DefaultScopes:   strings.TrimSpace(in.DefaultScopes),
		AllowPrivateNet: in.AllowPrivateNet,
		CAPEM:           in.CAPEM,
		Enabled:         in.Enabled,
	}
	if err := ValidateConnection(conn); err != nil {
		return Connection{}, err
	}
	enc, err := s.encryptSecret(ctx, ConnectionAAD(conn.TenantID, conn.ConnectionID), in.ClientSecret)
	if err != nil {
		return Connection{}, err
	}
	conn.ClientSecretEnc = enc
	created, err := s.cfg.Store.CreateConnection(ctx, conn)
	if err != nil {
		return Connection{}, err
	}
	s.emitAudit(ctx, "externalcred.connection.create", conn.ConnectionID, "ok")
	return created, nil
}

// UpdateConnection updates a Connection using optimistic concurrency control.
// When in.ClientSecret is empty, the existing encrypted secret is preserved.
func (s *Service) UpdateConnection(ctx context.Context, in ConnectionInput, expectedVersion int64) (Connection, error) {
	if ctx == nil || expectedVersion <= 0 {
		return Connection{}, ErrInvalid
	}
	cur, err := s.cfg.Store.GetConnection(ctx, in.TenantID, in.ConnectionID)
	if err != nil {
		return Connection{}, err
	}
	conn := Connection{
		TenantID:        in.TenantID,
		ConnectionID:    in.ConnectionID,
		Name:            strings.TrimSpace(in.Name),
		AuthType:        in.AuthType,
		AuthorizeURL:    strings.TrimSpace(in.AuthorizeURL),
		TokenURL:        strings.TrimSpace(in.TokenURL),
		APIBaseURL:      strings.TrimSpace(in.APIBaseURL),
		ClientID:        strings.TrimSpace(in.ClientID),
		ClientSecretEnc: cur.ClientSecretEnc,
		RedirectURL:     strings.TrimSpace(in.RedirectURL),
		DefaultScopes:   strings.TrimSpace(in.DefaultScopes),
		AllowPrivateNet: in.AllowPrivateNet,
		CAPEM:           in.CAPEM,
		Enabled:         in.Enabled,
	}
	if !in.ClientSecret.IsEmpty() {
		enc, eerr := s.encryptSecret(ctx, ConnectionAAD(conn.TenantID, conn.ConnectionID), in.ClientSecret)
		if eerr != nil {
			return Connection{}, eerr
		}
		conn.ClientSecretEnc = enc
	}
	updated, err := s.cfg.Store.UpdateConnection(ctx, conn, expectedVersion)
	if err != nil {
		return Connection{}, err
	}
	s.emitAudit(ctx, "externalcred.connection.update", conn.ConnectionID, "ok")
	return updated, nil
}

func (s *Service) GetConnection(ctx context.Context, tenantID, connectionID string) (Connection, error) {
	return s.cfg.Store.GetConnection(ctx, tenantID, connectionID)
}

func (s *Service) ListConnections(ctx context.Context, tenantID string) ([]Connection, error) {
	return s.cfg.Store.ListConnections(ctx, tenantID)
}

func (s *Service) DeleteConnection(ctx context.Context, tenantID, connectionID string) error {
	if err := s.cfg.Store.DeleteConnection(ctx, tenantID, connectionID); err != nil {
		return err
	}
	s.emitAudit(ctx, "externalcred.connection.delete", connectionID, "ok")
	return nil
}

// StartOAuth2 initiates an S256 PKCE OAuth2 authorization flow without
// requiring id_token (supporting GitHub OAuth Apps, Gitea, GitLab, etc.).
func (s *Service) StartOAuth2(ctx context.Context, tenantID, connectionID string, principal scope.PrincipalRef, scopes string) (OAuthStartResult, error) {
	if ctx == nil || !validID(tenantID) || !validID(connectionID) || !validPrincipal(principal) {
		return OAuthStartResult{}, ErrInvalid
	}
	flow, ok := s.cfg.Store.(OAuthFlowStore)
	if !ok {
		return OAuthStartResult{}, fmt.Errorf("%w: PKCE requires OAuthFlowStore", ErrInvalid)
	}
	rev, err := flow.OAuthRevision(ctx, tenantID, connectionID, principal)
	if err != nil {
		return OAuthStartResult{}, err
	}
	conn, err := s.cfg.Store.GetConnection(ctx, tenantID, connectionID)
	if err != nil {
		return OAuthStartResult{}, err
	}
	if !conn.Enabled {
		return OAuthStartResult{}, ErrDisabled
	}
	if conn.AuthType != AuthTypeOAuth2PKCE {
		return OAuthStartResult{}, fmt.Errorf("%w: connection is not oauth2_pkce", ErrInvalid)
	}
	if rev.ConnectionVersion != conn.Version {
		return OAuthStartResult{}, ErrOAuthState
	}
	verifier, challenge, err := generatePKCEVerifier()
	if err != nil {
		return OAuthStartResult{}, err
	}
	var nonceRaw [16]byte
	if _, err := rand.Read(nonceRaw[:]); err != nil {
		return OAuthStartResult{}, err
	}
	exp := s.clk.Now().UTC().Add(s.cfg.StateTTL)
	nonce := base64.RawURLEncoding.EncodeToString(nonceRaw[:])
	state, err := signOAuthState(s.stateKey, OAuthStatePayload{
		Revision:     rev,
		TenantID:     tenantID,
		ConnectionID: connectionID,
		Principal:    principal,
		Nonce:        nonce,
		ExpiresUnix:  exp.Unix(),
	})
	if err != nil {
		return OAuthStartResult{}, err
	}
	if strings.TrimSpace(scopes) == "" {
		scopes = conn.DefaultScopes
	}
	authURL, err := buildAuthorizeURL(conn, state, challenge, scopes)
	if err != nil {
		return OAuthStartResult{}, err
	}
	if err := s.cfg.StateStore.Put(ctx, nonce, verifier, exp); err != nil {
		return OAuthStartResult{}, errors.Join(ErrOAuthState, err)
	}
	return OAuthStartResult{AuthorizeURL: authURL, State: state, ExpiresAt: exp}, nil
}

// CompleteOAuth2 verifies the signed PKCE state, exchanges code for tokens
// outside DB transactions, encrypts them with principal-bound AAD, and stores them.
func (s *Service) CompleteOAuth2(ctx context.Context, state, code string) (PrincipalToken, error) {
	if ctx == nil || strings.TrimSpace(code) == "" {
		return PrincipalToken{}, ErrInvalid
	}
	if !errors.Is(uow.Check(ctx, false), uow.ErrRequired) {
		return PrincipalToken{}, fmt.Errorf("%w: refusing OAuth2 token exchange inside a unit of work", ErrRefreshFail)
	}
	payload, err := VerifyOAuthState(s.stateKey, s.clk, state)
	if err != nil {
		return PrincipalToken{}, err
	}
	conn, err := s.cfg.Store.GetConnection(ctx, payload.TenantID, payload.ConnectionID)
	if err != nil {
		return PrincipalToken{}, err
	}
	if !conn.Enabled {
		return PrincipalToken{}, ErrDisabled
	}
	flow, ok := s.cfg.Store.(OAuthFlowStore)
	if !ok || conn.AuthType != AuthTypeOAuth2PKCE || conn.Version != payload.Revision.ConnectionVersion {
		return PrincipalToken{}, ErrOAuthState
	}
	current, err := flow.OAuthRevision(ctx, conn.TenantID, conn.ConnectionID, payload.Principal)
	if err != nil {
		return PrincipalToken{}, err
	}
	if current != payload.Revision {
		return PrincipalToken{}, ErrOAuthState
	}
	clientSecret, err := s.decryptSecret(ctx, ConnectionAAD(conn.TenantID, conn.ConnectionID), conn.ClientSecretEnc)
	if err != nil {
		return PrincipalToken{}, err
	}
	defer clientSecret.Zero()

	verifier, err := s.cfg.StateStore.Take(ctx, payload.Nonce)
	if err != nil || verifier == "" {
		return PrincipalToken{}, errors.Join(ErrOAuthState, err)
	}
	form := url.Values{}
	form.Set("grant_type", "authorization_code")
	form.Set("code", code)
	form.Set("client_id", conn.ClientID)
	form.Set("code_verifier", verifier)
	if !clientSecret.IsEmpty() {
		rawSecret := clientSecret.Bytes()
		form.Set("client_secret", string(rawSecret))
		clear(rawSecret)
	}
	if conn.RedirectURL != "" {
		form.Set("redirect_uri", conn.RedirectURL)
	}
	client, err := s.cfg.HTTPClientFactory(conn.AllowPrivateNet, conn.CAPEM)
	if err != nil {
		return PrincipalToken{}, err
	}
	ex, err := postTokenForm(ctx, client, conn.TokenURL, form, s.clk.Now().UTC())
	if err != nil {
		return PrincipalToken{}, err
	}
	defer ex.AccessToken.Zero()
	defer ex.RefreshToken.Zero()

	return s.bindToken(ctx, BindTokenInput{
		TenantID:          payload.TenantID,
		ConnectionID:      payload.ConnectionID,
		Principal:         payload.Principal,
		ExternalAccountID: ex.ExternalAccountID,
		AccessToken:       ex.AccessToken,
		RefreshToken:      ex.RefreshToken,
		TokenType:         ex.TokenType,
		Scopes:            ex.Scopes,
		ExpiresAt:         ex.ExpiresAt,
	}, func(ctx context.Context, tok PrincipalToken) (PrincipalToken, error) {
		return flow.BindOAuthToken(ctx, tok, payload.Revision)
	})
}

// BindToken encrypts and upserts a principal-bound token for connectionID.
func (s *Service) BindToken(ctx context.Context, in BindTokenInput) (PrincipalToken, error) {
	return s.bindToken(ctx, in, s.cfg.Store.UpsertPrincipalToken)
}

func (s *Service) bindToken(ctx context.Context, in BindTokenInput, store func(context.Context, PrincipalToken) (PrincipalToken, error)) (PrincipalToken, error) {
	if ctx == nil || in.AccessToken.IsEmpty() {
		return PrincipalToken{}, ErrInvalid
	}
	aad := TokenAAD(in.TenantID, in.ConnectionID, in.Principal)
	accessEnc, err := s.encryptSecret(ctx, aad, in.AccessToken)
	if err != nil {
		return PrincipalToken{}, err
	}
	refreshEnc, err := s.encryptSecret(ctx, aad, in.RefreshToken)
	if err != nil {
		return PrincipalToken{}, err
	}
	tokType := in.TokenType
	if tokType == "" {
		tokType = "Bearer"
	}
	stored, err := store(ctx, PrincipalToken{
		TenantID:          in.TenantID,
		ConnectionID:      in.ConnectionID,
		Principal:         in.Principal,
		ExternalAccountID: in.ExternalAccountID,
		AccessTokenEnc:    accessEnc,
		RefreshTokenEnc:   refreshEnc,
		TokenType:         tokType,
		Scopes:            in.Scopes,
		ExpiresAt:         in.ExpiresAt,
		State:             TokenStateActive,
	})
	if err != nil {
		return PrincipalToken{}, err
	}
	s.emitAudit(ctx, "externalcred.token.bind", in.ConnectionID, "ok")
	return stored, nil
}

func (s *Service) needsRefresh(tok PrincipalToken) bool {
	if tok.ExpiresAt == nil {
		return false
	}
	return !s.clk.Now().UTC().Add(s.cfg.RefreshLeadTime).Before(tok.ExpiresAt.UTC())
}

// AcquireAccessToken returns a valid decrypted AccessToken for (tenantID,
// connectionID, principal), refreshing OAuth2 tokens safely across concurrent
// goroutines and replicas via singleflight + platform/lock + double-check CAS.
func (s *Service) AcquireAccessToken(ctx context.Context, tenantID, connectionID string, principal scope.PrincipalRef) (AccessToken, error) {
	if ctx == nil || !validID(tenantID) || !validID(connectionID) || !validPrincipal(principal) {
		return AccessToken{}, ErrInvalid
	}
	conn, err := s.cfg.Store.GetConnection(ctx, tenantID, connectionID)
	if err != nil {
		return AccessToken{}, err
	}
	if !conn.Enabled {
		return AccessToken{}, ErrDisabled
	}

	if conn.AuthType == AuthTypeMachineToken {
		secret, derr := s.decryptSecret(ctx, ConnectionAAD(tenantID, connectionID), conn.ClientSecretEnc)
		if derr != nil {
			return AccessToken{}, derr
		}
		if s.cfg.TokenExchanger != nil {
			defer secret.Zero()
			if !errors.Is(uow.Check(ctx, false), uow.ErrRequired) {
				return AccessToken{}, fmt.Errorf("%w: refusing machine token exchange inside a unit of work", ErrRefreshFail)
			}
			ex, eerr := s.cfg.TokenExchanger.Exchange(ctx, conn, secret, principal)
			if eerr != nil {
				return AccessToken{}, errors.Join(ErrRefreshFail, eerr)
			}
			ex.RefreshToken.Zero()
			return AccessToken{
				Token:             ex.AccessToken,
				TokenType:         defaultTokenType(ex.TokenType),
				Scopes:            ex.Scopes,
				ExpiresAt:         ex.ExpiresAt,
				ExternalAccountID: ex.ExternalAccountID,
			}, nil
		}
		if secret.IsEmpty() {
			return AccessToken{}, ErrNotFound
		}
		return AccessToken{Token: secret, TokenType: "Bearer"}, nil
	}

	tok, err := s.cfg.Store.GetPrincipalToken(ctx, tenantID, connectionID, principal)
	if err != nil {
		return AccessToken{}, err
	}
	if tok.State != TokenStateActive {
		return AccessToken{}, ErrTokenRevoked
	}
	if !s.needsRefresh(tok) {
		return s.decryptAccessToken(ctx, tok)
	}
	return s.refreshSingleflight(ctx, conn, principal)
}

func defaultTokenType(tt string) string {
	if strings.TrimSpace(tt) == "" {
		return "Bearer"
	}
	return tt
}

func (s *Service) decryptAccessToken(ctx context.Context, tok PrincipalToken) (AccessToken, error) {
	sec, err := s.decryptSecret(ctx, TokenAAD(tok.TenantID, tok.ConnectionID, tok.Principal), tok.AccessTokenEnc)
	if err != nil {
		return AccessToken{}, err
	}
	var exp *time.Time
	if tok.ExpiresAt != nil {
		cp := tok.ExpiresAt.UTC()
		exp = &cp
	}
	return AccessToken{
		Token:             sec,
		TokenType:         defaultTokenType(tok.TokenType),
		Scopes:            tok.Scopes,
		ExpiresAt:         exp,
		ExternalAccountID: tok.ExternalAccountID,
	}, nil
}

func (s *Service) refreshSingleflight(ctx context.Context, conn Connection, principal scope.PrincipalRef) (AccessToken, error) {
	if err := ctx.Err(); err != nil {
		return AccessToken{}, err
	}
	if !errors.Is(uow.Check(ctx, false), uow.ErrRequired) {
		return AccessToken{}, fmt.Errorf("%w: refusing OAuth2 refresh inside a unit of work", ErrRefreshFail)
	}
	key := conn.TenantID + "\x00" + conn.ConnectionID + "\x00" + principal.Kind + "\x00" + principal.ID
	s.mu.Lock()
	if existing, ok := s.flights[key]; ok {
		hook := s.onShare
		s.mu.Unlock()
		if hook != nil {
			hook()
		}
		select {
		case <-ctx.Done():
			return AccessToken{}, ctx.Err()
		case <-existing.done:
			if existing.err != nil {
				return AccessToken{}, existing.err
			}
			out := existing.tok
			out.Token = keyring.NewSecretBytes(existing.tok.Token.Bytes())
			return out, nil
		}
	}
	flight := &refreshFlight{done: make(chan struct{})}
	s.flights[key] = flight
	s.mu.Unlock()

	go func() {
		fctx := context.WithoutCancel(ctx)
		defer func() {
			if r := recover(); r != nil {
				flight.err = fmt.Errorf("%w: panic: %v", ErrRefreshFail, r)
			}
			s.mu.Lock()
			delete(s.flights, key)
			s.mu.Unlock()
			close(flight.done)
		}()
		flight.tok, flight.err = s.refreshWithDistributedLock(fctx, conn, principal)
	}()

	select {
	case <-ctx.Done():
		return AccessToken{}, ctx.Err()
	case <-flight.done:
		if flight.err != nil {
			return AccessToken{}, flight.err
		}
		out := flight.tok
		out.Token = keyring.NewSecretBytes(flight.tok.Token.Bytes())
		return out, nil
	}
}

func (s *Service) refreshWithDistributedLock(ctx context.Context, conn Connection, principal scope.PrincipalRef) (AccessToken, error) {
	lockKey := "extcred:refresh:" + conn.TenantID + ":" + conn.ConnectionID + ":" + principal.Kind + ":" + principal.ID
	lease, err := lock.AcquireWait(ctx, s.locker, lockKey, s.cfg.LockTTL, lock.WithWaitClock(s.clk))
	if err != nil {
		return AccessToken{}, errors.Join(ErrRefreshFail, err)
	}
	defer func() { _ = lease.Release(context.WithoutCancel(ctx)) }()

	// Double-check DB version and expiry after acquiring distributed lock.
	latest, err := s.cfg.Store.GetPrincipalToken(ctx, conn.TenantID, conn.ConnectionID, principal)
	if err != nil {
		return AccessToken{}, err
	}
	if latest.State != TokenStateActive {
		return AccessToken{}, ErrTokenRevoked
	}
	if !s.needsRefresh(latest) {
		return s.decryptAccessToken(ctx, latest)
	}
	if latest.RefreshTokenEnc == "" {
		return AccessToken{}, fmt.Errorf("%w: missing refresh token", ErrRefreshFail)
	}
	aad := TokenAAD(conn.TenantID, conn.ConnectionID, principal)
	refreshSec, err := s.decryptSecret(ctx, aad, latest.RefreshTokenEnc)
	if err != nil {
		return AccessToken{}, err
	}
	defer refreshSec.Zero()
	clientSecret, err := s.decryptSecret(ctx, ConnectionAAD(conn.TenantID, conn.ConnectionID), conn.ClientSecretEnc)
	if err != nil {
		return AccessToken{}, err
	}
	defer clientSecret.Zero()

	form := url.Values{}
	form.Set("grant_type", "refresh_token")
	rawRef := refreshSec.Bytes()
	form.Set("refresh_token", string(rawRef))
	clear(rawRef)
	form.Set("client_id", conn.ClientID)
	if !clientSecret.IsEmpty() {
		rawCS := clientSecret.Bytes()
		form.Set("client_secret", string(rawCS))
		clear(rawCS)
	}

	client, err := s.cfg.HTTPClientFactory(conn.AllowPrivateNet, conn.CAPEM)
	if err != nil {
		return AccessToken{}, err
	}
	ex, err := postTokenForm(ctx, client, conn.TokenURL, form, s.clk.Now().UTC())
	if err != nil {
		return AccessToken{}, err
	}
	defer ex.RefreshToken.Zero()

	newAccessEnc, err := s.encryptSecret(ctx, aad, ex.AccessToken)
	if err != nil {
		ex.AccessToken.Zero()
		return AccessToken{}, err
	}
	newRefreshEnc := latest.RefreshTokenEnc
	if !ex.RefreshToken.IsEmpty() {
		enc, eerr := s.encryptSecret(ctx, aad, ex.RefreshToken)
		if eerr != nil {
			ex.AccessToken.Zero()
			return AccessToken{}, eerr
		}
		newRefreshEnc = enc
	}
	latest.AccessTokenEnc = newAccessEnc
	latest.RefreshTokenEnc = newRefreshEnc
	latest.TokenType = defaultTokenType(ex.TokenType)
	if ex.Scopes != "" {
		latest.Scopes = ex.Scopes
	}
	latest.ExpiresAt = ex.ExpiresAt
	latest.State = TokenStateActive

	if _, err := s.cfg.Store.UpdatePrincipalTokenCAS(ctx, latest, latest.Version); err != nil {
		ex.AccessToken.Zero()
		// Another writer beat CAS; reload and return if fresh.
		if errors.Is(err, ErrConflict) {
			if reread, rerr := s.cfg.Store.GetPrincipalToken(ctx, conn.TenantID, conn.ConnectionID, principal); rerr == nil && reread.State == TokenStateActive && !s.needsRefresh(reread) {
				return s.decryptAccessToken(ctx, reread)
			}
		}
		return AccessToken{}, err
	}
	return AccessToken{
		Token:             ex.AccessToken,
		TokenType:         latest.TokenType,
		Scopes:            latest.Scopes,
		ExpiresAt:         latest.ExpiresAt,
		ExternalAccountID: latest.ExternalAccountID,
	}, nil
}

// RevokeToken revokes one principal token on connectionID.
func (s *Service) RevokeToken(ctx context.Context, tenantID, connectionID string, principal scope.PrincipalRef) error {
	if err := s.cfg.Store.RevokePrincipalToken(ctx, tenantID, connectionID, principal); err != nil {
		return err
	}
	s.emitAudit(ctx, "externalcred.token.revoke", connectionID, "ok")
	return nil
}

// RevokePrincipalTokens revokes every external credential bound to principal in tenantID.
func (s *Service) RevokePrincipalTokens(ctx context.Context, tenantID string, principal scope.PrincipalRef) error {
	if err := s.cfg.Store.RevokeAllPrincipalTokens(ctx, tenantID, principal); err != nil {
		return err
	}
	s.emitAudit(ctx, "externalcred.token.revoke_all", principal.Kind+":"+principal.ID, "ok")
	return nil
}

// RevokeAccountTokensHook returns a callback compatible with
// modules/identity.Config.OnAccountDeleted without importing modules/identity.
func (s *Service) RevokeAccountTokensHook() func(ctx context.Context, tenantID, accountID string) error {
	return func(ctx context.Context, tenantID, accountID string) error {
		return s.RevokePrincipalTokens(ctx, tenantID, scope.PrincipalRef{Kind: "user", ID: accountID})
	}
}
