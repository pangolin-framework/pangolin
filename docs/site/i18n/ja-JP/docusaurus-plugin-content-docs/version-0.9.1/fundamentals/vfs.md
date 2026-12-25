---
title: モジュールリソースオーバーレイ（kernel/vfs）
sidebar_label: リソース重ね合わせ（VFS）
description: 依存ゼロの io/fs.FS オーバーレイを使って Module DAG 順にモジュール埋め込みリソースをマウントし、OpenAll による階層マージと開発時の os.DirFS 上書きを実現します。
---

:::tip[New in v0.2.0]
このページは **v0.2.0** で追加された新機能です（`v0.1.0` には含まれません）。
:::

`kernel/vfs` は、極めて薄く外部依存ゼロで Go 標準ライブラリの `io/fs.FS` に完全準拠したリソースオーバーレイ（Overlay）を提供します。各モジュールが自身の静的アセット（多言語 JSON、メールテンプレート、デフォルト設定など）を `embed.FS` で持ち運び、アプリケーション層が **Module DAG のトポロジカル順序** に従って重ね合わせ、さらに開発時にはローカルディレクトリ（`os.DirFS`）をマウントして上書きできるようにします。

## コア設計

- **標準インターフェース準拠**：`*vfs.Overlay` は `fs.FS`、`fs.ReadDirFS`、`fs.ReadFileFS`、`fs.StatFS` を完全に実装し、`testing/fstest.TestFS` の準拠テストを通過しています。
- **起動時シール、実行時不変**：`Builder` または `BuildOrdered` で組み立てた後はシールされ、ロックフリーで並行安全に動作します。
- **高優先度オーバーライド ＋ `OpenAll`/`ReadAll` による階層マージ**：
  - `Open` / `ReadFile` は最も優先度の高いレイヤー（上位アプリや開発時オーバーライドが下位モジュールを上書き）を返します。
  - `OpenAll` / `ReadAll` は**下位モジュール → 上位アプリ → 開発オーバーライド**の順に各レイヤーの同名ファイルを返すため、多言語リソースやテンプレートをキー単位でマージできます。
- **パストラバーサル防止**：すべての prefix と検索パスは `io/fs.ValidPath` に厳格に従い、`..` やバックスラッシュを拒否します。

## 使用例

```go
package app

import (
	"embed"
	"encoding/json"
	"os"

	"github.com/pangolin-framework/pangolin/kernel/vfs"
)

func buildOverlay(coreFS, appFS embed.FS, devOverrideDir string) (*vfs.Overlay, error) {
	var overrides []vfs.MountSpec
	if devOverrideDir != "" {
		overrides = append(overrides, vfs.MountSpec{
			Layer: "dev-override",
			FS:    os.DirFS(devOverrideDir),
		})
	}
	return vfs.BuildOrdered(
		[]string{"core", "bookstore"},
		map[string][]vfs.MountSpec{
			"core":      {{Prefix: "locales", FS: coreFS}},
			"bookstore": {{Prefix: "locales", FS: appFS}},
		},
		overrides...,
	)
}

func loadMergedLocale(ov *vfs.Overlay, path string) (map[string]string, error) {
	layers, err := ov.ReadAll(path)
	if err != nil {
		return nil, err
	}
	merged := map[string]string{}
	for _, layer := range layers {
		if err := json.Unmarshal(layer.Data, &merged); err != nil {
			return nil, err
		}
	}
	return merged, nil
}
```
