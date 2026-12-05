## 變更摘要 / Summary

<!-- 簡述本次 PR 解決的問題與主要變更 -->

## 驗證項目 / Verification

- [ ] 已執行 `python scripts/local_ci.py --mode fast`（含 Linux ext4 Docker）並通過
- [ ] 若修改文件站或範例：已通過 `python scripts/local_ci.py --mode docs`
- [ ] 若修改資料庫相關模組：已通過真實 PostgreSQL / MySQL / SQLite 整合測試（`--mode ci`）
- [ ] 若新增或修改公開套件：未破壞 `tools/archguard` 與契約檢查
