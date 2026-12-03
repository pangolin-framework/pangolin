---
title: Built-in Auth Modules (Identity, TOTP, OIDC, API Key, Device Login)
description: Ready-to-use optional authentication modules covering users, devices, and systems across PostgreSQL, MySQL, and SQLite on top of security/identity.Pipeline.
---

:::tip[New in v0.3.0]
This page covers the complete **v0.3.0** authentication suite: `security/authn.KeyRingJWT`, `security/identity.Impersonator`, `modules/identity` (with TOTP & Impersonation), isolated sub-module `modules/identity/oidc`, `modules/apikey`, and `modules/deviceauth`.
:::

## 1. Account & Login Module (`modules/identity`)

`modules/identity` provides full user lifecycle and authentication persistence across PostgreSQL, MySQL, and SQLite (migration `4400001_identity.sql` via `modules/identity/database.MigrationsFor(engine)`):

- **Argon2id Password Hashing**: Uses `golang.org/x/crypto/argon2` in standard PHC format with constant-time comparison.
- **Dual-Track Tokens & Sessions**:
  - **Self-Issued Short-Lived Access JWT** (`security/authn.KeyRingJWT`): Pure stdlib support for `HS256`, `EdDSA`, `ES256`, and `RS256` with per-request `AccountChecker` status/revision verification for **instant suspension**.
  - **Stateful Browser Sessions & Opaque Refresh Rotation**: Every `Refresh` rotates tokens atomically; replaying an already-used token triggers immediate **family-wide revocation** (`ErrRefreshReplay`).
- **Governance & Self-Service**: Configurable per-tenant or global account uniqueness, pending signup approval queue (`pending` → `approve` / `reject`), password-change revocation of other sessions, security event log, and `modules/identity/http` endpoints.
- **RFC 6238 TOTP & Admin Impersonation**: Pure-stdlib TOTP enrollment with replay step protection, hashed single-use recovery codes, per-tenant MFA enforcement, and audited `Actor` + `Subject` impersonation (`security/identity.Impersonator`) forbidding chained or self-impersonation.

---

## 2. External Login / OIDC (`modules/identity/oidc` Sub-Module)

Isolated in its own Go sub-module (`modules/identity/oidc/go.mod`, migration `4400002_identity_oidc.sql`) wrapping `golang.org/x/oauth2` and `github.com/coreos/go-oidc/v3` so root `go.mod` remains minimal:

- **Auth-Code + PKCE (S256)** with single-use `state` and `nonce` verification.
- **Dynamic Provider Management**: Per-tenant providers persisted across all 3 SQL engines with `client_secret` encrypted via `security/keyring.EnvelopeEncryptor` (`PurposeOIDCSecret`).
- **Unbound Account Flows**: Returns a short-lived `LinkTicket` (`CallbackUnbound`) for explicit `CompleteUnboundCreate` or `CompleteUnboundBind`.
- **Group-to-Role Sync**: Synchronizes IdP groups to `security/policy.GrantStore` role assignments on every login.

---

## 3. System-to-System API Keys (`modules/apikey`)

Pure-stdlib S2S authentication (`4500001_apikey.sql`):

- **Creator Permission Ceiling**: `Create` verifies the creator holds every requested permission (`ErrPermissionEscalation` on escalation); `Service.Authorizer` caps key permissions strictly to its granted set.
- **Zero-Downtime Rotation & Instant Revocation**: `Rotate` accepts both old and new secrets during the grace period; `Revoke` immediately invalidates the key and fires `OnRevoked` (e.g. to disconnect live `modules/realtime` sessions).
- **Expiration Reminders**: `NotifyExpiring` flags expiring keys once per window via `OnExpiring`.

---

## 4. Device Key Login (`modules/deviceauth`)

Inspired by `porthole`, 100% Go stdlib `crypto/ed25519` on the server (`4600001_deviceauth.sql`):

- **Browser Approval Flow**: Local Ed25519 key generation, SHA-256 public key fingerprint, approval URL, and optional confirmation code.
- **Challenge-Response Auth**: Single-use nonce signing implementing `security/identity.Verifier` (`DeviceKind`).
- **Signed Management HTTP Requests**: `SignHTTPRequest` / `VerifyHTTPRequest` signs `Method + URI + Body + Timestamp + Nonce` with replay window protection.
- **Key Rotation & Instant Revocation**: Safe public key rotation with grace window and instant revocation.
