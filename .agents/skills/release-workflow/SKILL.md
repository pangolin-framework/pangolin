---
name: release-workflow
description: >-
  panGOlin Framework release, post-release version progression (<next>-dev),
  Docusaurus archival sequencing, hotfix exceptions, and local CI gate rules.
  Use when preparing a release, bumping VERSION after a release, handling a
  main hotfix, or validating release readiness.
---

# panGOlin 發版與版本推進流程

本 Skill 定義 panGOlin Framework 正式版發布、發版後版本號推進、Hotfix 例外與發版驗證 Gate 的唯一標準流程。

## 版本號策略與 Hotfix 例外

- **單一版本來源**：根目錄 `VERSION`。
- **Minor 正式版（`vX.Y.0`）**：交付完整世代主題能力。
- **Patch / Hotfix（`vX.Y.Z`）**：嚴格只用於 `main` 分支上的 Bug 修正與安全修補，不塞入 Roadmap 新功能。
- **正式版發布後版本推進紀律（Post-Release）**：
  1. 每次正式版（`vX.Y.0`）發布完成、準備進入下一世代開發時，**必須先向維護者確認下一個預計版號**（例如 `0.2.0`、`0.3.0`）。
  2. 先依 `docs-versioning-and-i18n` Skill 在 `docs/site/` 執行 `npm run docusaurus -- docs:version X.Y.0` 凍結該正式版的文件快照（絕不直接覆蓋已發布版本）。
  3. 再將 `VERSION` 及下列所有連動檔案推進為 `<next>-dev`（例如 `0.2.0-dev`、`0.3.0-dev`），之後才在 `content/`（`current`）開始寫下一版文件。
  4. **`main` 分支上的 hotfix（`vX.Y.Z`）不列入此 `-dev` 推進規則。**

---

## 一、同步版本號必改清單（升 `<next>-dev` 或切正式版 `X.Y.0` 時）

每當變更根目錄 `VERSION`，必須同步檢查並更新以下全部位置（否則 `product_version.py`、`contracts.py`、`release_manifest.py` 與 `docs/site` 會 fail-closed）：

1. `VERSION`
2. `internal/scaffold/cli.go`（`const Version = "..."`）
3. `examples/bookstore/bootstrap/run.go`（模組 `Version` 與 `VersionConstraint`）
4. `tests/fixtures/modules.json`（`modules[].version`）
5. `docs/site/package.json` 與 `docs/site/package-lock.json`（root `version` 與 `packages[""].version`）
6. `deploy/release/manifest.json`（`product_version`、`version_scope`、`version_bindings`）
7. `deploy/release/m7.json`（`product_version`、`version_scope`、`version_bindings`）
8. 執行生成腳本同步衍生物：
   - `python scripts/template_bundle.py`（重建 `internal/scaffold/assets/` 同版本 Runtime 範本與 manifest）
   - 若公開 Go API 有變更：`python scripts/contracts.py freeze-api`（更新 `tests/contract/api.json`）

---

## 二、正式發版前驗證 Gate（僅於發版／合併 `main` 前執行）

**嚴禁把 GitHub Actions 當作除錯環境，也禁止在平時改文件時反覆跑 CI。** 只有在準備合併 `main` 或打 `vX.Y.0` tag 前，於乾淨工作樹執行：

1. 一般發版前完整快篩（Host + Linux ext4 Docker + 契約 + M0–M7 + CLI 交叉編譯 + Docs）：
   ```powershell
   python scripts/local_ci.py --mode fast
   ```
2. 確認發版資產（五平台 CLI 建置 + GitHub Pages 建置）：
   ```powershell
   python scripts/local_ci.py --mode release
   ```
3. 若涉及真實資料庫／Broker／Coverage ≥ 90%／`-race`／5 項演練：
   ```powershell
   python scripts/local_ci.py --mode ci
   ```
4. 本機 Hook（`.githooks/pre-push`）在推送 `main` 或 `v*` tag 前會核對 `.cache/local-ci/<HEAD-sha>.json`（必須含 `linux_docker: true`）。**禁止設定 `PANGOLIN_SKIP_PREPUSH=1` 或使用 `--no-verify` 繞過。**

---

## 三、遠端操作保護

- 未經維護者明確指示，**禁止執行 `git push`、`git push --force`、刪除或移動遠端 tag**。
- 正式版發版與打 tag 完成後，立刻回到「正式版發布後版本推進紀律」：先向維護者確認下一個預計版號 → 凍結剛發布版本的 Docusaurus 快照 → 推進開發主線至 `<next>-dev`。
