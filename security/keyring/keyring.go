// Package keyring provides a persistent, rotation-capable cryptographic key
// management port and AES-256-GCM envelope encryption built solely on the Go
// standard library.
//
// Secret key material is encapsulated in SecretBytes and redacted across fmt,
// JSON, text, and slog serialization so raw secrets never leak into logs,
// audit trails, or HTTP responses.
package keyring

import (
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/subtle"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/clock"
)

var (
	// ErrInvalid indicates invalid keyring parameters, purpose, or key material.
	ErrInvalid = errors.New("KEYRING_INVALID")
	// ErrKeyNotFound indicates no matching key exists for the requested purpose or ID.
	ErrKeyNotFound = errors.New("KEYRING_KEY_NOT_FOUND")
	// ErrKeyRevoked indicates the requested key has been revoked and cannot be used.
	ErrKeyRevoked = errors.New("KEYRING_KEY_REVOKED")
	// ErrReadOnly indicates a write operation (auto-init/rotate/revoke) against a read-only store.
	ErrReadOnly = errors.New("KEYRING_READ_ONLY")
	// ErrDecryptFailed indicates authenticated decryption failed (tampered ciphertext, wrong AAD, or wrong key).
	ErrDecryptFailed = errors.New("KEYRING_DECRYPT_FAILED")
)

// Common key purposes used across panGOlin framework modules.
const (
	PurposeJWTSigning         = "jwt.signing"
	PurposeSettingsEncryption = "settings.encryption"
	PurposeOIDCSecret         = "oidc.secret"
	PurposeRequestSigning     = "request.signing"
	PurposeExternalCred       = "external.credential"
)

// Algorithm identifies the cryptographic algorithm bound to a key.
type Algorithm string

const (
	AlgAES256GCM Algorithm = "AES-256-GCM"
	AlgHS256     Algorithm = "HS256"
	AlgEd25519   Algorithm = "EdDSA"
	AlgES256     Algorithm = "ES256"
	AlgRS256     Algorithm = "RS256"
)

// Valid reports whether a is a supported keyring algorithm.
func (a Algorithm) Valid() bool {
	switch a {
	case AlgAES256GCM, AlgHS256, AlgEd25519, AlgES256, AlgRS256:
		return true
	default:
		return false
	}
}

// State represents the lifecycle state of a key.
type State string

const (
	// StateActive keys are used for signing/encryption and verification/decryption.
	StateActive State = "active"
	// StateRetiring keys remain valid for verification/decryption during rotation grace windows.
	StateRetiring State = "retiring"
	// StateRevoked keys are rejected for all cryptographic operations.
	StateRevoked State = "revoked"
)

// Valid reports whether s is a valid key lifecycle state.
func (s State) Valid() bool {
	switch s {
	case StateActive, StateRetiring, StateRevoked:
		return true
	default:
		return false
	}
}

const redactedLiteral = "[REDACTED]"

// SecretBytes holds raw cryptographic key material while preventing accidental
// disclosure through fmt, encoding/json, encoding.TextMarshaler, or log/slog.
type SecretBytes struct {
	raw []byte
}

// NewSecretBytes creates an isolated copy of b.
func NewSecretBytes(b []byte) SecretBytes {
	if len(b) == 0 {
		return SecretBytes{}
	}
	cp := make([]byte, len(b))
	copy(cp, b)
	return SecretBytes{raw: cp}
}

// Bytes returns a defensive copy of the secret bytes so callers cannot mutate
// the stored slice in place.
func (s SecretBytes) Bytes() []byte {
	if len(s.raw) == 0 {
		return nil
	}
	cp := make([]byte, len(s.raw))
	copy(cp, s.raw)
	return cp
}

// Len returns the byte length of the secret material.
func (s SecretBytes) Len() int { return len(s.raw) }

// IsEmpty reports whether the secret contains zero bytes.
func (s SecretBytes) IsEmpty() bool { return len(s.raw) == 0 }

// Equal compares two SecretBytes values in constant time.
func (s SecretBytes) Equal(other SecretBytes) bool {
	if len(s.raw) != len(other.raw) {
		return false
	}
	return subtle.ConstantTimeCompare(s.raw, other.raw) == 1
}

// Zero overwrites the backing slice in place with zeros.
func (s *SecretBytes) Zero() {
	if s == nil {
		return
	}
	for i := range s.raw {
		s.raw[i] = 0
	}
	s.raw = nil
}

// String always returns a redacted placeholder.
func (SecretBytes) String() string { return redactedLiteral }

// GoString always returns a redacted placeholder.
func (SecretBytes) GoString() string { return redactedLiteral }

// MarshalJSON always emits a redacted JSON string.
func (SecretBytes) MarshalJSON() ([]byte, error) { return json.Marshal(redactedLiteral) }

// MarshalText always emits a redacted text placeholder.
func (SecretBytes) MarshalText() ([]byte, error) { return []byte(redactedLiteral), nil }

// LogValue ensures log/slog never logs raw secret bytes.
func (SecretBytes) LogValue() slog.Value { return slog.StringValue(redactedLiteral) }

// KeyMetadata contains non-secret descriptive fields safe for logs, APIs, and audits.
type KeyMetadata struct {
	ID        string     `json:"id"`
	Purpose   string     `json:"purpose"`
	Algorithm Algorithm  `json:"algorithm"`
	State     State      `json:"state"`
	CreatedAt time.Time  `json:"created_at"`
	ExpiresAt *time.Time `json:"expires_at,omitempty"`
}

// Key represents one versioned cryptographic key managed by a KeyRing.
// Its Material is redacted in all string, JSON, and structured log outputs.
type Key struct {
	ID        string
	Purpose   string
	Algorithm Algorithm
	State     State
	CreatedAt time.Time
	ExpiresAt *time.Time
	Material  SecretBytes
}

// Metadata returns the safe, non-secret metadata view of k.
func (k Key) Metadata() KeyMetadata {
	var exp *time.Time
	if k.ExpiresAt != nil {
		t := k.ExpiresAt.UTC()
		exp = &t
	}
	return KeyMetadata{
		ID:        k.ID,
		Purpose:   k.Purpose,
		Algorithm: k.Algorithm,
		State:     k.State,
		CreatedAt: k.CreatedAt.UTC(),
		ExpiresAt: exp,
	}
}

// Clone returns a deep copy of k.
func (k Key) Clone() Key {
	var exp *time.Time
	if k.ExpiresAt != nil {
		t := k.ExpiresAt.UTC()
		exp = &t
	}
	return Key{
		ID:        k.ID,
		Purpose:   k.Purpose,
		Algorithm: k.Algorithm,
		State:     k.State,
		CreatedAt: k.CreatedAt.UTC(),
		ExpiresAt: exp,
		Material:  NewSecretBytes(k.Material.raw),
	}
}

// String renders only safe metadata with redacted material.
func (k Key) String() string {
	return fmt.Sprintf("Key{ID:%q, Purpose:%q, Algorithm:%q, State:%q, Material:%s}", k.ID, k.Purpose, k.Algorithm, k.State, redactedLiteral)
}

// GoString renders only safe metadata with redacted material.
func (k Key) GoString() string { return k.String() }

// MarshalJSON serializes only non-secret KeyMetadata; key material is never emitted.
func (k Key) MarshalJSON() ([]byte, error) { return json.Marshal(k.Metadata()) }

// LogValue emits structured non-secret metadata to log/slog.
func (k Key) LogValue() slog.Value {
	return slog.GroupValue(
		slog.String("id", k.ID),
		slog.String("purpose", k.Purpose),
		slog.String("algorithm", string(k.Algorithm)),
		slog.String("state", string(k.State)),
	)
}

// SymmetricKey returns a defensive copy of the raw symmetric key bytes for
// AES-256-GCM or HS256 keys.
func (k Key) SymmetricKey() ([]byte, error) {
	if k.State == StateRevoked {
		return nil, ErrKeyRevoked
	}
	raw := k.Material.Bytes()
	switch k.Algorithm {
	case AlgAES256GCM:
		if len(raw) != 32 {
			return nil, fmt.Errorf("%w: AES-256-GCM requires 32-byte key", ErrInvalid)
		}
		return raw, nil
	case AlgHS256:
		if len(raw) < 32 {
			return nil, fmt.Errorf("%w: HS256 requires at least 32-byte key", ErrInvalid)
		}
		return raw, nil
	default:
		return nil, fmt.Errorf("%w: algorithm %q is not symmetric", ErrInvalid, k.Algorithm)
	}
}

// Signer parses and returns a crypto.Signer for asymmetric key algorithms
// (EdDSA, ES256, RS256).
func (k Key) Signer() (crypto.Signer, error) {
	if k.State == StateRevoked {
		return nil, ErrKeyRevoked
	}
	raw := k.Material.Bytes()
	switch k.Algorithm {
	case AlgEd25519:
		if len(raw) != ed25519.PrivateKeySize {
			clear(raw)
			return nil, fmt.Errorf("%w: invalid Ed25519 private key length", ErrInvalid)
		}
		return ed25519.PrivateKey(raw), nil
	case AlgES256:
		defer clear(raw)
		parsed, err := x509.ParsePKCS8PrivateKey(raw)
		if err != nil {
			return nil, fmt.Errorf("%w: invalid ES256 private key: %v", ErrInvalid, err)
		}
		ecKey, ok := parsed.(*ecdsa.PrivateKey)
		if !ok || ecKey.Curve != elliptic.P256() {
			return nil, fmt.Errorf("%w: expected P-256 ECDSA key", ErrInvalid)
		}
		return ecKey, nil
	case AlgRS256:
		defer clear(raw)
		parsed, err := x509.ParsePKCS8PrivateKey(raw)
		if err != nil {
			return nil, fmt.Errorf("%w: invalid RS256 private key: %v", ErrInvalid, err)
		}
		rsaKey, ok := parsed.(*rsa.PrivateKey)
		if !ok || rsaKey.N.BitLen() < 2048 {
			return nil, fmt.Errorf("%w: expected RSA >= 2048-bit key", ErrInvalid)
		}
		return rsaKey, nil
	default:
		clear(raw)
		return nil, fmt.Errorf("%w: algorithm %q is not an asymmetric signer", ErrInvalid, k.Algorithm)
	}
}

// PublicKey extracts the public key for asymmetric keys (EdDSA, ES256, RS256).
func (k Key) PublicKey() (crypto.PublicKey, error) {
	signer, err := k.Signer()
	if err != nil {
		return nil, err
	}
	if priv, ok := signer.(ed25519.PrivateKey); ok {
		defer clear(priv)
	}
	return signer.Public(), nil
}

// ValidateKey checks structural and cryptographic validity of k.
func ValidateKey(k Key) error {
	if strings.TrimSpace(k.ID) == "" || len(k.ID) > 128 {
		return fmt.Errorf("%w: invalid key id", ErrInvalid)
	}
	if err := validatePurpose(k.Purpose); err != nil {
		return err
	}
	if !k.Algorithm.Valid() {
		return fmt.Errorf("%w: unsupported algorithm %q", ErrInvalid, k.Algorithm)
	}
	if !k.State.Valid() {
		return fmt.Errorf("%w: invalid state %q", ErrInvalid, k.State)
	}
	if k.Material.IsEmpty() {
		return fmt.Errorf("%w: empty key material", ErrInvalid)
	}
	// Validate material against algorithm even if revoked, by temporarily checking as active.
	probe := k
	probe.State = StateActive
	switch k.Algorithm {
	case AlgAES256GCM, AlgHS256:
		sym, err := probe.SymmetricKey()
		if err != nil {
			return err
		}
		clear(sym)
	case AlgEd25519, AlgES256, AlgRS256:
		signer, err := probe.Signer()
		if err != nil {
			return err
		}
		if priv, ok := signer.(ed25519.PrivateKey); ok {
			clear(priv)
		}
	}
	return nil
}

func validatePurpose(purpose string) error {
	trimmed := strings.TrimSpace(purpose)
	if trimmed == "" || trimmed != purpose || len(purpose) > 128 {
		return fmt.Errorf("%w: invalid purpose %q", ErrInvalid, purpose)
	}
	return nil
}

// GenerateKey generates a fresh cryptographically random key for purpose and alg.
func GenerateKey(purpose string, alg Algorithm, now time.Time) (Key, error) {
	if err := validatePurpose(purpose); err != nil {
		return Key{}, err
	}
	if !alg.Valid() {
		return Key{}, fmt.Errorf("%w: unsupported algorithm %q", ErrInvalid, alg)
	}
	if now.IsZero() {
		//archguard:allow-wall-clock reason=optional zero-time fallback for standalone GenerateKey helper
		now = time.Now().UTC()
	} else {
		now = now.UTC()
	}

	var idBytes [12]byte
	if _, err := rand.Read(idBytes[:]); err != nil {
		return Key{}, fmt.Errorf("keyring generate id: %w", err)
	}
	kid := "k_" + hex.EncodeToString(idBytes[:])

	var material []byte
	switch alg {
	case AlgAES256GCM, AlgHS256:
		material = make([]byte, 32)
		if _, err := rand.Read(material); err != nil {
			return Key{}, fmt.Errorf("keyring generate symmetric key: %w", err)
		}
	case AlgEd25519:
		_, priv, err := ed25519.GenerateKey(rand.Reader)
		if err != nil {
			return Key{}, fmt.Errorf("keyring generate ed25519 key: %w", err)
		}
		material = priv
	case AlgES256:
		priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		if err != nil {
			return Key{}, fmt.Errorf("keyring generate es256 key: %w", err)
		}
		der, err := x509.MarshalPKCS8PrivateKey(priv)
		if err != nil {
			return Key{}, fmt.Errorf("keyring marshal es256 key: %w", err)
		}
		material = der
	case AlgRS256:
		priv, err := rsa.GenerateKey(rand.Reader, 2048)
		if err != nil {
			return Key{}, fmt.Errorf("keyring generate rs256 key: %w", err)
		}
		der, err := x509.MarshalPKCS8PrivateKey(priv)
		if err != nil {
			return Key{}, fmt.Errorf("keyring marshal rs256 key: %w", err)
		}
		material = der
	}

	secret := NewSecretBytes(material)
	clear(material)
	return Key{
		ID:        kid,
		Purpose:   purpose,
		Algorithm: alg,
		State:     StateActive,
		CreatedAt: now,
		Material:  secret,
	}, nil
}

// Store is the persistence Port backing a KeyRing Manager.
type Store interface {
	// Active returns the currently active key for purpose, or ErrKeyNotFound.
	Active(ctx context.Context, purpose string) (Key, error)
	// Get returns the key identified by (purpose, keyID). It returns
	// ErrKeyNotFound if missing, or the key with StateRevoked so callers can
	// distinguish revocation.
	Get(ctx context.Context, purpose, keyID string) (Key, error)
	// List returns safe metadata for all keys under purpose ordered newest first.
	List(ctx context.Context, purpose string) ([]KeyMetadata, error)
	// PutIfNoActive atomically inserts key as active if and only if no active
	// key currently exists for key.Purpose. If an active key already exists,
	// it returns (existingActive, false, nil) without mutating stored keys.
	PutIfNoActive(ctx context.Context, key Key) (Key, bool, error)
	// Rotate atomically demotes any existing active key for next.Purpose to
	// StateRetiring and persists next as StateActive.
	Rotate(ctx context.Context, next Key) error
	// Revoke marks (purpose, keyID) as StateRevoked.
	Revoke(ctx context.Context, purpose, keyID string) error
}

// KeyRing is the primary runtime Port consumed by JWT signers, encrypted
// settings, OIDC credential storage, and request signing modules.
type KeyRing interface {
	Active(ctx context.Context, purpose string) (Key, error)
	EnsureActive(ctx context.Context, purpose string, alg Algorithm) (Key, error)
	Get(ctx context.Context, purpose, keyID string) (Key, error)
	List(ctx context.Context, purpose string) ([]KeyMetadata, error)
	Rotate(ctx context.Context, purpose string, alg Algorithm) (Key, error)
	Revoke(ctx context.Context, purpose, keyID string) error
}

// Manager coordinates key retrieval, idempotent auto-initialization, rotation,
// and revocation over a Store.
type Manager struct {
	store    Store
	autoInit map[string]Algorithm
	clock    clock.Clock
	keyCache *keyCacheState
}

func (m *Manager) now() time.Time { return clock.Effective(m.clock).Now().UTC() }

// ManagerOption customizes Manager construction.
type ManagerOption func(*Manager) error

// WithAutoInit enables idempotent auto-initialization when Active(ctx, purpose)
// finds no active key for any purpose declared in defaults.
func WithAutoInit(defaults map[string]Algorithm) ManagerOption {
	return func(m *Manager) error {
		for purpose, alg := range defaults {
			if err := validatePurpose(purpose); err != nil {
				return err
			}
			if !alg.Valid() {
				return fmt.Errorf("%w: unsupported auto-init algorithm %q", ErrInvalid, alg)
			}
			m.autoInit[purpose] = alg
		}
		return nil
	}
}

// WithClock injects a deterministic clock for key timestamps.
func WithClock(c clock.Clock) ManagerOption {
	return func(m *Manager) error {
		if c == nil {
			return fmt.Errorf("%w: nil clock", ErrInvalid)
		}
		m.clock = c
		return nil
	}
}

// NewManager creates a KeyRing Manager backed by store.
func NewManager(store Store, opts ...ManagerOption) (*Manager, error) {
	if store == nil {
		return nil, fmt.Errorf("%w: nil store", ErrInvalid)
	}
	m := &Manager{
		store:    store,
		autoInit: map[string]Algorithm{},
	}
	for _, opt := range opts {
		if opt == nil {
			return nil, fmt.Errorf("%w: nil option", ErrInvalid)
		}
		if err := opt(m); err != nil {
			return nil, err
		}
	}
	m.clock = clock.Effective(m.clock)
	return m, nil
}

// Active returns the active key for purpose. If none exists and auto-init is
// configured for purpose, it idempotently creates and stores one.
func (m *Manager) Active(ctx context.Context, purpose string) (Key, error) {
	if ctx == nil {
		return Key{}, ErrInvalid
	}
	if err := ctx.Err(); err != nil {
		return Key{}, err
	}
	if err := validatePurpose(purpose); err != nil {
		return Key{}, err
	}
	k, err := m.cachedActive(ctx, purpose)
	if err == nil {
		if k.State == StateRevoked {
			return Key{}, ErrKeyRevoked
		}
		return k, nil
	}
	if errors.Is(err, ErrKeyNotFound) {
		if alg, ok := m.autoInit[purpose]; ok {
			return m.EnsureActive(ctx, purpose, alg)
		}
	}
	return Key{}, err
}

// EnsureActive returns the active key for purpose, idempotently generating and
// persisting a new key with alg if no active key currently exists.
func (m *Manager) EnsureActive(ctx context.Context, purpose string, alg Algorithm) (Key, error) {
	if ctx == nil {
		return Key{}, ErrInvalid
	}
	if err := ctx.Err(); err != nil {
		return Key{}, err
	}
	if err := validatePurpose(purpose); err != nil {
		return Key{}, err
	}
	if !alg.Valid() {
		return Key{}, fmt.Errorf("%w: unsupported algorithm %q", ErrInvalid, alg)
	}
	if k, err := m.cachedActive(ctx, purpose); err == nil {
		if k.State == StateRevoked {
			return Key{}, ErrKeyRevoked
		}
		return k, nil
	} else if !errors.Is(err, ErrKeyNotFound) {
		return Key{}, err
	}

	candidate, err := GenerateKey(purpose, alg, m.now())
	if err != nil {
		return Key{}, err
	}
	active, created, err := m.store.PutIfNoActive(ctx, candidate)
	if err != nil {
		return Key{}, err
	}
	if created {
		_ = m.invalidatePurposeAfterCommit(ctx, purpose)
	}
	return active, nil
}

// Get retrieves a usable (active or retiring) key by purpose and ID.
// Revoked keys fail closed with ErrKeyRevoked.
func (m *Manager) Get(ctx context.Context, purpose, keyID string) (Key, error) {
	if ctx == nil || strings.TrimSpace(keyID) == "" {
		return Key{}, ErrInvalid
	}
	if err := ctx.Err(); err != nil {
		return Key{}, err
	}
	if err := validatePurpose(purpose); err != nil {
		return Key{}, err
	}
	k, err := m.cachedGet(ctx, purpose, keyID)
	if err != nil {
		return Key{}, err
	}
	if k.State == StateRevoked {
		return Key{}, ErrKeyRevoked
	}
	return k, nil
}

// List returns non-secret metadata for all keys under purpose.
func (m *Manager) List(ctx context.Context, purpose string) ([]KeyMetadata, error) {
	if ctx == nil {
		return nil, ErrInvalid
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := validatePurpose(purpose); err != nil {
		return nil, err
	}
	return m.store.List(ctx, purpose)
}

// Rotate generates a fresh key for purpose and atomically makes it active while
// demoting any prior active key to retiring (still usable for verification/decryption).
func (m *Manager) Rotate(ctx context.Context, purpose string, alg Algorithm) (Key, error) {
	if ctx == nil {
		return Key{}, ErrInvalid
	}
	if err := ctx.Err(); err != nil {
		return Key{}, err
	}
	next, err := GenerateKey(purpose, alg, m.now())
	if err != nil {
		return Key{}, err
	}
	if err := m.store.Rotate(ctx, next); err != nil {
		return Key{}, err
	}
	_ = m.invalidatePurposeAfterCommit(ctx, purpose)
	return next, nil
}

// Revoke transitions (purpose, keyID) to StateRevoked so future operations reject it.
func (m *Manager) Revoke(ctx context.Context, purpose, keyID string) error {
	if ctx == nil || strings.TrimSpace(keyID) == "" {
		return ErrInvalid
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := validatePurpose(purpose); err != nil {
		return err
	}
	if err := m.store.Revoke(ctx, purpose, keyID); err != nil {
		return err
	}
	_ = m.invalidatePurposeAfterCommit(ctx, purpose)
	return nil
}

var _ KeyRing = (*Manager)(nil)
