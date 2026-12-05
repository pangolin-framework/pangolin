# 參與貢獻（Contributing to panGOlin Framework）

感謝你對 **panGOlin Framework** 的興趣與支持！不論是回報問題、改善多語系文件、補強測試或提交功能 PR，我們都非常歡迎（問題討論與 PR 亦歡迎使用繁體中文、English 或日本語）。

## 開始之前

1. 先閱讀 [開發與驗證指南](docs/guides/development.md) 與 [倉庫目錄指南](docs/guides/repository-layout.md)。
2. 設計與正式契約以 [實作規範書](design/panGOlin-framework_實作規範書.md) 為準；重大架構變更建議先於 [GitHub Discussions](https://github.com/pangolin-framework/pangolin/discussions) 開啟討論。
3. 開發原則：
   - 保持顯式依賴注入與 `context.Context`／`kernel/ambient` 傳遞，避免全域狀態或反射魔術。
   - 資料庫相關模組須遵守「設定驅動跨資料庫部署原則」，並實際通過 PostgreSQL／MySQL／SQLite 整合測試。
   - 跨選用模組整合應置於獨立橋接套件，維持各選用模組零直接耦合（由 `tools/archguard` 檢查）。

## 本地驗證流程（送出 PR 前必跑）

送出 PR 前，請先於本地執行驗證，避免將 GitHub Actions 當作除錯環境：

```bash
# 一般程式／測試改動（本機 + Linux ext4 Docker 容器）
python scripts/local_ci.py --mode fast

# 文件站或範例改動
python scripts/local_ci.py --mode docs

# 涉及資料庫／Broker／併發與覆蓋率改動（真實 PostgreSQL / MySQL / SQLite + -race）
python scripts/local_ci.py --mode ci
```

## 授權聲明

本專案採用 [Apache License, Version 2.0](LICENSE)。送出 Pull Request 即表示你同意將貢獻內容以相同授權條款釋出。
