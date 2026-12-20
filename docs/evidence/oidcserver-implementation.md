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

## 尚未涵蓋

上述測試不代表正式 OpenID 認證、正式版升級、實際第三方 IdP、外部 MCP 用戶端、完整組織資料庫組裝或遠端發布 Gate 已通過。跨程序測試只共用本機測試金鑰和資料庫，外部登入仍須部署共用 StateStore。未建置或發布 `pangolin-console`，未推送。
