---
title: WebAuthn / Passkeys & SCIM 2.0 Directory Sync
description: Guide to panGOlin v0.12.0 pure-stdlib WebAuthn / Passkeys (AAL3 phishing-resistant auth) and SCIM 2.0 (RFC 7643 / 7644 provisioning with atomic offboarding revocation).
---

# WebAuthn / Passkeys & SCIM 2.0 Directory Sync

## 1. WebAuthn / Passkeys (`modules/identity/webauthn`)

Implemented in 100% pure Go stdlib (migration `4970004_identity_webauthn.sql`, PostgreSQL `FORCE RLS`, MySQL 8.4, and SQLite):

- **Strict RFC 8949 CBOR & COSE**: Supports `ES256` (P-256), `EdDSA` (Ed25519), and `RS256` (RSA `>= 2048`-bit), rejecting indefinite lengths, nesting depth `> 16`, duplicate map keys, and invalid UTF-8.
- **Single-use challenges & origin guard**: Rejects wildcards and non-HTTPS `AllowedOrigins` unless `AllowLocalhostHTTP` is explicitly enabled; challenges are consumed atomically via `platform/cache.EphemeralStore`.
- **Synced Passkey-safe clone detection**: Flags clones only when `(stored > 0 || incoming > 0) && incoming <= stored`, freezing the credential with `ErrCloneDetected` while allowing valid `0 → 0` synced Passkeys.
- **Lockout guard & integration**: `DeleteCredential` blocks removing the last active authentication factor (`ErrLastFactorProtected`). Includes `NewMFAProvider` (AMR `"webauthn"`) and decoupled `ACRProvider` (`urn:pangolin:acr:aal3`).

## 2. SCIM 2.0 Directory Sync (`modules/scim`)

Implemented in 100% pure Go stdlib (migration `4970005_scim.sql` and `modules/scim/http`):

- **RFC 7643 / 7644 endpoints**: Serves `/scim/v2/{ServiceProviderConfig,Schemas,ResourceTypes,Users,Groups}` with `application/scim+json`, mandatory `scim.provision` permission checks, 1 MiB body limit, and optional rate limiting.
- **Entra ID / Okta PATCH quirks & allowlisted filters**:
  - Handles mixed-case `op`, `"True"`/`"False"` string booleans, path-less enterprise URN objects, and filtered paths (`emails[type eq "work"].value`, `members[value eq "..."]`).
  - `ParseFilter` caps length at `1024`, depth at `8`, restricts attributes to indexed allowlists, and compiles cleanly to `persistence/database.WhereBuilder`.
- **Origin-scoped role sync**: Calls `policy.GrantStore.SyncOriginRoles` with `Origin = "scim:<provider_id>"`, never touching `manual` or `oidc:*` roles.
- **Atomic full-chain deprovisioning**: On `active=false` or `DELETE /Users/{id}`, executes inside **one writable UOW**: (1) `Identity.SuspendAccountSystem` (bumping Revision & revoking sessions/refresh tokens), (2) `APIKeys.RevokeCreatorBoundByUser`, (3) `OIDCRevoker.RevokeSubjectGrants`, (4) clear SCIM-origin roles, and (5) record `platform/audit`.

Apply identity migration `4970006` before rollout and connect `identityadapter.WebAuthnACR` to the OP. Existing sessions require fresh WebAuthn verification for AAL3. Clone detection freezes the credential and records an audit in a separate transaction after login rollback. Monitor in-process hook failures. SCIM returns success after commit and retries revocation on repeated disable requests.

Use `If-Match` on PUT, PATCH and DELETE for SCIM users and groups. Stale versions return 412 and duplicate names return 409. Disabling a user with a non-email user name preserves the current email when omitted.

A group version conflict during user deletion returns 409 when the user’s If-Match is valid. Renaming a linked account from an email to a plain name retains the original email as primary when omitted.

Direct passkeys and password plus WebAuthn use `SessionAuthenticationStore` to commit the method, session and initial refresh token together. MFA status or TOTP alone cannot grant AAL3. Bulk revocation can skip confirmed missing sessions. Ordinary logout propagates the error.
