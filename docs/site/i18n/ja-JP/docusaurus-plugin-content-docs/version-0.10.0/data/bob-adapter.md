---
title: オプション persistence/bob ビジネス層 Adapter
sidebar_label: Bob アダプタ
description: 独立した Go サブモジュールを通じて stephenafamo/bob を panGOlin の UOW、database.Executor、persistence/datafilter に接続します。
---

:::tip[New in v0.2.0]
このページは **v0.2.0** で追加された新機能です（`v0.1.0` には含まれません）。
:::

単一データベース向けのビジネスアプリケーション（特に PostgreSQL）において、チームが panGOlin のユニットオブワークやフィルタ保護を迂回することなく、サービスを跨いだ `IQueryable` 風の `QueryMod` 合成体験を業務クエリ層で得たい場合は、オプションの独立 Go サブモジュール **`github.com/pangolin-framework/pangolin/persistence/bob`** を選択できます。

> **依存分離の原則**：`persistence/bob` は独立した `go.mod` を持っており、コアの `github.com/pangolin-framework/pangolin` およびデフォルトの `pangolin new` プロジェクトには `stephenafamo/bob` は導入されません。

```bash
go get github.com/pangolin-framework/pangolin/persistence/bob@v0.10.0
```

## コア機能

1. **`bob.Executor` による `database.Current(ctx)` へのブリッジ**：
   - `pangobob.Executor{}` は DB コネクションやトランザクション状態を一切保持しないため、Singleton として安全に共有できます。
   - すべての `ExecContext` / `QueryContext` は `database.Current(ctx)` 経由で実行され、UOW ライフサイクルを強制遵守します。
2. **`WriteGuardHook` による SQLite ReadOnly 書き込みガードの補完**：
   - `bob` Table の Insert / Update / Delete Hook に組み込み、SQL 送信前に `uow.Check(ctx, true)` を呼び出して `WithWriteQueryIntent(ctx)` をマークすることで、`RETURNING` 付き書き込みクエリも `database.Executor.QueryWrite` を通るようにします。
3. **`ContextualMods` による Owner と DataFilter のエスケープ防止**：
   - `ContextualOwnerMod`：`database.CurrentOwner(ctx)` から信頼されたテナントと Scope 条件を自動バインドします。
   - `ContextualSoftDeleteMod`：`datafilter.IsEnabled[domain.SoftDeleteEntity](ctx)` に基づき `deleted_at IS NULL` を自動適用します。
   - `ContextualFilterMod[F, Q]`：カスタムの型安全ビジネスフィルタを組み込みます。

## 使用方法

```go
package catalog

import (
	"context"

	pangobob "github.com/pangolin-framework/pangolin/persistence/bob"
	"github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/uow"
)

func runWithBob(ctx context.Context, mgr uow.UnitOfWorkManager) error {
	exec := pangobob.Executor{}
	return mgr.Within(ctx, uow.Options{Mode: uow.ReadWrite}, func(txCtx context.Context) error {
		wCtx, err := pangobob.WriteGuardHook(txCtx, exec, struct{}{})
		if err != nil {
			return err
		}
		_, err = exec.ExecContext(wCtx, "UPDATE books SET title = $1 WHERE id = $2", "Updated", "b1")
		return err
	})
}
```
