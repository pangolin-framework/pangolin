# transport/http/webassets

將模組可選宣告 `Resources() (id string, fsys fs.FS, err error)` 依穩定拓撲順序與四層固定優先序合成分離且不可變的公開與模板兩個 `*kernel/vfs.Overlay`。僅依賴 `kernel/vfs` 與 Go 標準庫。

## 公開 API

- `Provider`：`Resources() (id string, fsys fs.FS, err error)`；`owner` 一律由宿主提供，`id` 限定 `^[a-z][a-z0-9-]*$`。
- `NewCollector()`：`Visit(ctx, owner, instance)`（直接相容 `kernel/runtime.RootVisitor`）、`Add(owner, id, fsys)`、`Build(opts...) (*Bundle, error)`（封存一次，之後拒絕追加）。
- `BuildOrdered(sources, opts...) (*Bundle, error)`：支援 `WithModuleOrder`、`WithTheme`（最多一層）、`WithHost`、`WithDevPublic`、`WithDevViews`、`WithDevPages`、`WithDevRoots`。
- `Bundle`：`Public() *vfs.Overlay`（`modules/{id}/...` 及站台根檔）、`Templates() *vfs.Overlay`（`Views/{id}/...`、`Pages/{id}/...`）、`ModuleIDs()`、`HasDevOverrides()`。
- `DevRootsConfig`（`PublicDir`、`ViewsDir`、`PagesDir`）：純值設定（附 `Clone()`、`Validate()`），可直接搭配 `kernel/options.Add[webassets.DevRootsConfig]`。
- `OpenDevRoots(cfg)`：檢查路徑不重複且經 symlink 解析後互不重疊，為各授權目錄分別建立獨立 `os.OpenRoot`；`PublicFS()`／`ViewsFS()`／`PagesFS()` 僅回傳 `fs.FS` 視圖，由 `Close()` 反序且冪等釋放全部句柄。

## 安全邊界與衝突檢查

在呼叫 `vfs.BuildOrdered` 前會**逐層走訪**每個來源，攔截被高層遮蔽的衝突：

- 重複 owner、重複/非法資源 ID、typed-nil `fs.FS`、非目錄資源根與大小寫變體根目錄（如 `views`、`Modules`）。
- 覆寫層對未宣告模組 ID 的 `modules/<x>`、`Views/<x>` 或 `Pages/<x>` 寫入（`ErrUnknownModuleOverride`）。
- 非一般檔案（symlink、socket 等）、同層重複項目、跨層檔案／目錄／祖先衝突與大小寫不敏感別名碰撞（`ErrPathConflict`）。
- `*Error` 僅攜帶分類、owner、layer、邏輯路徑與 cause，不將實體 OS 路徑回傳給用戶端。

## 驗證

```powershell
go test -count=1 -cover ./transport/http/webassets
```
