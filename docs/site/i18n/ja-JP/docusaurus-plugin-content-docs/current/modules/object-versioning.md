---
title: オブジェクトバージョン管理と Blob 上書き保持（ObjectVersioning）
sidebar_label: オブジェクトバージョニング
description: 明示操作による線形スナップショット、CollectionKey 正規化 SHA-256 重複排除、RFC 6902 Diff、ジェネリック Reconcile 復元、Label・Pin 保護、As-Of 検索、安全プルーニング、および Blob ブリッジ。
---

:::tip[New in v0.5.0 · Updated in v0.8.0]
`v0.5.0` では `modules/objectversioning`、`modules/objectversioning/database`（マイグレーション `4800004_objectversioning.sql`）、`modules/objectversioning/http`、独立ブリッジ `modules/objectversioning/blob`、および `platform/blob` のオプション `OverwritePolicy` を追加しました。`v0.5.1` ではパッチマイグレーション `4800010_objectversioning_v051.sql` で完全な `(tenant_id, scope_kind, scope_id)` 所有者分離とネイティブ原子的 UPSERT を導入し、`v0.8.0` では `modules/objectversioning/blob` の `BeforeOverwrite` と `PruneCleanup` をアクティブな書き込み可能 UOW 必須とし、共有参照チェックとトランザクション内 `StateDeleting` tombstone 方式へ強化しました（下記および ADR20 を参照）。
:::

## 明示的バージョニングと正規化重複排除

`modules/objectversioning` は外部キーなしの 3 テーブル（スナップショット・名前付き Label・案件 Pin）を採用し、通常の保存を横取りせず明示的な業務操作（`Commit`・`Publish`・`Restore`）時のみ新バージョンを作成します：

- **CollectionKey 正規化と SHA-256 重複排除**：宣言された `CollectionKey` で子配列を安定ソートし JSON 数値を正規化してからハッシュ計算を行い、意味的な差分がない再コミットを自動的に重複排除します。
- **RFC 6902 キー整列 Diff とジェネリック `Reconcile[T, K]`**：配列要素を主キーで整列した差分パッチを生成し、復元時はジェネリック `Reconcile[T, K]` で子コレクションの追加・更新・削除を正確に突き合わせます。
- **Label・Pin 保護と As-Of 時点検索**：`published` 等の名前付き Label、特定バージョンを保護する Pin（HTTP ルート `/object-versions/versions/{versionId}/pins/{holder}`）、および `EffectiveFrom` に基づく `GetAsOf` 検索を提供します。
- **保護付きプルーニング（`Prune`）**：`KeepAll`・`KeepLast`・`Tiered` 保持ポリシーに対応し、最新版・Label 付与版・Pin 対象版・将来有効版を SQL で原子的に保護しつつ、`OnPrunedHook` で外部リソースの後始末を連動できます。

## 独立ブリッジモジュール：`modules/objectversioning/blob`

`platform/blob` にオプションの `OverwritePolicy` を追加しました（未設定時は後方互換のインプレース上書きを維持）。両モジュールを併用する場合は `modules/objectversioning/blob` の `NewOverwriteHook` と `PruneCleanup` を接続することで、ファイル上書き時の履歴保持とプルーニング後の未使用 Blob およびクォータメタデータ回収を安全に実現します。

履歴を残して上書きする場合、バージョンスナップショットと Blob の置き換えは同じトランザクションでコミットする必要があります。UOW の外で `Stage` により新しい内容をアップロードし、書き込み可能な UOW の中で `OverwriteFromStaged` を呼び出してください。UOW の外で `Overwrite` を直接呼ぶと、何も書き込む前に `UOW_REQUIRED` が返ります。同様に、`PruneCleanup` もアクティブな書き込み可能 UOW 内で `Service.Prune` とともに実行する必要があります。プルーニング時は同一トランザクション内で他の保持版／`Restore` 版が同じ Blob を共有参照していないか確認し、未参照となった履歴 Blob のみを原子的に `StateDeleting` tombstone へ遷移してコミット時にクォータを解放します（コミット前に不可逆な物理削除は行わず、失敗時は `uow.Fail` で UOW 全体をロールバックします）。物理ファイルと tombstone はコミット後にバックグラウンドワーカーの `Registry.CollectOrphans` で回収されます。`reg` に `*OverwriteHook` を設定していない場合は `ovblob.PruneCleanup(reg, svc)` を明示的に渡してください。

```go
package example

import (
	"context"

	"github.com/pangolin-framework/pangolin/modules/objectversioning"
	ovblob "github.com/pangolin-framework/pangolin/modules/objectversioning/blob"
	ovdb "github.com/pangolin-framework/pangolin/modules/objectversioning/database"
	ovhttp "github.com/pangolin-framework/pangolin/modules/objectversioning/http"
	"github.com/pangolin-framework/pangolin/platform/blob"
	"github.com/pangolin-framework/pangolin/security/policy"
)

func wireVersioning(
	store *ovdb.Store,
	auth policy.Authorizer,
) (*objectversioning.Service, *ovhttp.Handler, *ovblob.OverwriteHook, error) {
	svc, err := objectversioning.NewService(store)
	if err != nil {
		return nil, nil, nil, err
	}
	handler, err := ovhttp.NewHandler(svc, auth)
	if err != nil {
		return nil, nil, nil, err
	}
	hook, err := ovblob.NewOverwriteHook(svc)
	if err != nil {
		return nil, nil, nil, err
	}
	return svc, handler, hook, nil
}

func commitAndPrunePolicy(
	ctx context.Context,
	svc *objectversioning.Service,
	reg *blob.Registry,
	state any,
) (objectversioning.Version, bool, error) {
	ver, created, err := svc.Commit(ctx, objectversioning.CommitRequest{
		ObjectType: "policy",
		ObjectID:   "pol-1",
		State:      state,
	})
	if err != nil {
		return objectversioning.Version{}, false, err
	}
	_, _ = svc.Prune(ctx, ovblob.ObjectTypeBlob, "docs:pol-1.pdf", objectversioning.KeepLast(5), ovblob.PruneCleanup(reg))
	return ver, created, nil
}
```
