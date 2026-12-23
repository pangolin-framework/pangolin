# transport/http/staticfiles

純標準庫、獨立可選的靜態檔 HTTP Middleware（回傳 `func(http.Handler) http.Handler`）。可直接掛入原生 `net/http` 或 `transport/http.Application`，不需模組、DI、UOW、SPA 或路由器。

## 公開 API 與 Options 整合

- `New(cfg Config) (func(http.Handler) http.Handler, error)`：`FS` 必填；`Prefix` 空值預設 `"/"`（邊界嚴格，`/s/` 不匹配 `/s2/`）。
- `Settings`（純值 struct，附 `DefaultSettings()`、`Clone()`、`Validate()`、`Config(fsys)`）：可直接搭配 `kernel/options.Add[staticfiles.Settings]` 管理啟動設定。
- `Config` 另支援 `IsImmutableAsset(relPath)` 與 `SelectRepresentation(r, relPath)`（由宿主選擇已存在的預壓縮版本，分開 ETag 並自動合併 `Vary: Accept-Encoding`）。

## 行為與安全不變量

- **未命中即原樣轉交 `next` 一次**：非 `GET`/`HEAD`、不匹配前綴、裸前綴、目錄、確定缺檔皆不讀檔、不寫標頭、不改路徑。
- **嚴格候選路徑檢查**：於 `ServeMux` 清理前檢查 `EscapedPath()` 與 `URL.Path`，拒絕 `%2f`/`%5c`/`%00`/`%2e`/`%25`、反斜線、NUL、`:`、隱藏檔、尾隨點／空白、Windows 保留裝置名（`CON`、`PRN`、`AUX`、`NUL`、`COM0–9`、`LPT0–9`）；非法、越界、權限拒絕與特殊檔安全回 `404` 不交給 `next`。
- **快取、Go 1.27 `416` 標頭保護與開發模式**：預設 `no-cache`、`X-Content-Type-Options: nosniff`；若外層已設 `Cache-Control: no-store`（如 `AdminSecurityHeadersConfig`），會透過 `preserveStrictCacheWriter` 保留該標頭，防止 Go 1.27 `http.ServeContent` 於 `416` 移除。`DevMode: true` 強制停用 immutable 快取與 ETag 快取。
- **有界讀取與可 Seek 大檔**：可變／開發／不可 Seek 來源受 `MaxFileBytes`（預設 10 MiB）有界讀取；`Immutable && !DevMode` 且可 Seek 的檔案串流計算並快取強 SHA-256 ETag（`contentEncoding` 區隔），支援 `206`/`416` 大檔範圍請求。

## 驗證

```powershell
go test -count=1 -cover ./transport/http/staticfiles
go test -run=^$ -fuzz=^FuzzStaticFilesPath$ -fuzztime=2s ./transport/http/staticfiles
```
