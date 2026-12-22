# ADR24：選配 HTTP Middleware 組裝、Root Options 與靜態順序警告

- **狀態**：Accepted（0.9.0-dev，依[實作計畫](../../design/panGOlin-framework_Middleware%20與%20Options%20實作計畫.md)）
- **影響範圍**：`kernel/options`、`kernel/runtime/root.go`、`transport/http`、`tools/archguard`、`cmd/pangolin`

## 決策

1. **純選配、零強制遷移**：15 個既有業務模組維持零強制遷移，零新增第三方執行期依賴。既有服務建構子、`http.Handler`、`Host.Start`、`module.RootBuilder`、`runtime.Options`、`config.Reader` 與 `app.Run` 全部保留原簽章與行為。
2. **依賴方向固定**：`transport/http` 只接受原生 `func(http.Handler) http.Handler` 與 `kernel/ambient`、`kernel/di`、`kernel/module`，不反向 import `platform/*` 或業務模組；`kernel/options` 僅依賴 `kernel/module`、`kernel/config` 與標準庫；`kernel/runtime` 只負責在 `StartRoot` 執行設定回呼，不感知具體 `T`。
3. **宿主獨占 `Use` 與雙路徑分離**：載入模組、註冊服務與建置 `Application` 不得隱式呼叫 `Use` 或依相依圖自動重排。`BuildAround(existing)` 專用於包裝既有 mux／`VersionedRouter`／協定入口（僅允許全域中介、保留 404/405/redirect）；`Build()` 專用於建立新路由。
4. **受保護入口固定安全順序**：`Authenticate → ResolveTenant → ResolveScope` 維持在受保護 `Pipeline`／`Endpoints` 內以可替換回呼依序執行，首版不拆成可漏掛或自由換序的全域中介；`ServerParticipant.Wrap` 維持最外層 admission/drain。
5. **DI 綁定以 Seal 驗證**：首版只公開 `BindService[Owner, T]` 與 `BindHandler[Owner, T]`（不公開裸 `UseService[T]`），並由 `NewApplicationWithRuntime(rt)` 僅擷取 `rt.OpenScope`。每請求在 admission 後開啟單一 `Operation` scope，經私有 `ambient.Var[di.Scope]` 傳遞，並以 `context.WithoutCancel` defer 清理。
6. **Root 唯一 Options 整合點與首版排除項**：在 `StartRoot` 的 `readerWithDefaults` 之後、`comp.seal` 之前執行一次綁定、驗證與深拷貝封存。優先序固定為 `Defaults < Configure 委派 < SetDefault < defaults < file < environment < cli`。強制由 owner 提供 `Clone` 隔離可變引用，預設私有 Singleton，錯誤與 panic 採安全分類不洩漏原值。首版明確排除綁定後通用 `PostConfigure`、新的 `Named` Options API、每請求 `Snapshot` 重綁與熱更新 `Monitor`。
7. **安全標頭預設關閉與五模組隔離**：新 `Application` 預設不掛 `SecurityHeaders`。`oidcserver`（互動頁與協定入口）與 `realtime`/SignalR 應留在通用標頭鏈外；`objecttags`、`objectversioning`、`serialnumber` 若採選配安全標頭，僅建議套於目標群組；HSTS 由站台或明確設定負責。
8. **獨立非阻斷靜態順序分析**：`tools/archguard.CheckMiddlewareOrder`（CLI `pangolin middleware-check`）與 `archguard.Check` 的 `Violation` 分流，僅警告可靜態確定的兩類衝突（`MW_ORDER_RATELIMIT_BEFORE_CLIENT`、`MW_ORDER_FEATURE_BEFORE_PROPAGATION`），單獨警告時結束碼為 0，無自動修正，不確定時一律略過。

## 回退

- HTTP：宿主移除選配包裝並恢復原終端，保留原 `ServerParticipant`。
- Options：撤回 `options.Add` 與消費端轉接，恢復原 `Config` 與來源映射後重建 Host。
- 兩者均無 schema 遷移或資料回填。
