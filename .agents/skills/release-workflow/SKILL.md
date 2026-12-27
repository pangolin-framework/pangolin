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
   **切版 commit 完成後、合併 `main` 之前，必須再跑一次 `python scripts/check_release_versions.py --rev HEAD`**，直接以目標 commit 與 `release.yml` 1:1 對帳（本機未加 `--rev` 時也會一併掃描未追蹤非忽略檔；Stage 1 `.github/workflows/ci.yml` 與 `.githooks/pre-push` 亦已強制檢查）。
   若公開 Go API 有變更，先行執行 `python scripts/contracts.py freeze-api`。

---

## 二、發版前實質成品審閱（禁止以腳本 PASS 代替判斷）

**自動化腳本（`check_release_versions.py`、`check-build.mjs`、`local_ci.py`）只是防止已知錯誤重演的最低底線，絕不等於發版品質保證！** 許多致命的語意、視覺、多語系與使用者體驗問題（例如正式版在 `/versions/` 被錯標成「開發中版本」、英文選單顯示 `Next` 或夾雜中文、文件描述仍停在舊版能力邊界、`llms.txt` 內文連結指向 `.mdx` 導致 404 等），靠死規則與 regex 永遠抓不完，必須由代理親自檢視實際成品並做實質判斷。

**在合併 `main`、打 tag 或宣稱可發版前，代理必須以「真實使用者視角」親自逐項審閱實際產出物：**

1. **實查三語系建置後網站（`zh-Hant` / `en` / `ja-JP`）**：
   - 親自檢視每個語系的 **首頁（`/`）**、**版本頁（`/versions/`）**、**404 頁** 與 **核心文件頁** 的實際渲染結果（含導覽列、版本下拉選單每一項、語系選單、側邊欄、頁尾、`<title>` 與 `<meta>`）。
   - 實質判斷：版本號顯示是否一致且語意正確（正式版不得出現 `Next` 或「開發中」字樣）？英文與日文頁面是否自然且無任何中文 UI／殘留文字？連結與導覽是否合理？
2. **實查生成的 AI 與使用者文件成品**：
   - 實際閱讀建置產出的三語系 `llms.txt`、`llms-full.txt` 與抽查單頁 `.md` 鏡像，確認版號、摘要、展開後的程式碼範例與內文連結全部有效且語意符合本版實際能力。
   - 實際閱讀倉庫入口文件（`README.md`、`CHANGELOG.md`、`docs/README.md`、`docs/release-notes/X.Y.0.md`、`docs/evidence/vX.Y.0.md`），確認敘述、版本號、連結與本版實際交付內容完全一致。
3. **先完成實質審閱與修正，最後才跑正式發版 Gate**：
   - 嚴禁把「腳本回傳 exit code 0」當成檢查完成的藉口；凡是站在真實 Go 開發者角度看來「怪異、不一致、過時、誤導或失禮」的地方，必須先修完再進發版 Gate。

---

## 三、發版前快速檢查與遠端 CI 驗證（免跑慢速本機 Docker CI）

**完整重型 CI（Linux `-race` + 真三庫 + 覆蓋率 + E2E + SignalR 官方 client + 5 項演練 + 三語系 Docusaurus）由 GitHub Actions Stage 1（`ci.yml` + `docs.yml`）統一執行，不再要求本機重跑慢速全套 Docker CI！**

1. **本機秒級靜態與契約檢核（切版 commit 前必跑）**：
   ```powershell
   python scripts/template_bundle.py --check
   python scripts/contracts.py check
   python scripts/release_manifest.py --check
   python scripts/check_release_versions.py
   python scripts/test_quality_gate.py --check-static
   python -m unittest discover -v -s tests/verification -p test_*.py
   ```
   若改動到 `docs/site/`，可視需要以 `npm --prefix docs/site run build` + `npm --prefix docs/site test` 本機秒檢三語系建置成品。
2. **快速 Pre-Push 發布安全鎖（`.githooks/pre-push`，< 2 秒）**：
   - 推送 `develop` 或 Stage 1 `main` **不再要求本機 Docker 驗證章**，直接交由 GitHub Actions Stage 1 驗證。
   - 推送任何 release tag 時，`.githooks/pre-push` 自動強制檢查四條不可變硬鎖 + 動態 Go 子模組 tag 齊全度 + 靜態 `VERSION`／子模組 `go.mod` 一致性。**禁止設定 `PANGOLIN_SKIP_PREPUSH=1` 或使用 `--no-verify` 繞過。**
3. **按需局部除錯（僅於遠端 CI 報錯或深度除錯時使用）**：
   - `python scripts/local_ci.py --only <gate> --pkg <pkg>`（支援 `--keep-compose` / `--down-compose` 與原子雜湊快取）。

---

## 四、Git 提交、合併與 Tag 格式硬規範（嚴禁自創格式）

每次正式版發布一律嚴格比照歷版（`v0.1.0`～`v0.7.1`）的固定格式，**禁止代理自行發明 commit 標題或改用 `--ff-only`**：

1. **`develop` 切版準備 commit**（切換 `VERSION`、manifests、runtime bundle、release notes、evidence、docs）：
   - 固定格式：`release(vX.Y.Z): cut vX.Y.Z manifests, runtime bundle, release notes, evidence, and docs`
2. **合併 `develop` 至 `main`（一律使用 `--no-ff`）**：
   - 必須執行 `git checkout main && git merge --no-ff develop -m "release vX.Y.Z"`
   - `main` 的 first-parent 歷史必須保持單純整齊的 `release vX.Y.Z` 節點，**嚴禁使用 `--ff-only`**，也**嚴禁在 `main` 上直接追加零碎修復 commit**。
3. **Stage 1 遠端 CI 驗證（不推任何 tag）**：
   - 經維護者確認後執行 `git push origin main`（及 `develop`）。
   - 等待遠端 GitHub Actions `.github/workflows/ci.yml`（Linux `-race` 統一累積驗證 + Windows）與 `.github/workflows/docs.yml`（三語系 Docusaurus + Pages）**全部綠燈**。
   - 若遠端 CI 出現失敗，先完整閱讀失敗 log 並於 `develop` 修正，絕不提前打 tag。
4. **Stage 2 不可變 Annotated Tag（含全倉動態發現的獨立 Go 子模組 Tag，嚴禁窮舉）**：
   - 根模組 Tag 建於 `main` 的 `release vX.Y.Z` 合併節點上：`git tag -a vX.Y.Z -m "panGOlin Framework vX.Y.Z"`
   - 針對 `python scripts/check_release_versions.py --list-submodules --plain` 動態掃描出的**每一個**可發布 Go 子模組，在**同一個 `release vX.Y.Z` 節點**建立對應路徑前綴 annotated tag `<submod>/vX.Y.Z`，並以 `python scripts/check_release_versions.py --verify-tags vX.Y.Z --local` 驗證完整。
   - **不可變 Tag 硬鎖（`scripts/local_ci.py` pre-push 強制 fail-closed）**：
     - **禁止刪除或移動任何已存在的遠端 `v*` / `<submod>/v*` release tag**（Go Module Checksum Database `sum.golang.org` 不可變；若需修正已發布版本，一律改發下一個 patch 版並在根模組與所有子模組 `go.mod` 加上 `retract vX.Y.Z`）。
     - **禁止同一次 `git push` 同時推送 `main` 與任何 release tag**，且推送 tag 前目標 commit 必須**已存在於遠端 `origin/main`**。
     - **禁止將根 tag `vX.Y.Z` 與超過 3 個 tag 合併於同一次 push**（GitHub Actions 單次推送超過 3 個 tag 會靜默跳過 `on: push: tags:` workflow）。
   - **Stage 2 推送順序（經維護者確認）**：
     1. **Stage 2a（先推全部動態掃描的子模組 tag）**：`git push origin <submod1>/vX.Y.Z <submod2>/vX.Y.Z ...`（不觸發 `release.yml`，先把子模組 tag 就位）。
     2. **Stage 2b（最後單獨推根模組 tag）**：`git push origin vX.Y.Z`（單一 tag 觸發 `release.yml`，此時遠端已具備全部子模組 tag，`--verify-tags --remote origin` 一次過關，絕不重推）。
5. **同步 `develop` 與遠端操作保護**：
   - 合併完成後將 `develop` fast-forward 至 `main`（`git checkout develop && git merge --ff-only main`），確保下一版快照與 `-dev` 推進從 `release vX.Y.Z` 節點接續。
   - 未經維護者明確指示，**禁止執行 `git push`、`git push --force`、刪除或移動遠端 tag**。
   - 正式版發版與打 tag 完成後，立刻回到「正式版發布後版本推進紀律」：先向維護者確認下一個預計版號 → 凍結剛發布正式版的 Docusaurus 快照（`docs(versioning): freeze vX.Y.Z tri-locale Docusaurus snapshot`）→ 推進開發主線至 `<next>-dev`（`chore(version): advance develop to <next>-dev`）。
