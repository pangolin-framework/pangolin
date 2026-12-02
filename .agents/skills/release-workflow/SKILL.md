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

- **單一版本來源**：根目錄 `VERSION`（必須維持 LF 換行，受 `.gitattributes` 保護）。
- **Minor 正式版（`vX.Y.0`）**：交付完整世代主題能力。
- **Patch / Hotfix（`vX.Y.Z`）**：嚴格只用於 `main` 分支上的 Bug 修正與安全修補，不塞入 Roadmap 新功能。
- **正式版發布後版本推進紀律（Post-Release）**：
  1. 每次正式版（`vX.Y.0`）發布完成、準備進入下一世代開發時，**必須先向維護者確認下一個預計版號**（例如 `0.3.0-dev`）。
  2. 先依 `docs-versioning-and-i18n` Skill 在 `docs/site/` 執行 `npm run docusaurus -- docs:version X.Y.0` **凍結剛發布的正式版**文件快照（絕不凍結 `-dev` 版，也絕不覆蓋已發布版本）。
  3. 再將 `VERSION` 及全倉庫關聯檔案推進為 `<next>-dev`（例如 `0.3.0-dev`），之後才在 `content/`（`current`）開始寫下一版文件。
  4. **`main` 分支上的 hotfix（`vX.Y.Z`）不列入此 `-dev` 推進規則。**

---

## 一、全倉庫反向掃描與自動檢核原則（禁止依賴正向列舉清單）

**切版或升版時嚴禁只靠手動正向列舉清單修改檔案！** 隨著專案成長新增檔案，正向清單必然過時漏改。必須改採「**全倉庫反向掃描 + 機器驗證 fail-closed**」：

1. **先改根目錄 `VERSION`**，再用全倉庫反向掃描找出**所有**殘留舊版號與 `-dev` 的追蹤檔案：
   ```powershell
   # 1. 自動化 fail-closed 版本一致性與 Docusaurus 標籤檢核（並列出所有非封存區舊版命中）
   python scripts/check_release_versions.py --audit

   # 2. 全倉庫搜尋目前待切出的 -dev 字串（確保非政策說明處歸零）
   git -c core.quotepath=false grep -n "<target>-dev"
   ```
   除明確的不可變歷史封存區（`docs/site/versioned_docs/`、`versioned_sidebars/`、`i18n/*/version-*`、`docs/release-notes/<old>.md`、`docs/evidence/v<old>.md`、`CHANGELOG.md`、lockfiles、`.workflow/`）外，**每一筆命中皆須逐一判定為「合法歷史對照」或更新為新版本**。
2. **正式版發布必備產物**：新增 `docs/release-notes/X.Y.0.md`、`docs/evidence/vX.Y.0.md` 與 `CHANGELOG.md` 條目。
3. **執行衍生物同步與全部自動化不變條件檢查**（任何一項漏改皆自動失敗）：
   ```powershell
   python scripts/template_bundle.py
   python scripts/template_bundle.py --check
   python scripts/contracts.py check
   python scripts/release_manifest.py --check
   python scripts/check_release_versions.py
   ```
   若公開 Go API 有變更，先行執行 `python scripts/contracts.py freeze-api`。

---

## 二、正式發版前驗證 Gate（僅於發版／合併 `main` 前執行）

**嚴禁把 GitHub Actions 當作除錯環境，也禁止在平時改文件時反覆跑 CI。** 只有在準備合併 `main` 或打 `vX.Y.0` tag 前，於乾淨工作樹執行：

1. 確認發版資產與文件建置（五平台 CLI + 三語系 GitHub Pages + 版本快照 + 版本一致性檢查）：
   ```powershell
   python scripts/local_ci.py --mode release
   ```
   *(其中 `docs/site/scripts/check-build.mjs` 會直接檢核建置後的 `/versions` 頁面，確保所有已發布與現行版號皆一致帶有 `v` 前綴。)*
2. 若涉及真實資料庫／Broker／Coverage ≥ 90%／`-race`／5 項演練：
   ```powershell
   python scripts/local_ci.py --mode ci
   ```
3. 一般開發／合併前快篩：
   ```powershell
   python scripts/local_ci.py --mode fast
   ```
4. 本機 Hook（`.githooks/pre-push`）在推送 `main` 或 `v*` tag 前會核對 `.cache/local-ci/<HEAD-sha>.json`（必須含 `linux_docker: true`）。**禁止設定 `PANGOLIN_SKIP_PREPUSH=1` 或使用 `--no-verify` 繞過。**

---

## 三、遠端操作保護

- 未經維護者明確指示，**禁止執行 `git push`、`git push --force`、刪除或移動遠端 tag**。
- 正式版發版與打 tag 完成後，立刻回到「正式版發布後版本推進紀律」：先向維護者確認下一個預計版號 → 凍結剛發布正式版的 Docusaurus 快照 → 推進開發主線至 `<next>-dev`。
