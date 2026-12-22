# transport/http/views

純標準庫、獨立可選的 `html/template` 隔離編譯與渲染引擎。以入口完整邏輯路徑隔離模板集合，避免跨模組同名 basename 衝突。

## 公開 API 與 Options 整合

- `New(cfg Config) (*Engine, error)`：建構時驗證 `FS`、唯一 `Entry.Name`、合法邏輯路徑、非保留 partial 別名（不可為 `layout` 或 `body`），並防禦性複製 `Entries`、`Partials`、`Funcs`。
- `Settings`（`MaxRenderBytes`、`ReloadOnRender`，附 `DefaultSettings()`、`Clone()`、`Validate()`、`Config(fsys, entries, funcs)`）：可直接搭配 `kernel/options.Add[views.Settings]`。
- `Engine`：`Has(name)`、`Names()`、`Render(name, data)`、`RenderContext(ctx, name, data)`。
- `Renderer[T](engine, entryName)`：回傳型別化 `func(context.Context, T) ([]byte, error)`，可直接傳入 `transport/http.HTMLQueryEndpoint`／`HTMLCommandEndpoint` 等工廠。

## 隔離與生命週期

- 每個入口獨立使用 `Option("missingkey=error")`；逐檔解析並拒絕額外 `{{define}}`／`{{block}}` 與未宣告 `{{template}}` 引用（包含 `if`/`range`/`with`/`else` 子樹），並禁止 `layout` 自我呼叫。
- 正式模式（`ReloadOnRender == false`）於啟動時完成有界試渲染（除非明確設 `SkipTrialRender: true`）再發布不可變結果，避免執行期併發改寫或超過 `MaxRenderBytes`（預設 2 MiB）。
- 開發模式（`ReloadOnRender == true`）每次渲染重新編譯完整集合，編輯錯誤回安全錯誤且不汙染既有實例。

## 驗證

```powershell
go test -count=1 -cover ./transport/http/views
```
