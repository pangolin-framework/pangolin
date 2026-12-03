---
title: Persistent KeyRing & Envelope Encryption
description: Manage self-issued JWT signing keys, encrypted settings, and OIDC secrets across restarts using pure-stdlib security/keyring and three-database storage.
---

:::tip[New in v0.3.0]
This page introduces `security/keyring` and `security/keyring/database` added in **v0.3.0**, delivering zero-external-dependency key rotation, revocation, idempotent auto-initialization, and AES-256-GCM envelope encryption.
:::

## Why a Unified KeyRing?

Production applications rely on multiple cryptographic keys simultaneously:
- Self-issued Access JWT signing (`HS256`, `EdDSA`, `ES256`, `RS256`),
- Sensitive settings encrypted at rest (`AES-256-GCM`),
- Dynamic external OIDC provider `client_secret` encryption.

`security/keyring` unifies key lifecycle management (`active` → `retiring` → `revoked`) under one explicit port so keys rotate cleanly and never leak into logs, audit trails, or HTTP responses.

---

## 1. Redaction-by-Default Primitives (`SecretBytes` & `Key`)

- `keyring.SecretBytes` and `keyring.Key` always emit `"[REDACTED]"` or non-secret `KeyMetadata` (`ID`, `Purpose`, `Algorithm`, `State`, `CreatedAt`, `ExpiresAt`) across `String()`, `GoString()`, `MarshalJSON()`, `MarshalText()`, and `slog.LogValue()`.

---

## 2. Three-Database Persistence & Idempotent Auto-Init

`security/keyring/database` supports **PostgreSQL, MySQL 8.4, and SQLite** via `persistence/database.Dialect` (migration `4200001_keyring.sql` from `MigrationsFor(engine)`):

```go
package main

import (
	"context"
	"database/sql"

	dbport "github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/security/keyring"
	keyringdb "github.com/pangolin-framework/pangolin/security/keyring/database"
)

func setupKeyRing(ctx context.Context, db *sql.DB, dialect dbport.Dialect, kek keyring.EnvelopeEncryptor) (*keyring.Manager, keyring.EnvelopeEncryptor, error) {
	// kek may be nil for zero-config single-binary / SQLite deployments, or a master KEK from env/KMS.
	store, err := keyringdb.NewStore(db, dialect, kek)
	if err != nil {
		return nil, nil, err
	}
	mgr, err := keyring.NewManager(store, keyring.WithAutoInit(map[string]keyring.Algorithm{
		keyring.PurposeJWTSigning:         keyring.AlgEd25519,
		keyring.PurposeSettingsEncryption: keyring.AlgAES256GCM,
		keyring.PurposeOIDCSecret:         keyring.AlgAES256GCM,
	}))
	if err != nil {
		return nil, nil, err
	}
	enc, err := keyring.NewAESGCMEncryptor(mgr, true)
	return mgr, enc, err
}
```

- **Race-Free Auto-Init**: Enforces `UNIQUE(active_purpose)` + `CHECK` so concurrent instances converge atomically onto one active key per purpose.
- **Zero-Downtime Rotation & Instant Revocation**: `Rotate` demotes the previous key to `retiring` (still valid for verification/decryption during grace windows); `Revoke` rejects all future operations immediately.
- **Static Configuration Mode**: Use `keyring.LoadStaticStoreFromConfig` for read-only environment/KMS-injected keys.

---

## 3. Envelope Encryption Format (`EnvelopeEncryptor`)

`keyring.AESGCMEncryptor` encodes ciphertexts as `pgk1:<base64url(kid)>.<base64url(nonce)>.<base64url(ciphertext)>`, binding `purpose`, `kid`, and caller-supplied `aad` into GCM Associated Data to prevent cross-tenant or cross-key ciphertext transplant attacks.
