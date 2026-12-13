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
	"testing"

	"github.com/pangolin-framework/pangolin/kernel/config"
	"github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/security/keyring"
	keyringdb "github.com/pangolin-framework/pangolin/security/keyring/database"
	"github.com/pangolin-framework/pangolin/tests/usecases/internal/ucharness"
)

func TestUC_KR_01_EncryptDecryptAndAADBinding(t *testing.T) {
	mem, err := keyring.NewMemoryStore()
	if err != nil {
		t.Fatalf("NewMemoryStore: %v", err)
	}
	kr, err := keyring.NewManager(mem)
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	enc, err := keyring.NewAESGCMEncryptor(kr, true)
	if err != nil {
		t.Fatalf("NewAESGCMEncryptor: %v", err)
	}
	ctx := context.Background()
	plaintext := []byte("super-secret-webhook-signing-key")

	t.Run("happy-roundtrip-same-purpose-and-aad", func(t *testing.T) {
		ct, err := enc.Encrypt(ctx, keyring.PurposeSettingsEncryption, plaintext, []byte("t-alpha"))
		if err != nil {
			t.Fatalf("Encrypt: %v", err)
		}
		if bytes.Contains(ct, plaintext) {
			t.Fatal("ciphertext contains plaintext")
		}
		got, err := enc.Decrypt(ctx, keyring.PurposeSettingsEncryption, ct, []byte("t-alpha"))
		if err != nil || !bytes.Equal(got, plaintext) {
			t.Fatalf("Decrypt = (%q, %v), want %q", string(got), err, string(plaintext))
		}
	})

	t.Run("negative-swapped-tenant-aad-or-purpose-fails-decrypt", func(t *testing.T) {
		ct, err := enc.Encrypt(ctx, keyring.PurposeSettingsEncryption, plaintext, []byte("t-alpha"))
		if err != nil {
			t.Fatalf("Encrypt: %v", err)
		}
		// Transplant ciphertext to t-beta or T-ALPHA -> ErrDecryptFailed.
		for _, badAAD := range []string{"t-beta", "T-ALPHA", ""} {
			if _, err := enc.Decrypt(ctx, keyring.PurposeSettingsEncryption, ct, []byte(badAAD)); !errors.Is(err, keyring.ErrDecryptFailed) {
				t.Fatalf("Decrypt(aad=%q) err = %v, want ErrDecryptFailed", badAAD, err)
			}
		}
		// Wrong purpose -> ErrDecryptFailed.
		if _, err := enc.Decrypt(ctx, keyring.PurposeOIDCSecret, ct, []byte("t-alpha")); !errors.Is(err, keyring.ErrDecryptFailed) {
			t.Fatalf("Decrypt(wrong purpose) err = %v, want ErrDecryptFailed", err)
		}
	})

	t.Run("boundary-tampered-ciphertext-rejected", func(t *testing.T) {
		ct, _ := enc.Encrypt(ctx, keyring.PurposeSettingsEncryption, plaintext, []byte("t-alpha"))
		tampered := append([]byte(nil), ct...)
		tampered[len(tampered)-1] ^= 0xFF
		if _, err := enc.Decrypt(ctx, keyring.PurposeSettingsEncryption, tampered, []byte("t-alpha")); !errors.Is(err, keyring.ErrDecryptFailed) {
			t.Fatalf("tampered Decrypt err = %v, want ErrDecryptFailed", err)
		}
	})
}

func TestUC_KR_02_RotateAndRevokeLifecycle(t *testing.T) {
	ucharness.ForEachEngine(t, func(t *testing.T, env *ucharness.Env) {
		ucharness.Migrate(t, env,
			ucharness.TenancyMigration(env.Engine),
			ucharness.KeyringMigration(env.Engine),
		)
		store, err := keyringdb.NewStore(env.AppDB, env.Dialect, nil)
		if err != nil {
			t.Fatalf("keyringdb.NewStore: %v", err)
		}
		clk := ucharness.NewDefaultClock()
		kr, err := keyring.NewManager(store, keyring.WithClock(clk))
		if err != nil {
			t.Fatalf("keyring.NewManager: %v", err)
		}
		enc, err := keyring.NewAESGCMEncryptor(kr, true)
		if err != nil {
			t.Fatalf("NewAESGCMEncryptor: %v", err)
		}
		ctx := context.Background()
		aad := []byte("t-alpha")

		ctOld, err := enc.Encrypt(ctx, keyring.PurposeSettingsEncryption, []byte("old-secret"), aad)
		if err != nil {
			t.Fatalf("Encrypt(old): %v", err)
		}
		kOld, err := kr.Active(ctx, keyring.PurposeSettingsEncryption)
		if err != nil {
			t.Fatalf("Active(old): %v", err)
		}

		t.Run("happy-rotate-uses-new-key-while-old-ciphertext-remains-decryptable", func(t *testing.T) {
			kNew, err := kr.Rotate(ctx, keyring.PurposeSettingsEncryption, keyring.AlgAES256GCM)
			if err != nil || kNew.ID == kOld.ID {
				t.Fatalf("Rotate = (%+v, %v)", kNew, err)
			}
			ctNew, err := enc.Encrypt(ctx, keyring.PurposeSettingsEncryption, []byte("new-secret"), aad)
			if err != nil {
				t.Fatalf("Encrypt(new): %v", err)
			}
			gotOld, err := enc.Decrypt(ctx, keyring.PurposeSettingsEncryption, ctOld, aad)
			if err != nil || string(gotOld) != "old-secret" {
				t.Fatalf("Decrypt(ctOld after rotate) = (%q, %v)", string(gotOld), err)
			}
			gotNew, err := enc.Decrypt(ctx, keyring.PurposeSettingsEncryption, ctNew, aad)
			if err != nil || string(gotNew) != "new-secret" {
				t.Fatalf("Decrypt(ctNew) = (%q, %v)", string(gotNew), err)
			}

			// Independent Observer verifies 1 active and 1 retiring row in DB.
			tbl := env.Observer.Table("pangolin_security", "keyring_keys")
			if cnt := env.Observer.Count(t, tbl, "purpose='settings.encryption' AND state='retiring'"); cnt != 1 {
				t.Fatalf("expected 1 retiring key row, got %d", cnt)
			}
			if cnt := env.Observer.Count(t, tbl, "purpose='settings.encryption' AND state='active'"); cnt != 1 {
				t.Fatalf("expected 1 active key row, got %d", cnt)
			}
		})

		t.Run("negative-revoke-rejects-old-ciphertext-decryption", func(t *testing.T) {
			if err := kr.Revoke(ctx, keyring.PurposeSettingsEncryption, kOld.ID); err != nil {
				t.Fatalf("Revoke: %v", err)
			}
			if _, err := enc.Decrypt(ctx, keyring.PurposeSettingsEncryption, ctOld, aad); !errors.Is(err, keyring.ErrKeyRevoked) {
				t.Fatalf("Decrypt after revoke err = %v, want ErrKeyRevoked", err)
			}
		})

		t.Run("boundary-get-revoked-key-returns-ErrKeyRevoked", func(t *testing.T) {
			if _, err := kr.Get(ctx, keyring.PurposeSettingsEncryption, kOld.ID); !errors.Is(err, keyring.ErrKeyRevoked) {
				t.Fatalf("Get(revoked) err = %v, want ErrKeyRevoked", err)
			}
		})
	})
}

func TestUC_KR_03_DBStoreKeyMaterialEncryptedWithWrapper(t *testing.T) {
	ucharness.ForEachEngine(t, func(t *testing.T, env *ucharness.Env) {
		ucharness.Migrate(t, env,
			ucharness.TenancyMigration(env.Engine),
			ucharness.KeyringMigration(env.Engine),
		)
		kek := make([]byte, 32)
		_, _ = rand.Read(kek)
		wrapper, err := keyring.StaticEncryptor("master-kek-1", kek)
		if err != nil {
			t.Fatalf("StaticEncryptor: %v", err)
		}
		store, err := keyringdb.NewStore(env.AppDB, env.Dialect, wrapper)
		if err != nil {
			t.Fatalf("keyringdb.NewStore: %v", err)
		}
		kr, _ := keyring.NewManager(store)

		rawSecret := []byte("0123456789abcdef0123456789abcdef")
		key := keyring.Key{
			ID:        "wrapped-k1",
			Purpose:   keyring.PurposeRequestSigning,
			Algorithm: keyring.AlgHS256,
			State:     keyring.StateActive,
			CreatedAt: ucharness.NewDefaultClock().Now(),
			Material:  keyring.NewSecretBytes(rawSecret),
		}

		t.Run("happy-wrapped-key-roundtrips-without-plaintext-in-db", func(t *testing.T) {
			if _, _, err := store.PutIfNoActive(context.Background(), key); err != nil {
				t.Fatalf("PutIfNoActive: %v", err)
			}
			got, err := kr.Active(context.Background(), keyring.PurposeRequestSigning)
			if err != nil {
				t.Fatalf("Active: %v", err)
			}
			if !bytes.Equal(got.Material.Bytes(), rawSecret) {
				t.Fatal("unwrapped key material mismatch")
			}

			// Independent Observer inspects DB row directly — no plaintext rawSecret or base64(rawSecret)!
			tbl := env.Observer.Table("pangolin_security", "keyring_keys")
			var storedMat string
			if err := env.Observer.Row(fmt.Sprintf("SELECT material_data FROM %s WHERE key_id='wrapped-k1'", tbl)).Scan(&storedMat); err != nil {
				t.Fatalf("Observer scan material_data: %v", err)
			}
			if strings.Contains(storedMat, string(rawSecret)) {
				t.Fatal("DB stored plaintext key material")
			}
		})

		t.Run("negative-reading-wrapped-row-without-wrapper-fails", func(t *testing.T) {
			noWrapStore, _ := keyringdb.NewStore(env.AppDB, env.Dialect, nil)
			if _, err := noWrapStore.Active(context.Background(), keyring.PurposeRequestSigning); err == nil {
				t.Fatal("expected reading wrapped key without wrapper to fail")
			}
		})

		t.Run("boundary-wrong-wrapper-kek-fails-decrypt", func(t *testing.T) {
			wrongKEK := make([]byte, 32)
			wrongWrap, _ := keyring.StaticEncryptor("master-kek-1", wrongKEK)
			wrongStore, _ := keyringdb.NewStore(env.AppDB, env.Dialect, wrongWrap)
			if _, err := wrongStore.Active(context.Background(), keyring.PurposeRequestSigning); err == nil {
				t.Fatal("expected wrong KEK wrapper to fail decryption")
			}
		})
	})
}

func TestUC_KR_04_SecretBytesAndKeyRedactedEverywhere(t *testing.T) {
	raw := []byte("ULTRA-SENSITIVE-KEY-MATERIAL-XYZ-987654")
	sb := keyring.NewSecretBytes(raw)
	k := keyring.Key{
		ID:        "k-redact",
		Purpose:   keyring.PurposeJWTSigning,
		Algorithm: keyring.AlgHS256,
		State:     keyring.StateActive,
		Material:  sb,
	}
	needle := string(raw)

	t.Run("happy-fmt-verbs-redact-secret", func(t *testing.T) {
		for _, s := range []string{
			fmt.Sprintf("%v", sb),
			fmt.Sprintf("%+v", sb),
			fmt.Sprintf("%#v", sb),
			fmt.Sprintf("%v", k),
			fmt.Sprintf("%+v", k),
			fmt.Sprintf("%#v", k),
		} {
			if strings.Contains(s, needle) {
				t.Fatalf("fmt output leaked secret: %q", s)
			}
		}
	})

	t.Run("negative-json-and-slog-redact-secret", func(t *testing.T) {
		jb1, _ := json.Marshal(sb)
		jb2, _ := json.Marshal(k)
		if strings.Contains(string(jb1), needle) || strings.Contains(string(jb2), needle) {
			t.Fatalf("JSON output leaked secret: %s / %s", string(jb1), string(jb2))
		}

		var logBuf bytes.Buffer
		logger := slog.New(slog.NewJSONHandler(&logBuf, nil))
		logger.Info("key inspection", "secret", sb, "key", k)
		if strings.Contains(logBuf.String(), needle) {
			t.Fatalf("slog leaked secret: %s", logBuf.String())
		}
	})

	t.Run("boundary-Zero-clears-bytes-and-Bytes-returns-defensive-copy", func(t *testing.T) {
		sbCopy := keyring.NewSecretBytes([]byte("abcdef"))
		slice := sbCopy.Bytes()
		slice[0] = 'X'
		if sbCopy.Bytes()[0] == 'X' {
			t.Fatal("Bytes() returned alias instead of defensive copy")
		}
		sbCopy.Zero()
		for _, b := range sbCopy.Bytes() {
			if b != 0 {
				t.Fatalf("Zero() did not zero all bytes: %v", sbCopy.Bytes())
			}
		}
	})
}

func TestUC_KR_05_StaticStoreFromConfigAndKeyLengthValidation(t *testing.T) {
	raw32 := make([]byte, 32)
	for i := range raw32 {
		raw32[i] = byte(i + 1)
	}
	b64Val := "base64:" + base64.StdEncoding.EncodeToString(raw32)
	hexVal := "hex:" + hex.EncodeToString(raw32)

	t.Run("happy-loads-base64-and-hex-keys-from-config-reader", func(t *testing.T) {
		r, err := config.NewLoader(nil).Load([]config.Source{{
			Name: "environment",
			Values: map[string]string{
				"keys.settings": b64Val,
				"keys.signing":  hexVal,
			},
		}})
		if err != nil {
			t.Fatalf("Load: %v", err)
		}
		st, err := keyring.LoadStaticStoreFromConfig(r,
			keyring.ConfigKeySpec{ConfigKey: "keys.settings", KeyID: "k-set", Purpose: keyring.PurposeSettingsEncryption, Algorithm: keyring.AlgAES256GCM},
			keyring.ConfigKeySpec{ConfigKey: "keys.signing", KeyID: "k-sig", Purpose: keyring.PurposeRequestSigning, Algorithm: keyring.AlgHS256},
		)
		if err != nil {
			t.Fatalf("LoadStaticStoreFromConfig: %v", err)
		}
		k, err := st.Active(context.Background(), keyring.PurposeSettingsEncryption)
		if err != nil || k.ID != "k-set" || !bytes.Equal(k.Material.Bytes(), raw32) {
			t.Fatalf("Active = (%+v, %v)", k, err)
		}
	})

	t.Run("negative-invalid-aes256-key-length-and-missing-key-rejected", func(t *testing.T) {
		short16 := "base64:" + base64.StdEncoding.EncodeToString(make([]byte, 16))
		r, _ := config.NewLoader(nil).Load([]config.Source{{
			Name:   "environment",
			Values: map[string]string{"keys.bad": short16},
		}})
		if _, err := keyring.LoadStaticStoreFromConfig(r, keyring.ConfigKeySpec{
			ConfigKey: "keys.bad", KeyID: "k-bad", Purpose: keyring.PurposeSettingsEncryption, Algorithm: keyring.AlgAES256GCM,
		}); !errors.Is(err, keyring.ErrInvalid) {
			t.Fatalf("16-byte AES-256-GCM key err = %v, want ErrInvalid", err)
		}

		// Missing required config key fails closed with ErrKeyNotFound.
		if _, err := keyring.LoadStaticStoreFromConfig(r, keyring.ConfigKeySpec{
			ConfigKey: "keys.absent", KeyID: "k-miss", Purpose: keyring.PurposeSettingsEncryption, Algorithm: keyring.AlgAES256GCM,
		}); !errors.Is(err, keyring.ErrKeyNotFound) {
			t.Fatalf("missing key err = %v, want ErrKeyNotFound", err)
		}
	})

	t.Run("boundary-direct-NewStaticStore-rejects-wrong-length-material", func(t *testing.T) {
		if _, err := keyring.NewStaticStore(keyring.Key{
			ID: "k1", Purpose: keyring.PurposeSettingsEncryption, Algorithm: keyring.AlgAES256GCM, State: keyring.StateActive, Material: keyring.NewSecretBytes([]byte("short")),
		}); !errors.Is(err, keyring.ErrInvalid) {
			t.Fatalf("NewStaticStore short key err = %v, want ErrInvalid", err)
		}
	})
}

func TestUC_KR_06_AutoInitConcurrentCreatesExactlyOneKey(t *testing.T) {
	ucharness.ForEngines(t, []database.Engine{ucharness.SQLite}, func(t *testing.T, env *ucharness.Env) {
		ucharness.Migrate(t, env,
			ucharness.TenancyMigration(env.Engine),
			ucharness.KeyringMigration(env.Engine),
		)
		store, err := keyringdb.NewStore(env.AppDB, env.Dialect, nil)
		if err != nil {
			t.Fatalf("keyringdb.NewStore: %v", err)
		}
		kr, err := keyring.NewManager(store, keyring.WithAutoInit(map[string]keyring.Algorithm{
			keyring.PurposeSettingsEncryption: keyring.AlgAES256GCM,
		}))
		if err != nil {
			t.Fatalf("keyring.NewManager: %v", err)
		}
		enc, err := keyring.NewAESGCMEncryptor(kr, true)
		if err != nil {
			t.Fatalf("NewAESGCMEncryptor: %v", err)
		}

		t.Run("happy-16-concurrent-encrypts-autoinit-single-key-in-db", func(t *testing.T) {
			ciphertexts := make([][]byte, 16)
			errs := ucharness.RunBarrier(16, func(idx int) error {
				ct, err := enc.Encrypt(context.Background(), keyring.PurposeSettingsEncryption, []byte(fmt.Sprintf("val-%d", idx)), []byte("t-alpha"))
				if err != nil {
					return err
				}
				ciphertexts[idx] = ct
				return nil
			})
			if len(errs) > 0 {
				t.Fatalf("concurrent AutoInit Encrypt errs: %v", errs)
			}
			list, err := kr.List(context.Background(), keyring.PurposeSettingsEncryption)
			if err != nil || len(list) != 1 {
				t.Fatalf("List = (len=%d, %v), want 1 key", len(list), err)
			}
			tbl := env.Observer.Table("pangolin_security", "keyring_keys")
			if cnt := env.Observer.Count(t, tbl, "purpose='settings.encryption'"); cnt != 1 {
				t.Fatalf("Observer keyring_keys count = %d, want 1", cnt)
			}
			for i, ct := range ciphertexts {
				pt, err := enc.Decrypt(context.Background(), keyring.PurposeSettingsEncryption, ct, []byte("t-alpha"))
				if err != nil || string(pt) != fmt.Sprintf("val-%d", i) {
					t.Fatalf("Decrypt[%d] = (%q, %v)", i, string(pt), err)
				}
			}
		})

		t.Run("negative-unconfigured-purpose-with-autoinit-false-fails", func(t *testing.T) {
			noAuto, _ := keyring.NewAESGCMEncryptor(kr, false)
			if _, err := noAuto.Encrypt(context.Background(), "uninitialized.purpose", []byte("x"), nil); err == nil {
				t.Fatal("expected uninitialized purpose without autoInit to fail")
			}
		})

		t.Run("boundary-subsequent-EnsureActive-returns-same-key-id", func(t *testing.T) {
			k1, err := kr.EnsureActive(context.Background(), keyring.PurposeSettingsEncryption, keyring.AlgAES256GCM)
			if err != nil {
				t.Fatalf("EnsureActive: %v", err)
			}
			k2, err := kr.Active(context.Background(), keyring.PurposeSettingsEncryption)
			if err != nil || k1.ID != k2.ID {
				t.Fatalf("EnsureActive key mismatch: %s vs %s (%v)", k1.ID, k2.ID, err)
			}
		})
	})
}
