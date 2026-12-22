# tests/integration/webresources

驗證模組化 Web 資源、靜態檔、隔離模板、HTML Endpoint、MVC 與 Pages 在真實 SQLite（`MaxOpen: 1`）、`persistence/uow`、真實 `persistence/idempotency`、`application.Runner`、`kernel/options`、`kernel/app`（`WithRootVisitor`）、`transport/http.Application`（`BindService`、群組安全標頭）、`VersionedRouter`、`SPAHandler`、`ServerParticipant` 停機排空與 CLI 腳手架兩組 Profile 下的整合行為。

## 測試範圍

- `TestFullStackWebResourcesMVCPagesSQLite`：單次走訪收集、四層覆寫與刪檔回復、`ReplaceContract` 與非直接相依拒絕、私有模板不可經靜態或 SPA 下載、API／健康／OIDC 探索／SPA 共存、32 併發寫入 SQLite + 真實 `idempotency.Store` 重播／409 衝突／撤權 403 阻擋、停機 `503 SERVICE_DRAINING` 與 `Retry-After: 1`。
- `TestStandaloneOptInMatrix`：純 API、純靜態檔、純模板、純 Pages、純 MVC 五種獨立選配組裝。
- `TestGeneratedScaffoldCompatibility`：產生 `tenant-only` 與 `organization-enabled` 兩個專案，驗證 Ready 視窗封口並實際執行 `go build ./...` 與 `go test -count=1 ./...`。

## 驗證

```powershell
go test -count=1 ./tests/integration/webresources
```
