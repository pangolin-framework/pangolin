# panGOlin-framework｜OIDC Server 模組規劃書

| 項目 | 決議 |
|---|---|
| 文件狀態 | In progress。見[目前實作與測試範圍](../docs/evidence/oidcserver-implementation.md)。首版管理功能以 API 交付，`pangolin-ui` 管理後台列入[後續規劃](../ROADMAP.md#pangolin-ui-管理後台)，版本未定 |
| 目標 | 應用可透過選配模組成為 OpenID Provider（OP）與 OAuth 2.0 Authorization Server（AS），讓多個應用共用同一租戶的登入 |
| 已確認選型 | `github.com/luikyv/go-oidc v0.25.0`、每 Tenant 獨立 Issuer、Headless JSON 互動。框架只提供協定及管理 API，畫面由宿主負責 |
| 評估基線 | [VERSION](../VERSION) 為 `0.9.0-dev`。初測 `1cad79b`，合併 develop `c0def49` 後以 `e594452` 補驗交易與值物件。未指定發行版或日期 |
| 驗證來源 | [實測紀錄與重現方法](../docs/evidence/oidcserver-feasibility.md)，含三庫雙程序、Nested 復原、稽核與 Outbox 故障、提交結果對帳、五種值物件、兩個 Go 版本、官方 Config OP、登出公告、雙 UI 裝配、瀏覽器測試、獨立倉庫本機 CI、Release Artifact、模組封裝與乾淨安裝 |

## 1. 交付邊界

以公司內的報表和工單系統為例。使用者第一次開啟報表，經本租戶的登入頁完成身分驗證與同意。之後開啟工單系統，可沿用有效的 OP Session。兩個應用各有獨立的 Client、允許的回呼、授權紀錄與 Token。撤銷報表的委託不影響工單系統。從 OP 登出則終止該 Session 及依附它的使用者授權。

| 首次交付 | 支援範圍 |
|---|---|
| 使用者登入 | Authorization Code、PKCE S256（公開與 MCP Client 必須使用，其他機密 Client 建議使用）、SSO、MFA 銜接、同意與拒絕、RP-Initiated Logout。Session 取得與登入方式可分別經 DI 替換 |
| MCP 與 DCR | 兩項均在本次實作，預設關閉，可獨立啟用。MCP 提供 HTTP 授權及受保護資源探索，DCR 提供受限的公開 Client 註冊。詳見 §4.1.5 |
| 服務授權 | 機密 Client 的 Client Credentials，獨立 Service Principal、API audience 和 Scope 上限 |
| 協定 | Discovery、JWKS、Token、UserInfo、Refresh Token 輪替及家族撤銷、Introspection、Revocation |
| 管理 API | 可選的版本化管理入口，涵蓋 Client 與密鑰、Scope／Audience、Claims、同意與授權、Session 關聯、Issuer／公鑰狀態、稽核及操作對帳。首版不掛載管理頁面或靜態資產 |
| 可擴充性 | 租戶與指定組織的 Claims、角色投影、Headless 互動、登入方式與 MFA Provider 替換、三庫共用程式碼 |

不開放 Implicit、Hybrid、Resource Owner Password Credentials、PKCE plain 或未登錄回呼。Device Flow、DPoP、PAR、FAPI、跨 RP 前後通道登出及跨租戶 SSO 均在本次範圍外。回呼預設精確比對 HTTPS。DCR 公開 Client 另支援登錄時指定連接埠的本機 loopback HTTP 回呼，不接受任意 port 或自訂 URI。

### 決策依據

- [既有 OIDC Client](../modules/identity/oidc/README.md)保留外部登入、帳號綁定及來源角色同步。它可作為上游身分來源，只有成功建立本機 Identity Session 才能進入下游授權。上游 Token、issuer、群組與角色不直接轉發。
- 選用 [luikyv/go-oidc](https://pkg.go.dev/github.com/luikyv/go-oidc@v0.25.0/pkg/provider) 的理由是已驗證能替換授權儲存、接入 Identity、分步互動、控制簽章及組合 HTTP 路由。保留獨立 RP 做互通測試。套件升級要重跑下述路由、交易、撤銷及相容性案例。
- [ADR21 §6](../docs/adr/ADR21-v082-framework-gap-remediation.md) 將 MCP 的完整 AS 排除於 v0.8.2。本案採獨立子模組，避免改變原發行承諾。正式實作前依[實作規範](panGOlin-framework_實作規範書.md) §2、§3、§5、§7、§8、§13、§14、§16 增列 OP 專有契約及測試，另立 ADR。正式 ID、排程與交付映射依[里程碑規劃書](panGOlin-framework_里程碑規劃書.md)維護。SEC-001／A12 的驗簽證據只覆蓋驗證端。

## 2. 模組邊界與裝配

建議目錄為 `modules/oidcserver`，獨立 `go.mod`。根模組不依賴該套件，也不要求啟用上游 OIDC、Organization 或外部服務。以下名稱是擬新增的責任邊界。

| 擁有者 | 責任與相依 |
|---|---|
| oidcserver 根模組 | 編譯期註冊、Root DI、組態驗證及生命週期。明示相依公開契約擁有者 |
| identityadapter | 由宿主注入既有 Identity Service 和同一份組態，轉換 OP 的 Session、登入與撤銷契約。既有模組不依賴 OP |
| application／domain | §3 的值物件、Client、互動、授權、撤回與到期規則。以小型 Port 存取 Identity、權限、Claims、金鑰及持久層，公開 API 不出現第三方型別 |
| protocol | 唯一接觸 go-oidc 的 Adapter。持有每個 Issuer 的不可變設定，轉換 AuthManager、GrantManager、RefreshTokenManager、LogoutManager、Claims 和 JTI 回呼 |
| database | 依據 [database](../persistence/database/README.md) 與 UOW 組裝 EntityMeta、Repository、三套遷移與並發條件更新。只寫本模組資料。選配的 CatalogMembership 透過目前 UOW 唯讀查詢中立 Scope 目錄版本 |
| HTTP／互動流程 | 明確路由白名單、互動狀態機銜接、同源表單與 Headless JSON、Cookie、CSRF、大小及期限限制、回應緩衝、敏感資料遮罩 |
| 互動資料 | `oidcserver.Interaction` 表示待完成步驟，`LoginProvider` 列出本次可用的外部登入方式 |
| adminapi | 獨立的管理 HTTP 入口，透過 Application 執行查詢與命令，負責版本化 DTO、Problem Details 與操作結果。無前端相依 |


**啟動。** 先驗證 HTTPS 公開基底、Issuer 與租戶一對一、簽章用途及有效 key、Token 期限、Client/Scope/Audience 政策和必要 Provider。資料庫相容性由啟動檢查確認，遷移由部署工具執行。驗證失敗阻止 Ready。未開啟模組時不掛路由、不啟動清理工作、不要求 OP schema。

**執行。** Singleton 只保留安全共用的設定與 Port。透過每次操作的 context 傳入身份、Scope、UOW 和狀態。禁止以 Header 或 DTO 直接建立可信租戶。尚無使用者的協定步驟以已配置、權限受限的租戶服務身分進入，後續另驗證實際 Client、帳號與 owner。服務身分不可取得使用者授權。會發行憑證、回寫 Cookie、重新導向或交付一次性秘密的寫入入口，由 §6 指定的最外層操作掌握回應送出時機。

**停止。** 停止接入、停止清理認領、等待有界的交易完成，反序釋放自有資源。共享 DB、Clock、Keyring 由原擁有者管理。不得持有跨頁面的 UOW 或連線。

## 3. 每租戶一個 Issuer

公開範例為 `https://login.example.com/t/acme`。路徑鍵由部署登錄，對應不可重派的租戶識別，顯示名稱變更不得改寫 issuer。租戶移除後保留名稱及信任歷史，避免舊的 `(iss, sub)` 被新租戶接收。對外產生 URL 一律用設定值，未知租戶、別名、歧義編碼與非信任代理提供的 Host 均拒絕。

| Issuer 下的路徑 | 方法 | 授權與行為 |
|---|---|---|
| `/.well-known/openid-configuration`、`/jwks` | GET | 公開。只公告啟用的能力，JWKS 僅含公開金鑰 |
| `/authorize` | GET、POST | 檢查 Client、redirect URI、response type、Scopes 及適用的 PKCE 條件，啟動互動 |
| `/authorize/{interaction}` | POST | 受瀏覽器綁定、期限與 CSRF 保護的互動續行。拒絕任意 GET 完成授權 |
| `/external/callback` | GET | 只消耗已綁定的上游回呼，取得本機 Session 後續行同意步驟 |
| `/register` | POST | 僅在啟用 DCR 時提供，依 §4.1.5 受理公開 Client |
| `/token` | POST | code、refresh_token、client_credentials。按已登錄 Client 類型驗證 |
| `/userinfo` | GET、POST | 有效的使用者 Access Token 和 openid 授權，核對目前資格 |
| `/introspect`、`/revoke` | POST | 驗證呼叫者並限制可查詢／撤銷的 Client、資源與 grant |
| `/logout` | GET、POST | GET 顯示確認，已驗證的 POST 完成登出。只回已登錄的 post-logout URI |

**與既有 HTTP 管線的接點。** 實作規範 §3.2 的一般 GET 採唯讀。授權起始、登出確認頁和外部回呼使用 §18 的明列例外，以短交易建立待續互動、關聯有效 Session 或消耗外部 state。`prompt=none` 可依仍有效的同意及 Session 發碼。GET 不得新增或擴大同意、完成登出或撤銷授權。Discovery、JWKS 與資源探索保持唯讀。§3.3 的 Problem Details 繼續適用於管理介面，對外協定的回呼及錯誤欄位另列於正式規範。

**Discovery 轉接是必要條件。** [OIDC Discovery §4.1](https://openid.net/specs/openid-connect-discovery-1_0.html#ProviderConfig) 要求外部路徑為 `/t/acme/.well-known/openid-configuration`。在 [v0.25.0 路由](https://github.com/luikyv/go-oidc/blob/v0.25.0/internal/discovery/api.go) 下，掛載移除租戶前綴後，僅於內部將此請求轉至 `/.well-known/openid-configuration/t/acme`。其他協定端點只移除前綴，禁止重複拼接、公開內部路徑或修改回傳的 issuer。官方測試已重現原始失敗及轉接後成功。

### Client 管理與 Scope

管理操作使用框架自己的管理 API 及 Problem Details，協定端點遵循 OAuth/OIDC 錯誤格式。管理入口需要本租戶權限、資源層檢查與必要稽核。跨租戶支援人員走獨立 Host 流程。一般管理者不能取得其他租戶清單或私鑰。

- 建立時固定 Client 類型、識別實例、可用 grant、精確回呼集合、可用 audience、業務 Scope、Claims 與需要的同意政策。公開 Client 無密鑰，機密 Client 預設採 `client_secret_basic`，互動式機密 Client 可改登記 `client_secret_post`，兩者在 Token 端點互斥。內省與撤銷不接受表單密鑰。機器與互動式 Client 分開登錄。
- 只在建立與輪替成功後回傳一次新密鑰。使用不可逆驗證值、受保護的密鑰材料與常數時間比較，清單及日誌永不回傳原文。更新必帶預期 revision，衝突回 409。停用、密鑰或信任政策變更使舊互動和授權失效，重新啟用不復活舊憑證。
- [套件的 Client 查詢](https://github.com/luikyv/go-oidc/blob/v0.25.0/internal/client/util.go)先查靜態清單。採用已驗證的不可變 Client 快照與 `WithClientSecretVerifier`，每次以權威 revision 決定可用設定。只在配置變更後替換快照，舊實例在完成授權前仍須核對 revision。禁止以開啟公開 DCR 解決內部管理需求。
- OAuth Scope 是委託的能力名稱，資源 ScopeRef 是資料 owner。核准的能力取請求、Client 上限、使用者或服務的現行權限及使用者同意的交集。機器沒有使用者同意步驟。未知或越權的 Scope 直接拒絕，Refresh 不得擴權。

### 領域值物件與資料轉換

依[實作規範 §4.1](panGOlin-framework_實作規範書.md#s-4.1)，下列五型別直接嵌入 `domain.ValueObject`，使用私有不可變欄位與值接收者。建構與從資料庫、DTO 還原時執行 `domain.Check`。以 `domain.Equal` 比較業務值，`domain.Hash` 僅供程序內的值比較使用，不作為憑證摘要。

| 值物件 | 建構與比較規則 |
|---|---|
| `Issuer` | 採已登錄的 HTTPS URL，不含使用者資訊、查詢或 fragment。保留原字串，區分路徑大小寫。與 [OIDC Core 的 Issuer 定義](https://openid.net/specs/openid-connect-core-1_0.html#Terminology)一致 |
| `ClientID` | 非空，拒絕首尾空白，大小寫有別。查詢另綁定租戶與 Client 實例 |
| `RedirectURI` | 首版 Web 回呼採 HTTPS，允許已登錄的查詢，禁止 fragment。依 [RFC 9700 §2.1](https://www.rfc-editor.org/rfc/rfc9700.html#section-2.1) 精確比對，`%2F`、`%2f` 和 `/` 不互換 |
| `ScopeSet` | 以 `domain.Set` 保存逐項驗證的 Scope 名稱。按 [RFC 6749 §3.3](https://www.rfc-editor.org/rfc/rfc6749.html#section-3.3) 解析空格分隔的 token，名稱區分大小寫。參數缺省由流程先決定預設值 |
| `AudienceSet` | 使用不同於 Scope 的元素型別，保留每個非空識別字的大小寫。依 [RFC 7519 §4.1.3](https://www.rfc-editor.org/rfc/rfc7519.html#section-4.1.3) 解析單一字串或陣列，再檢查用途與允許的接收者 |

兩種集合建構時都必須至少有一個元素，透過 `NestedValues` 納入子值驗證。內部集合忽略順序、相等元素只保留一筆。HTTP、JWT、資料庫與版本化事件各自明列投影欄位，固定集合輸出順序。先依各輸入格式處理非法值及重複鍵，不以集合去重掩蓋格式錯誤。不得直接把私有欄位交給預設 JSON 編碼器。

## 4. 使用者流程與可替換介面

### 4.1 登入、同意與登出

```mermaid
sequenceDiagram
    participant RP as 應用
    participant OP as 租戶 OP
    participant ID as Identity
    participant DB as OP 儲存
    RP->>OP: authorize，state、nonce、S256 challenge
    OP->>DB: 驗證 Client 並保存短效互動
    OP->>ID: 驗證現有 Session 或執行登入與 MFA
    ID-->>OP: 已驗證帳號、Session、驗證時間
    OP->>OP: 查核 owner、權限及同意
    OP->>DB: 完成互動，保存 code 與授權關係
    DB-->>OP: Commit 成功
    OP-->>RP: 已登錄的回呼，code、state、iss
    RP->>OP: token，code、verifier、Client 憑證
    OP->>DB: 重驗並原子消耗 code，記錄發行與稽核
    DB-->>OP: Commit 成功
    OP-->>RP: ID Token、Access Token、可選 Refresh Token
```

**互動邊界。** 登入、補驗、同意與登出確認均由 OP 決定下一步，宿主依 JSON 呈現。上一個應用的同意不自動授予下一個應用。支援同租戶有效 Session 的 SSO，依使用者、Client、owner、Scope 集合與政策版本辨認既有同意。要求重新登入、驗證時間過舊或 MFA 強度不足必須再次驗證。

**登入銜接。** 既有 [Identity HTTP Handler](../modules/identity/http/handler.go) 的登入成功回應包含完整 AuthTokens。OP 透過 `AuthenticationProvider` 呼叫 Identity，只將本機 Session 放進受保護的 Cookie。禁止向 RP 或 Headless 回應轉交內部 Access／Refresh Token。外部登入須將上游 callback 對應到同一待續互動，分開管理上下游的 state、nonce 和 PKCE。帳號建立或綁定尚未完成時不簽發下游 code。

**Headless API。** 使用相同狀態機。回傳僅限當前步驟的短效互動識別、步驟名稱、必要顯示資料、CSRF 證明及允許操作。登入、驗證及同意以 POST 續行。提交者不得覆寫 issuer、subject、redirect、owner 或最終 Claims。前端可替換畫面，不可自行宣告成功。使用同源、安全 Cookie、明確 Path、HttpOnly、Secure、SameSite、來源檢查與一次性 CSRF，登入後更換 Session 與步驟證明。禁止在 URL 或前端儲存區放入 Identity 憑證。

**協定細節。** `prompt=none` 不顯示 UI，缺登入或同意回相應錯誤。預設逐次同意。非 MCP 互動式 Client 明示 `reuseConsent` 時，僅對同一 Session、使用者、Client 版本、owner 權限、MFA、回呼及相同 Scope 序列沿用有效同意，衍生授權不得延長原同意，撤銷原同意後一併拒絕。尊重 `prompt=login`、`prompt=consent`、`max_age`。原樣回傳 state，若收到 nonce 必須綁定並寫入 ID Token。錯誤的 Client 或回呼只在本地回錯，禁止導向未核准位置。合法回呼上的拒絕使用 `access_denied`。使用者端寫入成功、回呼 3xx 及 Set-Cookie 都受提交門檻保護。

**登出。** 驗證 id_token_hint 的簽章、Issuer、Client、使用者與 Session 關聯。核對已登錄的 post_logout_redirect_uri，不接受任意加參數。一律須由同一 Session 確認。未附提示只允許本機登出，附帶回呼或提示無效時拒絕。完成後撤銷本機 Session、關聯授權與 Refresh 家族，清除 Cookie。第三方 RP 自有 Session 的終止需另行整合。[RP-Initiated Logout](https://openid.net/specs/openid-connect-rpinitiated-1_0.html)。本機登出成功回傳 204，錯誤不得反映使用者輸入。

#### 4.1.1 互動回應

`oidcserver.Interaction` 提供當次 `step`、`action`、`csrf` 和該步驟需用的資料。表單續行與 JSON 互動共用同一瀏覽器的 Cookie。授權、外部登入與登出轉址由協定決定。

#### 4.1.2 宿主整合

宿主自行處理畫面及導覽。當前可用的密碼登入方式、外部 Provider、授權範圍、資源與揭露欄位來自 OP，前端不決定是否需要 MFA 或同意。

#### 4.1.3 表單、MFA 與來源檢查

- **首次登入**只提交帳號和密碼。後端依帳號與既有政策決定是否補驗。既有 Headless 可一次提交帳號、密碼及 TOTP 或復原碼，兩種第二因素不得同填。
- **登入補驗**由 [Identity](../modules/identity/challenge.go) 驗證帳密後發出五分鐘有效的一次性 Challenge。OP 透過 `MFAAuthenticator` 綁定原互動，補驗只提交 `code` 和當次 CSRF。驗證碼與復原碼共用同一欄。錯碼可在 Challenge 有效期限內重試。完成驗證後才建立 Session，跨步驟不得保留或重送密碼。
- **帳號綁定**由已登入的本人從帳號設定另行發起。登入 Challenge 不能取得設定權限。OP 不提供綁定或替換驗證器的操作。
- **續行請求**須以 HTTPS POST 提交，驗證 Cookie、當次 CSRF 和與 OP 相符的 Origin。缺少、為 `null` 或不符的來源均拒絕。此檢查不適用於 RP 初次發起的授權請求。

#### 4.1.4 既有 Session 與混合登入

`oidcserver.Module` 擁有 `SessionResolver`、`AuthenticationProvider`。Host 在 `PostConfigure` 以 `ReplaceContract` 分別替換，啟動時解析。直接建構與 Root DI 的組裝方式見[模組指南](../modules/oidcserver/README.md)。

- `SessionResolver.Resolve` 預設從 OP Cookie 取得本機 Session 憑證。宿主可提供既有 Identity Session。空值代表無登入，權威查詢錯誤中止請求。OP 重驗帳號與 Session 所屬、撤權、MFA、新鮮度及 Client 目前權限。符合條件時省略重複輸密碼，仍須判斷同意。`prompt=none` 不顯示畫面。
- `AuthenticationProvider.Methods` 依租戶和 Client 決定本機密碼及上游選項。預設支援帳密、TOTP 及復原碼。選配 `upstreamoidc.Method` 使用既有 Identity OIDC Client。現有上游介面未提供可供 OP 驗證的原始驗證時間及 MFA 證明，要求 `prompt=login`、`max_age` 或強制 MFA 時不提供該上游選項。已啟用 MFA 的帳號不能單靠外部登入取得授權。
- 外部登入先驗證同源續行 POST、步驟、Cookie 及 CSRF，依政策選擇 Provider。在 OP 交易外進行探索與交換。`/t/{tenant}/external/callback` 核對一次性 state、瀏覽器、原互動、Provider、到期與 Client revision。先提交 state 消耗才交換上游 code。未綁定帳號拒絕本次授權。取得本機 Session 後回原互動判斷同意，授權碼、Token 與 issuer 由本地 OP 產生。

#### 4.1.5 MCP HTTP 授權與 DCR

兩項預設關閉。實作以 [MCP 授權規格](https://modelcontextprotocol.io/specification/2026-07-28/basic/authorization)、[RFC 9728](https://www.rfc-editor.org/rfc/rfc9728.html)、[RFC 8707](https://www.rfc-editor.org/rfc/rfc8707.html) 與 [RFC 7591](https://www.rfc-editor.org/rfc/rfc7591.html) 為依據，驗收以[實測範圍](../docs/evidence/oidcserver-implementation.md)為準。

| 功能 | 本次範圍與限制 |
|---|---|
| MCP 探索 | 每個 Server 可設定一個 HTTPS 資源。`ProtectMCP` 保護 Host 提供的 HTTP Handler，401 回傳 `resource_metadata`。受保護資源文件指向該租戶的 issuer，以 `/.well-known/oauth-authorization-server/t/{tenant}` 取得 AS 文件。 |
| 授權 | 預先註冊或 DCR 建立的 MCP Client 需指定同一 `resource`。授權及兌碼精確比對，Refresh 可省略並沿用原資源。MCP Token 限該受眾，須驗證簽章、issuer、租戶、主體、期限、grant、Session、同意與目前權限。工具實作另驗證每一項操作及 owner。 |
| 動態註冊 | 啟用 DCR 才公告 `POST /t/{tenant}/register`。只允許公開 Client，授權碼必須用 S256，依註冊結果決定是否允許 Refresh。登錄 1 至 10 個精確回呼，HTTP 限指定埠的 `127.0.0.1`、`[::1]` 或 `localhost`。不擷取 Client 提交的描述網址。Host 負責準入與速率限制，模組對每租戶持久化數量上限並寫入稽核。 |

### 4.2 租戶管理後台（後續）

以下保留 `pangolin-ui` 管理後台的設計。管理員可直接完成新應用上線、權限調整、密鑰輪替、授權撤回與稽核查證，日常操作無須手動呼叫 API。登入互動頁與後台可分別選配。更換後台不改變 RP 的登入、同意、登出或 Discovery 行為。

以接入報表系統為例，管理員選定租戶後建立互動式機密 Client，填入登入與登出回呼，勾選允許的 Audience、Scope 和 Claims。確認差異並儲存後，取得 Client ID、一次性密鑰與可複製的公開端點。應用完成登入後，管理員可從 Client 詳情找到一筆授權、檢視影響範圍、撤回並用操作識別查核稽核結果。

| 導覽與頁面 | 可執行的工作 | 邊界與例外 |
|---|---|---|
| 總覽與接入資訊 | 固定顯示目前租戶、Issuer、公開端點、可用流程和警示。依權限提供待處理項目及詳情連結 | 各區塊獨立授權。無權看清單者也不顯示數量或名稱。查詢失敗顯示無法取得，避免誤報為零 |
| 應用程式 | 依名稱、ID、類型、狀態搜尋及分頁。建立公開、機密互動式或機器 Client，編輯名稱、精確回呼、登出回呼、同意政策、可用 grant，停用或重新啟用 | 類型與實例建立後固定。公開與 MCP Client 強制 S256，機器模式隱藏回呼與使用者 Claims。停用前列出受影響授權，保留歷史 |
| Client 憑證 | 顯示驗證方式與最近輪替資訊。機密 Client 可輪替並一次取得新 secret | 公開 Client 不提供密鑰操作。建立含憑證的 Client 也須具發行權限。新密鑰只在確認提交後顯示，離頁清除，遺失須重新輪替 |
| Scope 與 Audience | 檢視部署允許的資源與能力，維護每個 Client 的白名單，顯示相依關係與調整前後差異 | 不可擴大部署上限或用 OAuth Scope 指定資料 owner。機器模式拒絕 `openid` 及使用者專屬能力 |
| Claims 與角色 | 選擇核准的映射、輸出目的地與來源，預覽欄位名稱及範例值。啟用 Organization 時選擇單一已授權 owner | 預覽用合成資料。禁止輸入腳本、覆寫保留欄位、列出無權組織或跨 owner 合併角色。租戶模式不顯示組織選單 |
| 同意、授權與 Session | 依 Client、主體、狀態及時間篩選，查看同意範圍、有效期、Session 關聯與 Refresh 家族狀態。可撤回單一 grant 或整份同意 | 撤回 grant 同時撤銷其家族。撤回同意連帶撤銷依附該同意的 grant。顯示離線 JWT 的有效窗。無權終止其他應用的 Identity Session |
| Issuer 與簽章 | 檢視 Discovery、JWKS、簽章演算法、kid、狀態及可用的到期資訊，提供輪替操作指引 | 透過 [KeyRing.List](../security/keyring/keyring.go) 取得指定用途的中繼資料，依租戶縮減欄位。Issuer 對照、簽章私鑰與輪替仍由部署端管理 |
| 操作稽核 | 按時間、操作人、動作、資源及結果查詢，從詳情追溯操作識別及遮罩後的異動 | 使用 [Audit 查詢](../platform/audit/chain.go) 與伺服器固定的 OP 動作清單，限制當前 owner。拒絕任意查全域日誌、敏感原文、修改或刪除紀錄 |

清單提供有上限的分頁、固定排序、空白、載入、失敗與重試狀態。編輯頁提示尚未儲存的變更。停用、輪替及撤回須明示租戶、目標、連帶影響和原因，確認前可取消。預覽與送出間版本改變須再確認。桌面與窄螢幕皆須能操作，支援鍵盤、可見焦點、對話框焦點復原、欄位錯誤關聯與狀態朗讀。文字資源與程式分離，預設版依 [WCAG 2.2 AA](https://www.w3.org/TR/WCAG22/) 驗收。

### 4.3 獨立前端的整合邊界

前端透過版本化管理 API 和 Headless 互動端點整合。Go 模組不依賴前端倉庫、建置成品、模板或 UI 服務註冊。先前的打包原型見[可行性紀錄](../docs/evidence/oidcserver-feasibility.md)，不屬於現行交付契約。

### 4.4 管理 API、路由與安全

建議使用獨立管理來源 `https://admin.example.com`，只掛載管理 API。管理登入沿用 Host 的 Identity 驗證與 MFA 政策，使用獨立的管理 Session。RP 授權、Client 憑證、機器 Token 及 OP 登入 Cookie 都不能單獨取得管理權。管理路徑不列入 Issuer 的 Discovery。

- 管理介面由宿主或獨立專案提供。協定和管理端點不提供靜態資產或 SPA 回應。
- **管理 API** 使用 `/t/{tenant}/api/v1/oidc-admin/`。GET `capabilities` 回傳當前可用操作及政策上限。GET `clients`、`clients/{id}`、`scopes`、`audiences`、`claim-mappings`、`consents`、`grants`、`sessions`、`issuer`、`keys`、`audit` 提供授權後的資料。POST `clients` 建立，PUT `clients/{id}` 一次提交 Client 與其白名單及映射。POST `clients/{id}/disable`、`enable`、`rotate-secret` 及 `sessions/{id}/revoke`、`grants/{id}/revoke`、`consents/{id}/revoke` 各自驗權。首版附版本化 OpenAPI 與錯誤範例，後台替換範例另隨 UI 交付。
- **分權**以 `oidc.admin.access` 控制入口，另分 Client 讀取、建立與編輯、狀態切換、密鑰發行、政策編輯、授權查詢、撤銷、簽章資訊及稽核讀取。各操作預設拒絕。清單及詳情按權限裁剪。一般編輯權不能修改受保護欄位，伺服器檢查實際差異，禁止整份更新繞過分權。以 [EffectivePermissions](../security/policy/README.md) 投影導覽，每次操作另在 Application 重新檢查可信 binding、當前權限與資源歸屬。權威不可用時拒絕操作。
- **瀏覽器防護**涵蓋首版管理 API 的 Cookie、CSRF 與敏感資料保護。後續掛載 SPA 時使用 [AdminSecurityHeadersConfig](../transport/http/security_headers.go)，明設 `IndexCacheControl`、`StaticCacheControl` 及 `ImmutableCacheControl` 均為 `no-store`，避免 SPA 自己覆寫外層設定。禁止第三方腳本。Cookie 採 Secure、HttpOnly、SameSite，寫入檢查來源與 Session 綁定的 CSRF 證明。高風險操作重新確認驗證強度。密鑰不得進入 URL、持久化前端狀態、遙測、錯誤報告或稽核。[OWASP 授權指引](https://cheatsheetseries.owasp.org/cheatsheets/Authorization_Cheat_Sheet.html)與 [CSRF 指引](https://cheatsheetseries.owasp.org/cheatsheets/Cross-Site_Request_Forgery_Prevention_Cheat_Sheet.html)
- **失敗復原**沿用 §3 的 revision 及 §6 的提交規則。401 清除敏感狀態後重新登入，403 更新能力並中止操作，409 保留非敏感草稿並提供差異重載，422 標示欄位，429 提示稍後重試。必要稽核失敗須回滾，查詢稽核頁時只顯示已保存的事件。

#### 管理操作的提交結果與對帳

管理 API v1 沿用 [Problem Details](../transport/http/response.go)。`code` 用於判斷整體錯誤，`operationId`、`transactionCode`、`outcome` 描述本次根交易。若錯誤鏈含結果不明的其他獨立交易，另讀 [`relatedTransactions[]`](../persistence/uow/policy.go) 內各自的三個欄位。以下為遺失 Commit 確認時實測的兩種 HTTP 503。

| `code` | 根交易 `transactionCode` 與 `outcome` | 管理 API 呼叫端處理 |
|---|---|---|
| `UOW_COMMIT_UNKNOWN` | `UOW_COMMIT_UNKNOWN`、`unknown` | 以根 `operationId` 查詢。沒有關聯項目也須對帳 |
| `UOW_COMMIT_UNKNOWN` | `UOW_ROLLED_BACK`、`rolled_back` | 顯示根已回滾，另列結果不明的獨立操作，依各自 ID 去重查詢。禁止將整體顯示為全數回滾 |

規劃在管理前綴提供唯讀 `GET operations/{operationId}`。每次以新操作驗證目前身分、租戶、資源及該動作權限，按原操作歸屬查詢同交易留下的遮罩結果。僅提供必要的狀態、資源識別及 revision，不重播一次性密鑰。查無紀錄仍保留「待確認」，撤權後停止顯示。所有管理 API 呼叫端均禁止自動重送輪替或撤銷。這些交易欄位不傳給 RP，也不寫入協定錯誤、Cookie 或重新導向 URL。

## 5. Token、Claims 與撤權語意

| 憑證 | 接收者與驗證 | 有效性邊界 |
|---|---|---|
| ID Token | RP 驗 RS256、kid、iss、aud、時效和 nonce。aud 為 Client ID | 描述該次登入，不授予 API 權限 |
| 使用者 Access Token | 指定 API audience、租戶、使用者主體、Client、已授 Scope、grant 關聯 | API 驗簽後仍查驗必要授權及 owner |
| 機器 Access Token | 獨立 audience 與受信任 Client 到服務主體的映射 | 僅核發服務憑證，禁止使用者資料、ID Token、Refresh Token 與代理提升 |
| Refresh Token | 不透明、高熵、僅限已允許的 Client 與授權家族 | 每次成功換新，保留舊值的不可逆索引以辨認重放，家族設絕對期限 |

**受眾分離。** [JWT 驗證器](../security/authn/jwt.go) 成功時產生 user。機器入口使用 [ServiceAuthenticator](../security/authn/service.go) 搭配獨立的 ServiceVerifier，先驗證機器專用 issuer／audience、Token 類別及現行 Client，再映射 service 主體。禁止把簽章有效當作路由身分分類，或在一般使用者 Bearer 驗證失敗後自動換一種身分嘗試。實測兩條驗證路徑互相拒絕。

**Claims 發行。** `sub` 使用 Issuer 內穩定且不回收的識別，不使用 email、可更名欄位或上游 subject。UserInfo 的 sub 必須等於 ID Token。只發行已驗證的 `auth_time`、`amr` 等資訊。核心 Claims 由系統持有，自訂 mapper 不得覆寫 iss、sub、aud、exp、nonce、租戶、驗證強度等安全欄位。由於套件的 Claims 回呼回傳 map，要求權威查核先在可回錯的階段完成，再將核准快照交給 mapper。缺必要資訊即拒發。

- Access Token 保留 `tenant_id`。ID Token 預設省略，互動式非 MCP Client 可明確啟用 `includeTenantID`。Client 政策變更會更新 revision。既有 RP 如依賴 ID Token 的租戶欄位，升級時須先核對設定。
- `ACRProvider` 依租戶宣告支援值，只能以經驗證的本地 Session 證據判定實際 ACR。自願性 `acr_values` 不構成驗證證據。無法符合必要 `acr` 時拒絕。兌碼與更新沿用已證明的等級，不得升級。多節點必須部署一致的 ACR 政策。
- `UserInfoClaimsProvider` 首版只回傳型別化的 `name`。需要 Client 的 `userInfoClaims` 允許、明示 `claims.userinfo.name`、使用者同意、有效授權及當下 `claim.issue` 核准。名稱未提供或不符限制時省略，權威查詢失敗時捨棄整份回應。UserInfo 接受 Authorization Bearer 標頭或 RFC 6750 §2.2 的 POST 表單 Token，拒絕查詢及混用。兩個 Provider 預設停用，可各自透過 DI 替換。

**組織與角色。** Tenant-only 不需要 Organization。啟用組織投影時，每份委託只指向一個明確的 `(TenantID, Kind, ID)`。透過 [MembershipChecker](../security/scope/contracts.go)、[授權與角色查詢](../security/policy/grants.go) 核對目前會員資格、角色來源、User deny 與治理限制。只投影該 owner 允許的資料，禁止將所有組織合併到同一枚 Token。撤銷資格或 revision 改變後，原授權失效，重新加入不能恢復原授權。內建 Organization 經 [CatalogMembership](../modules/oidcserver/database/membership.go) 逐次查驗會員資格，使用中立目錄的 owner 版本與租戶資格版本跨節點比對。替換來源可直接實作 `scope.MembershipChecker` 並回傳穩定版本。

**線上撤銷。** 使用者在授權、兌碼、Refresh、UserInfo 及 Introspection 時都要確認 Client、授權紀錄、Session、帳號、同意與相關 owner 仍有效。瀏覽器端沿用 [VerifySession](../modules/identity/service.go)。後端兌換沒有 Cookie，由 OP 的 [Identity Adapter](../modules/oidcserver/identityadapter/adapter.go) 使用既有公開方法 `ListSessions` 和 `GetAccount`，逐筆比對租戶、帳號與 Session ID，檢查撤銷、帳號 revision、絕對期限與動態閒置政策。不得保存原始 Session Token、直接讀 Identity 表或透過背景換票延長閒置時間。

- 撤銷已提交後，新操作依權威狀態拒絕。已取得 admission 的短操作依框架快照規則完成。撤銷來源故障不得降級為允許。
- 線上 API 需要立即撤權時，每次操作查 grant 或使用經授權的 Introspection。無效或不可揭露的憑證回 `active=false`，呼叫者驗證失敗另行拒絕。撤銷未知 Token 回成功且不揭露存在性。撤銷 JWT Access Token 時使用 `WithTokenRevocationRevokeGrantOnAccessToken`。
- 離線 JWT 驗簽只保障簽章與本地檢核。實測撤銷後離線仍可驗過。若產品允許離線使用，明列剩餘有效期和時鐘容差的風險，敏感操作採線上查核。依據 [RFC 7009](https://www.rfc-editor.org/rfc/rfc7009.html)、[RFC 7662](https://www.rfc-editor.org/rfc/rfc7662.html)。

## 6. 資料、交易與故障處理

以下為邏輯資料責任。正式 Entity、索引與 migration 由實作規範及各引擎驗收固定。每筆受保護記錄皆含可信租戶，組織相關關聯另含完整 owner。不可跨 Client、Issuer 實例或帳號沿用舊關聯。

| 資料 | 唯一性與生命週期 |
|---|---|
| Issuer 與 Client | 穩定 issuer、Client ID、實例識別、revision、狀態、密鑰驗證值，回呼集合與政策同版保存 |
| 互動與同意 | 互動 ID、期限、瀏覽器綁定、步驟、Client revision、PKCE、nonce 與回呼。長期同意獨立保存主體、Client、owner、授權集合、政策版本與撤回資訊 |
| code 與 grant | 以 code 摘要唯一定位，綁定 grant、Issuer、Client、redirect、challenge、Session、主體、scope、時效與消耗狀態 |
| Refresh 家族 | 家族識別、版本、目前及歷史 Token 摘要、發行／消耗／撤銷、絕對期限。歷史至少保留到家族失效及容差結束 |
| 安全事件 | 保存必要稽核與撤銷原因。操作 ID 與遮罩結果須綁定租戶、操作人、動作及資源。啟用 JWT 防重放的路徑以發行者、用途與 jti 原子去重並設期限 |

### 根交易與回應責任

依[實作規範 §5.3](panGOlin-framework_實作規範書.md#s-5.3)及 [ADR22](../docs/adr/ADR22-nested-uow-values.md)，每次 code 兌換、Token 發行、Refresh 輪替、重放判定與家族撤銷、Client 密鑰輪替或 Session／Grant 撤銷，各由一個頂層 `ReadWrite` UOW 完成。同一操作的狀態變更、必要稽核、對帳紀錄及已啟用的可靠事件 Outbox 必須共用該根交易。

- 寫入入口先檢查 `uow.Current(ctx)`。已有 UOW 時在呼叫 Provider 或寫入前拒絕，修正 Host 的重複包裝。不得藉 `Detach` 或 `RequiresNew` 繞過。內部 `Required` 可以共用根交易，但其 callback 結束不代表已提交。
- 只有最外層 `Within` 確認提交後才交付緩衝回應。授權、簽章、儲存、必要稽核或應寫入的 Outbox 發生技術失敗時，保留原因並向根傳遞。若經過局部分支，呼叫 `uow.ForceRootRollback(ctx, cause)` 並一併處理其錯誤，避免中途捕捉錯誤後仍提交。失敗安全日誌不能替代必要稽核。
- §4.4 的獨立交易對帳適用於框架可能回報的複合故障，不拆分上述操作。協定拒絕是否須提交，依下面的重放規則判定。

### Nested 與記憶體狀態

`Nested` 限用於失敗後可完整捨棄、且不影響授權結果的附加工作。透過 `Within` 建立，禁止手動 Savepoint。`Required` 失敗會標記最近的 Nested 或根。只有 `errors.Is(err, uow.ErrNestedRolledBack)`、原因符合該分支預先允許的失敗，且 `uow.RollbackStatus(parent) == nil` 三者都成立時，父層才可繼續。取消、控制失敗與其他未預期錯誤一律向上傳遞。

SQL 儲存點無法復原共用指標。每個操作持有獨立的 go-oidc Grant／Session 快照，禁止分支直接修改父層指標、map 或 slice。需要合併的附加狀態在組裝時註冊 [`uow.ValueResource`](../persistence/uow/managed_value.go)，由 `NewManagedManager` 管理。根從初值開始，子分支首次 `Load` 回 `uow.Absent`。明確寫入分支變更，成功才依合併函式更新父層。分支或合併失敗時保留父值。合併完成仍須等待根提交。

### 單次兌換的交易邊界

1. 限制請求大小與內容型別，在可信租戶內完成 Client 驗證和輸入檢查。先確認憑證歸屬，再允許重放處置。未通過身分驗證的第三方不得觸發合法家族撤銷。
2. 在同一根 `ReadWrite` UOW 內序列化該授權的狀態轉換。透過條件更新及受影響列數判定唯一成功者。舊版本讀取後無條件覆寫不符合要求。PostgreSQL、MySQL 可使用方言支援的寫入鎖，SQLite 優先取得寫入權並以條件更新裁決，不依賴程序內 mutex。
3. 檢查目前權威狀態，消耗 code 或舊 Refresh、建立新發行紀錄、簽章及寫入必要稽核。可靠通知同交易寫 Outbox。禁止把上游 IdP HTTP、等待瀏覽器或外部通知包在資料交易內。
4. go-oidc 會在 Handler 內建立 HTTP 回應，Adapter 須以有界記憶體暫存狀態、標頭、Cookie、Location 及內容。只有確認 Commit 成功才送出。序列化失敗、超出上限、取消或內部錯誤均不得送出成功資料。
5. **已驗證的重放拒絕也可能需要提交。** 同一 code 二次兌換或 Refresh 重放時，原子撤銷關聯 grant／家族並保存稽核，提交成功後才回 `invalid_grant`。禁止把所有 HTTP 400 一律回滾。套件的 [code 流程](https://github.com/luikyv/go-oidc/blob/v0.25.0/internal/token/auth_code.go) 會在部分失敗路徑寫入撤銷狀態，Adapter 必須區分協定拒絕與基礎設施故障。若撤銷、稽核或 Outbox 寫入失敗，棄置原有 400，回傳不含憑證的 503，不能聲稱家族已失效。
6. 已確認回滾時不殘留發行結果。Commit Unknown 時棄置暫存回應，依內部操作 ID 對帳，不重跑 callback 或重新送出原始憑證。已提交後連線中斷不改寫結果。RP 無法取得憑證時重新授權，避免重放一次性憑證。

[Refresh 處理](https://github.com/luikyv/go-oidc/blob/v0.25.0/internal/token/refresh_token.go)會替換 grant 上的現值，故另存已用摘要與家族關係。若套件回呼需在交易中再次取得憑證原文，使用有用途區隔的信封加密並縮短保留期，禁止把第三方結構直接持久化為明文。比較 code、Token、subject 和 URI 採精確比對，特別驗證 MySQL collation。跨庫 Repository 使用框架中立介面，PostgreSQL 強制 RLS 並分離遷移與應用角色。

**實測邊界。** 原型用單租戶加密快照證明交易與多程序可行。正式實作須以同一組競爭及故障測試驗收每個授權的細粒度更新。原型中的測試用密鑰、HTTP 測試緩衝器與直接注入 fixture 均不得用於正式部署。

## 7. 部署與運維

- **密鑰隔離。** 使用 [Keyring](../security/keyring/README.md)，以 OP 簽章用途及租戶區分，與框架內部 JWT、Client secret 和上游 OIDC secret 分離。首版 RS256，發行只用 active key。先發布新公鑰再換簽，舊公鑰保留至相關憑證有效期及快取窗結束。緊急撤回同步失效線上授權，記錄仍可離線驗簽的時間窗。
- **時間。** 框架操作、保留期與排程注入 `kernel/clock`。第三方套件的 [timeutil](https://github.com/luikyv/go-oidc/blob/v0.25.0/internal/timeutil/util.go) 使用系統時鐘。可控時鐘測試涵蓋框架政策，另以實際時間驗證協定邊界，部署需監測節點時差。啟動設定必須給出 code、互動、Access／ID Token、Refresh 家族、清理保留與容差的有效界線，禁止無限有效期。
- **裝配。** 設定須包含公開基底、租戶對照、可用 Client 類型、Scope／audience 政策、互動介面、簽章用途、資料庫及清理上限。啟用管理入口時另驗證管理來源、Session、API 版本與路徑衝突。每個 instance 讀取同一權威狀態，敏感設定由部署端注入。套件的記憶體預設儲存不得在多實例部署中作為失敗後備。
- **觀測。** 僅以有限的端點、grant 類型及結果分類建立指標。追蹤重放、權威查詢故障、未知提交、金鑰到期、清理積壓與拒絕率。限制登入、續行、兌換與查核頻率。禁止記錄密碼、Cookie、完整回呼查詢字串、state、nonce、verifier、Token、私鑰及完整 Claims。
- **升級與停用。** 先以專用角色套用相依遷移並檢查相容性，再部署可讀新舊狀態的節點，驗證公鑰與租戶後開放發行。停用時先停止新授權，依政策撤銷或排空未完成授權，保留必要的驗證、撤銷、對帳及公鑰服務。不回收既有 issuer、subject 或 key ID，不以回退 schema 恢復已撤銷狀態。
- **工具鏈。** 現有 Go 1.27.4 仍為測試基線。建議發行前以專案流程同步採用經複測的安全修補版，重新執行依賴、授權、漏洞與跨平台閘門。[Go 1.27.5 修補紀錄](https://go.dev/doc/devel/release#go1.27.5)與本次對照可作升級依據。

## 8. 實作順序與正式驗收

以下是技術依賴及完成條件，均為未來產品驗收。測試先於實作建立，依[工程品質規範](panGOlin-framework_工程品質與防回歸驗證規範.md)保存反例與對帳。未取得同一提交的完整證據前保持 Planned 或實際進行狀態。

| 先後 | 需要完成的契約 | 驗收條件 |
|---|---|---|
| 1．安全邊界 | 原生獨立子模組、威脅模型、Root DI、租戶路由、Identity 唯讀狀態 Port、Keyring、公開設定 | 未安裝無副作用。缺必要依賴拒絕啟動。不同租戶同名 Client、偽造 Host、錯 issuer、錯 kid、前後版本 JWKS 都有負向測試 |
| 2．管理與儲存 | 五種值物件、Client 版本、Scope、同意、grant、撤銷、稽核、三庫 migration 與升級策略 | 驗證值相等性、大小寫與百分比編碼、集合去重、DTO 往返及跨庫精確比較。競爭更新只有一個合法版本。三庫皆驗證歷史升級、重啟、回滾、重建隔離、錯誤 owner 拒絕及 PostgreSQL FORCE RLS |
| 3．互動與發行 | Headless、登入／MFA、SSO、同意、公開及機密 Client、code、UserInfo | 用兩個獨立 RP 做瀏覽器 E2E。驗拒絕、取消、CSRF、Session fixation、同意重放、prompt、max_age、錯 verifier、錯 redirect、nonce、跨 Client 及跨租戶誤用 |
| 4．授權生命週期 | Refresh、Client Credentials、重放處置、Introspection、Revocation、登出、清理 | 三庫兩程序屏障競爭。驗單次成功、家族失效、失敗稽核持久化、跨節點撤權、服務與使用者 Token 互斥、故障前後對帳 |
| 5．組織與替換 | 角色／Claims 映射、外部登入接續、可替換 Session、登入方式與 MFA Provider | tenant-only、organization-enabled、replacement contract 均跑適用情境。驗外部解除綁定、撤權、跨組織、角色消失、顯式 deny 和權威不可用 |
| 6．管理 API | §4.4 的管理操作、授權、稽核與對帳，支援僅開管理 API 或關閉管理入口 | 兩種組裝都不掛載後台頁面和資產。關閉管理入口時管理 API 也回 404。驗證兩種組裝的登入與 OP 協定，以及下列管理 API 案例 |
| 7．交付證據 | 使用者指南、範例、運維手冊、模組 README、授權與依賴清單、子模組發布盤點 | 同提交的 Windows／Linux、race、契約、Fuzz、真三庫、官方測試及三語文件通過，依賴與工具鏈風險已處置 |
| 8．MCP 與 DCR | §4.1.5 兩項獨立開關及整合 | 官方 MCP Go SDK 由資源探索、註冊、登入同意到實際工具呼叫。驗錯資源、額度、撤權、輪替及重放，停用 DCR 不得公告註冊端點 |

### 首版登入與管理入口驗收

1. 驗證管理 API 開關與 Headless 互動，確認未註冊呈現服務且不提供樣式路徑。
2. 驗證一般帳密、分階段補驗、復原碼、同意或拒絕、登出、過期互動、重放、錯誤來源與跨租戶 Cookie。保留既有一次提交帳密及第二因素的能力。
3. 驗證同一程序並行處理多租戶時，登入選項、Cookie、單次證明與回呼不得跨租戶使用。失敗或回應超限不得洩漏部分憑證。
4. 直接呼叫管理 API，驗證 Client 建立、輪替、停用、授權撤銷與稽核。涵蓋權限分級、跨租戶拒絕、撤權、過期 revision、必要稽核失敗及 §4.4 兩種提交結果不明的對帳。三庫獨立核對寫入結果，對帳不得再次交付密鑰。

### 管理後台（獨立專案）

後台由獨立專案驗收。框架只驗證 §4.4 的管理 API、權限與交易行為。

### 必須特別驗收的失敗情境

| 故障注入點 | 必須可觀察的結果 |
|---|---|
| 讀到同一份未用 code／Refresh，兩個程序同時兌換 | 成功至多一次，確認重放後勝方關聯授權亦失效，由獨立連線對帳 |
| 登入後、同意前或兌換前停用 Client、撤回 Session、移除會員 | 不發 Token，不將原同意移轉至新的 Client 或會員實例 |
| Host 預先包入根 UOW、必要錯誤被分支捕捉 | 入口拒絕重入，無提前輸出。分別驗證 Required、Nested、ForceRootRollback 與根最終失敗，對照 UOW-008／A22、UOW-013／A27 |
| 分支修改記憶體後回滾、合併失敗、下個請求重用 Provider | 保留未受管指標的反例。正式實作不得污染父狀態、下一次操作或持久化快照 |
| 簽章、持久化、必要稽核、Outbox 或緩衝失敗 | 已回滾時無新憑證、成功 Cookie 或回呼。重放撤銷失敗回 503，獨立核對授權狀態、稽核與 Outbox。撤銷提交後才回 400 並驗證 Introspection 失效 |
| Commit 回覆遺失、提交後傳輸失敗 | 前者保留 Unknown 並可對帳，後者保留 Committed。兩者均不再次交付同一份秘密 |
| 金鑰緊急撤回、JWKS 暫時不可達 | 驗證端遵守有界快取與拒絕政策，分開記錄新抓取及快取中的驗證結果 |
| 關閉節點、重啟、清理與兌換競爭 | 已提交的撤銷和防重放歷史不遺失，過期互動不復活，其他租戶正常運作 |

正式 Gate 使用 [tests/quality/standard.json](../tests/quality/standard.json) 的原始門檻，整體 ≥92%、框架各 production package ≥90%。對產品組裝重跑 [OpenID Conformance Suite](https://openid.net/certification/about-conformance-suite/) 的 Config OP、適用的 Basic OP 與 RP-Initiated Logout。記錄每一模組結果及不適用理由，使用原版測試套件，按 Client 類型驗證 PKCE。通過測試與取得 OpenID 認證須分開聲明。

### 協定依據

[OpenID Connect Core 1.0](https://openid.net/specs/openid-connect-core-1_0.html) 定義登入與 Claims。[RFC 6749](https://www.rfc-editor.org/rfc/rfc6749.html) 定義授權碼與服務授權，[RFC 7636](https://www.rfc-editor.org/rfc/rfc7636.html) 與 [RFC 9700](https://www.rfc-editor.org/rfc/rfc9700.html) 作為 PKCE、回呼與 Refresh 重放防護依據。框架的交易、Tenant／Scope、撤權及交付要求依本專案正式規範維護。
