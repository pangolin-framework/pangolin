# OS Keyring (`kernel/config/oskeyring`)

純 Go、零外部依賴、零 CGO 的原生作業系統憑證管理員 `SecretStore`，實作 `config.SecretStore`、`config.MutableSecretStore` 與 `config.ListableSecretStore`。

## 公開 API

```go
store, err := oskeyring.New(oskeyring.Options{Service: "my-app"})
// 可直接傳入 config.SecretSource / config.SecretFileProvider / config.RouterStore / config.ChainStore
```

- `WindowsMaxSecretBytes = 2560`：Windows Credential Manager 單筆憑證上限；超過回傳 `ErrSecretTooLarge`。
- `ErrUnavailable`：OS 金鑰庫無法使用（未安裝工具、缺少 D-Bus Session、或非支援平台）。
- `ErrInvalidInput`：`Service`／`ref` 為空白、含控制字元或傳入 `nil` context。
- `Get` 查無項目時回傳 `config.ErrSecretNotFound`；所有錯誤訊息皆不含密鑰值。

## 各平台實作與限制

| 平台 | 後端機制 | 安全性與限制 |
|---|---|---|
| **Windows** | `syscall.NewLazyDLL("advapi32.dll")`（`CredReadW` / `CredWriteW` / `CredDeleteW` / `CredEnumerateW` / `CredFree`） | 目標名稱採百分號跳脫避免萬用字元碰撞；單筆上限 **2560 bytes** |
| **macOS** | `/usr/bin/security -i`（stdin 批次模式＋`-X <hex>`）、`find-generic-password -w`、`delete-generic-password`、`dump-keychain` | 寫入時密碼走 stdin，不出現在 `ps`/argv；`List` 不帶 `-d` 僅讀 metadata，不觸發密碼解鎖提示 |
| **Linux** | `secret-tool`（`libsecret-tools`） | 寫入時密碼走 stdin；需要 `gnome-keyring`／KWallet 與 D-Bus session。無頭容器／CI 若不可用會回傳 `ErrUnavailable`，請改用 `config.UserSecretsStore` 或 `config.DirStore` |
| **其他平台** | fail-closed `unavailableBackend` | 回傳 `ErrUnavailable` |

## 驗證

`go test ./kernel/config/oskeyring`（透過可注入 `winCredOps`／`cmdRunner` 與跨平台 `parsers.go` 測試覆蓋，不依賴測試機真實鑰匙圈）。
