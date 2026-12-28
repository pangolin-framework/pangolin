# GitHub Rulesets 範本（單人直推、無 PR 模式）

此目錄保存適合**單人維護且不強制開 PR**的兩份 GitHub Repository Ruleset 範本。既有 [deploy/develop-ruleset.json](../develop-ruleset.json) 保留作為 ADR20 歷史紀錄（含 `required_status_checks` 會在 GitHub 端封鎖無 PR 直推，因此目前不套用）。

## 設計理由

- GitHub Rulesets 一旦啟用 `required_status_checks`，就會連帶封鎖無 PR 的直接 `git push`。
- 因此採三層分工：
  1. **GitHub 伺服器端 Rulesets（此目錄）**：鎖死不可逆操作（禁刪與禁 force-push 三條常駐分支，並永久鎖死 `v*` 與 `*/v*` release tag 不可刪改，保護 `sum.golang.org`）。
  2. **本機 `.githooks/pre-push`（`scripts/local_ci.py --check-prepush`）**：把關 `develop → rc → main` 流向、雙線 `hotfix` 來源與雙線兩段式 tag 推送。
  3. **GitHub Actions（`ci.yml` / `docs.yml` / `release.yml`）**：對 `main`、`rc`、`develop`、`hotfix/**` 執行完整驗證，並隔離 RC Pre-release 不覆蓋 GitHub Pages。

## 範本清單

| 檔案 | 目標 | 規則 |
|---|---|---|
| `branches-protection.json` | `main`、`rc`、`develop` | `deletion`、`non_fast_forward` |
| `tags-immutable.json` | `refs/tags/v*`、`refs/tags/*/v*` | `deletion`、`update`、`non_fast_forward` |

## 套用方式（須經維護者確認後手動執行）

```powershell
gh api -X POST repos/pangolin-framework/pangolin/rulesets --input deploy/rulesets/branches-protection.json
gh api -X POST repos/pangolin-framework/pangolin/rulesets --input deploy/rulesets/tags-immutable.json
```

套用前可先確認目前遠端 rulesets：

```powershell
gh api repos/pangolin-framework/pangolin/rulesets
```
