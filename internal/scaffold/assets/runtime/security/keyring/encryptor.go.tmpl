package keyring

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
)

const envelopePrefix = "pgk1:"

// EnvelopeEncryptor is the encryption Port for settings, secrets, and optional
// key-encryption-key (KEK) wrapping. External KMS adapters (AWS KMS, GCP KMS,
// Vault Transit) implement this same interface without coupling callers.
type EnvelopeEncryptor interface {
	Encrypt(ctx context.Context, purpose string, plaintext, aad []byte) ([]byte, error)
	Decrypt(ctx context.Context, purpose string, ciphertext, aad []byte) ([]byte, error)
}

// AESGCMEncryptor implements EnvelopeEncryptor using AES-256-GCM keys from a KeyRing.
// Ciphertexts embed the key ID and bind (purpose, kid, aad) as GCM associated data
// so ciphertexts survive key rotation and cannot be transplanted across purposes.
type AESGCMEncryptor struct {
	ring     KeyRing
	autoInit bool
}

// NewAESGCMEncryptor constructs an EnvelopeEncryptor backed by ring.
// When autoInit is true, Encrypt calls EnsureActive(purpose, AlgAES256GCM).
func NewAESGCMEncryptor(ring KeyRing, autoInit bool) (*AESGCMEncryptor, error) {
	if ring == nil {
		return nil, fmt.Errorf("%w: nil keyring", ErrInvalid)
	}
	return &AESGCMEncryptor{ring: ring, autoInit: autoInit}, nil
}

// KeyRing returns the underlying KeyRing backing this encryptor so callers such
// as persistence/tenantdb can verify key revocation status on warm pools.
func (e *AESGCMEncryptor) KeyRing() KeyRing {
	if e == nil {
		return nil
	}
	return e.ring
}

// EnvelopeKeyID extracts the key ID embedded in a pgk1 envelope header without
// performing decryption.
func EnvelopeKeyID(ciphertext []byte) (string, bool) {
	kid, _, _, err := parseEnvelope(ciphertext)
	if err != nil || kid == "" {
		return "", false
	}
	return kid, true
}

// Encrypt seals plaintext under the active AES-256-GCM key for purpose.
func (e *AESGCMEncryptor) Encrypt(ctx context.Context, purpose string, plaintext, aad []byte) ([]byte, error) {
	if e == nil || e.ring == nil || ctx == nil {
		return nil, ErrInvalid
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	var (
		key Key
		err error
	)
	if e.autoInit {
		key, err = e.ring.EnsureActive(ctx, purpose, AlgAES256GCM)
	} else {
		key, err = e.ring.Active(ctx, purpose)
	}
	if err != nil {
		return nil, err
	}
	defer key.Material.Zero()
	if key.Purpose != purpose || key.State != StateActive {
		return nil, fmt.Errorf("%w: key purpose or state mismatch", ErrInvalid)
	}
	if key.Algorithm != AlgAES256GCM {
		return nil, fmt.Errorf("%w: expected %s key, got %q", ErrInvalid, AlgAES256GCM, key.Algorithm)
	}
	return sealAESGCM(key, purpose, plaintext, aad)
}

// Decrypt opens ciphertext using the key ID recorded in the envelope header.
// Both active and retiring keys can decrypt; revoked keys fail closed.
func (e *AESGCMEncryptor) Decrypt(ctx context.Context, purpose string, ciphertext, aad []byte) ([]byte, error) {
	if e == nil || e.ring == nil || ctx == nil {
		return nil, ErrInvalid
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	kid, nonce, sealed, err := parseEnvelope(ciphertext)
	if err != nil {
		return nil, err
	}
	key, err := e.ring.Get(ctx, purpose, kid)
	if err != nil {
		if errors.Is(err, ErrKeyRevoked) || errors.Is(err, ErrKeyNotFound) {
			return nil, fmt.Errorf("%w: %w", ErrDecryptFailed, err)
		}
		return nil, err
	}
	defer key.Material.Zero()
	if key.ID != kid || key.Purpose != purpose {
		return nil, ErrDecryptFailed
	}
	if key.State != StateActive && key.State != StateRetiring {
		return nil, fmt.Errorf("%w: %w", ErrDecryptFailed, ErrKeyRevoked)
	}
	if key.Algorithm != AlgAES256GCM {
		return nil, fmt.Errorf("%w: expected %s key, got %q", ErrInvalid, AlgAES256GCM, key.Algorithm)
	}
	return openAESGCM(key, purpose, nonce, sealed, aad)
}

// StaticEncryptor creates a standalone AES-256-GCM EnvelopeEncryptor from a single
// 32-byte key (useful as a master KEK from environment variables or a secret file).
func StaticEncryptor(keyID string, rawKey []byte) (EnvelopeEncryptor, error) {
	if strings.TrimSpace(keyID) == "" || len(rawKey) != 32 {
		return nil, fmt.Errorf("%w: static encryptor requires non-empty keyID and 32-byte key", ErrInvalid)
	}
	k := Key{
		ID:        keyID,
		Purpose:   "kek",
		Algorithm: AlgAES256GCM,
		State:     StateActive,
		Material:  NewSecretBytes(rawKey),
	}
	return &staticAESGCMEncryptor{key: k}, nil
}

type staticAESGCMEncryptor struct {
	key Key
}

func (s *staticAESGCMEncryptor) Encrypt(ctx context.Context, purpose string, plaintext, aad []byte) ([]byte, error) {
	if ctx == nil {
		return nil, ErrInvalid
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := validatePurpose(purpose); err != nil {
		return nil, err
	}
	return sealAESGCM(s.key, purpose, plaintext, aad)
}

func (s *staticAESGCMEncryptor) Decrypt(ctx context.Context, purpose string, ciphertext, aad []byte) ([]byte, error) {
	if ctx == nil {
		return nil, ErrInvalid
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := validatePurpose(purpose); err != nil {
		return nil, err
	}
	kid, nonce, sealed, err := parseEnvelope(ciphertext)
	if err != nil {
		return nil, err
	}
	if kid != s.key.ID {
		return nil, fmt.Errorf("%w: %w", ErrDecryptFailed, ErrKeyNotFound)
	}
	return openAESGCM(s.key, purpose, nonce, sealed, aad)
}

func buildGCMAD(purpose, kid string, aad []byte) []byte {
	// Length-prefixed binding prevents collisions between purpose, kid, and caller AAD.
	prefix := fmt.Sprintf("%d:%s|%d:%s|", len(purpose), purpose, len(kid), kid)
	out := make([]byte, len(prefix)+len(aad))
	copy(out, prefix)
	copy(out[len(prefix):], aad)
	return out
}

func sealAESGCM(key Key, purpose string, plaintext, aad []byte) ([]byte, error) {
	if key.Algorithm != AlgAES256GCM {
		return nil, fmt.Errorf("%w: expected %s key, got %q", ErrInvalid, AlgAES256GCM, key.Algorithm)
	}
	raw, err := key.SymmetricKey()
	if err != nil {
		return nil, err
	}
	defer clear(raw)
	block, err := aes.NewCipher(raw)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return nil, err
	}
	sealed := gcm.Seal(nil, nonce, plaintext, buildGCMAD(purpose, key.ID, aad))
	encoded := envelopePrefix +
		base64.RawURLEncoding.EncodeToString([]byte(key.ID)) + "." +
		base64.RawURLEncoding.EncodeToString(nonce) + "." +
		base64.RawURLEncoding.EncodeToString(sealed)
	return []byte(encoded), nil
}

func parseEnvelope(ciphertext []byte) (kid string, nonce, sealed []byte, err error) {
	text := string(ciphertext)
	if !strings.HasPrefix(text, envelopePrefix) {
		return "", nil, nil, ErrDecryptFailed
	}
	parts := strings.Split(strings.TrimPrefix(text, envelopePrefix), ".")
	if len(parts) != 3 {
		return "", nil, nil, ErrDecryptFailed
	}
	kidBytes, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil || len(kidBytes) == 0 {
		return "", nil, nil, ErrDecryptFailed
	}
	nonce, err = base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil || len(nonce) == 0 {
		return "", nil, nil, ErrDecryptFailed
	}
	sealed, err = base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil || len(sealed) == 0 {
		return "", nil, nil, ErrDecryptFailed
	}
	return string(kidBytes), nonce, sealed, nil
}

func openAESGCM(key Key, purpose string, nonce, sealed, aad []byte) ([]byte, error) {
	if key.Algorithm != AlgAES256GCM {
		return nil, fmt.Errorf("%w: expected %s key, got %q", ErrInvalid, AlgAES256GCM, key.Algorithm)
	}
	raw, err := key.SymmetricKey()
	if err != nil {
		return nil, err
	}
	defer clear(raw)
	block, err := aes.NewCipher(raw)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	if len(nonce) != gcm.NonceSize() {
		return nil, ErrDecryptFailed
	}
	plain, err := gcm.Open(nil, nonce, sealed, buildGCMAD(purpose, key.ID, aad))
	if err != nil {
		return nil, ErrDecryptFailed
	}
	return plain, nil
}

var (
	_ EnvelopeEncryptor = (*AESGCMEncryptor)(nil)
	_ EnvelopeEncryptor = (*staticAESGCMEncryptor)(nil)
)
