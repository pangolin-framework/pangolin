package identity

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/pangolin-framework/pangolin/security/authn"
	secid "github.com/pangolin-framework/pangolin/security/identity"
	"github.com/pangolin-framework/pangolin/security/keyring"
	"github.com/pangolin-framework/pangolin/security/policy"
	"github.com/pangolin-framework/pangolin/security/scope"
)

// Config configures the identity Service.
type Config struct {
	Store           Store
	KeyRing         keyring.KeyRing
	Encryptor       keyring.EnvelopeEncryptor
	Issuer          string
	Audience        string
	Uniqueness      UniquenessMode
	RequireApproval bool
	// RequireTOTP optionally enforces TOTP for a tenant (returns true when MFA is mandatory).
	RequireTOTP        func(ctx context.Context, tenantID string) bool
	AccessTTL          time.Duration
	RefreshTTL         time.Duration
	SessionTTL         time.Duration
	ImpersonationTTL   time.Duration
	PasswordParams     PasswordParams
	Clock              func() time.Time
	ImpersonationAudit func(ctx context.Context, actor, target scope.PrincipalRef, tenantID, reason string) error
	// OnSessionRevoked is an optional hook (for example to disconnect live realtime sessions).
	OnSessionRevoked func(ctx context.Context, tenantID, accountID, sessionID string)
}

// RegisterRequest creates a new account.
type RegisterRequest struct {
	TenantID    string `json:"tenant_id"`
	Email       string `json:"email"`
	Username    string `json:"username,omitempty"`
	DisplayName string `json:"display_name,omitempty"`
	Password    string `json:"password"`
	ClientIP    string `json:"-"`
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
	cfg StoreConfig
	jwt *authn.KeyRingJWT
}

type StoreConfig struct {
	Config
}

// NewService validates cfg and constructs an identity Service.
func NewService(cfg Config) (*Service, error) {
	if cfg.Store == nil || cfg.KeyRing == nil || strings.TrimSpace(cfg.Issuer) == "" || strings.TrimSpace(cfg.Audience) == "" {
		return nil, fmt.Errorf("%w: store, keyring, issuer, and audience are required", ErrInvalid)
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
	if cfg.Clock == nil {
		cfg.Clock = func() time.Time { return time.Now().UTC() }
	}
	cfg.PasswordParams = cfg.PasswordParams.normalized()

	s := &Service{cfg: StoreConfig{Config: cfg}}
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

func (s *Service) now() time.Time { return s.cfg.Clock().UTC() }

func (s *Service) uniquenessScope(tenantID string) string {
	if s.cfg.Uniqueness == UniquenessGlobal {
		return "__global__"
	}
	return tenantID
}

// checkTokenAccountStatus runs on every verified Access JWT so account suspension,
// password changes, and session revocations take effect immediately.
func (s *Service) checkTokenAccountStatus(ctx context.Context, claims authn.TokenClaims) error {
	acc, err := s.cfg.Store.GetAccount(ctx, claims.TenantID, claims.Subject)
	if err != nil || acc.State != StateActive {
		return ErrAccountSuspended
	}
	if claims.AccountRevision > 0 && acc.Revision != claims.AccountRevision {
		return ErrSessionRevoked
	}
	if claims.SessionID != "" {
		sess, err := s.cfg.Store.GetSession(ctx, claims.TenantID, claims.SessionID)
		if err != nil || sess.Revoked || !sess.ExpiresAt.After(s.now()) {
			return ErrSessionRevoked
		}
	}
	return nil
}

// AccessTokenVerifier returns the KeyRingJWT verifier implementing identity.Verifier
// (BearerKind) with real-time account suspension and revision enforcement.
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
	if acc.TOTPEnabled {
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

// VerifySession validates an opaque session token against the store and active account state.
func (s *Service) VerifySession(ctx context.Context, sessionToken string) (Session, Account, error) {
	if ctx == nil || strings.TrimSpace(sessionToken) == "" {
		return Session{}, Account{}, ErrSessionRevoked
	}
	sess, err := s.cfg.Store.GetSessionByTokenHash(ctx, hashOpaqueToken(sessionToken))
	if err != nil || sess.Revoked || !sess.ExpiresAt.After(s.now()) {
		return Session{}, Account{}, ErrSessionRevoked
	}
	acc, err := s.cfg.Store.GetAccount(ctx, sess.TenantID, sess.AccountID)
	if err != nil || acc.State != StateActive {
		return Session{}, Account{}, ErrAccountSuspended
	}
	return sess, acc, nil
}

// Register creates a new user account in StateActive (or StatePending when RequireApproval is true).
func (s *Service) Register(ctx context.Context, req RegisterRequest) (Account, error) {
	if ctx == nil || strings.TrimSpace(req.TenantID) == "" || strings.TrimSpace(req.Email) == "" {
		return Account{}, ErrInvalid
	}
	email := strings.ToLower(strings.TrimSpace(req.Email))
	if !strings.Contains(email, "@") || len(email) > 254 {
		return Account{}, fmt.Errorf("%w: invalid email", ErrInvalid)
	}
	username := strings.TrimSpace(req.Username)
	if username == "" {
		username = email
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
	state := StateActive
	if s.cfg.RequireApproval {
		state = StatePending
	}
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
	s.recordEvent(ctx, acc.TenantID, acc.ID, "account.registered", req.ClientIP, string(state))
	return acc, nil
}

// Login verifies credentials (and TOTP/recovery code if enabled) and issues a
// short-lived Access JWT, stateful Session, and Opaque Refresh Token family.
func (s *Service) Login(ctx context.Context, req LoginRequest) (AuthTokens, error) {
	if ctx == nil || strings.TrimSpace(req.Identifier) == "" || req.Password == "" {
		return AuthTokens{}, ErrInvalidCredentials
	}
	lookupTenant := strings.TrimSpace(req.TenantID)
	if s.cfg.Uniqueness == UniquenessGlobal {
		lookupTenant = ""
	} else if lookupTenant == "" {
		return AuthTokens{}, ErrInvalidCredentials
	}

	acc, err := s.cfg.Store.FindAccountByIdentifier(ctx, lookupTenant, req.Identifier)
	if err != nil {
		return AuthTokens{}, ErrInvalidCredentials
	}
	if req.TenantID != "" && acc.TenantID != strings.TrimSpace(req.TenantID) {
		return AuthTokens{}, ErrInvalidCredentials
	}
	ok, err := VerifyPassword(req.Password, acc.PasswordHash)
	if err != nil || !ok {
		s.recordEvent(ctx, acc.TenantID, acc.ID, "login.failed", req.ClientIP, "invalid_password")
		return AuthTokens{}, ErrInvalidCredentials
	}
	switch acc.State {
	case StatePending:
		s.recordEvent(ctx, acc.TenantID, acc.ID, "login.blocked", req.ClientIP, "account_pending")
		return AuthTokens{}, ErrAccountPending
	case StateSuspended, StateRejected:
		s.recordEvent(ctx, acc.TenantID, acc.ID, "login.blocked", req.ClientIP, string(acc.State))
		return AuthTokens{}, ErrAccountSuspended
	}

	amr := []string{"pwd"}
	totpRequired := acc.TOTPEnabled
	if !totpRequired && s.cfg.RequireTOTP != nil && s.cfg.RequireTOTP(ctx, acc.TenantID) {
		totpRequired = true
	}
	if totpRequired {
		if !acc.TOTPEnabled {
			return AuthTokens{}, ErrTOTPRequired
		}
		if req.TOTPCode == "" && req.RecoveryCode == "" {
			s.recordEvent(ctx, acc.TenantID, acc.ID, "login.totp_required", req.ClientIP, "")
			return AuthTokens{}, ErrTOTPRequired
		}
		if req.TOTPCode != "" {
			secret, err := s.openTOTPSecret(ctx, acc)
			if err != nil {
				return AuthTokens{}, ErrInvalidTOTP
			}
			valid, step := VerifyTOTPCode(secret, req.TOTPCode, s.now(), acc.LastTOTPStep)
			if !valid {
				s.recordEvent(ctx, acc.TenantID, acc.ID, "login.failed", req.ClientIP, "invalid_totp")
				return AuthTokens{}, ErrInvalidTOTP
			}
			_ = s.cfg.Store.UpdateLastTOTPStep(ctx, acc.TenantID, acc.ID, step)
			amr = append(amr, "totp")
		} else {
			consumed, err := s.cfg.Store.ConsumeRecoveryCode(ctx, acc.TenantID, acc.ID, hashOpaqueToken(normalizeRecoveryCode(req.RecoveryCode)), s.now())
			if err != nil || !consumed {
				s.recordEvent(ctx, acc.TenantID, acc.ID, "login.failed", req.ClientIP, "invalid_recovery_code")
				return AuthTokens{}, ErrInvalidTOTP
			}
			amr = append(amr, "recovery")
		}
	}

	return s.issueSessionAndTokens(ctx, acc, amr, req.ClientIP, req.UserAgent)
}

func (s *Service) issueSessionAndTokens(ctx context.Context, acc Account, amr []string, clientIP, userAgent string) (AuthTokens, error) {
	now := s.now()
	sessID, err := generateID("ses")
	if err != nil {
		return AuthTokens{}, err
	}
	sessToken, err := generateOpaqueToken("pgs")
	if err != nil {
		return AuthTokens{}, err
	}
	sess := Session{
		ID:         sessID,
		AccountID:  acc.ID,
		TenantID:   acc.TenantID,
		TokenHash:  hashOpaqueToken(sessToken),
		ClientIP:   clientIP,
		UserAgent:  userAgent,
		ExpiresAt:  now.Add(s.cfg.SessionTTL),
		CreatedAt:  now,
		LastSeenAt: now,
	}
	if err := s.cfg.Store.CreateSession(ctx, sess); err != nil {
		return AuthTokens{}, err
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
		ID:        rtID,
		FamilyID:  familyID,
		AccountID: acc.ID,
		TenantID:  acc.TenantID,
		SessionID: sess.ID,
		TokenHash: hashOpaqueToken(rtPlain),
		ExpiresAt: now.Add(s.cfg.RefreshTTL),
		CreatedAt: now,
	}
	if err := s.cfg.Store.CreateRefreshToken(ctx, rt); err != nil {
		return AuthTokens{}, err
	}

	accessExp := now.Add(s.cfg.AccessTTL)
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
	rt, err := s.cfg.Store.GetRefreshTokenByHash(ctx, hashOpaqueToken(opaqueRefreshToken))
	if err != nil {
		return AuthTokens{}, ErrSessionRevoked
	}
	now := s.now()
	if rt.UsedAt != nil {
		// Replay attack detected: revoke the entire family + session!
		_ = s.cfg.Store.RevokeRefreshFamily(ctx, rt.FamilyID)
		_ = s.cfg.Store.RevokeSession(ctx, rt.TenantID, rt.SessionID)
		s.recordEvent(ctx, rt.TenantID, rt.AccountID, "refresh.replay_detected", clientIP, rt.FamilyID)
		if s.cfg.OnSessionRevoked != nil {
			s.cfg.OnSessionRevoked(ctx, rt.TenantID, rt.AccountID, rt.SessionID)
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
	sess, err := s.cfg.Store.GetSession(ctx, rt.TenantID, rt.SessionID)
	if err != nil || sess.Revoked || !sess.ExpiresAt.After(now) {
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
		ID:        nextID,
		FamilyID:  rt.FamilyID,
		AccountID: rt.AccountID,
		TenantID:  rt.TenantID,
		SessionID: rt.SessionID,
		TokenHash: hashOpaqueToken(nextPlain),
		ExpiresAt: now.Add(s.cfg.RefreshTTL),
		CreatedAt: now,
	}
	rotated, err := s.cfg.Store.MarkRefreshTokenUsedAndInsert(ctx, rt.ID, now, nextRT)
	if err != nil {
		return AuthTokens{}, err
	}
	if !rotated {
		// Concurrent replay race: revoke entire family.
		_ = s.cfg.Store.RevokeRefreshFamily(ctx, rt.FamilyID)
		_ = s.cfg.Store.RevokeSession(ctx, rt.TenantID, rt.SessionID)
		s.recordEvent(ctx, rt.TenantID, rt.AccountID, "refresh.replay_detected", clientIP, rt.FamilyID)
		return AuthTokens{}, ErrRefreshReplay
	}

	accessExp := now.Add(s.cfg.AccessTTL)
	amr := []string{"refresh"}
	if acc.TOTPEnabled {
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
	_ = s.cfg.Store.RevokeOtherSessions(ctx, tenantID, accountID, keepSessionID)
	_ = s.cfg.Store.RevokeAccountRefreshTokens(ctx, tenantID, accountID, keepSessionID)
	s.recordEvent(ctx, tenantID, accountID, "password.changed", clientIP, "")
	if s.cfg.OnSessionRevoked != nil {
		s.cfg.OnSessionRevoked(ctx, tenantID, accountID, "")
	}
	return updated, nil
}

// ApproveAccount moves a pending signup account to StateActive.
func (s *Service) ApproveAccount(ctx context.Context, authz policy.Authorizer, accountID string) (Account, error) {
	if err := policy.Require(ctx, authz, PermissionAccountsManage, nil); err != nil {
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
	s.recordEvent(ctx, b.Ref.TenantID, accountID, "account.approved", "", b.Principal.ID)
	return updated, nil
}

// RejectAccount rejects a pending signup account.
func (s *Service) RejectAccount(ctx context.Context, authz policy.Authorizer, accountID, reason string) (Account, error) {
	if err := policy.Require(ctx, authz, PermissionAccountsManage, nil); err != nil {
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
	s.recordEvent(ctx, b.Ref.TenantID, accountID, "account.rejected", "", reason)
	return updated, nil
}

// SuspendAccount immediately suspends an account, bumps its revision, and
// revokes all active sessions and refresh tokens so suspension takes effect instantly.
func (s *Service) SuspendAccount(ctx context.Context, authz policy.Authorizer, accountID, reason string) (Account, error) {
	if err := policy.Require(ctx, authz, PermissionAccountsManage, nil); err != nil {
		return Account{}, err
	}
	b, _ := scope.Current(ctx)
	acc, err := s.cfg.Store.GetAccount(ctx, b.Ref.TenantID, accountID)
	if err != nil {
		return Account{}, err
	}
	updated, err := s.cfg.Store.UpdateAccountState(ctx, b.Ref.TenantID, accountID, StateSuspended, acc.Revision, s.now())
	if err != nil {
		return Account{}, err
	}
	_ = s.cfg.Store.RevokeAllAccountSessions(ctx, b.Ref.TenantID, accountID)
	_ = s.cfg.Store.RevokeAccountRefreshTokens(ctx, b.Ref.TenantID, accountID, "")
	s.recordEvent(ctx, b.Ref.TenantID, accountID, "account.suspended", "", reason)
	if s.cfg.OnSessionRevoked != nil {
		s.cfg.OnSessionRevoked(ctx, b.Ref.TenantID, accountID, "")
	}
	return updated, nil
}

// ActivateAccount reactivates a suspended account.
func (s *Service) ActivateAccount(ctx context.Context, authz policy.Authorizer, accountID string) (Account, error) {
	if err := policy.Require(ctx, authz, PermissionAccountsManage, nil); err != nil {
		return Account{}, err
	}
	b, _ := scope.Current(ctx)
	acc, err := s.cfg.Store.GetAccount(ctx, b.Ref.TenantID, accountID)
	if err != nil {
		return Account{}, err
	}
	updated, err := s.cfg.Store.UpdateAccountState(ctx, b.Ref.TenantID, accountID, StateActive, acc.Revision, s.now())
	if err != nil {
		return Account{}, err
	}
	s.recordEvent(ctx, b.Ref.TenantID, accountID, "account.activated", "", b.Principal.ID)
	return updated, nil
}

// ListAccounts returns accounts in the current tenant (optionally filtered by state).
func (s *Service) ListAccounts(ctx context.Context, authz policy.Authorizer, state AccountState) ([]Account, error) {
	if err := policy.Require(ctx, authz, PermissionAccountsRead, nil); err != nil {
		return nil, err
	}
	b, _ := scope.Current(ctx)
	return s.cfg.Store.ListAccounts(ctx, b.Ref.TenantID, state)
}

// GetAccount loads one account inside tenantID.
func (s *Service) GetAccount(ctx context.Context, tenantID, accountID string) (Account, error) {
	return s.cfg.Store.GetAccount(ctx, tenantID, accountID)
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
	s.recordEvent(ctx, tenantID, accountID, "session.revoked", "", sessionID)
	if s.cfg.OnSessionRevoked != nil {
		s.cfg.OnSessionRevoked(ctx, tenantID, accountID, sessionID)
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
	enr, err := GenerateTOTPSecret(issuer, acc.Email)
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
	secret, err := s.openTOTPSecret(ctx, acc)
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
	s.recordEvent(ctx, tenantID, accountID, "totp.disabled", "", "")
	return nil
}

// Impersonate mints a short-lived impersonation Access JWT carrying both
// Subject (target) and Actor (current administrator) after verifying
// identity.impersonate permission and recording a mandatory audit entry.
func (s *Service) Impersonate(ctx context.Context, authz policy.Authorizer, targetAccountID, reason string) (string, error) {
	if err := policy.Require(ctx, authz, PermissionImpersonate, nil); err != nil {
		return "", err
	}
	if secid.IsImpersonating(ctx) {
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
	if s.cfg.ImpersonationAudit != nil {
		if err := s.cfg.ImpersonationAudit(ctx, b.Principal, targetRef, b.Ref.TenantID, reason); err != nil {
			return "", errors.Join(secid.ErrImpersonationAuditFailed, err)
		}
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
		ExpiresAt:       now.Add(s.cfg.ImpersonationTTL).Unix(),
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

// CreateExternalAccount creates or binds an account authenticated via an
// external provider (such as modules/identity/oidc) without a local password.
func (s *Service) CreateExternalAccount(ctx context.Context, tenantID, email, username, displayName string) (Account, error) {
	if ctx == nil || strings.TrimSpace(tenantID) == "" || strings.TrimSpace(email) == "" {
		return Account{}, ErrInvalid
	}
	email = strings.ToLower(strings.TrimSpace(email))
	if username == "" {
		username = email
	}
	id, err := generateID("usr")
	if err != nil {
		return Account{}, err
	}
	now := s.now()
	state := StateActive
	if s.cfg.RequireApproval {
		state = StatePending
	}
	acc := Account{
		ID:          id,
		TenantID:    strings.TrimSpace(tenantID),
		Email:       email,
		Username:    username,
		DisplayName: strings.TrimSpace(displayName),
		State:       state,
		Revision:    1,
		CreatedAt:   now,
		UpdatedAt:   now,
	}
	if err := s.cfg.Store.CreateAccount(ctx, acc, s.uniquenessScope(acc.TenantID)); err != nil {
		return Account{}, err
	}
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
	return s.issueSessionAndTokens(ctx, acc, []string{"oidc:" + provider}, clientIP, userAgent)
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

func (s *Service) openTOTPSecret(ctx context.Context, acc Account) (string, error) {
	if strings.HasPrefix(acc.TOTPSecretEnc, "enc:") {
		if s.cfg.Encryptor == nil {
			return "", ErrInvalid
		}
		plain, err := s.cfg.Encryptor.Decrypt(ctx, keyring.PurposeSettingsEncryption, []byte(strings.TrimPrefix(acc.TOTPSecretEnc, "enc:")), s.totpAAD(acc))
		if err != nil {
			return "", err
		}
		return string(plain), nil
	}
	if strings.HasPrefix(acc.TOTPSecretEnc, "plain:") {
		return strings.TrimPrefix(acc.TOTPSecretEnc, "plain:"), nil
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
