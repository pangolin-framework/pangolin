# 符合性驗收底稿

`cases.json` 與 `subtests.json` 保存實作規範的 104 項需求（A01–A104，含 `RT-001`–`RT-009`）與 593 個具名子情境；`profiles/` 逐項記錄三種組裝（`tenant-only`、`organization-enabled`、`replacement-contract`）的適用性、理由、狀態與 evidence 路徑。`verification.json` 是單一統一執行映射索引，將全部 593 個子情境綁定至對應 Go 單元測試、`tests/integration/*` 整合測試、`tests/verification/*` Python 閘門測試、範本／官方 SignalR client E2E 與五項演練。

`go run ./tools/check` 檢查規範定義、驗收映射、里程碑映射及 manifest 的一致性，不代替 Runtime 驗收。`-release` 必須失敗；不允許將 manifest 手改成 verified 來通過。

`python scripts/contracts.py check` 驗證凍結 API、subtest／Profile／fixture 的完整性及 import 邊界；`tests/verification/` 故意注入缺漏、錯誤 N/A、API 漂移、跨 commit 或 log 篡改等反例。它們是工程檢查，不掛名為已完成的 Runtime 測試。

`tenant-only` 的組織成功子情境可依 §13.4 標明 N/A 理由；未知 scope hint、缺 Provider、非法降級等負測試仍適用，不將整個 ORG 群組直接 skip。

## Coverage 計數 fixture

`internal/quality` 的測試驗證 89.99%／90.00%、未測 package、重複 statement block 聯集、缺 instrumentation／profile 及不一致 metadata。CLI 接收同一 build 的一份 atomic profile；`scripts/test_runner.py` 實作 Unit／Integration／插樁分程序 E2E／CLI／Realtime 的聯集合併與同 commit 證據 collector，不得將不同 build 的 profile 直接合併。

`tests/coverage/exclusions.json` 逐檔排除測試 fixture 與可重現的 sqlc 生成物；手寫品質工具與框架 production code 均計入分母。執行結果永遠從實際 Gate report 取得，修改靜態映射檔無法偽造 Verified。
