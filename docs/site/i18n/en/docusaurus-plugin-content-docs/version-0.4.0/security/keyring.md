---
title: Persistent KeyRing & Envelope Encryption
sidebar_label: KeyRing & Encryption
description: Understand from first principles why production applications need a unified KeyRing, learn how to manage JWT signing, settings encryption, and OIDC secrets across PostgreSQL/MySQL/SQLite using stdlib-only security/keyring, and safely perform zero-downtime key rotation and immediate revocation.
---

> **Where You Are in the Architecture**: `Application Composition Root` **`[ security/keyring (Unified Key Lifecycle + AES-256-GCM Envelope Encryption) ]`** `→ Shared by JWT Signing / Encrypted Settings / OIDC Providers`
>
> **Recommended Prerequisites**: Read [Application Configuration](../fundamentals/configuration.mdx) and [Neutral Database Access](../data/database.md) first.

:::tip[New in v0.3.0]
This guide introduces **`security/keyring`** and **`security/keyring/database`** added in **v0.3.0**. The entire package uses only the Go standard library (zero external crypto dependencies) and supports **PostgreSQL, MySQL 8.4, and SQLite**.
:::

## Why Can't You Just Put One Secret in an Environment Variable?

When building a backend service for the first time, the most natural instinct is to define `JWT_SECRET=my-secret` in an environment variable and reuse it to sign tokens—or even encrypt third-party API keys stored in the database. In production, four painful problems show up quickly:

1. **Rotating a key logs every user out at once**: Changing the env var and restarting immediately invalidates existing tokens and makes rows encrypted with the old key unreadable.
2. **Reusing one secret across purposes magnifies blast radius**: Sharing a single key between JWT signing (`EdDSA`/`HS256`) and data encryption (`AES-256-GCM`) means one leak compromises everything.
3. **Accidental leaks in logs and debug output**: Printing a struct containing a secret via `slog.Info` or returning it in JSON writes raw key bytes into your logs.
4. **High friction for single-binary / self-hosted deployments**: Manually generating three or four Base64 keys before first boot is tedious and error-prone.

panGOlin's `security/keyring` isolates keys by **purpose**, enables zero-downtime rotation with a **three-state lifecycle**, and prevents accidental secret leakage at the Go type level.

---

## 1. Key Three-State Lifecycle & Built-in Purposes

Every purpose (`keyring.PurposeJWTSigning`, `keyring.PurposeSettingsEncryption`, `keyring.PurposeOIDCSecret`, etc.) independently tracks its own key versions:

```text
  [active]    ── At most ONE active key per purpose at any time
     │           ✔ Signs new JWTs / encrypts new data
     │           ✔ Verifies existing JWTs / decrypts existing data
     │
     ▼  Call mgr.Rotate(ctx, purpose, alg) (atomic switch in one DB transaction)
  [retiring]  ── Previous key is demoted automatically; new key becomes active immediately
     │           ✘ Never signs new tokens or encrypts new data
     │           ✔ Still verifies existing JWTs and decrypts existing ciphertexts during grace period (zero downtime!)
     │
     ▼  Grace period ends or leak suspected -> call mgr.Revoke(ctx, purpose, keyID)
  [revoked]   ── Permanently disabled
                 ✘ All verification and decryption fail closed immediately (ErrKeyRevoked)
```

| Built-in Purpose Constant | Typical Use | Recommended Algorithm |
|---|---|---|
| `keyring.PurposeJWTSigning` (`"jwt.signing"`) | `modules/identity` / `security/authn.KeyRingJWT` Access JWT signing | `keyring.AlgEd25519` (`"EdDSA"`), `AlgES256`, `AlgRS256`, `AlgHS256` |
| `keyring.PurposeSettingsEncryption` (`"settings.encryption"`) | Encrypted `platform/settings` values and TOTP secrets | `keyring.AlgAES256GCM` (`"AES-256-GCM"`) |
| `keyring.PurposeOIDCSecret` (`"oidc.secret"`) | Dynamic `modules/identity/oidc` provider `client_secret` encryption | `keyring.AlgAES256GCM` (`"AES-256-GCM"`) |
| `keyring.PurposeRequestSigning` (`"request.signing"`) | Internal request signing or webhook HMAC keys | `keyring.AlgHS256` or `keyring.AlgEd25519` |

### Choosing a Storage Mode

| Deployment Scenario | Recommended Store | Pros & Notes |
|---|---|---|
| **Single binary / SQLite self-hosted (zero-config boot)** | `keyringdb.NewStore(db, dialect, nil)` + `keyring.WithAutoInit(...)` | Auto-generates and persists keys on first boot; concurrent startups converge atomically via `UNIQUE(active_purpose)` |
| **Production multi-node (PostgreSQL / MySQL)** | `keyringdb.NewStore(db, dialect, kekWrapper)` + `keyring.WithAutoInit(...)` | Key material in DB is envelope-encrypted by a master KEK (from env/KMS) so leaked DB backups never expose raw keys |
| **Strict read-only compliance (KMS / env only)** | `keyring.LoadStaticStoreFromConfig(cfg, "keyring")` | Keys never touch the database; `Rotate`/`Revoke` return `ErrReadOnly` |

---

## 2. Apply Migrations and Wire `Manager` & `AESGCMEncryptor`

### Step 1: Apply the Cross-3-DB Migration (`4200001_keyring.sql`)

```go title="Add KeyRing to your cross-3-DB migration list ✅"
package main

import (
	"context"
	"database/sql"
	"io/fs"

	dbport "github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/migration"
	keyringdb "github.com/pangolin-framework/pangolin/security/keyring/database"
)

func migrateKeyRing(ctx context.Context, adminDB *sql.DB, dialect dbport.Dialect) error {
	sources := migration.JoinFS(map[string]fs.FS{
		"keyring": keyringdb.MigrationsFor(dialect.Engine),
	})
	runner, err := migration.New(adminDB, dialect, sources, 4200001, 5000000)
	if err != nil {
		return err
	}
	return runner.Apply(ctx, []migration.ModuleMigrations{
		{Module: "keyring", Directory: "keyring"},
	})
}
```

### Step 2: Assemble `keyring.Manager` and `AESGCMEncryptor`

```go title="Assemble a persistent KeyRing and AES-256-GCM envelope encryptor ✅"
package main

import (
	"context"
	"database/sql"
	"fmt"

	dbport "github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/security/keyring"
	keyringdb "github.com/pangolin-framework/pangolin/security/keyring/database"
)

func setupKeyRing(
	ctx context.Context,
	db *sql.DB,
	dialect dbport.Dialect,
	masterKEK []byte, // Optional 32-byte master key; pass nil for zero-config auto-init
) (*keyring.Manager, keyring.EnvelopeEncryptor, error) {
	// 1. (Optional) Wrap DB key material with a 32-byte master KEK.
	var wrapper keyring.EnvelopeEncryptor
	if len(masterKEK) > 0 {
		var err error
		wrapper, err = keyring.NewStaticEncryptor("keyring.wrap", "kek-v1", masterKEK)
		if err != nil {
			return nil, nil, err
		}
	}

	// 2. Create the cross-3-DB store (does not own db.Close()).
	store, err := keyringdb.NewStore(db, dialect, wrapper)
	if err != nil {
		return nil, nil, err
	}

	// 3. Create the Manager with per-purpose auto-init algorithms.
	mgr, err := keyring.NewManager(store, keyring.WithAutoInit(map[string]keyring.Algorithm{
		keyring.PurposeJWTSigning:         keyring.AlgEd25519,
		keyring.PurposeSettingsEncryption: keyring.AlgAES256GCM,
		keyring.PurposeOIDCSecret:         keyring.AlgAES256GCM,
	}))
	if err != nil {
		return nil, nil, err
	}

	// 4. Create the AES-256-GCM envelope encryptor (second arg true allows decrypting retiring keys).
	enc, err := keyring.NewAESGCMEncryptor(mgr, true)
	if err != nil {
		return nil, nil, err
	}

	if _, err := mgr.Active(ctx, keyring.PurposeSettingsEncryption); err != nil {
		return nil, nil, fmt.Errorf("init keyring: %w", err)
	}
	return mgr, enc, nil
}
```

---

## 3. Envelope Encryption & Decryption (Bind `AAD` to Prevent Ciphertext Swapping)

Always pass owner + field identity in `aad` (Additional Authenticated Data). `AESGCMEncryptor` formats ciphertexts as `pgk1:<b64(kid)>.<b64(nonce)>.<b64(ciphertext)>` and authenticates `purpose`, `kid`, and `aad` together—moving a ciphertext to another tenant or field immediately fails with `ErrDecryptFailed`:

```go title="Seal and open sensitive fields with AES-256-GCM and AAD ✅"
func sealAndOpenSecret(ctx context.Context, enc keyring.EnvelopeEncryptor, tenantID, keyName string, plaintext []byte) ([]byte, []byte, error) {
	aad := []byte(tenantID + ":" + keyName)

	// Encrypt using the active key (kid is embedded automatically)
	ciphertext, err := enc.Encrypt(ctx, keyring.PurposeSettingsEncryption, plaintext, aad)
	if err != nil {
		return nil, nil, err
	}

	// Decrypt by embedded kid (accepts active & retiring keys) while verifying AAD
	opened, err := enc.Decrypt(ctx, keyring.PurposeSettingsEncryption, ciphertext, aad)
	return ciphertext, opened, err
}
```

---

## 4. Rotating and Revoking Keys (`Rotate` / `Revoke`)

```go title="Zero-downtime rotation (Rotate) and post-grace revocation (Revoke) ✅"
// 1. Periodic rotation: demotes the current active key to retiring and creates a new active key atomically.
//    Existing JWTs and ciphertexts remain valid during the grace window.
func rotateEncryptionKey(ctx context.Context, mgr *keyring.Manager) (keyring.KeyMetadata, error) {
	newKey, err := mgr.Rotate(ctx, keyring.PurposeSettingsEncryption, keyring.AlgAES256GCM)
	if err != nil {
		return keyring.KeyMetadata{}, err
	}
	return newKey.Metadata(), nil
}

// 2. Revoke an old key once migration completes or if compromise is suspected; all decrypt/verify calls fail immediately.
func revokeOldKey(ctx context.Context, mgr *keyring.Manager, oldKeyID string) error {
	return mgr.Revoke(ctx, keyring.PurposeSettingsEncryption, oldKeyID)
}
```

---

## 5. Standalone JWT Signing & Verification (`authn.KeyRingJWT`)

If you do not use the full `modules/identity` module, you can wire `keyring.KeyRing` directly into `security/authn.NewKeyRingJWT` (`EdDSA`, `ES256`, `RS256`, `HS256`) and register it on `identity.Pipeline`:

```go title="Create a standalone KeyRing-backed JWT issuer & verifier ✅"
package main

import (
	"context"
	"time"

	"github.com/pangolin-framework/pangolin/security/authn"
	secid "github.com/pangolin-framework/pangolin/security/identity"
	"github.com/pangolin-framework/pangolin/security/keyring"
)

func setupStandaloneKeyRingJWT(kr keyring.KeyRing) (*authn.KeyRingJWT, *secid.Pipeline, error) {
	jwtSvc, err := authn.NewKeyRingJWT(kr, authn.KeyRingJWTConfig{
		Purpose:   keyring.PurposeJWTSigning,
		Issuer:    "https://auth.example.com",
		Audience:  "my-api",
		AccessTTL: 15 * time.Minute,
		AccountChecker: func(ctx context.Context, claims authn.TokenClaims) error {
			// Optional: verify account suspension or revision on every token check
			return nil
		},
	})
	if err != nil {
		return nil, nil, err
	}
	pipe, err := secid.NewPipeline(jwtSvc)
	return jwtSvc, pipe, err
}
```

---

## 6. Built-in Leak Prevention: `SecretBytes` & `Key`

`keyring.SecretBytes` and `keyring.Key` enforce output redaction across standard Go sinks:
- `fmt.Sprintf("%s", k)` / `fmt.Sprintf("%#v", k)` → prints non-sensitive fields plus `Material:[REDACTED]`
- `json.Marshal(k)` → serializes `KeyMetadata` only (`id`, `purpose`, `algorithm`, `state`, `created_at`, `expires_at`), **never key bytes**
- `slog.Info("loaded key", "key", k)` → logs structured metadata only via `LogValue()`
- `SecretBytes.Bytes()` returns a defensive copy, and `Zero()` clears memory when finished

---

## 7. Common Pitfalls

- **❌ Pitfall: Passing `nil` or a fixed constant as `aad`**
  Without binding tenant ID and field name in `aad`, an attacker able to alter a DB row could copy Tenant A's ciphertext into Tenant B's row.
- **❌ Pitfall: Calling `Revoke` immediately after `Rotate`**
  Leave the old key in `retiring` longer than your maximum Access JWT TTL (or until old rows are re-encrypted) before revoking.
- **❌ Pitfall: Restarting without `masterKEK` after wrapping DB keys**
  Rows with `wrapped = true` fail closed with `ErrDecryptFailed` if no `Wrapper` is supplied.

## Next Steps

- Head to **[Built-in Auth Modules Overview](auth-modules/overview.md)** to wire user login and OIDC, or **[Layered Settings & Encrypted Settings](../platform/settings.mdx)** to protect application secrets.
