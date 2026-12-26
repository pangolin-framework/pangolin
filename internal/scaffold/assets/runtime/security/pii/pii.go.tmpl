// Package pii provides field-level versioned AES-256-GCM encryption bound to
// (tenant, table, column) AAD, deterministic HMAC-SHA256 blind indexes for
// portable exact-match B-Tree lookups across PostgreSQL/MySQL/SQLite, display
// masking helpers, and fail-closed permission-gated unmasking with mandatory
// transactional platform/audit recording.
package pii

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"database/sql/driver"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"unicode/utf8"

	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/platform/audit"
	"github.com/pangolin-framework/pangolin/security/keyring"
	"github.com/pangolin-framework/pangolin/security/policy"
	"github.com/pangolin-framework/pangolin/security/scope"
)

const (
	PurposeEncryption = "pii.encryption"
	PurposeBlindIndex = "pii.blind_index"

	ciphertextPrefix = "pii:v1:"
	defaultRedacted  = "[REDACTED]"
)

var (
	// ErrInvalid indicates invalid PII codec configuration or arguments.
	ErrInvalid = errors.New("PII_INVALID")
	// ErrDecryptFailed indicates ciphertext authentication or format validation failed.
	ErrDecryptFailed = errors.New("PII_DECRYPT_FAILED")
	// ErrAuditRequired indicates unmasking was attempted outside a writable UOW or without audit recording.
	ErrAuditRequired = errors.New("PII_AUDIT_REQUIRED")
)

// NormalizeFunc canonicalizes a plaintext value before computing a blind index.
type NormalizeFunc func(string) string

// NormalizeDefault trims whitespace and lowercases ASCII/Unicode letters.
func NormalizeDefault(s string) string {
	return strings.ToLower(strings.TrimSpace(s))
}

// NormalizeEmail trims whitespace and lowercases email addresses.
func NormalizeEmail(s string) string {
	return strings.ToLower(strings.TrimSpace(s))
}

// NormalizeDigits retains only ASCII digits (useful for phones, tax IDs, bank accounts).
func NormalizeDigits(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); i++ {
		if s[i] >= '0' && s[i] <= '9' {
			b.WriteByte(s[i])
		}
	}
	return b.String()
}

// MaskEmail masks the local part of an email address (e.g. "a***@example.com").
func MaskEmail(s string) string {
	s = strings.TrimSpace(s)
	at := strings.IndexByte(s, '@')
	if at <= 0 || at == len(s)-1 {
		return defaultRedacted
	}
	r, _ := utf8.DecodeRuneInString(s[:at])
	return string(r) + "***" + s[at:]
}

// MaskKeepLast reveals at most the last visible rune count, replacing the prefix with asterisks.
func MaskKeepLast(s string, visible int) string {
	runes := []rune(strings.TrimSpace(s))
	if visible <= 0 || len(runes) <= visible {
		return defaultRedacted
	}
	return strings.Repeat("*", len(runes)-visible) + string(runes[len(runes)-visible:])
}

// MaskPhone masks middle digits of a phone number while keeping short leading/trailing hints.
func MaskPhone(s string) string {
	digits := NormalizeDigits(s)
	if len(digits) < 6 {
		return defaultRedacted
	}
	if len(digits) <= 7 {
		return "***" + digits[len(digits)-3:]
	}
	return digits[:4] + "-***-" + digits[len(digits)-3:]
}

func buildAAD(tenantID, table, column string) []byte {
	var buf []byte
	for _, part := range []string{"pangolin-pii-v1", tenantID, table, column} {
		var lenBuf [4]byte
		binary.BigEndian.PutUint32(lenBuf[:], uint32(len(part)))
		buf = append(buf, lenBuf[:]...)
		buf = append(buf, part...)
	}
	return buf
}

// Codec encrypts/decrypts PII fields and computes tenant-scoped HMAC blind indexes.
type Codec struct {
	ring         keyring.KeyRing
	encPurpose   string
	indexPurpose string
}

// Option customizes Codec purposes.
type Option func(*Codec)

// WithEncryptionPurpose overrides PurposeEncryption.
func WithEncryptionPurpose(purpose string) Option {
	return func(c *Codec) {
		if strings.TrimSpace(purpose) != "" {
			c.encPurpose = strings.TrimSpace(purpose)
		}
	}
}

// WithBlindIndexPurpose overrides PurposeBlindIndex.
func WithBlindIndexPurpose(purpose string) Option {
	return func(c *Codec) {
		if strings.TrimSpace(purpose) != "" {
			c.indexPurpose = strings.TrimSpace(purpose)
		}
	}
}

// NewCodec constructs a PII Codec backed by ring.
func NewCodec(ring keyring.KeyRing, opts ...Option) (*Codec, error) {
	if ring == nil {
		return nil, ErrInvalid
	}
	c := &Codec{
		ring:         ring,
		encPurpose:   PurposeEncryption,
		indexPurpose: PurposeBlindIndex,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(c)
		}
	}
	return c, nil
}

func validBinding(tenantID, table, column string) bool {
	return strings.TrimSpace(tenantID) != "" && strings.TrimSpace(table) != "" && strings.TrimSpace(column) != ""
}

// Encrypt seals plaintext under the active encryption key bound to (tenantID, table, column).
func (c *Codec) Encrypt(ctx context.Context, tenantID, table, column, plaintext string) (string, error) {
	if c == nil || c.ring == nil || ctx == nil || !validBinding(tenantID, table, column) {
		return "", ErrInvalid
	}
	key, err := c.ring.Active(ctx, c.encPurpose)
	if err != nil {
		return "", err
	}
	if key.Algorithm != keyring.AlgAES256GCM || key.State != keyring.StateActive {
		return "", fmt.Errorf("%w: active key for %s must be AES-256-GCM", ErrInvalid, c.encPurpose)
	}
	rawKey, err := key.SymmetricKey()
	if err != nil {
		return "", err
	}
	defer clear(rawKey)

	block, err := aes.NewCipher(rawKey)
	if err != nil {
		return "", err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return "", err
	}
	nonce := make([]byte, aead.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return "", err
	}
	aad := buildAAD(tenantID, table, column)
	sealed := aead.Seal(nonce, nonce, []byte(plaintext), aad)
	return ciphertextPrefix + key.ID + ":" + base64.RawURLEncoding.EncodeToString(sealed), nil
}

func parseCiphertext(ct string) (kid string, sealed []byte, err error) {
	if !strings.HasPrefix(ct, ciphertextPrefix) {
		return "", nil, ErrDecryptFailed
	}
	rest := strings.TrimPrefix(ct, ciphertextPrefix)
	sep := strings.IndexByte(rest, ':')
	if sep <= 0 || sep == len(rest)-1 {
		return "", nil, ErrDecryptFailed
	}
	kid = rest[:sep]
	raw, decErr := base64.RawURLEncoding.DecodeString(rest[sep+1:])
	if decErr != nil || len(raw) == 0 {
		return "", nil, ErrDecryptFailed
	}
	return kid, raw, nil
}

// Decrypt opens ciphertext using its embedded key ID (supporting active and
// retiring keys) and verifies the (tenantID, table, column) AAD binding.
func (c *Codec) Decrypt(ctx context.Context, tenantID, table, column, ciphertext string) (string, error) {
	if c == nil || c.ring == nil || ctx == nil || !validBinding(tenantID, table, column) {
		return "", ErrInvalid
	}
	kid, sealed, err := parseCiphertext(ciphertext)
	if err != nil {
		return "", err
	}
	key, err := c.ring.Get(ctx, c.encPurpose, kid)
	if err != nil {
		return "", ErrDecryptFailed
	}
	if key.Purpose != c.encPurpose || key.Algorithm != keyring.AlgAES256GCM ||
		(key.State != keyring.StateActive && key.State != keyring.StateRetiring) {
		return "", ErrDecryptFailed
	}
	rawKey, err := key.SymmetricKey()
	if err != nil {
		return "", ErrDecryptFailed
	}
	defer clear(rawKey)

	block, err := aes.NewCipher(rawKey)
	if err != nil {
		return "", ErrDecryptFailed
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return "", ErrDecryptFailed
	}
	ns := aead.NonceSize()
	if len(sealed) < ns+aead.Overhead() {
		return "", ErrDecryptFailed
	}
	aad := buildAAD(tenantID, table, column)
	plain, err := aead.Open(nil, sealed[:ns], sealed[ns:], aad)
	if err != nil {
		return "", ErrDecryptFailed
	}
	return string(plain), nil
}

// NeedsReencrypt reports whether ciphertext was encrypted with a non-active key
// and should be re-encrypted during key rotation maintenance.
func (c *Codec) NeedsReencrypt(ctx context.Context, ciphertext string) (bool, error) {
	if c == nil || c.ring == nil || ctx == nil {
		return false, ErrInvalid
	}
	kid, _, err := parseCiphertext(ciphertext)
	if err != nil {
		return false, err
	}
	active, err := c.ring.Active(ctx, c.encPurpose)
	if err != nil {
		return false, err
	}
	return kid != active.ID, nil
}

// Reencrypt decrypts ciphertext and re-seals it under the current active key.
func (c *Codec) Reencrypt(ctx context.Context, tenantID, table, column, ciphertext string) (string, error) {
	plain, err := c.Decrypt(ctx, tenantID, table, column, ciphertext)
	if err != nil {
		return "", err
	}
	return c.Encrypt(ctx, tenantID, table, column, plain)
}

// BlindIndex computes a deterministic, tenant-and-column-isolated HMAC-SHA256
// hex digest suitable for portable B-Tree exact-match lookups. hexLen defaults
// to 64 when 0; otherwise it must be an even integer in [16, 64].
func (c *Codec) BlindIndex(ctx context.Context, tenantID, column, value string, normalize NormalizeFunc, hexLen int) (string, error) {
	if c == nil || c.ring == nil || ctx == nil || strings.TrimSpace(tenantID) == "" || strings.TrimSpace(column) == "" {
		return "", ErrInvalid
	}
	if hexLen == 0 {
		hexLen = 64
	}
	if hexLen < 16 || hexLen > 64 || hexLen%2 != 0 {
		return "", fmt.Errorf("%w: hexLen must be even in [16, 64]", ErrInvalid)
	}
	key, err := c.ring.Active(ctx, c.indexPurpose)
	if err != nil {
		return "", err
	}
	if key.State != keyring.StateActive || (key.Algorithm != keyring.AlgHS256 && key.Algorithm != keyring.AlgAES256GCM) {
		return "", fmt.Errorf("%w: active blind index key must be symmetric HS256 or AES-256-GCM", ErrInvalid)
	}
	rawKey, err := key.SymmetricKey()
	if err != nil {
		return "", err
	}
	defer clear(rawKey)

	if normalize == nil {
		normalize = NormalizeDefault
	}
	norm := normalize(value)
	mac := hmac.New(sha256.New, rawKey)
	for _, part := range []string{"pangolin-bidx-v1", tenantID, column, norm} {
		var lenBuf [4]byte
		binary.BigEndian.PutUint32(lenBuf[:], uint32(len(part)))
		_, _ = mac.Write(lenBuf[:])
		_, _ = mac.Write([]byte(part))
	}
	return hex.EncodeToString(mac.Sum(nil))[:hexLen], nil
}

// Encrypted holds a versioned ciphertext value with redacted String, GoString,
// JSON, and slog representations, while implementing sql.Scanner and driver.Valuer.
type Encrypted struct {
	ciphertext string
	masked     string
}

// NewEncrypted wraps a persisted ciphertext and optional pre-computed display mask.
func NewEncrypted(ciphertext, masked string) Encrypted {
	return Encrypted{ciphertext: ciphertext, masked: masked}
}

func (e Encrypted) Ciphertext() string { return e.ciphertext }

func (e Encrypted) displayMask() string {
	if e.masked != "" {
		return e.masked
	}
	return defaultRedacted
}

func (e Encrypted) String() string                  { return e.displayMask() }
func (e Encrypted) GoString() string                { return e.displayMask() }
func (e Encrypted) MarshalJSON() ([]byte, error)    { return json.Marshal(e.displayMask()) }
func (e Encrypted) LogValue() slog.Value            { return slog.StringValue(e.displayMask()) }
func (e Encrypted) Value() (driver.Value, error)    { return e.ciphertext, nil }

func (e *Encrypted) Scan(src any) error {
	switch v := src.(type) {
	case nil:
		e.ciphertext = ""
		return nil
	case string:
		e.ciphertext = v
		return nil
	case []byte:
		e.ciphertext = string(v)
		return nil
	default:
		return fmt.Errorf("%w: unsupported scan type %T", ErrInvalid, src)
	}
}

// UnmaskRequest describes a permission-gated, audited decryption of one PII field.
type UnmaskRequest struct {
	Permission string
	Resource   string
	Field      string
	Table      string
	Column     string
	Ciphertext string
	Trace      string
}

// Unmask verifies req.Permission via authz, requires an active writable UOW,
// persists a mandatory audit record BEFORE decrypting, and fails closed if
// authorization or auditing fails.
func Unmask(ctx context.Context, codec *Codec, authz policy.Authorizer, recorder audit.Recorder, req UnmaskRequest) (string, error) {
	if ctx == nil || codec == nil || authz == nil {
		return "", ErrInvalid
	}
	if strings.TrimSpace(req.Permission) == "" || strings.TrimSpace(req.Resource) == "" || strings.TrimSpace(req.Field) == "" {
		return "", ErrInvalid
	}
	b, ok := scope.Current(ctx)
	if !ok {
		return "", scope.ErrDenied
	}
	if err := policy.Require(ctx, authz, req.Permission, nil); err != nil {
		return "", err
	}
	if err := uow.Check(ctx, true); err != nil {
		return "", errors.Join(ErrAuditRequired, err)
	}
	trace := strings.TrimSpace(req.Trace)
	if trace == "" {
		trace = "pii-unmask"
	}
	var extra audit.Record
	extra = audit.Record{
		Action:   "pii.unmask",
		Resource: req.Resource,
		Result:   "allowed",
		Trace:    trace,
	}
	extra.Extra.Set("field", req.Field)
	if err := recorder.Record(ctx, extra); err != nil {
		return "", errors.Join(ErrAuditRequired, err)
	}
	return codec.Decrypt(ctx, b.Ref.TenantID, req.Table, req.Column, req.Ciphertext)
}
