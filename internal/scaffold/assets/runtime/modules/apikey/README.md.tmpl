# `modules/apikey`

Optional API Key authentication, authorization, and lifecycle module (100% Go stdlib).

- **Explicit Persisted Authority Modes (`4920001_apikey_authority_mode.sql`)**:
  - `AuthorityModeIndependentService` (`"independent_service"`): standalone service-to-service credentials bounded by key validity, issued permission ceiling, optional narrowing `Restrictions` (`policy.RestrictionChecker`), and optional positive `ServicePolicy` (`policy.PrincipalAuthorizer`). Existing pre-v0.8.0 records backfill explicitly to `independent_service`.
  - `AuthorityModeCreatorBound` (`"creator_bound"`): user- or principal-delegated keys whose every `Verify`, `Authorize`, `Rotate`, `CurrentKey`, and `Revalidate` check is bounded by the logical `AND` of key validity, persisted creator live liveness (`PrincipalLivenessChecker`), live scope admission (`scope.MembershipChecker`), creator's current effective permissions (`policy.PrincipalAuthorizer`), key ceiling, and optional narrowing `Restrictions`. Removing a creator's Allow grant takes effect immediately without writing per-key Deny rules; missing providers fail closed at startup (`ErrCreatorAuthorityRequired`).
- **Stable, Decorator-Invariant Policy Composition (`NewAuthorizer`)**: Explicitly separates `Base`, `ServicePolicy`, and `Restrictions` (with `CreatorAuthority` configured once on `apikey.Config`) with zero concrete `*policy.GrantAuthorizer` type assertions. Wrapping `Base` or the returned `policy.Authorizer` in transparent logging/tracing decorators never changes authorization outcomes.
- **Domain Resource Authorization (`CurrentKey`)**: Permission checks do not imply resource-level authorization. Domain modules combine `policy.Require(..., resourcePolicy)` with `svc.CurrentKey(ctx)` (non-secret `ID`, `Creator`, `AuthorityMode`, `Scope`) to enforce live ownership and narrowing allowlists without embedding domain models in the framework.
- **Trusted Worker Revalidation & Transactional Locking (`Revalidate` + `Store.GetForShare`)**: Internal non-API-key service workers revalidate credentials by non-secret `KeyID` (never persisting raw secrets) and acquire shared row locks (`LockRow: true`, `FOR SHARE` on PostgreSQL/MySQL 8.4 and writer serialization on SQLite) inside final `uow.ReadWrite` commit transactions to serialize strictly with concurrent `RevokeWithReason` updates.
- **Standard `<prefix><random>` Base62 Wire Format**: Generates keys as `<prefix><random>` (default prefix `"pgak_"`, unbiased Base62 `[0-9A-Za-z]` random body of 32 chars; `APIKey.Prefix` stores `<prefix><random[:8]>` as a non-secret display hint). Prefix length `1..32` (`^[A-Za-z0-9][A-Za-z0-9_-]*$`) and secret body length `30..128` (guaranteeing >= 128 bits of unexposed entropy after the 8-char display hint) remain backward-compatible with previously issued keys.
- **Static & `platform/settings` Multi-Tenant Configuration**: Configure defaults directly on `apikey.Config` (`DefaultPrefix`, `DefaultSecretLength`) or wire `Config.Settings` to `*settings.Service` with `apikey.SettingDefinitions(...)` and `apikey.SettingConverters()` (`apikeys.prefix`, `apikeys.secret_length`). Both definitions inherit across `Locked Config > Organization > Enterprise > Tenant > Global > Config > Default`, disallow `LayerUser` overrides, and fail closed on settings outages.
- **Zero-Downtime Rotation, Instant Revocation & Expiry Reminders**: Keeps the prior secret hash valid during the configured grace period, triggers `OnRevoked` immediately on revoke, and flags expiring unnotified keys once per window via `NotifyExpiring`.

## 分頁列表

`ListPage(ctx, authz, ListRequest)` 與 `ListByCreatorPage(ctx, authz, creator, ListRequest)` 回傳 `KeyPage`（`Items`、`Total`、`Limit`、`Offset`、`NextCursor`、`HasMore`），排序固定為 `created_at DESC, id ASC`。`Limit` 預設 `DefaultPageLimit`（50）、上限 `MaxPageLimit`（100）；`Offset` 上限 `MaxPageOffset`，與 `Cursor` 互斥；`Status` 可為 `active`、`expired`、`revoked`，`Mode` 可篩選授權模式。`NextCursor` 綁定目前 scope、creator 與篩選條件，重放到其他租戶、creator 或篩選條件回傳 `ErrInvalid`。`ListByCreatorPage` 查自己免 `apikeys.read`、查他人需要。回傳不含 secret hash。自訂 `Store` 須實作 `ListPage(ctx, target, PageQuery)` 並在資料庫分頁；三庫索引由 `4930001_apikey_list_indexes.sql` 提供。既有 `List`／`ListByCreator` 保留，新程式建議改用分頁 API（[ADR21](../../docs/adr/ADR21-v082-framework-gap-remediation.md)）。

## Attribute a creator-bound action to its owner

Set `Config.CreatorAsPrincipal` to publish the persisted creator as `Result.Principal` for `creator_bound` keys. Independent keys and the default configuration keep the service principal. Use the authenticated pipeline and `Service.NewAuthorizer` with `policy.Require`. The service checks key validity, the original scope, the permission ceiling, and the current creator authority on each protected action. Checking only a user ID loses the credential restrictions.

`identity.DelegatedKey(ctx)` returns the verified key ID and scope. The assurance `apikey:<id>` and reserved audit field `delegated_key_id` identify the credential without its secret. The actor remains unset. Delegated keys cannot issue or rotate keys, impersonate users or act as trusted revalidation workers.

Before enabling creator attribution with SQL auditing, apply both `audit.MigrationsFor` and `audit.ChainMigrationsFor` through `4900002_audit_v060.sql`. The latter adds `extra_properties`. Missing the column causes a mandatory audit write to fail and roll back the operation.

自訂 API key 驗證器必須回傳 `MethodAPIKey`。使用建立者身分時須保留 `Delegation`，即使建立者本身是 service 也一樣。官方未委派金鑰使用 `service` 主體和 `apikey:<id>` 識別碼。自訂驗證器可使用自己的服務名稱。若回傳 `apikey:<id>` assurance，必須與委派的金鑰 ID 一致。`Actor` 保留給管理員代理登入。

For cached verification, forward `KeySnapshotValidator` through store wrappers. Positive hits check the active secret generation before use. Without the validator the service reads the store directly. If both epoch deletion and replacement fail, the affected instance bypasses cached reads for its lifetime.

The shared invalidation policy lives in `modules/internal/authcache`. A peer checks the active secret generation even if the writer lost access to the cache.
