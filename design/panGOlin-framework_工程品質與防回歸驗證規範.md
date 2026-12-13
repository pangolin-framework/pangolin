# panGOlin 工程品質與防回歸驗證體系改善提案

> **提案性質：** RFC／工程治理建議（非官方已採納規範）  
> **適用對象：** panGOlin 維護者、模組開發者、Reviewer、QA、Release Maintainer 與 Coding Agent  
> **建議適用階段：** v0.8.0 穩定化至 v1.0.0 契約凍結  
> **參考基準：** 第三輪外部稽核，`develop` v0.8.0-dev，Commit [`98488a4b0bebdbdc05acfb44554940c2025e67d6`](https://github.com/pangolin-framework/pangolin/commit/98488a4b0bebdbdc05acfb44554940c2025e67d6)，2026-12-11（Asia/Taipei）  
> **狀態：** Proposed；所有新增閘門、目錄與門檻均為建議，須由維護者依實際 CI 與資源調整。

本文保留原始 RFC 狀態與歷史。逐條採納與執行狀態以 [治理狀態登錄](../tests/quality/governance.json) 為準；ACCEPTED 不代表已實作或已通過驗證，只有列明有效 commit、gate 與同候選證據才可標示 ENFORCED。遠端 branch rules 的落地另須實際設定與拒絕合併的證據。

## 1. Executive Summary

panGOlin 已建立模組化 Runtime、UOW、三資料庫持久化、租戶隔離、身分與授權、事件、背景工作及企業業務引擎。現有單元測試、Race Detector、Fuzz、對抗式安全測試、真實服務整合、黑箱使用案例、契約檢查與 Benchmark 等品質措施應保留。

然而，近幾輪稽核發現：部分修補消除了原先的錯誤路徑，卻改變其他模組、舊資料、交易或外部資源的生命週期。這類問題不能僅靠提升語句覆蓋率、加入針對單一反例的回歸測試或快速增加防禦條件解決。

**建議轉向 Invariant-driven Verification（不變量驅動驗證）：先規範正確性，再驗證實作；將缺陷修補視為契約變更，並以跨模組、跨版本、跨程序及故障情境重新證明相關契約。**

建議 v0.8.0 進入功能凍結期，允許必要安全修補、資料相容性修補與驗證工具改善；暫緩無關新功能與大型重構。v1.0.0 以可重複的驗收證據作為發布準則，而非以功能數量或單一覆蓋率為準。

本提案無法保證零缺陷；目標是降低回歸風險、縮短發現時間、避免未驗證的修改被誤判為可發布。外部稽核所附 SQLite／狀態模型是反例證據，並非已在完整 Go 框架或所有支援環境重現的產品缺陷。應由維護者先以正式 regression test 複核。

### 1.1 建議維護者決策

- [ ] 採用不變量登錄與狀態模型作為跨模組規格的一部分。
- [ ] 同意以風險與證據決定 merge/release gate，而非只以 coverage 決定。
- [ ] 指定安全、交易、遷移、外部副作用等契約的維護責任人。
- [ ] 在新版本發布前完成前次 N-01～N-09 的正式複核及必要修補。
- [ ] 對不符合安全／資料一致性的 P0/P1 問題設定禁止發布規則。

## 2. 問題背景與改善範圍

下列對照取自既有外部稽核，描述的是已觀察到的修補方向與後續風險；不表示每個情境均已於完整框架重現。

| 原先修補方向 | 後續稽核風險 | 缺少的驗證維度 |
|---|---|---|
| OIDC 角色加入 Origin | N-01：舊 IdP 指派遷移為 manual，撤權不完整 | 歷史資料、授權來源對帳 |
| OIDC 信任世代隔離 | N-02/N-03/N-09：刪除後角色殘留、世代競爭、多連結來源衝突 | 生命週期、併發線性化、來源所有權 |
| Blob 配額與 Uploading 租約 | N-06：晚到 Put 與補償失敗 | 外部儲存、程序崩潰、持久化補償 |
| Blob 原子 GC 狀態轉換 | N-04：物理刪除不能隨 DB 回滾 | UOW 與外部副作用 |
| Blob 覆寫保護 | N-05：新物件提交失敗時舊物件不可用 | 跨步驟原子性、失敗不變量 |
| PostgreSQL role posture 驗證 | N-07：具有全域 policy 的 worker membership 風險 | 真實資料庫角色與權限矩陣 |
| Role origin diff 同步 | N-08：空集合不存在可鎖資料列 | 真實隔離層級、集合替換線性化 |

判斷：缺陷集中在「跨邊界操作」，而不是僅在個別函式。這不代表所有新發現均由修補引入，也不足以用缺陷數量證明整體品質惡化。應追蹤同一契約的回歸與逃逸率，而非單純計數。

### 2.1 非目標

- 不全面重寫 Runtime、UOW、資料庫 Adapter 或既有業務模組。
- 不以測試專用同步、任意 Sleep、放寬錯誤檢查或修改既有測試預期來掩蓋缺陷。
- 不將測試模型、模擬 Adapter 或 Race Detector 通過等同完整產品驗證。
- 不要求每個模組都具備跨資料庫強一致性；應依明確契約驗證，避免承諾架構無法提供的保證。
- 不以引入大量測試依賴或繁複流程取代最小、可維護的證據。

## 3. 正確性契約與不變量登錄

### 3.1 統一術語

| 術語 | 意義 |
|---|---|
| Safety | 任何允許的執行歷史中，不得出現禁止狀態。例：跨租戶讀取、重複有效編號。 |
| Liveness | 在明確的前提（依賴恢復、有限競爭、Worker 持續運作）成立時，系統最終能完成或進入可管理的終止狀態。 |
| Atomicity | 同一交易範圍的變更全部提交或全部回滾。外部 HTTP／Blob I/O 不會自動隨 SQL 回滾。 |
| Linearizability | 需要強一致的操作，其並行歷史可對應符合 real-time 順序的合法序列執行。 |
| Eventual consistency | 允許暫時落差，但須定義收斂條件、可觀測性、重試與失敗上限。 |
| Commit Unknown | 呼叫者無法確定交易是否已提交；不得直接視同未提交。 |
| Fencing | 以單調世代／唯一租約 token 與資源端條件更新，拒絕失效持有者的寫入。 |

### 3.2 每個不變量的必要欄位

應為跨模組核心契約配置穩定 ID，例如 `INV-BLOB-004`。每個項目至少紀錄：

- 所屬模組、維護者、契約版本、依賴模組與適用環境。
- 業務可觀察的前置條件、後置條件及禁止狀態。
- 一致性等級、線性化點（若適用）、交易所有權及錯誤語意。
- 外部副作用、可恢復條件、故障假設及已知限制。
- 正向測試、反例測試、併發測試、遷移測試的 ID 與證據。
- 對應歷史缺陷及當前狀態；若變更契約，需有 ADR 與向後相容性評估。

不要讓不變量只是文件中的宣告。高風險項目須有可執行的 oracle（獨立斷言或參考模型），並可由 CI 檢查其驗收證據。

### 3.3 建議的不變量登錄格式

以下 YAML 為提議資料模型，非現有官方檔案或 API：

```yaml
id: INV-BLOB-004
owner: platform/blob
contract_version: 1
kind: safety
severity: P1
requires:
  - persistence/uow
  - blob/metadata-store
  - blob/provider
preconditions:
  - old object is committed and readable
  - replacement operation begins with a distinct staged object
assertions:
  - failed definitive replacement preserves the old readable object
  - successful replacement publishes only the intended current reference
  - unknown commit is resolved before destructive compensation
faults:
  - stage expiry
  - metadata write failure
  - commit unknown
  - concurrent garbage collection
verification:
  - id: BLOB-REPLACE-FAIL-001
    kind: integration
    environments: [postgresql, mysql, sqlite]
  - id: BLOB-REPLACE-HISTORY-001
    kind: model-based
  - id: BLOB-REPLACE-CRASH-001
    kind: fault-injection
blocking: true
```

不變量不應依賴測試是否剛好走到某行；斷言應以外部可觀察的資料與狀態為準。尚未實作的項目標示 `PROPOSED`，不能標為 `PASS`。

## 4. 全框架核心不變量矩陣（建議初版）

以下為應優先建立的契約候選，並非聲稱當前實作已提供所有保證。若官方既有規格不同，須先決定適用範圍再寫入正式測試。

### 4.1 Kernel、DI、UOW、Persistence

| ID | 不變量／驗收要求 |
|---|---|
| INV-MOD-001 | 模組 DAG 無環，私有 Port 無法從非授權模組取得；失敗啟動不留下已啟動資源。 |
| INV-DI-001 | Singleton 不得持有 operation/tenant scope；平行 Resolve 不重複建構同一 singleton（依生命週期契約）。 |
| INV-DI-002 | 關閉後 scope 不可再解析、使用或逸出 executor；釋放最多一次且不洩漏。 |
| INV-UOW-001 | Required 加入相容外層交易；不相容 resource、owner、read-only、deadline 均明確拒絕。 |
| INV-UOW-002 | 已標記 rollback-only 的交易不能因呼叫端吞掉錯誤而提交。 |
| INV-UOW-003 | RequiresNew 行為與隔離契約一致；不承諾跨資料庫原子提交；池耗盡時可取消並回收。 |
| INV-UOW-004 | Commit Unknown 與明確 rollback 可區分；不得無條件重做已可能提交的副作用。 |
| INV-UOW-005 | After-commit hook 只在明確 commit 後派送；失敗需可觀測、重試或依契約處理。 |
| INV-DB-001 | 官方 Adapter 在各自支援的 isolation/locking 契約下保持相同業務結果，不要求 SQLite 具備 PostgreSQL RLS。 |
| INV-DB-002 | Migration checksum、順序、schema、版本相容；故障後不得誤認為升級成功。 |
| INV-TDB-001 | 租戶路由與實際連線一致；PoolCache eviction 不關閉仍被合法使用的資源。 |

### 4.2 Tenancy、Scope、Identity、Policy、OIDC、Key

| ID | 不變量／驗收要求 |
|---|---|
| INV-SCOPE-001 | 所有可觀察讀寫由可信 tenant/scope 決定，不接受 DTO 或 ambient 污染改寫權限。 |
| INV-RLS-001 | PostgreSQL app role 無法透過直接權限、角色繼承、SET ROLE 或 worker 全域 policy 取得其他租戶資料；worker 與 migration role 明確分離。 |
| INV-AUTH-001 | 撤銷、停用、過期、錯誤 audience/scope 按契約拒絕；區分已進行中的操作與撤銷後新操作。 |
| INV-AUTH-002 | Refresh token、TOTP、Challenge、一次性確認碼在有效期限內僅成功消耗一次；並行驗證不能重放。 |
| INV-KEY-001 | 金鑰輪替／撤銷與驗證有明確線性化點；拒絕不再有效的 fingerprint、revision、key ID。 |
| INV-APIKEY-001 | 有效權限不得超過 key ceiling 及模式所要求的現行 creator authority；worker final check 的鎖定範圍明確。 |
| INV-POL-001 | 明確 deny、祖先規則與 scope-kind 優先序符合契約；來源同步不提升未授予權限。 |
| INV-POL-002 | 有效角色等於仍有效的授權來源聯集；移除單一來源只移除該來源，且保留真正獨立來源。 |
| INV-POL-003 | Replace-set 同步不可產生兩個互斥更新的非預期聯集；空集合仍須遵循序列化契約。 |
| INV-OIDC-001 | 信任 identity 由 tenant、provider、generation、issuer、subject 等正確維度識別；不同信任域不得誤綁帳號。 |
| INV-OIDC-002 | Generation 單調且不可重用；舊 admin request、callback、link ticket 不可覆蓋新信任狀態。 |
| INV-OIDC-003 | 登入、建立、綁定完成時符合最新有效 provider policy 或正式定義的快照契約。 |
| INV-OIDC-004 | 停用、刪除、解除連結、群組撤銷後，來源角色與 session 行為符合明定的撤權時效；不得殘留不明授權。 |
| INV-OIDC-005 | 舊版升級保留可辨識授權來源；不可辨識來源需顯式對帳，不得自動誤刪真正 manual 授權或默默允許過度授權。 |

### 4.3 Blob、Settings、Features、SerialNumber

| ID | 不變量／驗收要求 |
|---|---|
| INV-BLOB-001 | 在支援的 provider 與無外部任意竄改前提下，已確認提交的 metadata 指向成功儲存的物件；外部資料遺失需可偵測與復原。 |
| INV-BLOB-002 | Uploading/Staged/Deleting 不得透過一般 Open 暴露為 Committed。 |
| INV-BLOB-003 | 外部寫入需有可恢復的追蹤紀錄；即使程序崩潰、晚到 Put 或 Delete 失敗，仍可對帳與回收。 |
| INV-BLOB-004 | 明確失敗的覆寫不得使原先可用物件失效；Commit Unknown 先對帳後補償。 |
| INV-BLOB-005 | Quota ledger 等於定義的計費狀態總和，並行預扣不得超額；降額不誤刪既有資料。物理容量另訂契約。 |
| INV-BLOB-006 | 失效上傳租約不可再發布新 metadata；過期外部 I/O 必須可回收，不能把取消 context 當成遠端操作未執行。 |
| INV-BLOB-007 | DB rollback 不會恢復指向已被不可逆刪除的實體物件；GC 必須有正確交易邊界。 |
| INV-SET-001 | 多鍵寫入原子提交，reader 只接受同一穩定 revision 的設定快照。 |
| INV-SET-002 | 已結束的 transaction view 不可繼續使用；通知在 commit 後，失敗可辨識與補償。 |
| INV-FEAT-001 | Default/Edition/Tenant 規則優先序一致；功能配額不得因必要 Adapter 缺失而默默退化。 |
| INV-SN-001 | 在宣告的 tenant/dispenser/period/counter-key 命名空間中，格式映射單射；明確允許 Wrap 時，不可再宣稱永久唯一。 |
| INV-SN-002 | 批次取號、rollback、溢位與切期符合 UOW 契約，已提交值不重複；Commit Unknown 不得盲目重發。 |
| INV-SN-003 | 不同符號盤、Tier、Start、CodeSet 及自訂字串符合可解碼性與容量契約。跨 CounterKey 的全域唯一性須由明確規則及業務 UNIQUE 保證。 |
| INV-SN-004 | 舊 CounterKey 遷移保留高水位；未對帳的有效序列不得靜默開始新計數。 |

### 4.4 Events、Jobs、Webhook、Workflow、Distributed Infrastructure

| ID | 不變量／驗收要求 |
|---|---|
| INV-EVT-001 | 業務提交與 outbox 事件原子；rollback 不發布未提交業務事件。 |
| INV-EVT-002 | At-least-once 重送不使冪等 handler 重複產生承諾為唯一的業務效果；不得宣稱 broker exactly-once。 |
| INV-EVT-003 | 容量、counter、dedup、租約 token 與 terminal state 在並行 claim/purge/retry 下維持契約。 |
| INV-JOB-001 | 失效 lease token 不可完成新 owner 的工作；retry、取消及 deadline 有明確狀態轉換。 |
| INV-JOB-002 | Worker 停止／重啟／失去依賴後，工作可恢復且無未追蹤的永久卡死。 |
| INV-WEB-001 | FinalizeDelivery 依有效 lease 原子更新 delivery 與 circuit breaker；跨程序不接受舊 token。 |
| INV-WEB-002 | HTTP 已送達但本地未提交時可重送，接收方以穩定 delivery/event ID 去重；網路失敗不能假設遠端未執行。 |
| INV-WF-001 | Workflow/Saga transition、timer/event 喚醒及補償符合合法狀態機；事件重放與重啟不重複執行承諾唯一的步驟。 |
| INV-LOCK-001 | Lease owner/token 正確，renew/release 不使失效 owner 恢復所有權；fencing token 由受保護資源真正檢查。 |
| INV-CLOCK-001 | Fake Clock 的 Advance、Set、Timer、Ticker、Stop、Reset 按公開語意運作；測試同步不依賴任意 wall-clock sleep。 |
| INV-CACHE-001 | Cache invalidate/refresh 與 revision 不可用過時結果覆蓋新值；降級及 TTL 明確。 |
| INV-RT-001 | Realtime 連線、訂閱、訊息及撤銷依 tenant/scope/authority 契約處理；慢客戶與 drain 有界。 |
| INV-AUDIT-001 | 稽核完整性、canonical encoding、鏈式驗證、歸檔邊界與敏感欄位遮罩符合契約；hash chain 不被宣稱為無外部錨定的不可竄改證明。 |
| INV-HTTP-001 | Endpoint 成功狀態碼、權限、請求/回應與 OpenAPI 一致；不存在未明示的路由碰撞、驗證降級。 |
| INV-CLI-001 | 生成應用、managed runtime、manifest、API contract、migration 及文件屬同一版本；升級不覆寫應用程式自有資料與程式碼。 |

## 5. 狀態模型：以操作歷史驗證，不只逐函式測試

### 5.1 Blob 參考狀態機

建議先建立不依賴 production store 的小型模型；模型的狀態與產品現有狀態對應，另將「外部 I/O 在途」「清理待辦」作為測試模型中的獨立變數。下圖是規格候選，不是要求新增相同名稱的資料庫欄位。

```mermaid
stateDiagram-v2
    [*] --> Uploading: reserve quota + durable tracking
    Uploading --> Staged: verified put + fenced completion
    Uploading --> Deleting: expired / failed + durable cleanup intent
    Staged --> Committed: business transaction commit
    Staged --> Deleting: expired / abandoned
    Committed --> Deleting: committed deletion or replacement decision
    Deleting --> Deleted: verified cleanup + late-write risk resolved
    Deleting --> Deleting: retry / reconcile
    Deleted --> [*]
```

每個轉換定義：合法來源狀態、owner、token/revision、資料庫提交點、實體 I/O、失敗後保留資料、可重試條件。

**跨資源原子性：** 不在 DB transaction 內宣稱已原子完成物理刪除。可選擇 durable intent/outbox、獨立 GC worker、tombstone 或對帳機制；何者適合由 ADR 決定。對於 provider 可能晚到成功的操作，清理確認不能只依賴一次 Delete 或 context cancellation。

### 5.2 OIDC 參考模型

模型維度：Provider 存在性、enabled、trust generation、issuer/client ID、link identity、ticket revision、IdP 群組、各來源 role assignment、session 與撤權策略。

操作至少包括 Create/Update/Rotate/Delete Provider、BeginAuth、Callback、Create/Bind、Unbind、SyncOriginRoles、ManualAssign/Unassign、RevokeSession。

核心 oracle：

1. 一個外部主體只能映射到契約允許的帳號集合；不同 trust identity 不可無聲繼承舊帳號。
2. 任一成功歷史中的 trust generation 不倒退、不重用。
3. 有效角色等於合法來源集合的聯集（再套用 deny/限制規則）；撤銷一個來源不得保留其專屬授權或誤刪其他來源。
4. 遷移無法從舊 schema 確認來源時，模型狀態必須是 `unresolved`，不得將不確定性當成已完成對帳。
5. 若產品允許離線 session 或延遲撤權，應規範明確期限及授權重驗時點，而不是不切實際地聲稱所有遠端 session 立即失效。

### 5.3 參考模型與 production implementation 必須獨立

- 模型以簡單集合、狀態表或純函式表示正確行為；不得直接複用被測的 SQL predicate、hash、狀態轉換函式作為 oracle。
- 用同一 operation sequence 驅動模型與真實實作，最後比較結果及每一步可觀察狀態。
- 隨機種子、最小失敗序列、故障點及操作輸入須能重播。對有限小狀態空間枚舉全部合法轉換；大型空間採風險導向與 property-based 測試。
- 至少先針對 Blob、OIDC/Policy、UOW、SerialNumber、Events/Jobs 建模。不要在未驗證需求之前一次導入全倉形式化證明工具。

## 6. 交易邊界及故障注入標準

### 6.1 每個跨模組操作都應有 Transaction Boundary Record

| 欄位 | 應回答問題 |
|---|---|
| Operation / INV | 操作與受影響不變量是什麼？ |
| Resource ownership | 使用何種 DB resource，是否加入同一 UOW？ |
| Linearization point | 成功結果何時對其他操作可見？ |
| External effects | 是否寫入 S3/Local、Broker、HTTP、Redis 或發送通知？ |
| Commit outcome | 明確 commit、rollback、unknown 分別如何處理？ |
| Error handling | 內部失敗是否必須 poison 外層 UOW？ |
| Idempotency | 重試／重播依什麼穩定 ID 與版本去重？ |
| Recovery | 程序崩潰後由誰恢復、對帳或告警？ |

### 6.2 故障矩陣

每個高風險操作應依實際架構挑選以下故障點，不用對無關功能盲目套用所有情境。

| ID | 注入位置 | 必要驗收 |
|---|---|---|
| F-01 | 驗證後、寫入前 | 無未授權／未追蹤副作用 |
| F-02 | 第一個 SQL 成功、第二個 SQL 失敗 | 明確 rollback，無部分成功 |
| F-03 | SQL 已提交、回應遺失 | 可辨識 unknown、可查詢結果、重試不重複 |
| F-04 | Callback error/panic 被呼叫端捕捉 | 依 UOW 契約拒絕部分提交 |
| F-05 | 外部 Put/Send 已成功、DB 未提交 | 可重試／持久化對帳，無假成功 |
| F-06 | 外部 Delete/補償失敗 | 清理待辦不遺失；可重啟恢復 |
| F-07 | Lease 過期、舊 worker 晚到 | 無失效 owner 寫入；在途 I/O 可回收 |
| F-08 | context cancel/deadline、連線池耗盡 | 有界結束、清理、正確錯誤分類 |
| F-09 | DB/broker/provider 斷線與恢復 | 符合重試及 liveness 前提，不無限忙等 |
| F-10 | 程序終止於每個 durable boundary | 重啟後由持久化資料判斷進度，不依賴記憶體旗標 |
| F-11 | 權限、tenant、revision 於操作中途變更 | 依定義的線性化點拒絕過期授權或正確完成已開始操作 |
| F-12 | 停寫、備份、還原、重新部署 | 歷史高水位、授權與外部物件對帳一致 |

實作優先使用既有 `kernel/clock.Fake`、channel/barrier、可控 Store wrapper、SQL fault injection、阻塞 provider 與獨立測試程序。若引入 fault hook，必須限制於測試建構或受控注入介面；不得在生產 API 暴露任意故障開關。真實程序終止測試應使用隔離環境及合成資料。

## 7. 併發驗證：Race-free 不等於正確

`go test -race` 對記憶體資料競爭有價值，但無法自行證明 SQL read-modify-write、跨程序租約、邏輯遺失更新、配額競爭或撤權線性化。

### 7.1 三層併發測試

| 層級 | 方法 | 建議場景 |
|---|---|---|
| C1 確定性最小排程 | 2–4 actors；barrier 控制關鍵讀寫 | 同讀舊 revision、空 origin、lease takeover、同 token 消耗 |
| C2 真實多連線／多程序 | 真實三庫、至少兩個獨立程序或服務實例 | DB isolation、CAS、RLS、queue capacity、role sync |
| C3 負載與長時間驗證 | 多級併發、尖峰、依賴故障、重啟 | P99、連線耗盡、goroutine/heap、重試、對帳 |

C1 應在 PR 快速完成；C2 涉及 security/transaction/migration 的變更應在合併前完成；C3 於 nightly 及發版候選執行。具體併發量依資源與服務 SLO 決定，不應把 10,000 筆排隊請求稱為 10,000 條同時 DB 連線。

### 7.2 併發歷史紀錄

記錄 operation ID、actor/process、invocation/response logical order、結果、revision、token、提交結果與必要狀態。避免紀錄 secrets、原始 token、真實租戶資訊。

對聲稱線性化的操作，以小型歷史 checker 或獨立 reference model 檢查：存在符合 real-time 順序且結果相符的合法序列。對 at-least-once、eventual consistency 操作，改驗證相應的不變量與最終收斂；不要強加全域線性化。長歷史可按互不干涉的 key/tenant 分區，並明確記錄假設。

優先實作：

- OIDC Provider concurrent rotate/stale upsert：世代唯一且單調。
- Policy empty-origin replace-set：最後集合為合法序列結果。
- SerialNumber next/batch：唯一性、連續性（僅在宣告範圍）、rollback。
- Blob hard quota 與覆寫／GC：沒有超額及資料遺失。
- Refresh、TOTP、PubKeyAuth challenge、APIKey revoke：單次消耗及授權時間邊界。
- Jobs/Outbox/Webhook：token fencing、容量、重試與 terminal transition。

測試建議將「高併發」與「正確性」分成兩項證據：即使吞吐量很高，任何 safety violation 仍是失敗。負載測試至少報告請求量、並行度、成功/拒絕/失敗率、P50/P95/P99、資源占用與不變量檢查結果。

## 8. 版本升級與資料相容性（必須獨立驗收）

Clean install 不代表 upgrade 正確。Migration 增加欄位、primary key、index、RLS policy、hash 或 namespace 的變更，必須檢查既有資料的語意是否保留。

### 8.1 建議驗收路徑

| 路徑 | 要求 |
|---|---|
| Clean install → candidate | 全新資料庫與生成應用驗證 |
| 上一個受支援正式版 → candidate | 使用真正舊版程式與 fixture 建立資料，再前向升級 |
| 最早仍宣告支援的升級來源 → candidate | 按官方相容性矩陣確認中間版本／補丁遷移，包含發號機舊鍵 |
| Upgrade 中途故障 → resume | 依 migration runner 與資料庫 DDL 交易能力安全重試；不得假設 MySQL DDL 可完整回滾 |
| Backup → upgrade → restore/reconcile | DB 與 Blob 等外部資源版本相符、密鑰可用；依正式還原策略驗證 |
| Rolling upgrade | 僅在官方宣告支援時測試新舊 binary 共存；不支援則文件明列停寫／停機要求 |

### 8.2 特別必要的歷史資料 Fixture

| Fixture | 必須包含 |
|---|---|
| OIDC/Policy | 純 manual、純 IdP、雙來源或不可辨識來源、兩 Provider、歷史 generation、多 subject、群組撤銷 |
| SerialNumber | v0.5.0 legacy counter、有／無 InKey、非零高水位、不同租戶與期間、未知鍵、部分遷移、歷史文件 UNIQUE |
| Blob | committed/staged/deleting、有效舊配額、實體物件及孤兒、覆寫留版、quota 降額 |
| Identity/KeyRing | 舊 hash/key/token 格式、撤銷及輪替、已到期 session、加密舊資料可解密 |
| Events/Jobs/Workflow | pending、leased、retry、dead、成功事件與在途流程；重啟不破壞去重與版本契約 |
| Settings/Features | 既有層級覆寫、加密設定、revision 與 cache invalidation |

### 8.3 遷移完成證明

- 固定來源版本、目標 commit、fixture checksum、migration version/checksum。
- 升級前後比對 semantic snapshot：有效權限、計數器高水位、業務資料主鍵、owner、配額及外部物件引用。
- 無法自動判定的資料，提供 dry-run、明細對帳、操作者確認及可稽核處置；P0/P1 未解決時不得聲稱升級完成。
- 已發布 migration 維持不可變，修補透過追加遷移；尚未發布 migration 按官方凍結政策處理。
- 跨版本測試應使用正式遷移器與真實 schema，而非以新 schema 人工建立「看似舊資料」。

## 9. 保留 T1–T7，擴充驗證能力（不是重複建立一套 CI）

官方既有七維度驗收可作為基礎。以下分類是對既有能力的建議擴充；實際掛載位置應以目標 commit 的 `tests/quality/standard.json` 及 workflow 配置為準。

| 既有／建議維度 | 建議改善 |
|---|---|
| T1 Unit / Coverage | 保留現行門檻；要求有意義的正反斷言，拒絕為提高 coverage 的無效測試。 |
| T2 Fuzz / Property | 增加 model sequence、可重播 seeds、邊界與組合輸入；必須保存失敗 corpus。 |
| T3 Adversarial Security | 加入跨模組 trust/role lifecycle、RLS 真實角色矩陣、revocation race。 |
| T4 Race / Concurrency / Fault | 增加確定性 barrier、歷史檢查、多程序、commit unknown、外部資源 crash。 |
| T5 Real Integration | 三庫及對應服務執行相同 contract suite；以各資料庫契約合理判斷。 |
| T6 Contract / E2E / ArchGuard | 增加不變量追蹤、歷史資料升級、文件程式片段編譯、生成專案/SDK 實際契約對照。 |
| T7 Benchmark | 保留 smoke；增加固定環境多樣本 baseline、統計比較及長時間資源回收驗證。 |

新增三個橫向、可獨立出具證據的標籤（是否編為 T8–T10 由官方決定）：

- `INV`：不變量及 reference model 是否完整覆蓋受影響契約。
- `UPGRADE`：真實歷史資料升級與還原是否通過。
- `MUTATION`：關鍵斷言能否辨識被故意破壞的契約。

### 9.1 Mutation Testing 不以高分為唯一目的

先為高風險契約手工設計少量、可審查的 mutants，逐步再評估自動工具。只在隔離測試分支／暫存工作樹執行，不將 mutant 合併至 production。

| 故意破壞的契約 | 必須被哪種測試識別 |
|---|---|
| 移除 tenant/scope predicate | 真實角色與跨租戶負向測試 |
| 移除 lease token 或 expiry 條件 | 確定性 takeover / stale worker 測試 |
| 移除 rollback-only | 內部 error 被捕捉後的 commit 測試 |
| 角色遷移全部預設 manual | 有歷史 IdP 授權的升級／撤權測試 |
| 移除 generation CAS/穩定集合鎖 | 並行 history 檢查 |
| 先刪舊 Blob 再提交新 Blob | 故障注入與 overwrite invariant |
| 移除 serial counter 溢位限制 | MaxInt64 邊界與三庫 contract |

建議初期門檻：已登錄的**非等價關鍵安全 mutant 全部被測試識別**。一般 mutation score 先建立 baseline，不在缺少測量前任意設定全倉百分比；等價／不可達 mutant 與工具失敗分開列出。

## 10. CI 合併及發布閘門設計

### 10.1 依變更風險選擇驗證，而不是每次全倉無限制執行

| Gate | 觸發時機 | 最低必要證據 |
|---|---|---|
| G0 Spec / Impact | 開 PR | 受影響 INV、交易/安全/遷移影響、相容性、測試計畫 |
| G1 Fast | 每次推送 | 格式、編譯、既有靜態檢查、changed packages 單元/contract、原始反例與相鄰不變量 |
| G2 Risk | 合併前，涉及高風險變更 | 真實相關 Adapter、barrier/race、model/fault、跨模組 E2E；migration 變更須有 upgrade fixture |
| G3 Full | Merge queue 或候選 SHA | 現行 cumulative gates、Linux/Windows、完整服務矩陣、API/docs/template 同步 |
| G4 Extended | Nightly、發版候選 | 長 fuzz、mutation、較大併發、故障恢復、升級/還原演練、效能 baseline |
| G5 Release | Tag 之前 | 同一候選 commit 所需 G1–G4 證據、未解決問題審核、發版及資料遷移操作手冊 |

夜間測試不能代替必要的合併前高風險驗收；發版時不能沿用其他 SHA 的綠色 CI。純文件變更可依明確政策縮小範圍；若涉及可執行範例、遷移或契約文件，則仍需驗證相應產物。

### 10.2 變更影響矩陣

| 修改模組／契約 | 至少追加驗收 |
|---|---|
| kernel/clock | Jobs、Lock、RateLimit、Sequence、Identity、Webhook 時間邊界 |
| UOW／Database／TenantDB | 所有參與相同 resource 的 Store、資料隔離、unknown commit、池耗盡 |
| Identity／OIDC／PubKeyAuth／APIKey | Policy、Scope、Realtime、Worker、既有憑證及撤銷 |
| RoleAssignment schema／Policy | OIDC origin、手動角色、組織權限、RLS、upgrade |
| Blob／Quota／Provider | ObjectVersioning、Features、UOW、GC、quota reconciliation |
| Settings／Clock／Sequence | SerialNumber、Feature/Edition、跨節點 revision、legacy keys、時區 |
| Events／Jobs／Lock | Workflow/Saga、Webhook、Outbox/Inbox、NATS、lease recovery |
| HTTP／ArchGuard／CLI／契約 | OpenAPI、生成應用、權限宣告、文件範例、managed runtime bundle |

依賴圖應由實際 Module DAG、port imports、migration 與契約關聯維護。無法確定影響範圍時，採用更完整的驗證，不以手工白名單降低安全。

### 10.3 Fail-closed 發布規則

- `PASS`：已在目標 SHA 與指定環境執行，且全部必要斷言通過。
- `FAIL`：不變量違反、測試失敗或必要產物不一致。
- `NOT_RUN`：尚未執行；不能等同 PASS。
- `BLOCKED`：缺少依賴、工具鏈、環境、前置對帳或明確決策。
- `NOT_APPLICABLE`：有書面理由、範圍及 reviewer 核可；不能用於逃避必要測試。
- `FLAKY`：同一候選有不一致結果；需保存初始失敗及重跑證據，不得直接以重跑成功消除紀錄。

必要閘門出現 FAIL/BLOCKED/NOT_RUN/FLAKY 時阻擋合併或發布，依閘門適用階段判斷。CI 系統故障與產品測試失敗分開分類，但均不能冒稱已驗收。未執行的非必要環境須標明不在驗收範圍。對已確認 P0/P1 安全、資料遺失或核心契約違反，不得用豁免或降低測試門檻出貨。

## 11. 缺陷修補標準流程（每個 PR）

```mermaid
flowchart TD
    A[缺陷或風險] --> B[固定 SHA 與正式反例]
    B --> C[確認根因與受影響不變量]
    C --> D[定義合法狀態、交易及升級契約]
    D --> E[先加入可失敗的 regression test]
    E --> F[最小一致性修補]
    F --> G[執行原始反例與相鄰不變量]
    G --> H{適用驗收閘門皆通過?}
    H -->|否| C
    H -->|是| I[獨立 Reviewer 核可]
    I --> J[合併候選 SHA 完整驗收]
    J --> K[發布與營運觀測]
```

### 11.1 必要程序

1. 確認缺陷是否為產品契約違反、條件式風險、設計限制或文件問題。外部模型反例需轉為正式 Go 測試才能宣稱產品重現。
2. 固定修正前 commit；記錄 expected、actual、環境、最小排程。若為新測試且無法在舊版直接編譯，說明等價的重現方法。
3. 先列出受影響 invariant、依賴、錯誤契約、歷史資料與外部副作用。重大跨模組改動先由 reviewer 審查設計。
4. Red → Green：原始測試在舊實作可失敗，修正後通過，另加邊界／相鄰契約。不得只補單一固定輸入的特例。
5. 優先修補根因，避免無關重構、無必要的 public API 擴大或悄悄更改契約。若必須 breaking change，明確文件、版本策略與 upgrade plan。
6. 使用與作者不同的 reviewer（或獨立 review 工作階段）查閱差異、反例及遷移；安全或資料破壞性變更由具相關權限的人類維護者核可。
7. 合併前以實際候選 SHA 執行適用 G1–G4；紀錄狀態與報告。發布後監控回歸，保留修補歷史。

### 11.2 PR Check List（建議直接納入模板）

```markdown
## Contract impact
- Affected invariant IDs:
- Existing defect IDs / fixed baseline commit:
- Operation / state transition / linearization point:
- UOW resource / rollback-only / commit unknown:
- External side effects / idempotency / recovery:
- Tenant/scope/authority impact:
- Migration / historical data / API compatibility:

## Verification
- [ ] Reproduced in upstream test or explicitly classified as unconfirmed
- [ ] Original regression test fails before fix (or documented equivalent)
- [ ] Regression passes after fix
- [ ] Neighboring invariants checked
- [ ] Applicable store contract tests and real-service tests passed
- [ ] Relevant deterministic concurrency/fault cases passed
- [ ] Historical upgrade validated if applicable
- [ ] API/docs/scaffold/runtime bundle synchronized if applicable
- [ ] No weakened assertions, skipped required tests, or hidden failures
- [ ] Independent review completed

## Evidence
- Commit / environment / test commands / artifacts:
- PASS / FAIL / NOT_RUN / BLOCKED / NOT_APPLICABLE / FLAKY:
- Remaining risks and explicit limitations:
```

## 12. 建議 Repo 配置（先重用現有結構）

以下為可選擇的規格與測試組織方式，不應未經盤點就搬移現有測試；優先在官方現有 `tests/quality`、使用案例、portability 與各模組測試中新增必要索引。

```text
specs/
  invariants/                 # 穩定 INV-ID 與契約版本
  state-models/               # Blob/OIDC/UOW 等模型規格
  transaction-boundaries/     # 跨模組操作契約
  compatibility/              # 支援版本與一致性矩陣

tests/
  quality/                    # 延伸既有品質規範與索引
    invariant-index.json
    impact-map.json
  model/                      # 獨立 reference model
  fault/                      # 共享故障注入工具與測試
  histories/                  # 併發歷史 checker 與排程
  upgrade/                    # 以歷史版本建立的 fixtures
    fixtures/
  regression/                 # 跨模組反例 ID 對照（也可保留模組內）
  mutation/                   # 隔離環境中的指定 mutants
  soak/                       # 長時間與故障恢復

docs/evidence/                # 既有版本證據，新增不變量及環境索引
```

建議以輕量 JSON/YAML index 對應 `INV-ID → test IDs → environment → evidence`，避免把所有測試強制集中於單一目錄。應由程式驗證索引中的測試存在、適用環境有證據、必要案例未被 skip；但索引檢查不能替代實際測試的正確性。

## 13. 首批落地驗收清單（Release Blocking Candidates）

以下項目以第三輪外部稽核為優先，不代表已確認完整框架失敗。應首先重現、決定契約與嚴重程度，再修補。凡確定為發布阻擋項目，必須有正式同 SHA PASS。

| ID | 對應 | 驗收標準 | 環境 |
|---|---|---|---|
| A-01 | N-01 | 真實 v0.7.1 fixture 升級後純 IdP 角色可撤，manual 保留，不明來源對帳 | PG/MySQL/SQLite |
| A-02 | N-02 | Provider 刪除／停用、多世代來源及 session 行為符合撤權契約 | 三庫 + Identity/Policy |
| A-03 | N-03 | 同時 rotation、stale upsert、callback；無 generation 重用／回退 | 真實三庫，多程序 |
| A-04 | N-09 | 多 subject、不同 provider、不同 generation 的來源同步及 unbind 獨立 | 三庫 |
| A-05 | N-08 | 空集合兩個不同 desired set 同步，符合 replace-set 序列歷史 | PG/MySQL/SQLite |
| A-06 | N-07 | app role 不能藉 worker role/policy 跨租戶；合法 worker 可運作 | PG 真實角色 |
| A-07 | N-04 | GC in UOW 被拒絕或外部副作用正確延後；rollback 不遺失實體檔 | 三庫 + Local/S3-compatible |
| A-08 | N-05 | replacement expired、第二步失敗、unknown commit、競爭，舊檔與 ledger 正確 | 三庫 + providers |
| A-09 | N-06 | late Put、renew loss、GC、Delete failure、crash/restart 後可恢復追蹤 | Local/S3-compatible |
| A-10 | D-01～D-03 | quota concurrent reserve、upload lifecycle、缺少必要配置 fail closed | 三庫、多連線 |
| A-11 | D-04/D-11 | callback error/panic、吞錯、逸出 tx view | Memory/三庫 + race |
| A-12 | D-05 | legacy key dry-run、未知鍵、停寫切換、高水位、PG role | 三庫，舊 fixture |
| A-13 | D-06/D-07 | expired lease、finalize atomicity、重送及熔斷狀態 | 三庫、多 worker |
| A-14 | D-08～D-10 | provider trust、群組、fingerprint 在驗證完成前變更 | 三庫、可控 IdP |
| A-15 | D-12/D-13 | ArchGuard 已知 false positive/negative；OpenAPI collision 與實際契約 | Go、規格驗證器 |
| A-16 | D-14～D-16 | origin、AtomicProvider、APIKey worker final authority | 三庫、多程序 |
| A-17 | UOW | commit unknown、rollback-only、RequiresNew、resource mismatch、pool exhaustion | 三庫 + fault injection |
| A-18 | Migration | 4920003–4920005 與後續補丁升級、備份還原、schema parity | 真實三庫 |
| A-19 | Release | 所有現行 T1–T7、契約、文件、template、Linux/Windows 以候選 SHA 驗收 | 官方 CI |
| A-20 | Mutation | 指定高風險 mutants 皆被正式測試識別 | 隔離測試環境 |

不要求在一個 PR 同時重構所有模組。按依賴順序修補，每次保留可通過的最小變更及正式證據；不得因工作量大而把必須完成的驗收標示為 PASS。

## 14. 量化品質指標與證據格式

### 14.1 建議指標

| 指標 | 定義與建議目標 |
|---|---|
| Critical invariant verification | 必要高風險 INV 的所有適用驗收通過率；release 要求 100%，不等同無缺陷 |
| Critical findings | 已確認且未解決 P0/P1 核心違反：release 要求 0；未驗證重大風險另列 |
| Regression escape | 已宣告修補的契約，在後續 release/審計再次違反的數量與比例；分辨真正回歸與新發現 |
| Upgrade readiness | 官方宣告支援的升級路徑完成率；release 要求全部必要路徑通過 |
| Fault scenario coverage | 登錄的必要故障點是否有可重播測試與恢復斷言 |
| Critical mutation kill | 已登錄、有效且非等價關鍵 mutant 被辨識的比例；建議 100% |
| Flaky rate | 同一 commit/環境重跑不一致比例；先建立 baseline，必要 release gate 不可存在未解釋 flaky |
| Performance | 固定環境比較吞吐量、P95/P99、allocs/op、heap/goroutines、pool 與 recovery；門檻由量測及 SLO 決定 |
| Evidence traceability | 所有必要 gate 均有 SHA、環境、測試命令、結果及 artifact |

現有 coverage 門檻維持，但不可用提高 coverage 抵銷缺少安全、升級或故障驗收。不得將測試數量、重跑次數、模型反例或「計畫執行」混入通過率分母。Performance regression 應用固定 benchmark baseline、足夠樣本及統計判斷，不用單輪時間做發布決策。

### 14.2 單項驗收證據格式（提議）

```json
{
  "commit": "<exact-candidate-sha>",
  "invariant_id": "INV-BLOB-004",
  "test_id": "BLOB-REPLACE-FAIL-001",
  "kind": "integration",
  "environment": {
    "go": "<go version>",
    "os_arch": "<os/arch>",
    "database": "<engine/version/isolation>",
    "provider": "<provider/version>",
    "processes": 2
  },
  "command": "<actual executed command>",
  "seed": "<if applicable>",
  "status": "NOT_RUN",
  "assertions": [],
  "artifacts": [],
  "limitations": ["Example record; not an executed result"]
}
```

真實資料庫、模擬資料庫、摘錄函式、正式 package 測試與端到端測試應使用不同 `kind`。只有最後一種適用驗收實際通過，才能關閉對應 release gate。不要宣稱 RustFS/S3 相容服務測試等同 AWS 真實服務驗證。

## 15. 分階段導入（不承諾固定工期）

| 階段 | 優先級 | 工作與產物 | 退出條件 |
|---|---|---|---|
| S0 穩定化 | 立即 | 功能凍結；固定候選基準；建立 issue/INV 對照；確認 N-01～N-09 真實狀態 | 每項重大風險有 owner、重現計畫、分級與明確發布決策 |
| S1 核心契約 | 高 | UOW、OIDC/Policy、Blob、SerialNumber 的狀態模型與交易/遷移契約；先補正式反例 | 受影響 P1 不變量可執行；原始反例與相鄰測試通過 |
| S2 三庫與故障 | 高 | 多程序、barrier、crash、upgrade fixture、真實 RLS 角色、Commit Unknown | A-01～A-19 適用阻擋項通過，所有不明歷史資料有處置 |
| S3 CI 制度化 | 高 | G0–G5、impact index、evidence、branch protection/merge queue、關鍵 mutants | CI 實際阻擋指定違反，A-20 通過，無靜默 skip |
| S4 持續改善 | 中 | 擴至其餘模組；soak、benchmark baseline、事件回顧、長期升級矩陣 | 按契約及 SLO 持續維護，而非以模組數量判斷完成 |

小型維護團隊可先以既有 Go 測試、SQLite/PG/MySQL fixtures、Fake Clock、barrier、CI jobs 實作，不必先引入新平台。將 expensive checks 集中到受影響 PR、夜間與 release candidate；但 P0/P1 的必需驗收不得延後到發布之後。每階段可獨立交付，避免品質治理本身變成高風險大型重構。

## 16. 可直接交給 Coding Agent 的工程任務摘要

> 在當前官方指定的固定 SHA 上執行本 RFC 的 S0/S1，不要先全面重構。閱讀 AGENTS.md、現行 ADR、quality standard、migration 與 API contract。保護未提交修改。先盤點既有測試與契約，逐項確認前次 N-01～N-09；將外部反例轉成正式 Go regression tests，證明修正前失敗。建立最小 invariant registry、獨立 reference model 與必要的 barrier/fault/upgrade fixtures。每次修補列明影響的 INV-ID 及鄰接模組，禁止弱化測試、靜默 skip、未經同意的 breaking change、修改已發布 migrations 或擅自更新 release tag。遇到無法執行的環境明列 NOT_RUN/BLOCKED，不得虛構 PASS。只有在適用 regression、真實 Adapter、race、fault、upgrade 與現行 cumulative gates 均通過後，才提交候選變更及證據，交由獨立 reviewer 核可。每批次保持小型、可回滾、可重播；重大安全與資料生命週期契約先確認規格再改程式。

## 17. Definition of Done

### 17.1 缺陷修補完成

- [ ] 根因、固定 SHA、正式重現或明確未重現分類已紀錄。
- [ ] 對應 INV-ID 與交易／安全／資料遷移契約已確認。
- [ ] 修正前測試可辨識原缺陷；修正後同一反例及相鄰不變量通過。
- [ ] 適用的真實資料庫、多程序、故障與歷史升級測試通過。
- [ ] 未降低斷言、未破壞其他來源授權、未留下不可恢復副作用。
- [ ] API、文件、migration、生成 runtime 與驗收證據同步（如適用）。
- [ ] Reviewer 檢查設計與實作；殘餘風險、限制及未執行項目已明列。

### 17.2 版本可發布

- [ ] 同一候選 SHA 所有必要 G1–G4 閘門通過。
- [ ] 無已確認且未解決 P0/P1 安全或資料一致性缺陷；重大未驗證風險已複核與決策，必要證據不得缺失。
- [ ] 所有官方宣告的必要歷史升級路徑及資料對帳完成。
- [ ] 所有必要真實服務環境通過，限制清楚可見。
- [ ] 無未解釋的必要測試 flaky、skip、NOT_RUN 或 BLOCKED。
- [ ] Release manifest、tag 不可變性、版本說明、備份還原與遷移操作手冊核對。
- [ ] 發布後具備監測、告警、對帳與事件處置方式，並明確指定 owner。

## 18. 結論

**停止將「修補原始反例」當作修復完成的唯一條件。** panGOlin 應將既有企業級架構契約轉化為可執行的不變量、狀態模型與跨模組驗收證據。當修改涉及權限、租戶、交易、持久化、外部 I/O 或歷史資料時，所有相關契約必須經過再驗證。

品質體系的成效，不是永遠找不到新 Bug，而是重大契約違反能在合併前被識別、修補後不再逃逸、舊版升級不損害使用者資料，以及任何尚未驗證的風險都不會被誤稱為安全。

---

## 附錄：依據、限制與採納注意事項

- 本提案依據對話中既有的外部稽核、第三輪 Markdown 報告 `panGOlin-develop-98488a4-code-review.zh-TW.md` 及其 N-01～N-09、D-01～D-16 對照。相關原始碼基準為 [98488a4](https://github.com/pangolin-framework/pangolin/tree/98488a4b0bebdbdc05acfb44554940c2025e67d6)。
- 官方品質規範參考：[v0.5.1 七維度品質標準](https://github.com/pangolin-framework/pangolin/blob/v0.5.1/tests/quality/standard.json)、[v0.7.1 驗收證據](https://github.com/pangolin-framework/pangolin/blob/v0.7.1/docs/evidence/v0.7.1.md)。本文件不是重新查核最新分支的官方品質標準。
- 主要案例程式碼：[`Blob lifecycle`](https://github.com/pangolin-framework/pangolin/blob/98488a4b0bebdbdc05acfb44554940c2025e67d6/platform/blob/blob.go#L345-L710)、[`OIDC trust lifecycle`](https://github.com/pangolin-framework/pangolin/blob/98488a4b0bebdbdc05acfb44554940c2025e67d6/modules/identity/oidc/oidc.go#L651-L827)、[`Role origin migration`](https://github.com/pangolin-framework/pangolin/blob/98488a4b0bebdbdc05acfb44554940c2025e67d6/security/policy/database/migrations_sqlite/4920005_policy_role_assignment_origin.sql)、[`SyncOriginRoles`](https://github.com/pangolin-framework/pangolin/blob/98488a4b0bebdbdc05acfb44554940c2025e67d6/security/policy/database/store.go#L796-L885)。
- 原外部稽核有六組縮減 SQLite／檔案／故障排程反例，另外三項條件式風險尚待整合驗證。這份提案未重新執行完整 panGOlin 測試，也未確認最新分支在該基準之後的修補狀態。所有建議驗收均為待實作／待採納，不能當成已取得的測試結果。
- 文件中的 priority、gate、directory、invariant ID、schema 範例及階段規劃為建議決策，並非官方契約。實際一致性承諾、支援環境、撤權時效、SLO、升級策略與人員責任由維護者確認。
- 涉及具體認證／授權風險的重現證據，建議先提供維護者私下安全通報；本提案不要求公開未修補的敏感重現細節。
