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
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	secid "github.com/pangolin-framework/pangolin/security/identity"
	"github.com/pangolin-framework/pangolin/security/policy"
	"github.com/pangolin-framework/pangolin/security/scope"
)

var (
	ErrInvalid              = errors.New("APIKEY_INVALID")
	ErrNotFound             = errors.New("APIKEY_NOT_FOUND")
	ErrRevoked              = errors.New("APIKEY_REVOKED")
	ErrExpired              = errors.New("APIKEY_EXPIRED")
	ErrPermissionEscalation = errors.New("APIKEY_PERMISSION_ESCALATION")
)

const (
	PermissionRead   = "apikeys.read"
	PermissionManage = "apikeys.manage"
)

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
	Rotate(ctx context.Context, target scope.ScopeRef, keyID, newPrefix, newSecretHash, prevSecretHash string, prevExpiresAt *time.Time, now time.Time) (APIKey, error)
	Revoke(ctx context.Context, target scope.ScopeRef, keyID string, at time.Time) error
	TouchLastUsed(ctx context.Context, target scope.ScopeRef, keyID string, at time.Time) error
	ListExpiringUnnotified(ctx context.Context, target scope.ScopeRef, now, cutoff time.Time) ([]APIKey, error)
	MarkExpiryNotified(ctx context.Context, target scope.ScopeRef, keyID string, at time.Time) error
}

// Config configures the API Key Service.
type Config struct {
	Store Store
	Clock func() time.Time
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
	if cfg.Clock == nil {
		cfg.Clock = func() time.Time { return time.Now().UTC() }
	}
	return &Service{cfg: cfg}, nil
}

func (s *Service) now() time.Time { return s.cfg.Clock().UTC() }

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
	if err := policy.Require(ctx, authz, PermissionManage, nil); err != nil {
		return IssuedKey{}, err
	}
	b, _ := scope.Current(ctx)
	req.Name = strings.TrimSpace(req.Name)
	if req.Name == "" || len(req.Permissions) == 0 {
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

	id := newID("ak")
	prefix, rawSecret := generateAPIKeySecret()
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
	if err := policy.Require(ctx, authz, PermissionManage, nil); err != nil {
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
	prefix, rawSecret := generateAPIKeySecret()
	var prevExp *time.Time
	var prevHash string
	if gracePeriod > 0 {
		t := now.Add(gracePeriod)
		prevExp = &t
		prevHash = existing.SecretHash
	}
	updated, err := s.cfg.Store.Rotate(ctx, b.Ref, keyID, prefix, HashSecret(rawSecret), prevHash, prevExp, now)
	if err != nil {
		return IssuedKey{}, err
	}
	return IssuedKey{Key: updated, Secret: rawSecret}, nil
}

// Revoke immediately revokes keyID and triggers OnRevoked (e.g. to disconnect
// live realtime sessions).
func (s *Service) Revoke(ctx context.Context, authz policy.Authorizer, keyID string) error {
	if err := policy.Require(ctx, authz, PermissionManage, nil); err != nil {
		return err
	}
	b, _ := scope.Current(ctx)
	if err := s.cfg.Store.Revoke(ctx, b.Ref, keyID, s.now()); err != nil {
		return err
	}
	if s.cfg.OnRevoked != nil {
		s.cfg.OnRevoked(ctx, b.Ref, keyID)
	}
	return nil
}

// List lists all API Keys inside the active scope.
func (s *Service) List(ctx context.Context, authz policy.Authorizer) ([]APIKey, error) {
	if err := policy.Require(ctx, authz, PermissionRead, nil); err != nil {
		return nil, err
	}
	b, _ := scope.Current(ctx)
	return s.cfg.Store.List(ctx, b.Ref)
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
		if s.cfg.OnExpiring != nil {
			if err := s.cfg.OnExpiring(ctx, k); err != nil {
				return notified, err
			}
		}
		if err := s.cfg.Store.MarkExpiryNotified(ctx, target, k.ID, now); err != nil {
			return notified, err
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
	// If matched via previous rotated secret, enforce grace period strictly.
	if k.SecretHash != hash {
		if k.PrevSecretHash != hash || k.PrevExpiresAt == nil || !k.PrevExpiresAt.After(now) {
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

func generateAPIKeySecret() (prefix, secret string) {
	var pBytes [4]byte
	var sBytes [24]byte
	_, _ = rand.Read(pBytes[:])
	_, _ = rand.Read(sBytes[:])
	prefix = "pgak_" + hex.EncodeToString(pBytes[:])
	secret = prefix + "_" + base64.RawURLEncoding.EncodeToString(sBytes[:])
	return prefix, secret
}

func newID(prefix string) string {
	var b [12]byte
	_, _ = rand.Read(b[:])
	return prefix + "_" + hex.EncodeToString(b[:])
}

var _ secid.Verifier = (*Service)(nil)
