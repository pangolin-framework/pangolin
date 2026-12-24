# panGOlin-framework｜v0.11 企業合規、業務協作與維運控制面規劃書

> **狀態**：`Planned`（對應 [ROADMAP](../ROADMAP.md) `v0.11.0` 與 `v1.x` 選配基礎設施子模組邊界）  
> **對照基線**：[VERSION](../VERSION) `0.10.0-dev`（以已發布之 `v0.9.0` 原始碼及 `v0.10.0` 規劃底座為基準）  
> **契約界線**：本文中所有新增套件、介面、資料表與遷移編號（規劃於 `4960xxx` 區間，嚴格 `< 5000000`）均為**擬議設計契約**，尚未交付執行期實作。所有持久化模組皆遵守設定驅動跨三庫可攜性（PostgreSQL `FORCE RLS` / MySQL 8.4 / SQLite）與根 `go.mod` 零新增第三方依賴（`.xlsx` 引擎隔離於獨立子模組 `platform/tabular/excel`）。

---

<a id="s-0"></a>

## 0. 首輪候選模組扣除依據、既有能力對照與合併原則

為於 **2027/01 發布 `v1.0.0`** 前一次收斂所有通用企業 CRUD／合規／協作與 SaaS 控制面資料表，本世代將共用 `persistence/uow`、`security/policy`、`security/keyring`、`platform/audit` 與 `events/outbox` 的企業模組集中於同一波三庫遷移（`4960xxx`）交付，並明確扣除以下不需重複開發之項目：

| 先前評估項目 | 查證結論與處置 | 實碼依據 |
|---|---|---|
| **Sequence Codes & Serial Numbers** | **已完成 → 扣除** | `v0.5.0` 已交付 [`platform/sequence`](../platform/sequence/README.md)（期間自動推導、租戶時區、隨 UOW 回滾、`Widen`/`Throw`）與 [`modules/serialnumber`](../modules/serialnumber/README.md)（混合基數里程表盤、Settings Host/Tenant 整棵取代＋Revision 快取、`OverflowTiers` 無停機擴容）。 |
| **Object Tags** | **已完成 → 扣除** | `v0.5.0` 已交付 [`modules/objecttags`](../modules/objecttags/README.md)（無 FK 雙表、權限與資源可見性解耦、單句 SQL 篩選與整頁取標籤、跨型別反查、清孤兒）及 [`modules/objecttags/sharelink`](../modules/objecttags/sharelink/README.md) 橋接。 |
| **C# OOP `ApplicationService` / `CrudAppService` / `DomainService` / `Dto` / `IObjectMapper`** | **Go 不適用＋慣用等價機制已完成 → 扣除** | Go 無類別繼承、Autofac 屬性注入與 Castle 虛擬方法動態代理攔截，且 [`AGENTS.md`](../AGENTS.md) 明禁反射攔截與預設萬用 `CrudAppService`。等價職責已由 [`application.Runner`](../application/README.md)（UOW＋`AuthzTiming`＋冪等）、[`domain`](../domain/README.md) Mixins／`ValueObject`／[`tools/vogen`](../tools/vogen/README.md)、[`transport/http.Endpoints`](../transport/http/README.md)、[`database.EntityMeta[T]`](../persistence/database/README.md) 與編譯期顯式型別轉換函式完整覆蓋（鷹架生產力由 `v0.10.0` `pangolin module add --preset crud` 補足）。 |
| **組織層 Settings / RateLimit / Permission 額外橋接包** | **固定 `Organization` 免另拆橋接包；改升級為通用「可自訂／平行權限隔離階層體系」** | `platform/settings`、`platform/ratelimit` 與 `security/policy` 雖已內建固定 `org.*` 支援，但尚有硬寫 `"org.organization"` / `"org.enterprise"` 的限制；將直接於 `v0.10.0`–`v0.11.0` 泛化為支援開發者自建任意多層與平行優先級 DAG 的核心 SPI 與 `security/scope/hierarchy` 套件（完整契約與 `UC-SH-01`–`UC-SH-18` 驗收案例見 **[可自訂權限隔離階層體系規劃書](panGOlin-framework_可自訂權限隔離階層體系規劃書.md)**）。 |

---

<a id="s-1"></a>

## 1. 欄位級個資保護與修改前後差異稽核（`security/pii` + `platform/audit`）

### 1.1 版本化加密欄位與跨三庫 HMAC 盲索引（`security/pii`）

建構於既有 [`security/keyring`](../security/keyring/README.md)（版本化金鑰與 `EnvelopeEncryptor`）與 [`domain.ValueObject`](../domain/README.md) 之上，解決金融、醫療、政府與 ISO 27001／個資法對敏感欄位（身分證號、手機、銀行帳號、病歷摘要）既要**靜態加密落地**又要**精確索引查詢**的需求：

1. **版本化加密 Codec（`pii.Encrypted[T]` / `ValueObject` 整合）**：
   - 密文格式攜帶明確金鑰版號與 Purpose 綁定（AAD 綁定 `(tenant_id, table, column)` 防止跨列／跨欄位剪貼重放攻擊：`Ciphertext Copy-Paste Attack`）。
   - 實作 `sql.Scanner` / `driver.Valuer`，並於 `fmt.Stringer`、`log/slog.LogValuer` 與預設 `json.Marshaler` 一律輸出紅字遮罩（如 `"[REDACTED]"` 或宣告之遮罩格式），防止意外透過結構體序列化或日誌外洩明文。
   - 支援金鑰輪替（`active` → `retiring`）：讀取時依標頭 `kid` 解密舊版、寫入與背景批次重加密工具自動升級至最新 `active` 金鑰。
2. **確定性 HMAC 盲索引（Blind Index，`pii.BlindIndex`）**：
   - 使用獨立於加密金鑰的專屬 KeyRing 用途（`pii.blind_index`），先對輸入值做明確正規化（如去連字號、Unicode NFC／小寫 Email），再計算租戶隔離之 `HMAC-SHA256(key, tenant_id + "\x00" + column + "\x00" + normalized)`（可設定截斷長度或完整 32-byte hex）。
   - 業務表同時保存加密欄位 `phone_enc` 與盲索引欄位 `phone_bidx`，無須全表解密即可跨 PostgreSQL、MySQL、SQLite 走標準 B-Tree 索引執行 `WHERE tenant_id = ? AND phone_bidx = ?` 精確查找與唯一約束。
3. **權限驅動解遮罩與強制查閱稽核（`pii.Unmask`）**：
   - 一般查詢 DTO 僅輸出宣告式遮罩值（如 `0912-***-678`、`a***@example.com`）。
   - 顯式解遮罩入口 `pii.Unmask(ctx, authorizer, auditRecorder, UnmaskRequest{Permission: "customers.pii.unmask", Resource: ..., Field: ...})` **必須在可寫 UOW（或獨立短可寫稽核 UOW）內同時通過 `policy.Require` 並成功寫入 `platform/audit` 查閱紀錄後才回傳明文**；稽核寫入失敗即 fail-closed 拒絕回傳明文。

### 1.2 顯式修改前後欄位變更 Diff 稽核輔助（`platform/audit` 擴充）

不採用隱式 ORM 反射掃描全欄位黑箱，於 [`platform/audit`](../platform/audit/README.md) 提供型別安全之顯式 `DiffBuilder`：

- `audit.NewDiff().String("title", before.Title, after.Title).Money("amount", ...).Masked("bank_account", mask(before.Acct), mask(after.Acct))`：僅記錄實際發生異動的欄位 `{field, old, new}` 清單並組入 `Record.Extra["changes"]`，自動套用既有 `Record.Extra` 敏感鍵 fail-closed 守衛（若誤傳 `password`/`secret`/`token` 等未遮罩敏感鍵名直接拒絕），並完整納入 `pangolin-audit-v3` SHA-256 雜湊鏈保護。

---

<a id="s-2"></a>

## 2. 物件外部中繼資料（`modules/objectmetadata`）

### 2.1 與擁有者端 `domain.ExtraProperties` 的正交分界

| 面向 | 既有 `domain.ExtraProperties`（擁有者擴充） | 新增 `modules/objectmetadata`（非擁有者外部中繼資料） |
|---|---|---|
| **寫入主體** | 業務聚合根本身的建立／編輯流程 | 非資料擁有者（外部 ERP／CRM 同步單號、匯入批次號、同步游標、管理員內部註記） |
| **儲存位置** | 業務聚合根主表同一列之 JSON 欄位 | 獨立單表 `pangolin_objectmetadata.entries`（**無任何業務表 FK**） |
| **聚合根副作用** | 推進聚合根樂觀鎖 `Version`、更新 `UpdatedAt`、觸發業務更新事件 | **零觸動目標聚合根**：不改業務列、不推進 `Version`、不發業務事件，背景同步與前台使用者編輯永不互相造成 `409` 衝突 |

### 2.2 資料契約、宣告式驗證與查詢能力

1. **資料表與多型 `string` 契約**：
   - 主鍵／唯一鍵：`(tenant_id, scope_kind, scope_id, object_type, object_id, namespace, key)`，`object_id` 嚴格維持與 `objecttags`／`objectversioning`／`sharelink` 一致的 `string`（`VARCHAR(128)`，禁止空白與首尾空白）；值 `value` 為 `VARCHAR(500)` 且採序數／二進位比對定序（MySQL `utf8mb4_bin`），避免尾端空白或大小寫摺疊造成索引歧義；PostgreSQL 啟用 `FORCE ROW LEVEL SECURITY`；併發新增／更新衝突統一映射為 `409 CONFLICT`。
2. **宣告式 `Namespace` / `Key` 治理**：
   - `Namespace` 與 `Key` 皆須符合 `DottedName` 格式；`NamespaceDefinition` 宣告 `AppliesTo`（限定允許掛載的 `object_type` 集合）、`AllowUndeclaredKeys`（預設 `false`）、每物件於該 Namespace 下最大鍵數與單次 `SetBatch` 筆數上限；`KeyDefinition` 支援 `MaxLength` 與值型別正規化／驗證器（字串、整數、布林、RFC 3339 時間戳、列舉）；啟動期於 `PostConfigure`／`Seal` 一次完整檢查重複或非法宣告。
3. **高效單句 SQL 反查、批次讀取與殘留治理**：
   - `PredicateSQL` / `ExistsSubquery`：產出方言中立單句 `EXISTS` 子查詢嵌入業務主表 `EntitySelect[T]`／`QuerySpec`（依外部單號反查業務單據時，自動受業務主表自身的 Tenant/Scope 與軟刪除濾鏡保護，已刪除殘留列不會幽靈浮現）。
   - `BatchLookup`：對列表頁一頁 `N` 筆 `object_id` 以**單句 SQL `IN (...)`** 一次取回指定 Namespaces 鍵值，杜絕 N+1 查詢。
   - `Reader` 與 `Maintenance`：提供跨物件系統盤點（`GetUsage` 統計各 Namespace/Key 筆數並標示設定移除後的未宣告殘留項；分頁調閱強制指定 `Namespace` 防全表掃描）與已硬刪業務物件之孤兒 Metadata 批次清理。模組本身**不暴露公開通用 HTTP Controller**，讀寫可見性一律由各業務應用端點顯式守門。

---

<a id="s-3"></a>

## 3. 業務物件簽出編輯鎖（`modules/objectlocking` + `objectversioning` 橋接）

### 3.1 三層鎖定機制職責分界

- `platform/lock`：跨節點／行程短時間基礎設施分散式互斥鎖（如排程選主、狀態機分區鎖）。
- `persistence/database.RowLock`：單一可寫 DB 交易生命週期內的 `SELECT ... FOR UPDATE` 列鎖（毫秒級）。
- **`modules/objectlocking`（本模組）**：跨多次 HTTP 請求、維持數分鐘至數小時的**多人協作表單／文件簽出獨占編輯鎖**（WebDAV RFC 4918 Lock Token 模式）。

### 3.2 核心機制與 Go Entity-First 單句 SQL 原子防護

1. **一次性 Lock Token 與 Ambient 出示紀律**：
   - `Acquire(ctx, target, ttl, reason)`：僅在建立鎖的當下回傳明文隨機 `LockToken` 一次；資料庫僅保存 `SHA-256(token)`、`holder_principal_id`、`acquired_at`、`expires_at`（取自 `kernel/clock` UTC）與 `reason`。支援持有者憑 Token `Refresh`、冪等 `Release`，以及持有專屬特權 Permission（如 `<resource>.lock.break`）管理員執行強制解鎖 **`Break`**（強制寫入 `platform/audit` 與通知／告警事件）。
   - **認 Token 不只認人**：寫入時透過 HTTP `X-Lock-Token` Header（由中介層提取存入 package-private `ambient.Var`）或程式顯式 `objectlocking.WithToken(ctx, tok)` 出示；**同一位使用者開兩個瀏覽器分頁，未持該分頁 Token 的寫入同樣攔截（`423 Locked` / `OBJECT_LOCKED`）**。
   - **背景邊界自動清空**：背景 `platform/jobs`、事件 Consumer 與 `uow.Detach(ctx)` 入口預設不繼承任何請求期 Lock Token 或 `Bypass` 標記；系統背景自動結案若需無視人工編輯鎖，必須於受控業務服務顯式呼叫 `objectlocking.WithSystemBypass(ctx, reason)`。
2. **拒絕 ORM Shadow Property 黑箱，採 Go `Entity-First` 單句 SQL 原子 CAS**：
   - `panGOlin` 不採 EF Core `ChangeTracker` 攔截器或任意 SQL AST 改寫。可鎖定聚合根透過嵌入 `domain.Lockable`（或於獨立鎖表配對 `PredicateSQL`），由 `database.EntityMeta[T]`（及 `persistence/bob` 寫入防護 Mod）在執行根實體 `UPDATE` / `DELETE` 的**同一句 SQL `WHERE` 條件**原子驗證：
     `AND (lock_token_hash IS NULL OR lock_expires_at <= ? OR lock_token_hash = ?)`，並在過期無鎖寫入成功時於同一句 `SET` 順帶清空殘留過期鎖欄位，跨 PostgreSQL / MySQL / SQLite 零 Trigger、零競態視窗！
   - 子集合（明細行）增刪改必須透過根聚合根推進版號並觸發同一句鎖條件核對；無顯式 `Bypass` 之整批條件盲寫預設拒絕。
3. **獨立橋接 `modules/objectversioning/objectlocking`**：
   - 兩模組核心互不匯入；安裝橋接包後，`objectversioning` 的 `Commit` / `Publish` / `Restore` 自動納入鎖比對，並提供 `CheckInAndCommit(ctx, target, snapshot, token)` 在**同一個可寫 UOW 內原子完成「產出新版本快照 ＋ 釋放簽出鎖」**。

---

<a id="s-4"></a>

## 4. 資源分享跨區間進階補強（`modules/sharelink` v2 + `sharelink/organization` 橋接）

於既有 `v0.4.0` [`modules/sharelink`](../modules/sharelink/README.md)（單筆資源 SHA-256 雜湊長碼、效期、次數上限、撤銷與稽核）基礎上，補齊外部協作與跨組織邊界能力：

1. **Crockford Base32 可手打短碼、換碼與失敗出示防猜測限流**：
   - 支援生成高可讀性短碼（自動正規化大小寫、`I`/`L` → `1`、`O` → `0`、忽略分隔連字號 `-`）與保留原分享設定之 `ResetCode`（舊碼立即失效）。
   - 對接 `platform/ratelimit`：**僅在出示無效／不存在／已過期／已撤銷短碼（驗證失敗）時**扣減來源 Client IP（經 `ClientFromContext`）與租戶桶配額，超限回 `429` + `Retry-After`，防止暴力枚舉短碼同時不懲罰正常高頻協作請求。
2. **雙層守門、`CrossBoundaryAccessScope` 與防再委派 `Suspend`**：
   - **HTTP 出示中介層防探測**：請求攜帶無效或過期分享碼時，中介層將其**視同未出示分享碼**繼續交由標準授權管線裁決（匿名者得 `401`、無權登入者得 `403`/`404`），不讓攻擊者藉由特定錯誤碼探測某分享碼曾經存在。
   - **`CrossBoundaryAccessScope` 與內部 `DataAccessScope` 嚴格分離**：模組提供方言中立單句 SQL 條件合成器（`IncludeRead` / `IncludeWrite`），僅在顯式宣告支援分享之資源查詢與寫入端點併入該筆受委派資源 ID。
   - **禁止委派權限自我放大（`Suspend`）**：分享管理端點（建立分享、換碼、撤銷、修改權限）入口自動 `Suspend` 當前請求出示之分享憑證，確保「持可編輯分享碼進入的人」絕不能再簽發新分享碼或延長自身效期。
3. **無狀態加密匿名訪客會期把手（`HolderKey`）**：
   - 針對免登入匿名協作（如外部客戶填表、團購／共乘登記），以 `security/keyring` AES-256-GCM 封裝綁定 `(tenant_id, share_id, holder_uid, issued_at, expires_at)` 之無狀態 `HolderKey`（搭配選填顯示名稱 `X-Share-Holder-Name` 驗證長度與控制字元），**免建訪客假帳號、免寫 Session 資料表**即可讓同一匿名訪客在會期內只修改／取消自己提交的明細，且分享碼一撤銷或過期即自動連帶失效。
4. **跨組織橋接（`modules/sharelink/organization`）與下游轉送（`propagation`）**：
   - 非該組織成員（同租戶他組織成員或允許匿名之訪客）出示有效組織資源分享碼時，由橋接 Resolver 建立受限的**分享委派組織 Scope Binding**（僅能存取該分享碼綁定之資源與動作，不取得組織成員身分，故看不到組織設定或成員名冊；同一請求若同時出示橫跨不同組織的多組分享碼直接回 `400 SHARE_SCOPE_CONFLICT`）。
   - 擴充 `transport/http/propagation` 簽章 Claims 安全攜帶已驗證之委派分享上下文與 `HolderKey` 至下游微服務。

---

<a id="s-5"></a>

## 5. 多通道通知中心與交易信件／IM 投遞（`platform/mail` + `modules/notification`）

1. **`platform/mail`（純標準庫郵件與訊息渲染基座）**：
   - 純 stdlib `net/smtp` + `crypto/tls` 投遞器（支援隱式 TLS 465、STARTTLS 587、內網無認證中繼、嚴格 CRLF Header Injection 攔截與附件大小上限）。
   - 內建 `MemoryMailer`（供 `pangolintest` 直接斷言收件人、主旨與渲染內容）與本機 Mailpit／SMTP 開發配置；雲端專有 HTTP API（如 AWS SES、SendGrid）保留為獨立可選 Go sub-module。
   - 範本整合：直接讀取 `kernel/vfs` 疊層資源並結合 `platform/i18n` 租戶語系／時區安全渲染 HTML（`html/template` 自動跳脫）與純文字雙格式信件（Multipart Alternative）。
2. **`modules/notification`（站內通知信箱＋多通道可靠非同步投遞）**：
   - **三庫中立資料表**：`notification_messages`（站內信箱：接收者、分類、嚴重度、標題／摘要／行動連結、已讀時間）、`notification_preferences`（使用者對各通知類別在 `in_app`、`email`、`webhook_im` 等通道的啟閉偏好；安全關鍵通知如密碼重設／MFA 異動標記 `Mandatory: true` 不可被使用者關閉）。
   - **與業務交易原子一致**：業務服務在可寫 UOW 內呼叫 `notification.Publish(ctx, ...)`，站內信箱紀錄與外部通道投遞工作（經 `events/outbox` 或 `platform/jobs` 入列，以穩定投遞 ID 作外部寄送冪等鍵）**同交易落盤**，業務回滾絕不誤發信件。
   - **外部 IM 與即時推播橋接**：內建透過 `platform/httpclient` 投遞 Slack／Microsoft Teams／通用企業 IM Webhook 通道，並提供獨立橋接包 `modules/notification/realtime` 於 UOW `Committed` 後即時推播未讀計數與通知卡片至線上瀏覽器。

---

<a id="s-6"></a>

## 6. 虛擬檔案目錄管理與表格串流匯入匯出（`modules/filemanagement` + `platform/tabular`）

### 6.1 虛擬檔案與目錄管理（`modules/filemanagement`）

建構於既有扁平物理儲存 [`platform/blob`](../platform/blob/README.md) 與方案配額 [`platform/features`](../platform/features/README.md) 之上，提供企業文件庫完整虛擬檔案系統語意：

1. **單表統一命名空間與三個識別分離**：
   - 單表 `fm_entries`（`kind`: `file` | `directory`，`parent_id` 自參照外鍵，根層為 `NULL`）：`ID` 為 API 操作主鍵；`VirtualPath` 由目錄鏈動態組合（**目錄改名或搬移整棵子樹只改 DB、零物理 Blob 搬移**）；物理 `StorageKey` 一經寫入不可變且不對前端外洩。
   - 同層檔案與目錄共用**大小寫不敏感唯一名稱**（程式層 `OrdinalIgnoreCase` 檢查搭配 DB 唯一索引雙重保護），上傳／搬移支援 `Fail`（`409`）、`AutoRename`、`Overwrite`（僅限覆寫檔案，撞目錄仍回 `409`；覆寫中途失敗原檔內容與 metadata 毫髮無傷）。
2. **Blob I/O 嚴格不包進長 DB 交易＋硬配額預留（`Reservation`）＋掃毒 Hook**：
   - 明確禁止在開啟中的外層 DB 交易內呼叫串流上傳或硬刪除（避免慢速網路 I/O 拖垮 DB 連線池與列鎖，亦避免 DB 回滾帶不走已寫入之 Blob）：
     1. **短 UOW 1（預留）**：鎖定租戶／使用者配額列，檢查 `platform/features` 方案總量與使用者分配額度（超限回 **`403 QUOTA_EXCEEDED`** 而非 `429`，防止客戶端把配額滿當成限流自動重傳整個大檔！），寫入 `fm_reservations` 與 `Pending` 項目（上傳失敗標 `Failed` 且不佔用同層名稱）。
     2. **交易外串流寫入與安全檢驗 Hook**：串流寫入 `platform/blob`（嚴格以預留位元組截斷超限串流），寫完後執行可插拔 **`ContentValidator` / `MalwareScanner` Port**（內建真實檔案 Magic Header 與宣告 MIME 一致性檢查，並可外接 ClamAV／ICAP 掃毒；未通過立即刪除暫存 Blob 並標記拒絕，絕不標為 `Ready`）。
     3. **短 UOW 2（轉正）**：原子將項目轉為 `Ready`、消耗 `Reservation` 並更新正式用量（支援十萬筆內零漂移 `Aggregate` 即時加總模式，以及百萬筆高併發 `Counter` 計數模式＋背景週期對帳校正）。
3. **垃圾桶（Trash）、雙層存取範圍與版本／分享橋接**：
   - **垃圾桶與連帶還原**：遞迴軟刪除目錄時整棵子樹共用同一批次 `deleted_batch_at`；`ListTrash` 預設 `rootsOnly = true` 將整棵被刪子樹收斂為單一頂層項目，`Restore` 一鍵連帶還原同批次子孫（若原位置已被同名新檔佔用則自動改名），過期垃圾桶與逾時中斷預留由每租戶背景清理 Worker 回收並可選發送 Outbox `Purged` 事件。
   - **雙層範圍分離**：區分讀寫全路徑強制套用的資料存取範圍（誰擁有／誰被分享，範圍外一律回 `404` 不洩漏存在性，唯讀無寫權回 `403`）與列表／瀏覽專用之 `VisibleScope`（父目錄不可見則子孫於列表與路徑反查自動隱藏）。
   - **選配預簽名直傳 Port 與獨立橋接包**：預留 `PresignedUploadPort`（供 `blob/s3` 大檔直傳後回呼驗證轉正）；提供獨立橋接包 `modules/filemanagement/objectversioning`（單 Blob Key 單擁有者免 refcount：覆寫自動將舊 Key 留成歷史版本、支援讀舊版／退回舊版／`KeepLast` 修剪與永久刪除連帶清舊版 Blob）及 `modules/filemanagement/sharelink`。

### 6.2 結構化表格串流匯入匯出（`platform/tabular` + 獨立子模組 `platform/tabular/excel`）

- **根模組 `platform/tabular`（純標準庫零新依賴）**：
  - 泛型串流契約 `Exporter[T]` / `Importer[T]` 與欄位映射宣告（標題、必填、型別解析與單列業務驗證）。
  - **防 CSV 公式注入（CSV Formula Injection Defense，預設強制開啟）**：匯出字串值若以 `=`、`+`、`-`、`@`、`\t`、`\r` 開頭，自動進行安全前綴跳脫，防止管理員用 Excel 開啟匯出報表時觸發惡意巨集／DDE 指令。
  - **逐列結構化錯誤回報（`RowError{Row, Column, Code, Message}`）**：匯入預檢（Dry-Run）或批次寫入不因單列格式錯誤丟出模糊 `500`，而是精確回報第幾列哪一欄違規（上限有界防錯誤陣列爆記憶體）；大量資料匯出標準對接 `platform/jobs` + `platform/blob` 非同步產檔下載。
- **獨立 Go sub-module `platform/tabular/excel`**：封裝 `github.com/xuri/excelize/v2` 串流 `StreamWriter` / `Rows` 迭代器實作同一套 `tabular` 契約，維持根 `go.mod` 極簡。

---

<a id="s-7"></a>

## 7. 長流程動態配置／SLA 逾時補強與薄層人工簽核治理（`modules/workflow` 演進 + `modules/approval`）

### 7.1 架構決策：不重造第二套流程狀態機

既有 [`modules/workflow`](../modules/workflow/workflow.go) 已具備三庫持久化實例、事件訂閱、定時喚醒、分散式鎖（`wf:inst` / `wf:ev`）、`StepBack` 退回與反向 `Compensate` 補償。為支援企業表單簽核與執行期流程調整，採**「底層補強 `modules/workflow` → 官方提供輕量雙人覆核食譜 → 上層疊加零重複狀態機之薄層 `modules/approval`」**三階分層設計：

```mermaid
flowchart TD
    APP["業務單據服務 (採購單 / 出帳 / 高風險管理操作)"]
    LIGHT["輕量場景：直接使用 workflow + policy.ResourcePolicy + objectlocking"]
    APPR["標準多關卡簽核：modules/approval (待辦收件匣 / 禁自審穿透代理鏈 / Quorum 計票 / 快照 Hash)"]
    WF["modules/workflow (程式碼 Definition 雙軌 + 動態 DefinitionSpec 版本釘選 + WaitForEventWithTimeout)"]
    BRIDGES["選配橋接：objectlocking (送審鎖單) / objectversioning (鎖定版號) / notification (待簽與催辦通知) / decisions/cel (動態分支)"]

    APP --> LIGHT
    APP --> APPR
    LIGHT --> WF
    APPR --> WF
    APPR -. "獨立橋接包" .-> BRIDGES
    WF -. "v0.12 選配橋接" .-> BRIDGES
```

### 7.2 `modules/workflow` 兩項核心補強

1. **執行期動態流程配置（`DefinitionSpec` + `ActivityRegistry` + `definition_version` 版本釘選）**：
   - 與既有 Go 程式碼 `NewDefinition(...)` 雙軌並存，新增三庫資料表 `pangolin_workflow.definitions`（支援 Host 預設範本與租戶／Scope 獨立流程配置，啟用 PostgreSQL `FORCE RLS`）。
   - **嚴禁任意腳本執行（杜絕 RCE）**：動態配置 JSON 僅宣告節點拓撲、等待事件名、SLA 逾時與結構化轉移條件（複雜條件於 `v0.12.0` 透過獨立橋接包委由 `modules/decisions/cel` 評估）；所有業務副作用與補償動作一律透過字串名稱綁定編譯期註冊於 `ActivityRegistry` 的具名 Go Handler。
   - **發佈期靜態圖形檢查與進行中實例版本釘選**：發佈不可變新版號前，靜態驗證所有引用之 `Activity` 已註冊、起點存在、無不可達孤立節點，且**不存在不含 `Wait*` 暫停節點之同步有向環（防止無界死迴圈耗盡 Worker）**；於 `pangolin_workflow.instances` 附加遷移新增 `definition_version` 欄位（程式碼定義固定為 `0` 100% 向下相容），開單當下釘死版號，確保線上發佈新版流程絕不破壞進行中實例或 `StepBack` 退回路徑。
2. **補齊 `WaitForEventWithTimeout`（事件與 SLA 逾時原子競爭原語）**：
   - 直接複用 `pangolin_workflow.instances` 既有的 `wait_event_name`、`wait_event_key` 與 `next_wake_at` 三個欄位：進入等待時於同一交易寫入 `Subscription` 並設定 `NextWakeAt = clk.Now().UTC().Add(timeout)`。
   - 沿用既有 `wf:inst -> wf:ev` 固定鎖序與 `Version` CAS 原子裁決競爭結果：**事件先到**則消耗事件、清除 `NextWakeAt` 並推進至 `nextStep`；**SLA 逾時先到**（由到期 Worker 喚醒）則刪除 `Subscription`、清空 `wait_event_*` 並推進至 `onTimeoutStep`（執行催辦通知、主管升級或自動逾期退回），完整相容既有 `Suspend` / `Resume` 與 `StepBack`。

### 7.3 官方輕量 Maker-Checker 食譜與 `modules/approval` 人類簽核薄層

- **輕量雙人覆核食譜（免裝 `modules/approval`）**：於官方文件示範僅需「一人送出、另一位具覆核權限者核准」時，直接組合 `modules/workflow`（單一 `WaitForEventWithTimeout`）＋ `security/policy`（`ResourcePolicy` 驗證 `checker.ID != maker.ID` 且具 `*.approve` 權限）＋ `modules/objectlocking`（送審期間鎖死原單禁止修改）。
- **`modules/approval`（企業多關卡簽核治理薄層）**：底層流程推進與逾時計時 100% 委由 `workflow.Runtime` 驅動，本模組專注解決四件人類組織簽核問題：
  1. **待辦收件匣索引表（`approval_tasks`）**：跨三庫高效分頁查詢「待我簽核」、「我代理簽核」、「我已處理」與「我發起的申請單」（解決純 `workflow.instances.state_json` 無法依候選簽核人索引查詢的問題）。
  2. **`Maker != Checker` 強制禁自審硬防線（穿透代理人鏈）**：內建具效期與防循環檢查之休假職務代理表（`approval_delegations`）；簽核裁決時強制驗證實際操作者與原指派人皆非申請人（**嚴防 A 送單後剛好擔任主管 B 的休假代理人，藉代理身分自己審過自己的單！**）。
  3. **會簽／比例決計票（Quorum `N-of-M`）與動態加簽／轉派**：支援單簽（Any）、全體會簽（All）、比例決（Quorum `N-of-M`，按主體嚴格去重計票，達標或確定無法達標時才向底層 `workflow` 發出單一通關／駁回事件）、退回指定歷史關卡補件，以及受權限與稽核保護的執行期臨時加簽（前加簽／並加簽）與轉派。
  4. **送審單據快照防竄改與跨模組橋接**：開立簽核單時強制記錄目標業務單據正規化快照之 `SHA-256`（或綁定 `objectversioning` 版號），核准執行前重驗 Hash 一致，並同交易寫入 `platform/audit`；以獨立橋接包對接 `objectlocking`（送審自動上鎖、結案／退回解鎖）、`objectversioning` 與 `notification`（派單、催辦、結案自動通知）。

---

<a id="s-8"></a>

## 8. Host 租戶生命週期管理、跨三庫佇列／排程運維控制面與 `v1.x` 選配邊界

### 8.1 Host 租戶生命週期管理（`modules/tenantmanagement`）

補齊既有 [`tenancy`](../tenancy/database/README.md) 與 [`persistence/tenantdb`](../persistence/tenantdb/README.md) 上方的 SaaS Host 控制面主檔管理：

1. **Host-Only 邊界與穩定識別／名稱不釋出防劫持**：
   - 租戶主檔 `tm_tenants` 僅存在於 Host 資料庫，任何在非 Host（一般租戶）情境下對 `TenantManager` 的呼叫一律 fail-closed 回 `403 HOST_ONLY`。
   - 租戶主鍵 `ID` 建立後永不可變；顯示與路由識別名稱 `Name`（及不分大小寫 `NormalizedName`）可改名，但**嚴禁名稱本身為 UUID 格式**（防止 `FindByIDOrName` 與其他租戶主鍵混淆）。
   - **軟刪除永不釋出名稱**：唯一索引涵蓋已軟刪除列；刪除租戶僅轉為軟刪除墓碑且保留原名稱佔用，防止外部子網域、登入連結或第三方系統設定被新建的同名租戶靜默劫持（確需釋出名稱須先顯式改名並留稽核再刪除）。
2. **UOW 提交後主動快取失效、防穿透負快取與即時斷流**：
   - 依 `id:<id>` 與 `name:<normalized>` 雙鍵快取，並對查無結果寫入短效**負快取（Negative Cache）**（超長非法名稱直接拒絕不入快取），防止攻擊者以隨機假租戶名打穿 Host DB。
   - 建立、改名（新舊名皆清）、停用、刪除或更新連線字串時，**等待外層 UOW `Committed` 後立即主動清除快取（失效失敗不靜默吞錯）**，確保租戶一停用，下一個 HTTP 請求與該租戶名下所有 API Key／背景委派工作立即 `403` 斷流。
3. **專屬加密 DSN 與自動開通事件**：
   - 租戶專屬連線字串透過 `security/keyring` 信封加密保存並直接對接 `persistence/tenantdb` 路由器；建立租戶或變更 DSN 同交易寫入 `events/outbox`（Payload 絕不含明文 DSN 密碼，僅帶租戶 ID 與連線版本號），供開通 Worker 自動對新庫執行 `MigrateAll` 與 `persistence/seed` 初始化。

### 8.2 跨三庫 Outbox / Inbox / Jobs 死信與排程運維控制面

將原先僅存在於 PostgreSQL 底層的死信維護能力提升為**跨三庫（PG / MySQL / SQLite）中立的運維管理服務與版本化 Admin HTTP API**（直接支撐 `pangolin-ui` 管理後台）：

- **佇列觀測與死信（DLQ）授權重送**：分頁查詢各租戶／全域 Outbox、Inbox、Jobs 之 `pending` / `processing` / `dead` 筆數、最舊積壓時間與脫敏錯誤摘要；提供單筆與有界批次 `ReplayDead`（強制驗證專屬運維 Permission、保留原始 Event/Job ID 與完整 `ScopeRef` owner 絕不改寫歸屬，並於**同一可寫 UOW 寫入 `platform/audit` 必要稽核**）。
- **背景 Job 與 Cron 排程控制**：支援待執行／重試中 Job 安全取消（記錄取消者與原因）、Cron 排程定義列表檢視、暫停（`Pause`）／恢復（`Resume`）與受稽核的立即手動觸發一次（`TriggerNow`）。

### 8.3 `v1.x` 選配基礎設施子模組邊界（核心 Port 於 `v1.0.0` 凍結）

以下重型外部 SDK 轉接器完全遵循既有核心已定義並將於 `v1.0.0` 凍結之 Port，列於 `v1.x` 獨立 Go sub-module 按需交付，不增加核心依賴亦不壓縮 `2027/01` `v1.0.0` 發版時程：

- **`security/keyring/kms` 與 `security/keyring/vault`**：實作 `keyring.EnvelopeEncryptor` Port，以 AWS KMS、GCP Cloud KMS、Azure Key Vault 或 HashiCorp Vault 根金鑰（KEK）封裝本機／DB 資料加密金鑰（DEK）。
- **`transport/grpc`**：微服務拆分後之內部 gRPC Unary／Stream Interceptor 子模組，自動傳遞與驗證 W3C `traceparent`、`transport/http/propagation` 簽章身分／Tenant／Scope／分享憑證、剩餘 Deadline 預算與標準錯誤碼映射。
- **`events/kafka` 與 `events/redis`**：實作 `events/outbox` 與 `events/inbox` Broker 傳輸 Port，支援企業既有 Apache Kafka 或 Redis Streams 基礎設施。

---

<a id="s-9"></a>

## 9. 實作防踩坑清單（Implementation Pitfalls & Multi-DB Gotchas）

實作 `v0.11.0` 跨三庫持久化模組時，必須嚴格防範以下在 `v0.7`–`v0.8` 實證踩過的資料庫與交易地雷：

1. **SQLite 單寫連線（`_txlock=immediate` / `MaxOpenConns(1)`）內嵌連線死鎖地雷**：
   - 所有新增 DB Store（`objectmetadata`、`objectlocking`、`notification`、`filemanagement`、`workflow`、`approval`）以及 `pii.Unmask` 的強制查閱稽核寫入，**必須無條件優先從 `persistence/database.Current(ctx)` 取得當前活動中的 UOW Executor**！若在已開啟的可寫 UOW 內越過 `Current(ctx)` 直接向 `*sql.DB` Pool 要第二條連線，在 SQLite 下會 100% 發生自我死鎖。
   - 反之，`modules/tenantmanagement` 的 `TenantStore` 在任意租戶請求中回源查詢 Host `tm_tenants` 時，若與 SQLite `_txlock=immediate` 共處，須對齊 [`modules/organization`](../modules/organization/README.md) 的獨立唯讀連線模式（`?mode=ro` 專用讀取句柄），避免卡在寫入鎖上。
2. **PostgreSQL `FORCE RLS` 與 `pangolin_app` / `pangolin_worker` 角色權限地雷**：
   - 框架啟動時 `postgres.ValidateAppRole` 會強制驗證應用連線角色非 superuser、非 table owner 且無 `BYPASSRLS`。
   - `pangolin_app` 受 `exact_owner` RLS 約束，**看不到跨組織 Scope 或跨租戶資料列**；因此 `objectmetadata` 跨 Scope 殘留清理、`filemanagement` 每租戶垃圾桶與逾時預留回收 Worker，以及 `events`/`jobs` 控制面跨 Scope 佇列統計與死信重送，在 PostgreSQL 遷移檔（`4960xxx`）中**必須明確為 `pangolin_worker`（或受控控制面執行路徑）宣告對應的 RLS Policy 與最小 `GRANT`**，否則背景清理會靜默掃到 0 筆（如同 `platform/audit` 驗鏈必須走 worker 角色的教訓，見 [ADR18](../docs/adr/ADR18-review-5a4ca2e-fences.md)）。
3. **MySQL 8.4 `utf8mb4_bin` 定序不一致導致外鍵／索引失敗地雷**：
   - 既有核心表採用 `utf8mb4_bin`（見 `v0.8.3` 修補紀錄）；`4960xxx` 的 MySQL 遷移檔在建立任何字串主鍵／索引與同表自參照外鍵（如 `fm_entries.parent_id`）時，必須明確一致指定 `COLLATE utf8mb4_bin`；而 `filemanagement` 的「同層檔名不分大小寫唯一」應以獨立正規化小寫欄位 `normalized_name` 建唯一索引（搭配 PostgreSQL 根層 `parent_id IS NULL` partial unique index 處理 SQL `NULL != NULL` 特性！），不依賴各資料庫預設 Collation 差異。
4. **`platform/settings` / `platform/features` 政策預設值誤設為 `Ceiling` 地雷**：
   - `filemanagement` 儲存空間上限、`objectmetadata` 單物件鍵數上限等屬「可調管理政策」，若對接 `settings` / `features`，**嚴禁**把日常預設值（如 `100 MiB`）寫死進 `Validate` 上限或搭配 `Ceiling: true`（否則租戶升級方案時會被 `Default` 天花板鎖死永遠調不上去；詳見 [`platform/settings/README.md`](../platform/settings/README.md) 設計準則）。
5. **`modules/workflow` `WaitForEventWithTimeout` 雙重推進競態地雷**：
   - 當外部 `PublishEvent` 與背景到期掃描 Worker 在同一時刻針對同一筆 `instance_id` 觸發時，僅靠外層查詢條件不足以防重；必須在取得既有 `wf:inst:<id>` 鎖後，於可寫 UOW 內重讀 `Instance` 並核對 `(Status == StatusWaiting, CurrentStep, Version)` 完全吻合，勝出方同交易清除另一側（刪 `Subscription` 或清 `NextWakeAt`）並遞增 `Version`，敗方看到版號或步驟已變即安靜退出，杜絕同一關卡同時觸發「通過」與「逾時催辦／退回」。
6. **新增獨立 Go 子模組（`platform/tabular/excel`）之多模組發版與品質登錄地雷**：
   - 新增任何含獨立 `go.mod` 之子模組時，必須同步將其登錄至 `tests/quality/standard.json` 的 `optional_submodules` 與 `scripts/usecase_evidence.py` 的 `OPTIONAL` 清單，並確保 `python scripts/check_release_versions.py --list-submodules` 能正確探索且 `require` 根模組版號對齊，否則兩段式發版 pre-push 與覆蓋率閘門會直接阻擋。
