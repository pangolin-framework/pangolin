// Package identity implements panGOlin's optional account, login, stateful
// browser session, opaque refresh token rotation with replay family revocation,
// signup approval queue, RFC 6238 TOTP, impersonation, and security event log.
package identity

import (
	"context"
	"errors"
	"time"

	"github.com/pangolin-framework/pangolin/security/policy"
)

var (
	ErrUsernamePolicyMismatch = errors.New("IDENTITY_USERNAME_POLICY_MISMATCH")
	ErrUsernamePolicyInvalid  = errors.New("IDENTITY_USERNAME_POLICY_INVALID")
	ErrInvalid                = errors.New("IDENTITY_INVALID")
	ErrNotFound               = errors.New("IDENTITY_NOT_FOUND")
	ErrConflict               = errors.New("IDENTITY_CONFLICT")
	ErrInvalidCredentials     = errors.New("IDENTITY_INVALID_CREDENTIALS")
	ErrAccountPending         = errors.New("IDENTITY_ACCOUNT_PENDING")
	ErrAccountSuspended       = errors.New("IDENTITY_ACCOUNT_SUSPENDED")
	ErrTOTPRequired           = errors.New("IDENTITY_TOTP_REQUIRED")
	ErrInvalidTOTP            = errors.New("IDENTITY_INVALID_TOTP")
	ErrRefreshReplay          = errors.New("IDENTITY_REFRESH_REPLAY_DETECTED")
	ErrSessionRevoked         = errors.New("IDENTITY_SESSION_REVOKED")
)

// Permission codes declared by modules/identity.
const (
	PermissionAccountsRead   = "identity.accounts.read"
	PermissionAccountsManage = "identity.accounts.manage"
	PermissionImpersonate    = "identity.impersonate"
)

// PermissionCodes allows overriding the default permission codes checked by
// modules/identity Service methods. Zero-value fields fall back to the default
// package constants.
type PermissionCodes struct {
	AccountsRead   string
	AccountsManage string
	Impersonate    string
}

// TTLPolicy configures dynamic token and session lifetimes returned by
// Config.TTLResolver. Zero-value fields fall back to the static Config TTLs.
// IdleTimeout, when positive, uses an exclusive sliding deadline
// (rejected when now >= LastSeenAt + IdleTimeout).
type TTLPolicy struct {
	AccessTTL   time.Duration
	RefreshTTL  time.Duration
	SessionTTL  time.Duration
	IdleTimeout time.Duration
}

// ExternalAccountRequest creates a passwordless account authenticated via an
// external identity provider (such as modules/identity/oidc).
type ExternalAccountRequest struct {
	TenantID     string       `json:"tenant_id"`
	Email        string       `json:"email,omitempty"`
	Username     string       `json:"username,omitempty"`
	DisplayName  string       `json:"display_name,omitempty"`
	InitialState AccountState `json:"initial_state,omitempty"`
}

// RegisterPermissions declares all modules/identity permissions in a policy.DefinitionBuilder.
func RegisterPermissions(b *policy.DefinitionBuilder) error {
	if b == nil {
		return ErrInvalid
	}
	b.AddGroup(policy.PermissionGroup{
		Name:        "identity",
		DisplayName: "Identity & Accounts",
		Description: "Manage accounts, pending signup approvals, and administrator impersonation.",
	})
	b.Add(policy.PermissionDefinition{Code: PermissionAccountsRead, Group: "identity", DisplayName: "Read Accounts"})
	b.Add(policy.PermissionDefinition{Code: PermissionAccountsManage, Group: "identity", Parent: PermissionAccountsRead, DisplayName: "Manage Accounts"})
	b.Add(policy.PermissionDefinition{Code: PermissionImpersonate, Group: "identity", Parent: PermissionAccountsManage, DisplayName: "Impersonate Accounts"})
	return nil
}

// AccountState models the lifecycle state of a user account.
type AccountState string

const (
	StateActive    AccountState = "active"
	StatePending   AccountState = "pending"
	StateSuspended AccountState = "suspended"
	StateRejected  AccountState = "rejected"
)

// UniquenessMode controls whether username/email uniqueness is enforced per
// tenant or globally across the deployment.
type UniquenessMode string

const (
	UniquenessPerTenant UniquenessMode = "per_tenant"
	UniquenessGlobal    UniquenessMode = "global"
)

// Account represents one user account. Secrets (PasswordHash, TOTPSecretEnc)
// are never emitted in JSON responses.
type Account struct {
	ID                   string       `json:"id"`
	TenantID             string       `json:"tenant_id"`
	Email                string       `json:"email"`
	Username             string       `json:"username"`
	DisplayName          string       `json:"display_name,omitempty"`
	PasswordHash         string       `json:"-"`
	State                AccountState `json:"state"`
	Revision             int64        `json:"revision"`
	TOTPEnabled          bool         `json:"totp_enabled"`
	TOTPSecretEnc        string       `json:"-"`
	PendingTOTPSecretEnc string       `json:"-"`
	LastTOTPStep         int64        `json:"-"`
	CreatedAt            time.Time    `json:"created_at"`
	UpdatedAt            time.Time    `json:"updated_at"`
}

// Session represents a stateful browser/API login session.
type Session struct {
	ID              string    `json:"id"`
	AccountID       string    `json:"account_id"`
	TenantID        string    `json:"tenant_id"`
	AccountRevision int64     `json:"account_revision,omitempty"`
	TokenHash       string    `json:"-"`
	ClientIP        string    `json:"client_ip,omitempty"`
	UserAgent       string    `json:"user_agent,omitempty"`
	Revoked         bool      `json:"revoked"`
	MFAVerified     bool      `json:"mfa_verified"`
	ExpiresAt       time.Time `json:"expires_at"`
	CreatedAt       time.Time `json:"created_at"`
	LastSeenAt      time.Time `json:"last_seen_at"`
}

// RefreshToken tracks one opaque refresh token inside a rotation family.
type RefreshToken struct {
	ID              string     `json:"id"`
	FamilyID        string     `json:"family_id"`
	AccountID       string     `json:"account_id"`
	TenantID        string     `json:"tenant_id"`
	SessionID       string     `json:"session_id"`
	AccountRevision int64      `json:"account_revision,omitempty"`
	TokenHash       string     `json:"-"`
	UsedAt          *time.Time `json:"used_at,omitempty"`
	Revoked         bool       `json:"revoked"`
	ExpiresAt       time.Time  `json:"expires_at"`
	CreatedAt       time.Time  `json:"created_at"`
}

// ValidateInitialRefreshToken checks that a fresh token belongs to this
// session and the same principal revision before either row is persisted.
func (s Session) ValidateInitialRefreshToken(rt RefreshToken) error {
	if s.ID == "" || s.TenantID == "" || s.AccountID == "" || s.TokenHash == "" || s.Revoked ||
		rt.ID == "" || rt.FamilyID == "" || rt.TokenHash == "" || rt.UsedAt != nil || rt.Revoked ||
		s.ID != rt.SessionID || s.TenantID != rt.TenantID || s.AccountID != rt.AccountID || s.AccountRevision != rt.AccountRevision {
		return ErrInvalid
	}
	return nil
}

// SecurityEvent records a non-secret authentication or account lifecycle event.
type SecurityEvent struct {
	ID        string    `json:"id"`
	TenantID  string    `json:"tenant_id"`
	AccountID string    `json:"account_id,omitempty"`
	Kind      string    `json:"kind"`
	ClientIP  string    `json:"client_ip,omitempty"`
	Details   string    `json:"details,omitempty"`
	CreatedAt time.Time `json:"created_at"`
}

// UsernameCaseProvider advertises the fixed comparison mode of a Store.
// Custom stores without this capability support only the default mode.
type UsernameCaseProvider interface {
	CaseSensitiveUsername() bool
}

// SessionAuthenticationStore records verified methods atomically with login.
// A store must implement this port to issue sessions with method evidence.
type SessionAuthenticationStore interface {
	CreateAuthenticatedSession(ctx context.Context, sess Session, rt RefreshToken, method string) error
	HasSessionAuthentication(ctx context.Context, tenantID, sessionID, method string) (bool, error)
}

// Store is the driver-neutral persistence Port for modules/identity.
type Store interface {
	CreateAccount(ctx context.Context, acc Account, uniqueScope string) error
	GetAccount(ctx context.Context, tenantID, accountID string) (Account, error)
	FindAccountByIdentifier(ctx context.Context, tenantID, identifier string) (Account, error)
	ListAccounts(ctx context.Context, tenantID string, state AccountState) ([]Account, error)
	UpdateAccountState(ctx context.Context, tenantID, accountID string, state AccountState, expectedRev int64, now time.Time) (Account, error)
	UpdateAccountPassword(ctx context.Context, tenantID, accountID, passwordHash string, expectedRev int64, now time.Time) (Account, error)
	UpdateAccountProfile(ctx context.Context, tenantID, accountID, displayName string, email *string, uniqueScope string, expectedRev int64, now time.Time) (Account, error)
	DeleteAccount(ctx context.Context, tenantID, accountID string) error

	SetPendingTOTPSecret(ctx context.Context, tenantID, accountID, secretEnc string, now time.Time) error
	EnableTOTP(ctx context.Context, tenantID, accountID string, step int64, recoveryHashes []string, now time.Time) error
	DisableTOTP(ctx context.Context, tenantID, accountID string, now time.Time) error
	UpdateLastTOTPStep(ctx context.Context, tenantID, accountID string, step int64) error
	ConsumeRecoveryCode(ctx context.Context, tenantID, accountID, codeHash string, now time.Time) (bool, error)

	// CreateSessionWithRefreshToken inserts both records atomically. SQL
	// stores join the caller's writable UOW or own a single local transaction.
	CreateSessionWithRefreshToken(ctx context.Context, sess Session, rt RefreshToken) error
	CreateSession(ctx context.Context, sess Session) error
	GetSession(ctx context.Context, tenantID, sessionID string) (Session, error)
	GetSessionByTokenHash(ctx context.Context, tokenHash string) (Session, error)
	ListSessions(ctx context.Context, tenantID, accountID string) ([]Session, error)
	TouchSession(ctx context.Context, tenantID, sessionID string, lastSeenAt time.Time) error
	RevokeSession(ctx context.Context, tenantID, sessionID string) error
	RevokeOtherSessions(ctx context.Context, tenantID, accountID, keepSessionID string) error
	RevokeAllAccountSessions(ctx context.Context, tenantID, accountID string) error

	CreateRefreshToken(ctx context.Context, rt RefreshToken) error
	GetRefreshTokenByHash(ctx context.Context, tokenHash string) (RefreshToken, error)
	MarkRefreshTokenUsedAndInsert(ctx context.Context, oldID string, usedAt time.Time, next RefreshToken) (bool, error)
	RevokeRefreshFamily(ctx context.Context, familyID string) error
	RevokeAccountRefreshTokens(ctx context.Context, tenantID, accountID, keepSessionID string) error

	RecordSecurityEvent(ctx context.Context, evt SecurityEvent) error
	ListSecurityEvents(ctx context.Context, tenantID, accountID string, limit int) ([]SecurityEvent, error)
}

// AccountCursor identifies the last account returned in created_at ASC, id ASC order.
type AccountCursor struct {
	CreatedAt time.Time `json:"created_at"`
	ID        string    `json:"id"`
}

// AccountPageQuery specifies a bounded database-level page query for tenant accounts.
type AccountPageQuery struct {
	TenantID string
	State    AccountState
	Limit    int
	Offset   int
	After    *AccountCursor
}

// AccountPageStore is optionally implemented by Store backends that paginate
// accounts directly in the database. Existing custom Store implementations keep
// compiling unchanged; Service.ListAccountsPage falls back to ListAccounts +
// in-memory slicing when absent.
type AccountPageStore interface {
	ListAccountsPage(ctx context.Context, q AccountPageQuery) ([]Account, int64, error)
}
