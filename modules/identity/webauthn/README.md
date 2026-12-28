# `modules/identity/webauthn`

100% pure-stdlib WebAuthn / Passkeys module providing:

- Strict RFC 8949 CBOR decoder (`cbor.go`, rejecting indefinite lengths, depth > 16, > 256 items, invalid UTF-8, and duplicate map keys).
- COSE public key verification (`cose.go`) for `ES256` (-7, P-256), `EdDSA` (-8, Ed25519), and `RS256` (-257, RSA >= 2048-bit).
- `AuthenticatorData` and `AttestationObject` parsing (`authdata.go`).
- Single-use challenge storage on `platform/cache.EphemeralStore`, origin/RPID fail-closed validation, clone detection compatible with synced Passkeys (`signCount == 0`), last-factor lockout protection, `identity.MFAProvider` integration, and decoupled `ACRProvider` (`urn:pangolin:acr:aal3`).

Configure `Identity` and apply identity migration 4970006. `ACRProvider` requires a live WebAuthn-verified session for this tenant and account plus an active credential. Older sessions need fresh WebAuthn authentication for AAL3. Clone detection schedules freezing and audit in an independent write after the root UOW releases its resources. Monitor observer failures because this hook runs in process.

The Identity store must implement `identity.SessionAuthenticationStore`. A passkey without user verification records the method but does not grant MFA assurance. A password plus a verified WebAuthn challenge records both MFA status and the WebAuthn method.
