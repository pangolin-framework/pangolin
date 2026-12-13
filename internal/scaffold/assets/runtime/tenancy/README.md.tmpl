# Tenant Resolution

`NewResolver(identityReader, authority)` 將已驗證身分與目前 Tenant 資格核對；`Resolve(ctx, routeHint, headerHint)` 拒絕相互衝突或超出 Token Tenant 的 selector。HTTP、Event 與 Job 入口各自建立新 context，不保存已結束的 HTTP context。Host 跨租戶工作使用獨立治理入口。

組裝：Authentication → Resolver.Resolve → `scope.NewRegistry(tenancy.Identity, tenancy.Provider{Authority: authority, Permission: check})` → Registry.Bind。`Authority.Check` 必須回傳目前有效資格的不透明 revision；無法確認時回 `scope.ErrAuthorityUnavailable`，撤權時回 `scope.ErrDenied`。Provider 在每次新根 admission 重新檢查，RequiresNew 延用父操作快照。Permission callback 預設缺少即拒絕；服務帳號亦需獨立有效 grant。

套件不持有外部資源。PostgreSQL projection Adapter 見 [postgres](postgres/README.md)，跨三資料庫 Adapter 見 [database](database/README.md)。`go test ./tenancy/...` 驗證 selector／資格邊界，真實資料庫案例在 `tests/integration/isolation` 與 `tests/portability`。外部投影的上游新鮮度由組裝者保證，未確認不得回傳過期 allow。

## 單租戶模式 Preset（Single-Tenant / Host-Only）

`NewSingleTenant(SingleTenantOptions)` 提供無多租戶需求系統的開箱即用組裝預設：自動綁定固定 `ScopeRef{TenantID: "host", Kind: "tenant", ID: "host"}`（可自訂 `TenantID`），免去逐路由傳遞 Tenant Hint，同時保留與多租戶完全一致的資料庫 Schema 以利日後平滑升級。預設使用 `StaticHostAuthority`，亦可注入資料庫 `Authority` 以支援即時撤權；針對外來 Tenant 憑證或衝突 Hint 一律 fail-closed。
