# 測試與驗收索引

從 repository root 執行 Go 與 Python 測試命令；完整統一累積 Gate 的服務與環境變數依 [開發與驗證指南](../docs/guides/development.md) 設定。

| 位置／入口 | 責任 |
|---|---|
| 各 package 的 `_test.go`；`go test ./...` | 同套件單元測試與公開契約測試，不需要外部服務 |
| [統一整合測試套件](integration/README.md) (`./tests/integration/...`) | 依能力分組的真實 PostgreSQL／MySQL／NATS／IdP 整合測試（`flow`、`uow`、`isolation`、`resilience`、`cli`、`drills`、`realtime`） |
| [Python 驗證閘門套件](verification/README.md) (`tests/verification`) | 單步 `python-gates` 執行全部契約、工程閘門（A27／A32／A45／A69／A71／A82）、發布閘門（A70／A95）、證據索引、預推安全鎖與七維度品質標準回歸測試 |
| [三引擎資料存取契約](database/README.md) (`./tests/database`) | PostgreSQL／MySQL 共享中立 Port 契約測試 |
| `portability/` (`./tests/portability`) | PostgreSQL 18.7／MySQL 8.4／SQLite 真實三資料庫跨引擎可移植性驗收 |
| `usecases/` (`./tests/usecases/...`) | 411 支根模組＋16 支選配子模組（共 427 支）黑盒真實業務情境測試 |
| [rootmodules 驗收](rootmodules/README.md) (`./tests/rootmodules`) | Root 裝配模式跨套件驗證菱形閉環去重、三階段屏障、可視性邊界與替換不變條件 |
| [分程序 E2E](../scripts/e2e.py) | 真實 API／Worker、JWT、Broker ACK 後崩潰重送與插樁 coverage，由完整 Gate 呼叫 |
| `contract/` | A01–A104（602 具名子情境）計畫、三組 Profile 適用性、凍結 API 與單一統一映射 [verification.json](contract/verification.json) |
| `fixtures/` | 固定 seed 的資料與故障情境計畫 |
| `coverage/` | 逐檔排除清單；手寫 production code 仍進分母 |
| `quality/` | 七維度測試品質標準宣告 (`standard.json`) |

共用 IdP／Profile fixture 位於 [internal/testkit](../internal/testkit/README.md)。Bookstore 專用 crash-worker／m1-query 在 [範例 testkit](../examples/bookstore/internal/testkit/README.md)，不散放在產品 cmd，也不供 production 使用。

執行結果只寫入 `artifacts/<commit>/verify/<platform>/`，不放回 `tests/`。歷史版本驗收紀錄與 hash 保留於 [docs/evidence](../docs/evidence/v0.10.0.md)。完整操作入口見 [工具索引](../tools/README.md)。
