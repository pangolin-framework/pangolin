# Audit

`Recorder.Record(ctx, Record)` 在目前可寫 UOW 的資料庫 Executor 保存 Actor、完整 owner、Action、Resource、Result、Trace、Duration 與可選結構化 `Extra`（`domain.ExtraProperties`）。必填必要稽核時，任何錯誤都需向外回傳，使業務、Audit 與 Outbox 一起回滾。

`NewSecurityLog(writer).Write(ctx, record)` 直接輸出結構化 JSON，獨立於業務交易，即使 request 取消或交易回滾仍可寫入。核心識別欄位限長並拒絕空白／換行；`Record.Extra` 預設採 fail-closed 敏感鍵守衛（遞迴拒絕 `password`/`secret`/`token`/`authorization`/`private_key`/`api_key`/`cookie`/`Bearer ` 等與大小／深度超限），不記錄憑證、Token、SQL 或原始錯誤文字。

`Manager`（需套用 `MigrationsFor` 與 `ChainMigrationsFor`，含 `4700004_audit_chain.sql`、`4800023_audit_chain_v051.sql` 與 `4900002_audit_v060.sql`）支援：
- **通用四層擴充**：`Extra`（`domain.ExtraProperties`）、`WithExtensionManager`（宣告式預設值與 Schema 驗證）、`WithEnricher`、`WithIndexedProperties`（三庫 B-Tree 索引附表 `record_attributes`）、`WithWriteHook`（同交易 Sidecar 寫入）、`WithSensitiveKeys` / `WithExtraRedactor`。
- **多事件與游標分頁**：`QueryFilter.Actions`（多選）、`QueryFilter.Attributes`（索引屬性過濾）、`QueryFilter.Cursor` + `Order`（`seq` keyset cursor）與 `ExportWithCursor` / `WithCSVExtraColumns`。
- **可插拔雜湊鏈與歸檔**：預設與 `v0.5.1` `pangolin-audit-v2` 完全相容（含 `Extra` 時自動升級 `pangolin-audit-v3`），另提供 `WithEntryHasher`、`WithGenesisHash`、`WithLegacyVerifyHashers` 對接既有歷史雜湊鏈，以及先校驗再刪除的 `ArchiveBefore`（同交易清理 `record_attributes`）。

**資料庫角色**：`Record` 以應用角色（`pangolin_app`）寫入，PostgreSQL `exact_owner` policy 只讓它看見同一 owner scope 的紀錄。雜湊鏈是每個 tenant 一條、橫跨多個 scope，因此 `VerifyChain`、`ArchiveBefore` 與 `PreviewArchiveBefore` 必須以 worker 角色（`pangolin_worker`，`audit_records_worker_tenant_select`／`audit_records_worker_tenant_delete`）的 `Manager` 執行；應用角色另被 `REVOKE UPDATE, DELETE` 於 `chain_links`／`archives`。以應用角色驗鏈會因看不到其他 scope 的紀錄而誤報 `AUDIT_CHAIN_TAMPERED`。見 [ADR18](../../docs/adr/ADR18-review-5a4ca2e-fences.md)。
