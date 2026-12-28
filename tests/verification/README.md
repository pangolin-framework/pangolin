# Unified Python Verification Gate Suite (`tests/verification`)

此目錄集中全部驗證閘門與發布安全鎖的 Python 回歸測試，由單一指令執行：

```bash
python -m unittest discover -v -s tests/verification -p test_*.py
```

| 測試檔 | 覆蓋範圍 |
|---|---|
| `test_contracts.py` | 104 需求／593 具名子測契約、版本一致、Profile 適用性、API 簽章、架構相依、OpenAPI、CLI 範本同源、Go 套件清單 |
| `test_engineering_gates.py` | 綁定於 `tests/contract/verification.json` 的 A27／A32／A45／A69／A71／A82 工程閘門與 NATS fixture 命名空間防護 |
| `test_release_gate.py` | 綁定於 `tests/contract/verification.json` 的 A70／A95 發布閘門、104 需求閉環、5 項演練稽核、關鍵套件覆蓋率與唯讀證據不可變性 |
| `test_evidence_index.py` | 規範 §13.6 統一每 Profile 證據索引（`profile-evidence.json`）、TAP 官方客戶端日誌解析與累積閘門證據檢查 |
| `test_prepush_and_versions.py` | 快速 pre-push 發布防呆硬鎖（`develop → rc → main` 流向、雙線 `hotfix`、不可變 tag／兩段式發版規則）、workflow／ruleset 契約、動態 Go 多模組探索、RC 與正式版 `go.mod` 一致性檢查 |
| `test_database_wiring.py` | 統一 `deploy/compose/ci.yaml` 服務契約、PostgreSQL／MySQL DSN 解析與整合測試套件強制執行 |
| `test_pg_clients.py` | PostgreSQL 18.7 `pg_dump`／`pg_restore` 本機或容器客戶端選擇 |
| `test_client_dependencies.py` | SignalR 官方客戶端 npm 相依與授權雜湊檢查 |
| `test_quality_standard.py` | 七維度測試品質標準靜態與覆蓋率邊界檢查 |
