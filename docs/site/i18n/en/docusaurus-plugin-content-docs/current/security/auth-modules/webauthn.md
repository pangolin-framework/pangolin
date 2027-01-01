---
title: WebAuthn / Passkeys Passwordless Auth (modules/identity/webauthn)
sidebar_label: WebAuthn / Passkeys
description: Guide to panGOlin v0.12.0 pure-stdlib WebAuthn / Passkeys (AAL3 phishing-resistant auth), covering strict CBOR/COSE, single-use challenges, clone detection, and atomic SessionAuthenticationStore commits.
---

:::tip[New in v0.12.0]
`modules/identity/webauthn` and `modules/identity/webauthn/database` are **v0.12.0** pure Go standard-library passwordless authentication packages (migration `4970004_identity_webauthn.sql`, paired with `modules/identity/database` migration `4970006_identity_session_webauthn.sql`), supporting **PostgreSQL `FORCE RLS`, MySQL 8.4, and SQLite**.
:::

## 1. Core Capabilities & Pure-Stdlib CBOR / COSE

`modules/identity/webauthn` implements the WebAuthn verification core using zero third-party CBOR/COSE dependencies:

- **Strict RFC 8949 CBOR & COSE verification**: Natively supports `ES256` (`-7`, P-256), `EdDSA` (`-8`, Ed25519), and `RS256` (`-257`, RSA `>= 2048`-bit), rejecting indefinite lengths, nesting depth `> 16`, more than 256 items, duplicate map keys, and invalid UTF-8.
- **`AuthenticatorData` & `AttestationObject` parsing**: Strictly validates authenticator data and attestation objects during enrollment and assertion.
- **Single-use challenges & origin guard**: Rejects wildcards and non-HTTPS `AllowedOrigins` at startup (unless `AllowLocalhostHTTP` is explicitly enabled for local testing). Challenges are consumed atomically via `platform/cache.EphemeralStore` (`GetAndDelete`) to prevent replay.

## 2. Clone Detection & Last-Factor Lockout Protection

- **Synced Passkey-safe clone detection**: Following WebAuthn Level 2/3, clone detection triggers only when `(stored > 0 || incoming > 0) && incoming <= stored` (returning `ErrCloneDetected`); valid `0 → 0` synced cloud Passkeys continue to sign in normally.
- **Post-rollback freeze & audit**: If the login transaction rolls back, clone detection schedules credential freezing and audit logging in an independent write transaction after the root UOW releases its resources. Monitor observer hook failures because this hook runs in process.
- **Last-factor protection**: `DeleteCredential` blocks removing a user's last remaining active authentication factor (`ErrLastFactorProtected`).

## 3. Identity Session & OIDC Server AAL3 Integration

- **Apply migration `4970006` and satisfy `SessionAuthenticationStore`**: Apply `modules/identity/database` migration `4970006_identity_session_webauthn.sql` before rollout. Your Identity Store must implement `identity.SessionAuthenticationStore`.
- **Atomic method evidence**: Both direct Passkey sign-in and password-plus-WebAuthn commit the authentication method, session, and initial refresh token atomically inside the same transaction via `SessionAuthenticationStore`.
- **MFA & AAL3 semantics**:
  - Provides `NewMFAProvider` (AMR `"webauthn"`) and a decoupled `ACRProvider` (`urn:pangolin:acr:aal3`) wired into `modules/oidcserver` via `identityadapter.WebAuthnACR`.
  - A Passkey without user verification records the method without granting MFA assurance.
  - MFA status or TOTP alone cannot grant AAL3; `ACRProvider` requires a live WebAuthn-verified session for the tenant and account plus an active credential.
  - Sessions created before migration `4970006` require fresh WebAuthn verification to obtain AAL3.
- **Revocation & logout**: Bulk revocation can skip confirmed missing sessions, while ordinary logout propagates errors.

## Next Steps

- Review accounts, sessions, and `SessionAuthenticationStore`: **[Accounts & Login (`modules/identity`)](accounts.md)**.
- Wire AAL3 step-up into your OpenID Provider: **[OIDC Server](oidcserver.md)**.
- Need enterprise directory provisioning and atomic offboarding? Continue to **[SCIM 2.0 Provisioning (`modules/scim`)](scim.md)**.
