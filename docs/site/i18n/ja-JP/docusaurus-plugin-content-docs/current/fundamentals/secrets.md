---
title: "並べ替え可能な設定とマルチソース Secrets"
sidebar_label: "Secrets と Builder"
description: "panGOlin のデュアルモード起動設定（5 層 NewLoader と並べ替え可能な config.Builder）、参照専用 secrets マップファイル、純標準ライブラリ SecretStore、純 Go oskeyring を解説します。"
---

:::tip[New in v0.12.0]
本ページでは、デュアルモード設定、マルチソース Secrets、および `kernel/config/oskeyring`（追加の外部依存ゼロ・純 Go・CGO ゼロ）を紹介します。
:::

> **アーキテクチャ上の位置づけ**：`ローカル開発／コンテナマウント／環境変数` **`[ SecretStore と config.Builder で解決・検証 ]`** `→ 不変 config.Reader → モジュールの Start へ渡す`
>
> **前提知識**：先に **[アプリケーション設定（Configuration）](configuration.mdx)** で起動時設定と必須チェックの基本を確認してください。

---

## 1. 3 種類のシークレット／設定機構を使い分ける

panGOlin では、ライフサイクルの異なる機密情報・設定を別パッケージで管理します：

| 用途 | 推奨パッケージ | 説明 |
|---|---|---|
| **起動時の機密パラメータ**（DB パスワード、外部 API キー、OAuth Client Secret） | `kernel/config`（および `kernel/config/oskeyring`） | 起動前に解決・検証して読み取り専用の `config.Reader` へ封入（DB には保存しない） |
| **実行時の暗号化・署名鍵ローテーション**（HMAC・JWT・項目暗号化鍵のバージョン管理と失効） | [`security/keyring`](../security/keyring.md) | 複数バージョン鍵の共存・プライマリ切替・即時失効を管理 |
| **マルチテナント／ユーザー別の動的設定**（任意で `Encrypted: true` 保存） | [`platform/settings`](../platform/settings.mdx) | 実行時にテナント／ユーザー単位で階層上書きする DB 保存型設定 |

---

## 2. デュアルモードの起動時設定優先順位

`kernel/config` は後方互換の固定 5 層モデルを維持しつつ、ASP.NET Core の `IConfigurationBuilder` に倣った並べ替え可能モデルを追加しています：

### モード A：固定 5 層 `config.NewLoader(rules)`

ソース構成がシンプルで優先順位を固定したいサービスに適しています（左から低→高）：

```text
defaults < file < secrets < environment < cli
```

`config.SecretSource` または `config.SecretFileSource` の既定名は `"secrets"` となり、`file` の上・`environment` の下に配置されます。

### モード B：並べ替え可能な `config.Builder`（last-in wins）

環境に応じて**複数の JSON ファイル、シークレットソース、環境変数、マウントディレクトリを自由に並べ替えたい**場合は `config.NewBuilder(rules...)` を使用します。**後から追加（大きいインデックス）した Provider が先の Provider を上書きします**：

- 主なメソッド：`Add`、`AddSource`、`AddRules`、`Insert`、`Remove`、`Clear`、`Sources`、`SetCaseInsensitive`、`Clone`、`Build`。
- 組み込み Provider：`StaticProvider`、`SourceToProvider`、`JSONBytesProvider`、`JSONFileProvider`、`EnvProvider`、`EnvSliceProvider`、`KeyPerFileProvider`、`SecretProvider`、`SecretFileProvider`。
- 大文字小文字の区別：既定では区別します（`NewLoader` と互換）。`SetCaseInsensitive(true)` を呼ぶと ASP.NET Core と同じく大文字小文字を区別しないマージ・検索に切り替わります。
- `SetCaseInsensitive(true)` の場合、同じプロバイダーが `Host` と `HOST` の両方を返すと、`Build` は `ErrInvalidSource` を返します。異なるプロバイダー間では後から追加した値が優先されます。既定では大文字と小文字を区別します。

代表的な配置パターン：

- **ローカル開発**：`JSONFileProvider("appsettings.json")` → `JSONFileProvider("appsettings.dev.json", optional)` → `SecretFileProvider("appsettings.secrets.json", router)` → `EnvProvider(...)`
- **本番コンテナ**：`JSONFileProvider("appsettings.json")` → `EnvProvider(...)` → `KeyPerFileProvider("/run/secrets", optional)`（または `DirStore` 併用の `SecretFileProvider`）。マウント済みシークレットファイルが一般の環境変数を上書きできます

### ホストへの接続

- `app.WithConfigBuilder(b)` または `runtime.Options{ConfigBuilder: b}` で接続します。
- 従来の `app.Sources(...)`／`sources` とは**排他**で、併用できません。
- モジュールの `SetDefault`（および `app` 組み込みのカーネル既定値）は常にインデックス 0（呼び出し側 Provider の最下層）へ挿入され、DI 封入および `Start` の前に必ず `config.StartupRules()` が検証されます。

---

## 3. 参照専用マッピングファイル（`appsettings.secrets.json`）

**「設定キー → シークレット参照名」のみを記録し平文パスワードを含まない** JSON/JSONC ファイルであれば、安全に Git へコミットできます：

```jsonc
{
  // ネストされたオブジェクトは Separator（既定 ":"）で平坦化されます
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

### 解析・検証ルール（`ParseSecretMapJSON`／`ParseSecretMapJSONFile`）

- 標準 JSON と JSONC コメント（`//`、`/* */`）に対応します。
- ネストオブジェクトや配列インデックスは `SecretMapOptions.Separator`（既定 `":"`）で連結されます（例：`database:password`）。
- **厳格な拒否条件**：非文字列の葉ノード、空／空白のみの参照、空オブジェクト／空配列、ネスト深さ 64 超、重複キー（`config.ErrSecretInvalidMap` または `config.ErrDuplicateKey` を返し、値自体はエラー文字列に出力しません）。

### シークレット未登録時の挙動（`MissingSecretBehavior`）

| 設定値 | `ErrSecretNotFound` 発生時 | バックエンド障害（その他エラー）発生時 |
|---|---|---|
| `config.MissingSecretSkip`（既定） | 当該キーをスキップし、下位レイヤーの値を維持 | **即座に fail-closed（`ErrSecretBackend`）** |
| `config.MissingSecretFail` | 即座に起動を中断してエラーを返す | **即座に fail-closed（`ErrSecretBackend`）** |

1 回の読み込み内で複数キーが同じ参照名を指す場合、`SecretStore` への問い合わせは自動で 1 回に重複排除されます。

---

## 4. 組み込み依存ゼロ `SecretStore` と `kernel/config/oskeyring`

すべての組み込みストアは外部依存ゼロであり、`kernel/config/oskeyring` も純 Go・CGO ゼロです：

| ストア | コンストラクタ | 用途・セキュリティ・プラットフォーム特性 |
|---|---|---|
| `config.MapStore` | `config.NewMapStore(initial)` | スレッドセーフなインメモリストア（テスト・合成用） |
| `config.ChainStore` | `config.NewChainStore(stores...)` | 順にストアを検索。**`config.ErrSecretNotFound` の場合のみ次へ進み**、それ以外のエラーは即 fail-closed |
| `config.RouterStore` | `config.NewRouterStore(routes, defaultStore)` | RFC 3986 `scheme://ref` で各ストアへ振り分け。scheme なし参照は任意の `defaultStore` へ委譲し、未知の scheme は `config.ErrSecretUnknownScheme` を返す |
| `config.DirStore` | `config.NewDirStore(dir, opts)` | `os.OpenRoot` で Docker／K8s マウントディレクトリを読み取り。`..` や外向きシンボリックリンクを遮断し、ルート内 K8s projected symlink は許可。既定で末尾 `\r\n`／`\n` を 1 つ除去、上限 64 KiB（`KeyPerFileProvider` も同様） |
| `config.UserSecretsStore` | `config.NewUserSecretsStore(opts)` | クロスプラットフォームの `<os.UserConfigDir>/pangolin/secrets/<service>/secrets.json`（権限 `0600`・アトミック置換・シンボリックリンクと破損 JSON を拒否） |
| `oskeyring.Store` | `oskeyring.New(opts)` | OS 標準の資格情報マネージャー：<br/>• **Windows**：`advapi32.dll` Credential Manager（上限 `oskeyring.WindowsMaxSecretBytes = 2560` bytes、超過時は `oskeyring.ErrSecretTooLarge`）<br/>• **macOS**：`/usr/bin/security -i` の stdin バッチと `-X <hex>`（平文は argv を通過しない）<br/>• **Linux**：`secret-tool`（Freedesktop Secret Service D-Bus）。GUI・D-Bus のないサーバーや CI では `oskeyring.ErrUnavailable` で fail-closed となるため、`UserSecretsStore`・`DirStore`・`EnvProvider` を使用してください |

### クラウド Secret Manager（Vault／AWS／GCP）との連携

1 メソッドだけの `config.SecretStore` インターフェースを実装（未登録時は `config.ErrSecretNotFound` を返す）し、`config.NewRouterStore` に `"vault"`・`"aws"`・`"gcp"` などの scheme として登録するだけです：

```go
type SecretStore interface {
	Get(ctx context.Context, ref string) (string, error)
}
```

---

## 5. コンパイル検証済み完全サンプル

### サンプル 1：マルチソース `RouterStore` + `ChainStore` + `config.Builder` + `app.WithConfigBuilder`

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

### サンプル 2：固定 5 層 `config.NewLoader` と `config.SecretSource`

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

## 6. よくある落とし穴とセキュリティチェックリスト

- **平文シークレットをコードやログに残さない**：本番資格情報は `SetDefault`、サンプル設定、Git、構造化ログ、CLI 引数に決して含めないでください。
- **「未登録」と「障害」を区別する**：`ChainStore` のフォールバックや `MissingSecretSkip` が動くのは `config.ErrSecretNotFound` の場合のみです。権限エラー・JSON 破損・キーリング障害は必ず fail-closed で停止します。
- **Windows `oskeyring` の 2560 bytes 上限**：長大な TLS 証明書やサービスアカウント JSON は `UserSecretsStore` または `DirStore` を使用してください。
- **ヘッドレス Linux とコンテナ環境**：D-Bus Secret Service がない環境では `oskeyring` が `oskeyring.ErrUnavailable` を返します。本番では `/run/secrets`＋`DirStore`／`KeyPerFileProvider`、CI では `UserSecretsStore` や環境変数を使ってください。
- **`app.Sources` と `app.WithConfigBuilder` を併用しない**：両者は排他であり、同時指定すると起動時にエラーとなります。

## 次のステップ

- CLI でローカルシークレットを安全に管理する：**[ローカル開発シークレット：`pangolin secrets`](../reference/cli-secrets.md)**。
- 起動時設定と必須検証の基本を見直す：**[アプリケーション設定（Configuration）](configuration.mdx)**。
- 実行時の暗号化・署名鍵ローテーションを学ぶ：**[Keyring（鍵ローテーション）](../security/keyring.md)**。
