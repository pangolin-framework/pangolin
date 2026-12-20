# Queue、容量與停機操作手冊

部署必填 worker batch／concurrency、payload 上限、lease、execution／cleanup timeout、重試上限、backoff／jitter、retention 與總容量。Job Lease 大於 execution 加 cleanup；Handler 必須遵守取消並以 Job ID 冪等。事件使用 `NewBoundedStore` 並部署 `CapacityMigrations`，Jobs 部署自身 Migrations；遷移 role 與 app／worker role 分離。容量由 deployment provisioning 設定，不從 Tenant RLS 可見資料推算，也不形成公平性承諾；每筆保留期間內的列都計入全域硬上限，包含成功、取消與 dead 終態。

## Queue permit migration 與擴容

使用單一 deployment runner 依 migration 版本順序執行。若系統已有舊版 Outbox／Inbox 或 Jobs writer，先停止 API 寫入與 Worker 認領，等待在途交易結束，再部署 event permit schema migration `4100002` 與 jobs permit schema migration `4100003`。這兩個 schema migration 建立 permit 基礎設施；既有佇列列由後續 provisioning 交易採用 permit。API／Worker 必須持續暫停直到 provisioning 完成，因 schema migration 後舊 admission 呼叫會被明確拒絕。

Schema migration 完成後，以專用 migration DSN 呼叫 `events/postgres.ProvisionQueues(ctx, db, outboxCapacity, inboxCapacity, "resize")`，再呼叫 `platform/jobs/postgres.ProvisionQueue(ctx, db, jobsCapacity, "resize")`，為既有列採用 permit 並設定部署容量。事件 Outbox／Inbox 的 provisioning 是一個原子交易；Jobs provisioning 是另一個交易。兩者任一失敗時保持 API／Worker 暫停，修復後重跑對應的 `resize` provisioning；不能假設三個佇列會跨交易原子提交。記錄實際容量並確認全部 migration／provisioning 成功後，才啟動已配置對應容量的新 API 與 Worker。每次改變容量都需走同一 deployment 路徑；目標容量小於目前保留列數時會拒絕，不可直接修改 permit 表或容量設定表。

Admission 使用與佇列資料同交易的 permit。不同 Tenant 可在另一筆交易尚未完成時各自取得可用 permit；這只移除全域 admission 序列化點，不承諾每個 Tenant 的公平份額或特定 p95／p99。硬上限已滿時，新操作回容量超限（HTTP 429）並由呼叫端退避；未配置、容量不一致或使用舊 admission 契約則 fail closed（503 族）。不要為了恢復接單刪除 retention 窗口內資料或手動把 permit 標成空閒。

| 訊號 | 立即處置 | 恢復與對帳 |
|---|---|---|
| DB pool 飽和 | 停止擴大認領、降低並行，檢查長 UOW／未關 Rows；不要增加無界 goroutine | 以 acquire 等待、active／max、p95／p99 判斷；確認交易及連線釋放後逐步恢復 |
| Broker 離線／Outbox lag | API 在容量內仍可提交到 Outbox；固定 SendTimeout 與退避，停止超限接單，對外 429／Retry-After | 恢復 Broker 路由與持久化確認，先處理 pending；dead 由目前 owner 授權、必要 Audit 的 replay 重送，核對原 Event ID／owner／結果 |
| Inbox dead-letter | 隔離不相容 schema、無效 owner 或失效 grant；不回退成 tenant | 修復版本／授權後由同 owner replay，完整 envelope 不改；以 processed 與業務結果在獨立連線對帳 |
| Job dead／取消 | 保留安全錯誤碼、attempt、Job ID；檢查 deadline、schema、服務 grant 與代理使用者資格 | 在原 owner 重新授權及 Audit 後 replay；期限已過則先對帳再建立新操作，外部副作用沿用既有冪等憑據 |
| 容量達上限 | 回應容量超限並退避，不在記憶體累積待處理清單，也不刪除仍受保證的資料；檢查 permit 使用量及部署容量 | 依 retention 清除成功終態；dead 完成稽核封存與 reconciliation 後由明確維運程序清理。確認 permit 已釋放後再透過 deployment provisioning 提高受控容量 |
| Migration 卡住 | 停止新部署，檢查全域 deployment lock／DB 活躍 session，勿同時啟動第二套工具 | 確認持鎖工作、保留故障 logs；以相同來源向前重跑，不改寫已套用 migration、不強行 allow-missing |
| Tenant／Scope 誤配置 | 停止受影響接單，核對 membership、scope provider、resource catalog／RLS 與 role | 使用獨立管理路徑修復並 Audit；不得停用 RLS、擅自改 owner 或以舊 allow cache 繞過撤權 |

Readiness 先撤回，再停止 HTTP 接入與 Worker 認領；Drain 已接入工作，期限到傳遞取消並等待有界 cleanup。只有 Handler 已退出才用有效 token 交還 lease；之後反序 Stop，DB／Broker 最後關閉。若 Handler 不遵守期限，保留故障並以 crash／lease 到期復原，不宣稱正常停機成功。

監測定期讀取 Outbox／Inbox／Jobs Stats，記錄 count、oldest age、dead、retry 與 pool saturation；`Telemetry.Queue` 以部署閾值告警。Metrics 不放 tenant／org／principal label；詳查使用帶安全 ID 的 logs／trace／必要 Audit。Sampling 與 trace／log retention 在應用 SDK／collector 部署中明示，Telemetry 故障不改寫已確認 Commit。

演練在專用環境停止 Broker 至工作達重試／容量上限，再恢復、授權 replay、排空並核對無遺失及 owner 不變。保存 lag／pool／heap／retry／drain 曲線；以實際停機時間至最後對帳完成量測 RTO。備份須包含 DB、schema 與可靠 Broker 狀態，以還原後獨立對帳量測 RPO／RTO，未測得生產還原結果前不承諾零損失。

## Identity 使用者名稱大小寫切換

### 升級與預檢

1. 以備份做還原演練，保存來源版本、校驗值、帳號數、範圍、關聯資料及容量基線。在隔離副本量測耗時、記憶體與交易空間。停止所有 API、Worker、排程、舊工具、直連讀寫與自動重啟。等候在途工作完成。切換期間禁止混用不同版本或設定。
2. 用部署身分套用完整 `identity` migration，含 `4930002_identity_username_policy.sql`。既有及空資料庫均初始化為 false、generation 1。保留 `(unique_scope, username_norm)`。用同一來源及版本表執行 `CheckModulesCompatibility`。MySQL 若建表後中斷，先核對表結構及 ledger，再重跑未完成的 Apply。已套用後缺列不得手動猜測補值。
3. 使用可檢視全體帳號的權威連線，禁止租戶過濾或唯讀副本。PostgreSQL 的 pangolin_app、pangolin_worker 僅獲此設定表的 SELECT。MySQL 另以表級權限限制執行身分，移除任何涵蓋設定表的廣泛寫權。SQLite 需限制檔案與程序存取。設定檢查無法隔離已運行的舊服務。
4. 以 [Identity 部署 API](../../modules/identity/database/README.md) 的 `InspectUsernameCase` 指定現有唯一範圍與目標模式。先確認無錯誤，再確認 `CanApply()`。以範圍和目標鍵偵測衝突，包含停權、待審、拒絕及外部帳號。報告有截斷標記時分次處置並重跑。僅限受權人員檢視 Issues。一般日誌只保留操作者、操作識別、模式、世代、統計和結果，不輸出帳號、憑證或原始資料庫錯誤。
5. 以相同 options 和此次 `Source` 執行 `MigrateUsernameCase`。既有庫即使沒有大寫名稱，也必須顯式切換。不得用 SQL LOWER 批次取代 Go 演算法。不可自動改名、刪除、忽略或合併碰撞帳號。上限為預設十萬筆、識別資料 64 MiB、單次十分鐘；超量需先評估空間與停機時段。變更 `MaxAccounts`、`MaxBytes` 後須重新預檢。

### 放行與復原

從獨立連線核對 `Source == 原報告.Target`、`CanApply()`、`Changed == 0`、原帳號數、逐筆 ID、範圍、拼法、版本、狀態、雜湊與 Session／Refresh／TOTP／OIDC 關聯。在所有實例設定相同模式，確認 Ready、正確拼法登入、錯誤拼法拒絕與 Email 登入後再放行。啟用後通知使用者以原始大小寫登入。

- 提交前故障、鎖逾時、世代過期或唯一鍵衝突時，核對原世代和全部原鍵後再重新預檢。任何疑點保持停機。
- `Unknown` 或遺失提交回應時先確認原交易已結束。完整符合目標才確認完成。完整符合來源並確認未提交才可重新執行。世代或鍵不一致時使用備份人工復原。若 `Committed` 為 true 且有清理或對帳錯誤，禁止重送。
- 退版也需先停止所有讀寫方，使用新版工具以 false 重新預檢、反向切換及對帳。若已有大小寫變體，交由資料擁有者處置後重驗。保留設定表，確認舊執行檔的版本相容窗口後才可恢復服務。

## Nested 訂單未能提交時的對帳

適用於 0.9.0-dev。先停止對受影響操作的自動重送，記下根與相關交易各自的 operationId、transactionCode、outcome 及追蹤識別。不要在日誌記錄完整事件、付款資料或冪等鍵。

| 觀察結果 | 處理 |
|---|---|
| 分支已撤銷，父層仍可寫 | 僅在業務允許時繼續。以 ScopeID 核對分支的失敗和處置回呼。已撤銷的事件不應出現在 Outbox |
| UOW_ROLLBACK_ONLY | 顯示操作無法提交。停止在原 context 下建立工作，等根完成再依實際結果處理 |
| 根或 relatedTransactions 有 unknown | 顯示結果待確認。逐一以目前身分重新授權，依原操作和原冪等鍵查詢。父已回滾也要核對獨立子交易。查無結果時保留未決狀態 |
| 事件過大 | 核對編碼後的 Envelope、訊息 ID 與預期 Stream 標頭。比較實際伺服器及 Stream 上限與發布端設定。已提交的 Outbox 由 Worker 依原 Event ID 恢復配送 |

Bookstore 和新產生的服務可用 `PANGOLIN_UOW_MAX_NESTED_DEPTH` 及 `PANGOLIN_UOW_MAX_NESTED_COUNT` 設定正整數，預設為 8 與 128。後者含已回滾的分支。產生的服務可用 `PANGOLIN_NATS_STREAM` 和 `PANGOLIN_NATS_MAX_PAYLOAD` 設定預檢，已設定的 `PANGOLIN_REALTIME_STREAM` 優先。自訂組裝請將實際路由的檢查函式交給 `outbox.NewPublisherWithAdmission`。路由變更時同步更新發布端與 Worker。

發現跨 owner、回呼重複、儲存點遺失或資料不一致時，暫停新的 Nested 操作，排空進行中交易，核對業務資料、必要稽核、冪等結果和 Outbox／Inbox。回退前確認舊消費端可處理現存事件版本。保留原始事件及識別，禁止自動更換傳播模式。
