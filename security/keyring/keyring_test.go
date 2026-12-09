package keyring_test

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/security/keyring"
)

type mapConfig map[string]string

func (m mapConfig) Lookup(key string) (string, bool) {
	v, ok := m[key]
	return v, ok
}

func TestSecretRedactionAcrossAllSerializers(t *testing.T) {
	secret := []byte("super-secret-32-byte-key-1234567")
	k := keyring.Key{
		ID:        "k_test_1",
		Purpose:   keyring.PurposeSettingsEncryption,
		Algorithm: keyring.AlgAES256GCM,
		State:     keyring.StateActive,
		CreatedAt: time.Now().UTC(),
		Material:  keyring.NewSecretBytes(secret),
	}

	checks := map[string]string{
		"SecretBytes.String":   k.Material.String(),
		"SecretBytes.GoString": fmt.Sprintf("%#v", k.Material),
		"Key.String":           k.String(),
		"Key.GoString":         fmt.Sprintf("%#v", k),
	}
	if rawJSON, err := json.Marshal(k); err != nil {
		t.Fatalf("json.Marshal(Key): %v", err)
	} else {
		checks["Key.JSON"] = string(rawJSON)
	}
	if rawJSON, err := json.Marshal(k.Material); err != nil {
		t.Fatalf("json.Marshal(SecretBytes): %v", err)
	} else {
		checks["SecretBytes.JSON"] = string(rawJSON)
	}
	if txt, err := k.Material.MarshalText(); err != nil {
		t.Fatalf("MarshalText: %v", err)
	} else {
		checks["SecretBytes.Text"] = string(txt)
	}

	var logBuf bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&logBuf, nil))
	logger.Info("key event", "key", k, "secret", k.Material)
	checks["slog"] = logBuf.String()

	for name, output := range checks {
		if strings.Contains(output, "super-secret") || strings.Contains(output, base64.StdEncoding.EncodeToString(secret)) {
			t.Fatalf("%s leaked secret material: %s", name, output)
		}
	}

	// Defensive copy: mutating Bytes() must not alter stored secret.
	got := k.Material.Bytes()
	got[0] ^= 0xff
	if !bytes.Equal(k.Material.Bytes(), secret) {
		t.Fatalf("mutating returned slice corrupted SecretBytes")
	}

	// Zero clears in place.
	sb := keyring.NewSecretBytes(secret)
	sb.Zero()
	if !sb.IsEmpty() || sb.Len() != 0 {
		t.Fatalf("expected empty SecretBytes after Zero")
	}
}

func TestGenerateKeyAndTypedAccessors(t *testing.T) {
	now := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	for _, alg := range []keyring.Algorithm{
		keyring.AlgAES256GCM,
		keyring.AlgHS256,
		keyring.AlgEd25519,
		keyring.AlgES256,
		keyring.AlgRS256,
	} {
		k, err := keyring.GenerateKey("test.purpose", alg, now)
		if err != nil {
			t.Fatalf("GenerateKey(%s): %v", alg, err)
		}
		if err := keyring.ValidateKey(k); err != nil {
			t.Fatalf("ValidateKey(%s): %v", alg, err)
		}
		switch alg {
		case keyring.AlgAES256GCM, keyring.AlgHS256:
			sym, err := k.SymmetricKey()
			if err != nil || len(sym) != 32 {
				t.Fatalf("SymmetricKey(%s): len=%d err=%v", alg, len(sym), err)
			}
			if _, err := k.Signer(); !errors.Is(err, keyring.ErrInvalid) {
				t.Fatalf("expected ErrInvalid for Signer on %s, got %v", alg, err)
			}
		default:
			signer, err := k.Signer()
			if err != nil || signer == nil {
				t.Fatalf("Signer(%s): %v", alg, err)
			}
			pub, err := k.PublicKey()
			if err != nil || pub == nil {
				t.Fatalf("PublicKey(%s): %v", alg, err)
			}
			if _, err := k.SymmetricKey(); !errors.Is(err, keyring.ErrInvalid) {
				t.Fatalf("expected ErrInvalid for SymmetricKey on %s, got %v", alg, err)
			}
		}
	}
}

func TestManagerLifecycleAndConcurrency(t *testing.T) {
	ctx := context.Background()
	store, err := keyring.NewMemoryStore()
	if err != nil {
		t.Fatalf("NewMemoryStore: %v", err)
	}
	baseTick := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	var tickStep atomic.Int64
	mgr, err := keyring.NewManager(
		store,
		keyring.WithAutoInit(map[string]keyring.Algorithm{
			keyring.PurposeJWTSigning:         keyring.AlgEd25519,
			keyring.PurposeSettingsEncryption: keyring.AlgAES256GCM,
		}),
		keyring.WithClock(clock.Func(func() time.Time {
			n := tickStep.Add(1)
			return baseTick.Add(time.Duration(n) * time.Second)
		})),
	)
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}

	// Concurrent auto-init converges on a single active key.
	const workers = 16
	ids := make([]string, workers)
	var wg sync.WaitGroup
	wg.Add(workers)
	for i := 0; i < workers; i++ {
		go func(idx int) {
			defer wg.Done()
			k, err := mgr.Active(ctx, keyring.PurposeJWTSigning)
			if err != nil {
				t.Errorf("worker %d Active: %v", idx, err)
				return
			}
			ids[idx] = k.ID
		}(i)
	}
	wg.Wait()
	for i := 1; i < workers; i++ {
		if ids[i] == "" || ids[i] != ids[0] {
			t.Fatalf("concurrent auto-init diverged: %v", ids)
		}
	}
	firstID := ids[0]

	// Rotate demotes previous active to retiring while keeping it usable via Get.
	second, err := mgr.Rotate(ctx, keyring.PurposeJWTSigning, keyring.AlgEd25519)
	if err != nil {
		t.Fatalf("Rotate: %v", err)
	}
	if second.ID == firstID {
		t.Fatalf("rotated key reused ID %q", firstID)
	}
	active, err := mgr.Active(ctx, keyring.PurposeJWTSigning)
	if err != nil || active.ID != second.ID {
		t.Fatalf("Active after rotate: id=%q err=%v", active.ID, err)
	}
	retiring, err := mgr.Get(ctx, keyring.PurposeJWTSigning, firstID)
	if err != nil || retiring.State != keyring.StateRetiring {
		t.Fatalf("Get retiring key: state=%q err=%v", retiring.State, err)
	}

	// Revoke blocks Get with ErrKeyRevoked.
	if err := mgr.Revoke(ctx, keyring.PurposeJWTSigning, firstID); err != nil {
		t.Fatalf("Revoke: %v", err)
	}
	if _, err := mgr.Get(ctx, keyring.PurposeJWTSigning, firstID); !errors.Is(err, keyring.ErrKeyRevoked) {
		t.Fatalf("expected ErrKeyRevoked, got %v", err)
	}

	// List returns safe metadata for both keys ordered newest first.
	meta, err := mgr.List(ctx, keyring.PurposeJWTSigning)
	if err != nil || len(meta) != 2 {
		t.Fatalf("List: len=%d err=%v", len(meta), err)
	}
	if meta[0].ID != second.ID || meta[0].State != keyring.StateActive {
		t.Fatalf("unexpected newest metadata: %+v", meta[0])
	}
	if meta[1].ID != firstID || meta[1].State != keyring.StateRevoked {
		t.Fatalf("unexpected older metadata: %+v", meta[1])
	}

	// Purpose without auto-init fails closed with ErrKeyNotFound.
	if _, err := mgr.Active(ctx, "unregistered.purpose"); !errors.Is(err, keyring.ErrKeyNotFound) {
		t.Fatalf("expected ErrKeyNotFound, got %v", err)
	}
}

func TestAESGCMEncryptorRotationAADAndRevocation(t *testing.T) {
	ctx := context.Background()
	store, _ := keyring.NewMemoryStore()
	mgr, _ := keyring.NewManager(store)
	enc, err := keyring.NewAESGCMEncryptor(mgr, true)
	if err != nil {
		t.Fatalf("NewAESGCMEncryptor: %v", err)
	}

	plaintext := []byte(`{"smtp_password":"s3cr3t-value"}`)
	aad := []byte("tenant:t1|key:mail.smtp.password")
	ct1, err := enc.Encrypt(ctx, keyring.PurposeSettingsEncryption, plaintext, aad)
	if err != nil {
		t.Fatalf("Encrypt: %v", err)
	}
	if bytes.Contains(ct1, []byte("s3cr3t-value")) {
		t.Fatalf("ciphertext leaked plaintext")
	}

	// Decrypt works with original key.
	got, err := enc.Decrypt(ctx, keyring.PurposeSettingsEncryption, ct1, aad)
	if err != nil || !bytes.Equal(got, plaintext) {
		t.Fatalf("Decrypt: got=%q err=%v", got, err)
	}

	// Wrong AAD fails closed.
	if _, err := enc.Decrypt(ctx, keyring.PurposeSettingsEncryption, ct1, []byte("tenant:t2|key:mail.smtp.password")); !errors.Is(err, keyring.ErrDecryptFailed) {
		t.Fatalf("expected ErrDecryptFailed for wrong AAD, got %v", err)
	}

	// Wrong purpose fails closed (cannot transplant ciphertext across purposes).
	if _, err := enc.Decrypt(ctx, keyring.PurposeOIDCSecret, ct1, aad); !errors.Is(err, keyring.ErrDecryptFailed) {
		t.Fatalf("expected ErrDecryptFailed for wrong purpose, got %v", err)
	}

	// Tampered ciphertext fails closed.
	tampered := append([]byte(nil), ct1...)
	tampered[len(tampered)-1] ^= 0x01
	if _, err := enc.Decrypt(ctx, keyring.PurposeSettingsEncryption, tampered, aad); !errors.Is(err, keyring.ErrDecryptFailed) {
		t.Fatalf("expected ErrDecryptFailed for tampered ciphertext, got %v", err)
	}

	// Rotate key: old ciphertext still decrypts via retiring key, new encrypt uses new key.
	firstKey, _ := mgr.Active(ctx, keyring.PurposeSettingsEncryption)
	secondKey, err := mgr.Rotate(ctx, keyring.PurposeSettingsEncryption, keyring.AlgAES256GCM)
	if err != nil {
		t.Fatalf("Rotate: %v", err)
	}
	got, err = enc.Decrypt(ctx, keyring.PurposeSettingsEncryption, ct1, aad)
	if err != nil || !bytes.Equal(got, plaintext) {
		t.Fatalf("Decrypt after rotate: got=%q err=%v", got, err)
	}
	ct2, err := enc.Encrypt(ctx, keyring.PurposeSettingsEncryption, plaintext, aad)
	if err != nil {
		t.Fatalf("Encrypt after rotate: %v", err)
	}
	if !strings.Contains(string(ct2), base64.RawURLEncoding.EncodeToString([]byte(secondKey.ID))) {
		t.Fatalf("expected new ciphertext to reference rotated kid %q", secondKey.ID)
	}

	// Revoking old key blocks decrypting old ciphertext.
	if err := mgr.Revoke(ctx, keyring.PurposeSettingsEncryption, firstKey.ID); err != nil {
		t.Fatalf("Revoke: %v", err)
	}
	if _, err := enc.Decrypt(ctx, keyring.PurposeSettingsEncryption, ct1, aad); !errors.Is(err, keyring.ErrDecryptFailed) {
		t.Fatalf("expected ErrDecryptFailed after revocation, got %v", err)
	}
}

func TestLoadStaticStoreFromConfigAndReadOnly(t *testing.T) {
	ctx := context.Background()
	raw1 := make([]byte, 32)
	raw2 := make([]byte, 32)
	_, _ = rand.Read(raw1)
	_, _ = rand.Read(raw2)

	cfg := mapConfig{
		"security.keys.settings": "hex:" + hex.EncodeToString(raw1),
		"security.keys.jwt":      "base64:" + base64.RawURLEncoding.EncodeToString(raw2),
	}
	store, err := keyring.LoadStaticStoreFromConfig(cfg,
		keyring.ConfigKeySpec{
			ConfigKey: "security.keys.settings",
			KeyID:     "env-settings-1",
			Purpose:   keyring.PurposeSettingsEncryption,
			Algorithm: keyring.AlgAES256GCM,
		},
		keyring.ConfigKeySpec{
			ConfigKey: "security.keys.jwt",
			KeyID:     "env-jwt-1",
			Purpose:   keyring.PurposeJWTSigning,
			Algorithm: keyring.AlgHS256,
		},
	)
	if err != nil {
		t.Fatalf("LoadStaticStoreFromConfig: %v", err)
	}
	mgr, err := keyring.NewManager(store)
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	k, err := mgr.Active(ctx, keyring.PurposeSettingsEncryption)
	if err != nil || k.ID != "env-settings-1" {
		t.Fatalf("Active settings key: id=%q err=%v", k.ID, err)
	}
	if _, err := mgr.Rotate(ctx, keyring.PurposeSettingsEncryption, keyring.AlgAES256GCM); !errors.Is(err, keyring.ErrReadOnly) {
		t.Fatalf("expected ErrReadOnly on Rotate, got %v", err)
	}
	if err := mgr.Revoke(ctx, keyring.PurposeSettingsEncryption, "env-settings-1"); !errors.Is(err, keyring.ErrReadOnly) {
		t.Fatalf("expected ErrReadOnly on Revoke, got %v", err)
	}
	// EnsureActive on existing purpose returns existing key without writing.
	k2, err := mgr.EnsureActive(ctx, keyring.PurposeSettingsEncryption, keyring.AlgAES256GCM)
	if err != nil || k2.ID != "env-settings-1" {
		t.Fatalf("EnsureActive on existing static key: id=%q err=%v", k2.ID, err)
	}
	// EnsureActive on missing purpose fails closed with ErrReadOnly.
	if _, err := mgr.EnsureActive(ctx, keyring.PurposeOIDCSecret, keyring.AlgAES256GCM); !errors.Is(err, keyring.ErrReadOnly) {
		t.Fatalf("expected ErrReadOnly for missing static purpose, got %v", err)
	}

	// LoadStaticStoreFromConfigWithClock stamps deterministic CreatedAt timestamps.
	fake := clock.NewSentinelFake()
	clkStore, err := keyring.LoadStaticStoreFromConfigWithClock(cfg, fake,
		keyring.ConfigKeySpec{
			ConfigKey: "security.keys.settings",
			KeyID:     "env-settings-clk",
			Purpose:   keyring.PurposeSettingsEncryption,
			Algorithm: keyring.AlgAES256GCM,
		},
	)
	if err != nil {
		t.Fatalf("LoadStaticStoreFromConfigWithClock: %v", err)
	}
	clkKey, err := clkStore.Get(ctx, keyring.PurposeSettingsEncryption, "env-settings-clk")
	if err != nil || !clkKey.CreatedAt.Equal(clock.SentinelTime) {
		t.Fatalf("static key CreatedAt = %v (err=%v), want %v", clkKey.CreatedAt, err, clock.SentinelTime)
	}
}
