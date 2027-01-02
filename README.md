<p align="center"><img src="docs/assets/pangolin-banner.jpg" alt="panGOlin — Go Modular Application Framework" width="100%"></p>

<h1 align="center">panGOlin Framework</h1>

<p align="center">
  <strong>顯式模組、嚴格交易、可靠事件，經得起高速演進的 Go 單體基座。</strong><br/>
  保留 Go 的顯式簡潔、拒絕隱式魔術。透過 DI 可見性、工作單元、PostgreSQL RLS、Outbox/Inbox 與 archguard 靜態護欄，讓工程師與 AI 代理在架構與資料邊界上不走偏。
</p>

<p align="center">
  <a href="https://github.com/pangolin-framework/pangolin/actions/workflows/ci.yml"><img alt="CI" src="https://github.com/pangolin-framework/pangolin/actions/workflows/ci.yml/badge.svg" /></a>
  <a href="https://github.com/pangolin-framework/pangolin/actions/workflows/docs.yml"><img alt="Docs" src="https://github.com/pangolin-framework/pangolin/actions/workflows/docs.yml/badge.svg" /></a>
  <a href="https://pkg.go.dev/github.com/pangolin-framework/pangolin"><img alt="Go Reference" src="https://pkg.go.dev/badge/github.com/pangolin-framework/pangolin.svg" /></a>
  <a href="https://goreportcard.com/report/github.com/pangolin-framework/pangolin"><img alt="Go Report Card" src="https://goreportcard.com/badge/github.com/pangolin-framework/pangolin" /></a>
  <img alt="Go 1.27+" src="https://img.shields.io/badge/Go-1.27%2B-00ADD8?logo=go&logoColor=white" />
  <a href="docs/release-notes/0.11.1.md"><img alt="Version v0.11.1" src="https://img.shields.io/badge/version-v0.11.1-355f7f" /></a>
  <img alt="Coverage 93%+" src="https://img.shields.io/badge/coverage-93%25%2B-2e7d32" />
  <a href="LICENSE"><img alt="License Apache-2.0" src="https://img.shields.io/badge/license-Apache--2.0-765237" /></a>
</p>

<p align="center">
  <a href="https://pangolin-framework.github.io/pangolin/">繁體中文文件</a> ·
  <a href="https://pangolin-framework.github.io/pangolin/en/">English Docs</a> ·
  <a href="https://pangolin-framework.github.io/pangolin/ja-JP/">日本語ドキュメント</a> ·
  <a href="https://github.com/pangolin-framework/pangolin/discussions">GitHub Discussions</a> ·
  <a href="CONTRIBUTING.md">參與貢獻</a> ·
  <a href="SECURITY.md">安全回報</a>
</p>

---

**panGOlin** 是一個為中大型 Go 應用程式設計的模組化應用框架：先以**模組化單體（Modular Monolith）**高速交付，並透過公開 Application Port、受控 DI 可見性與版本化事件保留日後按領域拆分為獨立服務的能力。

> **目前最新正式發布版本**：`v0.11.1`（定義於 [VERSION](VERSION)，為 `v0.11.0` 之缺陷修補版）。完整使用手冊請見 [官方文件網站](https://pangolin-framework.github.io/pangolin/)（支援繁體中文／English／日本語），交付範圍與檢核紀錄見 [0.11.1 發布說明](docs/release-notes/0.11.1.md) 與 [v0.11.1 驗收紀錄](docs/evidence/v0.11.1.md)。

> **v0.11.0 主要新增能力**：`persistence/scopecatalog` 與 `security/scope/hierarchy`（可自訂／平行 Scope 階層與 CLI `--preset scope`）、`security/pii` 與 `platform/audit/diff.go`（欄位加密、HMAC 盲索引與差異稽核）、`modules/objectmetadata`／`modules/objectlocking`／`modules/sharelink` v2、`platform/mail` 與 `modules/notification`、`modules/filemanagement` 與 `platform/tabular`（含隔離 `excelize/v2` 之獨立子模組 `platform/tabular/excel`）、`modules/workflow` 動態流程圖與 `modules/approval`、`modules/tenantmanagement`／`events/http`／`platform/jobs/http` 控制面配接層，以及統一分散式快取抽象 `kernel/cache`（ADR27、12 條熱路徑快取、`platform/cache.NewScoped`、`platform/cache/redis.Module` 與 `platform/settings.ResolveTenant`）。

## 核心設計特色

- **編譯期模組 DAG、可見性 DI 與資源疊層**：以 Go 型別參照宣告模組相依（`module.Of[T]()`），啟動前自動拓撲排序與封存容器；服務預設模組內私有，跨模組共享必須由契約擁有者顯式 `Export`；搭配 `kernel/vfs` 模組資源疊層與 `kernel/config` `EnvSource` 環境變數命名風格。
- **顯式 Ambient Scope 與平行工作單元（UOW）**：基於 `kernel/ambient`（`ambient.Var[T]`）的不可變 Copy-on-Write 鏈傳遞操作情境（零 GLS、零全域變數），支援 `Required` 共根交易、多 goroutine 平行 `RequiresNew` 與 `uow.Detach`，並嚴格區分 `Committed`／`RolledBack`／`UOW_COMMIT_UNKNOWN`。
- **Entity-First 與全平台三資料庫可攜性**：透過零依賴 `domain` 能力介面、型別安全泛型 `persistence/datafilter`、`database.EntityMeta[T]`、`DialectFromConfig` 與全平台中立基礎設施模組，不動一行業務程式碼即可切換 **PostgreSQL、MySQL、SQLite**（完整保留 PostgreSQL `FORCE RLS` 最高安全防線，另提供可選 `persistence/bob` 業務層子模組）。
- **開箱即用的「人、裝置、系統」認證、金鑰庫與 API 治理**：內建可選 `modules/identity`（Argon2id、短效 JWT + 有狀態 Session、Refresh 防重放、TOTP 2FA、受稽核代入）、獨立子模組 `modules/identity/oidc`、`modules/apikey`（建立者權限天花板）、**`modules/pubkeyauth`**（純標準庫 Ed25519 公鑰帶外註冊與挑戰—回應認證，遵循 RFC 10027 Section 6.1.16，取代已作廢之 `modules/deviceauth`）、跨三庫持久化 `security/keyring`、ABP 式權限註冊表與自訂角色、加密與組態鎖定 Settings，以及 `transport/http` 反向代理信任、安全標頭、嵌入式 SPA、單租戶預設與 `VersionedRouter`。
- **分散式平台服務與企業 SaaS 能力**：`platform/cache`（`Typed[T]`、Batch `GetMany`/`SetMany`、`EphemeralStore` 與 `HostResource`）搭配獨立子模組 `platform/cache/redis`（Lua 原子腳本 + Cluster Hash-Tag）、`platform/lock`（Memory／PG Advisory Lock／Redis Lua + Fencing Token）、`platform/ratelimit`（4 種限流演算法 + 租戶時區日曆窗 + 三維度登入防爆破預扣）、`platform/i18n`（VFS JSON 合併 + DB 動態覆寫 + 租戶時區）、`platform/features` Editions／Plans、`platform/blob`（Local + 獨立子模組 `platform/blob/s3` + 配額與孤兒 GC）、`platform/audit`（SHA-256 Hash-Chain `v2`/`v3`、可插拔雜湊器、`domain.ExtraProperties`、跨三庫索引屬性、Keyset 遊標與歸檔前校驗）、`platform/jobs` 純標準庫 5 欄位 Cron（DST／Misfire／Per-Tenant）、`modules/webhook`（SSRF 防護 + 雙密鑰輪替）與 `modules/sharelink`。
- **交易一致的可靠事件與即時通訊**：Local Event、有界 Outbox／Inbox（$O(1)$ `queue_counters` 併發容量背壓）、租約 fencing、NATS JetStream、持久化背景工作（`platform/jobs`）、可選 SignalR 即時通訊模組（`modules/realtime`）與模組化資料種子（`persistence/seed`）。
- **工程護欄與 AI 防禦**：內建靜態架構護欄（`tools/archguard`）防範分層越界、Raw SQL 繞過 UOW、軟刪除逃逸、未定義權限碼（`PERMISSION_UNDEFINED`）、缺失翻譯鍵（`I18N_KEY_MISSING`）、私下繞過 `kernel/clock`（5 條時鐘規則），以及 `EnforceAppArchitecture` AI 鐵籠與 RBAC `isAdmin` 繞過偵測，搭配外部 CLI 裁判 `pangolin check`（含 `archguard_test.go` 反竄改檢查）、[反模式防禦指南](docs/guides/anti-patterns.md)、4 份 AI 工具規則檔（`AGENTS.md` / `CLAUDE.md` / `.github/copilot-instructions.md` / `.cursor/rules/pangolin.mdc`）與三語系 `llms.txt`／`llms-full.txt` 脈絡索引。
- **開箱即用的 CLI 工具鏈（`cmd/pangolin`）**：支援 `new`（`tenant-only`／`organization`／`--realtime`／`--postgres-rls=enforced|app_only`）、`module add --preset service|crud|scope`、`migrate reconcile-rls`、`seed`、`check [--json]`、`doctor --live`、`generate openapi` 與安全三路比對的 `upgrade` 工作流。
- **完整選型索引**：請參閱 [功能與套件選型導覽](docs/site/content/getting-started/capability-catalog.md)（含四大高頻決策矩陣與九大功能域套件清單）。

---

## 快速開始

### 1. 本機快速體驗（無需啟動外部服務）

只需本機 Go 環境（`Go 1.27+`），不需要啟動 Docker、資料庫或 Message Broker，即可直接執行基礎範例與多模組契約示範：

```bash
# 基礎範例：第一個 Root 模組應用與優雅停機
cd examples/basics
go run ./hello
go run ./root-greeting

# 完整多模組介面契約示範（store / catalog / pricing / app）
cd ../moduleapp
MODULEAPP_DEADLINE=2s go run .
```

### 2. 用 `pangolin` CLI 建立獨立應用專案

安裝 `v0.11.1` 版本的 `pangolin` CLI，即可在任意工作目錄生成包含登入、PostgreSQL、RLS、遷移、`archguard_test.go` 與 OpenAPI 的完整專案骨架：

```bash
# 安裝 pangolin CLI（請確認 $(go env GOPATH)/bin 已加入 PATH）
go install github.com/pangolin-framework/pangolin/cmd/pangolin@v0.11.1

# 建立新專案
pangolin new my-bookstore --template modular-monolith
```

加上 `--with organization` 可啟用完整企業／組織多層治理，加上 `--realtime` 可啟用 SignalR 即時通訊。若在倉庫內開發貢獻，亦可從根目錄執行 `go install ./cmd/pangolin`。

### 3. 瀏覽完整教學與 API 文件（Docusaurus）

完整版本化官方文件網站（含安裝指南、循序教學、CLI 子章節與雙平台指令）已發布於 GitHub Pages：

- **線上官方文件**：[https://pangolin-framework.github.io/pangolin/](https://pangolin-framework.github.io/pangolin/)

如需透過 Docker 在本機 `http://localhost:18088` 離線預覽：

```bash
node docs/site/scripts/docker.mjs up -d --build
```

更多網站操作與 GitHub Pages 設定見 [docs/site/README.md](docs/site/README.md)。

---

## 架構與核心套件

| 領域 | 核心套件 | 職責摘要 |
|---|---|---|
| **Kernel** | [ambient](kernel/ambient/README.md)、[clock](kernel/clock/README.md)、[uid](kernel/uid/README.md)、[module](kernel/module/README.md)、[di](kernel/di/README.md)、[config](kernel/config/README.md)、[vfs](kernel/vfs/README.md)、[runtime](kernel/runtime/README.md)、[app](kernel/app/README.md) | 顯式 Ambient Scope、可 DI 統一時鐘與選配 UUIDv7/v4、模組 DAG、建構子 DI、分層組態／`EnvSource`、資源疊層與優雅停機 |
| **Domain, App & Transport** | [domain](domain/README.md)、[application](application/README.md)、[transport/http](transport/http/README.md)、[tokenexchange](transport/http/propagation/tokenexchange/README.md) | 零依賴 Entity Mixins、宣告式 `Runner`、Command／Query 交易政策、CORS／CSRF／全模式版本／SSE／串流端點、RFC 8693 換證與 RFC 9457 錯誤映射 |
| **Persistence** | [uow](persistence/uow/README.md)、[database](persistence/database/README.md)、[datafilter](persistence/datafilter/README.md)、[seed](persistence/seed/README.md)、[bob](persistence/bob/README.md)、[postgres](persistence/postgres/README.md)、[mysql](persistence/mysql/README.md)、[sqlite](persistence/sqlite/README.md)、[migration](persistence/migration/README.md)、[idempotency](persistence/idempotency/README.md) | 工作單元、Entity-First 三庫查詢與資料濾鏡、模組化資料種子、可選 `bob` 子模組、PG RLS 雙態（`enforced`/`app_only`）與雙向 `reconcile-rls`、多引擎遷移與命令冪等 |
| **Security & Tenancy** | [identity](security/identity/README.md)、[authn](security/authn/README.md)、[scope](security/scope/README.md)、[policy](security/policy/README.md)、[tenancy](tenancy/README.md)、[tenancy/database](tenancy/database/README.md)、[pubkeyauth](modules/pubkeyauth/README.md)、[webauthn](modules/identity/webauthn/README.md)、[scim](modules/scim/README.md)、[organization](modules/organization/README.md) | 可擴充認證管線、公鑰帶外認證、純標準庫 WebAuthn/Passkeys、SCIM 2.0 企業目錄同步、可自訂／平行 DAG Scope 階層、預設拒絕權限與可選三庫組織治理 |
| **Decisions & Rules** | [decisions](modules/decisions/README.md)、[decisions/cel](modules/decisions/cel/README.md)、[decisions/ai](modules/decisions/ai/README.md)、[decisions/stateful](modules/decisions/stateful/README.md)、[workflow/cel](modules/workflow/cel/README.md) | 引擎中立三態決策核心、純標準庫靜態型別 CEL／DMN 決策表／平行決策圖、三庫 SQL 轉譯、跨時間狀態化條件引擎與 AI／Workflow 橋接 |
| **Events & Realtime** | [distributed](events/distributed/README.md)、[local](events/local/README.md)、[outbox](events/outbox/README.md)、[inbox](events/inbox/README.md)、[events/database](events/database/README.md)、[nats](events/nats/README.md)、[realtime](modules/realtime/README.md) | 版本化事件、方言中立 Outbox／Inbox、NATS JetStream 與可選 SignalR 即時推播 |
| **Platform & Guardrails** | [audit](platform/audit/README.md)、[settings](platform/settings/README.md)、[features](platform/features/README.md)、[cache](platform/cache/README.md)、[cache/redis](platform/cache/redis/README.md)、[lock](platform/lock/README.md)、[ratelimit](platform/ratelimit/README.md)、[httpclient](platform/httpclient/README.md)、[i18n](platform/i18n/README.md)、[blob](platform/blob/README.md)、[blob/s3](platform/blob/s3/README.md)、[jobs](platform/jobs/README.md)、[webhook](modules/webhook/README.md)、[sharelink](modules/sharelink/README.md)、[observability](observability/README.md)、[pangolintest](pangolintest/README.md)、[archguard](tools/archguard/README.md) | 雜湊鏈稽核與歸檔、N 層階層設定、Editions/Features、Typed/Redis 快取、分散式鎖、多維限流與防爆破、SSRF/熔斷出站 HTTP、Runtime i18n、Blob/S3 容器、5 欄位 Cron Jobs、Webhooks、Share Links、OpenTelemetry、公開測試工具箱與靜態架構護欄 |
| **CLI & Examples** | [cmd/pangolin](cmd/pangolin/README.md)、[examples/basics](examples/basics/README.md)、[examples/moduleapp](examples/moduleapp/README.md)、[examples/bookstore](examples/bookstore/README.md) | 專案腳手架、獨立學習範例與完整 API＋Worker 實戰示範 |

---

## 開發、測試與工程文件

```bash
# 快速靜態與契約檢查（架構 import 邊界、需求與 API 清單）
go run ./tools/check
python scripts/contracts.py check
python scripts/template_bundle.py --check

# 執行無外部服務的單元與契約測試
go test ./kernel/... ./application/... ./transport/... ./persistence/... ./security/... ./tenancy/... ./events/... ./platform/... ./observability/... ./modules/... ./tests/rootmodules/...
```

完整整合測試（需隔離 Docker PostgreSQL／NATS／Test IdP）與專案維護入口：

- **目錄與程式歸屬**：[docs/guides/repository-layout.md](docs/guides/repository-layout.md)
- **架構總覽與正式規範**：[完整架構與實作規劃書](design/panGOlin-framework_完整架構與實作規劃書.md) · [實作規範書](design/panGOlin-framework_實作規範書.md) · [里程碑規劃書](design/panGOlin-framework_里程碑規劃書.md)
- **測試、工具與架構決策**：[測試索引](tests/README.md) · [工具索引](tools/README.md) · [ADR 紀錄](docs/adr/README.md) · [歷史里程碑驗收紀錄](docs/evidence/)

---

## 實戰案例（Built with panGOlin）

- **[qalum](https://github.com/developers-homelab/qalum)** — 自架開源 Go 反向通道平台（ngrok / frp 替代方案），內含嵌入式 Web Console、原生桌面端、Compose 編排、OIDC SSO 與防篡改稽核軌跡。

> 你也用 panGOlin 打造了公開專案或產品嗎？歡迎到 [GitHub Discussions](https://github.com/pangolin-framework/pangolin/discussions) 分享，或直接發 PR 列入此清單。

---

## 設計靈感與致謝（Acknowledgments）

panGOlin Framework 是一套獨立維護的 Go 模組化應用框架。在模組化單體架構分層、工作單元（Unit of Work）、多租戶與資源 Scope 隔離、分層設定與功能旗標，以及文件導覽組織等設計上，借鑑了 [ABP Framework](https://abp.io/) 等開源企業級框架的設計理念，謹此致謝。

## 授權條款（License）

本專案採用 **Apache License, Version 2.0** 授權，完整條文與歸屬聲明見 [LICENSE](LICENSE) 與 [NOTICE](NOTICE)。透過 `pangolin` CLI 生成的使用者專案業務程式碼歸使用者自行選擇授權，內附的 `framework/` Runtime 目錄則保留框架本身的 `LICENSE` 與 `NOTICE`。
