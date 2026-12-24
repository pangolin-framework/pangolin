---
title: オブジェクトタグと共有リンクブリッジ（ObjectTags）
sidebar_label: オブジェクトタグ
description: 外部キーなしの 2 テーブル構成ポリモーフィックタグ、タグ権限とリソース可視性の分離、N+1 回避バッチ読込、順方向フィルタ・逆引き、および独立した ObjectTags × ShareLinks ブリッジ。
---

:::tip[New in v0.5.0 · Updated in v0.5.1]
`v0.5.0` では `modules/objecttags`、`modules/objecttags/database`（マイグレーション `4800003_objecttags.sql`）、`modules/objecttags/http`、および独立ブリッジ `modules/objecttags/sharelink` を追加し、PostgreSQL（`FORCE RLS` 含む）・MySQL 8.4・SQLite に対応します。`v0.5.1` では単一オブジェクト HTTP エンドポイントでの `VisibleFilter` 適用、UOW 境界エラーの fail-closed 化、SQL `LIKE` ワイルドカードのエスケープ、および `sharelink` ブリッジの所有者・アクション検証を強化しました。
:::

## 外部キーなし 2 テーブル設計とセキュリティ分離

`modules/objecttags` はテナント共有のタグカタログとポリモーフィック割当の 2 テーブル（FK なし）で任意の業務オブジェクトにタグ付け機能を提供します：

- **タグ権限とデータ可視性の分離**：`objecttags.view` や `objecttags.manage` 権限を持っていても業務層の内部アクセス範囲（`DataAccessScope`）および `TaggableSpec.VisibleFilter` を迂回できず、閲覧権限のないリソースの存在をタグ一覧から推測できません。
- **N+1 回避のバッチ読込と検索統合**：`BatchTagsForObjects` によりページ全体のタグを一括取得し、`Search`／`PredicateSQL`（`MatchAny`／`MatchAll`）で順方向絞り込みと型横断逆引きを実現します。
- **孤立データ整理**：削除済み業務レコードに残ったタグ割当を `PurgeOrphans` で定期削除できます。

## 独立ブリッジモジュール：`modules/objecttags/sharelink`

panGOlin のブリッジ分離原則（`tools/archguard` の `MODULE_BRIDGE_ISOLATION` ルールで強制検査）に従い、`modules/objecttags` と `modules/sharelink` は相互に直接依存しません。両方を併用するアプリケーションのみ `modules/objecttags/sharelink` の `NewBridge`・`WithReadSourceResolver`・`WrapVisibleFilter` を組み込むことで、検証済み共有リンクを `CrossBoundaryAccessScope` に変換し、共有対象リソースのタグだけを安全に外部公開できます。

```go
package example

import (
	"context"

	"github.com/pangolin-framework/pangolin/modules/objecttags"
	otdb "github.com/pangolin-framework/pangolin/modules/objecttags/database"
	othttp "github.com/pangolin-framework/pangolin/modules/objecttags/http"
	otshare "github.com/pangolin-framework/pangolin/modules/objecttags/sharelink"
	"github.com/pangolin-framework/pangolin/modules/sharelink"
	"github.com/pangolin-framework/pangolin/security/policy"
)

func wireObjectTags(
	store *otdb.Store,
	shareSvc *sharelink.Service,
	auth policy.Authorizer,
) (*objecttags.Service, *othttp.Handler, error) {
	bridge, err := otshare.NewBridge(shareSvc, "document")
	if err != nil {
		return nil, nil, err
	}
	svc, err := objecttags.NewService(store, objecttags.WithReadSourceResolver(bridge))
	if err != nil {
		return nil, nil, err
	}
	handler, err := othttp.NewHandler(svc, auth)
	if err != nil {
		return nil, nil, err
	}
	return svc, handler, nil
}

func tagDocument(ctx context.Context, svc *objecttags.Service, docID string, tagIDs []string) error {
	return svc.AssignTags(ctx, "document", docID, tagIDs)
}
```
