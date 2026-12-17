# `modules/identity`

Optional account, login, stateful browser session, opaque refresh token rotation (with replay family revocation), signup approval queue, RFC 6238 TOTP, impersonation, and security event logging module.

- **Password hashing**: Argon2id (`golang.org/x/crypto/argon2`) encoded in PHC format.
- **Self-issued Access JWT**: Pure stdlib `security/authn.KeyRingJWT` supporting `HS256`, `EdDSA`, `ES256`, and `RS256` with per-request status/revision verification for instant suspension.
- **Persistence**: Driver-neutral `modules/identity/database` across PostgreSQL, MySQL, and SQLite (`4400001_identity.sql`).
- **External OIDC Login**: Isolated in the independent Go sub-module `modules/identity/oidc`.

## Username comparison

`Config.CaseSensitiveUsername` defaults to false. Configure the store and service from the same startup value. Use `NewMemoryStoreWithUsernameCase(true)` for an empty exact-case store or [open a migrated database](database/README.md). Existing constructors expect false. Prefer keyed Config literals. Custom stores and decorators must implement or forward `UsernameCaseProvider` to opt in. A mismatch returns `ErrUsernamePolicyMismatch` during construction.

Names are trimmed and stored with their spelling intact. Plain names use Go lowercase keys by default, or preserve case in exact mode. Email identifiers always use lowercase keys. No normalization of Unicode composition is performed. Per-tenant and global uniqueness are independent choices. Sessions, MFA, permissions and external identities continue to use account IDs. A failed lookup is indistinguishable from a bad password.

Memory mode is immutable. To switch, rebuild from the authoritative data while offline and resolve conflicts before serving requests. The application owns database and keyring cleanup. Run `go test -count=1 ./modules/identity/...` and the separate OIDC module tests.
