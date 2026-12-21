# OIDC Server（開發中）

本目錄是選配的 Go 子模組。既有 Identity 與 Organization 不需要安裝此子模組。尚未發行，不提供獨立執行檔或管理前端。外部登入用戶端位於 `modules/identity/oidc`。

## 僅使用既有 JWT 的部署

封閉網路或只需本機驗證的服務可繼續使用 [Identity](../identity/README.md)。維持現有 Issuer、Audience、`keyring.PurposeJWTSigning`、Session 資料和有效期政策，使用 `Service.Login`、`Service.AccessTokenVerifier()`、`Service.Refresh` 和 `Service.RevokeSession`。不需要安裝此子模組、設定 OP 金鑰、套用 OP 遷移或連到探索端點。[獨立測試](../../tests/compatibility/jwt/jwt_compat_test.go)只套用 Identity 遷移。

並存時保持原有 API 的 JWT 驗證管線。OP 使用專屬簽章用途，對使用者及服務配置獨立受眾。不要把 OP 的 ID Token 或 Access Token 當成本機 JWT，或在驗證失敗時改用另一套驗證器。原有憑證仍須符合時效、帳號及撤銷政策。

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
3. 將 `&oidcserver.Module{Tenants: configs}` 註冊到 Root，預設使用 JSON 互動，啟動後取得 `Server(tenant)`。掛載在 `/t/{tenant}/`，保留完整路徑。Host 負責 HTTPS、可信來源、逾時及限流。不要外包一層 UOW。可從 `.well-known/openid-configuration` 讀取端點。
4. 需要 HTML 時，另從獨立的 `github.com/pangolin-framework/pangolin-ui/modules/oidcserver` 匯入 `oidcui` 並一同註冊 `&oidcui.Module{}`。直接建立 Server 也可將 `oidcui.New(nil)` 成功回傳的呈現器傳給 `Config.UI`。調整單一畫面可將 `fs.FS` 傳給 `oidcui.Module.Overrides`，以 `login.html`、`mfa.html`、`consent.html` 或 `logout.html` 取代對應內容，外層表單仍由 `pangolin-ui` 提供。完整替換時改用直接相依 `oidcserver.Module` 的宿主模組，在 `PostConfigure` 以 `ReplaceContract` 註冊 `InteractionUI.Render(context.Context, View)`。自訂頁必須以 POST 送至 `View.Action`，保留 `csrf` 及各步驟欄位。Renderer 是受信任的應用程式碼，不應保存請求情境或記錄憑證。
5. 純 JSON 互動可直接呼叫 `oidcserver.New` 並讓 `Config.UI` 為 nil，或在有 UI 時送 `Accept: application/json`。仍須保存 Cookie，使用同源 POST 與當次證明。測試的記憶體金鑰、低成本密碼設定、允許所有操作的回呼及 `X-Test` 標頭只供隔離測試。

## 宿主 Session 與外部登入

在宿主組裝時，將同一個 `identity.Service` 和建立它的 `identity.Config` 傳給 [identityadapter.New](identityadapter/adapter.go)，把結果設為每個租戶的 `Config.Identity`。Adapter 沿用原時鐘、閒置期限、`TTLResolver` 及 `RequireTOTP`。瀏覽器用 `VerifySession`，背景查核用 `ListSessions` 及 `GetAccount`，不延長閒置期限。後者的查詢量隨帳號的 Session 數量增加。

單一程序可使用 `identityadapter.New` 的記憶體 Challenge 儲存。跨節點請使用 `identityadapter.NewWithChallenges(svc, cfg, identityadapter.ChallengeStore{Store: db})`，其中 `db` 是同租戶的 OP Store。透過 `identity.NewServiceWithMFA` 替換第二因素驗證器，或以 `LoginMethods.MFA` 注入其他登入來源。

帳號綁定由宿主已登入的帳號設定處理。OIDC 登入進入 `mfa` 時使用回應的 `action`、新 CSRF 及單一 `code` 欄。收到 `invalidFactor` 時沿用原互動並更新 CSRF。OP 不提供綁定端點。

自訂來源實作 [Identity](authentication.go) 的 `VerifySession`、`CheckSession`、`RevokeSession`。本機密碼登入另由 `PasswordAuthenticator` 提供，登入結果只傳回本機 Session 憑證。

`oidcserver.Module` 在 Root DI 匯出兩個登入契約，預設使用 `OPSession` 和 `LocalAuthentication`。與登入畫面分開替換，完整啟動與回呼案例見 [bridge_test.go](bridge_test.go)。

- `SessionResolver.Resolve` 取得本機 Identity Session Token。宿主可讀取自己的已驗證 Cookie，沒有宿主登入時再委派給 `OPSession{}.Resolve`。若同時有兩種 Cookie，務必讓使用者剛完成的重新登入能在同意步驟取得同一個 Session。沒有 Session 回傳空字串，權威服務異常回傳錯誤。不要接受表單中的使用者 ID。
- `AuthenticationProvider.Methods` 可先取得 `LocalAuthentication{}.Methods` 的結果，再往 `LoginMethods.External` 加入 `upstreamoidc.Method(service, tenant, providerID, label)`。只提供上游登入時可省略 `Password`。`Config.RequireMFA`、`prompt=login` 或有 `max_age` 的請求須有能證明本機驗證強度與時間的登入方式，內建橋接此時不列出外部選項。
- 外部登入要另外套用 `modules/identity/oidc` 遷移。設定固定回呼 `{issuer}/external/callback`、KeyRing、共用 StateStore、LinkTx 與既有帳號連結。上游探索與 code 交換在 OP 交易外完成。若未綁定帳號，先走宿主的明示綁定程序，再重新授權。測試的本機 HTTPS IdP 與記憶體狀態只用於單程序驗證。

## MCP 與動態註冊

兩個開關都預設關閉。[官方 SDK 整合測試](mcp_test.go) 包含可執行的 Streamable HTTP Server 與 Client，示範探索、註冊、登入同意、呼叫工具、權限撤銷及 Refresh 重放。

1. 設定 `Config.MCP`，例如 HTTPS 資源 `https://tools.example.org/mcp`，允許的 Scope 須包含在 `Config.Scopes`。使用 `server.ProtectMCP(stream, "api.read")` 保護 Host 自己的 HTTP Handler。將資源和 `/.well-known/oauth-protected-resource/mcp` 導到這個 Handler，將 `/.well-known/oauth-authorization-server/t/{tenant}` 及 Tenant 路徑導到 OP。包裝器也會將其他路徑交由同一個 OP 處理。
2. 註冊 Client 時把 `resource` 設為相同網址，Scope 僅選 MCP 允許的項目。授權及兌碼都送精確的 `resource`，Refresh 若省略則沿用。每次請求重新授權 `mcp.access`。工具從官方 SDK 的 `auth.TokenInfoFromContext` 取回使用者、Scope 與 `Extra["tenant"]`，仍須自行執行操作及 owner 授權。
3. 需要自動註冊時設定 `Config.DCR`，包含 `Admit`、`MaxClients`、`Scopes` 和選用的 `Resource`。`Admit` 要在 Host 實作準入與限制頻率，`Authorize` 另檢查 `client.register`。不設定 `Resource` 時只能註冊含 `openid` 的一般公開 Client。停用後不再公告 `registration_endpoint`。停用註冊不會撤銷既有 Client。
4. `POST {issuer}/register` 接收 JSON，最多 64 KiB。例如 `{"redirect_uris":["http://127.0.0.1:47231/cb"],"token_endpoint_auth_method":"none","grant_types":["authorization_code","refresh_token"]}`。所有回呼精確比對，loopback 登錄與授權時的連接埠須一致。未要求 Refresh 時只允許授權碼。此入口不發放 Client Secret，也不提供註冊管理權。

## 設定 Client 認證、同意和登出

公開與 MCP Client 必須使用 PKCE，其他機密 Client 建議使用。使用時，授權請求傳送 `code_challenge_method=S256` 和對應的 `code_challenge`，換碼時送出原始 `code_verifier`。互動式機密 Client 預設用 `client_secret_basic`。若需在 Token 端點用表單傳送密鑰，將 `tokenEndpointAuthMethod` 設為 `client_secret_post`。每次只用登記的方式，內省與撤銷仍使用 Basic。禁止記錄表單密鑰。

預設逐次確認同意。非 MCP 的互動式 Client 可啟用 `reuseConsent`。此後 `prompt=none` 只會沿用相同 Session、帳號、Client 版本、owner 權限、MFA 狀態、回呼及相同 Scope 順序的有效同意。收到 `login_required` 或 `consent_required` 時請重新啟動互動流程。撤銷原同意後，OP 會拒絕衍生授權。需要即時撤權的資源端應使用內省。

登出時一律要求同一個 Session 確認。未帶 `id_token_hint` 時請省略 `post_logout_redirect_uri`。本機登出成功時 HTML 顯示 `signed-out`，JSON 介面回傳 HTTP 204。自訂 `InteractionUI` 需支援這個無表單步驟。

`expiresAt` 是同意可沿用的截止時間（Unix 秒），0 表示不可沿用。`prompt=consent` 仍需使用者確認。登出可覆寫 `signed-out.html`，提示不存在時禁止返回 RP。詳見 [跨節點驗收](compatibility_test.go)。

## 設定 ID Token 與 UserInfo 的資料揭露

升級前先確認既有 RP 是否讀取 ID Token 的 `tenant_id`。預設會省略該欄位。互動式非 MCP Client 可用 `includeTenantID: true` 明確開啟。Access Token 仍保留租戶欄位。調整政策會更新 Client 版本，既有授權需重新取得。

在 Root 的 `PostConfigure` 分別以 `ReplaceContract` 替換 `ACRProvider` 和 `UserInfoClaimsProvider`。直接使用 `New` 時改用 `Config.ACR`、`Config.UserInfo`。兩者預設不提供額外資料。

- ACR 只能來自已驗證的 Session。所有節點應公告一致的支援值。不可照抄 `acr_values` 或推測上游驗證強度。必要的 `acr` 條件無法滿足時會拒絕授權。
- 要讀取姓名，將 Client 的 `userInfoClaims` 設為 `["name"]`，並在授權請求的 `claims` 參數傳入 `{"userinfo":{"name":{"essential":true}}}`。經使用者同意後，以 `Authorization: Bearer` 標頭呼叫 UserInfo。OP 重新檢查授權和 `claim.issue`。也可使用 `application/x-www-form-urlencoded` 的 POST 表單傳送 `access_token`。請勿混用兩種方式或把 Token 放在網址中。

自訂同意頁應顯示 `View.IncludeTenantID` 和 `View.UserInfoClaims` 所代表的揭露項目。登出錯誤頁按 `View.LogoutError` 顯示固定原因，避免輸出 Token 或回呼網址。

實作 [Claims 契約](claims.go) 時，依 Tenant 固定宣告支援項目。`SupportedACRs` 回傳不重複的非空識別值。`ResolveACR` 取得已驗證的主體、Session ID、驗證時間與 MFA 狀態，無可信證據時回傳空字串。`SupportedUserInfoClaims` 目前只接受空清單或 `["name"]`。`UserInfoClaims` 在唯讀 UOW 內按 Tenant、Client、Subject 和 Owner 查詢授權範圍內的資料，姓名無法提供時留空，權威查詢錯誤須回傳 error。Provider 為並行共用的 Singleton，不可保存請求情境。參考 [DI 接線](bridge_test.go) 和 [跨節點案例](compatibility_test.go)，範例資料僅供隔離測試。

管理 API 的揭露政策受 `client.policy` 控制。請在所有節點部署一致的 Provider 和 Client 設定。當一個節點無法辨認先前已證明的 ACR 時，會拒絕兌碼。停用姓名來源前應先移除相依 Client 的揭露設定。UserInfo 不支援以 `pg_` ID Token mapping 提供姓名。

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

用 `oidcserver.AdminOpenAPI()` 取得[管理契約](admin.v1.openapi.json)的獨立副本。Host 決定是否提供文件下載。若要查詢必要稽核，部署時須在 `audit.MigrationsFor` 後套用 `audit.ChainMigrationsFor`，再用應用程式角色的連線呼叫 `audit.NewManager`，把回傳的 Manager 設定到 `Config.AuditReader`。未提供讀取服務時 `GET audit` 回 404，必要稽核仍須寫入。

`GET audit` 接受 `action`、`actor`、`result`、`resourceHash`、`from`、`to` 和 `after`。時間為 RFC 3339，起訖皆包含，資源用 64 位十六進位摘要。回傳目前租戶的 OIDC 事件，先檢查 `audit.read`，再逐項以事件 ID 驗權，不提供原始紀錄或擴充欄位。`after` 使用上次的 `next`，是即時分頁的位移量。新增事件可能改變排序位置。

## 單一 owner 與角色投影

搭配內建 Organization 時，將 [database.CatalogMembership](database/membership.go) 設為 `OwnerPolicy.Membership`。注入既有會員資格 Provider、租戶 Authority 和資料庫方言。它在目前 UOW 使用中立目錄版本與租戶資格版本比對授權，每次仍呼叫會員資格 Provider。組裝範例見 [TestOwnerAcrossNodes](authority_test.go)。

只需租戶權限的應用可省略 `Config.Owners`。需要組織隔離時，由宿主以 Client ID 對應一筆 `OwnerPolicy`，指定同租戶的 `Ref`、`Membership`、`Permissions` 和 `Permission`。不能在授權網址或註冊內容指定 owner。`scope.MembershipChecker` 必須在退出再加入後給予新版本。`policy.PrincipalAuthorizer` 必須檢查指定主體的目前權限。宿主另以 `Config.Authorize` 的 `owner.access` 檢查治理限制，`Access.Owner` 是已設定的完整資源範圍，`Resource` 是需要的權限。

同意頁會顯示 owner ID。授權繫結 owner、權限和會員版本，變更或移除繫結會使既有組織授權失效。Claim 解析器只可查詢 `Access.Owner` 中該主體的角色。MCP 工具可從 `Extra["owner"]` 取得指定的 `scope.ScopeRef`，未指定時為零值。工具仍需自行查驗實際資料歸屬。見[整合範例](owner_test.go)。

## 登入外觀及回呼

每租戶的 `Config.Brand` 支援語言 `zh-Hant`、`en`、`ja`，預設配色 `dawn`（晨光藍砂）和背景 `mist`，也可選 `plain`。舊配色識別仍可傳入，預設頁面統一使用晨光藍砂。Logo 僅接受 1 至 48 個英數、底線或連字號，宿主提供同源的 `/oidc-brand/{Logo}.svg`。實作 `interactionui.StylesheetProvider` 才提供 `{issuer}/login.css`。預設頁面同時實作 `interactionui.Navigator`。原生表單只送到同源。瀏覽器導覽型 POST 透過無腳本頁面與備用連結前往已驗證的 RP 或上游登入頁。JSON 客戶端仍按 303 處理，應自行管理 Cookie，避免記錄帶有 code 的 Location。

## 期限與清理

`Config.Lifetimes` 為全零時，互動、授權碼、Access Token、ID Token、Refresh Token、家族上限、過期保留時間依序為 600、300、900、600、3600、86400、86400 秒。自訂時必須填完七項。既有家族沿用儲存的上限，早於此欄位的授權沿用一天。Identity Session 仍受 Identity 的有效期和閒置政策限制。

由宿主在沒有既有 UOW 的背景工作呼叫 `Server.Cleanup(ctx, cursor, limit)`。從 `oidcserver.Cursor{}` 開始，每次掃描單一類別的 1 至 500 筆，只在成功時保存 `Batch.Next`，其 `Kind` 為空代表掃完。失敗或提交未確認時保留原游標。也可使用有 `clock.TimerClock` 的 `Server.RunCleanup(ctx, interval, limit)`，每個間隔做一頁，遇錯停止，宿主負責取消、等待和重新啟動。

清理以租戶、類別、ID 及版本條件刪除。家族到期後另保留最長 Access Token 期限與保留時間，刪除 grant 後才清理對應 code、Refresh 摘要與同意。操作對帳保留 30 天再加保留時間。無法確定期限的歷史 Session 或對帳列會保留。此工作不刪除 Client、DCR 額度、Identity 資料或平台稽核。已驗項目與限制見[實作驗證紀錄](../../docs/evidence/oidcserver-implementation.md)。
