// Package sharelink implements owner-issued scoped share links for individual
// resources. Only the SHA-256 hash of each share token is persisted. Supports
// authenticated-only or anonymous access, expiration, atomic usage caps,
// instant revocation, and audit hooks.
package sharelink

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/platform/audit"
	"github.com/pangolin-framework/pangolin/security/policy"
	"github.com/pangolin-framework/pangolin/security/scope"
)

const (
	PermissionRead   = "sharelink.links.read"
	PermissionManage = "sharelink.links.manage"

	TokenPrefix = "shl_"
)

var (
	ErrInvalid        = errors.New("SHARELINK_INVALID")
	ErrNotFound       = linkErr{code: "SHARELINK_NOT_FOUND", status: http.StatusNotFound}
	ErrRevoked        = linkErr{code: "SHARELINK_REVOKED", status: http.StatusForbidden}
	ErrExpired        = linkErr{code: "SHARELINK_EXPIRED", status: http.StatusForbidden}
	ErrUsageExhausted = linkErr{code: "SHARELINK_USAGE_EXHAUSTED", status: http.StatusForbidden}
	ErrActionDenied   = linkErr{code: "SHARELINK_ACTION_DENIED", status: http.StatusForbidden}
	ErrAuthRequired   = linkErr{code: "SHARELINK_AUTH_REQUIRED", status: http.StatusUnauthorized}
)

type linkErr struct {
	code   string
	status int
}

func (e linkErr) Error() string   { return e.code }
func (e linkErr) Code() string    { return e.code }
func (e linkErr) HTTPStatus() int { return e.status }

// RegisterPermissions declares share link permissions.
func RegisterPermissions(b *policy.DefinitionBuilder) error {
	if b == nil {
		return ErrInvalid
	}
	b.AddGroup(policy.PermissionGroup{
		Name:        "sharelink",
		DisplayName: "Share Links",
		Description: "Create, inspect, and revoke scoped resource share links.",
	})
	b.Add(policy.PermissionDefinition{Code: PermissionRead, Group: "sharelink", DisplayName: "Read Share Links"})
	b.Add(policy.PermissionDefinition{Code: PermissionManage, Group: "sharelink", DisplayName: "Manage Share Links"})
	return nil
}

// Link represents one persisted share link (storing only SHA-256 TokenHash).
type Link struct {
	ID             string     `json:"id"`
	TenantID       string     `json:"tenant_id"`
	ScopeKind      string     `json:"scope_kind"`
	ScopeID        string     `json:"scope_id"`
	CreatedBy      string     `json:"created_by"`
	ResourceType   string     `json:"resource_type"`
	ResourceID     string     `json:"resource_id"`
	AllowedActions []string   `json:"allowed_actions"`
	TokenHash      string     `json:"-"` // Raw token is never stored or returned after Create.
	AllowAnonymous bool       `json:"allow_anonymous"`
	MaxUses        int64      `json:"max_uses"` // 0 = unlimited.
	UsedCount      int64      `json:"used_count"`
	ExpiresAt      *time.Time `json:"expires_at,omitempty"`
	RevokedAt      *time.Time `json:"revoked_at,omitempty"`
	CreatedAt      time.Time  `json:"created_at"`
}

// CreateRequest configures a newly issued share link.
type CreateRequest struct {
	ResourceType   string        `json:"resource_type"`
	ResourceID     string        `json:"resource_id"`
	AllowedActions []string      `json:"allowed_actions"`
	AllowAnonymous bool          `json:"allow_anonymous"`
	MaxUses        int64         `json:"max_uses"`
	TTL            time.Duration `json:"ttl"`
}

// Grant is returned upon successful share link redemption.
type Grant struct {
	LinkID         string         `json:"link_id"`
	Owner          scope.ScopeRef `json:"owner"`
	ResourceType   string         `json:"resource_type"`
	ResourceID     string         `json:"resource_id"`
	Action         string         `json:"action"`
	AllowedActions []string       `json:"allowed_actions"`
	RemainingUses  int64          `json:"remaining_uses"` // -1 when unlimited.
}

// AuditEvent describes one sharelink audit occurrence.
type AuditEvent struct {
	Action       string
	LinkID       string
	TenantID     string
	ResourceType string
	ResourceID   string
	Result       string
	ActorID      string
}

// AuditSink receives sharelink lifecycle & redemption audit events.
type AuditSink interface {
	RecordShareLinkAudit(ctx context.Context, ev AuditEvent) error
}

// SecurityLogAudit adapts platform/audit.SecurityLog to AuditSink.
type SecurityLogAudit struct {
	Log *audit.SecurityLog
}

func (a SecurityLogAudit) RecordShareLinkAudit(ctx context.Context, ev AuditEvent) error {
	if a.Log == nil {
		return nil
	}
	res := ev.ResourceType + ":" + ev.ResourceID
	if len(res) > 160 {
		res = res[:160]
	}
	return a.Log.Write(ctx, audit.Record{
		Action:   ev.Action,
		Resource: res,
		Result:   ev.Result,
		Trace:    ev.LinkID,
	})
}

// Store persists hashed share links and enforces atomic usage counters.
type Store interface {
	Insert(ctx context.Context, link Link) error
	GetByTokenHash(ctx context.Context, tokenHash string) (Link, bool, error)
	ConsumeUse(ctx context.Context, id string, now time.Time) (Link, error)
	Revoke(ctx context.Context, tenantID, scopeKind, scopeID, id string, revokedAt time.Time) error
	ListByOwner(ctx context.Context, tenantID, scopeKind, scopeID, resourceType, resourceID string) ([]Link, error)
}

// HashToken deterministically hashes a raw share token using SHA-256.
func HashToken(rawToken string) string {
	sum := sha256.Sum256([]byte(strings.TrimSpace(rawToken)))
	return hex.EncodeToString(sum[:])
}

func generateToken() (string, error) {
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	return TokenPrefix + base64.RawURLEncoding.EncodeToString(raw), nil
}

// Service manages share link issuance, redemption, revocation, and auditing.
type Service struct {
	store    Store
	audit    AuditSink
	identity scope.IdentityReader
	clock    clock.Clock
}

func (s *Service) now() time.Time { return clock.Effective(s.clock).Now().UTC() }

type Option func(*Service)

func WithAudit(sink AuditSink) Option {
	return func(s *Service) { s.audit = sink }
}

func WithIdentityReader(reader scope.IdentityReader) Option {
	return func(s *Service) { s.identity = reader }
}

func WithClock(c clock.Clock) Option {
	return func(s *Service) {
		if c != nil {
			s.clock = c
		}
	}
}

func NewService(store Store, opts ...Option) (*Service, error) {
	if store == nil {
		return nil, ErrInvalid
	}
	s := &Service{store: store}
	for _, opt := range opts {
		if opt != nil {
			opt(s)
		}
	}
	s.clock = clock.Effective(s.clock)
	return s, nil
}

func (s *Service) emitAudit(ctx context.Context, ev AuditEvent) {
	if s.audit != nil {
		_ = s.audit.RecordShareLinkAudit(ctx, ev)
	}
}

// Create issues a new scoped share link for the active owner and returns the
// persisted Link plus the one-time raw token (only its SHA-256 hash is stored).
func (s *Service) Create(ctx context.Context, req CreateRequest) (Link, string, error) {
	if ctx == nil || strings.TrimSpace(req.ResourceType) == "" || strings.TrimSpace(req.ResourceID) == "" ||
		len(req.AllowedActions) == 0 || req.MaxUses < 0 || req.TTL < 0 {
		return Link{}, "", ErrInvalid
	}
	b, ok := scope.Current(ctx)
	if !ok {
		return Link{}, "", scope.ErrDenied
	}
	actions := make([]string, 0, len(req.AllowedActions))
	for _, a := range req.AllowedActions {
		a = strings.TrimSpace(a)
		if a == "" {
			return Link{}, "", ErrInvalid
		}
		if !slices.Contains(actions, a) {
			actions = append(actions, a)
		}
	}

	rawToken, err := generateToken()
	if err != nil {
		return Link{}, "", err
	}
	now := s.now().UTC()
	var exp *time.Time
	if req.TTL > 0 {
		t := now.Add(req.TTL)
		exp = &t
	}
	link := Link{
		ID:             "shl_" + rand.Text(),
		TenantID:       b.Ref.TenantID,
		ScopeKind:      b.Ref.Kind,
		ScopeID:        b.Ref.ID,
		CreatedBy:      b.Principal.ID,
		ResourceType:   strings.TrimSpace(req.ResourceType),
		ResourceID:     strings.TrimSpace(req.ResourceID),
		AllowedActions: actions,
		TokenHash:      HashToken(rawToken),
		AllowAnonymous: req.AllowAnonymous,
		MaxUses:        req.MaxUses,
		UsedCount:      0,
		ExpiresAt:      exp,
		CreatedAt:      now,
	}
	if err := s.store.Insert(ctx, link); err != nil {
		return Link{}, "", err
	}
	s.emitAudit(ctx, AuditEvent{
		Action:       "sharelink.create",
		LinkID:       link.ID,
		TenantID:     link.TenantID,
		ResourceType: link.ResourceType,
		ResourceID:   link.ResourceID,
		Result:       "created",
		ActorID:      b.Principal.ID,
	})
	return link, rawToken, nil
}

// Redeem validates rawToken against revocation, expiry, authentication
// requirement, allowed action set, and atomic usage cap, returning a Grant.
func (s *Service) Redeem(ctx context.Context, rawToken, action string) (Grant, error) {
	if ctx == nil || strings.TrimSpace(rawToken) == "" || strings.TrimSpace(action) == "" {
		return Grant{}, ErrInvalid
	}
	hash := HashToken(rawToken)
	link, found, err := s.store.GetByTokenHash(ctx, hash)
	if err != nil {
		return Grant{}, err
	}
	if !found {
		return Grant{}, ErrNotFound
	}
	now := s.now().UTC()
	actorID := "anonymous"
	authenticated := false
	if b, ok := scope.Current(ctx); ok && b.Principal.ID != "" {
		authenticated = true
		actorID = b.Principal.ID
	} else if s.identity != nil {
		if p, _, ok := s.identity(ctx); ok && p.ID != "" {
			authenticated = true
			actorID = p.ID
		}
	}

	deny := func(reason string, retErr error) (Grant, error) {
		s.emitAudit(ctx, AuditEvent{
			Action:       "sharelink.redeem",
			LinkID:       link.ID,
			TenantID:     link.TenantID,
			ResourceType: link.ResourceType,
			ResourceID:   link.ResourceID,
			Result:       reason,
			ActorID:      actorID,
		})
		return Grant{}, retErr
	}

	if link.RevokedAt != nil {
		return deny("revoked", ErrRevoked)
	}
	if link.ExpiresAt != nil && !now.Before(*link.ExpiresAt) {
		return deny("expired", ErrExpired)
	}
	if !link.AllowAnonymous && !authenticated {
		return deny("auth_required", ErrAuthRequired)
	}
	if !slices.Contains(link.AllowedActions, strings.TrimSpace(action)) {
		return deny("action_denied", ErrActionDenied)
	}

	updated, err := s.store.ConsumeUse(ctx, link.ID, now)
	if err != nil {
		reason := "error"
		switch {
		case errors.Is(err, ErrUsageExhausted):
			reason = "exhausted"
		case errors.Is(err, ErrRevoked):
			reason = "revoked"
		case errors.Is(err, ErrExpired):
			reason = "expired"
		case errors.Is(err, ErrNotFound):
			reason = "not_found"
		}
		return deny(reason, err)
	}
	rem := int64(-1)
	if updated.MaxUses > 0 {
		rem = max(0, updated.MaxUses-updated.UsedCount)
	}
	s.emitAudit(ctx, AuditEvent{
		Action:       "sharelink.redeem",
		LinkID:       link.ID,
		TenantID:     link.TenantID,
		ResourceType: link.ResourceType,
		ResourceID:   link.ResourceID,
		Result:       "allowed",
		ActorID:      actorID,
	})
	return Grant{
		LinkID:         link.ID,
		Owner:          scope.ScopeRef{TenantID: link.TenantID, Kind: link.ScopeKind, ID: link.ScopeID},
		ResourceType:   link.ResourceType,
		ResourceID:     link.ResourceID,
		Action:         strings.TrimSpace(action),
		AllowedActions: slices.Clone(link.AllowedActions),
		RemainingUses:  rem,
	}, nil
}

// Revoke immediately revokes a share link owned by the active scope.
func (s *Service) Revoke(ctx context.Context, id string) error {
	if ctx == nil || strings.TrimSpace(id) == "" {
		return ErrInvalid
	}
	b, ok := scope.Current(ctx)
	if !ok {
		return scope.ErrDenied
	}
	if err := s.store.Revoke(ctx, b.Ref.TenantID, b.Ref.Kind, b.Ref.ID, id, s.now().UTC()); err != nil {
		return err
	}
	s.emitAudit(ctx, AuditEvent{
		Action:       "sharelink.revoke",
		LinkID:       id,
		TenantID:     b.Ref.TenantID,
		ResourceType: "sharelink",
		ResourceID:   id,
		Result:       "revoked",
		ActorID:      b.Principal.ID,
	})
	return nil
}

// List returns share links owned by the active scope, optionally filtered by resource.
func (s *Service) List(ctx context.Context, resourceType, resourceID string) ([]Link, error) {
	if ctx == nil {
		return nil, ErrInvalid
	}
	b, ok := scope.Current(ctx)
	if !ok {
		return nil, scope.ErrDenied
	}
	return s.store.ListByOwner(ctx, b.Ref.TenantID, b.Ref.Kind, b.Ref.ID, resourceType, resourceID)
}
