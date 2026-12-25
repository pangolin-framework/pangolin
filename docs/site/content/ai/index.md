---
title: AI、工具與 MCP 總覽
sidebar_label: AI、工具與 MCP 總覽
description: 從實際開發情境出發，一次看懂 panGOlin v0.10.0 如何以四層漸進方式導入結構化決策、Operation-First 工具治理、單一安裝多組織 MCP、Agent Runtime 與 Workspace 策略。
---

> **你在架構中的位置**　既有 panGOlin 單體應用 → **`modules/ai` / `modules/aitools` / `modules/mcp` / `modules/aiagent` / `modules/aiworkspace`**（皆為選配，按需啟用）
>
> **前置閱讀**　[工作單元（UOW）](../data/unit-of-work.md) · [權限與授權](../security/authorization.mdx) · [企業與組織治理](../security/organizations.md) · [OIDC Server](../security/auth-modules/oidcserver.md)

:::tip[New in v0.9.0]
本區所有套件皆為 `v0.9.0` 新增之選配能力。根模組 `go.mod` 未新增任何第三方套件（僅將既有 `filippo.io/edwards25519 v1.2.0` 由 indirect 升為直接依賴），也不會修改核心 `transport/http/endpoints.go`；`modules/ai/openai` 與 `modules/mcp` 為獨立嵌套 Go 子模組，可使用 `go get github.com/pangolin-framework/pangolin/modules/ai/openai@v0.10.0` 與 `go get github.com/pangolin-framework/pangolin/modules/mcp@v0.10.0` 安裝。
:::

假設你已經有一個跑得穩穩的 panGOlin 多租戶應用，現在產品想導入 AI：**怎麼讓 LLM 的輸出保證合法型別？怎麼把既有 API 接給 AI 或 Cursor／Claude 使用而不繞過權限？同一位員工同時在 A、B 兩個組織且權限不同，難道要裝兩個 MCP 嗎？**

panGOlin 把這些問題拆成四個各自獨立的選配層。你只需要引入解決當下問題的那一層——沒用到的 SDK、資料表與執行期元件完全不會進入你的二進位檔。

## 你要解決什麼問題？從哪一篇開始

| 你遇到的情境 | 要引入的套件 | 建議閱讀 |
|---|---|---|
| 在既有業務流程裡做**分類、摘要或風險評分**，希望回傳強型別 struct 且失敗時絕不吞掉錯誤 | `modules/ai`（選配 `modules/ai/openai`） | [結構化決策與工具治理](overview-and-tools.md) |
| 把既有查詢／寫入操作**寫一次**，同時提供給 HTTP API、AI Agent 與外部 MCP，並加上**人工審批** | `modules/aitools`（含 `toolhttp`、`database`） | [結構化決策與工具治理](overview-and-tools.md) |
| 讓使用者**只裝一個 MCP、只登入一次**，就能自動操作他有權限的 1→N 個組織（且權限隨組織即時生效） | `modules/mcp` + `modules/oidcserver` | [多組織 MCP 伺服器與客戶端](mcp.md) |
| 在產品內嵌**多輪對話助理**，支援 SSE 串流、呼叫工具、高風險操作暫停等核准後再續跑，且模型等待期間**不佔住 DB 連線** | `modules/aiagent`（含 `database`、`http`） | [AI Agent Runtime 與串流](agent-runtime.md) |
| SaaS 平台需要總開關／強制審批鎖，同時允許企業與組織建立受限的**助理範本**與**引用式外部 MCP 連線** | `modules/aiworkspace`（含 `database`） | [AI Workspace 與策略治理](workspaces-and-policies.md) |

## 全景架構：三種入口收斂到同一套治理管線

不管是前端打 HTTP、對話式 Agent 執行工具，還是 IDE 透過 MCP 呼叫，所有業務操作最終都會經過同一份密封目錄（`Catalog`）與同一個執行管線（`Executor`）：

```text
  HTTP API            IDE / Claude / Cursor          內嵌對話助理 (SSE)
 (toolhttp)               (modules/mcp)              (modules/aiagent)
      │                         │                            │
      │             OIDC JWT + grant_id                      │ (zero active UOW
      │             TokenBridge + ScopeSelector              │  during LLM I/O)
      │             (Header / _meta / _pangolin_scope)       │
      ▼                         ▼                            ▼
 ┌──────────────────────────────────────────────────────────────────────┐
 │              modules/aitools  (密封 Catalog + Executor)               │
 │   嚴格 Schema 驗證 · 即時 Scope/Permission · PolicyResolver 硬上限    │
 │   人機審批狀態機 (4950001) · IdempotencyOp · UOW 交易與稽核            │
 └──────────────────────────────────────────────────────────────────────┘
                                 │
                                 ▼
              你的業務 Query / Command Handler 與資料庫
```

## 快速對照：根模組、嵌套子模組與遷移編號

| 層級 | 套件位置 | Go Module | 資料庫遷移（可選） |
|---|---|---|---|
| Schema 核心 | `internal/jsonschema` | 根模組（零外部相依） | 無 |
| 模型抽象 | `modules/ai` | 根模組（零外部相依） | 無 |
| OpenAI 轉接 | `modules/ai/openai` | **嵌套子模組** | 無 |
| 工具與審批 | `modules/aitools`（`schema`、`toolhttp`、`database`） | 根模組 | `4950001_aitools_approvals.sql` |
| 多組織 MCP | `modules/mcp` | **嵌套子模組** | 無（沿用 `oidcserver` `grant_id`） |
| Agent Runtime | `modules/aiagent`（`database`、`http`） | 根模組 | `4950002_aiagent.sql`（5 張 `ScopeAware` 表） |
| Workspace 與策略 | `modules/aiworkspace`（`database`） | 根模組 | `4950003_aiworkspace.sql`（3 張 `ScopeAware` 表） |

開發期間若你的應用與 `pangolin` 目錄並列，只需把要用到的嵌套子模組加進 `go.work`（不需要的可以省略）：

```sh
go work init . ../pangolin ../pangolin/modules/ai/openai ../pangolin/modules/mcp
```

所有單向依賴邊界皆由 `tools/archguard` 的 `AI_MODULE_ISOLATION` 規則自動檢查（詳見[架構護欄與反模式](../reference/archguard-and-anti-patterns.md)）。

## 依你的目標往下讀

- **[結構化決策與工具治理（ai / aitools）](overview-and-tools.md)**：從型別化 LLM 決策開始，再把同一個 Query/Command 同時投影到 HTTP 與密封工具目錄，並接上持久化審批。
- **[多組織單一安裝 MCP 伺服器與客戶端（modules/mcp）](mcp.md)**：用員工 Alice（台北組織 Admin、高雄組織 Viewer）的真實案例，走完一次安裝、一次登入、多組織權限自動切換與外部 MCP SSRF 防護。
- **[AI Agent Runtime 與 SSE 串流（modules/aiagent）](agent-runtime.md)**：組裝零持有 UOW 的多輪助理，看懂實際 `POST /agent/stream` SSE 事件序列、審批暫停與 `POST /agent/resume` 續跑。
- **[AI Workspace、策略解析與治理（modules/aiworkspace）](workspaces-and-policies.md)**：了解平台硬上限怎麼壓過組織設定、如何用引用式憑證管理外部 MCP 連線，並查看完整權限邊界表。
