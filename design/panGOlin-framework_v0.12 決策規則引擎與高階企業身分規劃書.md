# panGOlin-framework｜v0.12 決策規則引擎與高階企業身分規劃書

> **狀態**：`Planned`（對應 [ROADMAP](../ROADMAP.md) `v0.12.0` 與 `v1.x` 選配 CGO `decisions/onnx` 子模組）  
> **對照基線**：[VERSION](../VERSION) `0.10.0-dev`（以已發布之 `v0.9.0` `internal/jsonschema`、`modules/ai`、`security/identity`、`security/policy` 實碼為基礎）  
> **契約界線**：本文中所有新增套件、編譯器規則、資料表與遷移編號（規劃於 `4970xxx` 區間，嚴格 `< 5000000`）均為**擬議設計契約**，尚未交付執行期實作。核心與純 Go 模組維持 **100% 零 CGO、根 `go.mod` 零新增第三方依賴與跨三庫（PostgreSQL / MySQL / SQLite）可攜性**。

---

<a id="s-1"></a>

## 1. 引擎中立決策核心與脫敏決策紀錄（`modules/decisions`）

### 1.1 與既有 `modules/ai.Decide[T]` 的定位分界

`v0.9.0` 已交付之 [`modules/ai.Decide[T]`](../modules/ai/README.md) 是針對單一 LLM Structured Output 呼叫的底層 JSON Schema 解碼原語；**`modules/decisions` 則是與底層評估引擎完全解耦的企業級決策治理層**——業務程式碼只宣告「我要針對這份輸入做哪一個具名決策（如 `credit.approval.tier`、`order.discount.rate`、`device.overheat.check`）」，實際背後是由**靜態型別 CEL 規則／DMN 決策表**、**AI 模型**、**程式碼預設邏輯**還是未來的 **ONNX 模型**執行，可依租戶與方案動態切換且具備統一的三態錯誤語意與稽核紀錄。

### 1.2 核心契約與安全不變量

1. **具名決策宣告與啟動期完整性全檢**：
   - 決策名稱採嚴格 `DottedName`（長度 `<= 150`），建構期透過 [`internal/jsonschema`](../internal/jsonschema/README.md) 綁定輸入與輸出 Go 型別 Schema。
   - 啟動期（`PostConfigure`／`Start`）一次對照所有已註冊決策、預設或綁定之 Provider 能力與輸入／輸出 JSON Schema 相容性，有缺漏或型別不合立即匯總全部錯誤拒絕啟動。
2. **三態結果語意（嚴禁將「無法判斷」靜默當成 `false`）**：
   - 評估結果明確區分 **`Determined[T]`**（成功得出型別化結論與選填 `Confidence [0,1]`）與 **`Undetermined`**（附帶 9 種標準錯誤碼：`ProviderUnavailable`、`ModelNotFound`、`InvalidInput`、`TypeMismatch`、`ParseError`、`Timeout`、`LowConfidence`、`ProviderFatal`、`General`）。
   - 當結果信心度低於決策定義或呼叫端要求之 `MinConfidence` 時，自動轉為 `Undetermined(LowConfidence)`，強迫呼叫端顯式處理降級（如轉人工審核 `modules/approval` 或保留原狀態），絕不把引擎逾時或資料缺損誤判為「審核不通過／無異常」。
   - 透過 package-private `ambient.Var` 自動傳遞巢狀子決策之 `ParentDecisionID` 與有界剩餘 Deadline 預算。
3. **多租戶版本解析優先鏈**：
   - `ModelResolver`（可依 [`platform/features`](../platform/features/README.md) 方案／A-B 分流動態指派） → **當前租戶已發佈版本** → **Host 全域已發佈範本版本** → **程式碼內建 Fallback**（注意：租戶一旦自行發佈或複製專屬版本即與 Host 解耦，Host 改版不會繞過租戶測試關卡靜默改變租戶線上行為）。
4. **脫敏獨立 UOW 決策紀錄（`modules/decisions/database`）**：
   - 支援每決策配置 `LogPolicy`（`All` / `UndeterminedOnly` / `None`）。
   - **機敏遮罩與二進位摘要**：寫入紀錄前遞迴掃描輸入／輸出結構，標記敏感或命中敏感鍵名之欄位一律替換為 `"***"`，二進位／圖片 `[]byte` 欄位自動轉為 `{sha256, length}` 摘要，絕不撐爆資料表或外洩個資／影像原文。
   - **獨立短 UOW 非阻塞保存**：`DecisionID` 維持框架一致的 `string`（`VARCHAR(128)`，可選配注入 `kernel/uid.Generator`）；紀錄透過 `uow.RequiresNew` / `uow.Detach` 獨立短交易（或有界非阻塞緩衝 Worker）寫入，**確保外層業務交易因決策拒絕而回滾時，該筆關鍵的決策軌跡依然完整保留供事後稽核查證**。

---

<a id="s-2"></a>

## 2. 自建靜態型別 CEL 規則引擎與 AI／Workflow 橋接（`modules/decisions/cel` + `decisions/ai`）

### 2.1 為何 100% 純標準庫自建靜態型別 CEL 子集（不引入 `google/cel-go`）

官方 `google/cel-go` 強依賴 `antlr4-go` 與 `google.golang.org/protobuf` 等龐大依賴樹，直接違背 `panGOlin` 根 `go.mod` 零第三方依賴原則。同時企業業務規則真正需要的是**儲存期強型別驗證、無停機成本上限保證、DMN 決策表靜態缺口／重疊檢查，以及直接轉譯為跨三庫 SQL `WHERE` 條件**——自建純標準庫靜態型別 CEL 核心具備三大決定性優勢：

1. **天然免疫 ReDoS**：Go 標準庫 `regexp` 底層即為線性時間 $O(n)$ 不回溯之 RE2 引擎，實作 CEL 標準 `matches` 巨集／函式天然具備抗正規表示式阻斷服務能力。
2. **儲存期靜態型別與成本預算（Static Cost Budget）**：依決策輸入之 `internal/jsonschema` Schema，於規則存檔／編譯期即完成完整欄位路徑與運算子型別推導、精確位置診斷（JSON Pointer ＋ 運算式行欄／決策表列欄），並靜態計算 AST 深度、字串長度與迴圈巨集（如有限 `all`/`exists`）最壞執行成本 `MaxCost`，超限於儲存期直接拒絕。
3. **官方相容性與 Fuzz 雙重把關**：針對選定支援之純量、集合、時間／期間與字串運算子子集，納入官方 `cel-expr/cel-conformance` 測試向量與 Go 原生 `Fuzz*`（Parser／TypeChecker／Evaluator／SQL Transpiler 四層 Fuzz）驗收。

### 2.2 三種規則集形態、測試關卡發佈與三庫 SQL 查詢轉譯

1. **三種一等規則集**：
   - **單一運算式（Expression）**：直接求值輸出布林、數值、字串或結構化物件。
   - **DMN 決策表（Decision Table）**：支援標準一元測試格（區間 `[10..50)`、比較 `>= 100`、列舉集合 `"VIP", "GOLD"`、萬用 `-`）與 5 種 Hit Policy（`Unique`、`Any`、`First`、`RuleOrder`、`Collect`），並於**儲存期自動執行靜態重疊（Overlap）與缺口（Gap）區間分析**，在規則上線前抓出漏蓋區間或互相矛盾的列！
   - **資料相依平行決策圖（Decision Graph / DAG）**：以有向無環圖串接多個節點（節點可為內嵌 CEL／決策表，亦可呼叫 `modules/decisions` 下任意 Provider 的子決策！），無相依之同層節點自動平行求值並傳遞取消／期限，具備**儲存期、啟動載入期、執行期呼叫堆疊**三道防循環守衛。
2. **不可變版本治理與強制測試案例關卡（Sample / Test Gate）**：
   - 每次存檔以確定性正規化 JSON 計算 `SHA-256` 並建立不可變新草稿版號；每個決策專案可附帶多筆持久化測試案例（輸入 JSON ＋ 預期輸出）。
   - **`Publish`（發佈上線）與 `Rollback`（回滾至舊版）皆強制先跑過全部測試案例關卡**；任一案例不符或 `Undetermined`，立即阻擋發佈並回傳逐題差異明細，杜絕線上改壞規則。
3. **跨三庫 SQL 查詢條件轉譯（`PredicateSQL`）與 `workflow` 橋接**：
   - 針對純布林篩選型 CEL 運算式／決策表，提供方言中立 AST → SQL 轉譯器，直接產出參數化 `persistence/database` `WhereBuilder` / `EntitySelect[T]` 條件（支援 PostgreSQL `$N`、MySQL `?`、SQLite `?`，嚴格白名單欄位映射防 SQL Injection），並以三庫整合測試驗證「SQL 篩選結果集 ≡ 記憶體 CEL 逐筆求值結果集」。
   - **獨立橋接 `modules/workflow/cel`**：供 `v0.11.0` `modules/workflow` 動態流程定義（`DefinitionSpec`）在分支節點使用已驗證之 CEL 條件決定下一步路徑，保持 `workflow` 核心與 `decisions/cel` 互不硬耦合。

### 2.3 AI 決策提供者橋接（`modules/decisions/ai`）

嚴格遵守 [`tools/archguard`](../tools/archguard/imports.go) `AI_MODULE_ISOLATION` 邊界，作為獨立橋接模組串接 `modules/decisions` 與 `v0.9.0` `modules/ai`／`modules/aiworkspace`：

- 以程式碼或受控版本宣告問題集（綁定 Workspace／Provider 與**固定模型版本字串**，拒絕浮動 `"latest"` 別名確保決策可重現）。
- 支援多子題單次請求批次結構化輸出（`Choice` 單選／多選、`Score` 區間評分、`Binary` 是非判定）、信心度正規化與 `MinConfidence` 自動轉 `LowConfidence` 攔截、輸入含二進位影像時自動抽取轉為多模態訊息附件（且不進明文 `DecisionLog`），並提供可選型別化決策模型 HTTP 協定 Adapter（經 `platform/httpclient` 呼叫）。

---

<a id="s-3"></a>

## 3. 跨時間狀態化條件引擎（`modules/decisions/stateful`）

### 3.1 結構化時間語意與八類企業監控／業務規則

將「單點資料是否符合條件」留給無狀態的 `modules/decisions`（CEL／AI／Code），而將「**跨時間持續多久、窗口內發生幾次、多久沒收到心跳、同場域多少對象同時異常、恢復防抖**」收斂為結構化狀態層，完整覆蓋八類規則：

1. **即時狀態型（State-based）**：條件由 `false → true` 觸發 `ConditionStarted`，`true → false` 觸發 `ConditionEnded`。
2. **單次事件型（Event-based）**：命中即發出單次觸發事件。
3. **持續時間型（Duration `for`）**：條件連續維持 `true` 滿指定時長（先進入 `Pending`，滿期才轉 `Active`）。
4. **失聯／逾期未達型（Absence `absentFor`）**：對象超過指定時長未送入有效觀測值即轉 `Active`。
5. **時間窗口計次型（Window Count `window` + `minOccurrences`）**：滑動或固定時間窗內命中達 `K` 次轉 `Active`。
6. **跨對象分組關聯型（Group Correlation `groupBy` + `minSubjects`）**：同一分組（如同一廠區／租戶／叢集）內同時處於命中狀態的不同對象數達 `M` 個才觸發組級 `Active`。
7. **防抖／遲滯恢復型（Clear Hysteresis `clear` / `clearFor`）**：進入 `Active` 後，需滿足更嚴格的恢復條件或連續正常滿 `clearFor` 才轉回 `Inactive` 並發送 `ConditionEnded`，防止臨界值來回震盪洗版告警。
8. **複合組合型**：上述 `for` + `groupBy` + `clear` 正交組合。

### 3.2 狀態機、亂序保護與兩段分區鎖重算一致性

- **固定三態與 `Undetermined` 保護**：每個受監控對象維持 `Inactive` / `Pending` / `Active`；當底層 `decisions` 回傳 `Undetermined` 時，**保留原狀態不誤觸發亦不誤解除**，僅更新最後評估診斷紀錄。支援 `ProcessingTime`（預設，取自 `kernel/clock`）與 `EventTime`（帶水位線亂序保護，拒絕過舊亂序事件倒退狀態）。
- **兩段分區一致性（杜絕分散式計數漂移）**：
  1. **第一段（對象級）**：依 `(tenant_id, rule_id, subject_key)` 取得 `platform/lock`，在可寫 UOW 內以 `domain.Versioned` 更新該對象狀態列與下一次檢查時間 `due_at`；若啟用 `groupBy` 且對象有效狀態改變，於同交易發出 `events/local` 本地事件。
  2. **第二段（分組級，同根 UOW 內）**：本地事件處理器取得組鎖 `(tenant_id, rule_id, group_key)`，直接向資料庫**重算（Recompute `COUNT`）**該組當前實際 `Active` 對象數（而非做脆弱的 `+1`/`-1` 累加，徹底免疫重送與亂序漂移！），若跨越 `minSubjects` 門檻則推進組狀態並遞增單調 `transition_seq`，於**同一筆業務交易寫入 `events/outbox`** 發佈以 `(tenant_id, rule_id, scope_key, transition_seq)` 為穩定冪等鍵之 `ConditionStarted` / `ConditionEnded` 事件（無缝銜接 `v0.11.0` `modules/notification` 或 `modules/workflow`！）。
- **到期掃描與無副作用模擬**：由 `kernel/clock` 驅動之每租戶 `DueAt` 背景掃描推進 `for` 期滿與 `absentFor` 失聯；另提供純記憶體 `Simulate(rule, timelineObservations[])` API，供管理端在規則發佈前輸入一段歷史時間序列預覽何時會觸發或解除告警，完全不寫 DB、不發事件。

---

<a id="s-4"></a>

## 4. WebAuthn / Passkeys 防釣魚認證與 SCIM 2.0 企業目錄同步

補齊核心實碼早已預留接縫（`security/identity` `"webauthn"` 方法與 [`security/policy/grants.go`](../security/policy/grants.go) `RoleAssignment.Origin` `SCIM` 同步來源）之兩大企業級身分治理能力：

### 4.1 WebAuthn / Passkeys（`modules/identity/webauthn`）

1. **雙模式支援**：
   - **防釣魚二階段 MFA（AAL3）**：於既有 `modules/identity` 密碼登入後，除 TOTP 外可選用硬體安全金鑰（YubiKey）或平台認證器完成二次驗證。
   - **Discoverable Passkey 無密碼直登**：支援 Resident Key / Passkey 單步無密碼登入，建立與既有密碼／OIDC 完全一致的原子 `Session + RefreshToken`（對齊 [`modules/identity`](../modules/identity/README.md) `CreateSessionWithRefreshToken` 契約），並同步作為 [`modules/oidcserver`](panGOlin-framework_OIDC%20Server%20模組規劃書.md) 可插拔登入與高強度 `ACRProvider` 驗證來源。
2. **安全圍欄**：
   - 嚴格驗證 `RPID` 與允許的 `Origins` 清單（啟動期拒絕萬用或非 HTTPS 正式網域，僅允許明確本機 `localhost` 測試）；
   - 註冊與認證 Challenge（至少 32 bytes `crypto/rand`）存入 [`platform/cache.EphemeralStore`](../platform/cache/README.md)（Memory 與 Redis Lua 同契約），驗證時**單次原子消耗**防重放；
   - 跨三庫持久化憑證公鑰（COSE ES256 / EdDSA / RS256）、`CredentialID`、`AAGUID`、使用者自訂金鑰名稱與 `SignCount`（偵測認證器計數倒退複製異常時立即凍結該憑證並寫入高風險安全稽核）；移除最後一把驗證因子前強制檢查帳號仍保有其他可用登入方式或由管理員重設。
   - 依賴隔離：若引入第三方 CBOR／WebAuthn 解析輔助庫，一律封裝為獨立可選 Go sub-module `modules/identity/webauthn`，保持根 `go.mod` 零新增外部依賴。

### 4.2 SCIM 2.0 企業目錄自動佈建與即時撤權（`modules/scim`）

解決大型企業客戶（使用 Okta、Microsoft Entra ID、Google Workspace、OneLogin）導入 B2B SaaS 時，「帳號與部門群組必須由企業 IdP 自動同步開通，且員工離職在 IdP 停用當下必須**立刻切斷所有已登入系統連線**（不能等到員工下次 OIDC 登入才發現）」的剛性資安要求：

1. **標準 RFC 7643 / RFC 7644 入站端點（100% 純標準庫自建）**：
   - 提供租戶隔離之 `/scim/v2/ServiceProviderConfig`、`/scim/v2/Schemas`、`/scim/v2/ResourceTypes`、`/scim/v2/Users`（`GET` 篩選分頁、`POST` 建立、`PUT` 整筆替換、`PATCH` 屬性操作、`DELETE` 停用／移除）與 `/scim/v2/Groups` 端點，錯誤回應遵循標準 `application/scim+json` Schema。
   - **專屬憑證與權限隔離**：入站請求必須持有綁定該租戶與專屬 `scim.provision` 權限之獨立 Scoped API Key / OAuth Bearer 憑證，並套用 `platform/ratelimit` 與請求 Body 大小上限。
2. **多來源角色精確對帳（複用 `v0.8.0` `policy.SyncOriginRoles`）**：
   - SCIM Group 與系統 Role 映射透過 `Origin = "scim:<provider_id>"` 呼叫 `policy.SyncOriginRoles` 原子對帳：IdP 移除群組時僅精確收回該 SCIM 來源授予的角色，**絕不誤刪租戶管理員在系統內手動指派的本地角色或其他 OIDC 來源角色**。
3. **離職／停用即時全鏈路斷流（同交易原子執行）**：
   - 當 SCIM 收到 `PATCH active=false`、`PUT active=false` 或 `DELETE /Users/{id}` 時，在**同一個可寫 UOW** 內原子完成：(a) 將 `modules/identity` 帳號標為停權並推進帳號 `Revision`（使所有流通中之短效 Access JWT 於下一個請求立即失效）；(b) 撤銷該帳號全部有效 Browser Sessions 與 Opaque Refresh Token 家族；(c) 撤銷或凍結該帳號名下所有 `AuthorityModeCreatorBound` 委派 API Key 與 OIDC Server 使用者授權 Grant；(d) 寫入不可竄改 `platform/audit` 紀錄。

---

<a id="s-5"></a>

## 5. 選配 ONNX 機器學習決策提供者（`modules/decisions/onnx`，`v1.x` 獨立 CGO 子模組）

- **功能範圍**：為資料科學團隊離線訓練匯出之 ONNX 傳統機器學習與表格模型（如 `ai.onnx.ml.TreeEnsembleClassifier` / `Regressor`、XGBoost / LightGBM / Scikit-Learn 匯出模型）提供行程內低延遲 `modules/decisions` Provider，支援單筆與 `[N, F]` 批次張量推論、分類機率轉 `Confidence` 信心度門檻攔截、`platform/settings` 多租戶模型版本切換，以及啟動期 Go 輸入輸出 struct 與 ONNX Tensor Shape／型別靜態核對。
- **嚴格隔離於 `v1.x` 獨立 CGO Go sub-module 的架構理由**：
  - Go 呼叫 ONNX Runtime 必須透過 `CGO_ENABLED=1` 連結各作業系統與 CPU 架構專屬原生動態庫（`libonnxruntime.so` / `.dylib` / `.dll`）。
  - 為保護 `panGOlin` 核心與所有一般企業模組「`CGO_ENABLED=0` 單一純靜態執行檔跨平台極簡編譯部署」的核心優勢，且核心 `modules/decisions.Provider` 公開介面已於 `v0.12.0` / `v1.0.0` 完整定型，本套件一律作為獨立可選 Go sub-module 列於 `v1.x` 後續生態按需交付，絕不讓 CGO 進入根模組或阻塞 `v1.0.0` 發布。

---

<a id="s-6"></a>

## 6. 實作防踩坑清單（Implementation Pitfalls & Interop Traps）

實作 `v0.12.0` 規則引擎與高階企業身分模組時，必須特別防範以下高隱蔽性技術陷阱：

1. **`DecisionLog` 在 SQLite 單寫模式下使用 `RequiresNew` 的自我死鎖地雷（極重要）**：
   - 若業務服務已處於外層 `ReadWrite` UOW 中呼叫 `decisions.Evaluate`，此時在檔案型 SQLite（`_txlock=immediate` 或單連線池）下，外層交易正獨占唯一寫入鎖；若 `DecisionLog` 在 `Evaluate` 內部同步阻塞呼叫 `uow.RequiresNew` 開啟第二筆可寫交易寫入紀錄，**內層會等外層放鎖、外層會等內層返回，100% 發生死鎖直至 Timeout**！
   - **標準解法**：若當前無外層可寫 UOW，直接開獨立短可寫 UOW 落盤；若當前處於外層可寫 UOW 內，將待寫入之脫敏 `DecisionLog` 掛入外層 UOW 結束後的脫鉤回呼（或送入有界非阻塞背景批次寫入器，於外層 Commit **或** Rollback 釋放交易鎖之後立即以 `uow.Detach` 短交易落盤），兼顧「外層回滾不丟失失敗決策紀錄」與「跨三庫含 SQLite 零死鎖」。
2. **CEL → 三庫 SQL 轉譯（`PredicateSQL`）的 `NULL` 三值邏輯與 `LIKE` 跳脫地雷**：
   - SQL 的 `NULL` 採三值邏輯（`col != 'VIP'` 在 `col IS NULL` 時為 `UNKNOWN` 不命中），且 `LIKE` 中的 `%`、`_`、`\` 在 PostgreSQL、MySQL、SQLite 預設跳脫字元行為不同，整數／浮點除法與大小寫比對亦隨方言而異。
   - **標準解法**：嚴格限定可轉 SQL 的 CEL 運算子白名單；`contains` / `startsWith` / `endsWith` 轉譯為 `LIKE` 時必須強制對字面量跳脫 `%`、`_`、`\` 並顯式附加 `ESCAPE '\'`；可空欄位不等式比較必須顯式展開 `IS NULL` 語意對齊記憶體求值；凡含非白名單函式（如複雜正規表示式 `matches` 在無原生 POSIX regex 的標準 SQLite 驅動上）一律於編譯期標記 `SQLTranspilable = false` 拒絕轉 SQL，**絕不靜默產出與記憶體求值結果不一致的近似 SQL**。
3. **`decisions/stateful` 分組計數用 `+1 / -1` 增量累加造成永久漂移地雷**：
   - 在分散式重試、Worker 崩潰重送或 `EventTime` 微幅亂序情境下，若 `groupBy` 的組級活躍對象數採記憶體或欄位 `active_count = active_count + 1` 累加，只要一次邊界競爭就會永久失準（甚至出現負數或永遠解不掉的假告警）。必須嚴格執行 §3.2 的**第二段組鎖內 `SELECT COUNT(*)` 實表重算**，以單調遞增 `transition_seq` 作為 Outbox 事件冪等鍵。
4. **SCIM 2.0 與 Microsoft Entra ID / Okta 實戰互通性三大怪癖地雷**：
   - Microsoft Entra ID 傳送之 RFC 7644 `PATCH` 請求常見三大非典型寫法，實作純標準庫 SCIM Parser 時必須原生涵蓋並寫入回歸測試：
     1. `op` 值大小寫混用（如 `"Replace"`、`"Add"`、`"Remove"` 首字母大寫，而非全小寫 `"replace"`）；
     2. 修改單一布林／字串屬性時，`value` 可能以字串 `"True"` / `"False"` 傳入，或省略 `path` 而將多個帶複雜 URN 前綴（如 `"urn:ietf:params:scim:schemas:extension:enterprise:2.0:User:department"`）之鍵值包在單一 `value: { ... }` 物件內；
     3. `filter` 查詢（如 `userName eq "alice@corp.com"` 或 `externalId eq "..."`）運算子大小寫不敏感（`eq` / `EQ`）。
   - 嚴格限制 `filter` AST 深度與支援欄位白名單（僅允許具索引之 `userName`、`externalId`、`id`、`active`、`displayName`），防止惡意構造深層巢狀 SCIM Filter 造成全表掃描。
5. **WebAuthn 獨立依賴與 `SignCount = 0` 相容性地雷**：
   - 許多現代同步型雲端 Passkeys（如 Apple iCloud Keychain、Google Password Manager 多裝置同步金鑰）依 WebAuthn Level 2/3 規範**永遠回傳 `signCount = 0`**！複製偵測邏輯必須遵循規範：**僅當「先前已記錄 `storedSignCount > 0` 或本次 `newSignCount > 0`，且 `newSignCount <= storedSignCount`」時才判定為複製異常**；若兩者皆為 `0` 屬合法同步型 Passkey，不得誤鎖使用者帳號！
