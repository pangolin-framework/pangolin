# OIDC Server 整合可行性驗證

本頁保留早期原型的測試範圍。新增的三項登入 DI 契約、外部登入回接、MCP 與 DCR 以[子模組實測紀錄](oidcserver-implementation.md)為準。

初測於 2026-12-18，Windows amd64，來源 `1cad79bd0de09f10e4bf6a57904abd549f05d2b3`，根 [VERSION](../../VERSION) 為 `0.9.0-dev`。本紀錄支持[模組規劃](../../design/panGOlin-framework_OIDC%20Server%20模組規劃書.md)。協定與雙 UI 原型以獨立 Go module 的 `replace` 指向本機框架。管理後台 DI 初測直接使用根模組。未將原型註冊成產品模組或發布證據。

2026-12-20 補驗基線為 `e5944522851beb0008baed6726aca47448e2f0c5`，包含 develop 的 `c0def49`。新版 UOW 及值物件的適用範圍見下方「新版 UOW 與領域值物件」。其餘段落保留各次原始驗證基線。

## 驗證結果

| 情境 | 操作與實際觀察 | 可推論的範圍 |
|---|---|---|
| 外部程式互通 | `TestOP` 用 `coreos/go-oidc/v3 v3.17.0`、`x/oauth2 v0.38.0` 連到 HTTPS 的 `luikyv/go-oidc v0.25.0`。公開及 Basic 機密 Client 完成 S256、ID Token、state、nonce 及 UserInfo 核對。缺 PKCE、錯誤 verifier、未登錄 redirect、其他租戶 Session、循序重用 code 均遭拒 | 用戶端用已發布套件，未執行框架外部登入的自動綁定 |
| Session 與簽章 | 僅在授權入口驗證時，撤銷 Session 後兌碼及 UserInfo 仍成功。授權讀取時重查後均拒絕。用獨立 Keyring purpose 產生 RS256，新舊 kid 過渡期可驗，撤回後全新驗證器只接受新 key | 不保證既有 RP 立即丟棄已快取的公鑰。記憶體樣本曾記錄未設 JTI consumer 的警告，後續矩陣另配置 |
| 官方 Config OP | OpenID Foundation Conformance Suite `release-v5.3.5`，commit `246b2c14b8562012b02d0ac462d667fe49e1a937`。直接移除租戶前綴後，`GetDynamicServerConfiguration` 失敗。只轉接 Discovery 路由後，`oidcc-config-certification-test-plan` 的唯一模組 `oidcc-discovery-endpoint-verification` 結果為 **FINISHED / PASSED** | 使用獨立 Linux 測試端點，靜態註冊模式。套件記錄三項未公告的選用能力而略過對應檢查，分別為 UserInfo 簽章、DCR 及 Request Object 簽章 |
| 官方登出公告 | `oidcc-rp-initiated-logout-discovery-endpoint-verification` 為 **FINISHED / PASSED** | 只跑登出計畫 11 個模組中的公告檢查。實際登出流程另由下列三庫測試覆蓋。沒有取得產品認證，也沒有跑完整 Basic OP |
| 跨程序操作 | 一個 HTTPS 入口依測試指示將請求送至本程序或透過匿名管道交給子程序，兩者各自建立 Provider、Identity、UOW 和連線池。HTML 登入、租戶路徑的 Secure／HttpOnly Cookie、跨程序 JSON 同意與回到原程序取得 code 均成功。另測 HTML 同意、拒絕、錯誤 CSRF、重送同意、無登入的 `prompt=none` 與第二 Issuer 拒收 code、ID Token | 同機兩個 OS 程序，測試用私鑰及加密金鑰透過管道初始化。未模擬跨機網路分割或瀏覽器自動操作 |
| 交易及重放 | 對同一份 code 與同一枚 Refresh Token 分別用屏障同時送往兩個程序。每次均一筆 200、一筆 400 `invalid_grant`，再查成功方的 Access Token 已失效。注入提交前失敗，HTTP 503 無 Token，另一程序可用原 code 成功兌換 | 原型在短 UOW 內先更新租戶資料列、讀寫 AES-GCM 加密快照、暫存 HTTP 回應。可證明序列化與提交門檻。未量測細粒度 schema 吞吐量 |
| 身分及撤銷 | `WithTokenClaims` 設定獨立 API 和機器 audience。`authn.Validator` 與 `NewServiceAuthenticator` 的兩條路徑各自拒絕另一種 Token。ID Token 無法用於 API。撤銷 JWT grant 後 introspection 為 inactive，離線 JWT 驗簽仍成功。撤回 Refresh Token、未知 Token 撤銷、禁止機器取得 openid、RP 登出及錯誤登出 URI 皆通過 | 驗證線上查核必要性。已發出的離線 JWT 不能靠移除 DB 記錄立即失效 |
| Client、角色及組織 | 透過交易內 Client 快照及自訂密鑰驗證器，第二程序接受新密鑰、拒絕舊密鑰及停用 Client。Discovery 無註冊端點，POST register 回 404。實際 `MemoryGrantStore` 只回傳指定 owner 角色，模擬撤銷會員後 introspection 失效 | 成員資料採 fixture。另以原框架完整三庫 portability 驗證真實 Organization、Policy、Identity 和遷移。兩者尚未構成產品端到端授權保證 |
| 框架回歸 | `TestRealThreeDatabasesFullPlatformPortability` 完整執行通過，包括各庫 LoginAtomicity、TwoProcesses、Bulk 與 PostgreSQL LostCommitAcknowledgment。另跑 Identity、HTTP、Organization、Policy、UOW 共七個指定測試通過 | 遺失 Commit 回覆是既有匯入測試。初測 OIDC 原型只注入提交前失敗，後續管理對帳故障注入另列 |

### 版本與重複次數

| 資料庫 | Go 1.27.4 最終雙程序矩陣 | Go 1.27.5 對照 | 備註 |
|---|---|---|---|
| PostgreSQL 18.7 Alpine | 3/3 | 1/1 | 遷移及建置 fixture 使用隔離庫管理角色。UOW 使用非 owner、非 superuser、無 BYPASSRLS 的 pangolin_app，FORCE RLS 下直接查其他租戶快照為零筆 |
| MySQL 8.4.13 | 3/3 | 1/1 | 原型使用專用使用者。完整平台的 Organization 遷移 4800017 首次遇到 1419，改用[專案 CI 設定](../../deploy/compose/ci.yaml)後通過。此測試設定不構成生產授權建議 |
| SQLite 3.54.1 | 3/3 | 1/1 | modernc.org/sqlite v1.62.0，獨立檔案、WAL，沒有共用記憶體資料庫 |

`govulncheck v1.10.0 -test .` 對初始 Go 1.27.4 樣本回報標準庫 GO-2026-7037、7038、7039、7049、7051、7052。Go 1.27.5 的初始與最終樣本都回報 No vulnerabilities found。這是掃描當日測試依賴的結果。詳見 [Go 修補紀錄](https://go.dev/doc/devel/release#go1.27.5)。未改動倉庫工具鏈。

## 管理後台 DI 與 HTTP 驗證

在同一 Windows 工作區及根模組基線上另建 `.cache/oidc-admin-probe`。以 [StartRoot](../../kernel/runtime/root.go)、[Services.ReplaceContract](../../kernel/module/services.go)、[SPAHandler](../../transport/http/spa.go)、[管理安全標頭](../../transport/http/security_headers.go) 與 [Policy](../../security/policy/README.md) 做整合測試。Go 1.27.4 連跑三次、1.27.5 一次均通過。根模組 `go vet` 對此原型通過，另跑下列七個既有套件均通過。

| 測試 | 觀察 |
|---|---|
| `TestModes/default`、`custom` | 預設版以 `module.AddAndExportSingleton[AdminUI]` 公開契約，自訂 Root 模組直接相依擁有者並在 PostConfigure 呼叫 `ReplaceContract`。Start 解析後，兩組的深層連結及 JS 分別回傳預期的預設與自訂內容。自訂檔案由 `embed.FS` 提供。HEAD 成功、POST 頁面回 405，缺少資產及保留的 API 路徑回 404 |
| `TestModes/headless`、`off` | 只載入管理 API 時，首頁、深層連結、靜態檔案均為 404，已授權的清單仍為 200。省略兩個管理模組後，清單及模擬輪替也回 404。四組的獨立 Discovery 路由均回原內容 |
| `TestModes` 權限變更 | 使用 TenantResolver 綁定 a，嘗試綁定 b 遭拒。透過 `MemoryGrantStore` 授予讀取權，`EffectivePermissions` 只列出讀取，存取 b 的頁面及 API 回 403。三種有 API 的組裝中，經 `policy.Require` 檢查的模擬輪替在未授權、授權、明確拒絕下依序為 403、204、403。撤除讀取權後清單和已掛載的頁面回 403 |
| `TestRejections` | 缺直接相依、空理由、型別不符在 PostConfigure 被拒。API 版本不符由原型的 Start 檢查拒絕，缺少 index.html 由 NewSPAHandler 拒絕。五者皆未 Ready |
| `TestCache` | 外層 `AdminSecurityHeadersConfig` 設定的 `no-store` 被預設 SPA 首頁覆寫成 `no-cache`。明示設定 Index、Static、Immutable 三個 CacheControl 欄位後，原型檢查的首頁、深層連結及 JS 均為 `no-store`，同時保有嚴格 CSP 及 `no-referrer` |

**適用範圍。** 測試用 `httptest`、已知使用者、簡單的 HTML／JS 標記和模擬管理操作，驗證裝配、路徑及權限判斷。Discovery 路由只是識別用的固定回應。未執行完整管理前端、瀏覽器、管理登入、實際密鑰寫入或整合 OP 的 E2E。原型沒有修改資料存取。既有[三庫平台測試](../../tests/portability/platform_test.go)包含 Audit 多動作篩選及分頁，原先三庫 OP 矩陣涵蓋 Client 快照與密鑰變更。兩者都不能替代正式管理 API 與 UI 驗收。

本機獨立驗證包 `.cache/oidc-admin-evidence.zip` 的 SHA-256 為 `444b5de6acd6e1c37b1feaa530fdd4505831a63f987ff33dcfc8a196acc04066`。包含測試、兩個嵌入檔及三份執行日誌，與下方協定原型分開保存。快取未納入 Git。從倉庫根目錄解壓到未使用的目錄後執行以下指令。

```powershell
Expand-Archive .cache/oidc-admin-evidence.zip .cache/oidc-admin-replay
go vet ./.cache/oidc-admin-replay
go test -count=3 -v ./.cache/oidc-admin-replay
go test -count=1 ./kernel/module ./kernel/runtime ./security/policy ./transport/http ./security/keyring ./platform/audit ./platform/audit/http
$env:GOTOOLCHAIN = 'go1.27.5'
go test -count=1 -v ./.cache/oidc-admin-replay
Remove-Item Env:GOTOOLCHAIN
```

## 內建前端與獨立登入 UI 驗證

本輪在 `.cache/oidc-ui-probe` 進行，沿用前述 OIDC 套件版本與框架基線。先在 Go 1.27.4 完整測試，再解壓至新目錄，依鎖檔重建並以 Go 1.27.5 重跑。兩輪的 `TestAdmin`、`TestBrand`、`TestDI`、`TestInteractions` 均通過。

| 項目 | 實測版本 |
|---|---|
| 建置 | Node.js 22.23.4、npm 10.9.9、Vite 8.4.4、@vitejs/plugin-vue 6.1.2、TypeScript 6.0.3、vue-tsc 3.4.3、@types/node 22.20.8 |
| 後台 | Vue 3.5.48、Element Plus 2.14.10、Vue Router 4.6.5、Pinia 3.0.4、Vue I18n 11.5.2 |
| 測試 | playwright-core 1.66.1、Chrome 159.0.8154.107、Edge 159.0.4402.55，使用各自的無頭測試設定檔 |
| 伺服器 | `luikyv/go-oidc v0.25.0`、框架 Root DI、VFS、SPAHandler、Identity 記憶體 Store、Keyring、Go `html/template`、`embed.FS` 及本機 HTTPS 測試伺服器 |

### 實測與採用條件

| 驗證點 | 觀察與結論 |
|---|---|
| 前端建置 | `vue-tsc --noEmit` 及 `vite build` 成功。產出首頁、CSS、主 JS 與延遲載入的 Clients JS。新目錄 `npm ci --ignore-scripts` 後四個檔案逐檔 SHA-256 相同。`npm audit` 在本次鎖檔與查詢時間回報 0 項已知漏洞 |
| `TestAdmin` | Go 將 `dist` 內嵌，以 VFS 為 alpha、beta 分別套用含同源 base 的首頁。兩款瀏覽器均在 1280 及 390 像素寬的對應租戶完成清單、切換繁中與英文、路由進入詳情、重新整理、對話框、輸入及選單操作。路由切換後 Pinia 清單載入計數仍為 1。兩個租戶皆取得各自的測試資料 |
| 安全標頭 | 管理 SPA 使用原框架的嚴格 CSP、`no-store` 與 `no-referrer`。對測試 API 的同源 JSON fetch POST 仍帶正確 Origin 且沒有 Referer，回 204。瀏覽器未回報 CSP 或程式錯誤。最初缺 favicon 造成瀏覽器 404，加入明確測試路由後通過 |
| `TestDI` | 登入預設、限覆寫 login.html、DI 替換、Headless 交叉組合後台預設、DI 替換、僅 API，共 12 組啟停及解析通過。兩個契約各自直接相依擁有者。替換版以包裝預設呈現器加入可辨識標記。只覆寫登入頁時，其餘四步驟仍使用內建模板。兩個錯誤模板分別在解析及試渲染失敗，Host 未 Ready |
| `TestBrand` 與模板 | 兩個品牌名稱與 CSS、Logo 路徑正確，拒絕未知主題、目錄穿越及外部網址。瀏覽器另核對 ocean 品牌圖檔寬度、主色、背景色、產品名稱。注入的 HTML 字串未成為可執行標籤。未登錄的步驟遭拒。模板本身限受信任來源 |
| `TestInteractions/no-referrer` | Chrome 關閉 JavaScript，以 HTTPS 原生表單 POST。直接沿用後台 `no-referrer` 時，Cookie 與 CSRF 都正確，Origin 卻是 `null`，來源檢查拒絕。只將互動頁改為 `strict-origin` 後，Origin 與設定相符，Referer 僅含來源。兩個對照保留在測試中。與 [Fetch 規範](https://fetch.spec.whatwg.org/#append-a-request-origin-header) 一致 |
| `TestInteractions/builtin` | 真實 go-oidc 授權入口使用 S256 與固定測試 RP 回呼。Chrome 關閉 JavaScript，經 [Identity.Login 與 VerifySession](../../modules/identity/service.go) 完成密碼登入、密碼與 TOTP 同送、要求補驗後重輸密碼與復原碼、同意並取得 code。拒絕同意、中途換帳號、重放同一 TOTP 均未取得 code。補驗頁未回填密碼，互動步驟的 CSRF 更新，Session Cookie 具 Secure、HttpOnly 及租戶 Path |
| `partial`、`replace`、`headless` | 單頁覆寫及整套 DI 替換均透過 Chrome 無 JavaScript 表單走到授權碼。Headless 以 Playwright HTTP 用戶端接收 JSON 步驟、透過表單編碼 POST 續行並收到授權碼回呼。錯誤 CSRF、錯誤來源與缺少瀏覽器 Cookie 逐一被拒。回應沒有 Identity 憑證欄位 |

**證據界線。** 後台只建置代表性 Client 頁面，資料與 POST 檢查使用測試 Handler。未連接真實管理登入、完整八區、管理寫入或稽核。登入原型使用測試帳號、受控時鐘及記憶體狀態，終點為回呼收到 code，未在本輪瀏覽器中再兌碼。登出與失效頁只驗證模板渲染。先前的三庫交易、登出及 RP 互通結果仍依其原有範圍採用。本輪未變更資料存取。完整多租戶瀏覽器 E2E、無障礙、Linux race 及產品發布 Gate 仍須在正式實作驗收。

### 重現雙 UI 測試

本機驗證包 `.cache/oidc-ui-evidence.zip` 的 SHA-256 為 `72fc54d9001cfdf39b6788470e8cfb9ef8b2761be90ccd0d383c5c0663ccbc0b`。內含 Vue 原始檔、npm 鎖檔、Go 模組與測試、模板、瀏覽器腳本、`audit.json`、`final-ui.log` 及 `regression.log`。不含 node_modules、dist 或瀏覽器。快取未納入 Git，跨機重現須另存驗證包。安裝上述版本的工具與 Chrome、Edge，從來源根目錄解壓到尚未使用的目錄。

```powershell
Get-FileHash .cache/oidc-ui-evidence.zip -Algorithm SHA256
Expand-Archive .cache/oidc-ui-evidence.zip .cache/oidc-ui-replay
go test -count=1 ./kernel/vfs ./modules/identity ./transport/http ./kernel/module ./kernel/runtime
Set-Location .cache/oidc-ui-replay
npm.cmd ci --ignore-scripts --no-audit --no-fund
npm.cmd run build
npm.cmd audit --json
go vet .
go test -timeout=120s -count=1 -v .
$env:GOTOOLCHAIN = 'go1.27.5'
go test -timeout=120s -count=1 -v .
Remove-Item Env:GOTOOLCHAIN
```

瀏覽器只對本機臨時 HTTPS 伺服器略過測試憑證驗證。日誌可見瀏覽器初次連線的自簽憑證握手訊息，判定需核對兩款瀏覽器各自的 alpha、beta 成功記錄、原生表單正反例與四組 Go 測試結果。Edge 首次在沙箱中因程序管道中斷而退出，在允許啟動隔離瀏覽器的環境重跑後通過。驗證腳本資料及 TLS 設定僅供本機測試。

## 新版 UOW 與領域值物件

2026-12-20，Windows amd64，Go 1.27.4 與 1.27.5，go-oidc v0.25.0。兩版均在 PostgreSQL 18.7 Alpine、MySQL 8.4.13、SQLite 3.54.1 執行。PostgreSQL 由管理角色建庫與核對結果，操作使用無 BYPASSRLS 的 `pangolin_app`，快照表啟用 FORCE RLS。使用獨立 Go 模組指向上述合併提交，未更動正式程式或資料表。

### 既有反例與回歸

保留第一包的 `TestOP`、`TestMatrix` 及 `TestOIDCBoundaries` 結果。後者每庫七個子案例，另驗證無根時 `Nested` 回 `ErrRequired`。測試中的「通過」包含刻意重現下列錯誤用法。

| 操作 | 獨立查詢或 HTTP 觀察 |
|---|---|
| 套用 [§5.3](../../design/panGOlin-framework_實作規範書.md#s-5.3) 與 [ADR22](../adr/ADR22-nested-uow-values.md) | 根內捕捉 `Required` 的模擬稽核錯誤，根增量為 0。在 `Nested` 內捕捉相同錯誤，分支增量為 0，根增量仍為 1。呼叫 `ForceRootRollback` 或分支成功後根再失敗，最終增量均為 0 |
| `unmanaged` | 分支修改共用指標後回滾，SQL 已復原。父層保存加密快照後，下一個操作仍讀到該旗標 |
| `joined-response`、`guarded` | 讓協定 Handler 加入外層交易，HTTP 測試器先收到 200 標記，外層其後回滾，資料增量為 0。先檢查 `uow.Current` 則不進入 Handler。另測頂層強制回滾只回 503，沒有成功標記。使用模擬文字，未送出真實密鑰 |

`regress.log` 記錄 UOW、HTTP、Identity、Policy、Runtime 五個套件通過。`http-unknown.log` 記錄框架 `TestNested/sqlite` 六個子案例通過，含獨立交易結果不明、錯誤合併、交易控制與根回滾。這組框架回歸僅涵蓋所列範圍。

### 補驗結果

兩版 Go 各跑一次 `TestMatrix`、`TestOperations` 和 `TestValues`，皆通過，無跳過。前兩項每版各覆蓋三庫，值物件測試不依賴資料庫。Go 1.27.5 的 `go vet .` 通過。另將第二包解至乾淨目錄，重跑 SQLite 及值物件案例通過。

| 驗證 | 實測結果 |
|---|---|
| `TestMatrix` 雙程序 | 每庫分別同時兌換一份 code 及輪替一份 Refresh，各得到一次 200 與一次 400 `invalid_grant`。Introspection 確認勝方 Access Token 隨重放處置失效。沿用加密租戶快照與兩程序屏障 |
| `effects_test.go` 必要稽核與 Outbox | 套用 Identity、Audit、Events 真實 migration。先寫 Outbox 再以空 Trace 觸發 `audit.Recorder` 拒絕，另一路先寫稽核再以相同事件 ID 重複 `Append`。兩條流程各自先兌換 code，再分別測試 code 重放、Refresh 輪替與重放。以上五個寫入點各注入兩種故障，每庫每版共 10 次故障，均為 503，內容僅有 `unavailable`，無 Location 或 Set-Cookie。密文與已提交的稽核、Outbox 筆數不變 |
| 撤銷對帳 | 撤銷回滾後原 Access Token 仍有效。測試另發無故障請求，撤銷提交後才收到 400 `invalid_grant`，Introspection 轉為 inactive。每庫本組測試共兩次 code 發行、一次輪替、兩次重放撤銷。以租戶及測試操作 ID 聯結稽核 Trace 與 Outbox 事件 ID，兩表各 5 筆、聯結 5 筆。未測 Broker 配送 |
| `TestOperations` 受管狀態 | 向 `Registry` 註冊 `ValueResource[ScopeSet]`，再建立 `NewManagedManager`。分支初讀為 `uow.Absent`。主動放棄與合併函式拒絕均保留原父值，錯誤同時符合 `ErrNestedRolledBack` 和預期原因，`RollbackStatus(parent)` 為 nil。成功分支合併新值，下一根操作仍讀初值 |
| 管理錯誤投影 | 在真實 `Commit` 成功後由測試包裝器回傳錯誤。`transport/http.WriteError` 兩案皆回 503 與 `code=UOW_COMMIT_UNKNOWN`，未輸出內部錯誤標記。根確認遺失時 `transactionCode=UOW_COMMIT_UNKNOWN`、`outcome=unknown`，無關聯項。獨立子交易確認遺失時根為 `UOW_ROLLED_BACK`、`rolled_back`，同一錯誤經 `errors.Join` 重複傳入，`relatedTransactions` 仍只有一個不同 ID 的 unknown |
| 管理對帳 | 用 revision 加一與一筆輪替稽核模擬管理寫入。每案只增加一次。以新 tenant binding、`policy.Require` 和唯讀 UOW 查核，實際寫入者的操作 ID 各命中 1 筆，已回滾的父 ID 與不存在的 ID 均為 0 筆。租戶不符及撤權後拒絕查詢。故障注入使用 `RequiresNew` 製造獨立結果，正式輪替維持單一根交易 |
| `TestValues` | `Issuer`、`ClientID`、`RedirectURI`、`ScopeSet`、`AudienceSet` 通過 `domain.Certify` 與 `Check`。拒絕含查詢的 issuer、含 fragment 或非 HTTPS 的回呼、空 ClientID、非法 Scope 字元及空集合。路徑與識別字大小寫、`%2F`／`%2f`／`/` 各有差異。集合去重且與順序無關，等價 Scope 集合雜湊一致。私有欄位的 Issuer 直接編碼為 `{}`，明示 DTO 將輸入排序去重後，五型別均可從 JSON 重建並比對相等 |

**證據界線。** 交易原型序列化單一租戶快照，故障開關與事件內容僅供測試。管理對帳使用框架錯誤輸出、記憶體授權與稽核查詢，未實作正式操作結果表、密鑰輪替 API 或瀏覽器復原流程。測試模擬提交成功但確認遺失，不代表所有 Unknown 都已提交。值物件案例涵蓋列出的輸入與轉換，尚未驗收產品解析器、資料庫 collation 或完整版本化事件。未重跑全套發布 Gate。

### 重現 UOW 補驗

兩份封存檔保留在本機框架根目錄的 `.cache/`，不納入 Git。第一包沿用其 `README.md` 的指令與原日誌，第二包包含補驗原始碼、`compose.yaml`、`go.mod`、`go.sum` 及 `verification-1.27.4.log`、`verification-1.27.5.log`。

| 檔名 | SHA-256 |
|---|---|
| `oidc-uow-e594452.zip` | `1a7ccf5f66276b5346cd5b92ace0ccad1f68d8082d320cb02894485e33580403` |
| `oidc-uow-review-e594452.zip` | `1f0e2efc201797a33740d9d881d097faa4051f0efaaa42c78367ca78d796c2f2` |

在上述合併提交的乾淨工作樹根目錄準備第二包，確認 25671、25672 連接埠與下列 Compose 專案名稱未被占用，兩版 Go、`postgres:18.7-alpine` 及 `mysql:8.4` 映像可用。核對實際引擎版本。僅使用新建隔離庫，兩包分開執行，勿指向共用資料庫。

```powershell
python -m zipfile -e .cache/oidc-uow-review-e594452.zip .cache/oidc-review
Set-Location .cache/oidc-review
docker compose -p pangolin-oidc-review-e594 up -d --wait --pull never postgres mysql
if ($LASTEXITCODE -ne 0) { throw '資料庫啟動失敗，先核對本次建立的資源' }
try {
    foreach ($v in 'go1.27.4', 'go1.27.5') {
        $env:GOTOOLCHAIN = $v
        go version
        go test -timeout=150s -count=1 -v -run '^(TestMatrix|TestValues|TestOperations)$' .
        if ($LASTEXITCODE -ne 0) { throw "驗證失敗 $v" }
    }
    go vet .
    if ($LASTEXITCODE -ne 0) { throw 'go vet 失敗' }
} finally {
    docker compose -p pangolin-oidc-review-e594 down --volumes
}
```

## 兩個獨立倉庫的 CI、Release Artifact 與 Go 安裝驗證

2026-12-20，以框架快照 `1cad79bd0de09f10e4bf6a57904abd549f05d2b3` 和前述 Vue 原型，另建 `pangolin-console`、Go 框架兩個本機 Git 倉庫。後端使用最小 `modules/oidcserver` 測試模組與框架既有的 `kernel/vfs`。Windows 使用 Git 2.56.1.windows.2、Python 3.13.5、Go 1.27.5，Linux 使用基線指定的 Go 1.27.4。兩端使用 Node.js 22.23.4、npm 10.9.9。以下版本及提交僅存在於隔離測試倉庫。

| 前端標籤 | 來源提交 | Release ZIP 的 SHA-256 |
|---|---|---|
| `v0.1.0` | `527a28d821402a4e4b6c139158d496e9b05a2191` | `665cb7fd75b3e01f6eb32d7cc80caf63643e74bb01b18b14a01181da408a466b` |
| `v0.1.1` | `d8aed9657d731ee3330caa1b9008d9087737a4de` | `ab8d922cc3d0662bf791a0bce16d4ad14fb89e52b67b45e1bd54561a4ff5ee73` |

| 驗證 | 操作與結果 |
|---|---|
| 前端建置 | Windows 和 Linux 對第一版分別執行 `npm ci --ignore-scripts`、`npm run build`。首頁、CSS、入口 JS 和延遲載入的 Clients JS 共四檔逐一同雜湊。第一版採 Linux 輸出。第二版修改標題和元件，以 Windows 重建，兩個 JS 檔名均改變 |
| 跨倉庫下載 | 前端產出兩份 `pangolin-console-oidc-<tag>.zip` 及各自的 `.zip.sha256`。後端按預選的版本、提交和摘要經回環 HTTP 下載，讀取 ZIP 內的 `assets.json` 及 `dist/`。乾淨 clone 未含 `.gitmodules` 或模式 160000 的項目，依 `console.lock.json` 重新取件後與追蹤內容相符 |
| 升級及回退 | 第二版已可下載時仍成功指定第一版。依序匯入 `v0.1.0 → v0.1.1 → v0.1.0`，每次比對完整檔案集合及位元組。回退後 Git tree 與首次匯入相同，均為 `c204f6e19f6df4b80c7a4dc4d34d9018a38c4ec9` |
| 下載失敗 | HTTP 404、竄改 ZIP、錯誤校驗檔與來源提交不符均拒絕。重新計算外層摘要後，API v2、越界路徑與缺少 Clients JS 的測試包仍被內容檢查拒絕。原 checkout 保持乾淨 |
| 內嵌 | 完全缺少成品時 `go build ./adminui` 失敗。只移除 Clients JS 時仍能編譯。清單比對分別攔下缺檔、殘留舊檔與首頁多一個位元組。復原後由消費端透過 `AdminUI.Bundle`、`fs.Sub` 和 VFS 逐檔讀取 |
| Go 發行 | HTTP 服務關閉後，`scripts/check_release_versions.py` 找到原五個 Go 子模組及 `modules/oidcserver`。缺標籤時驗證失敗。先建立六個本機子模組標籤，再建立根標籤，`--verify-tags v0.9.0-dev --local` 通過，目標為 `91bcc6af047b85d523ce7e9c925a837a59cc0c81` |
| 乾淨安裝 | Windows 以 `GOPROXY=direct` 和程序內限定的 Git URL 對應直取本機標籤，再用下載結果建立 `file://` 代理。Windows 與 `--network none` 的 Linux 容器透過該代理安裝，PATH 均無 Git 與 Node。三次都從空模組快取開始，`GOWORK=off`，消費端無 `replace`。`go mod verify` 通過，三份 `go.sum` 一致。切換 `GOPROXY=off` 後編譯並執行，三次均讀到 API v1 和四個相符的雜湊 |
| 模組封裝 | OIDC 模組 ZIP 內有 `adminui/bundle.go`、兩份 JSON 與完整四檔，無 Vue、TypeScript 或 npm 鎖檔。根模組 ZIP 不含該巢狀模組。本輪 OIDC 模組校驗值為 `h1:0ctUtzZse+sve44wibrk7pYgR/JD0zdUGcvt7pso9e0=` |

**遠端界線。** GitHub 查詢 `pangolin-framework/pangolin-console` 回傳 404，其後已由專案負責人確認尚未建庫，保留本機驗證成果。另以 `curl.exe -fsSL` 下載 [GitHub CLI v2.70.0 的公開校驗檔](https://github.com/cli/cli/releases/download/v2.70.0/gh_2.70.0_checksums.txt)，經一次重新導向取得 HTTP 200、1,950 bytes。此測試只涵蓋公開下載。本機工作由腳本串接，預選摘要由測試程式提供。未驗證實際 GitHub Actions 身分與權限、正式 Release 上傳、跨倉庫審核或公開 Go 代理及校驗資料庫。未推送、發布或部署產品。

### 重現獨立倉庫演練

本機驗證包 `.cache/oidc-console-evidence.zip` 的 SHA-256 為 `6a15269d958584f3940ec070a2ff4126396f57ce7546a627164ad29b6e2e63ce`。內含腳本、前端原型、兩版成品、鎖檔及本輪日誌，快取不隨 Git 發行。從含上述基線提交的框架根目錄，以 PowerShell 7 解壓至 `.cache` 下全新的一層子目錄。需要上述工具、npm registry 或足夠快取，以及已備妥的 `node:22.23.4-bookworm-slim` 和 `golang:1.27.4-bookworm` 映像。

```powershell
Get-FileHash .cache/oidc-console-evidence.zip -Algorithm SHA256
Expand-Archive .cache/oidc-console-evidence.zip .cache/oidc-console-replay
Set-Location .cache/oidc-console-replay
& .\ci.ps1
```

腳本在隔離的消費端執行 `go get github.com/pangolin-framework/pangolin/modules/oidcserver/adminui@v0.9.0-dev`，僅對測試模組路徑設 `GONOSUMDB`。請勿將該測試標籤或校驗例外用於正式安裝。判定以本次成功退出、`PASS independent repository CI / Go release / consumers`、新產生的 `verify.log`、`direct.log`、`proxy.log`、`linux-install.log` 為準。`results/` 保存原始結果。重跑會重建 Git 提交與 ZIP，時間戳及相關雜湊會改變，應在同一輪比對。

## 歷史驗證：Git Submodule 舊方案

此節保留 2026-12-19 的舊實驗。現行交付方式以「兩個獨立倉庫的 CI、Release Artifact 與 Go 安裝驗證」為準。

2026-12-19，沿用 `1cad79bd0de09f10e4bf6a57904abd549f05d2b3` 的原始碼快照與上節 Vue 原型。隔離目錄內另建兩個 Git 倉庫及一份乾淨 checkout，執行本機 `ci.ps1`。Windows 使用 Git 2.56.1.windows.2、Python 3.13.5、Go 1.27.4。Linux 使用既有的 `node:22.23.4-bookworm-slim` 和 `golang:1.27.4-bookworm` 一次性容器。兩端 Node.js 22.23.4、npm 10.9.9，前端版本見上節。

**演練身分。** 本次完整重跑時，Vue 的 gitlink 為 `e44c2db86f9469237e7d43a3650020791be12520`，另有較新的分支提交 `298d79cdbfc45f69497ad255a3b6bdeb75885ef8`。模擬父倉庫的標籤落在 `2bac717ee229adc94238596432f7744373f7bf82`。此處的 `v0.9.0-dev` 只存在於本機測試倉庫，沒有向正式來源打標籤或發版。重跑時新倉庫提交時間不同，提交識別及含 gitlink 的模組雜湊會改變，應在同一輪中對帳。

| 情境 | 驗證結果 |
|---|---|
| 子倉庫選版 | 父倉庫以 160000 模式記錄 `frontend/admin`。一般 clone 未取子倉庫時檢查拒絕，尚無預建檔案時 Go 編譯也回報沒有符合的檔案。子分支前進後執行 `submodule update --init --recursive` 仍取得固定提交。人為切到較新提交時拒絕，再同步後恢復 |
| 兩平台建置 | Windows 從父倉庫固定的子模組建置，Linux 從另一份 checkout 的子模組唯讀複製原始碼到空目錄。各執行 `npm ci --ignore-scripts --no-audit --no-fund` 及 `npm run build`。兩端首頁、CSS、主 JS、延遲載入 JS 共四檔的路徑與 SHA-256 全部相同。產物以 `-text` 追蹤，重新 checkout 後仍相同 |
| 失敗注入 | 分別修改首頁一個位元組、加入舊 JS、移除 Clients JS，三次皆由清單比對拒絕。移除 Clients JS 後 `go build ./adminui` 仍成功。回復後核對 Git 已追蹤檔案、清單與 Linux 重建結果一致 |
| 快取邊界 | `cachecheck.py` 只改動子倉庫 checkout。`compute_scope_hashes` 的 `tree_sha` 改變，`go_hash` 不變。以 gitlink 對照實際 HEAD 可檢出，測完還原 |
| 發行盤點 | 測試倉庫的 `scripts/check_release_versions.py` 通過開發版一致性檢查，動態發現原五個 Go 子模組加 `modules/oidcserver`。Vue gitlink 未列入。缺少標籤時 `--verify-tags --local --rev HEAD` 拒絕。按路徑建立六個 annotated tag 後再建立根標籤，`--verify-tags v0.9.0-dev --local` 通過 |
| Git 直連安裝 | 在新的消費端與空快取內，以 `GOPROXY=direct`、程序限定的 Git URL 對應及僅允許 file 傳輸，從本機 Git 取得 `github.com/pangolin-framework/pangolin/modules/oidcserver/adminui@v0.9.0-dev`。未設消費端 replace，`go mod download -json` 回報根與子模組的來源提交均等於標籤目標 |
| 模組 ZIP | Go 自行產生的 OIDC ZIP 共九檔，包含 LICENSE、go.mod、契約、嵌入程式、清單與四份前端資產。逐檔核對資產，無 Vue、TypeScript 或 npm 鎖檔。根 ZIP 不含 `frontend/admin/` 的內容，也未重複收錄巢狀 OIDC 模組 |
| 代理與離線執行 | 把 Go 下載的 `.info`、`.mod`、`.zip` 及版本清單放入 `file://` 代理。Windows 新消費端與關閉網路的 Linux 容器皆使用空快取，PATH 不提供 Git 或 Node。`go get`、`go mod verify` 通過，兩者的 `go.sum` 與直連版本一致。切成 `GOPROXY=off` 後以 `go build -mod=readonly -trimpath` 編譯，執行檔依 `AdminUI.Bundle` 遍歷內嵌檔案，四個雜湊全部符合 |

**限制。** 使用真實 Go 工具、框架 `kernel/vfs` 及最小 OIDC 契約和嵌入實作。測試模組的 `go test ./...` 只編譯，資產正確性由獨立消費端驗證。這是本機 CI 演練，未執行 GitHub 託管工作、跨私有倉庫憑證、正式版發行或公開代理傳播。只為本機測試路徑設定 `GONOSUMDB`，不適用正式發布。正式的 [CI](../../.github/workflows/ci.yml) 和[發布工作](../../.github/workflows/release.yml)尚未新增前端步驟。模組標籤規則見 [Go Modules Reference](https://go.dev/ref/mod#vcs-version)，嵌入規則見 [embed](https://pkg.go.dev/embed)。

### 重現發布與安裝演練

本機驗證包 `.cache/oidc-publish-evidence.zip` 的 SHA-256 為 `cfeb9dfa421f96f37837fdacfc889932184c8f601ae4f21f3be186cda5cedfd7`。內含驗證腳本、原始 Vue 驗證包、範例、清單、兩份 `go.sum` 與執行日誌。快取不隨 Git 發布。須在含上述來源提交的工作區，使用 PowerShell 7、可啟動子模組命令的 Git、上述工具與已備妥的 Docker 映像。npm 建置需要 registry 或既有快取。從根目錄開始，解壓目錄須為全新且直接位於 `.cache` 下。

```powershell
Get-FileHash .cache/oidc-publish-evidence.zip -Algorithm SHA256
Expand-Archive .cache/oidc-publish-evidence.zip .cache/oidc-publish-local
Set-Location .cache/oidc-publish-local
& .\ci.ps1
python -B cachecheck.py
```

判定以本次命令成功退出、輸出 `PASS submodule CI / Go release / consumers` 及快取負測拒絕錯誤提交為準。以 `run.log`、`verify.log`、`direct.log`、`proxy.log`、`linux-install.log`、`cachecheck.log` 和 `expected-assets.json` 對照封存結果。不要把解壓時已有的成功日誌視為本次重跑結果。

## 協定與三庫原型重現

隨本次工作附本機驗證包 `.cache/oidc-op-probe/oidc-evidence.zip`，SHA-256 為 `a6968ac61626c10d9332692fb990892525d510269d055ab2935ba50bfd54d222`。快取未納入 Git，跨機重現須一併保留該包。內含兩份 Go 測試、fixture、獨立 go.mod／go.sum、Compose、Python 驅動、結果與映像摘要。只在一次性環境使用，測試憑證與本機 TLS 設定不能部署。以下操作由相同來源根目錄開始，將包解開到空的 `.cache/oidc-replay/`。

```powershell
Set-Location .cache/oidc-replay
docker compose -p pangolin-oidc-eval up -d --wait postgres mysql
go test -count=1 -v -run '^TestOP$' .
go test -timeout=120s -count=3 -v -run '^TestMatrix$' .
$env:GOTOOLCHAIN = 'go1.27.5'
go test -count=1 -timeout=120s -v .
govulncheck -test .
Remove-Item Env:GOTOOLCHAIN
```

完整平台回歸另外使用專用 MySQL 資料庫 `eval_authority`，限測試帳號 `probe` 在該庫建表與遷移。從根目錄執行，清空 `PANGOLIN_TEST_POSTGRES_DSN`、`PANGOLIN_TEST_PG_DSN`，將 `PANGOLIN_M1_ADMIN_DSN` 設為隔離容器 25671 的 probe 管理連線，讓測試另建 PostgreSQL 暫存庫。將 `PANGOLIN_TEST_MYSQL_DSN` 設為 25672 的 eval_authority 連線並開啟 parseTime 和 multiStatements。執行 `go test -count=1 -tags=integration -v -run '^TestRealThreeDatabasesFullPlatformPortability$' ./tests/portability`。測試會清除測試表，絕不可指向共用庫。

官方檢查回到解壓目錄執行。確認本機 28443 服務就緒後再跑 Python。用戶端只在這個回環測試環境略過自簽憑證驗證。[官方套件](https://openid.net/certification/about-conformance-suite/) 的測試金鑰取自其發行標籤。

```powershell
git clone --depth 1 --branch release-v5.3.5 https://gitlab.com/openid/conformance-suite.git oidf
$env:GOOS = 'linux'
$env:GOARCH = 'amd64'
$env:CGO_ENABLED = '0'
go build -o oidfprobe2 ./fixture
Remove-Item Env:GOOS,Env:GOARCH,Env:CGO_ENABLED
docker compose -p pangolin-oidc-eval up -d nginx oidcc-provider
python check.py
python logout.py
docker compose -p pangolin-oidc-eval down --volumes
```

判定以兩份輸出的 `FINISHED PASSED` 和模組名稱為準。原始失敗、轉接後結果分見 `oidf-original.json`、`oidf-result.json`。三庫結果見 `final.log` 和 `final-1.27.5.log`，故障注入刻意產生 UOW_ROLLED_BACK。重現後僅清理本次建立且確認無人使用的映像。
