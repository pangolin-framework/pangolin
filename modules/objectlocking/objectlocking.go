// Package objectlocking implements WebDAV RFC 4918-style checkout edit locks
// for collaborative business documents across HTTP requests. Only the SHA-256
// hash of each one-time LockToken is persisted.
package objectlocking

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/ambient"
	"github.com/pangolin-framework/pangolin/kernel/clock"
	dbport "github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/platform/audit"
	"github.com/pangolin-framework/pangolin/security/policy"
	"github.com/pangolin-framework/pangolin/security/scope"
)

const (
	TokenPrefix     = "lkt_"
	HeaderLockToken = "X-Lock-Token"
	DefaultTTL      = 15 * time.Minute
	MaxTTL          = 24 * time.Hour
)

var (
	ErrInvalid  = lockErr{code: "OBJECTLOCK_INVALID", status: http.StatusBadRequest}
	ErrLocked   = lockErr{code: "OBJECT_LOCKED", status: http.StatusLocked}
	ErrNotFound = lockErr{code: "OBJECTLOCK_NOT_FOUND", status: http.StatusNotFound}
)

type lockErr struct {
	code   string
	status int
}

func (e lockErr) Error() string   { return e.code }
func (e lockErr) Code() string    { return e.code }
func (e lockErr) HTTPStatus() int { return e.status }

// Target identifies one lockable polymorphic object inside the active owner scope.
type Target struct {
	ObjectType string
	ObjectID   string
}

func validateTarget(t Target) error {
	if strings.TrimSpace(t.ObjectType) == "" || strings.TrimSpace(t.ObjectType) != t.ObjectType || len(t.ObjectType) > 128 {
		return ErrInvalid
	}
	if strings.TrimSpace(t.ObjectID) == "" || strings.TrimSpace(t.ObjectID) != t.ObjectID || len(t.ObjectID) > 128 {
		return ErrInvalid
	}
	return nil
}

// Lock stores non-secret checkout lock metadata (only SHA-256 TokenHash is persisted).
type Lock struct {
	TenantID            string             `json:"tenant_id"`
	ScopeKind           string             `json:"scope_kind"`
	ScopeID             string             `json:"scope_id"`
	ObjectType          string             `json:"object_type"`
	ObjectID            string             `json:"object_id"`
	TokenHash           string             `json:"-"`
	Holder              scope.PrincipalRef `json:"holder"`
	AcquiredAt          time.Time          `json:"acquired_at"`
	ExpiresAt           time.Time          `json:"expires_at"`
	Reason              string             `json:"reason,omitempty"`
}

// ambientState holds request-scoped lock token or explicit system bypass.
type ambientState struct {
	token        string
	bypassReason string
}

var lockStateVar = ambient.New[ambientState]()

// WithToken attaches a caller-supplied lock token to ctx. Automatically cleared
// on uow.Detach(ctx) and never inherited by background workers/consumers.
func WithToken(ctx context.Context, rawToken string) context.Context {
	if ctx == nil {
		return nil
	}
	tok := strings.TrimSpace(rawToken)
	cur, _ := lockStateVar.Current(ctx)
	cur.token = tok
	return uow.AttachSlot(lockStateVar.With(ctx, cur), lockStateVar)
}

// TokenFromContext returns the active checkout lock token hash if presented.
func TokenFromContext(ctx context.Context) (string, bool) {
	if ctx == nil {
		return "", false
	}
	cur, ok := lockStateVar.Current(ctx)
	if !ok || cur.token == "" {
		return "", false
	}
	return cur.token, true
}

// WithSystemBypass authorizes an explicit background/system mutation to bypass
// human checkout locks (for example automatic workflow expiry or settlement).
func WithSystemBypass(ctx context.Context, reason string) context.Context {
	if ctx == nil {
		return nil
	}
	r := strings.TrimSpace(reason)
	if r == "" {
		return ctx
	}
	cur, _ := lockStateVar.Current(ctx)
	cur.bypassReason = r
	return uow.AttachSlot(lockStateVar.With(ctx, cur), lockStateVar)
}

// BypassFromContext reports whether ctx carries an explicit system lock bypass.
func BypassFromContext(ctx context.Context) (string, bool) {
	if ctx == nil {
		return "", false
	}
	cur, ok := lockStateVar.Current(ctx)
	if !ok || cur.bypassReason == "" {
		return "", false
	}
	return cur.bypassReason, true
}

// HashToken hashes a raw lock token with SHA-256 hex encoding.
func HashToken(rawToken string) string {
	sum := sha256.Sum256([]byte(strings.TrimSpace(rawToken)))
	return hex.EncodeToString(sum[:])
}

func generateToken() (string, error) {
	var raw [32]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", err
	}
	return TokenPrefix + base64.RawURLEncoding.EncodeToString(raw[:]), nil
}

// Store persists checkout edit locks across PostgreSQL, MySQL, and SQLite.
type Store interface {
	Acquire(ctx context.Context, lock Lock, now time.Time) (bool, error)
	Get(ctx context.Context, target Target) (Lock, bool, error)
	Refresh(ctx context.Context, target Target, tokenHash string, now, expiresAt time.Time) (Lock, error)
	Release(ctx context.Context, target Target, tokenHash string) error
	ForceBreak(ctx context.Context, target Target) (Lock, bool, error)
}

// Service coordinates checkout locking, token verification, and audited Break.
type Service struct {
	store    Store
	clock    clock.Clock
	auditRec audit.Recorder
	onBreak  func(ctx context.Context, broken Lock, actor scope.PrincipalRef, reason string) error
}

// Option customizes Service.
type Option func(*Service)

func WithClock(c clock.Clock) Option {
	return func(s *Service) {
		if c != nil {
			s.clock = c
		}
	}
}

func WithAuditRecorder(rec audit.Recorder) Option {
	return func(s *Service) { s.auditRec = rec }
}

func WithBreakHook(fn func(ctx context.Context, broken Lock, actor scope.PrincipalRef, reason string) error) Option {
	return func(s *Service) { s.onBreak = fn }
}

// NewService creates an objectlocking Service.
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

func (s *Service) now() time.Time { return clock.Effective(s.clock).Now().UTC() }

// Acquire grants an exclusive checkout lock, returning the raw LockToken once.
func (s *Service) Acquire(ctx context.Context, target Target, ttl time.Duration, reason string) (Lock, string, error) {
	if ctx == nil || validateTarget(target) != nil {
		return Lock{}, "", ErrInvalid
	}
	b, ok := scope.Current(ctx)
	if !ok {
		return Lock{}, "", scope.ErrDenied
	}
	if ttl <= 0 {
		ttl = DefaultTTL
	}
	if ttl > MaxTTL {
		ttl = MaxTTL
	}
	rawTok, err := generateToken()
	if err != nil {
		return Lock{}, "", err
	}
	now := s.now()
	lock := Lock{
		TenantID:   b.Ref.TenantID,
		ScopeKind:  b.Ref.Kind,
		ScopeID:    b.Ref.ID,
		ObjectType: target.ObjectType,
		ObjectID:   target.ObjectID,
		TokenHash:  HashToken(rawTok),
		Holder:     b.Principal,
		AcquiredAt: now,
		ExpiresAt:  now.Add(ttl),
		Reason:     strings.TrimSpace(reason),
	}
	acquired, err := s.store.Acquire(ctx, lock, now)
	if err != nil {
		return Lock{}, "", err
	}
	if !acquired {
		return Lock{}, "", ErrLocked
	}
	return lock, rawTok, nil
}

// VerifyWrite enforces checkout-lock ownership before a mutation executes.
// Even the same principal in another tab is rejected unless presenting the token.
func (s *Service) VerifyWrite(ctx context.Context, target Target, explicitToken string) error {
	if ctx == nil || validateTarget(target) != nil {
		return ErrInvalid
	}
	if _, bypass := BypassFromContext(ctx); bypass {
		return nil
	}
	lock, found, err := s.store.Get(ctx, target)
	if err != nil {
		return err
	}
	if !found || !lock.ExpiresAt.After(s.now()) {
		return nil
	}
	tok := strings.TrimSpace(explicitToken)
	if tok == "" {
		tok, _ = TokenFromContext(ctx)
	}
	if tok == "" {
		return ErrLocked
	}
	presentedHash := HashToken(tok)
	if subtle.ConstantTimeCompare([]byte(presentedHash), []byte(lock.TokenHash)) != 1 {
		return ErrLocked
	}
	return nil
}

// Refresh extends an active lock owned by the presented token.
func (s *Service) Refresh(ctx context.Context, target Target, rawToken string, ttl time.Duration) (Lock, error) {
	if ctx == nil || validateTarget(target) != nil || strings.TrimSpace(rawToken) == "" {
		return Lock{}, ErrInvalid
	}
	if ttl <= 0 {
		ttl = DefaultTTL
	}
	if ttl > MaxTTL {
		ttl = MaxTTL
	}
	now := s.now()
	return s.store.Refresh(ctx, target, HashToken(rawToken), now, now.Add(ttl))
}

// Release idempotently releases a lock matching rawToken.
func (s *Service) Release(ctx context.Context, target Target, rawToken string) error {
	if ctx == nil || validateTarget(target) != nil || strings.TrimSpace(rawToken) == "" {
		return ErrInvalid
	}
	return s.store.Release(ctx, target, HashToken(rawToken))
}

// Break forcefully removes a lock when caller holds permission (e.g. "<resource>.lock.break")
// and atomically writes a mandatory platform/audit record in the active writable UOW.
func (s *Service) Break(ctx context.Context, authz policy.Authorizer, permission string, target Target, reason string) error {
	if ctx == nil || authz == nil || strings.TrimSpace(permission) == "" || validateTarget(target) != nil {
		return ErrInvalid
	}
	b, ok := scope.Current(ctx)
	if !ok {
		return scope.ErrDenied
	}
	if err := policy.Require(ctx, authz, permission, nil); err != nil {
		return err
	}
	if err := uow.Check(ctx, true); err != nil {
		return err
	}
	broken, found, err := s.store.ForceBreak(ctx, target)
	if err != nil {
		return err
	}
	if !found {
		return ErrNotFound
	}
	rec := s.auditRec
	rec.Clock = s.clock
	ar := audit.Record{
		Action:   "objectlock.break",
		Resource: target.ObjectType + ":" + target.ObjectID,
		Result:   "broken",
		Trace:    "lock-break",
	}
	ar.Extra.Set("holder_id", broken.Holder.ID)
	if r := strings.TrimSpace(reason); r != "" {
		ar.Extra.Set("reason", r)
	}
	if err := rec.Record(ctx, ar); err != nil {
		return errors.Join(ErrInvalid, err)
	}
	if s.onBreak != nil {
		return s.onBreak(ctx, broken, b.Principal, reason)
	}
	return nil
}

// EntityLockWhereClause renders the atomic single-SQL WHERE predicate for
// aggregates embedding domain.Lockable, returning placeholders starting at startArgIndex.
func EntityLockWhereClause(d dbport.Dialect, now time.Time, presentedTokenHash string, startArgIndex int) (string, []any) {
	de := d.Effective()
	ts := dbport.TimestampParam(de, now.UTC())
	i := startArgIndex
	clause := fmt.Sprintf(
		"(lock_token_hash IS NULL OR lock_token_hash = '' OR lock_expires_at <= %s OR lock_token_hash = %s)",
		de.Placeholder(i), de.Placeholder(i+1),
	)
	return clause, []any{ts, presentedTokenHash}
}
