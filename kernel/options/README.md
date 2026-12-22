# kernel/options

選配的 Root 強型別啟動設定套件，僅依賴 `kernel/module`、`kernel/config` 與 Go 標準庫。

## 責任與公開 API

- `Add[T](b module.RootBuilder, spec Spec[T]) error`：於模組 hook 有效期內註冊模組私有的 Singleton `Options[T]`，並在 `kernel/runtime.StartRoot` 的 `readerWithDefaults` 成功後、`comp.seal` 之前完成一次綁定、驗證與深拷貝封存。
- `Spec[T]`：包含必填的 `Defaults`、`Bind`、`Validate`、`Clone` 與選配的 `Configure []Configure[T]`（綁定前委派）。
- `Options[T].Value() T`：每次回傳經 `Clone` 隔離的獨立副本；未初始化時回傳 `T` 的零值。
- `NewStatic[T](value T, clone func(T) T) (Options[T], error)`：從已驗證值建立不可變靜態 `Options[T]`。
- 安全錯誤與分類：`ErrInvalidSpec`、`ErrUnsupportedBuilder`、`ErrConfigure`、`ErrBind`、`ErrValidate`、`ErrFreeze`、`ErrNotMaterialized`、`Stage`、`Error` 與 `FieldError`（`NewFieldError(field, code)`）。僅保留分類、owner、型別、階段與受控欄位／代碼，不洩漏原值、任意解析錯誤或 panic payload。

## 優先序與契約

1. `Defaults()`（經 `Clone`）
2. `Configure` 委派依序套用，結束後再 `Clone` 防止保留 `*T` 引用汙染
3. `Bind(reader, &v)` 僅綁定 `config.Reader` 既有鍵（`SetDefault < defaults < file < environment < cli`）
4. `Validate(clone)` 對獨立副本驗證
5. `Clone` 封存並於每次 `Value()` 複製

預設註冊為模組私有 Singleton，不自動雙註冊裸 `T`。跨模組解析須由 owner 顯式 `Export` 且消費方宣告直接相依。

## 首版排除與回退

- 排除綁定後通用 `PostConfigure` 寫入、新的 `Named` Options API（沿用 `di.NewKey` 或獨立型別）、每請求 `Snapshot` 重綁與熱更新 `Monitor`（動態與租戶設定請使用 `platform/settings`／`platform/features`）。
- 回退：移除 `options.Add` 與消費端轉接，恢復原 `Config` 與來源映射後重建 Host；無 schema 遷移或資料回填。

## 驗證

```powershell
go test -count=1 ./kernel/options
```
