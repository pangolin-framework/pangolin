# OIDC Server 開發中實測

第一階段從 `408ff91` 開始，提交於 `codex/oidc-provider-assessment` 的 `551c01e9`。第二階段使用該提交上的本機工作樹。下方分別記錄各階段的適用範圍。[技術驗證](oidcserver-feasibility.md)的原型結果不計入產品測試。

## 重現

1. 依[模組 README](../../modules/oidcserver/README.md)設定拋棄式資料庫與四項環境變數。PostgreSQL 以遷移及應用兩組連線執行，OP Store 使用 `pangolin_app`。測試會套用 Identity、Identity OIDC、Audit、Events 及 OIDC Server 遷移。
2. 從 `modules/oidcserver` 執行 `go test -count=1 -coverpkg=./... -coverprofile=op.cover -v ./...` 和 `go vet ./...`。確認 `TestUC_OP_01_ProviderLifecycle/sqlite`、`TestServerDatabases/postgres`、`TestServerDatabases/mysql` 都是 PASS。未設定 `OIDC_TEST_THREE=1` 時跳過後兩者。
3. 根目錄執行 `go test -count=1 ./modules/identity ./tools/archguard ./internal/scaffold`。契約、版本、框架範本及驗收目錄另用倉庫現有的靜態檢查。

## 實測邊界

Windows amd64、Go 1.27.5、go-oidc v0.25.0、PostgreSQL 18.7、MySQL 8.4.13、SQLite 3.54.1。三庫皆通過下列整合流程。UI 契約與故障測試另由 Go 測試執行。

| 案例 | 實際檢查 |
|---|---|
| OP-A01、OP-A02 | [HTTPS 整合測試](../../modules/oidcserver/integration_test.go)以獨立 RP 驗證 Discovery、簽章、nonce、Claim、UserInfo、公開及機密 Client 的 S256 與服務授權。驗證 HTML 表單來源政策、JSON 登入、MFA 復原碼、同意拒絕、登入 Session 與登出提示綁定。另驗[預設、覆寫及替換 UI](../../modules/oidcserver/interactionui/ui_test.go)。 |
| OP-A03 | 同程序兩個 Server、兩個連線池與兩個 UOW Manager 同步競爭 code 及 Refresh，各一筆成功、一筆 `invalid_grant`，重放後檢查家族失效。注入必要稽核及 Claim 解析失敗，確認沒有發出成功回應。 |
| OP-A04 | 管理端測試使用隔離的驗證回呼。涵蓋資源授權、跨租戶拒絕、Client 修改、啟停、一次性密鑰、版本衝突、撤銷及 API 關閉時的 404。真實提交後注入確認遺失，回 503 及 `UOW_COMMIT_UNKNOWN`，透過 `operationId` 查到版本 3，無密鑰及內部錯誤。 |
| OP-A05 | [混合登入](../../modules/oidcserver/bridge_test.go)用 Root DI 替換 Session 與驗證來源。宿主 Session 可直接進入同意，撤銷後重登。驗 `prompt=none`、`prompt=login`、`max_age=0`、權威不可用。既有 Identity OIDC Service 對本機 HTTPS 測試 IdP 執行 Discovery、PKCE、nonce 與驗簽，未綁定、不同瀏覽器或重放被拒絕。成功後驗本機 issuer 與 subject。 |
| OP-A06、OP-A07 | [官方 MCP Go SDK v1.9.1](../../modules/oidcserver/mcp_test.go)以 Streamable HTTP 執行探索、DCR、S256、登入同意、Token 交換及 `whoami`。錯 resource 被拒、撤權後 403、Refresh 重放後新 Token 失效。另驗停用註冊時不公告端點、獨立 OIDC 註冊、非法回呼、越權 Scope 及額度上限。 |

合併同一份 `-coverpkg=./...` 的 statement block，以來源位置去重並取命中聯集。模組合計 1187/1312（90.47%），主套件 1062/1176，database 72/79，interactionui 42/46，upstreamoidc 11/11。此數值只涵蓋 OIDC 子模組，不能代替全框架覆蓋率閘門。

## 第二階段實測

| 範圍 | 重現方式及觀察 |
|---|---|
| 既有 JWT 獨立部署 | [TestStandaloneJWTContinuity](../../modules/identity/database/jwt_compat_test.go) 在獨立程序使用 OIDC Server 加入前的 `408ff91` 程式碼，僅套用 Identity 的 SQLite 遷移並以 Ed25519 簽發 JWT。新版使用相同金鑰、Issuer、Audience 及資料庫，驗證舊 JWT、輪替舊 Refresh、驗證新 JWT，撤銷 Session 後兩枚 JWT 都被拒絕。測試用金鑰與憑證透過匿名管線傳送。 |
| 共存與隔離 | 三庫的 [exerciseProvider](../../modules/oidcserver/integration_test.go) 在建立 OP 金鑰前以 HS256 簽發既有 Identity JWT。OP 上線及專屬 RS256 金鑰輪替後，原金鑰 ID 不變，舊 JWT 仍能驗證、續期和撤銷。原驗證器拒絕 OP Access Token 及 ID Token。OP UserInfo 與 Introspection 拒絕原 JWT。[故障注入](../../modules/oidcserver/boundary_test.go)涵蓋替換 KeyRing 回錯用途、跨租戶輪替金鑰、清單失敗或過期。 |
| 授權資料升級與併發 | 以 `551c01e9` 的正式程式碼和目前的[測試程序](../../modules/oidcserver/process_test.go)發出授權碼並兌換。新版在三庫讀取舊 grant，確認可用、輪替 Refresh，再重放舊值，後繼 Token 失效。另一組由兩個新版 OS 程序同步競爭授權碼及 Refresh。各一次 200、一次 400，並確認整個家族失效。資料表沿用遷移 4940001。 |
| 交易及清理 | 真實 Commit 後遺失確認，使用原管理者及操作 ID 對帳。另在輪替密鑰時注入獨立的唯讀交易遺失確認，回 503，根為 `rolled_back`，子操作為 `unknown`，ID 不同，兩者皆查無成功紀錄，Client 維持原 revision。三庫的[清理案例](../../modules/oidcserver/lifecycle_test.go)使用可控時鐘測試跨頁、版本衝突、取消、保留期限、舊記錄、相依資料與損壞列整頁回滾。 |
| 角色與 owner | [owner_test.go](../../modules/oidcserver/owner_test.go) 以框架 `GrantAuthorizer`、`MemoryGrantStore` 和替換的 `MembershipChecker` 在三庫 OP 上驗證。使用者有兩個組織的角色，ID Token 只含指定 owner 的角色。拒絕會員來源故障、空版本、退出再加入、治理拒絕、User deny 和角色移除後的 Refresh。未接實際 Organization Store。 |
| 管理契約與稽核 | [管理 API](../../modules/oidcserver/admin.v1.openapi.json) 共 19 條路徑、21 個操作。`TestAdminSchema` 檢查方法及路徑，`python -m openapi_spec_validator modules/oidcserver/admin.v1.openapi.json` 通過。Audit Manager 讀取 `extra_properties`，只有基礎 Audit 遷移時查詢失敗。依序套用 Audit 與 Audit Chain 後，三庫驗證動作、時間、資源摘要、操作人及結果過濾。另驗跨租戶回傳、單筆拒絕、讀取故障與敏感欄位遮罩。 |
| 瀏覽器 | 將 `OIDC_PLAYWRIGHT` 設為 `playwright-core@1.66.1` 的 `index.mjs` 絕對路徑，使用 Node 22.23.4 和本機 Chrome，執行 `go -C modules/oidcserver test -count=1 -run TestBrowserMatrix -v .`。內建、單頁覆寫、整套替換、Headless 分別搭配管理 API 開關共八組。HTML 關閉 JavaScript，Headless 使用同一瀏覽器情境的 API。每組驗兩個 RP 回呼與兌碼。內建和 Headless 另驗復原碼首次與分步送驗。HTML 驗拒絕、登出及錯誤頁。Chrome 原先因 CSP 阻擋同源表單後的跨站 303。保留 `form-action 'self'`，將導覽型回應改為提交後的無腳本頁面後通過。 |
| OpenID 官方探索 | 本機 Conformance Suite `release-v5.3.5` 的 Config OP 起初警告缺少 `claims_supported`。加入 `WithClaims` 後，`oidcc-discovery-endpoint-verification` 及 `oidcc-rp-initiated-logout-discovery-endpoint-verification` 均為 `FINISHED PASSED`。實際對象是 [TestDiscoveryFixture](../../modules/oidcserver/browser_test.go) 掛載的本版 Server。只執行上述兩個模組。 |

### 重現歷史相容性

以下從根目錄執行。使用全新的測試目錄，先備妥 Go 相依套件。只對信任的測試程式設定兩個 binary 環境變數。未指定舊版執行檔時，JWT 案例只驗同版重啟，OP 案例只驗同版多程序。三庫設定沿用上方 README。

```powershell
$env:GOWORK = 'off'
$env:GOPROXY = 'off'
go list -deps ./modules/identity ./modules/identity/http ./security/authn ./security/identity
go test -count=1 ./modules/identity ./modules/identity/database ./modules/identity/http ./security/authn ./security/identity
foreach ($rev in '408ff91','551c01e9') {
    New-Item -ItemType Directory -Path ".cache/$rev"
    git archive --format=tar --output=".cache/$rev.tar" $rev -- go.mod go.sum application domain events internal kernel modules observability persistence platform security tenancy transport
    tar -xf ".cache/$rev.tar" -C ".cache/$rev"
}
Copy-Item modules/identity/database/jwt_compat_test.go .cache/408ff91/modules/identity/database/
go -C .cache/408ff91 test -c -o ../jwt-origin.exe ./modules/identity/database
$env:PANGOLIN_TEST_JWT_BINARY = (Resolve-Path .cache/jwt-origin.exe).Path
go test -count=1 -v -run TestStandaloneJWTContinuity ./modules/identity/database
Copy-Item modules/oidcserver/process_test.go .cache/551c01e9/modules/oidcserver/
go -C .cache/551c01e9/modules/oidcserver test -c -o ../../../op-previous.exe .
$env:OIDC_PREVIOUS_TEST_BINARY = (Resolve-Path .cache/op-previous.exe).Path
go -C modules/oidcserver test -count=1 -coverpkg=./... -coverprofile=../../.cache/op2.cover -v ./...
```

Windows 的 `go list -deps` 列出 285 個正式相依套件，未包含 OIDC Server、Identity OIDC、go-oidc 或 MCP SDK。五個既有套件離線測試通過。三庫紀錄應各有一筆 `previous grant rotation and replay passed`。加入前述瀏覽器設定的 Windows 測試合併後為 1437/1557（92.29%）。主套件 1292/1400、database 79/87、interactionui 55/59、upstreamoidc 11/11。這是子模組數值。

Linux 使用 `golang:1.27.4-bookworm` 及 `go mod vendor` 產物，於隔離測試網路指定相同三庫，執行 `go test -mod=vendor -race -count=1 -timeout=220s -v ./...`。另在同環境用 `go test -race -mod=vendor -c -o /out/oidfprobe2 .` 建立官方套件目標。沿用[既有重現步驟](oidcserver-feasibility.md)的 Compose、憑證、`check.py` 與 `logout.py`，將測試 binary 掛載至 `/oidfprobe`，加入 `/tmp` 的 tmpfs、`OIDC_DISCOVERY_FIXTURE=1`，啟動命令改為 `/oidfprobe -test.run=TestDiscoveryFixture -test.timeout=0`。

本機執行 `go vet`、`go mod tidy -diff`，Cookie 邊界 Fuzz 10 秒通過。驗證工具 137 項通過。三語網站 `npm.cmd --prefix docs/site run build` 通過 2,532 頁、215,313 個內部連結、36 個搜尋索引及 267 份 Markdown 鏡像。

## 第三階段集中驗收

基線為 `codex/oidc-provider-assessment` 的 `61075c0` 加本次工作樹。版本 `0.9.0-dev`。Windows Go 1.27.5 與 Linux Go 1.27.4 使用相同 OIDC 子模組 51 個檔案，逐檔比對相同。Linux vendor 內的 Organization Store 也與工作樹相同。本次未推送，尚無同一提交的遠端驗收證據。

**結論為本機功能回歸通過，完整協定驗收未通過。** 下表列出本機已測邊界。正式交付狀態維持開發中，未取得 OpenID 認證。既有 JWT 可獨立部署。未建置管理後台 `pangolin-console`。

| 驗收項目 | 本機結果與限制 |
|---|---|
| OP-A01 租戶、金鑰、JWT | 角色分離、服務授權、JWT 與 OP 互拒、輪替與撤鑰通過。移除舊鑰後 JWKS 只回傳現行公鑰，撤銷最後一把可用鑰時回 503，恢復後回 200。既有 Identity 的離線依賴計數 285，無 OP、Identity OIDC、go-oidc 或 MCP SDK。歷史 JWT 二進位互通沿用第二階段。 |
| OP-A02 互動及撤權 | 真實 Organization 成員資料、兩組 DB 連線、獨立 OP 與持久化 OP KeyRing 通過三庫。A 發碼 B 兌換，移除會員後舊 Refresh 失效，重加亦不恢復。退會重加、同意前撤回 Session、換成同帳號其他 Session 或其他租戶 Cookie 均未發碼。重新授權成功。組織權限採記憶體 GrantStore，組織管理使用測試政策，未涵蓋實際宿主治理。 |
| OP-A03 交易及故障 | 三庫驗證 code 和 Refresh 的跨程序競爭、必要稽核故障、Unknown 對帳。新增同交易寫入真實 Outbox 後的 Required 失敗、Nested 強制根回滾和追加失敗。失敗時客戶端版本與 Outbox 均未改變。成功時兩者均提交。提交後回應寫入失敗，舊版本重送回 409，沒有再次交付秘密。另驗清理與換碼同時起跑，未強制指定資料庫內部鎖順序。 |
| OP-A04 管理 API | 沿用掛載開關、角色、版本、密鑰、操作對帳與稽核查詢測試。新增回應中斷案例。管理 UI 留在 Roadmap。 |
| OP-A05 登入 DI | Windows Chrome 八組通過。MFA 復原碼再次登入被拒。獨立安全日誌記錄登入失敗、拒絕同意和 Refresh 重播，檢查未包含受測密碼、復原碼、Client Secret 和 Refresh Token。實際 Keycloak 26.4.7 經 HTTPS 表單登入，重建 OP 實例後接續原互動，由本機 OP 兌碼，回呼重播回 403。該案例使用 SQLite 及共用記憶體 KeyRing。另在三庫驗證共享 StateStore 的單次競爭、禁止覆寫、Ticket 預覽與取用、租戶及交易限制與過期清理。 |
| OP-A06 MCP | Go SDK 完成授權及受保護工具呼叫。三庫另以 Node.js 獨立程序使用 `@modelcontextprotocol/sdk@1.32.3` 連線呼叫 `whoami`，信任測試 TLS 憑證。Node 程序透過 stdin 接收 Go 取得的短效憑證，未測其自行登入。未對 PreviewHub 部署執行驗收。 |
| OP-A07 DCR | Go SDK 驗證動態註冊、S256、指定資源、授權、撤權、刷新與重播。沿用註冊準入、額度、回呼、Scope 和 grant 限制測試。 |

### 驗收中修正的跨節點問題

三庫初次均在另一節點兌碼時收到 `invalid_grant`。增加直接斷言後重現同一成員快照在不同 Store 取得不同版本。原因是 `CheckMembership` 原先使用各程序的簽署金鑰。現在以相同快照的 SHA-256 摘要作為版本比對值，`Resolve` 與 `verify` 繼續使用程序內的簽章。版本字串不授予權限。部署時既有舊格式的組織授權會因版本不符而需要重新授權，勿混用兩種版本來判定同一筆授權。已同步 CLI 範本與 manifest。

### 金鑰快取及上游狀態

實測先前已快取公鑰的 go-oidc RP 在撤銷且 JWKS 故障時仍能驗證舊 ID Token。每次建立新 RemoteKeySet 的驗證端在故障與復原後都拒絕該 Token。OP 回傳 `Cache-Control: no-store`。若部署要求即時撤銷，需同步失效 RP 快取或採每次取鑰並在故障時拒絕的策略。未證明任意第三方 RP 有固定快取上限。

多節點外部登入需明確設定 `upstreamoidc.NewStateStore`，使用相同租戶的加密 OP Store。Identity OIDC 預設記憶體模式仍只適合單實例。範例見 [Keycloak 測試](../../modules/oidcserver/keycloak_test.go) 與 [跨節點測試](../../modules/oidcserver/authority_test.go)。獨立安全事件需將 `audit.NewSecurityLog` 的結果傳入 `Config.SecurityLog`，本次以記憶體接收器驗證內容，未驗證宿主的持久化日誌及告警服務。

### 重跑與證據

沿用第二階段三庫環境、Go 工具鏈及 Chrome 設定。使用一次性空庫，PostgreSQL 18.7、MySQL 8.4.13、SQLite 3.54.1。匯入 [Keycloak 測試 Realm](../../modules/oidcserver/testdata/keycloak-realm.json) 至隔離的 Keycloak，使用 `https://127.0.0.1:28447` 及僅供測試的 IP SAN 憑證。設定 `OIDC_TEST_KEYCLOAK_CA` 為該 PEM 的絕對路徑。安裝上述 Node SDK 至暫存目錄並將 `OIDC_TEST_MCP_SDK` 指向其套件根目錄。只在本機隔離測試環境使用固定測試帳密。

```powershell
$env:OIDC_TEST_THREE = '1'
go -C modules/oidcserver test -count=1 -timeout=300s -coverpkg=./... -coverprofile=../../.cache/op-gate.cover -v ./...
go -C modules/oidcserver vet ./...
go -C modules/oidcserver mod tidy -diff
go -C modules/oidcserver test -run '^$' -fuzz '^FuzzOPRequestBoundaries$' -fuzztime=10s -parallel=2 .
python scripts/template_bundle.py --check
python scripts/contracts.py check
python scripts/release_manifest.py --check
python -m unittest discover -v -s tests/verification -p 'test_*.py'
npm.cmd --prefix docs/site run build
```

Windows 以相同檔案及 statement block 取聯集，分別為主套件 1313/1416、database 79/87、interactionui 55/59、upstreamoidc 53/57，合計 1500/1619（92.65%）。此數值限 OIDC 子模組。Linux 使用 `golang:1.27.4-bookworm` 與離線 vendor，三庫 `go test -mod=vendor -count=1 -race -v -timeout=300s ./...` 通過。Keycloak、Node MCP 與 Chrome 由 Windows 負責，Linux 的 Keycloak 測試明示跳過。未重跑歷史二進位案例。

Go vet、模組依賴差異、Identity、Organization、API Key、UOW、ArchGuard 回歸通過。Fuzz 10 秒 46,310 次。Python 首次檢出 CLI 範本不同步，更新後 137 項全數通過。三語文件建置通過 2,532 頁、215,313 個內部連結、36 個搜尋索引及 267 份 Markdown 鏡像。既有框架契約計數仍是 104 群、602 子測，不能視為 OP-A01 至 OP-A07 已納入正式遠端 Gate。

### OpenID Conformance Suite 各項結果

沿用 [技術驗證紀錄](oidcserver-feasibility.md) 的本機 `release-v5.3.5` 環境。以 `TestDiscoveryFixture`、`OIDC_DISCOVERY_FIXTURE=1`、`OIDC_BASIC_SECRET_FILE=/tmp/secret` 在隔離網路掛載服務，測試客戶端密鑰保存在容器 tmpfs。選用 static client、discovery、code。Alias 為 `pangolingate`。本機程式代為送出登入、同意和回呼頁要求的 fragment POST，未改寫授權參數。只將 HTTP 客戶端導向本機測試網路。執行編號為 Config `5hedVLYIoyvFU`、Basic `cDUacg5BLlA2c`、RP 登出 `dxXY7gwz5Wwqk`。

47 項中 4 項由工具標示 PASSED，含 1 項仍要求人工審閱。35 項失敗、6 項由套件跳過、2 項停在人工審閱。35 項失敗的初始授權要求均未帶 `code_challenge`，均收到 `invalid_request`。其中 34 項提前中斷，另 1 項 `prompt=none` 收到非預期錯誤碼。帶 S256 的正向案例完成換碼。這些結果無法證明其他參數均相容，亦無法用來宣稱官方登出流程已通過。六項跳過涉及未宣告的 Scope。兩項待審閱的 redirect URI 測試都收到 HTTP 400。保留強制 S256 與既有功能邊界。

| 官方模組 | 套件狀態及結果 | 觀察 |
|---|---|---|
| `oidcc-discovery-endpoint-verification` | FINISHED / PASSED | 通過 |
| `oidcc-server` | INTERRUPTED / FAILED | 授權中斷 |
| `oidcc-response-type-missing` | FINISHED / PASSED | 通過，附人工審閱要求 |
| `oidcc-userinfo-get` | INTERRUPTED / FAILED | 授權中斷 |
| `oidcc-userinfo-post-header` | INTERRUPTED / FAILED | 授權中斷 |
| `oidcc-userinfo-post-body` | INTERRUPTED / FAILED | 授權中斷 |
| `oidcc-ensure-request-without-nonce-succeeds-for-code-flow` | INTERRUPTED / FAILED | 授權中斷 |
| `oidcc-scope-profile` | FINISHED / SKIPPED | 套件跳過，Scope 未宣告 |
| `oidcc-scope-email` | FINISHED / SKIPPED | 套件跳過，Scope 未宣告 |
| `oidcc-scope-address` | FINISHED / SKIPPED | 套件跳過，Scope 未宣告 |
| `oidcc-scope-phone` | FINISHED / SKIPPED | 套件跳過，Scope 未宣告 |
| `oidcc-scope-all` | FINISHED / SKIPPED | 套件跳過，Scope 未宣告 |
| `oidcc-alternate-happy-flow` | FINISHED / SKIPPED | 套件跳過，Scope 未宣告 |
| `oidcc-display-page` | INTERRUPTED / FAILED | 授權中斷 |
| `oidcc-display-popup` | INTERRUPTED / FAILED | 授權中斷 |
| `oidcc-prompt-login` | INTERRUPTED / FAILED | 授權中斷 |
| `oidcc-prompt-none-not-logged-in` | FINISHED / FAILED | 預期錯誤碼不符 |
| `oidcc-prompt-none-logged-in` | INTERRUPTED / FAILED | 授權中斷 |
| `oidcc-max-age-1` | INTERRUPTED / FAILED | 授權中斷 |
| `oidcc-max-age-10000` | INTERRUPTED / FAILED | 授權中斷 |
| `oidcc-ensure-request-with-unknown-parameter-succeeds` | INTERRUPTED / FAILED | 授權中斷 |
| `oidcc-id-token-hint` | INTERRUPTED / FAILED | 授權中斷 |
| `oidcc-login-hint` | INTERRUPTED / FAILED | 授權中斷 |
| `oidcc-ui-locales` | INTERRUPTED / FAILED | 授權中斷 |
| `oidcc-claims-locales` | INTERRUPTED / FAILED | 授權中斷 |
| `oidcc-ensure-request-with-acr-values-succeeds` | INTERRUPTED / FAILED | 授權中斷 |
| `oidcc-codereuse` | INTERRUPTED / FAILED | 授權中斷 |
| `oidcc-codereuse-30seconds` | INTERRUPTED / FAILED | 授權中斷 |
| `oidcc-ensure-registered-redirect-uri` | WAITING / — | HTTP 400，待人工審閱 |
| `oidcc-ensure-post-request-succeeds` | INTERRUPTED / FAILED | 授權中斷 |
| `oidcc-server-client-secret-post` | INTERRUPTED / FAILED | 授權中斷 |
| `oidcc-unsigned-request-object-supported-correctly-or-rejected-as-unsupported` | INTERRUPTED / FAILED | 授權中斷 |
| `oidcc-claims-essential` | INTERRUPTED / FAILED | 授權中斷 |
| `oidcc-ensure-request-object-with-redirect-uri` | WAITING / — | HTTP 400，待人工審閱 |
| `oidcc-refresh-token` | INTERRUPTED / FAILED | 授權中斷 |
| `oidcc-ensure-request-with-valid-pkce-succeeds` | FINISHED / PASSED | 通過 |
| `oidcc-rp-initiated-logout-discovery-endpoint-verification` | FINISHED / PASSED | 通過 |
| `oidcc-rp-initiated-logout` | INTERRUPTED / FAILED | 授權中斷 |
| `oidcc-rp-initiated-logout-bad-post-logout-redirect-uri` | INTERRUPTED / FAILED | 授權中斷 |
| `oidcc-rp-initiated-logout-modified-id-token-hint` | INTERRUPTED / FAILED | 授權中斷 |
| `oidcc-rp-initiated-logout-no-id-token-hint` | INTERRUPTED / FAILED | 授權中斷 |
| `oidcc-rp-initiated-logout-no-params` | INTERRUPTED / FAILED | 授權中斷 |
| `oidcc-rp-initiated-logout-no-post-logout-redirect-uri` | INTERRUPTED / FAILED | 授權中斷 |
| `oidcc-rp-initiated-logout-no-state` | INTERRUPTED / FAILED | 授權中斷 |
| `oidcc-rp-initiated-logout-only-state` | INTERRUPTED / FAILED | 授權中斷 |
| `oidcc-rp-initiated-logout-query-added-to-post-logout-redirect-uri` | INTERRUPTED / FAILED | 授權中斷 |
| `oidcc-rp-initiated-logout-bad-id-token-hint` | INTERRUPTED / FAILED | 授權中斷 |

### 本機封存

`.cache/op-acceptance.zip` 的 SHA-256 為 `f0391a4e0141f5916378c19e21ed65bca3fc734d745185872344213005dd9f3c`。本機忽略檔，包含 52 個測試來源檔的摘要、三份官方模組日誌、Go coverage、各項回歸日誌與本機套件操作腳本。已核對 47 個模組名稱和結果與上表一致。最終模板、契約與版本檢查通過，`GOWORK=off`、`GOPROXY=off` 下的五個 JWT 相關套件及 `internal/scaffold` 測試通過。

重跑官方測試時，使用先前可行性演練的隔離 Compose 環境，專案名 `pangolin-oidc-61075c0`，套用 `op-fixture.yaml` 與 `op-basic.yaml` 並掛載本次 Linux 測試程式。僅在此本機隔離環境使用該腳本。從封存內的 `oidc-review` 目錄，將 `GATE_PROFILE` 分別設為 `config`、`basic`、`rp-initiated-logout` 後執行 `python oidrun.py`。以每一列的狀態與結果判讀，腳本正常結束只表示完成呼叫。

### 仍未完成的外部驗收

正式 OpenID 認證、實際 PreviewHub 整合、宿主正式治理政策與金鑰快取策略、同提交 GitHub Actions 全倉 Gate、正式版升級與公開安裝尚無完整證據。未建前端倉庫，跨倉庫 CI 與 Release 相關項目維持原 Roadmap 範圍。
