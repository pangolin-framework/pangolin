---
name: docs-versioning-and-i18n
description: >-
  panGOlin Framework Docusaurus documentation versioning, archival, v0.x "New"
  badge conventions, and multi-locale (zh-Hant / en / ja-JP) maintenance rules.
  Use whenever editing docs/site/, freezing a released docs version, adding new
  version docs, or updating translations.
---

# panGOlin 文件改版規則與多國語言流程

本 Skill 定義 `docs/site/` 的長期維護鐵律與標準作業流程。所有代理修改文件前必須先閱讀並嚴格遵守。

## 不可違反的三條鐵律

1. **已發布版本絕對不可覆蓋（先凍結版本，再開下一版文件）**
   - 每個已發布正式版（如 `0.1.0`、`0.2.0`）的文件必須以 Docusaurus 原生版本化獨立保存於：
     - `docs/site/versioned_docs/version-<ver>/`（含該版本當下的 `_snippets/*.go`）
     - `docs/site/versioned_sidebars/version-<ver>-sidebars.json`
     - `docs/site/versions.json`（陣列由新到舊列出已發布版本，例如 `["0.2.0", "0.1.0"]`）
   - **禁止直接拿新版內容覆蓋已發布版本**，也**禁止事後把新版才有的功能或多國語言翻譯塞進已凍結的舊版快照**。
2. **開發中的新版內容與多國語言一律只放在 `current`**
   - 繁體中文主內容：`docs/site/content/` + `docs/site/sidebars.js`
   - 英文譯本：`docs/site/i18n/en/docusaurus-plugin-content-docs/current/` + `current.json`
   - 日文譯本：`docs/site/i18n/ja-JP/docusaurus-plugin-content-docs/current/` + `current.json`
   - 自訂 React 頁面（`docs/site/src/pages/`）文字使用 `@docusaurus/Translate`，譯文寫在 `i18n/{zh-Hant,en,ja-JP}/code.json`。
3. **改文件絕不跑 `scripts/local_ci.py` CI**
   - `local_ci.py` 是發版前或明確要求執行 Gate 驗證時才跑的，**平時改文件禁止執行 CI 浪費時間**。

---

## 標準作業流程

### A. 正常發版切版流程（在發布正式版 `X.Y.0` 時／開始寫下一版之前）

1. 在 `docs/site/content/` 仍為當次正式版 `X.Y.0` 完整內容時（尚未寫入任何下一版變更），於 `docs/site/` 執行 Docusaurus 原生切版指令：
   ```bash
   npm run docusaurus -- docs:version X.Y.0
   ```
   此指令會先同步當版 `_snippets/`，並自動建立 `versioned_docs/version-X.Y.0/`、`versioned_sidebars/version-X.Y.0-sidebars.json`、`versions.json` 與各已存在語系的 `version-X.Y.0/` 快照。
2. 確認 `version-X.Y.0` 快照建立完成並提交後，才將 `VERSION` 推進到 `<next>-dev`，並開始在 `docs/site/content/` 與 `i18n/.../current/` 撰寫下一版文件。

> **事故補救原則（僅在誤覆蓋時使用，非正常流程）**：若不慎漏跑 `docs:version` 就修改了 `content/`，必須從該已發布版本的 git tag 原封不動復原舊版快照，絕不可憑記憶補寫。

### B. 為新版本的功能加上 `NEW` / 版本提示

只在 `current` 開發版標記，絕不改動 `versioned_docs/`：

1. **側邊欄徽章**（`docs/site/sidebars.js` + `docs/site/src/css/custom.css`）：
   - 全新頁面使用 `{type: 'doc', id: '<doc-id>', className: 'pg-sidebar-new'}`（顯示 `NEW` 膠囊徽章）。
   - 既有頁面新增該版本小節使用 `{type: 'doc', id: '<doc-id>', className: 'pg-sidebar-updated'}`（顯示版號小標）。
2. **頁面內提示框**：
   - 在新頁面開頭（frontmatter 之後）與既有頁面的新增小節標題下方，三語系同步加上：
     - `zh-Hant`：`:::tip[New in vX.Y.0]`
     - `en`：`:::tip[New in vX.Y.0]`
     - `ja-JP`：`:::tip[New in vX.Y.0]`
3. 進入再下一個世代時，先移除上一輪舊的 `pg-sidebar-new` / `pg-sidebar-updated`，只標記當次新版新增內容。

### C. 多國語言（`zh-Hant` / `en` / `ja-JP`）維護細節

- 所有 `.mdx` 的 `import ... from '../_snippets/*.go'` 保持原樣；`docs/site/scripts/sync-snippets.mjs` 會自動將 `_snippets` 同步至 `content/` 與各語系 `current/`。
- 跨頁面 anchor 連結在翻譯標題時，應將各語系連結指向該語系翻譯後標題的原生 slug（例如英文 `#1-prepare-demo-services`），避免使用未跳脫的 `{#...}`（在啟用 `future: { v4: true }` 的 MDX v3 嚴格模式下，未跳脫 `{#...}` 會被 acorn 當成 JS 表達式而報錯；若確需自訂 ID，必須寫成 `\{#custom-id}`）。
- 因 `trailingSlash: true`，跨目錄純路由連結須從當前頁面目錄計算相對路徑（或使用 `.md` 相對檔案連結，前提是兩端在同一個 locale 目錄下都存在）。
- 所有 Markdown fenced `go` 程式碼區塊中的 `github.com/pangolin-framework/pangolin/...` import 路徑必須對應真實存在的 Go package（發版前由 `scripts/check_docs_imports.py` 驗證）。
