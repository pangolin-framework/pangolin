package keyring_test

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/security/keyring"
)

type customKeyRing struct {
	activeKey keyring.Key
	getKey    keyring.Key
}

func (r customKeyRing) Active(context.Context, string) (keyring.Key, error) {
	return r.activeKey.Clone(), nil
}
func (r customKeyRing) EnsureActive(context.Context, string, keyring.Algorithm) (keyring.Key, error) {
	return r.activeKey.Clone(), nil
}
func (r customKeyRing) Get(context.Context, string, string) (keyring.Key, error) {
	return r.getKey.Clone(), nil
}
func (r customKeyRing) List(context.Context, string) ([]keyring.KeyMetadata, error) { return nil, nil }
func (r customKeyRing) Rotate(context.Context, string, keyring.Algorithm) (keyring.Key, error) {
	return r.activeKey.Clone(), nil
}
func (r customKeyRing) Revoke(context.Context, string, string) error { return nil }

func TestAESGCMEncryptorRejectsHS256AndWrongMetadata(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 5, 0, 0, 0, 0, time.UTC)

	// 1. Algorithm confusion: HS256 32-byte key MUST be rejected by AESGCMEncryptor Encrypt & Decrypt.
	hsKey, err := keyring.GenerateKey("p.hs", keyring.AlgHS256, now)
	if err != nil {
		t.Fatal(err)
	}
	store, _ := keyring.NewMemoryStore(hsKey)
	mgr, _ := keyring.NewManager(store)
	enc, _ := keyring.NewAESGCMEncryptor(mgr, false)
	if _, err := enc.Encrypt(ctx, "p.hs", []byte("secret"), nil); !errors.Is(err, keyring.ErrInvalid) {
		t.Fatalf("Encrypt with HS256 key must fail with ErrInvalid, got %v", err)
	}
	fakeEnv := []byte("pgk1:" +
		base64.RawURLEncoding.EncodeToString([]byte(hsKey.ID)) + "." +
		base64.RawURLEncoding.EncodeToString(make([]byte, 12)) + "." +
		base64.RawURLEncoding.EncodeToString([]byte("ciphertext-payload")))
	if _, err := enc.Decrypt(ctx, "p.hs", fakeEnv, nil); !errors.Is(err, keyring.ErrInvalid) {
		t.Fatalf("Decrypt with HS256 key must fail with ErrInvalid, got %v", err)
	}

	// 2. Stub KeyRing returning mismatched Purpose, mismatched ID, or non-whitelisted State.
	aesKey, _ := keyring.GenerateKey("p.enc", keyring.AlgAES256GCM, now)
	goodRing := customKeyRing{activeKey: aesKey, getKey: aesKey}
	goodEnc, _ := keyring.NewAESGCMEncryptor(goodRing, false)
	ct, err := goodEnc.Encrypt(ctx, "p.enc", []byte("hello"), []byte("aad"))
	if err != nil {
		t.Fatalf("Encrypt valid: %v", err)
	}

	// Wrong purpose on Active key.
	wrongPurp := aesKey.Clone()
	wrongPurp.Purpose = "p.other"
	badPurpEnc, _ := keyring.NewAESGCMEncryptor(customKeyRing{activeKey: wrongPurp, getKey: wrongPurp}, false)
	if _, err := badPurpEnc.Encrypt(ctx, "p.enc", []byte("hello"), nil); !errors.Is(err, keyring.ErrInvalid) {
		t.Fatalf("Encrypt purpose mismatch: got %v want ErrInvalid", err)
	}
	if _, err := badPurpEnc.Decrypt(ctx, "p.enc", ct, []byte("aad")); !errors.Is(err, keyring.ErrDecryptFailed) {
		t.Fatalf("Decrypt purpose mismatch: got %v want ErrDecryptFailed", err)
	}

	// Wrong ID on Get key.
	wrongID := aesKey.Clone()
	wrongID.ID = "k_different"
	badIDEnc, _ := keyring.NewAESGCMEncryptor(customKeyRing{activeKey: aesKey, getKey: wrongID}, false)
	if _, err := badIDEnc.Decrypt(ctx, "p.enc", ct, []byte("aad")); !errors.Is(err, keyring.ErrDecryptFailed) {
		t.Fatalf("Decrypt ID mismatch: got %v want ErrDecryptFailed", err)
	}

	// Unknown / compromised state on Get key fails closed with ErrDecryptFailed + ErrKeyRevoked.
	badState := aesKey.Clone()
	badState.State = keyring.State("compromised")
	badStateEnc, _ := keyring.NewAESGCMEncryptor(customKeyRing{activeKey: badState, getKey: badState}, false)
	if _, err := badStateEnc.Encrypt(ctx, "p.enc", []byte("hello"), nil); !errors.Is(err, keyring.ErrInvalid) {
		t.Fatalf("Encrypt bad state: got %v want ErrInvalid", err)
	}
	if _, err := badStateEnc.Decrypt(ctx, "p.enc", ct, []byte("aad")); !errors.Is(err, keyring.ErrDecryptFailed) || !errors.Is(err, keyring.ErrKeyRevoked) {
		t.Fatalf("Decrypt bad state: got %v want ErrDecryptFailed+ErrKeyRevoked", err)
	}
}

func TestAESGCMEncryptorConcurrentEncryptDecryptRotate(t *testing.T) {
	ctx := context.Background()
	store, _ := keyring.NewMemoryStore()
	mgr, _ := keyring.NewManager(store)
	enc, _ := keyring.NewAESGCMEncryptor(mgr, true)

	const workers = 12
	start := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(workers)
	for i := 0; i < workers; i++ {
		go func(id int) {
			defer wg.Done()
			<-start
			if id == 0 {
				for j := 0; j < 4; j++ {
					if _, err := mgr.Rotate(ctx, keyring.PurposeSettingsEncryption, keyring.AlgAES256GCM); err != nil {
						t.Errorf("Rotate: %v", err)
						return
					}
				}
				return
			}
			plain := make([]byte, 32)
			_, _ = rand.Read(plain)
			for j := 0; j < 10; j++ {
				ct, err := enc.Encrypt(ctx, keyring.PurposeSettingsEncryption, plain, []byte("aad"))
				if err != nil {
					t.Errorf("Encrypt: %v", err)
					return
				}
				got, err := enc.Decrypt(ctx, keyring.PurposeSettingsEncryption, ct, []byte("aad"))
				if err != nil || !bytes.Equal(got, plain) {
					t.Errorf("Decrypt mismatch: err=%v", err)
					return
				}
			}
		}(i)
	}
	close(start)
	wg.Wait()
}
