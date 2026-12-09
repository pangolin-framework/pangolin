// Package apikey implements panGOlin's optional system-to-system API Key
// authentication and lifecycle module using only the Go standard library.
//
// Keys are strictly bounded by their creator's permissions at issuance, support
// zero-downtime secret rotation with grace periods, instant revocation (with a
// disconnect hook for active realtime sessions), and expiration notifications.
package apikey

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/clock"
	secid "github.com/pangolin-framework/pangolin/security/identity"
	"github.com/pangolin-framework/pangolin/security/policy"
	"github.com/pangolin-framework/pangolin/security/scope"
)

var (
	ErrInvalid              = errors.New("APIKEY_INVALID")
	ErrNotFound             = errors.New("APIKEY_NOT_FOUND")
	ErrConflict             = errors.New("APIKEY_CONFLICT")
	ErrRevoked              = errors.New("APIKEY_REVOKED")
	ErrExpired              = errors.New("APIKEY_EXPIRED")
	ErrPermissionEscalation = errors.New("APIKEY_PERMISSION_ESCALATION")
)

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
	ID               string             `json:"id"`
	Scope            scope.ScopeRef     `json:"scope"`
	Name             string             `json:"name"`
	Prefix           string             `json:"prefix"`
	SecretHash       string             `json:"-"`
	PrevSecretHash   string             `json:"-"`
	PrevExpiresAt    *time.Time         `json:"prev_expires_at,omitempty"`
	Creator          scope.PrincipalRef `json:"creator"`
	Permissions      []string           `json:"permissions"`
	ExpiresAt        *time.Time         `json:"expires_at,omitempty"`
	ExpiryNotifiedAt *time.Time         `json:"expiry_notified_at,omitempty"`
	RevokedAt        *time.Time         `json:"revoked_at,omitempty"`
	RevokeReason     string             `json:"revoke_reason,omitempty"`
	LastUsedAt       *time.Time         `json:"last_used_at,omitempty"`
	CreatedAt        time.Time          `json:"created_at"`
	UpdatedAt        time.Time          `json:"updated_at"`
}

// PrincipalRef returns the canonical service PrincipalRef for this API key.
func (k APIKey) PrincipalRef() scope.PrincipalRef {
	return scope.PrincipalRef{Kind: secid.PrincipalService, ID: "apikey:" + k.ID}
}

// Store is the driver-neutral persistence Port for modules/apikey.
type Store interface {
	Create(ctx context.Context, key APIKey) error
	Get(ctx context.Context, target scope.ScopeRef, keyID string) (APIKey, error)
	FindBySecretHash(ctx context.Context, secretHash string) (APIKey, error)
	List(ctx context.Context, target scope.ScopeRef) ([]APIKey, error)
	ListByCreator(ctx context.Context, target scope.ScopeRef, creator scope.PrincipalRef) ([]APIKey, error)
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

// Config configures the API Key Service.
type Config struct {
	Store Store
	Clock clock.Clock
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
	// Permissions optionally overrides PermissionRead and PermissionManage.
	Permissions *PermissionCodes
	// OnRevoked is called immediately upon Revoke (e.g. to disconnect active realtime sessions).
	OnRevoked func(ctx context.Context, target scope.ScopeRef, keyID string)
	// OnExpiring is called by NotifyExpiring for each key nearing expiration.
	OnExpiring func(ctx context.Context, key APIKey) error
}

// Service manages API Key issuance, bounded permissions, zero-downtime
// rotation, instant revocation, expiration notifications, and verification.
type Service struct {
	cfg Config
}

// NewService constructs an API Key Service.
func NewService(cfg Config) (*Service, error) {
	if cfg.Store == nil {
		return nil, ErrInvalid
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
	cfg.Clock = clock.Effective(cfg.Clock)
	return &Service{cfg: cfg}, nil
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
	Name        string     `json:"name"`
	Permissions []string   `json:"permissions"`
	ExpiresAt   *time.Time `json:"expires_at,omitempty"`
}

// IssuedKey bundles the stored metadata and the one-time plaintext secret.
type IssuedKey struct {
	Key    APIKey `json:"key"`
	Secret string `json:"secret"`
}

// Create verifies the caller holds apikeys.manage AND every single requested
// permission (enforcing creator permission ceiling), then persists a new key.
func (s *Service) Create(ctx context.Context, authz policy.Authorizer, req CreateRequest) (IssuedKey, error) {
	if err := policy.Require(ctx, authz, s.permManage(), nil); err != nil {
		return IssuedKey{}, err
	}
	b, _ := scope.Current(ctx)
	req.Name = strings.TrimSpace(req.Name)
	if (!s.cfg.AllowEmptyName && req.Name == "") || len(req.Permissions) == 0 {
		return IssuedKey{}, ErrInvalid
	}
	now := s.now()
	if req.ExpiresAt != nil && !req.ExpiresAt.After(now) {
		return IssuedKey{}, fmt.Errorf("%w: expires_at must be in the future", ErrInvalid)
	}

	// Enforce creator permission ceiling: API key can NEVER exceed creator's own permissions.
	dedup := make([]string, 0, len(req.Permissions))
	for _, p := range req.Permissions {
		p = strings.TrimSpace(p)
		if p == "" {
			return IssuedKey{}, ErrInvalid
		}
		if slices.Contains(dedup, p) {
			continue
		}
		if err := authz.Authorize(ctx, p); err != nil {
			return IssuedKey{}, fmt.Errorf("%w: creator lacks permission %q", ErrPermissionEscalation, p)
		}
		dedup = append(dedup, p)
	}
	slices.Sort(dedup)

	keyPrefix, secretLength, err := s.resolveKeyFormat(ctx)
	if err != nil {
		return IssuedKey{}, err
	}

	id := newID("ak")
	prefix, rawSecret := generateAPIKeySecret(keyPrefix, secretLength)
	key := APIKey{
		ID:          id,
		Scope:       b.Ref,
		Name:        req.Name,
		Prefix:      prefix,
		SecretHash:  HashSecret(rawSecret),
		Creator:     b.Principal,
		Permissions: dedup,
		ExpiresAt:   req.ExpiresAt,
		CreatedAt:   now,
		UpdatedAt:   now,
	}
	if err := s.cfg.Store.Create(ctx, key); err != nil {
		return IssuedKey{}, err
	}
	return IssuedKey{Key: key, Secret: rawSecret}, nil
}

// Rotate generates a fresh secret for keyID while keeping the previous secret
// valid for gracePeriod so clients can switch with zero downtime.
func (s *Service) Rotate(ctx context.Context, authz policy.Authorizer, keyID string, gracePeriod time.Duration) (IssuedKey, error) {
	if err := policy.Require(ctx, authz, s.permManage(), nil); err != nil {
		return IssuedKey{}, err
	}
	if gracePeriod < 0 {
		return IssuedKey{}, ErrInvalid
	}
	b, _ := scope.Current(ctx)
	existing, err := s.cfg.Store.Get(ctx, b.Ref, keyID)
	if err != nil {
		return IssuedKey{}, err
	}
	if existing.RevokedAt != nil {
		return IssuedKey{}, ErrRevoked
	}
	now := s.now()
	if existing.ExpiresAt != nil && !existing.ExpiresAt.After(now) {
		return IssuedKey{}, ErrExpired
	}
	// Prevent privilege escalation via rotation: caller must hold every permission granted to the key.
	for _, p := range existing.Permissions {
		if err := authz.Authorize(ctx, p); err != nil {
			return IssuedKey{}, fmt.Errorf("%w: caller lacks permission %q", ErrPermissionEscalation, p)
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
	if err := policy.Require(ctx, authz, s.permManage(), nil); err != nil {
		return err
	}
	b, _ := scope.Current(ctx)
	if err := s.cfg.Store.RevokeWithReason(ctx, b.Ref, keyID, strings.TrimSpace(reason), s.now()); err != nil {
		return err
	}
	if s.cfg.OnRevoked != nil {
		s.cfg.OnRevoked(ctx, b.Ref, keyID)
	}
	return nil
}

// List lists all API Keys inside the active scope.
func (s *Service) List(ctx context.Context, authz policy.Authorizer) ([]APIKey, error) {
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
	if ctx == nil || strings.TrimSpace(creator.Kind) == "" || strings.TrimSpace(creator.ID) == "" {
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
	if window <= 0 || scope.Validate(target) != nil {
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
		if s.cfg.OnExpiring != nil {
			if err := s.cfg.OnExpiring(ctx, k); err != nil {
				if rel, ok := s.cfg.Store.(expiryNotificationReleaser); ok {
					_ = rel.ReleaseExpiryNotificationClaim(ctx, target, k.ID, now)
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

// Verify implements security/identity.Verifier for system-to-system API keys.
// Supports active and in-grace-window rotated secrets, rejects revoked/expired
// keys immediately, and always mints PrincipalService (never PrincipalUser).
func (s *Service) Verify(ctx context.Context, cred secid.Credential) (secid.Result, error) {
	if s == nil || s.cfg.Store == nil || ctx == nil || cred.Kind != secid.APIKeyKind || strings.TrimSpace(cred.Value) == "" {
		return secid.Result{}, secid.ErrUnauthenticated
	}
	hash := HashSecret(cred.Value)
	k, err := s.cfg.Store.FindBySecretHash(ctx, hash)
	if err != nil {
		return secid.Result{}, secid.ErrUnauthenticated
	}
	now := s.now()
	if k.RevokedAt != nil {
		return secid.Result{}, secid.ErrUnauthenticated
	}
	if k.ExpiresAt != nil && !k.ExpiresAt.After(now) {
		return secid.Result{}, secid.ErrUnauthenticated
	}
	// If matched via previous rotated secret, enforce grace period strictly in constant time.
	if subtle.ConstantTimeCompare([]byte(k.SecretHash), []byte(hash)) != 1 {
		if subtle.ConstantTimeCompare([]byte(k.PrevSecretHash), []byte(hash)) != 1 || k.PrevExpiresAt == nil || !k.PrevExpiresAt.After(now) {
			return secid.Result{}, secid.ErrUnauthenticated
		}
	}
	_ = s.cfg.Store.TouchLastUsed(ctx, k.Scope, k.ID, now)
	return secid.Result{
		Status:     secid.StatusAuthenticated,
		Principal:  k.PrincipalRef(),
		Tenant:     k.Scope.TenantID,
		Method:     secid.MethodAPIKey,
		Assurances: []string{"apikey"},
	}, nil
}

// Authorizer returns a policy.Authorizer that enforces the API Key's exact
// granted permission ceiling (and optionally delegates to a base authorizer
// for non-API-key principals).
func (s *Service) Authorizer(base policy.Authorizer) policy.Authorizer {
	return &keyAuthorizer{svc: s, base: base}
}

type keyAuthorizer struct {
	svc  *Service
	base policy.Authorizer
}

func rulesExplicitlyDenied(r policy.Rules) bool {
	return r.User == policy.Deny || slices.Contains(r.Roles, policy.Deny) || r.Tenant == policy.Deny || r.System == policy.Deny
}

func (a *keyAuthorizer) Authorize(ctx context.Context, permission string) error {
	b, ok := scope.Current(ctx)
	if !ok {
		return scope.ErrDenied
	}
	if b.Principal.Kind == secid.PrincipalService && strings.HasPrefix(b.Principal.ID, "apikey:") {
		keyID := strings.TrimPrefix(b.Principal.ID, "apikey:")
		k, err := a.svc.cfg.Store.Get(ctx, b.Ref, keyID)
		if err != nil || k.RevokedAt != nil || (k.ExpiresAt != nil && !k.ExpiresAt.After(a.svc.now())) {
			return scope.ErrDenied
		}
		if !slices.Contains(k.Permissions, permission) {
			return scope.ErrDenied
		}
		if a.base != nil {
			if ga, ok := a.base.(*policy.GrantAuthorizer); ok {
				if ga == nil || ga.Store == nil {
					return scope.ErrDenied
				}
				if ga.Registry != nil {
					if err := ga.Registry.ValidateForScope(permission, b.Ref.Kind); err != nil {
						return scope.ErrDenied
					}
				}
				roleIDs, err := ga.Store.PrincipalRoleIDs(ctx, b.Ref, b.Principal)
				if err != nil {
					return err
				}
				if ga.Registry != nil {
					for _, anc := range ga.Registry.Ancestors(permission) {
						ancRules, err := ga.Store.SnapshotRules(ctx, b.Ref, b.Principal, roleIDs, anc)
						if err != nil {
							return err
						}
						if rulesExplicitlyDenied(ancRules) {
							return scope.ErrDenied
						}
					}
				}
				rules, err := ga.Store.SnapshotRules(ctx, b.Ref, b.Principal, roleIDs, permission)
				if err != nil {
					return err
				}
				if rulesExplicitlyDenied(rules) {
					return scope.ErrDenied
				}
			} else if err := a.base.Authorize(ctx, permission); err != nil {
				return err
			}
		}
		return nil
	}
	if a.base != nil {
		return a.base.Authorize(ctx, permission)
	}
	return scope.ErrDenied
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
