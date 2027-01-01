package identity

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/pangolin-framework/pangolin/application/paging"
	kcache "github.com/pangolin-framework/pangolin/kernel/cache"
	"github.com/pangolin-framework/pangolin/kernel/clock"
	names "github.com/pangolin-framework/pangolin/modules/identity/internal/username"
	"github.com/pangolin-framework/pangolin/modules/internal/authcache"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/security/authn"
	secid "github.com/pangolin-framework/pangolin/security/identity"
	"github.com/pangolin-framework/pangolin/security/keyring"
	"github.com/pangolin-framework/pangolin/security/policy"
	"github.com/pangolin-framework/pangolin/security/scope"
)

// Config configures the identity Service.
type Config struct {
	Store      Store
	KeyRing    keyring.KeyRing
	Encryptor  keyring.EnvelopeEncryptor
	Issuer     string
	Audience   string
	Uniqueness UniquenessMode
	// CaseSensitiveUsername must match the Store. It never changes email lookup.
	CaseSensitiveUsername bool
	AllowOptionalEmail    bool
	RequireApproval       bool
	// RequireTOTP optionally enforces TOTP for a tenant (returns true when MFA is mandatory).
	RequireTOTP func(ctx context.Context, tenantID string) bool
	AccessTTL   time.Duration
	RefreshTTL  time.Duration
	SessionTTL  time.Duration
	// IdleTimeout, when positive, enforces a sliding idle expiry with an
	// exclusive deadline: sessions are rejected at now >= LastSeenAt + IdleTimeout
	// (consistent with absolute ExpiresAt rejection at now >= ExpiresAt).
	IdleTimeout time.Duration
	// SessionTouchInterval throttles best-effort Store.TouchSession updates
	// (default 30s) performed only after all built-in verification checks pass.
	SessionTouchInterval time.Duration
	ImpersonationTTL     time.Duration
	// TTLResolver optionally resolves dynamic token/session TTLs per tenant at
	// issuance and verification time. Precedence (lowest to highest):
	// Config static defaults < Config.Settings (runtime platform/settings) <
	// non-zero TTLResolver fields.
	TTLResolver func(ctx context.Context, tenantID string) TTLPolicy
	// Settings optionally resolves runtime tenant/global identity policies via
	// platform/settings (register identity.SettingDefinitions). Unregistered
	// keys (settings.ErrInvalid) fall back to Config fields; store outages or
	// corrupt values fail closed on issuance, verification, registration, and
	// impersonation paths (only post-verification maybeTouchSession falls back
	// with a warning log). *settings.Service satisfies this interface directly.
	Settings TenantSettingsResolver
	// Permissions optionally overrides the default permission codes checked by
	// admin methods. Zero-value fields fall back to package defaults.
	Permissions    *PermissionCodes
	PasswordParams PasswordParams
	Clock          clock.Clock
	// Cache optionally injects a shared kernel/cache.Store for redacted
	// Account/Session authentication snapshots (default Nop).
	Cache kcache.Store
	// CacheTTL sets the TTL for cached identity snapshots (default 30s).
	CacheTTL time.Duration
	// CacheEpochTTL optionally overrides the TTL for identity version-stamp
	// epoch keys (0 defaults to max(CacheTTL*4, 5m); negative returns ErrInvalid).
	CacheEpochTTL time.Duration
	// NegativeCacheTTL optionally overrides the negative cache TTL for
	// ErrNotFound lookups (0 defaults to min(CacheTTL, 5s); negative returns ErrInvalid).
	NegativeCacheTTL   time.Duration
	ImpersonationAudit func(ctx context.Context, actor, target scope.PrincipalRef, tenantID, reason string) error
	// OnSessionRevoked is an optional hook (for example to disconnect live realtime sessions).
	OnSessionRevoked func(ctx context.Context, tenantID, accountID, sessionID string)
	// OnAccountDeleted is an optional hook invoked before deleting an account so
	// callers can clean up cross-module references (e.g. OIDC links, role
	// assignments, or device keys) inside the same UOW transaction.
	OnAccountDeleted func(ctx context.Context, tenantID, accountID string) error
}

// RegisterRequest creates a new account.
type RegisterRequest struct {
	TenantID     string       `json:"tenant_id"`
	Email        string       `json:"email,omitempty"`
	Username     string       `json:"username,omitempty"`
	DisplayName  string       `json:"display_name,omitempty"`
	Password     string       `json:"password"`
	InitialState AccountState `json:"initial_state,omitempty"`
	ClientIP     string       `json:"-"`
}

// LoginRequest authenticates a user by email or username + password (+ optional TOTP/recovery code).
type LoginRequest struct {
	TenantID     string `json:"tenant_id"`
	Identifier   string `json:"identifier"`
	Password     string `json:"password"`
	TOTPCode     string `json:"totp_code,omitempty"`
	RecoveryCode string `json:"recovery_code,omitempty"`
	ClientIP     string `json:"-"`
	UserAgent    string `json:"-"`
}

// AuthTokens bundles a newly issued short-lived Access JWT, opaque Refresh Token,
// and stateful browser Session Token.
type AuthTokens struct {
	Account      Account   `json:"account"`
	SessionID    string    `json:"session_id"`
	SessionToken string    `json:"session_token"`
	AccessToken  string    `json:"access_token"`
	RefreshToken string    `json:"refresh_token"`
	ExpiresAt    time.Time `json:"expires_at"`
}

// Service implements account lifecycle, login, session & refresh rotation,
// instant suspension, TOTP 2FA, approval queue, impersonation, and security events.
type Service struct {
	cacheGuard authcache.Guard
	mfa        MFAProvider
	cfg        StoreConfig
	jwt        *authn.KeyRingJWT
	dummyHash  string
}

type sessionRevisionAdvancer interface {
	AdvanceSessionRevision(ctx context.Context, tenantID, accountID, sessionID string, expectedRev, newRev int64) error
}

type StoreConfig struct {
	Config
}

// NewService validates cfg and constructs an identity Service.
func NewService(cfg Config) (*Service, error) {
	storeValue := reflect.ValueOf(cfg.Store)
	if !storeValue.IsValid() || (storeValue.Kind() == reflect.Pointer && storeValue.IsNil()) || cfg.KeyRing == nil || strings.TrimSpace(cfg.Issuer) == "" || strings.TrimSpace(cfg.Audience) == "" {
		return nil, fmt.Errorf("%w: store, keyring, issuer, and audience are required", ErrInvalid)
	}
	provider, supportsCase := cfg.Store.(UsernameCaseProvider)
	if (supportsCase && provider.CaseSensitiveUsername()) != cfg.CaseSensitiveUsername {
		return nil, ErrUsernamePolicyMismatch
	}
	if cfg.Uniqueness == "" {
		cfg.Uniqueness = UniquenessPerTenant
	}
	if cfg.Uniqueness != UniquenessPerTenant && cfg.Uniqueness != UniquenessGlobal {
		return nil, fmt.Errorf("%w: invalid uniqueness mode %q", ErrInvalid, cfg.Uniqueness)
	}
	if cfg.AccessTTL <= 0 {
		cfg.AccessTTL = 15 * time.Minute
	}
	if cfg.RefreshTTL <= 0 {
		cfg.RefreshTTL = 30 * 24 * time.Hour
	}
	if cfg.SessionTTL <= 0 {
		cfg.SessionTTL = 7 * 24 * time.Hour
	}
	if cfg.ImpersonationTTL <= 0 {
		cfg.ImpersonationTTL = 15 * time.Minute
	}
	if cfg.SessionTouchInterval <= 0 {
		cfg.SessionTouchInterval = 30 * time.Second
	}
	cfg.Cache = kcache.Effective(cfg.Cache)
	if cfg.CacheTTL <= 0 {
		cfg.CacheTTL = defaultIdentityCacheTTL
	}
	if cfg.CacheEpochTTL < 0 || cfg.NegativeCacheTTL < 0 {
		return nil, fmt.Errorf("%w: cache epoch and negative TTLs must not be negative", ErrInvalid)
	}
	cfg.Clock = clock.Effective(cfg.Clock)
	cfg.PasswordParams = cfg.PasswordParams.normalized()
	dummyPW := "pangolin-dummy-timing-guard"
	if cfg.PasswordParams.MinLength > len(dummyPW) {
		n := cfg.PasswordParams.MinLength
		if n > maxPasswordBytes {
			n = maxPasswordBytes
		}
		dummyPW = strings.Repeat("x", n)
	}
	dummyHash, err := HashPassword(dummyPW, cfg.PasswordParams)
	if err != nil {
		return nil, err
	}

	s := &Service{cfg: StoreConfig{Config: cfg}, dummyHash: dummyHash}
	if s.cacheActive() {
		if _, ok := cfg.Store.(AuthSnapshotValidator); !ok {
			slog.Warn("identity: Store does not implement AuthSnapshotValidator; authentication cache is disabled")
		}
	}
	jwtSvc, err := authn.NewKeyRingJWT(cfg.KeyRing, authn.KeyRingJWTConfig{
		Purpose:        keyring.PurposeJWTSigning,
		Issuer:         cfg.Issuer,
		Audience:       cfg.Audience,
		AccessTTL:      cfg.AccessTTL,
		Clock:          cfg.Clock,
		AccountChecker: s.checkTokenAccountStatus,
	})
	if err != nil {
		return nil, err
	}
	s.jwt = jwtSvc
	return s, nil
}

func (s *Service) notifySessionRevoked(ctx context.Context, tenantID, accountID, sessionID string) error {
	if s.cfg.OnSessionRevoked == nil {
		return nil
	}
	return uow.AfterCommit(ctx, func(c context.Context) error {
		s.cfg.OnSessionRevoked(c, tenantID, accountID, sessionID)
		return nil
	})
}

func (s *Service) now() time.Time { return clock.Effective(s.cfg.Clock).Now().UTC() }

func (s *Service) permAccountsRead() string {
	if s.cfg.Permissions != nil && strings.TrimSpace(s.cfg.Permissions.AccountsRead) != "" {
		return strings.TrimSpace(s.cfg.Permissions.AccountsRead)
	}
	return PermissionAccountsRead
}

func (s *Service) permAccountsManage() string {
	if s.cfg.Permissions != nil && strings.TrimSpace(s.cfg.Permissions.AccountsManage) != "" {
		return strings.TrimSpace(s.cfg.Permissions.AccountsManage)
	}
	return PermissionAccountsManage
}

func (s *Service) permImpersonate() string {
	if s.cfg.Permissions != nil && strings.TrimSpace(s.cfg.Permissions.Impersonate) != "" {
		return strings.TrimSpace(s.cfg.Permissions.Impersonate)
	}
	return PermissionImpersonate
}

func (s *Service) effectiveTTL(ctx context.Context, tenantID string) (TTLPolicy, error) {
	accessTTL, err := s.resolveDurationSetting(ctx, tenantID, SettingKeyAccessTTL, false, s.cfg.AccessTTL)
	if err != nil {
		return TTLPolicy{}, err
	}
	refreshTTL, err := s.resolveDurationSetting(ctx, tenantID, SettingKeyRefreshTTL, false, s.cfg.RefreshTTL)
	if err != nil {
		return TTLPolicy{}, err
	}
	sessionTTL, err := s.resolveDurationSetting(ctx, tenantID, SettingKeySessionTTL, false, s.cfg.SessionTTL)
	if err != nil {
		return TTLPolicy{}, err
	}
	idleTimeout, err := s.resolveDurationSetting(ctx, tenantID, SettingKeyIdleTimeout, true, s.cfg.IdleTimeout)
	if err != nil {
		return TTLPolicy{}, err
	}
	p := TTLPolicy{
		AccessTTL:   accessTTL,
		RefreshTTL:  refreshTTL,
		SessionTTL:  sessionTTL,
		IdleTimeout: idleTimeout,
	}
	if s.cfg.TTLResolver != nil {
		dyn := s.cfg.TTLResolver(ctx, tenantID)
		if dyn.AccessTTL > 0 {
			p.AccessTTL = dyn.AccessTTL
		}
		if dyn.RefreshTTL > 0 {
			p.RefreshTTL = dyn.RefreshTTL
		}
		if dyn.SessionTTL > 0 {
			p.SessionTTL = dyn.SessionTTL
		}
		if dyn.IdleTimeout > 0 {
			p.IdleTimeout = dyn.IdleTimeout
		}
	}
	return p, nil
}

func (s *Service) effectiveIdleTimeout(ctx context.Context, tenantID string) (time.Duration, error) {
	idle, err := s.resolveDurationSetting(ctx, tenantID, SettingKeyIdleTimeout, true, s.cfg.IdleTimeout)
	if err != nil {
		return 0, err
	}
	if s.cfg.TTLResolver != nil {
		if dyn := s.cfg.TTLResolver(ctx, tenantID); dyn.IdleTimeout > 0 {
			idle = dyn.IdleTimeout
		}
	}
	return idle, nil
}

// isSessionIdleExpired reports whether sess has reached or passed its exclusive
// sliding idle deadline (now >= LastSeenAt + idleTimeout) when idleTimeout > 0.
func (s *Service) isSessionIdleExpired(sess Session, now time.Time, idleTimeout time.Duration) bool {
	return idleTimeout > 0 && !now.Before(sess.LastSeenAt.Add(idleTimeout))
}

func (s *Service) maybeTouchSession(ctx context.Context, sess Session, now time.Time, tokenHash string) {
	interval := s.resolveTouchIntervalBestEffort(ctx, sess.TenantID)
	if !now.Before(sess.LastSeenAt.Add(interval)) {
		if err := s.cfg.Store.TouchSession(ctx, sess.TenantID, sess.ID, now); err == nil {
			if tokenHash == "" {
				tokenHash = sess.TokenHash
			}
			if tokenHash == "" && s.cacheActive() {
				if full, gerr := s.cfg.Store.GetSession(ctx, sess.TenantID, sess.ID); gerr == nil {
					tokenHash = full.TokenHash
				}
			}
			s.invalidateSession(ctx, sess.TenantID, sess.ID, tokenHash)
		}
	}
}

func (s *Service) resolveInitialState(ctx context.Context, tenantID string, override AccountState) (AccountState, error) {
	switch override {
	case "":
		requireApproval, err := s.resolveBoolSetting(ctx, tenantID, SettingKeyRequireApproval, s.cfg.RequireApproval)
		if err != nil {
			return "", err
		}
		if requireApproval {
			return StatePending, nil
		}
		return StateActive, nil
	case StateActive, StatePending:
		return override, nil
	default:
		return "", fmt.Errorf("%w: unsupported initial account state %q", ErrInvalid, override)
	}
}

func (s *Service) uniquenessScope(tenantID string) string {
	if s.cfg.Uniqueness == UniquenessGlobal {
		return "__global__"
	}
	return tenantID
}

// checkTokenAccountStatus runs on every verified Access JWT so account suspension,
// password changes, actor suspension, and session revocations take effect immediately.
func (s *Service) checkTokenAccountStatus(ctx context.Context, claims authn.TokenClaims) error {
	acc, err := s.getAccountCached(ctx, claims.TenantID, claims.Subject, claims.SessionID)
	if errors.Is(err, ErrSessionRevoked) {
		return ErrSessionRevoked
	}
	if err != nil || acc.State != StateActive {
		return ErrAccountSuspended
	}
	if claims.Actor != nil {
		if claims.Actor.ID == "" ||
			(claims.Actor.Kind != secid.PrincipalUser && claims.Actor.Kind != secid.PrincipalService) ||
			(claims.Actor.Kind == claims.PrincipalKind && claims.Actor.ID == claims.Subject) {
			return ErrAccountSuspended
		}
		if claims.Actor.Kind == secid.PrincipalUser {
			actorAcc, err := s.getAccountCached(ctx, claims.TenantID, claims.Actor.ID, "")
			if err != nil || actorAcc.State != StateActive {
				return ErrAccountSuspended
			}
		}
	}
	if claims.SessionID == "" {
		if claims.AccountRevision > 0 && acc.Revision != claims.AccountRevision {
			return ErrSessionRevoked
		}
		return nil
	}
	if claims.AccountRevision > acc.Revision {
		return ErrSessionRevoked
	}
	now := s.now()
	sess, err := s.getSessionCached(ctx, claims.TenantID, claims.Subject, claims.SessionID)
	if err != nil || sess.AccountID != claims.Subject || sess.Revoked || !sess.ExpiresAt.After(now) {
		return ErrSessionRevoked
	}
	if sess.AccountRevision > 0 {
		if sess.AccountRevision != acc.Revision {
			fresh, ferr := s.cfg.Store.GetSession(ctx, claims.TenantID, claims.SessionID)
			if ferr != nil || fresh.AccountID != claims.Subject || fresh.Revoked || !fresh.ExpiresAt.After(now) || (fresh.AccountRevision > 0 && fresh.AccountRevision != acc.Revision) {
				return ErrSessionRevoked
			}
			sess = fresh
		}
	} else if claims.AccountRevision > 0 && acc.Revision != claims.AccountRevision {
		return ErrSessionRevoked
	}
	idleTimeout, err := s.effectiveIdleTimeout(ctx, claims.TenantID)
	if err != nil {
		return err
	}
	if s.isSessionIdleExpired(sess, now, idleTimeout) {
		return ErrSessionRevoked
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	s.maybeTouchSession(ctx, sess, now, "")
	return nil
}

// AccessTokenVerifier returns the KeyRingJWT verifier implementing identity.Verifier
// (BearerKind) with real-time account suspension, revision, and exclusive
// sliding idle-timeout (now >= LastSeenAt + IdleTimeout) enforcement. Session
// touches run only after all checks pass.
func (s *Service) AccessTokenVerifier() *authn.KeyRingJWT { return s.jwt }

// SessionVerifier returns an identity.Verifier accepting opaque browser session
// tokens (SessionKind) with per-request account status checks.
func (s *Service) SessionVerifier() secid.Verifier { return sessionVerifier{svc: s} }

type sessionVerifier struct {
	svc *Service
}

func (sessionVerifier) Kind() string { return secid.SessionKind }

func (v sessionVerifier) Verify(ctx context.Context, cred secid.Credential) (secid.Result, error) {
	if cred.Kind != secid.SessionKind || strings.TrimSpace(cred.Value) == "" {
		return secid.Result{}, secid.ErrUnauthenticated
	}
	sess, acc, err := v.svc.VerifySession(ctx, cred.Value)
	if err != nil {
		return secid.Result{}, secid.ErrUnauthenticated
	}
	assurances := []string{"session"}
	if sess.MFAVerified {
		assurances = append(assurances, "mfa")
	}
	return secid.Result{
		Status:     secid.StatusAuthenticated,
		Principal:  scope.PrincipalRef{Kind: secid.PrincipalUser, ID: acc.ID},
		Tenant:     sess.TenantID,
		Method:     secid.MethodSession,
		Assurances: assurances,
	}, nil
}

// VerifySession validates an opaque session token against the store and active
// account state. Both absolute expiry (ExpiresAt) and sliding idle timeout
// (LastSeenAt + IdleTimeout when IdleTimeout > 0) use exclusive deadlines: a
// session is rejected when now >= deadline. Store.TouchSession (throttled by
// SessionTouchInterval) is invoked only after all built-in session, idle,
// account, revision, and context checks pass, so a rejected verification never
// extends LastSeenAt. Callers performing additional post-verification rejection
// checks should run inside a persistence/uow ReadWrite transaction that rolls
// back on rejection, or inside a ReadOnly UOW where database.Store.TouchSession
// is a safe no-op.
func (s *Service) VerifySession(ctx context.Context, sessionToken string) (Session, Account, error) {
	if ctx == nil || strings.TrimSpace(sessionToken) == "" {
		return Session{}, Account{}, ErrSessionRevoked
	}
	if err := ctx.Err(); err != nil {
		return Session{}, Account{}, err
	}
	now := s.now()
	tokenHash := hashOpaqueToken(sessionToken)
	sess, cached, err := s.getSessionByHashCached(ctx, tokenHash)
	if err != nil || sess.Revoked || sess.TenantID == "" || sess.AccountID == "" || !sess.ExpiresAt.After(now) {
		return Session{}, Account{}, ErrSessionRevoked
	}
	idleTimeout, err := s.effectiveIdleTimeout(ctx, sess.TenantID)
	if err != nil {
		return Session{}, Account{}, err
	}
	if s.isSessionIdleExpired(sess, now, idleTimeout) {
		return Session{}, Account{}, ErrSessionRevoked
	}
	var cachedSessionID string
	if cached {
		cachedSessionID = sess.ID
	}
	acc, err := s.getAccountCached(ctx, sess.TenantID, sess.AccountID, cachedSessionID)
	if errors.Is(err, ErrSessionRevoked) {
		return Session{}, Account{}, ErrSessionRevoked
	}
	if err != nil || acc.State != StateActive || acc.ID != sess.AccountID || acc.TenantID != sess.TenantID {
		return Session{}, Account{}, ErrAccountSuspended
	}
	if sess.AccountRevision > 0 && sess.AccountRevision != acc.Revision {
		if !cached {
			return Session{}, Account{}, ErrSessionRevoked
		}
		fresh, ferr := s.cfg.Store.GetSessionByTokenHash(ctx, tokenHash)
		if ferr != nil || fresh.Revoked || fresh.TenantID != sess.TenantID || fresh.AccountID != sess.AccountID || !fresh.ExpiresAt.After(now) {
			return Session{}, Account{}, ErrSessionRevoked
		}
		if s.isSessionIdleExpired(fresh, now, idleTimeout) {
			return Session{}, Account{}, ErrSessionRevoked
		}
		if fresh.AccountRevision > 0 && fresh.AccountRevision != acc.Revision {
			return Session{}, Account{}, ErrSessionRevoked
		}
		sess = fresh
	}
	if err := ctx.Err(); err != nil {
		return Session{}, Account{}, err
	}
	s.maybeTouchSession(ctx, sess, now, tokenHash)
	return sess, acc, nil
}

func validateEmailFormat(rawEmail string) (string, error) {
	email := strings.ToLower(strings.TrimSpace(rawEmail))
	at := strings.IndexByte(email, '@')
	if email == "" || len(email) > 254 || strings.ContainsAny(email, " \t\r\n") || at <= 0 || at >= len(email)-1 || strings.LastIndexByte(email, '@') != at {
		return "", fmt.Errorf("%w: invalid email", ErrInvalid)
	}
	return email, nil
}

func validateEmailAndUsername(rawEmail, rawUsername string, allowOptionalEmail bool) (string, string, error) {
	trimmedEmail := strings.TrimSpace(rawEmail)
	if trimmedEmail == "" {
		if !allowOptionalEmail {
			return "", "", fmt.Errorf("%w: invalid email", ErrInvalid)
		}
		username := strings.TrimSpace(rawUsername)
		if !names.Valid(username) || strings.Contains(username, "@") {
			return "", "", fmt.Errorf("%w: invalid username", ErrInvalid)
		}
		return "", username, nil
	}
	email, err := validateEmailFormat(trimmedEmail)
	if err != nil {
		return "", "", err
	}
	username := strings.TrimSpace(rawUsername)
	if username == "" {
		username = email
	}
	if !names.Valid(username) {
		return "", "", fmt.Errorf("%w: invalid username", ErrInvalid)
	}
	if strings.Contains(username, "@") && !strings.EqualFold(username, email) {
		return "", "", fmt.Errorf("%w: username cannot contain '@' unless matching email", ErrInvalid)
	}
	return email, username, nil
}

// Register creates a new user account in StateActive (or StatePending when RequireApproval is true,
// unless req.InitialState overrides it).
func (s *Service) Register(ctx context.Context, req RegisterRequest) (Account, error) {
	if ctx == nil || strings.TrimSpace(req.TenantID) == "" {
		return Account{}, ErrInvalid
	}
	email, username, err := validateEmailAndUsername(req.Email, req.Username, s.cfg.AllowOptionalEmail)
	if err != nil {
		return Account{}, err
	}
	state, err := s.resolveInitialState(ctx, strings.TrimSpace(req.TenantID), req.InitialState)
	if err != nil {
		return Account{}, err
	}
	hash, err := HashPassword(req.Password, s.cfg.PasswordParams)
	if err != nil {
		return Account{}, err
	}
	id, err := generateID("usr")
	if err != nil {
		return Account{}, err
	}
	now := s.now()
	acc := Account{
		ID:           id,
		TenantID:     strings.TrimSpace(req.TenantID),
		Email:        email,
		Username:     username,
		DisplayName:  strings.TrimSpace(req.DisplayName),
		PasswordHash: hash,
		State:        state,
		Revision:     1,
		CreatedAt:    now,
		UpdatedAt:    now,
	}
	if err := s.cfg.Store.CreateAccount(ctx, acc, s.uniquenessScope(acc.TenantID)); err != nil {
		return Account{}, err
	}
	s.invalidateAccount(ctx, acc.TenantID, acc.ID)
	s.recordEvent(ctx, acc.TenantID, acc.ID, "account.registered", req.ClientIP, string(state))
	return acc, nil
}

// Login verifies credentials (and TOTP/recovery code if enabled) and issues a
// short-lived Access JWT, stateful Session, and Opaque Refresh Token family.
func (s *Service) Login(ctx context.Context, req LoginRequest) (AuthTokens, error) {
	acc, err := s.authenticatePassword(ctx, req)
	if err != nil {
		return AuthTokens{}, err
	}
	required, err := s.MFARequired(ctx, acc)
	if err != nil {
		return AuthTokens{}, err
	}
	if !required {
		return s.issueSessionAndTokens(ctx, acc, []string{"pwd"}, false, req.ClientIP, req.UserAgent)
	}
	return s.finishMFA(ctx, acc, MFARequest{Code: req.TOTPCode, RecoveryCode: req.RecoveryCode, ClientIP: req.ClientIP, UserAgent: req.UserAgent}, nil)
}

func (s *Service) authenticatePassword(ctx context.Context, req LoginRequest) (Account, error) {
	if ctx == nil || strings.TrimSpace(req.Identifier) == "" || req.Password == "" {
		return Account{}, ErrInvalidCredentials
	}
	lookupTenant := strings.TrimSpace(req.TenantID)
	if s.cfg.Uniqueness != UniquenessGlobal && lookupTenant == "" {
		return Account{}, ErrInvalidCredentials
	}

	acc, err := s.cfg.Store.FindAccountByIdentifier(ctx, lookupTenant, req.Identifier)
	if err != nil {
		if len(req.Password) <= maxPasswordBytes {
			_, _ = VerifyPassword(req.Password, s.dummyHash)
		}
		return Account{}, ErrInvalidCredentials
	}
	if lookupTenant != "" && acc.TenantID != lookupTenant {
		if len(req.Password) <= maxPasswordBytes {
			_, _ = VerifyPassword(req.Password, s.dummyHash)
		}
		return Account{}, ErrInvalidCredentials
	}
	if acc.PasswordHash == "" {
		if len(req.Password) <= maxPasswordBytes {
			_, _ = VerifyPassword(req.Password, s.dummyHash)
		}
		s.recordEvent(ctx, acc.TenantID, acc.ID, "login.failed", req.ClientIP, "invalid_password")
		return Account{}, ErrInvalidCredentials
	}
	ok, err := VerifyPassword(req.Password, acc.PasswordHash)
	if err != nil || !ok {
		s.recordEvent(ctx, acc.TenantID, acc.ID, "login.failed", req.ClientIP, "invalid_password")
		return Account{}, ErrInvalidCredentials
	}
	switch acc.State {
	case StatePending:
		s.recordEvent(ctx, acc.TenantID, acc.ID, "login.blocked", req.ClientIP, "account_pending")
		return Account{}, ErrAccountPending
	case StateSuspended, StateRejected:
		s.recordEvent(ctx, acc.TenantID, acc.ID, "login.blocked", req.ClientIP, string(acc.State))
		return Account{}, ErrAccountSuspended
	}

	return acc, nil
}

func (s *Service) finishMFA(ctx context.Context, acc Account, req MFARequest, consume func() error) (AuthTokens, error) {
	if s.mfa == nil && !acc.TOTPEnabled {
		return AuthTokens{}, ErrTOTPRequired
	}
	if req.Code == "" && req.RecoveryCode == "" {
		s.recordEvent(ctx, acc.TenantID, acc.ID, "login.totp_required", req.ClientIP, "")
		return AuthTokens{}, ErrTOTPRequired
	}
	var method string
	var err error
	if s.mfa != nil {
		method, err = s.mfa.Verify(ctx, subjectOf(acc), MFAProof{Code: req.Code, RecoveryCode: req.RecoveryCode})
	} else {
		method, err = s.verifyTOTP(ctx, acc, req)
	}
	if err != nil {
		return AuthTokens{}, err
	}
	if method == "" {
		return AuthTokens{}, ErrInvalidCredentials
	}
	amr := []string{"pwd", method}
	if consume != nil {
		if err := consume(); err != nil {
			return AuthTokens{}, err
		}
	}
	return s.issueSessionAndTokens(ctx, acc, amr, true, req.ClientIP, req.UserAgent)
}

func (s *Service) verifyTOTP(ctx context.Context, acc Account, req MFARequest) (string, error) {
	if req.Code != "" {
		secret, err := s.openTOTPSecret(ctx, acc, acc.TOTPSecretEnc)
		if err != nil {
			return "", ErrInvalidTOTP
		}
		valid, step := VerifyTOTPCode(secret, req.Code, s.now(), acc.LastTOTPStep)
		if !valid {
			s.recordEvent(ctx, acc.TenantID, acc.ID, "login.failed", req.ClientIP, "invalid_totp")
			return "", ErrInvalidTOTP
		}
		if err := s.cfg.Store.UpdateLastTOTPStep(ctx, acc.TenantID, acc.ID, step); err != nil {
			if errors.Is(err, ErrInvalidTOTP) {
				s.recordEvent(ctx, acc.TenantID, acc.ID, "login.failed", req.ClientIP, "totp_replay")
				return "", ErrInvalidTOTP
			}
			return "", err
		}
		return "totp", nil
	}
	consumed, err := s.cfg.Store.ConsumeRecoveryCode(ctx, acc.TenantID, acc.ID, hashOpaqueToken(normalizeRecoveryCode(req.RecoveryCode)), s.now())
	if err != nil || !consumed {
		s.recordEvent(ctx, acc.TenantID, acc.ID, "login.failed", req.ClientIP, "invalid_recovery_code")
		return "", ErrInvalidTOTP
	}
	return "recovery", nil
}

func (s *Service) issueSessionAndTokens(ctx context.Context, acc Account, amr []string, mfaVerified bool, clientIP, userAgent string) (AuthTokens, error) {
	now := s.now()
	ttl, err := s.effectiveTTL(ctx, acc.TenantID)
	if err != nil {
		return AuthTokens{}, err
	}
	sessID, err := generateID("ses")
	if err != nil {
		return AuthTokens{}, err
	}
	sessToken, err := generateOpaqueToken("pgs")
	if err != nil {
		return AuthTokens{}, err
	}
	sess := Session{
		ID:              sessID,
		AccountID:       acc.ID,
		TenantID:        acc.TenantID,
		AccountRevision: acc.Revision,
		TokenHash:       hashOpaqueToken(sessToken),
		ClientIP:        clientIP,
		UserAgent:       userAgent,
		MFAVerified:     mfaVerified,
		ExpiresAt:       now.Add(ttl.SessionTTL),
		CreatedAt:       now,
		LastSeenAt:      now,
	}
	familyID, err := generateID("fam")
	if err != nil {
		return AuthTokens{}, err
	}
	rtID, err := generateID("rt")
	if err != nil {
		return AuthTokens{}, err
	}
	rtPlain, err := generateOpaqueToken("pgr")
	if err != nil {
		return AuthTokens{}, err
	}
	rt := RefreshToken{
		ID:              rtID,
		FamilyID:        familyID,
		AccountID:       acc.ID,
		TenantID:        acc.TenantID,
		SessionID:       sess.ID,
		AccountRevision: acc.Revision,
		TokenHash:       hashOpaqueToken(rtPlain),
		ExpiresAt:       now.Add(ttl.RefreshTTL),
		CreatedAt:       now,
	}

	// Finish all fallible token generation before opening the store transaction.
	accessExp := now.Add(ttl.AccessTTL)
	accessJWT, err := s.jwt.Sign(ctx, authn.TokenClaims{
		Subject:         acc.ID,
		TenantID:        acc.TenantID,
		SessionID:       sess.ID,
		AccountRevision: acc.Revision,
		AMR:             amr,
		IssuedAt:        now.Unix(),
		ExpiresAt:       accessExp.Unix(),
	})
	if err != nil {
		return AuthTokens{}, err
	}
	if slices.Contains(amr, secid.MethodWebAuthn) {
		store, ok := s.cfg.Store.(SessionAuthenticationStore)
		if !ok {
			return AuthTokens{}, ErrInvalid
		}
		err = store.CreateAuthenticatedSession(ctx, sess, rt, secid.MethodWebAuthn)
	} else {
		err = s.cfg.Store.CreateSessionWithRefreshToken(ctx, sess, rt)
	}
	if err != nil {
		return AuthTokens{}, err
	}
	s.recordEvent(ctx, acc.TenantID, acc.ID, "login.succeeded", clientIP, sess.ID)
	return AuthTokens{
		Account:      acc,
		SessionID:    sess.ID,
		SessionToken: sessToken,
		AccessToken:  accessJWT,
		RefreshToken: rtPlain,
		ExpiresAt:    accessExp,
	}, nil
}

// Refresh rotates an opaque refresh token atomically. If an already-used token
// is replayed, the entire refresh token family and its session are immediately
// revoked and ErrRefreshReplay is returned.
func (s *Service) Refresh(ctx context.Context, opaqueRefreshToken, clientIP string) (AuthTokens, error) {
	if ctx == nil || strings.TrimSpace(opaqueRefreshToken) == "" {
		return AuthTokens{}, ErrSessionRevoked
	}
	if err := ctx.Err(); err != nil {
		return AuthTokens{}, err
	}
	rt, err := s.cfg.Store.GetRefreshTokenByHash(ctx, hashOpaqueToken(opaqueRefreshToken))
	if err != nil {
		return AuthTokens{}, ErrSessionRevoked
	}
	now := s.now()
	if rt.UsedAt != nil {
		// Replay attack detected: revoke the entire family + session!
		var tokenHash string
		if s.cacheActive() {
			if sess, gerr := s.cfg.Store.GetSession(ctx, rt.TenantID, rt.SessionID); gerr == nil {
				tokenHash = sess.TokenHash
			}
		}
		famErr := s.cfg.Store.RevokeRefreshFamily(ctx, rt.FamilyID)
		sessErr := s.cfg.Store.RevokeSession(ctx, rt.TenantID, rt.SessionID)
		s.invalidateSession(ctx, rt.TenantID, rt.SessionID, tokenHash)
		s.recordEvent(ctx, rt.TenantID, rt.AccountID, "refresh.replay_detected", clientIP, rt.FamilyID)
		hookErr := s.notifySessionRevoked(ctx, rt.TenantID, rt.AccountID, rt.SessionID)
		if famErr != nil || sessErr != nil || hookErr != nil {
			return AuthTokens{}, errors.Join(ErrRefreshReplay, famErr, sessErr, hookErr)
		}
		return AuthTokens{}, ErrRefreshReplay
	}
	if rt.Revoked || !rt.ExpiresAt.After(now) {
		return AuthTokens{}, ErrSessionRevoked
	}
	acc, err := s.cfg.Store.GetAccount(ctx, rt.TenantID, rt.AccountID)
	if err != nil || acc.State != StateActive {
		return AuthTokens{}, ErrAccountSuspended
	}
	if rt.AccountRevision > 0 && rt.AccountRevision != acc.Revision {
		return AuthTokens{}, ErrSessionRevoked
	}
	sess, err := s.cfg.Store.GetSession(ctx, rt.TenantID, rt.SessionID)
	if err != nil || sess.Revoked || !sess.ExpiresAt.After(now) {
		return AuthTokens{}, ErrSessionRevoked
	}
	if sess.AccountRevision > 0 && sess.AccountRevision != acc.Revision {
		return AuthTokens{}, ErrSessionRevoked
	}
	ttl, err := s.effectiveTTL(ctx, acc.TenantID)
	if err != nil {
		return AuthTokens{}, err
	}
	if s.isSessionIdleExpired(sess, now, ttl.IdleTimeout) {
		return AuthTokens{}, ErrSessionRevoked
	}

	nextID, err := generateID("rt")
	if err != nil {
		return AuthTokens{}, err
	}
	nextPlain, err := generateOpaqueToken("pgr")
	if err != nil {
		return AuthTokens{}, err
	}
	nextRT := RefreshToken{
		ID:              nextID,
		FamilyID:        rt.FamilyID,
		AccountID:       rt.AccountID,
		TenantID:        rt.TenantID,
		SessionID:       rt.SessionID,
		AccountRevision: acc.Revision,
		TokenHash:       hashOpaqueToken(nextPlain),
		ExpiresAt:       now.Add(ttl.RefreshTTL),
		CreatedAt:       now,
	}
	rotated, err := s.cfg.Store.MarkRefreshTokenUsedAndInsert(ctx, rt.ID, now, nextRT)
	if err != nil {
		return AuthTokens{}, err
	}
	if !rotated {
		// Concurrent replay race: revoke entire family + session.
		famErr := s.cfg.Store.RevokeRefreshFamily(ctx, rt.FamilyID)
		sessErr := s.cfg.Store.RevokeSession(ctx, rt.TenantID, rt.SessionID)
		s.invalidateSession(ctx, rt.TenantID, rt.SessionID, sess.TokenHash)
		s.recordEvent(ctx, rt.TenantID, rt.AccountID, "refresh.replay_detected", clientIP, rt.FamilyID)
		hookErr := s.notifySessionRevoked(ctx, rt.TenantID, rt.AccountID, rt.SessionID)
		if famErr != nil || sessErr != nil || hookErr != nil {
			return AuthTokens{}, errors.Join(ErrRefreshReplay, famErr, sessErr, hookErr)
		}
		return AuthTokens{}, ErrRefreshReplay
	}

	accessExp := now.Add(ttl.AccessTTL)
	amr := []string{"refresh"}
	if sess.MFAVerified {
		amr = append(amr, "mfa")
	}
	accessJWT, err := s.jwt.Sign(ctx, authn.TokenClaims{
		Subject:         acc.ID,
		TenantID:        acc.TenantID,
		SessionID:       rt.SessionID,
		AccountRevision: acc.Revision,
		AMR:             amr,
		IssuedAt:        now.Unix(),
		ExpiresAt:       accessExp.Unix(),
	})
	if err != nil {
		return AuthTokens{}, err
	}
	if err := s.cfg.Store.TouchSession(ctx, sess.TenantID, sess.ID, now); err == nil {
		s.invalidateSession(ctx, sess.TenantID, sess.ID, sess.TokenHash)
	}
	s.recordEvent(ctx, acc.TenantID, acc.ID, "refresh.rotated", clientIP, rt.FamilyID)
	return AuthTokens{
		Account:      acc,
		SessionID:    rt.SessionID,
		AccessToken:  accessJWT,
		RefreshToken: nextPlain,
		ExpiresAt:    accessExp,
	}, nil
}

// ChangePassword verifies oldPassword, updates the Argon2id hash, bumps the
// account revision, and revokes all sessions & refresh tokens except keepSessionID.
func (s *Service) ChangePassword(ctx context.Context, tenantID, accountID, oldPassword, newPassword, keepSessionID, clientIP string) (Account, error) {
	acc, err := s.cfg.Store.GetAccount(ctx, tenantID, accountID)
	if err != nil {
		return Account{}, err
	}
	ok, err := VerifyPassword(oldPassword, acc.PasswordHash)
	if err != nil || !ok {
		return Account{}, ErrInvalidCredentials
	}
	newHash, err := HashPassword(newPassword, s.cfg.PasswordParams)
	if err != nil {
		return Account{}, err
	}
	updated, err := s.cfg.Store.UpdateAccountPassword(ctx, tenantID, accountID, newHash, acc.Revision, s.now())
	if err != nil {
		return Account{}, err
	}
	s.invalidateAccount(ctx, tenantID, accountID)
	if keepSessionID != "" {
		if adv, ok := s.cfg.Store.(sessionRevisionAdvancer); ok {
			if err := adv.AdvanceSessionRevision(ctx, tenantID, accountID, keepSessionID, acc.Revision, updated.Revision); err != nil {
				return Account{}, err
			}
		}
	}
	if err := s.cfg.Store.RevokeOtherSessions(ctx, tenantID, accountID, keepSessionID); err != nil {
		return Account{}, err
	}
	s.invalidateAccountSessions(ctx, tenantID, accountID)
	if err := s.cfg.Store.RevokeAccountRefreshTokens(ctx, tenantID, accountID, keepSessionID); err != nil {
		return Account{}, err
	}
	if keepSessionID != "" {
		var keepTokenHash string
		if s.cacheActive() {
			if sess, gerr := s.cfg.Store.GetSession(ctx, tenantID, keepSessionID); gerr == nil {
				keepTokenHash = sess.TokenHash
			}
		}
		s.invalidateSession(ctx, tenantID, keepSessionID, keepTokenHash)
	}
	s.recordEvent(ctx, tenantID, accountID, "password.changed", clientIP, "")
	if err := s.notifySessionRevoked(ctx, tenantID, accountID, ""); err != nil {
		return Account{}, err
	}
	return updated, nil
}

// UpdateProfile updates an account's display name and optionally its email
// (when email != nil) without bumping Account.Revision so active sessions are
// not unexpectedly terminated.
func (s *Service) UpdateProfile(ctx context.Context, tenantID, accountID, displayName string, email *string) (Account, error) {
	if ctx == nil || strings.TrimSpace(tenantID) == "" || strings.TrimSpace(accountID) == "" {
		return Account{}, ErrInvalid
	}
	tenantID = strings.TrimSpace(tenantID)
	accountID = strings.TrimSpace(accountID)
	acc, err := s.cfg.Store.GetAccount(ctx, tenantID, accountID)
	if err != nil {
		return Account{}, err
	}
	var normEmailPtr *string
	if email != nil {
		trimmed := strings.TrimSpace(*email)
		if trimmed == "" {
			if !s.cfg.AllowOptionalEmail || strings.Contains(acc.Username, "@") {
				return Account{}, fmt.Errorf("%w: invalid email", ErrInvalid)
			}
			empty := ""
			normEmailPtr = &empty
		} else {
			validEmail, err := validateEmailFormat(trimmed)
			if err != nil {
				return Account{}, err
			}
			normEmailPtr = &validEmail
		}
	}
	updated, err := s.cfg.Store.UpdateAccountProfile(ctx, tenantID, accountID, strings.TrimSpace(displayName), normEmailPtr, s.uniquenessScope(tenantID), acc.Revision, s.now())
	if err != nil {
		return Account{}, err
	}
	s.invalidateAccount(ctx, tenantID, accountID)
	s.recordEvent(ctx, tenantID, accountID, "account.updated", "", "")
	return updated, nil
}

// AdminUpdateAccount authorizes the caller to manage accounts and updates the
// target account's profile inside the caller's tenant.
func (s *Service) AdminUpdateAccount(ctx context.Context, authz policy.Authorizer, accountID, displayName string, email *string) (Account, error) {
	if err := policy.Require(ctx, authz, s.permAccountsManage(), nil); err != nil {
		return Account{}, err
	}
	b, _ := scope.Current(ctx)
	return s.UpdateProfile(ctx, b.Ref.TenantID, accountID, displayName, email)
}

// DeleteAccount authorizes the caller (rejecting impersonation), runs
// OnAccountDeleted if configured, hard-deletes the account, and triggers
// OnSessionRevoked.
func (s *Service) DeleteAccount(ctx context.Context, authz policy.Authorizer, accountID string) error {
	if err := policy.Require(ctx, authz, s.permAccountsManage(), nil); err != nil {
		return err
	}
	if _, _, delegated := secid.DelegatedKey(ctx); delegated || secid.IsImpersonating(ctx) {
		return secid.ErrImpersonationDenied
	}
	if strings.TrimSpace(accountID) == "" {
		return ErrInvalid
	}
	b, _ := scope.Current(ctx)
	if _, err := s.cfg.Store.GetAccount(ctx, b.Ref.TenantID, accountID); err != nil {
		return err
	}
	if s.cfg.OnAccountDeleted != nil {
		if err := s.cfg.OnAccountDeleted(ctx, b.Ref.TenantID, accountID); err != nil {
			return err
		}
	}
	if err := s.cfg.Store.DeleteAccount(ctx, b.Ref.TenantID, accountID); err != nil {
		return err
	}
	s.invalidateAccount(ctx, b.Ref.TenantID, accountID)
	s.invalidateAccountSessions(ctx, b.Ref.TenantID, accountID)
	s.recordEvent(ctx, b.Ref.TenantID, accountID, "account.deleted", "", b.Principal.ID)
	if err := s.notifySessionRevoked(ctx, b.Ref.TenantID, accountID, ""); err != nil {
		return err
	}
	return nil
}

// ResetPassword allows an authorized administrator (non-impersonating) to reset
// an account's password without knowing the old password, bumping Revision and
// revoking all active sessions and refresh tokens.
func (s *Service) ResetPassword(ctx context.Context, authz policy.Authorizer, accountID, newPassword string) (Account, error) {
	if err := policy.Require(ctx, authz, s.permAccountsManage(), nil); err != nil {
		return Account{}, err
	}
	if _, _, delegated := secid.DelegatedKey(ctx); delegated || secid.IsImpersonating(ctx) {
		return Account{}, secid.ErrImpersonationDenied
	}
	b, _ := scope.Current(ctx)
	return s.ResetPasswordSystem(ctx, b.Ref.TenantID, accountID, newPassword)
}

// ResetPasswordSystem is the privileged maintenance entry point (for offline
// CLIs such as admin password seeding without an HTTP session) that replaces an
// account's password, bumps Revision, revokes all sessions and refresh tokens,
// and triggers OnSessionRevoked. Never expose directly to unauthenticated callers.
func (s *Service) ResetPasswordSystem(ctx context.Context, tenantID, accountID, newPassword string) (Account, error) {
	if ctx == nil || strings.TrimSpace(tenantID) == "" || strings.TrimSpace(accountID) == "" {
		return Account{}, ErrInvalid
	}
	tenantID = strings.TrimSpace(tenantID)
	accountID = strings.TrimSpace(accountID)
	acc, err := s.cfg.Store.GetAccount(ctx, tenantID, accountID)
	if err != nil {
		return Account{}, err
	}
	newHash, err := HashPassword(newPassword, s.cfg.PasswordParams)
	if err != nil {
		return Account{}, err
	}
	updated, err := s.cfg.Store.UpdateAccountPassword(ctx, tenantID, accountID, newHash, acc.Revision, s.now())
	if err != nil {
		return Account{}, err
	}
	s.invalidateAccount(ctx, tenantID, accountID)
	if err := s.cfg.Store.RevokeAllAccountSessions(ctx, tenantID, accountID); err != nil {
		return Account{}, err
	}
	s.invalidateAccountSessions(ctx, tenantID, accountID)
	if err := s.cfg.Store.RevokeAccountRefreshTokens(ctx, tenantID, accountID, ""); err != nil {
		return Account{}, err
	}
	s.recordEvent(ctx, tenantID, accountID, "password.reset", "", "")
	if err := s.notifySessionRevoked(ctx, tenantID, accountID, ""); err != nil {
		return Account{}, err
	}
	return updated, nil
}

// ApproveAccount moves a pending signup account to StateActive.
func (s *Service) ApproveAccount(ctx context.Context, authz policy.Authorizer, accountID string) (Account, error) {
	if err := policy.Require(ctx, authz, s.permAccountsManage(), nil); err != nil {
		return Account{}, err
	}
	b, _ := scope.Current(ctx)
	acc, err := s.cfg.Store.GetAccount(ctx, b.Ref.TenantID, accountID)
	if err != nil {
		return Account{}, err
	}
	if acc.State != StatePending {
		return Account{}, fmt.Errorf("%w: account is not pending", ErrInvalid)
	}
	updated, err := s.cfg.Store.UpdateAccountState(ctx, b.Ref.TenantID, accountID, StateActive, acc.Revision, s.now())
	if err != nil {
		return Account{}, err
	}
	s.invalidateAccount(ctx, b.Ref.TenantID, accountID)
	s.recordEvent(ctx, b.Ref.TenantID, accountID, "account.approved", "", b.Principal.ID)
	return updated, nil
}

// RejectAccount rejects a pending signup account.
func (s *Service) RejectAccount(ctx context.Context, authz policy.Authorizer, accountID, reason string) (Account, error) {
	if err := policy.Require(ctx, authz, s.permAccountsManage(), nil); err != nil {
		return Account{}, err
	}
	b, _ := scope.Current(ctx)
	acc, err := s.cfg.Store.GetAccount(ctx, b.Ref.TenantID, accountID)
	if err != nil {
		return Account{}, err
	}
	if acc.State != StatePending {
		return Account{}, fmt.Errorf("%w: account is not pending", ErrInvalid)
	}
	updated, err := s.cfg.Store.UpdateAccountState(ctx, b.Ref.TenantID, accountID, StateRejected, acc.Revision, s.now())
	if err != nil {
		return Account{}, err
	}
	s.invalidateAccount(ctx, b.Ref.TenantID, accountID)
	s.recordEvent(ctx, b.Ref.TenantID, accountID, "account.rejected", "", reason)
	return updated, nil
}

// SuspendAccount immediately suspends an account, bumps its revision, and
// revokes all active sessions and refresh tokens so suspension takes effect instantly.
func (s *Service) SuspendAccount(ctx context.Context, authz policy.Authorizer, accountID, reason string) (Account, error) {
	if err := policy.Require(ctx, authz, s.permAccountsManage(), nil); err != nil {
		return Account{}, err
	}
	b, _ := scope.Current(ctx)
	acc, err := s.cfg.Store.GetAccount(ctx, b.Ref.TenantID, accountID)
	if err != nil {
		return Account{}, err
	}
	if acc.State != StateActive {
		return Account{}, fmt.Errorf("%w: account is not active", ErrInvalid)
	}
	updated, err := s.cfg.Store.UpdateAccountState(ctx, b.Ref.TenantID, accountID, StateSuspended, acc.Revision, s.now())
	if err != nil {
		return Account{}, err
	}
	s.invalidateAccount(ctx, b.Ref.TenantID, accountID)
	if err := s.cfg.Store.RevokeAllAccountSessions(ctx, b.Ref.TenantID, accountID); err != nil {
		return Account{}, err
	}
	s.invalidateAccountSessions(ctx, b.Ref.TenantID, accountID)
	if err := s.cfg.Store.RevokeAccountRefreshTokens(ctx, b.Ref.TenantID, accountID, ""); err != nil {
		return Account{}, err
	}
	s.recordEvent(ctx, b.Ref.TenantID, accountID, "account.suspended", "", reason)
	if err := s.notifySessionRevoked(ctx, b.Ref.TenantID, accountID, ""); err != nil {
		return Account{}, err
	}
	return updated, nil
}

// ActivateAccount reactivates a suspended account.
func (s *Service) ActivateAccount(ctx context.Context, authz policy.Authorizer, accountID string) (Account, error) {
	if err := policy.Require(ctx, authz, s.permAccountsManage(), nil); err != nil {
		return Account{}, err
	}
	b, _ := scope.Current(ctx)
	acc, err := s.cfg.Store.GetAccount(ctx, b.Ref.TenantID, accountID)
	if err != nil {
		return Account{}, err
	}
	if acc.State != StateSuspended {
		return Account{}, fmt.Errorf("%w: account is not suspended", ErrInvalid)
	}
	updated, err := s.cfg.Store.UpdateAccountState(ctx, b.Ref.TenantID, accountID, StateActive, acc.Revision, s.now())
	if err != nil {
		return Account{}, err
	}
	s.invalidateAccount(ctx, b.Ref.TenantID, accountID)
	s.recordEvent(ctx, b.Ref.TenantID, accountID, "account.activated", "", b.Principal.ID)
	return updated, nil
}

// ListAccounts returns accounts in the current tenant (optionally filtered by state).
func (s *Service) ListAccounts(ctx context.Context, authz policy.Authorizer, state AccountState) ([]Account, error) {
	if err := policy.Require(ctx, authz, s.permAccountsRead(), nil); err != nil {
		return nil, err
	}
	b, _ := scope.Current(ctx)
	return s.cfg.Store.ListAccounts(ctx, b.Ref.TenantID, state)
}

func validAccountStateFilter(state AccountState) bool {
	switch state {
	case "", StateActive, StatePending, StateSuspended, StateRejected:
		return true
	default:
		return false
	}
}

// ListAccountsPage returns a bounded page of accounts in the current tenant
// ordered by created_at ASC, id ASC. Cursors are bound to the tenant and state
// filter so cross-tenant or cross-filter replay fails closed with ErrInvalid.
func (s *Service) ListAccountsPage(ctx context.Context, authz policy.Authorizer, state AccountState, req paging.PageRequest) (paging.PageResult[Account], error) {
	if s == nil || s.cfg.Store == nil || ctx == nil {
		return paging.PageResult[Account]{}, ErrInvalid
	}
	if err := policy.Require(ctx, authz, s.permAccountsRead(), nil); err != nil {
		return paging.PageResult[Account]{}, err
	}
	b, ok := scope.Current(ctx)
	if !ok {
		return paging.PageResult[Account]{}, scope.ErrDenied
	}
	if !validAccountStateFilter(state) {
		return paging.PageResult[Account]{}, fmt.Errorf("%w: unsupported account state %q", ErrInvalid, state)
	}
	norm, err := (paging.Config{
		DefaultLimit: paging.DefaultLimit,
		MaxLimit:     500,
		MaxOffset:    paging.DefaultMaxOffset,
	}).Normalize(req)
	if err != nil {
		return paging.PageResult[Account]{}, fmt.Errorf("%w: %w", ErrInvalid, err)
	}
	binding := paging.NewBinding().
		Add("module", "identity.accounts").
		Add("tenant", b.Ref.TenantID).
		Add("state", string(state)).
		Digest()
	var after *AccountCursor
	if norm.UsingCursor() {
		cur, err := paging.DecodeCursor[AccountCursor](norm.Cursor, binding, nil, paging.DefaultMaxCursorLength)
		if err != nil {
			return paging.PageResult[Account]{}, fmt.Errorf("%w: %w", ErrInvalid, err)
		}
		if cur.CreatedAt.IsZero() || strings.TrimSpace(cur.ID) == "" || strings.TrimSpace(cur.ID) != cur.ID {
			return paging.PageResult[Account]{}, fmt.Errorf("%w: %w", ErrInvalid, paging.ErrCursorInvalid)
		}
		cur.CreatedAt = cur.CreatedAt.UTC()
		after = &cur
	}
	encode := func(last Account) (string, error) {
		return paging.EncodeCursor(AccountCursor{CreatedAt: last.CreatedAt.UTC(), ID: last.ID}, binding, nil)
	}
	if ps, ok := s.cfg.Store.(AccountPageStore); ok {
		fetched, total, err := ps.ListAccountsPage(ctx, AccountPageQuery{
			TenantID: b.Ref.TenantID,
			State:    state,
			Limit:    norm.FetchLimit(),
			Offset:   norm.Offset,
			After:    after,
		})
		if err != nil {
			return paging.PageResult[Account]{}, err
		}
		for i := range min(len(fetched), norm.Limit) {
			if fetched[i].TenantID != b.Ref.TenantID {
				return paging.PageResult[Account]{}, scope.ErrDenied
			}
		}
		return paging.BuildPage(fetched, total, norm, encode)
	}
	all, err := s.cfg.Store.ListAccounts(ctx, b.Ref.TenantID, state)
	if err != nil {
		return paging.PageResult[Account]{}, err
	}
	var afterFn func(Account) bool
	if after != nil {
		afterFn = func(a Account) bool {
			if !a.CreatedAt.Equal(after.CreatedAt) {
				return a.CreatedAt.After(after.CreatedAt)
			}
			return a.ID > after.ID
		}
	}
	return paging.SlicePage(all, norm, afterFn, encode)
}

// GetAccount loads one account inside tenantID.
func (s *Service) GetAccount(ctx context.Context, tenantID, accountID string) (Account, error) {
	return s.cfg.Store.GetAccount(ctx, tenantID, accountID)
}

// CheckAccountActive verifies that accountID in tenantID currently exists and
// is in StateActive. Suspended, pending, rejected, deleted, or unreadable
// accounts fail closed. Denied account states wrap scope.ErrDenied alongside
// the domain sentinel so callers can distinguish policy denial from backend
// authority outages.
func (s *Service) CheckAccountActive(ctx context.Context, tenantID, accountID string) error {
	if s == nil || s.cfg.Store == nil || ctx == nil {
		return errors.Join(scope.ErrDenied, ErrInvalid)
	}
	if tenantID == "" || strings.TrimSpace(tenantID) != tenantID || accountID == "" || strings.TrimSpace(accountID) != accountID {
		return errors.Join(scope.ErrDenied, ErrInvalid)
	}
	acc, err := s.getAccountCached(ctx, tenantID, accountID, "")
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return errors.Join(scope.ErrDenied, err)
		}
		return err
	}
	if acc.TenantID != tenantID || acc.ID != accountID {
		return scope.ErrDenied
	}
	switch acc.State {
	case StateActive:
		return nil
	case StatePending:
		return errors.Join(scope.ErrDenied, ErrAccountPending)
	default:
		return errors.Join(scope.ErrDenied, ErrAccountSuspended)
	}
}

// WebAuthnSessionVerified checks the persisted authentication method and
// current account/session state without touching idle time or trusting cache.
func (s *Service) WebAuthnSessionVerified(ctx context.Context, tenantID, accountID, sessionID string) (bool, error) {
	if ctx == nil || tenantID == "" || accountID == "" || sessionID == "" {
		return false, ErrInvalid
	}
	sess, err := s.cfg.Store.GetSession(ctx, tenantID, sessionID)
	if errors.Is(err, ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	now := s.now()
	if sess.ID != sessionID || sess.TenantID != tenantID || sess.AccountID != accountID || sess.Revoked || !sess.MFAVerified || !sess.ExpiresAt.After(now) {
		return false, nil
	}
	idle, err := s.effectiveIdleTimeout(ctx, tenantID)
	if err != nil || s.isSessionIdleExpired(sess, now, idle) {
		return false, err
	}
	acc, err := s.cfg.Store.GetAccount(ctx, tenantID, accountID)
	if errors.Is(err, ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if acc.TenantID != tenantID || acc.ID != accountID || acc.State != StateActive || acc.Revision != sess.AccountRevision {
		return false, nil
	}
	store, ok := s.cfg.Store.(SessionAuthenticationStore)
	if !ok {
		return false, nil
	}
	return store.HasSessionAuthentication(ctx, tenantID, sessionID, secid.MethodWebAuthn)
}

// ListSessions lists sessions owned by accountID in tenantID.
func (s *Service) ListSessions(ctx context.Context, tenantID, accountID string) ([]Session, error) {
	return s.cfg.Store.ListSessions(ctx, tenantID, accountID)
}

// RevokeSession revokes one session and notifies OnSessionRevoked if configured.
func (s *Service) RevokeSession(ctx context.Context, tenantID, accountID, sessionID string) error {
	sess, err := s.cfg.Store.GetSession(ctx, tenantID, sessionID)
	if err != nil {
		return err
	}
	if sess.AccountID != accountID {
		return scope.ErrDenied
	}
	if err := s.cfg.Store.RevokeSession(ctx, tenantID, sessionID); err != nil {
		return err
	}
	s.invalidateSession(ctx, tenantID, sessionID, sess.TokenHash)
	s.recordEvent(ctx, tenantID, accountID, "session.revoked", "", sessionID)
	if err := s.notifySessionRevoked(ctx, tenantID, accountID, sessionID); err != nil {
		return err
	}
	return nil
}

// EnrollTOTP starts TOTP enrollment by generating a secret, sealing it with
// EnvelopeEncryptor (when configured), and storing it pending confirmation.
func (s *Service) EnrollTOTP(ctx context.Context, tenantID, accountID, issuer string) (TOTPEnrollment, error) {
	acc, err := s.cfg.Store.GetAccount(ctx, tenantID, accountID)
	if err != nil {
		return TOTPEnrollment{}, err
	}
	if acc.TOTPEnabled {
		return TOTPEnrollment{}, ErrConflict
	}
	accountLabel := acc.Email
	if accountLabel == "" {
		accountLabel = acc.Username
	}
	enr, err := GenerateTOTPSecret(issuer, accountLabel)
	if err != nil {
		return TOTPEnrollment{}, err
	}
	sealed, err := s.sealTOTPSecret(ctx, acc, enr.Secret)
	if err != nil {
		return TOTPEnrollment{}, err
	}
	if err := s.cfg.Store.SetPendingTOTPSecret(ctx, tenantID, accountID, sealed, s.now()); err != nil {
		return TOTPEnrollment{}, err
	}
	return enr, nil
}

// ConfirmTOTP verifies the first live TOTP code, enables TOTP on the account,
// and returns one-time plaintext recovery codes.
func (s *Service) ConfirmTOTP(ctx context.Context, tenantID, accountID, code string) ([]string, error) {
	acc, err := s.cfg.Store.GetAccount(ctx, tenantID, accountID)
	if err != nil {
		return nil, err
	}
	if acc.TOTPEnabled {
		return nil, ErrConflict
	}
	secret, err := s.openTOTPSecret(ctx, acc, acc.PendingTOTPSecretEnc)
	if err != nil {
		return nil, ErrInvalidTOTP
	}
	valid, step := VerifyTOTPCode(secret, code, s.now(), -1)
	if !valid {
		return nil, ErrInvalidTOTP
	}
	plainCodes, hashes, err := GenerateRecoveryCodes(8)
	if err != nil {
		return nil, err
	}
	if err := s.cfg.Store.EnableTOTP(ctx, tenantID, accountID, step, hashes, s.now()); err != nil {
		return nil, err
	}
	s.invalidateAccount(ctx, tenantID, accountID)
	s.recordEvent(ctx, tenantID, accountID, "totp.enrolled", "", "")
	return plainCodes, nil
}

// DisableTOTP verifies the user's password and disables TOTP + recovery codes.
func (s *Service) DisableTOTP(ctx context.Context, tenantID, accountID, password string) error {
	acc, err := s.cfg.Store.GetAccount(ctx, tenantID, accountID)
	if err != nil {
		return err
	}
	ok, err := VerifyPassword(password, acc.PasswordHash)
	if err != nil || !ok {
		return ErrInvalidCredentials
	}
	if err := s.cfg.Store.DisableTOTP(ctx, tenantID, accountID, s.now()); err != nil {
		return err
	}
	s.invalidateAccount(ctx, tenantID, accountID)
	s.recordEvent(ctx, tenantID, accountID, "totp.disabled", "", "")
	return nil
}

// Impersonate mints a short-lived impersonation Access JWT carrying both
// Subject (target) and Actor (current administrator) after verifying
// identity.impersonate permission and recording a mandatory audit entry.
func (s *Service) Impersonate(ctx context.Context, authz policy.Authorizer, targetAccountID, reason string) (string, error) {
	if err := policy.Require(ctx, authz, s.permImpersonate(), nil); err != nil {
		return "", err
	}
	if _, _, delegated := secid.DelegatedKey(ctx); delegated || secid.IsImpersonating(ctx) {
		return "", secid.ErrImpersonationDenied
	}
	b, _ := scope.Current(ctx)
	reason = strings.TrimSpace(reason)
	if reason == "" || targetAccountID == "" || targetAccountID == b.Principal.ID {
		return "", secid.ErrImpersonationDenied
	}
	target, err := s.cfg.Store.GetAccount(ctx, b.Ref.TenantID, targetAccountID)
	if err != nil {
		return "", err
	}
	if target.State != StateActive {
		return "", ErrAccountSuspended
	}
	targetRef := scope.PrincipalRef{Kind: secid.PrincipalUser, ID: target.ID}
	if s.cfg.ImpersonationAudit == nil {
		return "", secid.ErrImpersonationAuditFailed
	}
	impTTL, err := s.resolveDurationSetting(ctx, target.TenantID, SettingKeyImpersonationTTL, false, s.cfg.ImpersonationTTL)
	if err != nil {
		return "", err
	}
	if err := s.cfg.ImpersonationAudit(ctx, b.Principal, targetRef, b.Ref.TenantID, reason); err != nil {
		return "", errors.Join(secid.ErrImpersonationAuditFailed, err)
	}
	actor := b.Principal
	now := s.now()
	tok, err := s.jwt.Sign(ctx, authn.TokenClaims{
		Subject:         target.ID,
		TenantID:        target.TenantID,
		AccountRevision: target.Revision,
		Actor:           &actor,
		AMR:             []string{"impersonated"},
		IssuedAt:        now.Unix(),
		ExpiresAt:       now.Add(impTTL).Unix(),
	})
	if err != nil {
		return "", err
	}
	s.recordEvent(ctx, target.TenantID, target.ID, "impersonation.started", "", "actor="+actor.ID+" reason="+reason)
	return tok, nil
}

// ListSecurityEvents returns recent security events for accountID.
func (s *Service) ListSecurityEvents(ctx context.Context, tenantID, accountID string, limit int) ([]SecurityEvent, error) {
	return s.cfg.Store.ListSecurityEvents(ctx, tenantID, accountID, limit)
}

// CreateExternalAccount creates an account authenticated via an external
// provider (such as modules/identity/oidc) without a local password.
func (s *Service) CreateExternalAccount(ctx context.Context, tenantID, email, username, displayName string) (Account, error) {
	return s.CreateExternalAccountWithOptions(ctx, ExternalAccountRequest{
		TenantID:    tenantID,
		Email:       email,
		Username:    username,
		DisplayName: displayName,
	})
}

// CreateExternalAccountWithOptions creates a passwordless external account with
// optional per-request InitialState and AllowOptionalEmail support.
func (s *Service) CreateExternalAccountWithOptions(ctx context.Context, req ExternalAccountRequest) (Account, error) {
	if ctx == nil || strings.TrimSpace(req.TenantID) == "" {
		return Account{}, ErrInvalid
	}
	normEmail, normUsername, err := validateEmailAndUsername(req.Email, req.Username, s.cfg.AllowOptionalEmail)
	if err != nil {
		return Account{}, err
	}
	state, err := s.resolveInitialState(ctx, strings.TrimSpace(req.TenantID), req.InitialState)
	if err != nil {
		return Account{}, err
	}
	id, err := generateID("usr")
	if err != nil {
		return Account{}, err
	}
	now := s.now()
	acc := Account{
		ID:          id,
		TenantID:    strings.TrimSpace(req.TenantID),
		Email:       normEmail,
		Username:    normUsername,
		DisplayName: strings.TrimSpace(req.DisplayName),
		State:       state,
		Revision:    1,
		CreatedAt:   now,
		UpdatedAt:   now,
	}
	if err := s.cfg.Store.CreateAccount(ctx, acc, s.uniquenessScope(acc.TenantID)); err != nil {
		return Account{}, err
	}
	s.invalidateAccount(ctx, acc.TenantID, acc.ID)
	s.recordEvent(ctx, acc.TenantID, acc.ID, "account.external_registered", "", string(state))
	return acc, nil
}

// IssueTokensForExternalLogin mints session, refresh, and access tokens for an
// active account authenticated via an external identity provider (e.g. OIDC).
func (s *Service) IssueTokensForExternalLogin(ctx context.Context, tenantID, accountID, provider, clientIP, userAgent string) (AuthTokens, error) {
	acc, err := s.cfg.Store.GetAccount(ctx, tenantID, accountID)
	if err != nil {
		return AuthTokens{}, err
	}
	switch acc.State {
	case StatePending:
		return AuthTokens{}, ErrAccountPending
	case StateSuspended, StateRejected:
		return AuthTokens{}, ErrAccountSuspended
	}
	return s.issueSessionAndTokens(ctx, acc, []string{"oidc:" + provider}, false, clientIP, userAgent)
}

// IssueTokensForPasskeyLogin mints an atomic session, refresh token family, and
// short-lived access JWT for an active account authenticated via WebAuthn/Passkey.
func (s *Service) IssueTokensForPasskeyLogin(ctx context.Context, tenantID, accountID string, amr []string, mfaVerified bool, clientIP, userAgent string) (AuthTokens, error) {
	if ctx == nil || strings.TrimSpace(tenantID) == "" || strings.TrimSpace(accountID) == "" {
		return AuthTokens{}, ErrInvalid
	}
	acc, err := s.cfg.Store.GetAccount(ctx, strings.TrimSpace(tenantID), strings.TrimSpace(accountID))
	if err != nil {
		return AuthTokens{}, err
	}
	switch acc.State {
	case StatePending:
		return AuthTokens{}, ErrAccountPending
	case StateSuspended, StateRejected:
		return AuthTokens{}, ErrAccountSuspended
	}
	if len(amr) == 0 {
		amr = []string{secid.MethodWebAuthn}
	}
	return s.issueSessionAndTokens(ctx, acc, append([]string(nil), amr...), mfaVerified, clientIP, userAgent)
}

// SuspendAccountSystem is the privileged internal entry point (used by trusted
// provisioning modules such as modules/scim that enforce their own permission)
// that suspends an account, bumps Revision to invalidate access JWTs, and
// revokes all active sessions and refresh tokens inside the caller's UOW.
// Calling it on an already-suspended account idempotently ensures revocation.
func (s *Service) SuspendAccountSystem(ctx context.Context, tenantID, accountID, reason string) (Account, error) {
	if ctx == nil || strings.TrimSpace(tenantID) == "" || strings.TrimSpace(accountID) == "" {
		return Account{}, ErrInvalid
	}
	tenantID = strings.TrimSpace(tenantID)
	accountID = strings.TrimSpace(accountID)
	acc, err := s.cfg.Store.GetAccount(ctx, tenantID, accountID)
	if err != nil {
		return Account{}, err
	}
	updated := acc
	if acc.State != StateSuspended {
		updated, err = s.cfg.Store.UpdateAccountState(ctx, tenantID, accountID, StateSuspended, acc.Revision, s.now())
		if err != nil {
			return Account{}, err
		}
	}
	s.invalidateAccount(ctx, tenantID, accountID)
	if err := s.cfg.Store.RevokeAllAccountSessions(ctx, tenantID, accountID); err != nil {
		return Account{}, err
	}
	s.invalidateAccountSessions(ctx, tenantID, accountID)
	if err := s.cfg.Store.RevokeAccountRefreshTokens(ctx, tenantID, accountID, ""); err != nil {
		return Account{}, err
	}
	s.recordEvent(ctx, tenantID, accountID, "account.suspended", "", reason)
	if err := s.notifySessionRevoked(ctx, tenantID, accountID, ""); err != nil {
		return Account{}, err
	}
	return updated, nil
}

// ActivateAccountSystem is the privileged internal counterpart to
// SuspendAccountSystem for trusted provisioning modules such as modules/scim.
// It reactivates StateSuspended accounts (idempotent on StateActive) and rejects
// StatePending or StateRejected accounts so approval gates cannot be bypassed.
func (s *Service) ActivateAccountSystem(ctx context.Context, tenantID, accountID string) (Account, error) {
	if ctx == nil || strings.TrimSpace(tenantID) == "" || strings.TrimSpace(accountID) == "" {
		return Account{}, ErrInvalid
	}
	tenantID = strings.TrimSpace(tenantID)
	accountID = strings.TrimSpace(accountID)
	acc, err := s.cfg.Store.GetAccount(ctx, tenantID, accountID)
	if err != nil {
		return Account{}, err
	}
	if acc.State == StateActive {
		return acc, nil
	}
	if acc.State != StateSuspended {
		return Account{}, fmt.Errorf("%w: account is not suspended", ErrInvalid)
	}
	updated, err := s.cfg.Store.UpdateAccountState(ctx, tenantID, accountID, StateActive, acc.Revision, s.now())
	if err != nil {
		return Account{}, err
	}
	s.invalidateAccount(ctx, tenantID, accountID)
	s.recordEvent(ctx, tenantID, accountID, "account.activated", "", "system")
	return updated, nil
}

func (s *Service) totpAAD(acc Account) []byte {
	return []byte("identity:totp:" + acc.TenantID + ":" + acc.ID)
}

func (s *Service) sealTOTPSecret(ctx context.Context, acc Account, secret string) (string, error) {
	if s.cfg.Encryptor == nil {
		return "plain:" + secret, nil
	}
	ct, err := s.cfg.Encryptor.Encrypt(ctx, keyring.PurposeSettingsEncryption, []byte(secret), s.totpAAD(acc))
	if err != nil {
		return "", err
	}
	return "enc:" + string(ct), nil
}

func (s *Service) openTOTPSecret(ctx context.Context, acc Account, sealed string) (string, error) {
	if strings.HasPrefix(sealed, "enc:") {
		if s.cfg.Encryptor == nil {
			return "", ErrInvalid
		}
		plain, err := s.cfg.Encryptor.Decrypt(ctx, keyring.PurposeSettingsEncryption, []byte(strings.TrimPrefix(sealed, "enc:")), s.totpAAD(acc))
		if err != nil {
			return "", err
		}
		return string(plain), nil
	}
	if strings.HasPrefix(sealed, "plain:") {
		return strings.TrimPrefix(sealed, "plain:"), nil
	}
	return "", ErrInvalid
}

func (s *Service) recordEvent(ctx context.Context, tenantID, accountID, kind, clientIP, details string) {
	id, err := generateID("sev")
	if err != nil {
		return
	}
	_ = s.cfg.Store.RecordSecurityEvent(ctx, SecurityEvent{
		ID:        id,
		TenantID:  tenantID,
		AccountID: accountID,
		Kind:      kind,
		ClientIP:  clientIP,
		Details:   details,
		CreatedAt: s.now(),
	})
}

// ImportIdentifiers validates the same identifiers as registration and
// derives the exact deployment lookup key for duplicate detection.
func ImportIdentifiers(store Store, email, name string, optional bool) (string, string, string, error) {
	e, n, err := validateEmailAndUsername(email, name, optional)
	if err != nil {
		return "", "", "", err
	}
	provider, ok := store.(UsernameCaseProvider)
	return e, n, names.Key(n, ok && provider.CaseSensitiveUsername()), nil
}
