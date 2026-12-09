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

M2 共用呼叫政策位於 application，共用 HTTP／串流邊界位於 transport/http；organization 模組根目錄現在提供可選 Provider 組裝薄片。跨套件驗收新增 tests/m2，完整操作入口見 [M2 開發指南](m2-development.md)。

M3 新增 tenancy 與 PostgreSQL 資格投影、security/policy、platform/audit、完整 events/{local,outbox,inbox,postgres}、persistence/{migration,idempotency}，組織治理與 HTTP 保持單一 modules/organization 擁有者。各 package README 與 [M3 指南](m3-development.md) 說明組裝及驗收；Docusaurus 使用導覽於 Runtime Gate 通過後更新。

M4 的背景工作契約與 Worker 在 platform/jobs，PostgreSQL queue Adapter／migration 在 platform/jobs/postgres；observability 提供明確注入的 OpenTelemetry／JSON logs／Health。跨套件驗收在 tests/m4，重用組織治理 fixture 的持久化 Job 替換回歸保留於 tests/m3/persistent_jobs_test.go。完整入口見 [M4 指南](m4-development.md)。

M5 的 Cache／Settings／Features 在 platform 下；CLI main 在 cmd/pangolin、非公開命令與 embed 模板在 internal/scaffold。純文字 assets 由 scripts/template_bundle.py 固定同版 Runtime，禁止 framework import examples。跨套件 CLI 驗收在 tests/m5；完整組織 Authority／平台回歸重用 tests/m3/platform_test.go。tests/contract/m5.json 索引正式情境與模組 README。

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
