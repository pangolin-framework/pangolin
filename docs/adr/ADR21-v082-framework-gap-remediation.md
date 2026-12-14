# ADR21：v0.8.2 框架缺口修補——Migration 補跑與完整集合相容性、Runner 交易內授權、跨三庫列鎖與交易級 Advisory Lock、API Key 分頁、OIDC subject 精確識別

狀態：Accepted（2026-12-14，適用 `v0.8.2`；實際驗證狀態由同來源 CI 證據決定）
背景：下游產品 PreviewHub 導入 `v0.8.1` 時回報 6 項缺口，並各自以產品 ADR 繞過（含一項違反框架建議的 migration 補跑流程）。本紀錄固定框架端的修補契約與第 6 項的範圍決策。

## 1. Migration 補跑與完整版本集合相容性（`persistence/migration`）

- **問題**：框架與產品共用 `pangolin.goose_db_version`。框架新版帶入比已套用產品 migration 更小的版本號時，Goose 預設拒絕補跑，已上線資料庫無法升級；`CheckCompatibility` 只比對 `MAX(version_id)`，缺漏版本低於最高版本時會誤判相容。
- **決策**：
  - `New`／`NewPostgres` 新增尾端可選 `opts ...Option`（原呼叫端原始碼相容）。`PostgresRunner` 改為委派同一 `SQLRunner` 實作，兩者行為與選項完全一致。
  - `WithAllowOutOfOrder(bool)` **預設 `true`**：先補跑缺漏版本、再套用新版本（Goose `WithAllowMissing`）。checksum 表以 `version_id` 為鍵，非遞增寫入不影響竄改偵測。`false` 恢復嚴格遞增。
  - `WithTableNames(version, checksum)` 讓產品使用獨立版本空間；表名以白名單驗證（每段 `[A-Za-z_][A-Za-z0-9_]*`、≤ 63 bytes；MySQL／SQLite 不接受 schema 前綴；兩表不得同名），PostgreSQL `to_regclass` 改為參數化。`WithLockKey` 可覆寫部署鎖鍵。
  - `CheckModulesCompatibility(ctx, modules)` 與 `WithRequiredModules(modules)`：唯讀驗證每個必要 migration 都已套用且 checksum 未變，不建表、不加鎖。
- **相容性**：預設由嚴格改為補跑，屬行為變更；需要舊行為者顯式傳入 `WithAllowOutOfOrder(false)`。

## 2. `application.Runner` 授權時機（`AuthzTiming`）

- **問題**：`RunCommand`／`RunQuery` 在開 UOW 前呼叫 `Authorizer`，且未設 `ResourcePolicy` 時 UOW 內不重驗；經 `database.Current(ctx)` 讀取或鎖定最新狀態的 Authorizer 無法使用。
- **決策**：新增 `AuthzTiming`（`InUOW`、`BeforeUOW`、`BeforeAndInUOW`），可由 `NewRunner(..., WithAuthzTiming(t))`、`Runner.AuthzTiming` 或 `CommandSpec`／`QuerySpec.AuthzTiming` 指定；**預設 `AuthzTimingInUOW`**。設定錯誤（缺 Authorizer、ResourcePolicy 無 Permission、冪等或 UOW 選項不合法、未知時機）在任何時機下皆於開 UOW 前拒絕；UOW 內授權一律早於冪等重播，已撤權主體不能重播舊結果。`AuthorizedCommand`／`AuthorizedQuery`（A13）契約不變。
- **相容性**：預設由 UOW 前改為 UOW 內，屬行為變更；Authorizer 會收到交易 context。需要 UOW 前提早拒絕者使用 `AuthzTimingBeforeUOW` 或 `AuthzTimingBeforeAndInUOW`。

## 3. 跨三庫列鎖與交易級 Advisory Lock（`persistence/database`、`persistence/postgres`、`persistence/bob`）

- **問題**：中立 Port 沒有列鎖 API，超過十個 Store 各自手拼 `FOR UPDATE`／`FOR SHARE`；`platform/lock/postgres` 只有 session 級獨立連線鎖。
- **決策**：
  - `database.RowLock`（Update、Share 與 NoWait／SkipLocked 變體）、`Dialect.RowLockClause`、`QuerySpec.Lock`、`EntitySelect[T].ForUpdate／ForShare／...`，以及 `QuerySpec`／`EntitySelect` 的 `Query`／`QueryRow` 執行 helper（有鎖時走 `QueryWrite`／`QueryRowWrite`，強制 ReadWrite UOW）。`BuildCount` 拒絕帶鎖。
  - 引擎語意誠實回報：PostgreSQL／MySQL 8+ 產生子句；SQLite 的 Update／Share 不產生子句、依 ReadWrite 交易單寫序列化（與 ADR16 `GetForShare` 一致），NoWait／SkipLocked 回 `ErrCapabilityRequired`，絕不靜默降級為等待。
  - `Capabilities`／`Requirements` 新增 `RowLockWaitOptions`（PG／MySQL）與 `TransactionAdvisoryLock`（僅 PG）。
  - `postgres.AdvisoryXactLock`／`TryAdvisoryXactLock`／`AdvisoryXactKey`：在現行 ReadWrite UOW 內執行 `pg_advisory_xact_lock`，隨 COMMIT／ROLLBACK 釋放；鍵雜湊與 `platform/lock/postgres.AdvisoryKey` 相同。MySQL `GET_LOCK` 為 session 級，不提供交易級等價物。
  - `persistence/bob.RowLockGuardMod`：帶鎖的 bob 查詢強制 ReadWrite UOW 並標記寫入意圖。

## 4. API Key 分頁（`modules/apikey`、migration `4930001_apikey_list_indexes.sql`）

- **問題**：`List`／`ListByCreator` 一次回傳全部，違反實作規範 §8.1 的分頁上限原則。
- **決策**：
  - `Service.ListPage`／`ListByCreatorPage` 回傳 `KeyPage`（`Items`、`Total`、`Limit`、`Offset`、`NextCursor`、`HasMore`），排序固定為 `created_at DESC, id ASC`；同時支援有界 Offset（≤ `MaxPageOffset`）與 keyset Cursor，兩者互斥；`Limit` 預設 50、上限 100；可依 `Status`（active／expired／revoked）與 `Mode` 篩選。
  - Cursor 內含 scope、creator 與篩選條件的摘要，跨租戶、跨 creator 或換篩選條件重放一律 `ErrInvalid`；回傳前清除 secret hash。
  - `apikey.Store` 新增單一方法 `ListPage(ctx, target, PageQuery)`（creator 為 `PageQuery.Creator`），強制在資料庫分頁；keyset 條件展開為 `created_at < ? OR (created_at = ? AND id > ?)` 以三庫同形執行。
  - 三庫新增式索引 `idx_api_keys_scope_created`、`idx_api_keys_creator_created`。
- **相容性**：自訂 `apikey.Store` 實作須補 `ListPage`（比照 ADR16 新增 `GetForShare`）；既有 `List`／`ListByCreator` 保留。

## 5. OIDC subject 精確識別（`modules/identity/oidc`）

- **問題**：`UnbindAccountLink`、`UnbindAccountLinkForGeneration` 與 `DBStore` 的 link 正規化靜默 `TrimSpace` subject，但登入查表與 `LinkRoleOrigin` 使用原值，造成儲存鍵、查表鍵與角色來源雜湊三處分裂，且違反 OIDC 不得改寫 `sub` 的原則。
- **決策**：移除所有 subject 裁剪，新增 `ValidateSubject`／`MaxSubjectLength`（255 bytes）。拒絕空值、超長、前後空白、控制字元（含 NUL、tab、CR、LF、C1）與無效 UTF-8；接受中間空白與可列印 UTF-8，相容少數企業 IdP。驗證點：`HandleCallback` 的 ID Token subject、自 `StateStore` 取回的 LinkTicket、兩個 Unbind API、`DBStore.GetLink／CreateLink／VerifyLink／UpdateLinkSyncedRoles／DeleteLink`。
- **相容性**：先前依賴自動裁剪的呼叫端改為收到 `ErrInvalid`，須傳入精確 subject。既有資料若曾以裁剪後值寫入，其值本身仍合法，不需遷移。

## 6. OAuth 2.1 Authorization Server（MCP）範圍決策

不納入 `v0.8.2`。完整 AS 涵蓋授權碼＋PKCE、RFC 8414／9728 metadata、RFC 7591 動態註冊、RFC 8707 resource indicator、token 輪替與撤銷、同意流程與獨立威脅模型，屬高風險獨立安全子系統，與 1–5 項無耦合。若日後納入，應另立 ADR 並以獨立 Go sub-module（如 `modules/oauthserver`，比照 `modules/identity/oidc`）分里程碑交付；在此之前由產品或外部 IdP 負責。

## 驗證入口

- `persistence/migration`：`TestOutOfOrderUpgradeAndRequiredSetCompatibility`、`TestCheckModulesCompatibilityIsReadOnlyOnEmptyDatabase`、`TestSeparateVersionTablesCoexist`、`TestRunnerOptionValidation`。
- `application`：`TestRunnerDefaultAuthorizesInsideUOW`、`TestRunnerAuthzTimingMatrix`、`TestRunnerRevokedPrincipalCannotReplayIdempotentResult`、`TestRunnerAuthzTimingValidation`。
- `persistence/database`：`TestRowLockClauseMatrix`、`TestLockedSelectSQLAcrossEngines`、`TestLockedQueryRequiresReadWriteUOW`、`TestAdmitRowLockAndAdvisoryCapabilities`，`FuzzQuerySpecBuildAndIdentifiers` 納入 `RowLock`；`persistence/postgres`：`TestAdvisoryXactLockFailsClosedOutsideReadWriteUOW`；`persistence/bob`：`TestRowLockGuardModRequiresReadWriteUOW`。
- 真實三庫（`-tags=integration`）：`tests/database` 的 `TestDatabasePostgresRowLockContract`、`TestDatabaseMySQLRowLockContract`、`TestDatabasePostgresAdvisoryXactLockContract`。
- `modules/apikey`：`TestAPIKeyListPage*`、`TestAPIKeyListByCreatorPageAuthorization`、`FuzzDecodeListCursor`；`modules/apikey/database`：`TestStoreListPageFiltersKeysetAndErrors`。
- `modules/identity/oidc`：`TestValidateSubjectRules`、`FuzzValidateSubject`、`TestOIDCSubjectIsExactAndNeverTrimmed`（SQLite／PostgreSQL／MySQL）。
