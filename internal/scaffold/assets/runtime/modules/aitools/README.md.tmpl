# `modules/aitools`

Operation-First 工具定義、封存目錄（`Catalog`）、雙執行模式（`ExecutionManaged` / `ExecutionSelfManaged`）、純 Domain 核准狀態機與中立 Port。

## 責任與邊界

- 零外部第三方依賴；不匯入 `transport/http`、`modules/ai`、`modules/mcp` 或具體資料庫驅動。
- HTTP 投影由單向橋接套件 `modules/aitools/toolhttp` 負責；官方三庫核准持久化位於 `modules/aitools/database`（Stage 2）。
- 強制檢查：`IdempotencyOp` 預設必須等於工具 `Permission`（或於 `Seal` 時以 `WithIdempotencyOpMapping` 顯式宣告）；`AllowAutoApprove == false` 的寫入與所有外部工具一律強制需要核准；所有時間皆透過注入 `clock.Clock` 取得。

## 主要公開 API

- `QueryDef[In, Out]` / `CommandDef[In, Out]`、`ScopedQuery` / `ScopedCommand`
- `NewRegistry`、`RegisterQuery`、`RegisterCommand`、`Registry.Seal` → `Catalog`
- `TransitionApproval`、`ApprovalStore`、`MemoryApprovalStore`（僅測試／單節點不可恢復）、`ApprovalService`
- `ToolPolicyStore`、`ResolveEffectivePolicy`、`ResultReconciler`、`NewIdempotencyReconciler`
- `Executor`、`CallRequest`、`CallResult`、`ApprovalRequiredError`
- `NewModule`（透過 `kernel/options.Add[Settings]` 註冊）

## 測試

```powershell
go test -count=1 ./modules/aitools/...
```
