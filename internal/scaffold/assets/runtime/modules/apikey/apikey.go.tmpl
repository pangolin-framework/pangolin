// Package apikey implements panGOlin's optional API Key authentication,
// lifecycle, and authorization module using only the Go standard library.
//
// Keys declare an explicit persisted AuthorityMode:
//   - AuthorityModeIndependentService: independent system-to-system service
//     credentials bounded by their issued permission ceiling, optional
//     explicit restrictions, and optional positive service policy.
//   - AuthorityModeCreatorBound: user- or principal-delegated keys whose every
//     verification, authorization, rotation, and worker revalidation is bounded
//     by the intersection of key validity, key ceiling, optional restrictions,
//     and the persisted creator's live liveness, scope admission, and current
//     effective permissions.
//
// Both modes support zero-downtime secret rotation with grace periods, instant
// revocation (with a disconnect hook for active realtime sessions), expiration
// notifications, and trusted internal worker revalidation with transactional
// row-lock serialization.
package apikey

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"

	kcache "github.com/pangolin-framework/pangolin/kernel/cache"
	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/modules/internal/authcache"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	secid "github.com/pangolin-framework/pangolin/security/identity"
	"github.com/pangolin-framework/pangolin/security/policy"
	"github.com/pangolin-framework/pangolin/security/scope"
)

var (
	ErrInvalid                  = errors.New("APIKEY_INVALID")
	ErrNotFound                 = errors.New("APIKEY_NOT_FOUND")
	ErrConflict                 = errors.New("APIKEY_CONFLICT")
	ErrRevoked                  = errors.New("APIKEY_REVOKED")
	ErrExpired                  = errors.New("APIKEY_EXPIRED")
	ErrPermissionEscalation     = errors.New("APIKEY_PERMISSION_ESCALATION")
	ErrCreatorAuthorityRequired = errors.New("APIKEY_CREATOR_AUTHORITY_REQUIRED")
	ErrAuthorityUnavailable     = errors.New("APIKEY_AUTHORITY_UNAVAILABLE")
	ErrCreatorInactive          = errors.New("APIKEY_CREATOR_INACTIVE")
	ErrModeUnsupported          = errors.New("APIKEY_MODE_UNSUPPORTED")
)

// AuthorityMode declares how an API Key derives its runtime authorization.
type AuthorityMode string

const (
	// AuthorityModeIndependentService marks a standalone service-to-service
	// credential bounded by key validity, key permission ceiling, optional
	// explicit restrictions, and optional positive ServicePolicy.
	AuthorityModeIndependentService AuthorityMode = "independent_service"
	// AuthorityModeCreatorBound marks a key whose every use requires the
	// persisted creator to remain active, admitted to the key's scope, and
	// currently authorized for the requested permission, intersected with the
	// key's ceiling and optional restrictions.
	AuthorityModeCreatorBound AuthorityMode = "creator_bound"
)

// Valid reports whether m is a supported API Key authority mode.
func (m AuthorityMode) Valid() bool {
	return m == AuthorityModeIndependentService || m == AuthorityModeCreatorBound
}

const (
	PermissionRead   = "apikeys.read"
	PermissionManage = "apikeys.manage"

	// DefaultPrefix is the default literal API Key prefix in the standard
	// <prefix><random> wire format.
	DefaultPrefix = "pgak_"
	// MinPrefixLength and MaxPrefixLength bound custom API Key prefixes.
	// Keeping prefixes <= 32 characters guarantees APIKey.Prefix (<prefix><8-char hint>)
	// fits within MySQL VARCHAR(64) without schema changes.
	MinPrefixLength = 1
	MaxPrefixLength = 32

	// DefaultSecretLength is the default number of random Base62 characters
	// generated after the prefix (190.5 bits total; 142.9 bits unexposed after DisplayHintLength).
	DefaultSecretLength = 32
	// MinSecretLength enforces >= 128 bits of unexposed entropy after DisplayHintLength
	// ((30 - 8) * log2(62) = 131.0 bits >= 128 bits).
	MinSecretLength = 30
	// MaxSecretLength caps the random body length to prevent oversized headers and DoS.
	MaxSecretLength = 128

	// DisplayHintLength is the number of leading characters of the random Base62 body
	// appended to the configured prefix to form the non-secret APIKey.Prefix display hint.
	DisplayHintLength = 8
)

const base62Alphabet = "0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz"

// ValidatePrefix validates an API Key literal prefix.
// Prefixes must be 1..32 ASCII characters, start with an alphanumeric character
// [A-Za-z0-9], and contain only [A-Za-z0-9_-].
func ValidatePrefix(prefix string) error {
	if len(prefix) < MinPrefixLength || len(prefix) > MaxPrefixLength {
		return fmt.Errorf("%w: prefix length must be between %d and %d", ErrInvalid, MinPrefixLength, MaxPrefixLength)
	}
	if !isASCIIAlphaNum(prefix[0]) {
		return fmt.Errorf("%w: prefix must start with an ASCII letter or digit", ErrInvalid)
	}
	for i := 1; i < len(prefix); i++ {
		c := prefix[i]
		if !isASCIIAlphaNum(c) && c != '_' && c != '-' {
			return fmt.Errorf("%w: prefix contains invalid character %q", ErrInvalid, c)
		}
	}
	return nil
}

func isASCIIAlphaNum(c byte) bool {
	return (c >= '0' && c <= '9') || (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z')
}

// ValidateSecretLength validates the length of the random Base62 secret body.
func ValidateSecretLength(length int) error {
	if length < MinSecretLength || length > MaxSecretLength {
		return fmt.Errorf("%w: secret length must be between %d and %d", ErrInvalid, MinSecretLength, MaxSecretLength)
	}
	return nil
}

// RegisterPermissions declares modules/apikey permissions in policy.DefinitionBuilder.
func RegisterPermissions(b *policy.DefinitionBuilder) error {
	if b == nil {
		return ErrInvalid
	}
	b.AddGroup(policy.PermissionGroup{
		Name:        "apikeys",
		DisplayName: "API Keys",
		Description: "Create, rotate, and revoke system-to-system API keys.",
	})
	b.Add(policy.PermissionDefinition{Code: PermissionRead, Group: "apikeys", DisplayName: "Read API Keys"})
	b.Add(policy.PermissionDefinition{Code: PermissionManage, Group: "apikeys", Parent: PermissionRead, DisplayName: "Manage API Keys"})
	return nil
}

// PermissionCodes optionally overrides the default modules/apikey permission
// codes checked by Service methods. Zero-value fields fall back to package defaults.
type PermissionCodes struct {
	Read   string
	Manage string
}

// APIKey stores non-secret API Key metadata and secret hashes. Plaintext key
// material is returned ONCE on Create or Rotate and is never stored.
type APIKey struct {
	ID               string               `json:"id"`
	Scope            scope.ScopeRef       `json:"scope"`
	Name             string               `json:"name"`
	Prefix           string               `json:"prefix"`
	SecretHash       string               `json:"-"`
	PrevSecretHash   string               `json:"-"`
	PrevExpiresAt    *time.Time           `json:"prev_expires_at,omitempty"`
	Creator          scope.PrincipalRef   `json:"creator"`
	AuthorityMode    AuthorityMode        `json:"authority_mode"`
	Permissions      []string             `json:"permissions"`
	ScopePolicy      secid.KeyScopePolicy `json:"scope_policy,omitempty"`
	AllowedScopes    []scope.ScopeRef     `json:"allowed_scopes,omitempty"`
	ExpiresAt        *time.Time           `json:"expires_at,omitempty"`
	ExpiryNotifiedAt *time.Time           `json:"expiry_notified_at,omitempty"`
	RevokedAt        *time.Time           `json:"revoked_at,omitempty"`
	RevokeReason     string               `json:"revoke_reason,omitempty"`
	LastUsedAt       *time.Time           `json:"last_used_at,omitempty"`
	CreatedAt        time.Time            `json:"created_at"`
	UpdatedAt        time.Time            `json:"updated_at"`
}

// PrincipalRef returns the canonical service PrincipalRef for this API key.
func (k APIKey) PrincipalRef() scope.PrincipalRef {
	return scope.PrincipalRef{Kind: secid.PrincipalService, ID: "apikey:" + k.ID}
}

func (k APIKey) effectiveScopePolicy() secid.KeyScopePolicy {
	if k.ScopePolicy == "" {
		return secid.ScopePolicyExact
	}
	return k.ScopePolicy
}

// KeyPrincipalID extracts the API key ID from a canonical API key service
// PrincipalRef ("service", "apikey:<id>").
func KeyPrincipalID(p scope.PrincipalRef) (string, bool) {
	if p.Kind != secid.PrincipalService || !strings.HasPrefix(p.ID, "apikey:") {
		return "", false
	}
	id := strings.TrimPrefix(p.ID, "apikey:")
	if id == "" || strings.TrimSpace(id) != id {
		return "", false
	}
	return id, true
}

// PrincipalLivenessChecker verifies whether a creator principal (user or
// service) is currently active (not suspended, pending, rejected, or deleted).
// Unsupported principal kinds MUST fail closed.
type PrincipalLivenessChecker interface {
	CheckActive(ctx context.Context, tenantID string, principal scope.PrincipalRef) error
}

// PrincipalLivenessFunc adapts a function to PrincipalLivenessChecker.
type PrincipalLivenessFunc func(ctx context.Context, tenantID string, principal scope.PrincipalRef) error

func (f PrincipalLivenessFunc) CheckActive(ctx context.Context, tenantID string, principal scope.PrincipalRef) error {
	if f == nil {
		return ErrCreatorAuthorityRequired
	}
	return f(ctx, tenantID, principal)
}

// CreatorAuthority evaluates a persisted key creator's live liveness, current
// scope admission, and current effective permissions without mutating context
// identity or forging user login/impersonation.
type CreatorAuthority interface {
	CheckCreator(ctx context.Context, target scope.ScopeRef, creator scope.PrincipalRef) (revision string, err error)
	// AuthorizeCreator performs a single liveness + membership check and verifies
	// that creator currently holds every permission in permissions, returning the
	// confirmed authority revision on success.
	AuthorizeCreator(ctx context.Context, target scope.ScopeRef, creator scope.PrincipalRef, permissions ...string) (revision string, err error)
}

// CreatorAuthorityConfig wires the mandatory live authority providers for
// AuthorityModeCreatorBound. All three providers are required; missing any
// provider fails closed at construction.
type CreatorAuthorityConfig struct {
	Liveness    PrincipalLivenessChecker
	Membership  scope.MembershipChecker
	Permissions policy.PrincipalAuthorizer
}

type standardCreatorAuthority struct {
	liveness    PrincipalLivenessChecker
	membership  scope.MembershipChecker
	permissions policy.PrincipalAuthorizer
}

// NewCreatorAuthority constructs a fail-closed CreatorAuthority backed by live
// principal liveness, scope membership, and principal permission providers.
func NewCreatorAuthority(cfg CreatorAuthorityConfig) (CreatorAuthority, error) {
	if cfg.Liveness == nil || cfg.Membership == nil || cfg.Permissions == nil {
		return nil, ErrCreatorAuthorityRequired
	}
	return &standardCreatorAuthority{
		liveness:    cfg.Liveness,
		membership:  cfg.Membership,
		permissions: cfg.Permissions,
	}, nil
}

type membershipDeniedError struct {
	err error
}

func (e membershipDeniedError) Error() string { return e.err.Error() }
func (e membershipDeniedError) Unwrap() error { return e.err }

func joinUnique(err error, sentinels ...error) error {
	errs := make([]error, 0, len(sentinels)+1)
	for _, s := range sentinels {
		if s != nil && !errors.Is(err, s) {
			errs = append(errs, s)
		}
	}
	if err != nil {
		errs = append(errs, err)
	}
	if len(errs) == 1 {
		return errs[0]
	}
	return errors.Join(errs...)
}

func classifyAuthorityError(err error, deniedExtra error) error {
	if errors.Is(err, ErrAuthorityUnavailable) || errors.Is(err, scope.ErrAuthorityUnavailable) {
		return joinUnique(err, ErrAuthorityUnavailable, scope.ErrAuthorityUnavailable)
	}
	if errors.Is(err, ErrCreatorInactive) || errors.Is(err, scope.ErrDenied) || errors.Is(err, scope.ErrKindUnsupported) {
		return joinUnique(err, scope.ErrDenied, deniedExtra)
	}
	return joinUnique(err, ErrAuthorityUnavailable, scope.ErrAuthorityUnavailable)
}

func (c *standardCreatorAuthority) CheckCreator(ctx context.Context, target scope.ScopeRef, creator scope.PrincipalRef) (string, error) {
	if c == nil || ctx == nil || scope.Validate(target) != nil {
		return "", scope.ErrDenied
	}
	if creator.ID == "" || strings.TrimSpace(creator.ID) != creator.ID || (creator.Kind != secid.PrincipalUser && creator.Kind != secid.PrincipalService) {
		return "", scope.ErrDenied
	}
	// Prevent recursive creator chains through API key principals.
	if _, isKey := KeyPrincipalID(creator); isKey {
		return "", scope.ErrDenied
	}
	if err := c.liveness.CheckActive(ctx, target.TenantID, creator); err != nil {
		return "", classifyAuthorityError(err, ErrCreatorInactive)
	}
	rev, err := c.membership.CheckMembership(ctx, creator, target)
	if err != nil {
		classified := classifyAuthorityError(err, nil)
		if errors.Is(classified, scope.ErrDenied) {
			return "", membershipDeniedError{err: classified}
		}
		return "", classified
	}
	if strings.TrimSpace(rev) == "" {
		return "", errors.Join(ErrAuthorityUnavailable, scope.ErrAuthorityUnavailable)
	}
	return rev, nil
}

func (c *standardCreatorAuthority) AuthorizeCreator(ctx context.Context, target scope.ScopeRef, creator scope.PrincipalRef, permissions ...string) (string, error) {
	if len(permissions) == 0 {
		return "", scope.ErrDenied
	}
	for _, perm := range permissions {
		if perm == "" || strings.TrimSpace(perm) != perm {
			return "", scope.ErrDenied
		}
	}
	rev, err := c.CheckCreator(ctx, target, creator)
	if err != nil {
		return "", err
	}
	for _, perm := range permissions {
		if err := c.permissions.AuthorizePrincipal(ctx, target, creator, perm); err != nil {
			if errors.Is(err, scope.ErrDenied) {
				return "", err
			}
			return "", joinUnique(err, ErrAuthorityUnavailable, scope.ErrAuthorityUnavailable)
		}
	}
	return rev, nil
}

// Store is the driver-neutral persistence Port for modules/apikey.
type Store interface {
	Create(ctx context.Context, key APIKey) error
	Get(ctx context.Context, target scope.ScopeRef, keyID string) (APIKey, error)
	// GetForShare loads keyID inside an active ReadWrite UOW transaction while
	// acquiring a shared row lock (FOR SHARE on PostgreSQL/MySQL; writer
	// serialization on SQLite) so concurrent revocations serialize strictly
	// with sensitive final writes.
	GetForShare(ctx context.Context, target scope.ScopeRef, keyID string) (APIKey, error)
	FindBySecretHash(ctx context.Context, secretHash string) (APIKey, error)
	List(ctx context.Context, target scope.ScopeRef) ([]APIKey, error)
	ListByCreator(ctx context.Context, target scope.ScopeRef, creator scope.PrincipalRef) ([]APIKey, error)
	// ListPage returns at most q.Limit keys of target ordered by created_at
	// DESC, id ASC, strictly after q.After when set and skipping q.Offset,
	// filtered by q.Status (evaluated at q.Now), q.Mode and q.Creator, plus
	// the total count of matching keys ignoring q.After and q.Offset.
	// Implementations MUST page in the database, never load every key.
	ListPage(ctx context.Context, target scope.ScopeRef, q PageQuery) ([]APIKey, int64, error)
	Rotate(ctx context.Context, target scope.ScopeRef, keyID, expectedSecretHash, newPrefix, newSecretHash, prevSecretHash string, prevExpiresAt *time.Time, now time.Time) (APIKey, error)
	Revoke(ctx context.Context, target scope.ScopeRef, keyID string, at time.Time) error
	RevokeWithReason(ctx context.Context, target scope.ScopeRef, keyID, reason string, at time.Time) error
	TouchLastUsed(ctx context.Context, target scope.ScopeRef, keyID string, at time.Time) error
	ListExpiringUnnotified(ctx context.Context, target scope.ScopeRef, now, cutoff time.Time) ([]APIKey, error)
	MarkExpiryNotified(ctx context.Context, target scope.ScopeRef, keyID string, at time.Time) error
}

type expiryNotificationReleaser interface {
	ReleaseExpiryNotificationClaim(ctx context.Context, target scope.ScopeRef, keyID string, claimedAt time.Time) error
}

// CreatorRevoker is an optional Store extension that atomically revokes every
// unrevoked creator_bound API key owned by a user inside a tenant (used during
// immediate account deprovisioning such as SCIM deactivation).
type CreatorRevoker interface {
	RevokeCreatorBoundByUser(ctx context.Context, tenantID, userID, reason string, at time.Time) ([]APIKey, error)
}

// RevokeCreatorBoundByUser revokes all active creator_bound API keys created
// by userID in tenantID, invalidates their caches, and fires OnRevoked hooks.
// Intended for trusted internal provisioning paths (such as modules/scim).
func (s *Service) RevokeCreatorBoundByUser(ctx context.Context, tenantID, userID, reason string) (int, error) {
	if s == nil || s.cfg.Store == nil || ctx == nil || strings.TrimSpace(tenantID) == "" || strings.TrimSpace(userID) == "" {
		return 0, ErrInvalid
	}
	revoker, ok := s.cfg.Store.(CreatorRevoker)
	if !ok {
		return 0, ErrInvalid
	}
	tenantID = strings.TrimSpace(tenantID)
	userID = strings.TrimSpace(userID)
	revoked, err := revoker.RevokeCreatorBoundByUser(ctx, tenantID, userID, strings.TrimSpace(reason), s.now())
	if err != nil {
		return 0, err
	}
	for _, k := range revoked {
		s.invalidateKey(ctx, k.Scope, k.ID, k.SecretHash, k.PrevSecretHash)
		if s.cfg.OnRevoked != nil {
			if err := uow.AfterCommit(ctx, func(c context.Context) error { s.cfg.OnRevoked(c, k.Scope, k.ID); return nil }); err != nil {
				return 0, err
			}
		}
	}
	return len(revoked), nil
}

// Config configures the API Key Service.
type Config struct {
	// CreatorAsPrincipal attributes creator-bound actions to their live creator.
	CreatorAsPrincipal bool
	Store              Store
	Clock              clock.Clock
	// DefaultMode is REQUIRED and selects the default AuthorityMode applied
	// when CreateRequest.Mode is empty.
	DefaultMode AuthorityMode
	// AllowedModes optionally permits multiple authority modes on the same
	// Service (for example both independent_service and creator_bound). When
	// empty, it defaults to [DefaultMode]. DefaultMode must be included.
	AllowedModes []AuthorityMode
	// CreatorAuthority is REQUIRED whenever AuthorityModeCreatorBound is
	// enabled in AllowedModes (or DefaultMode). Missing it fails closed at
	// NewService construction.
	CreatorAuthority CreatorAuthority
	// DefaultPrefix sets the API Key literal prefix used when Settings is nil
	// (defaults to DefaultPrefix = "pgak_").
	DefaultPrefix string
	// DefaultSecretLength sets the Base62 random body length used when Settings
	// is nil (defaults to DefaultSecretLength = 32).
	DefaultSecretLength int
	// Settings optionally resolves tenant/scope/global/config prefix and secret
	// length through platform/settings (register apikey.SettingDefinitions in
	// settings.Service). When set, resolution failures fail closed.
	Settings SettingsResolver
	// AllowEmptyName permits creating API keys with an empty Name/label (defaults to false).
	AllowEmptyName bool
	// Ancestry optionally enables ScopePolicySubtree and ScopePolicyAllowlist
	// evaluation for parent-owned API keys across custom/parallel hierarchies.
	Ancestry scope.Ancestry
	// Permissions optionally overrides PermissionRead and PermissionManage.
	Permissions *PermissionCodes
	// OnRevoked is called immediately upon Revoke (e.g. to disconnect active realtime sessions).
	OnRevoked func(ctx context.Context, target scope.ScopeRef, keyID string)
	// OnExpiring is called by NotifyExpiring for each key nearing expiration.
	OnExpiring func(ctx context.Context, key APIKey) error
	// Cache optionally injects a shared kernel/cache.Store (default Nop).
	Cache kcache.Store
	// CacheTTL sets the TTL for cached API key metadata (default 30s).
	CacheTTL time.Duration
	// CacheEpochTTL optionally overrides the TTL for API key version-stamp
	// epoch keys (0 defaults to max(CacheTTL*4, 5m); negative returns ErrInvalid).
	CacheEpochTTL time.Duration
	// NegativeCacheTTL optionally overrides the negative cache TTL for
	// ErrNotFound lookups (0 defaults to min(CacheTTL, 5s); negative returns ErrInvalid).
	NegativeCacheTTL time.Duration
	// LastUsedTouchInterval throttles TouchLastUsed DB writes in Verify
	// (default 30s; negative disables throttling and writes on every Verify).
	LastUsedTouchInterval time.Duration
}

// Service manages API Key issuance, bounded permissions, zero-downtime
// rotation, instant revocation, expiration notifications, verification,
// authorization, and trusted worker revalidation.
type Service struct {
	cacheGuard authcache.Guard
	cfg        Config
}

// NewService constructs an API Key Service.
func NewService(cfg Config) (*Service, error) {
	if cfg.Store == nil || !cfg.DefaultMode.Valid() {
		return nil, ErrInvalid
	}
	if len(cfg.AllowedModes) == 0 {
		cfg.AllowedModes = []AuthorityMode{cfg.DefaultMode}
	} else {
		dedup := make([]AuthorityMode, 0, len(cfg.AllowedModes))
		for _, m := range cfg.AllowedModes {
			if !m.Valid() {
				return nil, fmt.Errorf("%w: unsupported authority mode %q", ErrInvalid, m)
			}
			if !slices.Contains(dedup, m) {
				dedup = append(dedup, m)
			}
		}
		if !slices.Contains(dedup, cfg.DefaultMode) {
			return nil, fmt.Errorf("%w: default mode %q must be in allowed modes", ErrInvalid, cfg.DefaultMode)
		}
		cfg.AllowedModes = dedup
	}
	if slices.Contains(cfg.AllowedModes, AuthorityModeCreatorBound) && cfg.CreatorAuthority == nil {
		return nil, ErrCreatorAuthorityRequired
	}
	if cfg.DefaultPrefix == "" {
		cfg.DefaultPrefix = DefaultPrefix
	} else if err := ValidatePrefix(cfg.DefaultPrefix); err != nil {
		return nil, err
	}
	if cfg.DefaultSecretLength == 0 {
		cfg.DefaultSecretLength = DefaultSecretLength
	} else if err := ValidateSecretLength(cfg.DefaultSecretLength); err != nil {
		return nil, err
	}
	cfg.Cache = kcache.Effective(cfg.Cache)
	if cfg.CacheTTL <= 0 {
		cfg.CacheTTL = defaultAPIKeyCacheTTL
	}
	if cfg.CacheEpochTTL < 0 || cfg.NegativeCacheTTL < 0 {
		return nil, fmt.Errorf("%w: cache epoch and negative TTLs must not be negative", ErrInvalid)
	}
	if cfg.LastUsedTouchInterval == 0 {
		cfg.LastUsedTouchInterval = defaultLastUsedTouchWindow
	}
	cfg.Clock = clock.Effective(cfg.Clock)
	svc := &Service{cfg: cfg}
	if svc.cacheActive() {
		if _, ok := cfg.Store.(KeySnapshotValidator); !ok {
			slog.Warn("apikey: Store does not implement KeySnapshotValidator; authentication cache is disabled")
		}
	}
	return svc, nil
}

func (s *Service) allowsMode(m AuthorityMode) bool {
	return m.Valid() && slices.Contains(s.cfg.AllowedModes, m)
}

func (s *Service) now() time.Time { return clock.Effective(s.cfg.Clock).Now().UTC() }

func (s *Service) permRead() string {
	if s.cfg.Permissions != nil && strings.TrimSpace(s.cfg.Permissions.Read) != "" {
		return strings.TrimSpace(s.cfg.Permissions.Read)
	}
	return PermissionRead
}

func (s *Service) permManage() string {
	if s.cfg.Permissions != nil && strings.TrimSpace(s.cfg.Permissions.Manage) != "" {
		return strings.TrimSpace(s.cfg.Permissions.Manage)
	}
	return PermissionManage
}

// CreateRequest requests a new API Key scoped to the caller's active ScopeBinding.
type CreateRequest struct {
	Name          string               `json:"name"`
	Mode          AuthorityMode        `json:"mode,omitempty"`
	Permissions   []string             `json:"permissions"`
	ScopePolicy   secid.KeyScopePolicy `json:"scope_policy,omitempty"`
	AllowedScopes []scope.ScopeRef     `json:"allowed_scopes,omitempty"`
	ExpiresAt     *time.Time           `json:"expires_at,omitempty"`
}

// IssuedKey bundles the stored metadata and the one-time plaintext secret.
type IssuedKey struct {
	Key    APIKey `json:"key"`
	Secret string `json:"secret"`
}

// Create verifies the caller holds apikeys.manage AND every single requested
// permission (enforcing creator permission ceiling), then persists a new key.
func (s *Service) Create(ctx context.Context, authz policy.Authorizer, req CreateRequest) (IssuedKey, error) {
	if s == nil || s.cfg.Store == nil {
		return IssuedKey{}, ErrInvalid
	}
	if delegated(ctx) {
		return IssuedKey{}, scope.ErrDenied
	}
	if err := policy.Require(ctx, authz, s.permManage(), nil); err != nil {
		return IssuedKey{}, err
	}
	b, _ := scope.Current(ctx)
	mode := req.Mode
	if mode == "" {
		mode = s.cfg.DefaultMode
	}
	if !s.allowsMode(mode) {
		return IssuedKey{}, ErrModeUnsupported
	}
	scopePol := req.ScopePolicy
	if scopePol == "" {
		scopePol = secid.ScopePolicyExact
	}
	var allowedScopes []scope.ScopeRef
	switch scopePol {
	case secid.ScopePolicyExact, secid.ScopePolicySubtree:
		if len(req.AllowedScopes) > 0 {
			return IssuedKey{}, fmt.Errorf("%w: allowed_scopes is only valid for allowlist scope_policy", ErrInvalid)
		}
	case secid.ScopePolicyAllowlist:
		if len(req.AllowedScopes) == 0 {
			return IssuedKey{}, fmt.Errorf("%w: allowlist scope_policy requires allowed_scopes", ErrInvalid)
		}
		for _, ref := range req.AllowedScopes {
			if scope.Validate(ref) != nil || ref.TenantID != b.Ref.TenantID {
				return IssuedKey{}, fmt.Errorf("%w: invalid allowed scope", ErrInvalid)
			}
			if !slices.Contains(allowedScopes, ref) {
				allowedScopes = append(allowedScopes, ref)
			}
		}
	default:
		return IssuedKey{}, fmt.Errorf("%w: unsupported scope_policy %q", ErrInvalid, scopePol)
	}
	req.Name = strings.TrimSpace(req.Name)
	if (!s.cfg.AllowEmptyName && req.Name == "") || len(req.Permissions) == 0 {
		return IssuedKey{}, ErrInvalid
	}
	now := s.now()
	var expiresAt *time.Time
	if req.ExpiresAt != nil {
		exp := req.ExpiresAt.UTC()
		if !exp.After(now) {
			return IssuedKey{}, fmt.Errorf("%w: expires_at must be in the future", ErrInvalid)
		}
		expiresAt = &exp
	}
	// Validate, deduplicate, and sort permissions purely in memory before any DB-backed checks.
	dedup := make([]string, 0, len(req.Permissions))
	for _, p := range req.Permissions {
		p = strings.TrimSpace(p)
		if p == "" {
			return IssuedKey{}, ErrInvalid
		}
		if !slices.Contains(dedup, p) {
			dedup = append(dedup, p)
		}
	}
	slices.Sort(dedup)
	if mode == AuthorityModeCreatorBound {
		if _, isKey := KeyPrincipalID(b.Principal); isKey {
			return IssuedKey{}, fmt.Errorf("%w: API keys cannot create creator-bound keys", scope.ErrDenied)
		}
		if s.cfg.CreatorAuthority == nil {
			return IssuedKey{}, ErrCreatorAuthorityRequired
		}
		if _, err := s.cfg.CreatorAuthority.CheckCreator(ctx, b.Ref, b.Principal); err != nil {
			return IssuedKey{}, err
		}
	}

	// Enforce creator permission ceiling: API key can NEVER exceed creator's own permissions.
	for _, p := range dedup {
		if err := authz.Authorize(ctx, p); err != nil {
			if errors.Is(err, scope.ErrDenied) {
				return IssuedKey{}, fmt.Errorf("%w: creator lacks permission %q: %w", ErrPermissionEscalation, p, err)
			}
			return IssuedKey{}, err
		}
	}

	keyPrefix, secretLength, err := s.resolveKeyFormat(ctx)
	if err != nil {
		return IssuedKey{}, err
	}

	id := newID("ak")
	prefix, rawSecret := generateAPIKeySecret(keyPrefix, secretLength)
	key := APIKey{
		ID:            id,
		Scope:         b.Ref,
		Name:          req.Name,
		Prefix:        prefix,
		SecretHash:    HashSecret(rawSecret),
		Creator:       b.Principal,
		AuthorityMode: mode,
		Permissions:   dedup,
		ScopePolicy:   scopePol,
		AllowedScopes: allowedScopes,
		ExpiresAt:     expiresAt,
		CreatedAt:     now,
		UpdatedAt:     now,
	}
	if err := s.cfg.Store.Create(ctx, key); err != nil {
		return IssuedKey{}, err
	}
	s.invalidateKey(ctx, key.Scope, key.ID, key.SecretHash)
	return IssuedKey{Key: key, Secret: rawSecret}, nil
}

// Rotate generates a fresh secret for keyID while keeping the previous secret
// valid for gracePeriod so clients can switch with zero downtime.
func (s *Service) Rotate(ctx context.Context, authz policy.Authorizer, keyID string, gracePeriod time.Duration) (IssuedKey, error) {
	if s == nil || s.cfg.Store == nil {
		return IssuedKey{}, ErrInvalid
	}
	if delegated(ctx) {
		return IssuedKey{}, scope.ErrDenied
	}
	if err := policy.Require(ctx, authz, s.permManage(), nil); err != nil {
		return IssuedKey{}, err
	}
	if keyID == "" || strings.TrimSpace(keyID) != keyID || gracePeriod < 0 {
		return IssuedKey{}, ErrInvalid
	}
	b, _ := scope.Current(ctx)
	existing, err := s.cfg.Store.Get(ctx, b.Ref, keyID)
	if err != nil {
		return IssuedKey{}, err
	}
	if existing.ID != keyID || existing.Scope != b.Ref {
		return IssuedKey{}, scope.ErrDenied
	}
	if existing.RevokedAt != nil {
		return IssuedKey{}, ErrRevoked
	}
	now := s.now()
	if existing.ExpiresAt != nil && !existing.ExpiresAt.After(now) {
		return IssuedKey{}, ErrExpired
	}
	if !s.allowsMode(existing.AuthorityMode) {
		return IssuedKey{}, ErrModeUnsupported
	}
	// Prevent privilege escalation via rotation: caller must hold every permission granted to the key.
	for _, p := range existing.Permissions {
		if err := authz.Authorize(ctx, p); err != nil {
			if errors.Is(err, scope.ErrDenied) {
				return IssuedKey{}, fmt.Errorf("%w: caller lacks permission %q: %w", ErrPermissionEscalation, p, err)
			}
			return IssuedKey{}, err
		}
	}
	// For creator-bound keys, perform a single liveness + membership check and
	// verify the persisted creator still holds every permission on the key.
	if existing.AuthorityMode == AuthorityModeCreatorBound {
		if s.cfg.CreatorAuthority == nil {
			return IssuedKey{}, ErrCreatorAuthorityRequired
		}
		if _, err := s.cfg.CreatorAuthority.AuthorizeCreator(ctx, existing.Scope, existing.Creator, existing.Permissions...); err != nil {
			var memberDenied membershipDeniedError
			if errors.Is(err, ErrAuthorityUnavailable) || errors.Is(err, scope.ErrAuthorityUnavailable) || errors.Is(err, ErrCreatorInactive) || errors.As(err, &memberDenied) {
				return IssuedKey{}, err
			}
			if errors.Is(err, scope.ErrDenied) {
				return IssuedKey{}, fmt.Errorf("%w: creator no longer holds key permissions: %w", ErrPermissionEscalation, err)
			}
			return IssuedKey{}, err
		}
	}
	keyPrefix, secretLength, err := s.resolveKeyFormat(ctx)
	if err != nil {
		return IssuedKey{}, err
	}
	prefix, rawSecret := generateAPIKeySecret(keyPrefix, secretLength)
	var prevExp *time.Time
	var prevHash string
	if gracePeriod > 0 {
		t := now.Add(gracePeriod)
		prevExp = &t
		prevHash = existing.SecretHash
	}
	updated, err := s.cfg.Store.Rotate(ctx, b.Ref, keyID, existing.SecretHash, prefix, HashSecret(rawSecret), prevHash, prevExp, now)
	if err != nil {
		return IssuedKey{}, err
	}
	s.invalidateKey(ctx, b.Ref, keyID, existing.SecretHash, existing.PrevSecretHash, updated.SecretHash, updated.PrevSecretHash)
	return IssuedKey{Key: updated, Secret: rawSecret}, nil
}

// Revoke immediately revokes keyID and triggers OnRevoked (e.g. to disconnect
// live realtime sessions).
func (s *Service) Revoke(ctx context.Context, authz policy.Authorizer, keyID string) error {
	return s.RevokeWithReason(ctx, authz, keyID, "")
}

// RevokeWithReason immediately revokes keyID, records a non-secret revocation
// reason, and triggers OnRevoked.
func (s *Service) RevokeWithReason(ctx context.Context, authz policy.Authorizer, keyID, reason string) error {
	if s == nil || s.cfg.Store == nil {
		return ErrInvalid
	}
	if err := policy.Require(ctx, authz, s.permManage(), nil); err != nil {
		return err
	}
	if keyID == "" || strings.TrimSpace(keyID) != keyID {
		return ErrInvalid
	}
	b, _ := scope.Current(ctx)
	var oldHashes []string
	if s.cacheActive() {
		if existing, gerr := s.cfg.Store.Get(ctx, b.Ref, keyID); gerr == nil {
			oldHashes = append(oldHashes, existing.SecretHash, existing.PrevSecretHash)
		}
	}
	if err := s.cfg.Store.RevokeWithReason(ctx, b.Ref, keyID, strings.TrimSpace(reason), s.now()); err != nil {
		return err
	}
	s.invalidateKey(ctx, b.Ref, keyID, oldHashes...)
	if s.cfg.OnRevoked != nil {
		if err := uow.AfterCommit(ctx, func(c context.Context) error {
			s.cfg.OnRevoked(c, b.Ref, keyID)
			return nil
		}); err != nil {
			return err
		}
	}
	return nil
}

// List lists all API Keys inside the active scope. Prefer ListPage, which
// bounds the result size.
func (s *Service) List(ctx context.Context, authz policy.Authorizer) ([]APIKey, error) {
	if s == nil || s.cfg.Store == nil {
		return nil, ErrInvalid
	}
	if err := policy.Require(ctx, authz, s.permRead(), nil); err != nil {
		return nil, err
	}
	b, _ := scope.Current(ctx)
	return s.cfg.Store.List(ctx, b.Ref)
}

// ListByCreator lists all API Keys created by creator inside the active scope.
// Self-lookup (creator == current principal) is permitted without the admin read
// permission; viewing another creator's keys requires authz holding the read
// permission.
func (s *Service) ListByCreator(ctx context.Context, authz policy.Authorizer, creator scope.PrincipalRef) ([]APIKey, error) {
	if s == nil || s.cfg.Store == nil || ctx == nil || strings.TrimSpace(creator.Kind) == "" || strings.TrimSpace(creator.ID) == "" {
		return nil, ErrInvalid
	}
	b, ok := scope.Current(ctx)
	if !ok {
		return nil, scope.ErrDenied
	}
	if creator != b.Principal {
		if authz == nil {
			return nil, scope.ErrDenied
		}
		if err := policy.Require(ctx, authz, s.permRead(), nil); err != nil {
			return nil, err
		}
	}
	return s.cfg.Store.ListByCreator(ctx, b.Ref, creator)
}

// NotifyExpiring finds active keys in target expiring within window that have
// not yet been notified, invokes OnExpiring, and marks them notified.
func (s *Service) NotifyExpiring(ctx context.Context, target scope.ScopeRef, window time.Duration) ([]APIKey, error) {
	if s == nil || s.cfg.Store == nil || window <= 0 || scope.Validate(target) != nil {
		return nil, ErrInvalid
	}
	now := s.now()
	keys, err := s.cfg.Store.ListExpiringUnnotified(ctx, target, now, now.Add(window))
	if err != nil {
		return nil, err
	}
	var notified []APIKey
	for _, k := range keys {
		// Atomically claim expiry notification before invoking the side-effect hook so concurrent workers cannot double-notify.
		if err := s.cfg.Store.MarkExpiryNotified(ctx, target, k.ID, now); err != nil {
			if errors.Is(err, ErrConflict) {
				continue
			}
			return notified, err
		}
		s.invalidateKey(ctx, target, k.ID, k.SecretHash, k.PrevSecretHash)
		if s.cfg.OnExpiring != nil {
			if err := s.cfg.OnExpiring(ctx, k); err != nil {
				if rel, ok := s.cfg.Store.(expiryNotificationReleaser); ok {
					_ = rel.ReleaseExpiryNotificationClaim(ctx, target, k.ID, now)
					s.invalidateKey(ctx, target, k.ID, k.SecretHash, k.PrevSecretHash)
				}
				return notified, err
			}
		}
		notified = append(notified, k)
	}
	return notified, nil
}

// Kind implements security/identity.Verifier.
func (s *Service) Kind() string { return secid.APIKeyKind }

// Verify implements security/identity.Verifier for API keys.
// Supports active and in-grace-window rotated secrets, rejects revoked/expired
// keys immediately, enforces live creator checks for AuthorityModeCreatorBound
// keys, and uses the key service principal by default. CreatorAsPrincipal
// preserves the credential limits when acting as the persisted creator.
func (s *Service) Verify(ctx context.Context, cred secid.Credential) (secid.Result, error) {
	if s == nil || s.cfg.Store == nil || ctx == nil || cred.Kind != secid.APIKeyKind || strings.TrimSpace(cred.Value) == "" {
		return secid.Result{}, secid.ErrUnauthenticated
	}
	hash := HashSecret(cred.Value)
	k, err := s.findBySecretHashCached(ctx, hash)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return secid.Result{}, secid.ErrUnauthenticated
		}
		return secid.Result{}, joinUnique(err, secid.ErrUnauthenticated, ErrAuthorityUnavailable, scope.ErrAuthorityUnavailable)
	}
	if k.ID == "" || strings.TrimSpace(k.ID) != k.ID || scope.Validate(k.Scope) != nil {
		return secid.Result{}, secid.ErrUnauthenticated
	}
	now := s.now()
	if k.RevokedAt != nil {
		return secid.Result{}, secid.ErrUnauthenticated
	}
	if k.ExpiresAt != nil && !k.ExpiresAt.After(now) {
		return secid.Result{}, secid.ErrUnauthenticated
	}
	if !s.allowsMode(k.AuthorityMode) {
		return secid.Result{}, secid.ErrUnauthenticated
	}
	// If matched via previous rotated secret, enforce grace period strictly in constant time.
	if subtle.ConstantTimeCompare([]byte(k.SecretHash), []byte(hash)) != 1 {
		if subtle.ConstantTimeCompare([]byte(k.PrevSecretHash), []byte(hash)) != 1 || k.PrevExpiresAt == nil || !k.PrevExpiresAt.After(now) {
			return secid.Result{}, secid.ErrUnauthenticated
		}
	}
	if k.AuthorityMode == AuthorityModeCreatorBound {
		if s.cfg.CreatorAuthority == nil {
			return secid.Result{}, secid.ErrUnauthenticated
		}
		if _, err := s.cfg.CreatorAuthority.CheckCreator(ctx, k.Scope, k.Creator); err != nil {
			if errors.Is(err, ErrAuthorityUnavailable) || errors.Is(err, scope.ErrAuthorityUnavailable) {
				return secid.Result{}, joinUnique(err, secid.ErrUnauthenticated)
			}
			return secid.Result{}, secid.ErrUnauthenticated
		}
	}
	touchInterval := s.effectiveLastUsedTouchInterval(ctx, k.Scope)
	if touchInterval <= 0 || k.LastUsedAt == nil || !now.Before(k.LastUsedAt.Add(touchInterval)) {
		if err := s.cfg.Store.TouchLastUsed(ctx, k.Scope, k.ID, now); err == nil {
			s.invalidateKey(ctx, k.Scope, k.ID, k.SecretHash, k.PrevSecretHash)
		}
	}
	result := secid.Result{
		Status:     secid.StatusAuthenticated,
		Principal:  k.PrincipalRef(),
		Tenant:     k.Scope.TenantID,
		Method:     secid.MethodAPIKey,
		Assurances: []string{"apikey"},
		ScopeConstraint: &secid.KeyScopeConstraint{
			BoundScope: k.Scope,
			Policy:     k.effectiveScopePolicy(),
			Allowlist:  slices.Clone(k.AllowedScopes),
		},
	}
	if s.cfg.CreatorAsPrincipal && k.AuthorityMode == AuthorityModeCreatorBound {
		creator, id, target := k.Creator, k.ID, k.Scope
		if _, recursive := KeyPrincipalID(creator); recursive {
			return secid.Result{}, secid.ErrUnauthenticated
		}
		result.Principal = creator
		result.Assurances = append(result.Assurances, "apikey:"+id)
		result.Delegation = &secid.KeyDelegation{ID: id, Scope: target, Check: func(c context.Context, permission string) error {
			_, e := s.checkDelegated(c, creator, target, id, permission, nil)
			return e
		}}
	}
	return result, nil
}

// AuthorizerConfig configures the explicit, stable policy composition for API
// keys without concrete type assertions. Creator-bound authority is sourced
// exclusively from Service.Config.CreatorAuthority so Verify, Rotate,
// CurrentKey, Authorize, and Revalidate never diverge.
type AuthorizerConfig struct {
	// Base authorizes non-API-key principals (such as interactive users and
	// non-apikey service principals).
	Base policy.Authorizer
	// ServicePolicy optionally requires AuthorityModeIndependentService keys to
	// ALSO pass positive authorization for their service:apikey:<id> principal
	// in addition to their issued permission ceiling.
	ServicePolicy policy.PrincipalAuthorizer
	// Restrictions optionally enforces strictly narrowing restrictions
	// (scope-kind validity, explicit denies across all layers, and ancestor
	// explicit denies) on the API key principal. It never grants positive access.
	Restrictions policy.RestrictionChecker
}

// NewAuthorizer builds a policy.Authorizer with explicit, decorator-invariant
// policy composition for API keys and non-API-key principals.
func (s *Service) NewAuthorizer(cfg AuthorizerConfig) (policy.Authorizer, error) {
	if s == nil || s.cfg.Store == nil {
		return nil, ErrInvalid
	}
	if s.allowsMode(AuthorityModeCreatorBound) && s.cfg.CreatorAuthority == nil {
		return nil, ErrCreatorAuthorityRequired
	}
	return &keyAuthorizer{
		svc:           s,
		base:          cfg.Base,
		servicePolicy: cfg.ServicePolicy,
		restrictions:  cfg.Restrictions,
	}, nil
}

func delegated(ctx context.Context) bool { _, _, ok := secid.DelegatedKey(ctx); return ok }

// Never fall back to the ordinary principal policy on delegation failure.
func (s *Service) checkDelegated(ctx context.Context, creator scope.PrincipalRef, keyScope scope.ScopeRef, id, permission string, restrictions policy.RestrictionChecker) (APIKey, error) {
	b, ok := scope.Current(ctx)
	principal, tenant, verified := secid.Identity(ctx)
	if !s.cfg.CreatorAsPrincipal || !ok || !verified || principal != creator || tenant != keyScope.TenantID || b.Principal != creator || b.Ref.TenantID != keyScope.TenantID {
		return APIKey{}, scope.ErrDenied
	}
	k, err := s.getCached(ctx, keyScope, id)
	if errors.Is(err, ErrNotFound) {
		return APIKey{}, scope.ErrDenied
	}
	if err != nil {
		return APIKey{}, joinUnique(err, ErrAuthorityUnavailable, scope.ErrAuthorityUnavailable)
	}
	if k.Creator != creator || k.AuthorityMode != AuthorityModeCreatorBound {
		return APIKey{}, scope.ErrDenied
	}
	if _, err = s.authorizeLoadedKey(ctx, b.Ref, id, k, permission, nil, restrictions); err != nil {
		return APIKey{}, err
	}
	return sanitizeKey(k), nil
}

type keyAuthorizer struct {
	svc           *Service
	base          policy.Authorizer
	servicePolicy policy.PrincipalAuthorizer
	restrictions  policy.RestrictionChecker
}

func (a *keyAuthorizer) Authorize(ctx context.Context, permission string) error {
	if a == nil || a.svc == nil || ctx == nil || permission == "" {
		return scope.ErrDenied
	}
	b, ok := scope.Current(ctx)
	if !ok {
		return scope.ErrDenied
	}
	if id, target, delegated := secid.DelegatedKey(ctx); delegated {
		_, err := a.svc.checkDelegated(ctx, b.Principal, target, id, permission, a.restrictions)
		return err
	}
	if keyID, isKey := KeyPrincipalID(b.Principal); isKey {
		lookupScope := b.Ref
		if ks, hasKS := secid.KeyScope(ctx); hasKS && ks.BoundScope.TenantID == b.Ref.TenantID {
			lookupScope = ks.BoundScope
		}
		k, err := a.svc.getCached(ctx, lookupScope, keyID)
		if err != nil {
			if errors.Is(err, ErrNotFound) {
				return scope.ErrDenied
			}
			return joinUnique(err, ErrAuthorityUnavailable, scope.ErrAuthorityUnavailable)
		}
		_, err = a.svc.authorizeLoadedKey(ctx, b.Ref, keyID, k, permission, a.servicePolicy, a.restrictions)
		return err
	}
	if a.base != nil {
		return a.base.Authorize(ctx, permission)
	}
	return scope.ErrDenied
}

func (s *Service) authorizeLoadedKey(
	ctx context.Context,
	expectedTarget scope.ScopeRef,
	expectedKeyID string,
	k APIKey,
	permission string,
	servicePolicy policy.PrincipalAuthorizer,
	restrictions policy.RestrictionChecker,
) (string, error) {
	if k.ID != expectedKeyID {
		return "", scope.ErrDenied
	}
	if k.Scope != expectedTarget {
		ok, err := secid.CheckKeyScope(ctx, expectedTarget, secid.KeyScopeConstraint{
			BoundScope: k.Scope,
			Policy:     k.effectiveScopePolicy(),
			Allowlist:  k.AllowedScopes,
		}, s.cfg.Ancestry)
		if err != nil {
			if errors.Is(err, scope.ErrDenied) {
				return "", err
			}
			return "", joinUnique(err, ErrAuthorityUnavailable, scope.ErrAuthorityUnavailable)
		}
		if !ok {
			return "", scope.ErrDenied
		}
	}
	if k.RevokedAt != nil || (k.ExpiresAt != nil && !k.ExpiresAt.After(s.now())) {
		return "", scope.ErrDenied
	}
	if !s.allowsMode(k.AuthorityMode) {
		return "", scope.ErrDenied
	}
	if permission != "" {
		if !slices.Contains(k.Permissions, permission) {
			return "", scope.ErrDenied
		}
		if restrictions != nil {
			if err := restrictions.CheckRestrictions(ctx, expectedTarget, k.PrincipalRef(), permission); err != nil {
				if errors.Is(err, scope.ErrDenied) {
					return "", err
				}
				return "", joinUnique(err, ErrAuthorityUnavailable, scope.ErrAuthorityUnavailable)
			}
		}
	}
	switch k.AuthorityMode {
	case AuthorityModeCreatorBound:
		if s.cfg.CreatorAuthority == nil {
			return "", ErrCreatorAuthorityRequired
		}
		if permission == "" {
			return s.cfg.CreatorAuthority.CheckCreator(ctx, expectedTarget, k.Creator)
		}
		return s.cfg.CreatorAuthority.AuthorizeCreator(ctx, expectedTarget, k.Creator, permission)
	case AuthorityModeIndependentService:
		if permission != "" && servicePolicy != nil {
			if err := servicePolicy.AuthorizePrincipal(ctx, expectedTarget, k.PrincipalRef(), permission); err != nil {
				if errors.Is(err, scope.ErrDenied) {
					return "", err
				}
				return "", joinUnique(err, ErrAuthorityUnavailable, scope.ErrAuthorityUnavailable)
			}
		}
		return "", nil
	default:
		return "", scope.ErrDenied
	}
}

func sanitizeKey(k APIKey) APIKey {
	k.SecretHash = ""
	k.PrevSecretHash = ""
	k.Permissions = slices.Clone(k.Permissions)
	k.AllowedScopes = slices.Clone(k.AllowedScopes)
	return k
}

// CurrentKey loads and validates the active API Key associated with the
// trusted ScopeBinding in ctx, returning non-secret metadata (ID, Creator,
// AuthorityMode, Scope, Permissions) for domain ResourcePolicy checks.
func (s *Service) CurrentKey(ctx context.Context) (APIKey, error) {
	if s == nil || s.cfg.Store == nil || ctx == nil {
		return APIKey{}, scope.ErrDenied
	}
	b, ok := scope.Current(ctx)
	if !ok {
		return APIKey{}, scope.ErrDenied
	}
	if id, target, delegated := secid.DelegatedKey(ctx); delegated {
		return s.checkDelegated(ctx, b.Principal, target, id, "", nil)
	}
	keyID, isKey := KeyPrincipalID(b.Principal)
	if !isKey {
		return APIKey{}, scope.ErrDenied
	}
	k, err := s.getCached(ctx, b.Ref, keyID)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return APIKey{}, scope.ErrDenied
		}
		return APIKey{}, joinUnique(err, ErrAuthorityUnavailable, scope.ErrAuthorityUnavailable)
	}
	if _, err := s.authorizeLoadedKey(ctx, b.Ref, keyID, k, "", nil, nil); err != nil {
		return APIKey{}, err
	}
	return sanitizeKey(k), nil
}

// RevalidateRequest specifies a trusted internal worker credential revalidation
// or final transactional guard check by non-secret KeyID.
type RevalidateRequest struct {
	Target     scope.ScopeRef
	KeyID      string
	Permission string
	// LockRow, when true, requires an active ReadWrite UOW transaction and
	// loads the key via Store.GetForShare so concurrent Revoke updates
	// serialize strictly with the final write transaction.
	LockRow bool
	// ServicePolicy optionally requires AuthorityModeIndependentService keys
	// to also pass positive authorization for their service:apikey:<id>
	// principal in addition to their issued permission ceiling.
	ServicePolicy policy.PrincipalAuthorizer
	// Restrictions optionally enforces strictly narrowing restrictions
	// (scope-kind validity, explicit denies across all layers, and ancestor
	// explicit denies) on the API key principal. It never grants positive access.
	Restrictions policy.RestrictionChecker
}

// NewWorkerRevalidateRequest builds a hardened, auditable RevalidateRequest for
// trusted background workers (such as platform/jobs consumers) with
// LockRow: true enforced by default so callers cannot inadvertently omit
// Permission or transactional key-row locking.
//
// Security boundary (ADR16): LockRow: true linearizes API key revocation
// (FOR SHARE on PostgreSQL/MySQL, writer serialization on SQLite) with the
// worker's final ReadWrite transaction. Creator liveness, membership, and role
// grants are evaluated as an in-operation authorization snapshot (eventual
// consistency across external authority services).
func NewWorkerRevalidateRequest(
	target scope.ScopeRef,
	keyID, permission string,
	servicePolicy policy.PrincipalAuthorizer,
	restrictions policy.RestrictionChecker,
) (RevalidateRequest, error) {
	if scope.Validate(target) != nil || keyID == "" || strings.TrimSpace(keyID) != keyID || permission == "" || strings.TrimSpace(permission) != permission {
		return RevalidateRequest{}, ErrInvalid
	}
	return RevalidateRequest{
		Target:        target,
		KeyID:         keyID,
		Permission:    permission,
		LockRow:       true,
		ServicePolicy: servicePolicy,
		Restrictions:  restrictions,
	}, nil
}

// RevalidatedKey holds non-secret metadata and authority revision confirmed by
// Revalidate.
type RevalidatedKey struct {
	Key               APIKey
	AuthorityRevision string
}

// Revalidate verifies an API Key by non-secret KeyID on a trusted internal
// worker path (caller ctx MUST carry a trusted ScopeBinding to req.Target with
// a non-API-key PrincipalService; never accept unauthenticated, end-user, or
// another API key principal).
func (s *Service) Revalidate(ctx context.Context, req RevalidateRequest) (RevalidatedKey, error) {
	if s == nil || s.cfg.Store == nil || ctx == nil || scope.Validate(req.Target) != nil || req.KeyID == "" || strings.TrimSpace(req.KeyID) != req.KeyID {
		return RevalidatedKey{}, scope.ErrDenied
	}
	if req.Permission != "" && strings.TrimSpace(req.Permission) != req.Permission {
		return RevalidatedKey{}, scope.ErrDenied
	}
	b, ok := scope.Current(ctx)
	if !ok || b.Ref != req.Target || b.Principal.Kind != secid.PrincipalService {
		return RevalidatedKey{}, scope.ErrDenied
	}
	if _, isKey := KeyPrincipalID(b.Principal); isKey || delegated(ctx) {
		return RevalidatedKey{}, scope.ErrDenied
	}
	var (
		k   APIKey
		err error
	)
	if req.LockRow {
		if err := uow.Check(ctx, true); err != nil {
			return RevalidatedKey{}, err
		}
		k, err = s.cfg.Store.GetForShare(ctx, req.Target, req.KeyID)
	} else {
		k, err = s.getCached(ctx, req.Target, req.KeyID)
	}
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return RevalidatedKey{}, scope.ErrDenied
		}
		return RevalidatedKey{}, joinUnique(err, ErrAuthorityUnavailable, scope.ErrAuthorityUnavailable)
	}
	rev, err := s.authorizeLoadedKey(ctx, req.Target, req.KeyID, k, req.Permission, req.ServicePolicy, req.Restrictions)
	if err != nil {
		return RevalidatedKey{}, err
	}
	return RevalidatedKey{
		Key:               sanitizeKey(k),
		AuthorityRevision: rev,
	}, nil
}

// HashSecret computes the SHA-256 hex digest of an API Key secret.
func HashSecret(raw string) string {
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:])
}

func randomBase62(length int) string {
	// 248 = 62 * 4 is the largest multiple of 62 fitting in a byte, giving
	// exact uniform selection across all 62 symbols with zero modulo bias.
	const maxUnbiasedByte = 248
	out := make([]byte, 0, length)
	buf := make([]byte, length+length/8+8)
	for len(out) < length {
		_, _ = rand.Read(buf)
		for _, b := range buf {
			if b >= maxUnbiasedByte {
				continue
			}
			out = append(out, base62Alphabet[b%62])
			if len(out) == length {
				break
			}
		}
	}
	return string(out)
}

func generateAPIKeySecret(keyPrefix string, secretLength int) (displayPrefix, secret string) {
	body := randomBase62(secretLength)
	return keyPrefix + body[:DisplayHintLength], keyPrefix + body
}

func newID(prefix string) string {
	var b [12]byte
	_, _ = rand.Read(b[:])
	return prefix + "_" + hex.EncodeToString(b[:])
}

var _ secid.Verifier = (*Service)(nil)
