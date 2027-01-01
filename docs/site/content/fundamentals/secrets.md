---
title: "可重排組態與多來源密鑰（Secrets）"
sidebar_label: "密鑰與 Builder"
description: "掌握 panGOlin 雙模式啟動組態（五層 NewLoader 與可重排 config.Builder）、只含參照的 secrets 映射檔、五種純標準庫 SecretStore 與純 Go oskeyring。"
---

:::tip[New in v0.12.0]
本頁介紹雙模式組態、多來源 Secrets 與 `kernel/config/oskeyring` 能力（零新增外部依賴、純 Go 無 CGO）。
:::

> **你在架構中的位置**：`開發者本機／容器掛載／環境變數` **`[ 經 SecretStore 與 config.Builder 解析驗證 ]`** `→ 不可變 config.Reader → 交給模組 Start 使用`
>
> **前置建議**：先閱讀 **[應用設定（Configuration）](configuration.mdx)**，了解啟動組態與必填驗證的基本觀念。

---

## 1. 先分清三種「密鑰／設定」機制

在 panGOlin 中，不同生命週期的機密資料各自有對應套件，請勿混用：

| 需求 | 推薦套件 | 說明 |
|---|---|---|
| **啟動期機密參數**（資料庫密碼、第三方 API Key、OAuth Client Secret） | `kernel/config`（與 `kernel/config/oskeyring`） | 程序啟動前解析並驗證，封存為只讀 `config.Reader`，不寫進資料庫 |
| **執行期加解密／簽章金鑰輪替**（HMAC、JWT、欄位加密金鑰版本與撤銷） | [`security/keyring`](../security/keyring.md) | 支援多版本金鑰並存、主金鑰輪替與即時撤銷 |
| **多租戶／使用者動態偏好設定**（可勾選 `Encrypted: true` 儲存） | [`platform/settings`](../platform/settings.mdx) | 執行期按租戶／使用者分層覆寫的產品設定，存於資料庫 |

---

## 2. 雙模式啟動組態優先序

`kernel/config` 保留向後相容的固定五層模式，同時新增比照 ASP.NET Core `IConfigurationBuilder` 的可重排模式：

### 模式 A：固定五層 `config.NewLoader(rules)`

適合組態來源單純、希望鎖死優先序的服務。五層由低到高依序為：

```text
defaults < file < secrets < environment < cli
```

透過 `config.SecretSource` 或 `config.SecretFileSource` 載入的來源預設名稱即為 `"secrets"`，會自動落在 `file` 之上、`environment` 之下。

### 模式 B：可重排 `config.Builder`（last-in wins）

當你需要**依環境自由排列多個 JSON 檔、Secret 來源、環境變數與容器掛載目錄**時，使用 `config.NewBuilder(rules...)`。**越晚加入（index 越大）的 Provider 覆寫越早的 Provider**：

- 常用方法：`Add`、`AddSource`、`AddRules`、`Insert`、`Remove`、`Clear`、`Sources`、`SetCaseInsensitive`、`Clone`、`Build`。
- 內建 Provider：`StaticProvider`、`SourceToProvider`、`JSONBytesProvider`、`JSONFileProvider`、`EnvProvider`、`EnvSliceProvider`、`KeyPerFileProvider`、`SecretProvider`、`SecretFileProvider`。
- 大小寫比對：預設區分大小寫（與 `NewLoader` 一致）；呼叫 `SetCaseInsensitive(true)` 可切換為不分大小寫合併與查詢（比照 ASP.NET Core）。
- 使用 `SetCaseInsensitive(true)` 時，若同一個 provider 同時回傳 `Host` 與 `HOST`，`Build` 會回傳 `ErrInvalidSource`。不同 provider 之間仍由後加入的值覆寫先前的值。預設區分大小寫。

不同環境的典型排列方式：

- **本機開發**：`JSONFileProvider("appsettings.json")` → `JSONFileProvider("appsettings.dev.json", optional)` → `SecretFileProvider("appsettings.secrets.json", router)` → `EnvProvider(...)`
- **正式容器部署**：`JSONFileProvider("appsettings.json")` → `EnvProvider(...)` → `KeyPerFileProvider("/run/secrets", optional)`（或搭配 `DirStore` 的 `SecretFileProvider`），讓掛載的密鑰檔能覆寫一般環境變數

### 接入應用宿主

- `app.WithConfigBuilder(b)` 或 `runtime.Options{ConfigBuilder: b}` 可將 `Builder` 接進宿主。
- `Builder` 與既有 `app.Sources(...)`／`sources` **互斥**，不可同時傳入。
- 宿主會固定將模組 `SetDefault`（以及 `app` 內建核心預設值）插在 index 0（所有呼叫端 Provider 的最底層），並在 DI 封存與 `Start` 前強制執行 `config.StartupRules()`。

---

## 3. 只含參照的映射檔（`appsettings.secrets.json`）

在團隊協作時，可以把一份**只紀錄「設定鍵 → 密鑰參照名稱」、絕不含任何明文密碼**的 JSON/JSONC 檔案安心提交進 Git：

```jsonc
{
  // 巢狀物件會以 Separator（預設 ":"）攤平
  "database": {
    "password": "file://db_password"
  },
  "oauth": {
    "client_secret": "keyring://oauth/client_secret"
  },
  "stripe": {
    "api_key": "user://stripe_key"
  }
}
```

### 解析與驗證規則（`ParseSecretMapJSON`／`ParseSecretMapJSONFile`）

- 支援標準 JSON 與 JSONC 註解（`//`、`/* */`）。
- 巢狀物件與陣列索引會以 `SecretMapOptions.Separator`（預設 `":"`）串接（例如 `database:password`）。
- **嚴格拒絕**：非字串葉節點、空字串或純空白參照、空物件／空陣列、巢狀深度超過 64、以及重複鍵（回傳 `config.ErrSecretInvalidMap` 或 `config.ErrDuplicateKey`，錯誤訊息絕不含葉節點值）。

### 找不到密鑰時的行為（`MissingSecretBehavior`）

| 選項 | 遇到 `ErrSecretNotFound` | 遇到後端故障（非 `ErrSecretNotFound`） |
|---|---|---|
| `config.MissingSecretSkip`（預設） | 略過該鍵，保留較早層級的值 | **立即 fail-closed 並回傳 `ErrSecretBackend`** |
| `config.MissingSecretFail` | 立即中止啟動並回傳錯誤 | **立即 fail-closed 並回傳 `ErrSecretBackend`** |

同一份映射中若有多個設定鍵指向同一個參照名稱，單次載入內只會向 `SecretStore` 查詢一次（自動去重）。

---

## 4. 內建零依賴 `SecretStore` 與 `kernel/config/oskeyring`

所有內建 Store 皆零外部依賴，且 `kernel/config/oskeyring` 為純 Go、零 CGO：

| Store | 建構函式 | 用途與安全／平台特性 |
|---|---|---|
| `config.MapStore` | `config.NewMapStore(initial)` | 執行緒安全的記憶體 Store，適合測試與組合 |
| `config.ChainStore` | `config.NewChainStore(stores...)` | 依序查詢多個 Store；**僅在 `config.ErrSecretNotFound` 時才往後退**，任何其他錯誤立即 fail-closed |
| `config.RouterStore` | `config.NewRouterStore(routes, defaultStore)` | 依 RFC 3986 `scheme://ref` 分流至對應 Store，無 scheme 的參照交給選配 `defaultStore`；未知 scheme 回傳 `config.ErrSecretUnknownScheme` |
| `config.DirStore` | `config.NewDirStore(dir, opts)` | 以 `os.OpenRoot` 讀取 Docker／K8s 掛載密鑰目錄：阻擋 `..` 與逃逸符號連結，支援目錄內的 K8s projected symlink，預設去除單個結尾 `\r\n`／`\n`，預設單檔上限 64 KiB（`KeyPerFileProvider` 採用相同防護） |
| `config.UserSecretsStore` | `config.NewUserSecretsStore(opts)` | 跨平台使用者設定目錄 `<os.UserConfigDir>/pangolin/secrets/<service>/secrets.json`（權限 `0600`、原子暫存檔替換、拒絕符號連結與損毀 JSON） |
| `oskeyring.Store` | `oskeyring.New(opts)` | 作業系統原生憑證管理員：<br/>• **Windows**：`advapi32.dll` Credential Manager（單筆上限 `oskeyring.WindowsMaxSecretBytes = 2560` bytes，超過回傳 `oskeyring.ErrSecretTooLarge`）<br/>• **macOS**：`/usr/bin/security -i` stdin 批次模式搭配 `-X <hex>`（明文絕不經過 argv）<br/>• **Linux**：`secret-tool`（Freedesktop Secret Service D-Bus）；無桌面／無 D-Bus 的容器或 CI 會 fail-closed 回傳 `oskeyring.ErrUnavailable`，請改用 `UserSecretsStore`、`DirStore` 或 `EnvProvider` |

### 接入雲端 Secret Manager（Vault／AWS／GCP）

只需實作單一方法的 `config.SecretStore` 介面（不存在時回傳 `config.ErrSecretNotFound`），即可在 `config.NewRouterStore` 註冊自訂 scheme（例如 `"vault"`、`"aws"`、`"gcp"`）：

```go
type SecretStore interface {
	Get(ctx context.Context, ref string) (string, error)
}
```

---

## 5. 完整可編譯範例

### 範例 1：多來源 `RouterStore` + `ChainStore` + `config.Builder` + `app.WithConfigBuilder`

```go
package example

import (
	"context"

	"github.com/pangolin-framework/pangolin/kernel/app"
	"github.com/pangolin-framework/pangolin/kernel/config"
	"github.com/pangolin-framework/pangolin/kernel/config/oskeyring"
)

func RunWithBuilder(ctx context.Context, root any) error {
	userStore, err := config.NewUserSecretsStore(config.UserSecretsOptions{Service: "bookstore"})
	if err != nil {
		return err
	}
	keyringStore, err := oskeyring.New(oskeyring.Options{Service: "bookstore"})
	if err != nil {
		return err
	}
	dirStore, err := config.NewDirStore("/run/secrets", config.DirStoreOptions{Optional: true})
	if err != nil {
		return err
	}
	fallbackChain, err := config.NewChainStore(userStore, keyringStore)
	if err != nil {
		return err
	}
	router, err := config.NewRouterStore(map[string]config.SecretStore{
		"file":    dirStore,
		"user":    userStore,
		"keyring": keyringStore,
	}, fallbackChain)
	if err != nil {
		return err
	}

	b := config.NewBuilder(config.Rule{Key: "database:password", Required: true}).
		SetCaseInsensitive(true).
		Add(
			config.JSONFileProvider("appsettings.json", true, config.JSONOptions{}),
			config.SecretFileProvider("appsettings.secrets.json", router, config.SecretProviderOptions{
				OptionalFile:    true,
				MissingBehavior: config.MissingSecretSkip,
			}),
			config.EnvProvider(config.EnvOptions{
				Prefix: "APP_",
				Style:  config.EnvStyleDotNet,
			}),
			config.KeyPerFileProvider("/run/secrets", config.KeyPerFileOptions{Optional: true}),
		)

	return app.Run(ctx, root, app.WithConfigBuilder(b))
}
```

### 範例 2：固定五層 `config.NewLoader` 搭配 `config.SecretSource`

```go
package example

import (
	"context"

	"github.com/pangolin-framework/pangolin/kernel/config"
)

func LoadWithFiveLayers(ctx context.Context) (config.Reader, error) {
	store, err := config.NewUserSecretsStore(config.UserSecretsOptions{Service: "bookstore"})
	if err != nil {
		return nil, err
	}
	secretsSrc, err := config.SecretSource(
		ctx,
		map[string]string{"db.password": "db_password"},
		store,
		config.SecretProviderOptions{MissingBehavior: config.MissingSecretFail},
	)
	if err != nil {
		return nil, err
	}
	loader := config.NewLoader([]config.Rule{
		{Key: "app.name", Required: true},
		{Key: "db.password", Required: true},
	})
	return loader.Load([]config.Source{
		{Name: "defaults", Values: map[string]string{"app.name": "Bookstore"}},
		{Name: "file", Values: map[string]string{"app.name": "Bookstore Local"}},
		secretsSrc,
		{Name: "environment", Values: map[string]string{}},
		{Name: "cli", Values: map[string]string{}},
	})
}
```

---

## 6. 常見陷阱與安全檢查清單

- **禁止明文入庫與入 log**：不要把正式密碼寫進 `SetDefault`、設定檔範例、Git、結構化日誌或命令列參數。
- **區分「不存在」與「後端故障」**：只有 `config.ErrSecretNotFound` 代表鍵缺失（`ChainStore` 才會往後找、`MissingSecretSkip` 才會略過）；權限不足、檔案損毀或 D-Bus 中斷一律 fail-closed，避免靜默退回空值或舊密碼。
- **Windows `oskeyring` 2560 bytes 上限**：較長的 TLS 憑證或服務帳戶 JSON 請改用 `UserSecretsStore` 或 `DirStore`。
- **Linux 無桌面環境與容器**：沒有 D-Bus Secret Service 時 `oskeyring` 會回傳 `oskeyring.ErrUnavailable`；請在容器改掛 `/run/secrets` 搭配 `DirStore`／`KeyPerFileProvider`，或在 CI 使用 `UserSecretsStore`／環境變數。
- **不要混用 `app.Sources` 與 `app.WithConfigBuilder`**：兩者互斥，同時傳入會直接回傳錯誤拒絕啟動。

## 下一步

- 使用命令列安全管理本機密鑰：**[本機開發密鑰：`pangolin secrets`](../reference/cli-secrets.md)**。
- 回顧基礎啟動組態與驗證規則：**[應用設定（Configuration）](configuration.mdx)**。
- 了解執行期加密與簽章金鑰輪替：**[Keyring（金鑰輪替）](../security/keyring.md)**。
