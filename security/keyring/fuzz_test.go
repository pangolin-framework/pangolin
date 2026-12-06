package keyring_test

import (
	"bytes"
	"context"
	"testing"

	"github.com/pangolin-framework/pangolin/security/keyring"
)

func FuzzAESGCMEnvelopeDecrypt(f *testing.F) {
	ctx := context.Background()
	store, err := keyring.NewMemoryStore()
	if err != nil {
		f.Fatal(err)
	}
	fixedKey := make([]byte, 32)
	for i := range fixedKey {
		fixedKey[i] = byte(0xA0 + i)
	}
	if _, _, err := store.PutIfNoActive(ctx, keyring.Key{
		ID:        "fuzz-key-1",
		Purpose:   keyring.PurposeSettingsEncryption,
		Algorithm: keyring.AlgAES256GCM,
		State:     keyring.StateActive,
		Material:  keyring.NewSecretBytes(fixedKey),
	}); err != nil {
		f.Fatal(err)
	}
	mgr, err := keyring.NewManager(store)
	if err != nil {
		f.Fatal(err)
	}
	enc, err := keyring.NewAESGCMEncryptor(mgr, false)
	if err != nil {
		f.Fatal(err)
	}
	validPlain := []byte("panGOlin-fuzz-secret")
	validAAD := []byte("tenant:t1|key:k1")
	validCT, err := enc.Encrypt(ctx, keyring.PurposeSettingsEncryption, validPlain, validAAD)
	if err != nil {
		f.Fatal(err)
	}

	staticKEK := make([]byte, 32)
	for i := range staticKEK {
		staticKEK[i] = byte(i + 1)
	}
	staticEnc, err := keyring.StaticEncryptor("kek-fuzz", staticKEK)
	if err != nil {
		f.Fatal(err)
	}
	staticCT, err := staticEnc.Encrypt(ctx, "keyring.wrap", validPlain, validAAD)
	if err != nil {
		f.Fatal(err)
	}

	f.Add(keyring.PurposeSettingsEncryption, validCT, validAAD)
	f.Add("keyring.wrap", staticCT, validAAD)
	f.Add(keyring.PurposeSettingsEncryption, []byte(""), []byte(""))
	f.Add(keyring.PurposeSettingsEncryption, []byte("pgk1:a.b.c"), []byte("aad"))
	f.Add(keyring.PurposeSettingsEncryption, []byte("pgk1:!!!.!!!.!!!"), []byte("aad"))

	f.Fuzz(func(t *testing.T, purpose string, ciphertext, aad []byte) {
		pt, err := enc.Decrypt(ctx, purpose, ciphertext, aad)
		if err == nil {
			if purpose != keyring.PurposeSettingsEncryption || !bytes.Equal(aad, validAAD) || !bytes.Equal(pt, validPlain) {
				t.Fatalf("unexpected decryption success for forged input: purpose=%q", purpose)
			}
			// Tampering with AAD or purpose must always fail closed.
			if _, err := enc.Decrypt(ctx, purpose+".other", ciphertext, aad); err == nil {
				t.Fatal("cross-purpose decrypt unexpectedly succeeded")
			}
			tamperedAAD := append(append([]byte(nil), aad...), 'x')
			if _, err := enc.Decrypt(ctx, purpose, ciphertext, tamperedAAD); err == nil {
				t.Fatal("tampered AAD decrypt unexpectedly succeeded")
			}
		}
		spt, serr := staticEnc.Decrypt(ctx, purpose, ciphertext, aad)
		if serr == nil {
			if purpose != "keyring.wrap" || !bytes.Equal(aad, validAAD) || !bytes.Equal(spt, validPlain) {
				t.Fatalf("unexpected static decryption success for forged input: purpose=%q", purpose)
			}
			if _, err := staticEnc.Decrypt(ctx, purpose+".other", ciphertext, aad); err == nil {
				t.Fatal("cross-purpose static decrypt unexpectedly succeeded")
			}
		}
	})
}
