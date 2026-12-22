---
title: データシーディング（Data Seeding）と pangolin seed
sidebar_label: データシーディング
description: persistence/seed と seed.EnsureEntities を使って Module DAG 順にマルチテナント冪等シードを実行し、pangolin seed CLI で計画確認と実行を行います。
---

:::tip[New in v0.2.0]
このページは **v0.2.0** で追加された新機能です（`v0.1.0` には含まれません）。
:::

> **前提ガイド**：`persistence/seed` は [Entity-First と設定駆動の DB 可搬性](entity-first.md) の上に構築されています。Seed Contributor は DB 方言固有の SQL を書かず、強く型付けされた Entity と Repository Port を操作します（`archguard` の `SEED_NO_DIALECT_SQL` ルールで強制されます）。

## 1. 実行ライフサイクルと組み込みガード

- **Module DAG トポロジカル順**：`seed.Runner` は `kernel/module.Plan` に基づいて `seed.Contributor` を順序付け、依存先モジュールのシードが常に先に完了することを保証します。
- **マルチテナント分離と制御された `ScopeRef`**：対象テナントごとに `uow.Detach` で親コンテキストを切り離し、信頼された `ScopeBinder` で `ScopeRef` をバインドしたうえで独立した `ReadWrite` UOW トランザクション内でコミットします。
- **冪等な `seed.EnsureEntities[T, K]`**：
  1. 書き込み前に `domain.Validatable` と `domain.VersionedEntity`（未初期化の `Version <= 0` を拒否）を自動検証します。
  2. `T` が `domain.SoftDeleteEntity` を実装している場合、存在確認時に**自動で** `datafilter.Disable[domain.SoftDeleteEntity]` を適用し、管理者が論理削除したデフォルトデータの重複衝突や意図しない復活を防ぎます（明示的に復元したい場合は `seed.WithRestoreSoftDeleted` を指定）。
  3. 並行実行時の競合は 3 エンジン統一の `database.IsUniqueViolation(err)` で冪等に処理します。

## 2. 使用例

```go
package catalog

import (
	"github.com/pangolin-framework/pangolin/domain"
	"github.com/pangolin-framework/pangolin/kernel/module"
	"github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/seed"
	"github.com/pangolin-framework/pangolin/persistence/uow"
)

type Category struct {
	Code string
	Name string
	domain.Audited
	domain.SoftDeletable
	domain.Versioned
}

func registerCatalogSeed(
	runner *seed.Runner,
	repo seed.EntityStore[*Category, string],
) error {
	return runner.Register(seed.Contributor{
		Name:   "catalog.default-categories",
		Module: "catalog",
		Seed: func(sctx seed.Context) error {
			general := &Category{Code: "general", Name: "General"}
			domain.StampNewVersion(&general.Versioned)
			if err := domain.StampCreated(&general.Audited, sctx.Now(), "system"); err != nil {
				return err
			}
			_, err := seed.EnsureEntities(
				sctx.Context(),
				repo,
				[]*Category{general},
				func(c *Category) string { return c.Code },
			)
			return err
		},
	})
}

func newSeedRunner(plan module.Plan, binder seed.ScopeBinder, mgr uow.UnitOfWorkManager, dialect database.Dialect) *seed.Runner {
	return seed.NewRunner(seed.Options{
		Plan:    &plan,
		Binder:  binder,
		UOW:     mgr,
		Dialect: dialect,
	})
}
```

## 3. CLI コマンド：`pangolin seed`

```text
pangolin seed [--tenant ID[,ID...]] [--module NAME] [--dry-run]
```

- `--dry-run`：`pangolin.json` のモジュール依存グラフを読み込み、トポロジカル実行計画と対象テナント一覧を表示します（DB は変更しません）。
- `--tenant`：単一またはカンマ区切りの複数テナント ID を指定します（省略時は `host`）。
- `--module`：特定モジュールのシードのみを実行します。
- `--dry-run` 以外では引数をプロジェクトの `go run ./cmd/seed` へ引き渡します。
