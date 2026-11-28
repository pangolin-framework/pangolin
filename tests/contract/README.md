# 符合性驗收底稿

`cases.json` 保存實作規範 v1.3 的 A01–A95、需求 ID、唯一交付 milestone；其中 planned 是完整產品驗收計畫旗標，不作執行結果；M1 的 9 項正式交付／47 個子情境已由 [同版驗收紀錄](../../docs/evidence/v0.1.0.md) 證明。`subtests.json` 依 §13.6 拆成 532 個具名子情境（含 2026-11-25 設計修正後的 10 項 `A63/permit-*` 與 101 項 Root 裝配加法情境——`A01/root-*` 14、`A02/root-*` 14、`A46/root-*` 72、`A74/root-*` 1，後者映射到 kernel/module、kernel/runtime、kernel/app、tests/rootmodules、internal/scaffold 既有測試；既有 M1 驗收紀錄的 47 項歷史計數不變）。`profiles/` 逐項記錄三種組裝的適用性、理由、狀態與 evidence 路徑；實際 Runtime 測試函式依 M1–M6 交付。

`go run ./tools/check` 檢查規範定義、驗收映射、里程碑映射及 manifest 的一致性，不執行 95 項 Runtime 驗收。`-release` 必須失敗；不允許將 manifest 手改成 verified 來通過。

`python scripts/contracts.py check` 驗證凍結 API、subtest／Profile／fixture 的完整性及 import 邊界；`tests/m0/test_gate.py` 故意注入缺漏、錯誤 N/A、API 漂移、跨 commit 或 log 篡改等反例。它們是工程檢查，不掛名為已完成的 A01–A95 測試。

tenant-only 的組織成功子情境可依 §13.4 標明 N/A 理由；未知 scope hint、缺 Provider、非法降級等負測試仍適用。不將整個 ORG 群組直接 skip。

M1 的第一個真實切片：HTTP → CreateBook → Required Tx → PostgreSQL，保存提交／回滾／2xx 時序；第二個切片再接 JWT、RLS、Outbox／Broker／Inbox。完整案例驗收、CI gate 與正式交付責任依里程碑維護。

## Coverage 計數 fixture

`internal/quality` 的測試驗證 89.99%／90.00%、未測 package、重複 statement block 聯集、缺 instrumentation／profile 及不一致 metadata。CLI 接收同一 build 的一份 atomic profile；`scripts/test_runner.py` 已實作 Unit／Integration／插樁分程序 E2E 的聯集合併與同 commit 證據 collector。不得將不同 build 的 profile 直接合併。

`tests/coverage/exclusions.json` 逐檔排除測試 fixture 與可重現的 sqlc 生成物。手寫品質工具仍在分母；尚未有 executable statements 的根 package 為 N/A，不回報 100%。這不是全框架已達 90% 的證據。

`m1.json` 是 M1 可執行案例／模組 README 的映射索引；執行結果仍從 report 取得，不能只修改其 status 就宣告 Verified。完整產品 Profile matrix 依後續里程碑交付。

`m2.json`／`m3.json` 延續相同原則，保留 Runtime 來源當時的實作映射狀態；目前正式完成狀態由里程碑及同 commit evidence 維護。M3 的 185 個具名情境與 M0–M2 累積案例已通過雙平台 Gate，見 [M3 驗收紀錄](../../docs/evidence/v0.1.0.md)。
