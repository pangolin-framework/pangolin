# 倉庫目錄與程式歸屬

以擁有者決定位置，再於擁有者內分層。根目錄 go.mod 定義唯一 module，公開 framework package 直接位於其下；不增加 src。只有實際交付的目錄才建立，規範 §10 的完整目標結構不等於當前檔案清單。

官方靜態文件網站集中在 [docs/site](../site/README.md)，教學歸 `content/`、UI 歸站點自身的 `src/`。這是獨立前端工具的慣例；Go 公開 package 位置維持不變。

```text
kernel/、persistence/、security/、events/   共用框架公開能力
modules/organization/                      可選 Provider 組裝薄片；contracts 為穩定管理 Port
examples/bookstore/
  cmd/api/、cmd/worker/                    範例的兩個可執行入口
  bootstrap/                              模組、Provider 與程序組裝
  domain/、application/                    業務規則與 Use Case
  infrastructure/                         Repository、SQL／sqlc、事件與 Read Model 薄片
  transport/http/                         範例專用 HTTP Handler
  internal/testkit/cmd/                    範例專用故障／對帳程序
examples/moduleapp/                        Root 裝配正式示範（獨立 module；catalog 契約 package 分離）
internal/testkit/                         共用測試 IdP／Profile fixture
internal/quality/                         非公開 Go 品質檢查實作
tests/                                   跨套件驗收、契約／fixture／coverage 資料
tools/                                   Go 品質命令與工具索引
scripts/                                 建置／驗證操作入口與 Python 支援程式
design/                                  正式實作規範、架構總覽、里程碑
docs/                                    ADR、操作指南、遷移及驗收紀錄
deploy/                                  固定工具鏈、Compose 與部署配置
artifacts/、.cache/                       執行產物／快取，Git 排除
```

## 新檔案放哪裡

| 問題 | 歸屬 |
|---|---|
| 能否不依賴 Bookstore 及任何範例，供其他應用使用？ | 共用 framework package；禁止 import examples |
| 是否知道 Book、Bookstore 路由或其 Read Model？ | examples/bookstore 的對應層 |
| 是否只用於 Bookstore 故障或結果對帳？ | examples/bookstore/internal/testkit |
| 是否是多個測試共用、不能成為產品 API 的 fixture？ | internal/testkit |
| 是否測同一套件的行為？ | 與實作並置的 `_test.go` |
| 是否跨 package／真實服務驗收，或保存規範計畫？ | tests |
| 是否建置／執行／驗證工具？ | scripts 或 tools，列入工具索引 |
| 是否是產生的 SQL wrapper？ | 留在擁有者自己的 internal/bookdb，從 SQL source 再生成 |

Bookstore 專用 main 及 Handler 已集中於範例。根目錄 cmd 將保留給尚未交付的框架 CLI，共用 transport 將保留給不認識範例模型的入口機制；目前不為它們建立空目錄或轉接層。

## 閱讀與操作入口

- [Bookstore](../../examples/bookstore/README.md)：業務分層、API／Worker 與設定。
- [測試索引](../../tests/README.md)：各層測試、fixture、規範資料與結果。
- [工具索引](../../tools/README.md)：完整 Gate、檢查命令與操作腳本。
- [搬移對照](../release-notes/0.1.0.md)：既有命令與 import 的更新方式。
- [ADR10](../adr/ADR10-source-ownership.md)：決策、相容性與驗證要求。
- [目錄整理回歸紀錄](../evidence/v0.1.0.md)：搬移後的跨平台完整 Gate 與 API 比對結果。

每個模組 README 隨程式一起維護。歷史 evidence 保留當時的來源 commit／路徑；不能因本次搬移重寫舊 report、原始 profile 或 hash。

各核心能力的跨套件真實服務整合測試依能力統一歸屬在 `tests/integration/`（`flow`、`uow`、`isolation`、`resilience`、`cli`、`drills`、`realtime`），所有 Python 閘門回歸集中於 `tests/verification/`，單一統一驗收映射為 `tests/contract/verification.json`，完整操作入口見 [開發與驗證指南](development.md) 與 [測試索引](../../tests/README.md)：

- 共用呼叫政策位於 `application`，共用 HTTP／串流邊界位於 `transport/http`；`modules/organization` 提供可選 Provider 組裝薄片與治理 API。
- 多租戶與資格投影位於 `tenancy`（含 `tenancy/postgres`、`tenancy/database`），權限與稽核位於 `security/policy` 與 `platform/audit`，可靠事件位於 `events/{local,outbox,inbox,postgres,nats}`，遷移與冪等位於 `persistence/{migration,idempotency}`。
- 背景工作契約與 Worker 在 `platform/jobs`（`platform/jobs/postgres`），可觀測性在 `observability`；快取／設定／功能開關在 `platform/{cache,settings,features}`；CLI main 在 `cmd/pangolin`、非公開命令與 embed 模板在 `internal/scaffold`（純文字 assets 由 `scripts/template_bundle.py` 固定同版 Runtime，禁止 framework import examples）。

後續資料存取修正以 persistence/database 定義中立 Resource／Executor／Dialect；各引擎 Adapter 在 persistence/{postgres,mysql,sqlite}，跨引擎契約在 tests/database。業務 Application 使用自己的 Repository Port，Repository 使用中立 Executor；連線池與 Driver 型別只在組裝／Adapter。引擎專用 schema／migration 仍由實際擁有者維護，不因新增中立 Port 就宣稱全數跨引擎可用。

Root 裝配／建構子 DI 增補落在 kernel/module（root_types.go、root_loader.go、services.go）、kernel/runtime/root.go 與 kernel/app，新增 tests/rootmodules 與 examples/moduleapp；完整入口與現況見 [Root DI 指南](root-module-di.md)。

顯式不可變 Ambient Scope 原語位於 `kernel/ambient`（零框架內部依賴，僅依賴標準庫 `context`），供 `persistence/{uow,database,postgres}`、`security/{identity,scope}`、`tenancy`、`events/{local,outbox}`、`observability` 與 `modules/organization` 統一以 package-private `ambient.Var[T]` 管理環境狀態，並支撐 `persistence/uow` 的 Copy-on-Write 平行 `RequiresNew` 與 `uow.Detach`。

v0.3.0 新增身分認證、金鑰管理、權限／設定管理與 HTTP 治理套件：
- `security/keyring` 與 `security/keyring/database`（`4200001_keyring.sql`）：純標準庫持久化金鑰庫與 AES-256-GCM 信封加密，支援三資料庫冪等自動初始化。
- `security/authn`（`KeyRingJWT`）與 `security/identity`（`Impersonator` / `Actor`）：自簽 `HS256`/`EdDSA`/`ES256`/`RS256` JWT 與受稽核的管理員代入。
- `security/policy`（`Registry` / `GrantStore` / `Manager`）、`security/policy/database`（`4300001_permissions.sql`）與 `security/policy/http`：ABP 式權限定義、自訂角色、多 Provider Grant 與管理端 API；`tools/archguard` 支援 `DefinedPermissions` 靜態掃描。
- `platform/settings`（加密設定、`WithLockedConfiguration`、`Inspect` 解析鏈、清單刪除前保護與跨節點重載）、`platform/settings/database`（`4300002_settings.sql`）與 `platform/settings/http`。
- `tenancy`（`SingleTenant` Preset）與 `transport/http`（`ClientResolver`、`SecurityHeaders`、`SPAHandler`、`VersionedRouter` 與 `WithSingleTenant`）。
- `modules/identity`（`database` `4400001_identity.sql` + `http`）、獨立子模組 `modules/identity/oidc`（`4400002_identity_oidc.sql`）、`modules/apikey`（`database` `4500001_apikey.sql`）與舊版 `modules/deviceauth`（`database` `4600001_deviceauth.sql`，已於 `v0.6.0` 宣告作廢）。

v0.6.0 新增公鑰帶外認證模組與稽核四層正交擴充：
- `modules/pubkeyauth` 與 `modules/pubkeyauth/database`（`4900001_pubkeyauth.sql`）：實作 **Public-Key Challenge-Response Authentication with Out-of-Band Enrollment**（遵循 RFC 10027 Section 6.1.16 反向確認碼、手動公鑰匯入、可設定 3 標頭 NUL 分隔 Audience 綁定單次 Challenge 驗證與雙重證明輪換），搭配 `security/identity.PublicKeyKind`，取代已作廢的 `modules/deviceauth`。
- `platform/audit`（附加遷移 `4900002_audit_v060.sql` 於 `ChainMigrationsFor`）與 `platform/audit/http`：新增 `domain.ExtraProperties` 整合、敏感鍵防護與 Redactor、`WithEnricher`、`WithWriteHook`、跨三庫 B-Tree 索引表 `record_attributes`、多動作與 Keyset 遊標查詢／匯出、`WithCSVExtraColumns`、可插拔雜湊鏈（`WithEntryHasher` / `WithGenesisHash` / `WithLegacyVerifyHashers`）與 HTTP 端點客製化選項。

v0.7.0 補齊全模組 UOW 交易對齊、認證／權限／API Key 企業能力與離線稽核驗證：
- 六組 DB Store（`modules/identity/database`、`modules/identity/oidc`、`modules/pubkeyauth/database`、`modules/apikey/database`、`security/keyring/database`、`platform/settings/database`）全面自動感知 `persistence/database.Current(ctx)`，支援單一 UOW 跨模組原子提交／回滾與 SQLite `MaxOpen(1)` 安全共存。
- 新增 4 支跨三資料庫附加遷移（嚴格維持 `< 5000000` 框架遷移區間）：`4910001_identity_optional_email.sql`、`4910002_oidc_enterprise.sql`、`4910003_pubkeyauth_revoke_meta.sql` 與 `4910004_apikey_revoke_reason.sql`；`security/policy`（角色反查／批次計數／級聯刪除）與 `platform/audit`（`PreviewArchiveBefore`／`VerifyArchiveChain`）零新遷移。

v0.7.1（取代並 `retract v0.7.0`）新增全倉可 DI 注入統一時鐘、反繞過靜態護欄與兩段式發版硬鎖（零新增遷移，詳見 [ADR15](../adr/ADR15-injectable-clock-and-enforcement.md)）：
- `kernel/clock`（零內部依賴）：雙層 `Clock`／`TimerClock` 介面、`System()`、`*Fake`（含 2099 哨兵年 `NewSentinelFake()`）與 `clock.Func`，搭配 `kernel/di`、`kernel/module.Composition.ProvideBuiltIn`、`kernel/runtime`（`Options.Clock`）與 `kernel/app`（`WithClock`、`OnReady`）自動以 Host 內建 Singleton 注入所有模組。
- 全框架所有既有與新增時鐘注入點統一採用 `clock.Clock`／`clock.TimerClock`，且 `events/postgres`（14 處）與 `platform/jobs/postgres`（9 處）DML `now()` 全面改由注入時鐘參數化。
- `tools/archguard` 新增 5 條反繞過規則（`EnforceClockDiscipline`／`EnforceTestClockDiscipline`）與嵌套 Go 子模組動態掃描，並由 `pangolin new` 預設啟用。

v0.8.0 完成跨模組安全、交易原子性、併發圍欄與防回歸治理全面加固（詳見 [ADR16](../adr/ADR16-apikey-creator-bound-and-policy-composition.md)–[ADR20](../adr/ADR20-review-8aa3c5b-fences.md)，附加遷移 `4920001`–`4920009`）：
- Creator-bound API Key 與穩定 Policy 組合（`4920001_apikey_authority_mode.sql`）：`modules/apikey` 雙授權模式、`NewAuthorizer`、`Store.GetForShare`、`security/scope.MembershipChecker`、`security/policy` 統一四層父權限拒絕與 `platform/jobs.Job.CredentialID`。
- OIDC 世代／Revision／Incarnation／LinkID 實例圍欄與多來源角色所有權（`4920004`、`4920005`、`4920006`、`4920008`、`4920009`）：`CompareAndSwapProvider`、`Config.LinkTx`、`VerifyLink`、`policy.RoleAssignment.Origin` 與歷史對帳指南（[oidc-origin-reconciliation.md](oidc-origin-reconciliation.md)）。
- Blob 硬配額帳本／硬上傳租約／晚到寫入圍欄墓碑與 ObjectVersioning 交易墓碑修剪（`4920002`、`4920003`）：`AbandonUpload`、`FinalizeOrphan`、`Replace`、`OverwriteFromStaged` 與 `objectversioning/blob.PruneCleanup` 共享引用保護。
- PostgreSQL `FORCE RLS` 完整覆蓋與啟動檢查（`4920007_jobs_worker_enqueue.sql`）：`security/policy/database.Store` 全方法經 `withExec` 帶入可信 binding RLS、`postgres.ValidateAppRole`，以及統一驗證管線與不變量／歷史升級／定向變異防回歸治理體系（`tests/quality/invariants.json`、`scripts/regression_governance.py`、`scripts/usecase_evidence.py`、`scripts/history_regressions.py`、`scripts/regression_mutations.py`）。

v0.9.0 新增選配 HTTP Middleware 組裝、Root Options 與非阻斷靜態順序分析（詳見 [ADR24](../adr/ADR24-middleware-and-options.md) 與 [使用指南](middleware-and-options.md)）：
- `kernel/options` 與 `kernel/runtime/root.go`：純選配 Root 強型別啟動設定（`Add[T]`、`Options[T].Value()`、`NewStatic[T]`）。
- `transport/http`（`application.go`、`bind.go`）：`Application`（`Build`／`BuildAround`）與 `BindService`／`BindHandler` Operation DI 綁定。
- `tools/archguard/middleware_order.go` 與 `cmd/pangolin`（`middleware-check`）：與阻斷式 `Violation` 分流的官方中介靜態順序警告。
- `tests/integration/middleware`：SQLite UOW、32 併發與官方中介順序語意整合測試。

v0.9.0 新增選配 MVC、Pages、靜態檔、隔離模板與模組 Web 資源（詳見 [ADR25](../adr/ADR25-mvc-pages-web-resources.md) 與 [使用指南](mvc-pages-web-resources.md)）：
- `kernel/runtime/root.go` 與 `kernel/app/app.go`：選配單次走訪 `RootVisitor`、`VisitingRootHost`、`StartRootWithVisitor` 與 `WithRootVisitor`。
- `transport/http/webassets`：僅依賴 `kernel/vfs` 與標準庫的雙分離 Overlay 收集器與獨立 `os.OpenRoot` 開發根（`OpenDevRoots`、`DevRootsConfig`）。
- `transport/http/staticfiles`（純標準庫）：獨立靜態檔 middleware、`Settings` 與 Go 1.27 `416` `no-store` 標頭保護。
- `transport/http/views`（純標準庫）：按入口邏輯路徑隔離的 `html/template` 引擎、`Settings` 與型別化 `Renderer[T]`。
- `transport/http/html_endpoints.go`、`transport/http/mvc`、`transport/http/pages`：共用流程的 HTML／Scoped HTML Endpoint，以及可掛入 `Application` 群組或獨立 `Build()` 的 MVC／Pages 路由器。
- `tests/integration/webresources`：真實 SQLite、`idempotency.Store`、`kernel/options`、`Application`、五種獨立選配矩陣與生成腳手架相容性整合測試。

v0.9.0 新增選配 AI Agent、工具治理、Workspace 與多組織單一安裝 MCP 模組（詳見 [ADR26](../adr/ADR26-ai-agent-tools-and-mcp.md) 與 [使用指南](ai-agent-tools-and-mcp.md)）：
- `internal/jsonschema`：零第三方相依的嚴格 JSON Schema 編譯與解碼核心（已納入 `scripts/template_bundle.py`）。
- `modules/ai` 與嵌套子模組 `modules/ai/openai`：Provider 中立訊息 IR、能力介面、`ai.Decide[T]` 與 OpenAI Responses API 轉接（SDK 型別零外洩）。
- `modules/aitools`、`modules/aitools/schema`、`modules/aitools/toolhttp` 與 `modules/aitools/database`（`4950001_aitools_approvals.sql`）：Operation-First 工具目錄、雙執行模式、HTTP 單向投影（不改 `transport/http/endpoints.go`）與三方言持久化審批。
- `modules/mcp`（嵌套子模組）與 `modules/oidcserver/mcp.go`：單一安裝多組織 MCP、`grant_id`／`CheckMCPGrant`、`TokenBridge`、`GrantRevalidator`、SSRF 防護與隔離 Stdio 客戶端。
- `modules/aiagent`、`modules/aiagent/database`（`4950002_aiagent.sql`）與 `modules/aiagent/http`：零持有 UOW Agent 迴圈、審批暫停／續跑、撤權安全快照與 SSE HTTP 端點。
- `modules/aiworkspace` 與 `modules/aiworkspace/database`（`4950003_aiworkspace.sql`）：不可變 SemVer 模板、引用式 MCP 連線與硬上限優先的批次策略解析器。
- `tools/archguard` 與 `tests/usecases/modules/ai`：`AI_MODULE_ISOLATION` 隔離規則與 `TestUC_AI_01`–`06` 端到端用例。

v0.11.0（附加遷移 `4959999` 與 `4960001`–`4960018`）新增企業合規、業務協作、可自訂 Scope 階層、統一分散式快取與維運控制面能力：
- `persistence/scopecatalog`（PG `4960001`）、`modules/aiworkspace`（PG `4960002`）與 `security/scope/hierarchy`（三庫 `4960003`）：開放式 `resource_scopes` 目錄、宣告式多父／平行 DAG Scope 階層、`modules/organization` 並存支援與 CLI `--preset scope`。
- `security/pii` 與 `platform/audit/diff.go`：AES-256-GCM 欄位加密（綁定 `(tenant, table, column)` AAD）、HMAC-SHA256 盲索引、受稽核解遮罩與顯式 `DiffBuilder`。
- `domain/lockable.go`、`modules/objectmetadata`（`4960004`）、`modules/objectlocking`（`4960005`）、`modules/objectversioning/objectlocking` 與 `modules/sharelink` v2（`4960006`、`modules/sharelink/organization`、`transport/http/propagation`）。
- `platform/mail`（純標準庫 SMTP/TLS/CRLF 防護與模板）與 `modules/notification`（`4960007`、`modules/notification/realtime`）。
- `modules/filemanagement`（`4960008`、`4960015`、`4959999` PG/MySQL、`4960017` SQLite；`objectversioning/`、`sharelink/`）、`platform/tabular`（零依賴串流 CSV）與獨立子模組 `platform/tabular/excel`（隔離 `excelize/v2`）。
- `modules/workflow` 動態 JSON 流程圖（`4960009`）與 `modules/approval`（`4960010`、`4960014`、`4960018`；`notification/`、`objectlocking/`、`objectversioning/`）。
- `modules/tenantmanagement`（`4960011`）與 `modules/tenantmanagement/http`、`events/database/admin.go` 與 `events/http`（零 `modules/*` 依賴）、以及 `platform/jobs/database/admin.go`（`4960012`、`4960013`、`4960016`）與 `platform/jobs/http`。
- `kernel/cache`（零新增根依賴、零新遷移，詳見 [ADR27](../adr/ADR27-distributed-cache-injection-and-hotpath.md)）：統一 `Store`／`SetNXStore`（`LoadEpoch`）／`Typed[T]`／O(log N) min-heap 淘汰／請求級 Memo（HTTP／jobs／inbox 入口安裝、`uow.Detach` 與 `Impersonate` 清除）、Host 內建 DI 與 `cache.require_distributed` 防呆、`foundation` 建構子注入、`persistence/uow` 交易感知輔助（`InWriteTransaction` 涵蓋 RW root 內 RO child／`AfterCommit`／`CacheReadThrough`／`CacheReadStamped`／`CacheInvalidateAfterCommit`）、`platform/cache.NewScoped`（SHA-256 `AuthorityRevision` 與 `pver` O(1) 失效）、`platform/cache/redis`（`NewKernelCache`／`Module` 保留宿主 `CacheOptionsKey`），以及 `keyring`、`identity`、`apikey`、`tenancy`、`organization`、`scope/hierarchy`、`policy`（`ListGrantsForPermission`）、`settings`、`features`、`i18n`、`tenantmanagement`、`tenantdb` 熱路徑快取接線。

v0.12.0（附加遷移 `4970001`–`4970006`，零新增根依賴、零 CGO）新增引擎中立決策層、純標準庫靜態型別 CEL／DMN 規則引擎、狀態化條件引擎、WebAuthn / Passkeys 與 SCIM 2.0 企業目錄同步：
- `modules/decisions` 與 `modules/decisions/database`（`4970001_decisions.sql`）：具名決策宣告、三態 `Result[T]`（9 種 `UndeterminedCode`）、`MinConfidence` 攔截、巢狀 `ambient` 呼叫鏈、敏感欄位遞迴遮罩／二進位 `{sha256, length}` 摘要，以及透過 `uow.OnRootDisposed` 避免 SQLite 單寫死鎖的獨立短 UOW 紀錄寫入。
- `modules/decisions/cel` 與 `modules/decisions/cel/database`（`4970002_decisions_cel.sql`）：純標準庫靜態型別 CEL 子集、RE2 線性時間 `matches`、DMN 決策表（重疊／缺口分析）、平行決策圖（三道防循環）、不可變版本與強制測試關卡、`CompilePredicateSQL` / `CompileTablePredicateSQL` 三庫等價轉譯，搭配獨立橋接 `modules/workflow/cel` 與 `modules/decisions/ai`。
- `modules/decisions/stateful` 與 `modules/decisions/stateful/database`（`4970003_decisions_stateful.sql`）：八類跨時間狀態化規則、固定三態機、`Undetermined` 狀態保護、`EventTime` 水位線防亂序、兩段分區鎖實表 `COUNT(*)` 重算一致性（支援 `events/local.Bus`）與純記憶體 `Simulate`。
- `modules/identity/webauthn` 與 `modules/identity/webauthn/database`（`4970004_identity_webauthn.sql`）：100% 純標準庫嚴格 RFC 8949 CBOR、COSE `ES256`/`EdDSA`/`RS256`（>=2048-bit）驗簽、`EphemeralStore` 單次挑戰、相容同步型 Passkey（`signCount == 0`）的複製偵測、最後因子防誤鎖、`identity.MFAProvider` 與解耦 `ACRProvider`（搭配 `modules/identity/database` `4970006_identity_session_webauthn.sql` 以 `session_authentications` 保存工作階段的驗證方法，另以 `ValidateAuthSnapshot` 核對快取）。
- `modules/scim`、`modules/scim/database`（`4970005_scim.sql`）與 `modules/scim/http`：純標準庫 RFC 7643/7644 入站佈建、白名單 Filter 轉譯、相容 Entra ID/Okta `PATCH` 語法、`policy.GrantStore.SyncOriginRoles`（`scim:<provider>`），以及單一可寫 UOW 內即時全鏈路撤權。
- `tools/archguard` 新增 `V012_MODULE_ISOLATION` 隔離規則，`tests/portability` 新增 `4970001`–`4970006` 可攜性與 PostgreSQL `ExtractPostgresRLS` 驗證。

v0.12.0 雙層寄信與郵件樣板模組（附加遷移 `4990001`–`4990002`，根 `go.mod` 零新增依賴，詳見 [ADR30](../adr/ADR30-mail-and-mailtemplate.md)）：
- `platform/mail`（中立 `Message`、`Attachment`、`InlineAttachment`、`Priority`、`TransportOptions`、`TransportFactory`、`NullMailer`；舊版 `SMTPMailer`／`Renderer` 標記 `Deprecated`）。
- `platform/mail/gomail`（獨立可發布子模組，嚴格隔離 `github.com/wneessen/go-mail`，零第三方型別外洩）。
- `platform/mailtemplate`（原生 `Subject`／自動跳脫 `HTML`／`Text` 與 `standard.layout`、`kernel/vfs`＋`platform/i18n`、禁止 `define`/`block`/`template` 與有界渲染）。
- `modules/mail`（`database` `4990001_mail.sql`、`http` `/mail/*`、12 項 `mail.*` 加密與政策設定、`platform/jobs` 交易式佇列且 SMTP I/O 在交易外執行）與 `modules/mailtemplate`（`database` `4990002_mailtemplate.sql`、`http` `/mail-templates/*`、`kernel/cache` 版本戳失效、CAS 覆寫與試渲染把關）。
- `tools/archguard` 新增 `MAIL_MODULE_ISOLATION` 隔離規則。
