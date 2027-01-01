# `modules/identity`

Optional account, login, stateful browser session, opaque refresh token rotation (with replay family revocation), signup approval queue, RFC 6238 TOTP, impersonation, and security event logging module.

- **Password hashing**: Argon2id (`golang.org/x/crypto/argon2`) encoded in PHC format.
- **Self-issued Access JWT**: Pure stdlib `security/authn.KeyRingJWT` supporting `HS256`, `EdDSA`, `ES256`, and `RS256` with per-request status/revision verification for instant suspension.
- **Persistence**: Driver-neutral `modules/identity/database` across PostgreSQL, MySQL, and SQLite (`4400001_identity.sql`).
- **External OIDC Login**: Isolated in the independent Go sub-module `modules/identity/oidc`.

## Atomic login issuance

Password and external logins sign the access token before storing the session and initial refresh token. Custom `identity.Store` implementations must implement `CreateSessionWithRefreshToken` atomically. Decorators that intercept credential creation must wrap this method. Use `Session.ValidateInitialRefreshToken` to check tenant, account, revision, session and initial state. Two independent calls to `CreateSession` and `CreateRefreshToken` cannot provide this guarantee.

The SQL store joins an active writable UOW or opens one short transaction when called outside a UOW. Return credentials to the client only after the outer UOW commits. The atomic pair excludes MFA consumption and security event delivery. No schema migration is required.

## Username comparison

`Config.CaseSensitiveUsername` defaults to false. Configure the store and service from the same startup value. Use `NewMemoryStoreWithUsernameCase(true)` for an empty exact-case store or [open a migrated database](database/README.md). Existing constructors expect false. Prefer keyed Config literals. Custom stores and decorators must implement or forward `UsernameCaseProvider` to opt in. A mismatch returns `ErrUsernamePolicyMismatch` during construction.

Names are trimmed and stored with their spelling intact. Plain names use Go lowercase keys by default, or preserve case in exact mode. Email identifiers always use lowercase keys. No normalization of Unicode composition is performed. Per-tenant and global uniqueness are independent choices. Sessions, MFA, permissions and external identities continue to use account IDs. A failed lookup is indistinguishable from a bad password.

Memory mode is immutable. To switch, rebuild from the authoritative data while offline and resolve conflicts before serving requests. The application owns database and keyring cleanup. Run `go test -count=1 ./modules/identity/...` and the separate OIDC module tests.

Forward `AuthSnapshotValidator` through store wrappers to enable authentication caching. `NewService` emits a warning if caching is configured with a store that does not implement `AuthSnapshotValidator`, and reads go directly to the store. Positive cache hits still perform one lightweight live check (`ValidateAuthSnapshot`, `SELECT 1`) to guarantee immediate cross-instance revocation even when another writer lost cache access. If deleting and replacing cache epochs both fail, the guard queues missed keys (capped at 4096) and bypasses the cache until `BypassOrRecover` flushes them once the cache backend recovers; exceeding the cap bypasses the cache permanently for that instance. `WebAuthnSessionVerified` reads the persisted session without extending idle time.

If a cached account is inactive, the service reads its current state from the store before denying access. Reactivation never restores a revoked session.

`ActivateAccountSystem` strictly transitions `StateSuspended` to `StateActive` (idempotent on `StateActive`) and rejects `StatePending` or `StateRejected` accounts with `ErrInvalid` so approval workflows cannot be bypassed. All `OnSessionRevoked` notifications defer via `uow.AfterCommit` so rolled-back transactions never disconnect active sessions.

Stores issuing WebAuthn sessions implement `SessionAuthenticationStore` for atomic method recording. Both direct passkeys and password plus WebAuthn record the method. MFA status alone never establishes WebAuthn assurance.

## 分頁列表

`ListAccountsPage(ctx, authz, state, paging.PageRequest)` 提供依 `created_at ASC, id ASC` 排序的有界 Offset／Keyset Cursor 帳號分頁；cursor 綁定 tenant 與 state 篩選條件。實作選配 `AccountPageStore` 介面的 Store（如 `modules/identity/database` 與 `MemoryStore`）直接於資料庫分頁，既有自訂 Store 自動 fallback 至 `ListAccounts` + `paging.SlicePage`。HTTP `/me/sessions` 亦支援統一分頁查詢參數解析。
