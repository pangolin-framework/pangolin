# OIDC Server 開發中實測

本次驗證使用 `codex/oidc-provider-assessment` 在 `408ff91` 上的工作樹變更。適用於本機原始碼。先前[技術驗證](oidcserver-feasibility.md)的原型、跨程序及瀏覽器結果不列為本次產品測試。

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

## 未完成的驗收

本次沒有執行本版的多程序競爭、歷史資料升級、Linux race、正式 OpenID 一致性測試、真實第三方 IdP、外部 MCP 應用或完整瀏覽器與三語網站建置。既有 104 項發行需求的檢查不代表 OP-001 至 OP-007 已正式驗收。跨程序部署需配置共用金鑰與上游 StateStore。過期紀錄清理、完整管理 OpenAPI、完整稽核查詢及組織權限矩陣仍待補齊。沒有建置或發布 `pangolin-console`。
