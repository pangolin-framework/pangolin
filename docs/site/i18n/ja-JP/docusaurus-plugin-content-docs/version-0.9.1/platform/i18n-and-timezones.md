---
title: ランタイム多言語化とテナントタイムゾーン
sidebar_label: 多言語とタイムゾーン
description: kernel/vfs ベースのモジュール多言語マージ、リソース継承、BCP-47 ネゴシエーション、DB 動的オーバーライド、テナントタイムゾーンと archguard 翻訳漏れ検査。
---

:::tip[New in v0.4.0]
`v0.4.0` では `platform/i18n`、3 データベース対応 `platform/i18n/database`（マイグレーション `4700001_i18n.sql`）、および `tools/archguard` のビルド時翻訳キー漏れ検査（`I18N_KEY_MISSING`）を追加しました。
:::

## VFS レイヤーマージとリソース継承

各モジュールは JSON 翻訳リソースを `kernel/vfs.Overlay` にマウントします。下流モジュールは同一仮想パスに上書きしたいキーだけを配置でき、`i18n.Manager` が Module DAG 順に `overlay.ReadAll` でキー単位マージします。解決優先順位は次の通りです：

`テナント DB オーバーライド` → `システム DB オーバーライド` → `VFS マージ済みリソース` → `継承元 BaseResources`（各層で `zh-Hant-TW → zh-Hant → en` の BCP-47 フォールバック連鎖を適用）。

```go
package example

import (
	"context"

	"github.com/pangolin-framework/pangolin/kernel/vfs"
	"github.com/pangolin-framework/pangolin/platform/i18n"
)

func initI18n(overlay *vfs.Overlay, store i18n.OverrideStore) (*i18n.Manager, error) {
	return i18n.NewManager(overlay, "en", []string{"en", "zh-Hant", "ja"}, []i18n.Resource{
		{Name: "common", VirtualPath: "locales/common"},
		{Name: "orders", VirtualPath: "locales/orders", BaseResources: []string{"common"}},
	}, i18n.WithOverrideStore(store))
}

func greet(ctx context.Context, mgr *i18n.Manager) string {
	return mgr.T(ctx, "orders", "greeting", map[string]any{"name": "Ada"})
}
```

## HTTP ネゴシエーション・テナントタイムゾーン・ArchGuard

- **`i18n.Middleware(mgr)`**：`golang.org/x/text/language` で `?lang=` と `Accept-Language` を解決し、テナントの IANA タイムゾーン（標準ライブラリ `time/tzdata`）とともに `context.Context` に束縛します。
- **バージョン付きキャッシュ無効化**：`platform/i18n/database` の更新ごとにバージョン番号を原子的にインクリメントし、複数ノード間で自動反映します。
- **ビルド時ガード**：`mgr.Keys()` を `archguard.Config.DefinedI18nKeys` に渡すことで未定義キー（`I18N_KEY_MISSING`）を CI で検出でき、`mgr.CheckCompleteness()` で言語間の訳漏れも検証できます。
