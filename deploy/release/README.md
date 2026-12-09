# deploy/release — 發布清單

本目錄持有統一的**發布清單（release manifest）**：

- `manifest.json`：宣告每次正式版發布（對應根目錄 `VERSION`）必須綁定的完整契約，包括規範基線與版本範圍、全部 **104 項需求**（含 `RT-001`–`RT-009`）的唯一交付映射、**593 個具名 subtest**、三組 Profile 適用性列、runtime／CLI／Template 版本綁定、已發布 Event Schema、13 個關鍵 coverage package（含 `events/nats` 與 `modules/realtime`）、必備 release 資產與五項發布演練。
- `client-dependencies.json`：鎖定官方 SignalR JavaScript client（`@microsoft/signalr`）完整 npm 相依樹、integrity 與授權白名單，由 `scripts/client_dependencies.py` 驗證。

清單本身不宣稱任何驗收成功；所有宣告都由 `scripts/release_manifest.py` 對權威來源（實作規範、里程碑規劃交付表、`tests/contract/*`、Go 原始碼與生成物）重新驗證，任何缺項、未知或重複交付、版本漂移都會 fail-closed 阻擋發布。

## 驗證方式

- 靜態檢查（不含執行演練）：`python scripts/release_manifest.py --check`。輸出摘要；缺項以非零退出碼列出。
- 完整統一累積驗證：`python scripts/verify.py verify --project pangolin-verify-dev`，一次執行完整單元／整合／E2E／CLI 範本／SignalR 官方 client／五項演練（`scripts/release_drills.py`），並產生單份 `release-manifest.json` 與 `profile-evidence.json`。
- 雙平台發布 Gate：`python scripts/verify.py gate --commit <完整 SHA>`。

## 版本與 Schema 政策

runtime（`VERSION`）、CLI（`internal/scaffold/cli.go` 的 `Version` 常數）與 Template（`internal/scaffold/assets` 的同版 runtime bundle 及其 `require github.com/pangolin-framework/pangolin v<VERSION>`）都綁定根目錄 `VERSION`；發布驗收要求三者一致。已發布 Event Schema 使用獨立 wire 版本（`bookstore.book_created` 與 organization 系列事件的 schema version 1），**不要求** schema 版號等於產品版本。

## 錯誤與清理行為

`manifest.json` 是宣告式文件，不寫入執行結果；發布證據由 Gate 產生在 `artifacts/<commit>/verify/<platform>/release-manifest.json`。本目錄不管理任何服務或外部資源，無清理責任。
