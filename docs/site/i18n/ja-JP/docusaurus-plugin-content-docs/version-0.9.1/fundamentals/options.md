---
title: 型付き起動オプション（Options）
sidebar_label: 型付き Options
description: kernel/options を使って Root モジュール向けの型付き・不変かつ安全な診断エラーを備えた起動オプションを宣言し、kernel/config や platform/settings との役割分担を理解します。
---

:::tip[New in v0.9.0]
`kernel/options` は **v0.9.0** で追加された純粋なオプトイン起動オプション層です。Go 標準ライブラリ、`kernel/module`、`kernel/config` のみに依存します。既存モジュールの移行は不要で、`Host.Start`・`config.Reader`・`app.Run` の公開 API は変更されません。
:::

## 1. `kernel/config`・`platform/settings` との役割分担

| レイヤー | 責務 | ライフサイクル |
|---|---|---|
| [`kernel/config`](configuration.mdx) | 階層化されたキー・値ソース（`defaults < file < environment < cli`）を読み込み検証する | 起動時に一度読み込み、読み取り専用の `config.Reader` へ変換 |
| **`kernel/options`（本ページ）** | `config.Reader` をモジュール専用の型付きスナップショット `Options[T]` にバインドし、事前委譲・検証・クローン分離を提供する | `StartRoot` 内で一度実体化し、非公開 Singleton として凍結 |
| [`platform/settings`](../platform/settings.mdx) | マルチテナント／ユーザーの動的な設定やプリファレンス | 実行時にテナント／ユーザー単位で上書き・更新可能 |

## 2. `StartRoot` 内の実行タイミングと優先順位

[Root 起動フロー](application-startup.mdx) では、`StartRoot` は次の順序で進行します：

`PreConfigure → Configure → PostConfigure → readerWithDefaults → Options 実体化 → Seal → StartupChecks → Start → Ready`

`options.Add` で登録したコールバックは、`readerWithDefaults` 成功後かつ `comp.seal` 前に登録順で同期的に一度だけ実行されます。型 `T` の最終値は次の固定優先順位に従います：

`Defaults() < Configure 委譲（スライス順） < SetDefault < defaults < file < environment < cli`

実体化中にエラーや panic が発生すると `StartRoot` は中断され、`Start` や `Ready` には進みません。

## 3. 完全な例：`Options[T]` の登録と利用

次の例では、Root モジュールの `Configure` 内で型付き `Options[Config]` を登録し、同一モジュール内の Singleton に [DI](dependency-injection.mdx) で読み取り専用アクセサ `options.Options[Config]` を注入します：

```go
package example

import (
	"slices"
	"strconv"

	"github.com/pangolin-framework/pangolin/kernel/config"
	"github.com/pangolin-framework/pangolin/kernel/module"
	"github.com/pangolin-framework/pangolin/kernel/options"
)

type Config struct {
	Limit int
	Tags  []string
}

func cloneConfig(v Config) Config {
	v.Tags = slices.Clone(v.Tags)
	return v
}

type Module struct {
	ConfigureDefaults []options.Configure[Config]
}

type Service struct {
	opts options.Options[Config]
}

func (s *Service) Limit() int {
	return s.opts.Value().Limit
}

func (m *Module) Configure(b module.RootBuilder) error {
	if err := options.Add(b, options.Spec[Config]{
		Defaults: func() Config {
			return Config{Limit: 10, Tags: []string{"default"}}
		},
		Configure: m.ConfigureDefaults,
		Bind: func(r config.Reader, v *Config) error {
			if raw, ok := r.Lookup("quota.limit"); ok {
				n, err := strconv.Atoi(raw)
				if err != nil {
					return options.NewFieldError("quota.limit", "invalid_int")
				}
				v.Limit = n
			}
			return nil
		},
		Validate: func(v Config) error {
			if v.Limit < 1 {
				return options.NewFieldError("quota.limit", "non_positive")
			}
			return nil
		},
		Clone: cloneConfig,
	}); err != nil {
		return err
	}
	return module.AddSingleton(b.Services(), func(opts options.Options[Config]) *Service {
		return &Service{opts: opts}
	})
}
```

テストや DI を使わない単体利用では、`options.NewStatic(value, clone)` で凍結スナップショットを作成できます。

## 4. 分離保証と可視性

- **必須 `Clone` による分離**：`Defaults()` 後、全 `Configure` 委譲後、`Validate` 呼び出し時、スナップショット凍結時、および **`opts.Value()` の毎回の呼び出し時** に `Spec.Clone` を実行し、保持されたポインタやスライス／マップによる凍結状態の汚染を防ぎます。
- **既定で非公開 Singleton**：`options.Add[T]` はモジュール非公開の Singleton `options.Options[T]` のみを登録し、生の `T` は登録しません。他モジュールと共有する場合は、owner での明示的な `Export` と利用側の直接 `DependsOn` が必要です。
- **読み取り専用アクセス**：利用側は `Options[T].Value()` のみを参照でき、内部状態を変更できません。

## 5. 安全なエラー診断

`*options.Error` は `errors.Is` で判別可能な次のカテゴリエラーを `Unwrap()` で返します：

| カテゴリエラー | ステージ／条件 |
|---|---|
| `ErrInvalidSpec` | `Defaults`・`Bind`・`Validate`・`Clone` が `nil`、または `Configure` に `nil` 要素がある |
| `ErrUnsupportedBuilder` | `StartRoot` 以外の builder、`nil` builder、または登録クローズ後 |
| `ErrConfigure` | `Configure` 委譲がエラーまたは panic を起こした |
| `ErrBind` | `Bind` がエラーを返した、`nil` reader を受け取った、または panic した |
| `ErrValidate` | `Validate` がエラーを返した、または panic した |
| `ErrFreeze` | `Defaults` または `Clone` 中に panic した |
| `ErrNotMaterialized` | 実体化完了前に `Options[T]` を解決しようとした |

エラーにはカテゴリ・`Owner`・型名・`Stage`・制御されたフィールド／コードのみを含め、**生の設定値・任意のコールバックエラー文字列・panic payload は一切漏洩しません**。フィールド単位の安全な診断が必要な場合は、`Configure`・`Bind`・`Validate` から `options.NewFieldError(field, code)` を返却（またはラップ）してください。

## 6. 初版の対象外とロールバック

- **初版の対象外**：バインド後の汎用 `PostConfigure` フック、新規 `Named` Options API（複数インスタンスは `di.NewKey` または別の Go 型を利用）、リクエストごとの `Snapshot` 再バインド、ホットリロード `Monitor`。
- **ロールバック手順**：`options.Add` と利用側アダプタを削除し、元の `Config` 構造体とソースマッピングを戻して Host を再構築します。データ移行やバックフィルは不要です。
