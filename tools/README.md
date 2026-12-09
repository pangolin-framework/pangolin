# 開發工具入口

所有命令都從 repository root 執行。Go 檢查命令在 `tools`，跨平台操作入口與 Python 支援程式在 `scripts`；測試資料及 fixture 依 [測試索引](../tests/README.md) 歸類。

| 工作 | 入口 |
|---|---|
| Windows 完整統一累積驗證 Gate | `./scripts/check.ps1 -Project <隔離名稱> [-Race]` |
| Linux 完整統一累積驗證 Gate（含 `-race`） | `PANGOLIN_PROJECT=<隔離名稱> sh scripts/check.sh` |
| 固定 Linux OCI `-race` runner | `python scripts/linux_runner.py --project <隔離名稱>` |
| 契約／API／import／依賴盤點 | `python scripts/contracts.py check` |
| 統一發布清單靜態檢核 | `python scripts/release_manifest.py --check` |
| 統一 Python 驗證閘門測試 | `python -m unittest discover -v -s tests/verification -p test_*.py` |
| 凍結已審查 API 變更 | `python scripts/contracts.py freeze-api`；不在 CI 自動執行 |
| Go 契約／coverage 計數 | [check](check/README.md)：`go run ./tools/check` |
| 同 commit 跨平台發布 Gate | `python scripts/verify.py gate --commit <full-sha>` |
| 按需局部除錯／pre-push 安全鎖 | [scripts 說明](../scripts/README.md) |

完整 Gate 需要固定版本服務（`deploy/compose/ci.yaml`）、連線變數與 sqlc，見 [開發與驗證指南](../docs/guides/development.md)。`check.ps1`／`check.sh` 是維護者的統一驗證入口；重型 CI 預設由 GitHub Actions（`.github/workflows/ci.yml`）於遠端執行。生成物與 report 寫入 `artifacts`／`.cache`，不加入手寫 source 目錄。工具不把模組可編譯、文件盤點或單一案例成功當作 Runtime 驗收。
