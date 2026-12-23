# OIDC Server 開發中實測

第一階段從 `408ff91` 開始，提交於 `codex/oidc-provider-assessment` 的 `551c01e9`。第二階段使用該提交上的本機工作樹。下方分別記錄各階段的適用範圍。[技術驗證](oidcserver-feasibility.md)的原型結果不計入產品測試。

## Headless 互動與宿主範例

在 `52bcd32` 的工作樹移除 OIDC Server 的呈現契約。以下舊紀錄中的 UI 與 DI 組裝僅適用於當時版本。

- 在框架根目錄執行 `go -C modules/oidcserver test -count=1 -v ./...` 與 `go -C modules/oidcserver vet ./...` 通過。含 SQLite 與要求 HTML 仍回傳 JSON 的案例。本次未配置 PostgreSQL、MySQL 及 Keycloak，兩個外部整合測試跳過。
- 依[服務掛載](../site/content/security/auth-modules/oidcserver/host.md)及[最小登入 UI](../site/content/security/auth-modules/oidcserver/login.md)將文件中的 `login.go` 加入宿主，三語範例均可編譯。以同一宿主執行[快速開始](../site/content/security/auth-modules/oidcserver/quickstart.md)的命令列流程，完成換碼並比對 UserInfo 的 `sub`。Chrome 停用 JavaScript，以新登入分別同意與拒絕，核對回呼的授權碼及 `access_denied`。此瀏覽器實測未涵蓋 MFA 與外部登入。

## MFA 調整後的後端補驗

在 `codex/oidc-provider-assessment` 的 `91986a3` 工作樹，以 Windows Go 1.27.5 補驗下列項目。

- 上次三庫測試跳過 `TestKeycloakAcrossNodes`。依本文的隔離 Realm 設定 Keycloak 26.4.7 及 `OIDC_TEST_KEYCLOAK_CA`。第一次測試環境無法連到本機 28447，授權回應 503。確認 HTTPS Discovery 可達及 issuer 正確後，執行 `go -C modules/oidcserver test -run '^TestKeycloakAcrossNodes$' -v .` 通過。涵蓋外部登入、跨節點續接、拒絕重播及本機換票。
- 依歷史相容性步驟使用 `408ff91` 建置舊版簽發程序，指定 `PANGOLIN_TEST_JWT_BINARY` 後執行 `go test -count=1 -v ./tests/compatibility/jwt` 通過。`python scripts/template_bundle.py --check` 通過。
- 沿用下節三庫及 MCP 紀錄，以及同一批 MFA 變更的契約、發版清單、137 項 Python、ArchGuard、範本與 Go 測試紀錄。此次補驗未重跑 OpenID 官方套件、UI 或遠端 CI。下方官方結果屬於 MFA 調整前的工作樹。

## MFA 登入與帳號設定分離驗收

使用 `91986a3` 的未提交工作樹、獨立 `pangolin-ui` 及 Go 1.27.5。依據 Aedes `962c4fc` 的 `Me.cshtml`、`_TotpCard.cshtml`、`Login.cshtml`、`SessionModels.cs` 及 `AdminService.cs` 核對流程。這次驗收涵蓋綁定與登入，未重跑 OpenID 官方套件。

- 框架執行 `go test -count=1 ./modules/identity/... ./tests/compatibility/jwt ./security/identity/... ./security/authn/...`。涵蓋單次登入、202 待補驗、無 Session、拒絕將設定憑證用於登入或反向使用、逾時、重放、帳號版本異動與替代 MFA Provider。
- 使用下方三庫環境變數執行 `go -C modules/oidcserver test -count=1 -timeout=240s -v ./...`。SQLite、PostgreSQL 18.7、MySQL 8.4.13 均通過。驗證錯碼後更新 CSRF，另一節點仍能續驗，拒絕同意及重放復原碼均未發碼。未啟動外部 Keycloak。
- 在 UI 倉庫依 README 設定工作區、Playwright 和獨立讀碼器，執行 `go -C modules/oidcserver test -count=1 -v ./...`。Chrome 關閉 JavaScript，管理 API 開關搭配預設、覆寫、替換和 Headless 共八組。預設與 Headless 的帳號均從瀏覽器登入、點選「我的帳號」啟用。由 ZXing 解碼實際 QR 截圖，PyOTP 產生驗證碼。錯碼後保留同一張 QR，確認後只顯示一次復原碼。登出後以帳密重新登入，待補驗時嘗試存取、發起及提交綁定均為 401，已啟用後重送設定為 409。
- OIDC 登入同一驗證欄分別通過下一時段的驗證器碼與復原碼，補驗送出的欄位只有 `code`、`csrf`。通過同意、回呼、換發 Token 及登出。未啟用帳號直接進入同意頁。此為瀏覽器自動操作，不含手機 App 實機或人工驗收。外部 Discovery 測試服務未啟動。

## 還原既有模組後重跑 OpenID 官方套件

使用 `91986a3` 加本機工作樹，搭配獨立的 `pangolin-ui` 工作樹，未修改官方 Conformance Suite `release-v5.3.5`。沿用前次三組設定、靜態 Client 與本機測試憑證。47 項皆為 FINISHED，逐案比對前次結果相同。FAILED、WARNING、WAITING 均為 0。

| 計畫 | 本機執行 ID | PASSED | REVIEW | SKIPPED |
|---|---|---:|---:|---:|
| Config | `WPloJ3vz6Qt27` | 1 | 0 | 0 |
| Basic | `QXGKvtVvsh9kx` | 24 | 4 | 7 |
| RP-Initiated Logout | `W7bL7DhSbbCTF` | 3 | 8 | 0 |
| 合計 | | 28 | 12 | 7 |

12 項 REVIEW 包括兩次重新登入、兩次授權回呼錯誤、五次登出錯誤及三次登出完成。套件內的 12 張附件經讀回核對，另存三張登出確認畫面。六項因未公告所需 Scope 跳過，一項因未支援 Request Object 跳過。待審及跳過均未列為通過。未向 OpenID Foundation 送審。

重現時使用 Go 1.27.5，設定 `GOOS=linux`、`CGO_ENABLED=0`。從獨立的 `pangolin-ui/modules/oidcserver` 執行 `go test -c -o <lab>/oidfprobe2 .`，以 Go workspace 指向本次框架、OIDC Server 與上游登入模組。使用前次三份 Compose YAML、專案名稱 `op9-verify` 及封存的驅動程式。設定 `OIDC_PLAYWRIGHT`，依序將 `GATE_PROFILE` 設為 `config`、`basic`、`rp-initiated-logout` 執行 `python -u verify8.py`，各自輸出至 `../op9-native-<profile>.log`，再執行 `extract8.py` 和 `audit.py` 逐案讀回。套件與 OP 僅在本機隔離環境運行。

本機報告 `.cache/op9-report.html` 內嵌全部 15 張截圖。封存 `.cache/op9-evidence.zip` 含逐案結果、兩個模組的檔案摘要、映像識別、驗收腳本及截圖，SHA-256 為 `e74d36af18c4beec89c11bb604769d7c5e55dc9a1ed09e46972c7c78af5ccaeb`。

## 還原既有模組並驗證 OIDC Adapter

本輪使用 `codex/oidc-provider-assessment` 的 `91986a3` 加工作樹變更。比對 `develop` 的 `c0def49`，Identity、Organization、Security、HTTP、Kernel、UOW、CLI 範本與公開 API 基線無差異。從 OIDC 子模組執行 `go list -deps .`，核心不引入 Identity 或 Organization。從根模組檢查這兩個既有模組的相依，均不引入 OIDC Server。

- [Identity Adapter](../../modules/oidcserver/identityadapter/adapter.go) 使用既有登入、Session 驗證與撤銷方法。唯讀狀態檢查使用公開的帳號及 Session 清單查詢，沿用宿主的時鐘與政策。[回歸測試](../../modules/oidcserver/identityadapter/session_status_test.go) 涵蓋非本人、跨租戶、撤銷、動態 MFA 政策及閒置到期邊界。另測試僅支援宿主 Session 的替代來源。
- [跨節點驗證](../../modules/oidcserver/authority_test.go) 以兩個未修改的 Organization Store 組裝 [CatalogMembership](../../modules/oidcserver/database/membership.go)。會員查核仍走公開 Port，持久授權只比對中立 Scope 版本與租戶資格版本。三庫均可跨節點兌碼，退出再加入後原授權無法恢復。先前依快照摘要建立的組織授權無法沿用新比對值，需重新授權。
- Windows Go 1.27.5，依下方重現步驟使用 PostgreSQL 18.7、MySQL 8.4.13、SQLite 3.54.1、Keycloak 26.4.7 和 Node MCP SDK 1.32.3。設好 `OIDC_TEST_THREE`、資料庫連線、`OIDC_TEST_KEYCLOAK_CA`、`OIDC_TEST_MCP_SDK` 與 `OIDC_PREVIOUS_TEST_BINARY` 後，在子模組執行 `go test -count=1 -timeout=240s -v -coverpkg=./... -coverprofile=op.cover ./...`。57 筆測試及子測試通過，無跳過，涵蓋管理 API、外部登入、MCP、DCR 及舊版換票。按 statement block 取聯集為 1770/1921（92.14%），僅代表 OIDC 子模組。另通過 `go vet ./...`。
- 獨立 [JWT 測試](../../tests/compatibility/jwt/jwt_compat_test.go) 使用 `408ff91` 的測試程序簽發舊憑證，現行服務續用、刷新及撤銷通過。根模組相關 Go 套件、ArchGuard、範本、`python scripts/contracts.py check`、`python scripts/release_manifest.py --check` 和 137 項 Python 測試通過。發版測試使用暫時的本機 Git 倉庫。
- 獨立 `pangolin-ui` 的測試裝配改用相同 Adapter。在該專案的 `modules/oidcserver` 設定 `OIDC_PLAYWRIGHT` 後執行 `go test -count=1 -v ./...`，Chrome 八種組合、登入 DI 及覆寫測試通過。供外部套件使用的 `TestDiscoveryFixture` 未啟動，該次瀏覽器回歸未包含 OpenID 官方套件，後續獨立重跑結果見上節。

## 預設互動頁移至 pangolin-ui

框架以 `91986a3` 加本機變更驗證，UI 使用獨立倉庫 `pangolin-ui` 的本機工作樹。以下舊記錄保留當時的路徑、測試與覆蓋率。瀏覽器測試及 OpenID 測試用的 `TestDiscoveryFixture` 已隨頁面移出。

- 在框架執行 `go -C modules/oidcserver test -count=1 ./...` 和 `go -C modules/oidcserver vet ./...` 通過。Root DI 預設以 JSON 回傳登入步驟與一次性證明，未裝樣式時 `login.css` 回 404。使用 SQLite，未重跑外部資料庫。
- 在 UI 倉庫以本機 `go.work` 指向同一框架工作樹，設定 `OIDC_PLAYWRIGHT` 指向 Playwright Core 1.62.1 的 `index.mjs`，同樣兩條 Go 指令通過。Node 22.23.4、Chrome 關閉 JavaScript，預設、單頁覆寫、整套替換及 Headless 搭配管理 API 開關共 8 組通過。另驗三語文案、DI、模板錯誤、同源樣式和導覽跳脫。
- `OIDC_SCREENSHOTS` 指向 UI 的 `.cache/ui-preview`。登入、MFA、復原碼、同意、登出確認、登出完成及錯誤頁各輸出 960 與 390 像素寬截圖，確認無水平溢位。此次未重跑 OpenID 官方套件。
- 此次歷史測試曾在補驗時重送密碼，且預先注入測試用驗證碼，不能證明使用者能自己綁定。此項結論由上方分離驗收取代。
- 在同一測試服務以已啟用 TOTP 的帳號補驗，只送帳密和有效的 CSRF，收到 `access_denied`，沒有授權碼或 `__Secure-op-sid`。Headless 保留原有一次送驗能力。未調整 Identity 或 OIDC 的 MFA 政策。

## 重現

1. 依[模組 README](../../modules/oidcserver/README.md)設定拋棄式資料庫與四項環境變數。PostgreSQL 以遷移及應用兩組連線執行，OP Store 使用 `pangolin_app`。測試會套用 Identity、Identity OIDC、Audit、Events 及 OIDC Server 遷移。
2. 從 `modules/oidcserver` 執行 `go test -count=1 -coverpkg=./... -coverprofile=op.cover -v ./...` 和 `go vet ./...`。確認 `TestUC_OP_01_ProviderLifecycle/sqlite`、`TestServerDatabases/postgres`、`TestServerDatabases/mysql` 都是 PASS。未設定 `OIDC_TEST_THREE=1` 時跳過後兩者。
3. 根目錄執行 `go test -count=1 ./modules/identity ./tools/archguard ./internal/scaffold`。契約、版本、框架範本及驗收目錄另用倉庫現有的靜態檢查。

## 實測邊界

Windows amd64、Go 1.27.5、go-oidc v0.25.0、PostgreSQL 18.7、MySQL 8.4.13、SQLite 3.54.1。三庫皆通過下列整合流程。UI 契約與故障測試另由 Go 測試執行。

| 案例 | 實際檢查 |
|---|---|
| OP-A01、OP-A02 | [HTTPS 整合測試](../../modules/oidcserver/integration_test.go)以獨立 RP 驗證 Discovery、簽章、nonce、Claim、UserInfo、公開及機密 Client 的 S256 與服務授權。驗證 HTML 表單來源政策、JSON 登入、MFA 復原碼、同意拒絕、登入 Session 與登出提示綁定。另驗預設、覆寫及替換 UI（現位於 `pangolin-ui/modules/oidcserver/ui_test.go`）。 |
| OP-A03 | 同程序兩個 Server、兩個連線池與兩個 UOW Manager 同步競爭 code 及 Refresh，各一筆成功、一筆 `invalid_grant`，重放後檢查家族失效。注入必要稽核及 Claim 解析失敗，確認沒有發出成功回應。 |
| OP-A04 | 管理端測試使用隔離的驗證回呼。涵蓋資源授權、跨租戶拒絕、Client 修改、啟停、一次性密鑰、版本衝突、撤銷及 API 關閉時的 404。真實提交後注入確認遺失，回 503 及 `UOW_COMMIT_UNKNOWN`，透過 `operationId` 查到版本 3，無密鑰及內部錯誤。 |
| OP-A05 | [混合登入](../../modules/oidcserver/bridge_test.go)用 Root DI 替換 Session 與驗證來源。宿主 Session 可直接進入同意，撤銷後重登。驗 `prompt=none`、`prompt=login`、`max_age=0`、權威不可用。既有 Identity OIDC Service 對本機 HTTPS 測試 IdP 執行 Discovery、PKCE、nonce 與驗簽，未綁定、不同瀏覽器或重放被拒絕。成功後驗本機 issuer 與 subject。 |
| OP-A06、OP-A07 | [官方 MCP Go SDK v1.9.1](../../modules/oidcserver/mcp_test.go)以 Streamable HTTP 執行探索、DCR、S256、登入同意、Token 交換及 `whoami`。錯 resource 被拒、撤權後 403、Refresh 重放後新 Token 失效。另驗停用註冊時不公告端點、獨立 OIDC 註冊、非法回呼、越權 Scope 及額度上限。 |

合併同一份 `-coverpkg=./...` 的 statement block，以來源位置去重並取命中聯集。模組合計 1187/1312（90.47%），主套件 1062/1176，database 72/79，interactionui 42/46，upstreamoidc 11/11。此數值只涵蓋 OIDC 子模組，不能代替全框架覆蓋率閘門。

## 第二階段實測

| 範圍 | 重現方式及觀察 |
|---|---|
| 既有 JWT 獨立部署 | [TestStandaloneJWTContinuity](../../tests/compatibility/jwt/jwt_compat_test.go) 在獨立程序使用 OIDC Server 加入前的 `408ff91` 程式碼，僅套用 Identity 的 SQLite 遷移並以 Ed25519 簽發 JWT。新版使用相同金鑰、Issuer、Audience 及資料庫，驗證舊 JWT、輪替舊 Refresh、驗證新 JWT，撤銷 Session 後兩枚 JWT 都被拒絕。測試用金鑰與憑證透過匿名管線傳送。 |
| 共存與隔離 | 三庫的 [exerciseProvider](../../modules/oidcserver/integration_test.go) 在建立 OP 金鑰前以 HS256 簽發既有 Identity JWT。OP 上線及專屬 RS256 金鑰輪替後，原金鑰 ID 不變，舊 JWT 仍能驗證、續期和撤銷。原驗證器拒絕 OP Access Token 及 ID Token。OP UserInfo 與 Introspection 拒絕原 JWT。[故障注入](../../modules/oidcserver/boundary_test.go)涵蓋替換 KeyRing 回錯用途、跨租戶輪替金鑰、清單失敗或過期。 |
| 授權資料升級與併發 | 以 `551c01e9` 的正式程式碼和目前的[測試程序](../../modules/oidcserver/process_test.go)發出授權碼並兌換。新版在三庫讀取舊 grant，確認可用、輪替 Refresh，再重放舊值，後繼 Token 失效。另一組由兩個新版 OS 程序同步競爭授權碼及 Refresh。各一次 200、一次 400，並確認整個家族失效。資料表沿用遷移 4940001。 |
| 交易及清理 | 真實 Commit 後遺失確認，使用原管理者及操作 ID 對帳。另在輪替密鑰時注入獨立的唯讀交易遺失確認，回 503，根為 `rolled_back`，子操作為 `unknown`，ID 不同，兩者皆查無成功紀錄，Client 維持原 revision。三庫的[清理案例](../../modules/oidcserver/lifecycle_test.go)使用可控時鐘測試跨頁、版本衝突、取消、保留期限、舊記錄、相依資料與損壞列整頁回滾。 |
| 角色與 owner | [owner_test.go](../../modules/oidcserver/owner_test.go) 以框架 `GrantAuthorizer`、`MemoryGrantStore` 和替換的 `MembershipChecker` 在三庫 OP 上驗證。使用者有兩個組織的角色，ID Token 只含指定 owner 的角色。拒絕會員來源故障、空版本、退出再加入、治理拒絕、User deny 和角色移除後的 Refresh。未接實際 Organization Store。 |
| 管理契約與稽核 | [管理 API](../../modules/oidcserver/admin.v1.openapi.json) 共 19 條路徑、21 個操作。`TestAdminSchema` 檢查方法及路徑，`python -m openapi_spec_validator modules/oidcserver/admin.v1.openapi.json` 通過。Audit Manager 讀取 `extra_properties`，只有基礎 Audit 遷移時查詢失敗。依序套用 Audit 與 Audit Chain 後，三庫驗證動作、時間、資源摘要、操作人及結果過濾。另驗跨租戶回傳、單筆拒絕、讀取故障與敏感欄位遮罩。 |
| 瀏覽器 | 將 `OIDC_PLAYWRIGHT` 設為 `playwright-core@1.66.1` 的 `index.mjs` 絕對路徑，使用 Node 22.23.4 和本機 Chrome，執行 `go -C modules/oidcserver test -count=1 -run TestBrowserMatrix -v .`。內建、單頁覆寫、整套替換、Headless 分別搭配管理 API 開關共八組。HTML 關閉 JavaScript，Headless 使用同一瀏覽器情境的 API。每組驗兩個 RP 回呼與兌碼。內建和 Headless 另驗復原碼首次與分步送驗。HTML 驗拒絕、登出及錯誤頁。Chrome 原先因 CSP 阻擋同源表單後的跨站 303。保留 `form-action 'self'`，將導覽型回應改為提交後的無腳本頁面後通過。 |
| OpenID 官方探索 | 本機 Conformance Suite `release-v5.3.5` 的 Config OP 起初警告缺少 `claims_supported`。加入 `WithClaims` 後，`oidcc-discovery-endpoint-verification` 及 `oidcc-rp-initiated-logout-discovery-endpoint-verification` 均為 `FINISHED PASSED`。實際對象是 TestDiscoveryFixture（現位於 `pangolin-ui/modules/oidcserver/browser_test.go`） 掛載的本版 Server。只執行上述兩個模組。 |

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
New-Item -ItemType Directory -Force .cache/408ff91/tests/compatibility/jwt
Copy-Item tests/compatibility/jwt/jwt_compat_test.go .cache/408ff91/tests/compatibility/jwt/
go -C .cache/408ff91 test -c -o ../jwt-origin.exe ./tests/compatibility/jwt
$env:PANGOLIN_TEST_JWT_BINARY = (Resolve-Path .cache/jwt-origin.exe).Path
go test -count=1 -v -run TestStandaloneJWTContinuity ./tests/compatibility/jwt
git show 61075c0:modules/oidcserver/process_test.go | Set-Content .cache/551c01e9/modules/oidcserver/process_test.go -Encoding utf8NoBOM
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

### 先前驗收的跨節點問題（原修正已撤回）

三庫初次均在另一節點兌碼時收到 `invalid_grant`。增加直接斷言後重現同一成員快照在不同 Store 取得不同版本。原因是 `CheckMembership` 原先使用各程序的簽署金鑰。該階段曾以相同快照的 SHA-256 摘要作為版本比對值，`Resolve` 與 `verify` 繼續使用程序內的簽章。版本字串不授予權限。部署時既有舊格式的組織授權會因版本不符而需要重新授權，勿混用兩種版本來判定同一筆授權。此處的 Organization 修改與 CLI 範本、manifest 已還原。現行版本比對見本文開頭。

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

## 第四階段強制 S256 與相容性驗收

基線為 `codex/oidc-provider-assessment` 的 `e02345c08841be01176a685f9969c6ea97932079` 加本次工作樹，版本 `0.9.0-dev`。**本機功能驗收通過。官方原版仍有 34 項失敗，未取得 OpenID 認證。** 下列數字以測試結束或停在審閱步驟時的狀態為準，未向外部送出截圖或測試資料。

### 技術驗證與修正

先在隔離副本重現舊 Client 欄位被拒，再驗證新行為。三庫的雙節點案例通過後，Chrome 初測發現帶提示登出的確認 POST 回 400。`go-oidc v0.25.0` 的 `IDToken.AdditionalClaims` 不隨 JSON 保存，讀回後缺少 `sid`。改為第一次驗簽後比對主體及 `sid`，再以單次證明綁定該 Session。八組瀏覽器案例通過後移入子模組。集中驗收另發現套件把 Token 認證方法複製到內省與撤銷的 Discovery 欄位。對運行中的端點及 SQLite 回歸案例都重現後修正，最後以同一份 OP 程式重跑原版及診斷版。

| 範圍 | 已驗證的行為 |
|---|---|
| 相容性與 S256 | 所有授權碼 Client 都要 S256，缺少 challenge 及 `plain` 皆無法發碼。支援 GET、POST、`display=page/popup`。無 ACR 來源時可接受自願性 `acr_values`，不簽發未驗證的 ACR。拒絕 `request` 和 `request_uri`，不解讀內部回呼，僅能將錯誤送到外層已登記的精確回呼。 |
| 認證互斥 | Token 端點為個別機密 Client 選定 Basic 或 POST，預設 Basic。三個端點均拒絕混用及未支援的 assertion。帶有效 code 混用後，仍能以正確方式兌碼。POST 專用 Client 改用 Basic 回 401。內省與撤銷只公告 Basic。 |
| 同意紀錄 | 非 MCP 互動式 Client 可明確啟用 `reuseConsent`。預設仍須逐次同意。`prompt=none` 在同租戶、Issuer、Client 版本、主體、Session、MFA、owner 權限、回呼、Scope 序列與設定的 Claims 相符時才沿用。確認 `max_age=0` 要求登入、增加 Scope 不沿用、`prompt=consent` 仍顯示同意頁。沿用會稽核並引用原同意，未新增第二筆同意。 |
| 到期與撤權 | 索引和同意同交易寫入既有加密 Store，原同意沿用上限為建立時的家族期限，沿用不展延。拒絕逾期、來源缺漏、讀寫失敗及會員退會後重加。撤銷唯一一筆同意後，原始及衍生 Access Token 的內省均為 inactive。只在資源端離線驗簽無法即時得知撤銷。 |
| 登出確認 | 有效提示亦須確認。無提示只允許本地登出，附轉址、變造提示、未註冊或增添查詢參數的回呼均被拒。確認前重查 Session 和回呼。同帳號不同 Session、錯誤 CSRF 與重播均被拒。完成後 `prompt=none` 回 `login_required`。無 RP 轉址時 HTML 顯示無表單的 `signed-out`，JSON 回 204。 |

對應 [跨節點案例](../../modules/oidcserver/compatibility_test.go)、[故障案例](../../modules/oidcserver/failure_test.go)、[Discovery 驗證](../../modules/oidcserver/integration_test.go) 與 Chrome 測試（現位於 `pangolin-ui/modules/oidcserver/testdata/browser.mjs`）。本專案全面要求 S256。安全與協定依據見 [RFC 9700 §2.1.1](https://www.rfc-editor.org/rfc/rfc9700.html#section-2.1.1)、[RFC 6749 §2.3](https://www.rfc-editor.org/rfc/rfc6749.html#section-2.3)、[OIDC Core §3.1.2](https://openid.net/specs/openid-connect-core-1_0.html#AuthorizationEndpoint) 及 [RP-Initiated Logout §2](https://openid.net/specs/openid-connect-rpinitiated-1_0.html#RPLogout)。

### 本機功能回歸

- 逐檔核對 Windows Go 1.27.5 與 Linux Go 1.27.4 測試使用的子模組 54 個檔案。PostgreSQL 18.7、MySQL 8.4.13、SQLite 3.54.1 皆通過 `TestOwnerAcrossNodes`、協定及交易回歸。Linux `-race` 三庫通過。Linux 未配置外部 Keycloak、Chrome 及 Node，這些整合以 Windows 結果為準。
- Windows 的 Keycloak 跨節點、Chrome 八組、管理 OpenAPI、Go SDK 的 MCP 與 DCR、三庫外部 Node MCP 呼叫通過。子模組 coverage 依同一區塊合併計數，合計 1610/1740（92.53%）。`oidcserver` 1423/1537、`database` 79/87、`interactionui` 55/59、`upstreamoidc` 53/57。此數字只涵蓋 OIDC 子模組。
- `go vet ./...`、`go mod tidy -diff` 通過。`FuzzOPRequestBoundaries` 以 2 個 worker 執行 10 秒，共 87,493 次，無失敗。契約、發布清單、137 項 Python 測試及相關根套件回歸通過。三語網站建置通過，檢查 2,532 頁及 215,319 個內部連結。
- `GOWORK=off GOPROXY=off` 下五個既有 JWT 相關套件通過。`go list -deps ./modules/identity` 所列 217 個項目不含 OP、Identity OIDC、go-oidc 或 MCP SDK。此輪未改既有 JWT 或實作 `pangolin-console`。

### 原版與診斷版對照

本機使用 Conformance Suite `release-v5.3.5`，來源 `246b2c14b8562012b02d0ac462d667fe49e1a937`。兩輪使用同一運行中的 OP、相同簽章及政策。靜態 Client `demo` 為 Basic 並啟用同意沿用，`other` 為第二個 Basic Client，`formclient` 為獨立 POST Client。密鑰由測試啟動時產生，僅在容器 tmpfs 交接。

| 測試 | 案例 | 通過 | 失敗 | 警告 | 跳過 | 等待審閱 |
|---|---:|---:|---:|---:|---:|---:|
| 原版 Config、Basic、RP-Initiated Logout | 47 | 4 | 34 | 0 | 7 | 2 |
| 加入 S256 的測試端，只重測前一階段失敗集合 | 35 | 20 | 0 | 4 | 1 | 10 |

原版計畫編號依序為 `nomFCUw9gQcgH`、`1Y5qwPeQz7m8y`、`5wDB7GtE7NkMf`。34 項失敗的首個授權請求皆缺 challenge，均收到 `invalid_request`。其中 33 項中斷，`prompt-none-not-logged-in` 因錯誤碼不符而失敗。有效 S256 正向案例與兩項 Discovery 通過。`response-type-missing` 雖標 PASSED，仍附審閱提示。兩項非法回呼停在 WAITING，Chrome 實見 HTTP 400。跳過包含原有六項和依 `request_not_supported` 略過的未簽章 Request Object。

診斷計畫編號為 `NOD0qMD3eud16` 及 `6DY41GBbJbIhO`。僅在測試端的 `AbstractOIDCCServerTest` 接上原套件的 `SetupPkceAndAddToAuthorizationRequest` 和 `AddCodeVerifierToTokenEndpointRequest`。未簽章 Request Object 案例自訂授權步驟，仍未送 challenge，亦未發碼。以下只列原先 35 項，最右欄為實際觀察到的 S256 授權請求數。

| 測試模組 | 原版 | 診斷版 | S256 次數 |
|---|---|---|---:|
| `oidcc-server` | FAILED | WARNING | 1 |
| `oidcc-userinfo-get` | FAILED | PASSED | 1 |
| `oidcc-userinfo-post-header` | FAILED | PASSED | 1 |
| `oidcc-userinfo-post-body` | FAILED | WARNING | 1 |
| `oidcc-ensure-request-without-nonce-succeeds-for-code-flow` | FAILED | PASSED | 1 |
| `oidcc-display-page` | FAILED | PASSED | 1 |
| `oidcc-display-popup` | FAILED | PASSED | 1 |
| `oidcc-prompt-none-not-logged-in` | FAILED | PASSED | 1 |
| `oidcc-prompt-none-logged-in` | FAILED | PASSED | 2 |
| `oidcc-max-age-10000` | FAILED | PASSED | 2 |
| `oidcc-ensure-request-with-unknown-parameter-succeeds` | FAILED | PASSED | 1 |
| `oidcc-id-token-hint` | FAILED | PASSED | 2 |
| `oidcc-login-hint` | FAILED | PASSED | 1 |
| `oidcc-ui-locales` | FAILED | PASSED | 1 |
| `oidcc-claims-locales` | FAILED | PASSED | 1 |
| `oidcc-ensure-request-with-acr-values-succeeds` | FAILED | WARNING | 1 |
| `oidcc-codereuse` | FAILED | PASSED | 1 |
| `oidcc-codereuse-30seconds` | FAILED | PASSED | 1 |
| `oidcc-ensure-post-request-succeeds` | FAILED | PASSED | 1 |
| `oidcc-server-client-secret-post` | FAILED | PASSED | 1 |
| `oidcc-unsigned-request-object-supported-correctly-or-rejected-as-unsupported` | SKIPPED | SKIPPED | 無 |
| `oidcc-claims-essential` | FAILED | WARNING | 1 |
| `oidcc-refresh-token` | FAILED | PASSED | 2 |
| `oidcc-prompt-login` | FAILED | WAITING | 2 |
| `oidcc-max-age-1` | FAILED | WAITING | 2 |
| `oidcc-rp-initiated-logout` | FAILED | PASSED | 2 |
| `oidcc-rp-initiated-logout-bad-post-logout-redirect-uri` | FAILED | WAITING | 1 |
| `oidcc-rp-initiated-logout-modified-id-token-hint` | FAILED | WAITING | 1 |
| `oidcc-rp-initiated-logout-no-id-token-hint` | FAILED | WAITING | 1 |
| `oidcc-rp-initiated-logout-no-params` | FAILED | WAITING | 1 |
| `oidcc-rp-initiated-logout-no-post-logout-redirect-uri` | FAILED | WAITING | 1 |
| `oidcc-rp-initiated-logout-no-state` | FAILED | PASSED | 2 |
| `oidcc-rp-initiated-logout-only-state` | FAILED | WAITING | 1 |
| `oidcc-rp-initiated-logout-query-added-to-post-logout-redirect-uri` | FAILED | WAITING | 1 |
| `oidcc-rp-initiated-logout-bad-id-token-hint` | FAILED | WAITING | 1 |

四個警告各有不同原因。`oidcc-server` 指出未請求的 `tenant_id`，本輪保留既有租戶 Claim。UserInfo 不接受表單內的 Bearer Token，使用 Authorization header 的 GET、POST 均通過。自願性 ACR 要求未回傳 ACR。此測試 Client 沒有提供 `name` 映射，未回傳所要求的姓名。這些警告均保留。

兩個重新登入案例第一次由測試工具接手瀏覽器時未完成第二次回呼。保留原始 RuntimeError，修正 Cookie 路徑和回呼等待條件後以 `a7KA56CUS9FIs` 補驗，兩案均完成兩次回呼。表中每案只計補驗一次。其餘八項待審閱中，五項留在本機錯誤頁，三項經使用者確認後到達登出完成頁。加上原版兩項回呼錯誤，共保存 15 張 Chrome 截圖，含三張登出確認頁。未將待審、警告、跳過或診斷版的結果計入原版通過數。

### 重現與封存

1. 按本頁「重現」及第三階段的外部整合設定啟動測試。將 `go test -race -mod=vendor -c` 的 Linux 測試檔置於 `oidc-review/oidfprobe2`。使用套件同版的 `.gitlab-ci/local-provider-oidcc.crt` 與 `local-provider.key`，放在 `oidc-review/oidf/.gitlab-ci/`。測試憑證及私鑰未收進封存。
2. 在封存的 `oidc-review` 目錄以 Compose 專案 `op-verify-e023` 載入 `compose.yaml`、`op-fixture.yaml`、`op-basic.yaml`，啟動 `nginx` 和 `oidcc-provider` 及相依服務。僅在隔離本機使用。設定 `OIDC_PLAYWRIGHT` 指向 Playwright Core 的 `index.mjs`，清除 `DIAG`。逐次設 `GATE_PROFILE` 為 `config`、`basic`、`rp-initiated-logout`，執行 `python -u verify5.py`。
3. 將上述固定提交的 `AbstractOIDCCServerTest.java` 複製為 `op-research/AbstractOIDCCServerTest.java`，依封存的 `test-client.diff` 僅套用兩處測試端變動。額外載入 `op-diag4.yaml`，僅重建 `server nginx`，保留 OP。設 `DIAG=1`，執行 Basic、RP 登出兩個 profile。輸出保存在上一層 `op5-native-<profile>.log`、`op5-diag-<profile>.log`。全新重跑使用修正過的瀏覽器腳本，無需另跑第一次的工具故障。
4. 關閉測試環境前以 `python extract5.py` 核對逐案 challenge 方法、結果和錯誤代碼。`.cache/op5-evidence.zip` 為本機忽略檔，SHA-256 為 `6cec70e6f13b7fe0bcf2f63647b2aadc6c2257632cbe4a8e2da27daf23b4d3f5`。已檢查 ZIP 完整性、逐檔摘要、82 筆結果及與第三階段失敗集合的一致性。原版完整認證、實際宿主驗收及同一提交的遠端 CI 仍未完成。

## 第五階段資料揭露、驗證強度與登出頁驗收

基線為 `ec55cc6537d1200d2a0d918444614e76a3ad6e6d` 加本次工作樹差異。以封存清單的 57 個檔案摘要識別受測 OIDC 子模組。所有 Client 繼續強制 S256，UserInfo 僅接受 `Authorization: Bearer`。本節更新第四階段的結果，保留歷史數據。

### 前置實驗與實作核對

- 在隔離副本先重現預設 ID Token 含 `tenant_id`、兩個停用契約共用同一具體型別造成 DI 重複註冊，以及另一節點缺少 ACR 設定時兌碼回 503。修正後用同設定節點重驗單次兌碼，另以不相容節點驗證 503 後仍可在正確節點兌換同一個 code。前置實驗日誌保留在本機 `.cache/op7-probe*.log`。
- [DI 接線](../../modules/oidcserver/bridge_test.go) 與[政策邊界](../../modules/oidcserver/claims_test.go)涵蓋獨立的 `ACRProvider`、`UserInfoClaimsProvider`，停用實作分別為 `NoACR` 和 `NoUserInfoClaims`。直接建構時使用 `Config.ACR`、`Config.UserInfo`。管理 API 以 `client.policy` 控制揭露設定，服務與 MCP Client 不接受這兩項互動式揭露選項。
- [跨節點案例](../../modules/oidcserver/compatibility_test.go)核對首次及刷新後 ID Token 預設省略 `tenant_id`，Access Token 保留租戶。既有 RP 如有依賴，升級前應對該互動式 Client 設 `includeTenantID: true` 並重新授權。使用者同意範圍涵蓋租戶欄位及姓名，紀錄只保存揭露選項，不保存姓名值。
- ACR 取自已驗證 Session 的身分、時間與 MFA 證據。RP 的 `acr_values` 不能決定實際強度。必要條件不符拒絕授權，來源故障或回傳未公告值時拒絕發行。測試用的 `urn:example:verified-session` 與 `Demo Person` 只驗證介接和傳輸，宿主仍須提供真實的保證等級與目錄資料。
- 姓名須同時具備 `userInfoClaims: ["name"]`、請求和同意。UserInfo 重新檢查授權與 `claim.issue`，GET 和 POST 均核對與 ID Token 相同的 `sub`。無效 Session 回 401 且不呼叫目錄，查詢故障回 503 且不回傳部分資料。拒絕查詢字串、表單 Token 及混用傳送方式。
- 登出頁測試（現位於 `pangolin-ui/modules/oidcserver/disclosure_test.go`）核對三語文案與同意畫面。`View.LogoutError` 區分 `missing_hint`、`invalid_hint`、`invalid_redirect`。回呼未登記的分類依賴 go-oidc v0.25.0 的錯誤原因字串，升級時須重驗。錯誤頁只顯示固定文案，未提供可送出表單，沒有轉往未登記的 RP。

### 集中回歸

沿用第三、四階段的三庫、瀏覽器及外部服務設定。Windows Go 1.27.5、Linux Go 1.27.4 的受測模組逐檔相同。

| 項目 | 本次結果 |
|---|---|
| PostgreSQL 18.7、MySQL 8.4.13、SQLite 3.54.1 | Windows 三庫及 Linux 三庫 `-race` 通過。Linux 未執行外部 Keycloak、Chrome 及 Node 整合，另由 Windows 驗證。 |
| 瀏覽器與外部服務 | Chrome 八組、管理 OpenAPI、Go MCP／DCR 及三庫外部 Node MCP 呼叫通過。Keycloak 26.4.7 首次因 Realm 匯入檔名錯誤停止，改掛 `/opt/keycloak/data/import/oidc-gate-realm.json`，同一產品程式完整重跑通過，包含跨節點登入。封存保留 `op7-full.log` 和最終 `op7-final.log`。 |
| Windows 子模組覆蓋率 | `go test -count=1 -v -coverpkg=./... -coverprofile=... ./...` 同區塊聯集 1734/1869（92.78%）。`oidcserver` 1547/1666、`database` 79/87、`interactionui` 55/59、`upstreamoidc` 53/57。未計作全框架覆蓋率。 |
| 開發檢查 | `go vet ./...`、`go mod tidy -diff`、`FuzzOPRequestBoundaries`（10 秒、2 workers、67,726 次）、契約、發行清單、Python 137 項及 Identity、Organization、API Key、authn、security/identity、ArchGuard、UOW 回歸通過。 |
| 獨立 JWT 部署 | `GOWORK=off GOPROXY=off` 下 `modules/identity`、其 `database` 和 `http`、`security/authn`、`security/identity` 五套件通過。`go list -deps ./modules/identity` 共 217 項，未引入 OP、Identity OIDC、go-oidc 或 MCP SDK。 |
| 三語開發版教學 | 建置及靜態檢查通過，2,532 頁、215,325 個站內連結、36 個搜尋索引、267 個 Markdown 鏡像。 |

### OpenID 套件與截圖

本機執行 `release-v5.3.5`（`246b2c14b8562012b02d0ac462d667fe49e1a937`）。沿用第四階段三個靜態 Client，`demo` 允許請求姓名，預設不傳租戶欄位。兩輪共用同一個運行中的測試 OP。原版執行 Config、Basic 和 RP 登出，診斷版只重跑第三階段的 35 個失敗案例。兩組各自與第四階段的案例集合比對相符。

| 測試端 | 案例數 | PASSED | WARNING | REVIEW | SKIPPED | FAILED | WAITING |
|---|---:|---:|---:|---:|---:|---:|---:|
| 原版 | 47 | 4 | 0 | 2 | 7 | 34 | 0 |
| 測試端補 S256 | 35 | 23 | 1 | 10 | 1 | 0 | 0 |

原版 34 個失敗案例中有 33 個 `INTERRUPTED`、1 個 `FINISHED`。逐案核對授權導向均缺少 `code_challenge`，回傳 `invalid_request`。診斷版只在測試 Client 加入 challenge 及兌碼的 verifier。兩輪的未簽章 Request Object 案例都因 `request_not_supported` 跳過。診斷版其餘 34 項均觀察到 S256。

| 第四階段診斷版警告 | 本輪診斷版 | 核對結果 |
|---|---|---|
| `oidcc-server` | PASSED | 未要求的 `tenant_id` 已省略。 |
| `oidcc-ensure-request-with-acr-values-succeeds` | PASSED | ID Token 帶有測試 Provider 證明的 ACR。 |
| `oidcc-claims-essential` | PASSED | 獲同意後從 UserInfo 取得 `name`。 |
| `oidcc-userinfo-post-body` | WARNING | 維持拒絕表單 Token。[RFC 6750 §2.2](https://www.rfc-editor.org/rfc/rfc6750.html#section-2.2) 將此傳送方式列為選配。標頭 GET、POST 均通過。 |

Chrome 核對原版兩項無效授權回呼、診斷版兩項再次登入、五項登出錯誤（缺少提示 1、無效提示 2、未登記回呼 2）及三項本機登出完成。12 張對應截圖傳入本機套件指定的附件欄位，讀回逐位元組相符，狀態均為 `FINISHED / REVIEW`。另存三張登出確認頁，共 15 張。人工審閱尚未核准。依 [OpenID Foundation OP 測試說明](https://openid.net/certification/connect_op_testing/)，原版仍有失敗，診斷版結果不能替代正式認證。沒有對外提交、執行遠端 CI 或驗證實際宿主。

### 第五階段重現與封存

1. 依第四階段重現步驟準備 Linux 測試執行檔及同版測試憑證，工作目錄改為封存中的 `op7-lab`。使用 Compose 專案 `op7-verify` 及 `compose.yaml`、`op-fixture.yaml`、`op-basic.yaml`。啟動 `nginx`、`oidcc-provider` 和相依服務。設定 `OIDC_PLAYWRIGHT`，清除 `DIAG`，依序設 `GATE_PROFILE` 為 `config`、`basic`、`rp-initiated-logout`，執行 `python -u verify7.py`，分別保存至 `../op7-native-<profile>.log`。本輪計畫 ID 依序為 `4u113S01GHhpz`、`x27Sj4gNw9eou`、`tbqQt4tHuzfQi`。
2. 將同版 `AbstractOIDCCServerTest.java` 套用 `op-research/test-client.diff` 後置於 `op7-lab`，加載 `op-diag6.yaml`，只重建 `server nginx`。設 `DIAG=1`，重跑 Basic 和 RP 登出，保存至 `../op7-diag-<profile>.log`。本輪計畫 ID 為 `HdmSDEMwnPoir`、`WHEJfrsZwDV4n`。`review7.mjs` 負責擷取畫面。關閉前執行 `python -u extract7.py`，保存至 `../op7-observations.log` 核對最終結果及授權參數。
3. 本機忽略檔 `.cache/op7-evidence.zip` 的 SHA-256 為 `64aa3398683f7c6837a2628191cf4a85b0dd099e131bc830c5c5134d936ea787`。內含 `manifest.json`、腳本、逐案結果、截圖、回歸日誌和覆蓋率。`op7-package.py` 是本次工作樹的封存檢查，另需保留 Linux 副本、測試執行檔與第四階段封存。已核對 ZIP、來源摘要、82 筆結果與附件。一次性容器、網路、快取和測試憑證已清除。

## 第六階段原版套件驗收

基線為 `91986a3` 加本次工作樹差異。依 [RFC 9700 §2.1.1](https://www.rfc-editor.org/rfc/rfc9700.html#section-2.1.1)，公開 Client 必須使用 PKCE，一般機密 Client 建議使用，MCP 維持其規範要求。已提供 challenge 時必須驗證 S256，未提供時拒絕額外的 verifier。UserInfo 支援 Bearer 標頭及 [RFC 6750 §2.2](https://www.rfc-editor.org/rfc/rfc6750.html#section-2.2) 的 POST 表單，拒絕混用與網址 Token。

使用未修改的 OpenID Conformance Suite `release-v5.3.5`，直接執行全部三組計畫。47 項均為 FINISHED，0 FAILED、0 WARNING、0 WAITING。

| 計畫 | 執行 ID | PASSED | REVIEW | SKIPPED |
|---|---|---:|---:|---:|
| Config | `gnlh56GG8TcAr` | 1 | 0 | 0 |
| Basic | `zHkxOvITnl4kh` | 24 | 4 | 7 |
| RP-Initiated Logout | `UKwpZSyp7ZFhQ` | 3 | 8 | 0 |
| 合計 | | 28 | 12 | 7 |

原先 34 項失敗中，24 項通過、10 項附圖待審。本輪 12 份審閱附件已在本機套件讀回核對。套件因未公告相關 Scope 跳過 6 項，因未支援 Request Object 跳過 1 項。未向 OpenID Foundation 提交認證。

重現時沿用第五階段的測試憑證及三個靜態 Client。以 Go 1.27.5 設定 `GOOS=linux CGO_ENABLED=0`，從子模組執行 `go test -c -o ../../.cache/op8-lab/oidfprobe2 .`。在 `op8-lab` 依 Compose 掛載路徑提供憑證，使用專案 `op8-verify` 和前述三份原版 YAML。設定 `OIDC_PLAYWRIGHT`，依序設定三個 `GATE_PROFILE` 執行 `python -u verify8.py`，輸出至 `../op8-native-<profile>.log`，最後以 `python extract8.py` 核對。未套用測試端補丁。

本機封存 `.cache/op8-evidence.zip` 的 SHA-256 為 `6e2a48d1267880b1435e5fb248fdb6e7a013d9c361bfbc58ad8fb8d9fa973c82`。含 57 個模組檔案摘要、逐案結果、操作腳本與 15 張截圖。此次 Go 回歸使用 SQLite，未重跑外部資料庫及 Keycloak。
