---
title: 決策核心、CEL / DMN 規則與狀態化條件引擎
sidebar_label: 決策與規則引擎
description: panGOlin v0.12.0 引擎中立決策核心（modules/decisions）、純標準庫靜態型別 CEL / DMN / 決策圖、AI / Workflow 橋接與八類跨時間狀態化條件引擎指南。
---

# 決策核心、CEL / DMN 規則與狀態化條件引擎

:::tip[New in v0.12.0]
本頁介紹 `v0.12.0` 全新引擎中立決策核心、純標準庫 CEL / DMN / 決策圖、AI / Workflow 橋接與跨時間狀態化條件引擎（遷移 `4970001`–`4970003`）。
:::

panGOlin `v0.12.0` 提供 100% 純 Go 標準庫、零 CGO、跨 PostgreSQL / MySQL / SQLite 三庫可攜的企業決策治理堆疊：

- `github.com/pangolin-framework/pangolin/modules/decisions`（`4970001_decisions.sql`）
- `github.com/pangolin-framework/pangolin/modules/decisions/cel`（`4970002_decisions_cel.sql`）
- `github.com/pangolin-framework/pangolin/modules/decisions/ai`
- `github.com/pangolin-framework/pangolin/modules/decisions/stateful`（`4970003_decisions_stateful.sql`）
- `github.com/pangolin-framework/pangolin/modules/workflow/cel`

## 1. 引擎中立決策核心（`modules/decisions`）

- 透過 `Define[In, Out]` 以嚴格 `DottedName`（`<= 150`）宣告具名決策，建構期即綁定輸入／輸出 JSON Schema。
- **三態結果語意**：`Result[T]` 明確區分 `Determined` 與 `Undetermined`（附 9 種標準 `UndeterminedCode`）。當引擎逾時、缺資料或信心度低於 `MinConfidence` 時，**絕不靜默當成 `false`**。
- **多租戶版本解析鏈**：`ModelResolver` → 當前租戶已發佈版本 → Host 全域範本（`__host__`）→ 程式碼 Fallback。
- **脫敏獨立 UOW 決策紀錄**：寫入前遞迴遮罩敏感鍵為 `"***"`、將 `[]byte` 轉為 `{sha256, length}` 摘要，並依宣告型別遮蔽輸入及輸出（二進位欄位只保留摘要；匿名嵌入欄位會先套用遮蔽標記再展開）。處於外層寫入 UOW 內時，透過 `uow.OnRootDisposed` 延遲至根交易 Commit 或 Rollback 釋鎖後才以獨立短交易落盤，兼顧外層回滾不遺失紀錄與 SQLite 單寫模式零死鎖。

## 2. 靜態型別 CEL、DMN 決策表與平行決策圖（`modules/decisions/cel`）

- **純標準庫零外部依賴**：Pratt Parser、靜態型別檢查器、執行成本預算（`CostLimits`），`matches` 底層採用 Go 原生線性時間 RE2。
- **DMN 決策表**：支援一元測試格（區間、列舉、比較、`not(...)`、萬用 `-`）與 `Unique`、`Any`、`First`、`RuleOrder`、`Collect` 五種 Hit Policy，儲存期自動進行靜態重疊與缺口分析（數值決策表分析 `not(...)` 時會考慮開閉端點和整數範圍；數值欄位缺漏時，含否定條件的數值規則也不會命中，萬用規則仍可命中）。
- **平行決策圖（DAG）**：依 Kahn 拓撲分層平行求值，具備儲存期、啟動期與執行期呼叫堆疊三道防循環守衛。
- **不可變版本與強制測試關卡**：`Publish` 與 `Rollback` 皆先執行全部持久化測試案例，任一失敗即阻擋上線。
- **三庫等價 SQL 轉譯**：`CompilePredicateSQL` 與 `CompileTablePredicateSQL` 僅接受白名單欄位與可等價運算子，正確展開 SQL `NULL` 三值邏輯與 `LIKE ... ESCAPE`，非等價規則立即回傳 `ErrNotSQLTranspilable`；三庫的 CEL 字串前綴、後綴及包含比對均區分大小寫。

## 3. AI、Policy 與 Workflow 橋接

- **`modules/decisions/ai`**：嚴守 `AI_MODULE_ISOLATION`，強制固定模型版本字串（拒絕浮動別名）、單次請求批次輸出 `binary` / `choice` / `score` 並支援 SSRF 防護之 `HTTPProvider`。
- **`modules/decisions/policy`**：單向橋接決策引擎至 `policy.BatchRuleEvaluator`（支援 `RestrictOnly: true`，`Undetermined` 一律 fail-closed），詳見 **[動態與外部權限授權](../security/dynamic-and-external-authorization.md)**。
- **`modules/workflow/cel`**：供 `modules/workflow` 動態流程 `"branch"` 節點使用已編譯 CEL 條件，保持流程核心與規則引擎解耦。

## 4. 跨時間狀態化條件引擎（`modules/decisions/stateful`）

- 覆蓋八類企業監控規則（即時狀態、單次事件、持續 `for`、失聯 `absentFor`、窗口計次 `window` + `minOccurrences`、跨對象分組 `groupBy` + `minSubjects`、防抖恢復 `clearFor` 與複合組合）。
- 遇到 `Undetermined` 保留原狀態不誤報也不誤解除；支援 `EventTime` 水位線防亂序。
- **兩段分區鎖實表重算**：對象鎖更新狀態後，於同交易透過 `events/local`（`Engine.LocalHandler()` / `HandleLocalEvent`）觸發組鎖 `SELECT COUNT(*)` 實表重算，徹底杜絕 `+1 / -1` 增量漂移，並以單調 `transition_seq` 為冪等鍵寫入 Outbox；活躍成員轉組時會重新計算新舊兩組。同一根工作單元再次處理相同對象或群組時會續用原鎖（引擎自行開啟交易時，交易內的本地事件處理器亦重用同一對象鎖），失去鎖時回滾。
- 提供無副作用記憶體模擬 API `Simulate` 供規則發佈前預覽觸發時間軸。

## 下一步

- 搭配動態流程條件分支：**[簽核治理、Maker-Checker 與動態工作流](approvals-and-dynamic-workflow.md)**。
- 透過 `modules/decisions/policy` 整合動態授權：**[動態與外部權限授權](../security/dynamic-and-external-authorization.md)**。
