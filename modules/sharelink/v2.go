package sharelink

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/pangolin-framework/pangolin/kernel/ambient"
	dbport "github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/security/keyring"
	"github.com/pangolin-framework/pangolin/security/scope"
)

const (
	crockfordAlphabet   = "0123456789ABCDEFGHJKMNPQRSTVWXYZ"
	PurposeHolderKey    = "sharelink.holder_key"
	HeaderHolderName    = "X-Share-Holder-Name"
	MaxHolderNameLength = 80
)

var (
	ErrScopeConflict = linkErr{code: "SHARE_SCOPE_CONFLICT", status: http.StatusBadRequest}
	ErrRateLimited   = linkErr{code: "SHARELINK_RATE_LIMITED", status: http.StatusTooManyRequests}
	ErrHolderInvalid = linkErr{code: "SHARELINK_HOLDER_INVALID", status: http.StatusUnauthorized}
)

// ShortCodeStore is optionally implemented by stores supporting v0.11.0 Crockford short codes.
type ShortCodeStore interface {
	SetShortCodeHash(ctx context.Context, tenantID, scopeKind, scopeID, id, shortCodeHash string) error
	GetByShortCodeHash(ctx context.Context, shortCodeHash string) (Link, bool, error)
}

// FailureLimiter throttles ONLY invalid/missing/expired/revoked short-code attempts.
type FailureLimiter interface {
	AllowFailure(ctx context.Context, tenantID, clientIP string) (allowed bool, retryAfter time.Duration, err error)
}

// NormalizeShortCode canonicalizes a Crockford Base32 short code: uppercases,
// strips dashes/spaces, and maps I/L -> 1 and O -> 0.
func NormalizeShortCode(code string) (string, error) {
	var b strings.Builder
	for _, r := range strings.ToUpper(strings.TrimSpace(code)) {
		if r == '-' || r == ' ' {
			continue
		}
		switch r {
		case 'I', 'L':
			r = '1'
		case 'O':
			r = '0'
		}
		if !strings.ContainsRune(crockfordAlphabet, r) {
			return "", ErrInvalid
		}
		b.WriteRune(r)
	}
	norm := b.String()
	if len(norm) < 6 || len(norm) > 24 {
		return "", ErrInvalid
	}
	return norm, nil
}

// GenerateShortCode produces a human-typeable Crockford Base32 code grouped by hyphens.
func GenerateShortCode(length int) (string, error) {
	if length < 6 {
		length = 8
	}
	if length > 24 {
		length = 24
	}
	buf := make([]byte, length)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	var out strings.Builder
	for i := 0; i < length; i++ {
		if i > 0 && i%4 == 0 {
			out.WriteByte('-')
		}
		out.WriteByte(crockfordAlphabet[int(buf[i])%len(crockfordAlphabet)])
	}
	return out.String(), nil
}

// HashShortCode normalizes and hashes a Crockford Base32 short code with SHA-256.
func HashShortCode(code string) (string, error) {
	norm, err := NormalizeShortCode(code)
	if err != nil {
		return "", err
	}
	return HashToken("short:" + norm), nil
}

// ValidateHolderName validates X-Share-Holder-Name (bounded length, no control chars).
func ValidateHolderName(name string) (string, error) {
	t := strings.TrimSpace(name)
	if t == "" {
		return "", nil
	}
	if utf8.RuneCountInString(t) > MaxHolderNameLength {
		return "", ErrInvalid
	}
	for _, r := range t {
		if unicode.IsControl(r) {
			return "", ErrInvalid
		}
	}
	return t, nil
}

// HolderClaims represents a stateless anonymous guest session handle sealed with keyring.
type HolderClaims struct {
	TenantID  string `json:"tid"`
	ShareID   string `json:"sid"`
	HolderUID string `json:"hid"`
	Name      string `json:"name,omitempty"`
	IssuedAt  int64  `json:"iat"`
	ExpiresAt int64  `json:"exp"`
}

// IssueHolderKey seals a stateless anonymous guest handle with AES-256-GCM.
func IssueHolderKey(ctx context.Context, ring keyring.KeyRing, tenantID, shareID, holderName string, ttl time.Duration, now time.Time) (string, HolderClaims, error) {
	if ctx == nil || ring == nil || strings.TrimSpace(tenantID) == "" || strings.TrimSpace(shareID) == "" || ttl <= 0 {
		return "", HolderClaims{}, ErrInvalid
	}
	cleanName, err := ValidateHolderName(holderName)
	if err != nil {
		return "", HolderClaims{}, err
	}
	key, err := ring.Active(ctx, PurposeHolderKey)
	if err != nil {
		return "", HolderClaims{}, err
	}
	rawKey, err := key.SymmetricKey()
	if err != nil {
		return "", HolderClaims{}, err
	}
	defer clear(rawKey)
	claims := HolderClaims{
		TenantID:  tenantID,
		ShareID:   shareID,
		HolderUID: "shh_" + rand.Text(),
		Name:      cleanName,
		IssuedAt:  now.UTC().Unix(),
		ExpiresAt: now.UTC().Add(ttl).Unix(),
	}
	payload, err := json.Marshal(claims)
	if err != nil {
		return "", HolderClaims{}, err
	}
	block, err := aes.NewCipher(rawKey)
	if err != nil {
		return "", HolderClaims{}, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return "", HolderClaims{}, err
	}
	nonce := make([]byte, aead.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return "", HolderClaims{}, err
	}
	sealed := aead.Seal(nonce, nonce, payload, []byte("pangolin-share-holder-v1"))
	return "shk:" + key.ID + ":" + base64.RawURLEncoding.EncodeToString(sealed), claims, nil
}

// VerifyHolderKey decrypts and verifies a stateless guest HolderKey against shareID and now.
func VerifyHolderKey(ctx context.Context, ring keyring.KeyRing, token, expectedTenantID, expectedShareID string, now time.Time) (HolderClaims, error) {
	if ctx == nil || ring == nil || !strings.HasPrefix(token, "shk:") {
		return HolderClaims{}, ErrHolderInvalid
	}
	rest := strings.TrimPrefix(token, "shk:")
	sep := strings.IndexByte(rest, ':')
	if sep <= 0 || sep == len(rest)-1 {
		return HolderClaims{}, ErrHolderInvalid
	}
	kid := rest[:sep]
	sealed, err := base64.RawURLEncoding.DecodeString(rest[sep+1:])
	if err != nil {
		return HolderClaims{}, ErrHolderInvalid
	}
	key, err := ring.Get(ctx, PurposeHolderKey, kid)
	if err != nil || (key.State != keyring.StateActive && key.State != keyring.StateRetiring) {
		return HolderClaims{}, ErrHolderInvalid
	}
	rawKey, err := key.SymmetricKey()
	if err != nil {
		return HolderClaims{}, ErrHolderInvalid
	}
	defer clear(rawKey)
	block, err := aes.NewCipher(rawKey)
	if err != nil {
		return HolderClaims{}, ErrHolderInvalid
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return HolderClaims{}, ErrHolderInvalid
	}
	ns := aead.NonceSize()
	if len(sealed) < ns+aead.Overhead() {
		return HolderClaims{}, ErrHolderInvalid
	}
	plain, err := aead.Open(nil, sealed[:ns], sealed[ns:], []byte("pangolin-share-holder-v1"))
	if err != nil {
		return HolderClaims{}, ErrHolderInvalid
	}
	var claims HolderClaims
	if err := json.Unmarshal(plain, &claims); err != nil {
		return HolderClaims{}, ErrHolderInvalid
	}
	if claims.TenantID != expectedTenantID || claims.ShareID != expectedShareID || claims.HolderUID == "" {
		return HolderClaims{}, ErrHolderInvalid
	}
	if now.UTC().Unix() >= claims.ExpiresAt {
		return HolderClaims{}, ErrExpired
	}
	return claims, nil
}

type shareAmbient struct {
	grant     Grant
	present   bool
	suspended bool
}

var shareVar = ambient.New[shareAmbient]()

// WithGrant attaches a verified delegated share Grant to ctx.
func WithGrant(ctx context.Context, g Grant) context.Context {
	if ctx == nil {
		return nil
	}
	return uow.AttachSlot(shareVar.With(ctx, shareAmbient{grant: g, present: true}), shareVar)
}

// ActiveGrant returns the active delegated share Grant unless suspended.
func ActiveGrant(ctx context.Context) (Grant, bool) {
	if ctx == nil {
		return Grant{}, false
	}
	cur, ok := shareVar.Current(ctx)
	if !ok || !cur.present || cur.suspended {
		return Grant{}, false
	}
	return cur.grant, true
}

// Suspend disables delegated share credentials on management endpoints to
// prevent share holders from minting new shares or extending their own TTL.
func Suspend(ctx context.Context) context.Context {
	if ctx == nil {
		return nil
	}
	cur, ok := shareVar.Current(ctx)
	if !ok {
		return ctx
	}
	cur.suspended = true
	return shareVar.With(ctx, cur)
}

// IncludeSharedSQL synthesizes a dialect-neutral CrossBoundaryAccessScope SQL
// predicate OR-ing delegated share resource IDs explicitly granted for action.
func IncludeSharedSQL(ctx context.Context, d dbport.Dialect, idExpr, resourceType, action string, startArgIndex int) (string, []any, bool) {
	g, ok := ActiveGrant(ctx)
	if !ok || g.ResourceType != resourceType || g.Action != action {
		return "", nil, false
	}
	de := d.Effective()
	clause := fmt.Sprintf("(%s = %s)", idExpr, de.Placeholder(startArgIndex))
	return clause, []any{g.ResourceID}, true
}

// AssignShortCode generates and persists a new Crockford Base32 short code for id,
// invalidating any previous short code while preserving all link settings.
func (s *Service) AssignShortCode(ctx context.Context, id string) (string, error) {
	scStore, ok := s.store.(ShortCodeStore)
	if !ok {
		return "", errors.New("SHARELINK_SHORT_CODE_UNSUPPORTED")
	}
	b, ok := scope.Current(ctx)
	if !ok {
		return "", scope.ErrDenied
	}
	code, err := GenerateShortCode(8)
	if err != nil {
		return "", err
	}
	hash, err := HashShortCode(code)
	if err != nil {
		return "", err
	}
	if err := scStore.SetShortCodeHash(ctx, b.Ref.TenantID, b.Ref.Kind, b.Ref.ID, id, hash); err != nil {
		return "", err
	}
	return code, nil
}

// RedeemShortCode redeems a Crockford Base32 short code, deducting failureLimiter
// ONLY on invalid, missing, expired, or revoked attempts.
func (s *Service) RedeemShortCode(ctx context.Context, code, action, clientIP string, limiter FailureLimiter) (Grant, error) {
	scStore, ok := s.store.(ShortCodeStore)
	if !ok {
		return Grant{}, errors.New("SHARELINK_SHORT_CODE_UNSUPPORTED")
	}
	tenantHint := ""
	if b, ok := scope.Current(ctx); ok {
		tenantHint = b.Ref.TenantID
	}
	recordFailure := func(retErr error) (Grant, error) {
		if limiter != nil {
			allowed, _, lErr := limiter.AllowFailure(ctx, tenantHint, clientIP)
			if lErr != nil {
				return Grant{}, lErr
			}
			if !allowed {
				return Grant{}, ErrRateLimited
			}
		}
		return Grant{}, retErr
	}
	hash, err := HashShortCode(code)
	if err != nil {
		return recordFailure(err)
	}
	link, found, err := scStore.GetByShortCodeHash(ctx, hash)
	if err != nil {
		return Grant{}, err
	}
	if !found {
		return recordFailure(ErrNotFound)
	}
	tenantHint = link.TenantID
	now := s.now().UTC()
	if link.RevokedAt != nil {
		return recordFailure(ErrRevoked)
	}
	if link.ExpiresAt != nil && !now.Before(*link.ExpiresAt) {
		return recordFailure(ErrExpired)
	}
	authenticated := false
	if b, ok := scope.Current(ctx); ok && b.Principal.ID != "" {
		authenticated = true
	} else if s.identity != nil {
		if p, _, ok := s.identity(ctx); ok && p.ID != "" {
			authenticated = true
		}
	}
	if !link.AllowAnonymous && !authenticated {
		return Grant{}, ErrAuthRequired
	}
	if !containsAction(link.AllowedActions, action) {
		return Grant{}, ErrActionDenied
	}
	updated, err := s.store.ConsumeUse(ctx, link.ID, now)
	if err != nil {
		if errors.Is(err, ErrRevoked) || errors.Is(err, ErrExpired) || errors.Is(err, ErrNotFound) {
			return recordFailure(err)
		}
		return Grant{}, err
	}
	rem := int64(-1)
	if updated.MaxUses > 0 {
		rem = max(0, updated.MaxUses-updated.UsedCount)
	}
	return Grant{
		LinkID:         link.ID,
		Owner:          scope.ScopeRef{TenantID: link.TenantID, Kind: link.ScopeKind, ID: link.ScopeID},
		ResourceType:   link.ResourceType,
		ResourceID:     link.ResourceID,
		Action:         strings.TrimSpace(action),
		AllowedActions: append([]string(nil), link.AllowedActions...),
		RemainingUses:  rem,
	}, nil
}

func containsAction(actions []string, target string) bool {
	t := strings.TrimSpace(target)
	for _, a := range actions {
		if a == t {
			return true
		}
	}
	return false
}
