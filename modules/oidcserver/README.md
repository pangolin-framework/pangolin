# OIDC Server（開發中）

本目錄是選配的 Go 子模組。請用同一個 checkout 的框架與子模組執行，因為 `identity.Service.CheckSession` 仍在開發分支。尚未發行，不提供獨立執行檔或管理前端。外部登入用戶端位於 `modules/identity/oidc`。

## 從可執行範例開始

在倉庫根目錄使用專案指定的 Go 工具鏈。

```sh
go -C modules/oidcserver test -count=1 -v ./...
go -C modules/oidcserver vet ./...
```

[整合測試](integration_test.go) 的 `openNode` 示範如何配置資料庫與遷移，`exerciseProvider` 示範 Root DI、HTTPS 路由、Client 註冊、互動與獨立 RP 驗證。預設只用暫時的 SQLite。三庫測試另設 `OIDC_TEST_THREE=1` 及下列環境變數。測試會執行遷移及新增測試資料，只能指向拋棄式資料庫。

| 環境變數 | 用途 |
|---|---|
| `OIDC_TEST_PG` | PostgreSQL 遷移連線。先依[角色初始化腳本](../../deploy/compose/postgres-init/001-roles.sql)建立所需角色 |
| `OIDC_TEST_APP` | 同一資料庫的 `pangolin_app` 連線，必須適用 RLS |
| `OIDC_TEST_MYSQL` | MySQL 8.4 測試 DSN，啟用 `parseTime=true&multiStatements=true` 並允許測試遷移建立所需函式 |

## 接入 Host

1. 由部署程序套用 Identity、Audit、Events 與 `database.MigrationsFor`（4940001）。設定可共用的持久 KeyRing，為每個 Tenant 準備 `oidc.<tenant>` 的 RS256 簽章金鑰與 `oidc.records.<tenant>` 的 AES-256-GCM 金鑰。保留可驗證既有 Token 的 retiring key 及可讀舊資料的加密金鑰。
2. 每個 `Config` 固定 `Tenant`、`Issuer`（`https://host/t/{tenant}`）、產品名稱、互異的使用者與服務受眾及 Scope 清單。`openid` 自動加入。提供 Clock、Keys、Identity、UOW、Store 與 Audit。透過 `Authorize` 在當前交易內依操作與資源授權，預設拒絕。自訂 ID Token 欄位僅接受 `pg_` 前綴，`Mappings` 的解析器須重新查驗成員資格。選用的 `Append` 只能在同一交易寫 Outbox。
3. 將 `&oidcserver.Module{Tenants: configs}` 與 `&interactionui.Module{}` 註冊到 Root，啟動後取得 `Server(tenant)`。掛載在 `/t/{tenant}/`，保留完整路徑。Host 負責 HTTPS、可信來源、逾時及限流。不要外包一層 UOW。可從 `.well-known/openid-configuration` 讀取端點。
4. 預設 UI 使用 `html/template`。調整單一畫面可將 `fs.FS` 傳給 `interactionui.Module.Overrides`，以 `login.html`、`mfa.html`、`consent.html` 或 `logout.html` 取代對應內容，外層表單仍由框架提供。完整替換見 [PostConfigure 範例](interactionui/ui_test.go)，以 `ReplaceContract` 註冊 `InteractionUI.Render(context.Context, View)`。自訂頁必須以 POST 送至 `View.Action`，保留 `csrf` 及各步驟欄位。Renderer 是受信任的應用程式碼，不應保存請求情境或記錄憑證。
5. 純 JSON 互動可直接呼叫 `oidcserver.New` 並讓 `Config.UI` 為 nil，或在有 UI 時送 `Accept: application/json`。仍須保存 Cookie，使用同源 POST 與當次證明。測試的記憶體金鑰、低成本密碼設定、允許所有操作的回呼及 `X-Test` 標頭只供隔離測試。

## 宿主 Session 與外部登入

`oidcserver.Module` 在 Root DI 匯出兩個契約，預設使用 `OPSession` 和 `LocalAuthentication`。與登入畫面分開替換，完整啟動與回呼案例見 [bridge_test.go](bridge_test.go)。

- `SessionResolver.Resolve` 取得本機 Identity Session Token。宿主可讀取自己的已驗證 Cookie，沒有宿主登入時再委派給 `OPSession{}.Resolve`。若同時有兩種 Cookie，務必讓使用者剛完成的重新登入能在同意步驟取得同一個 Session。沒有 Session 回傳空字串，權威服務異常回傳錯誤。不要接受表單中的使用者 ID。
- `AuthenticationProvider.Methods` 可先取得 `LocalAuthentication{}.Methods` 的結果，再往 `LoginMethods.External` 加入 `upstreamoidc.Method(service, tenant, providerID, label)`。只提供上游登入時可省略 `Password`。`Config.RequireMFA`、`prompt=login` 或有 `max_age` 的請求須有能證明本機驗證強度與時間的登入方式，內建橋接此時不列出外部選項。
- 外部登入要另外套用 `modules/identity/oidc` 遷移。設定固定回呼 `{issuer}/external/callback`、KeyRing、共用 StateStore、LinkTx 與既有帳號連結。上游探索與 code 交換在 OP 交易外完成。若未綁定帳號，先走宿主的明示綁定程序，再重新授權。測試的本機 HTTPS IdP 與記憶體狀態只用於單程序驗證。

## MCP 與動態註冊

兩個開關都預設關閉。[官方 SDK 整合測試](mcp_test.go) 包含可執行的 Streamable HTTP Server 與 Client，示範探索、註冊、登入同意、呼叫工具、權限撤銷及 Refresh 重放。

1. 設定 `Config.MCP`，例如 HTTPS 資源 `https://tools.example.org/mcp`，允許的 Scope 須包含在 `Config.Scopes`。使用 `server.ProtectMCP(stream, "api.read")` 保護 Host 自己的 HTTP Handler。將資源和 `/.well-known/oauth-protected-resource/mcp` 導到這個 Handler，將 `/.well-known/oauth-authorization-server/t/{tenant}` 及 Tenant 路徑導到 OP。包裝器也會將其他路徑交由同一個 OP 處理。
2. 註冊 Client 時把 `resource` 設為相同網址，Scope 僅選 MCP 允許的項目。授權及兌碼都送精確的 `resource`，Refresh 若省略則沿用。每次請求重新授權 `mcp.access`。工具從官方 SDK 的 `auth.TokenInfoFromContext` 取回使用者、Scope 與 `Extra["tenant"]`，仍須自行執行操作及 owner 授權。
3. 需要自動註冊時設定 `Config.DCR`，包含 `Admit`、`MaxClients`、`Scopes` 和選用的 `Resource`。`Admit` 要在 Host 實作準入與限制頻率，`Authorize` 另檢查 `client.register`。不設定 `Resource` 時只能註冊含 `openid` 的一般公開 Client。停用後不再公告 `registration_endpoint`。停用註冊不會撤銷既有 Client。
4. `POST {issuer}/register` 接收 JSON，最多 64 KiB。例如 `{"redirect_uris":["http://127.0.0.1:47231/cb"],"token_endpoint_auth_method":"none","grant_types":["authorization_code","refresh_token"]}`。所有回呼精確比對，loopback 登錄與授權時的連接埠須一致。未要求 Refresh 時只允許授權碼。此入口不發放 Client Secret，也不提供註冊管理權。

## 管理 API

視需要把 `Server.Admin(origin, session)` 的 Handler 掛載到 `/t/{tenant}/api/v1/oidc-admin/`。Host 必須在 `AdminSession` 驗證獨立管理 Session、MFA、寫入請求的 CSRF，回傳已綁定該租戶管理使用者的情境。寫入另需同源 `Origin` 與 `application/json`。未掛載時該路徑回 404。

| 操作 | 相對路徑 |
|---|---|
| GET | `capabilities`、`issuer`、`keys`、`scopes`、`audiences`、`claim-mappings` |
| GET | `clients`、`clients/{id}`、`grants`、`consents`、`sessions`、`audit`、`operations/{id}`。清單用 `after` 接續 `next` |
| POST、PUT | POST `clients` 建立，PUT `clients/{id}` 送完整設定與現有 `revision` |
| POST | `clients/{id}/enable`、`clients/{id}/disable`、`clients/{id}/rotate-secret` 及 `grants`、`consents`、`sessions` 各自的 `/{id}/revoke`。內容如 `{"revision":1}` |

建立機密 Client 的 JSON 範例：

```json
{"id":"reports","name":"Reports","kind":"confidential","redirectUris":["https://rp.example.org/cb"],"scopes":["openid"]}
```

機密與服務 Client 的密鑰只在建立或輪替成功時顯示。過期版本回 409。收到 `UOW_COMMIT_UNKNOWN` 時，保留 `operationId` 並以原管理者查詢 `operations/{id}`，無紀錄仍不能視為回滾。切勿自動重送。對帳不返回原密鑰，如有必要，確認當前版本後重新授權輪替。

目前 `audit` 僅列出管理操作紀錄。已驗項目與缺口見[實作驗證紀錄](../../docs/evidence/oidcserver-implementation.md)。
