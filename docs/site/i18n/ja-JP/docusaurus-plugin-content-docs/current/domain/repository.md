---
title: リポジトリで注文を読み込み、更新の上書きを防ぐ
sidebar_label: リポジトリ
description: 注文の割引を例に、リポジトリの定義、所有者ごとの分離、作業単位内でのバージョン照合を学びます。
---

:::tip[New in v0.9.0]

2 人の店員が同じ注文の第 1 版を開きました。1 人目が会員割引を適用した後、2 人目が古い画面から定価で保存します。先に保存した割引を守るにはどうすればよいでしょうか。

:::

## 集約ルートを単位に設計する

**リポジトリは業務オブジェクトの読み込みと保存を担います。** 会計処理に必要なのは、番号で注文を取得し、版が一致するときに変更を保存することです。注文と明細が複数のテーブルに分かれていても、呼び出し側は 1 つの[注文の集約ルート](aggregate-root.md)を扱います。

- **ドメイン層**で `OrderRepository` を定義します。`Load` は判定に必要な情報を読み込み、`Save` は変更後の注文と読み込み時の版を受け取ります。割引額の範囲は `Order` が検査します。
- **アプリケーション層**は認可後に[作業単位](../data/unit-of-work.md)を開始し、[ドメインサービス](domain-service.md)に割引の計算を依頼します。注文に割引を適用してからリポジトリに保存を依頼します。
- **インフラ層**はインターフェースを実装し、列の対応付け、所有者の制限、版の照合を行います。`store` は SQL 方言の設定だけを保持します。各操作には `Within` が渡す `work` を使い、接続やトランザクションを保持しません。

## SQLite で古い版からの更新を再現する

v0.9.0 開発版のリポジトリ直下に `playground/orders/main.go` を作成します。単独で動かせるよう各層を 1 ファイルにまとめ、価格を変更できる注文だけを扱います。100 と 0 はサーバーでの 2 回の試算結果です。実際の会計時にはサーバーで資格と金額を再確認してください。

```go
package main

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/pangolin-framework/pangolin/domain"
	"github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/sqlite"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/security/scope"
)

type Order struct {
	domain.Versioned
	id                 string
	subtotal, discount int64
}

func (o *Order) ApplyDiscount(amount int64) error {
	if amount < 0 || amount > o.subtotal {
		return errors.New("invalid discount")
	}
	if err := o.Advance(o.Version); err != nil {
		return err
	}
	o.discount = amount
	return nil
}

var ErrNotFound = errors.New("order not found")

type OrderRepository interface {
	Load(ctx context.Context, id string) (*Order, error)
	Save(ctx context.Context, order *Order, expected int64) error
}

type store struct{ dialect database.Dialect }

var orders = database.MustEntityMeta[*Order](database.EntityConfig{
	Table: "orders", OwnerMode: database.OwnerModeScopeAware,
})

func (s store) Load(ctx context.Context, id string) (*Order, error) {
	var o Order
	err := orders.Select("id", "subtotal", "discount", "version").
		Where(func(w *database.WhereBuilder) { w.Eq("id", id) }).
		QueryRow(ctx, s.dialect).Scan(&o.id, &o.subtotal, &o.discount, &o.Version)
	if errors.Is(err, database.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &o, nil
}

func (s store) Save(ctx context.Context, o *Order, expected int64) error {
	if err := domain.ValidateNextVersion(expected); err != nil {
		return err
	}
	if o.Version != expected+1 {
		return domain.ErrVersionConflict
	}
	q, args, err := orders.BuildOptimisticUpdate(ctx, s.dialect,
		[]database.ColumnValue{{Column: "discount", Value: o.discount}}, expected,
		func(w *database.WhereBuilder) { w.Eq("id", o.id) })
	if err != nil {
		return err
	}
	x, err := database.Current(ctx)
	if err != nil {
		return err
	}
	res, err := x.Exec(ctx, q, args...)
	if err != nil {
		return err
	}
	if res.RowsAffected != 1 {
		return domain.ErrVersionConflict
	}
	return nil
}

func must[T any](v T, err error) T {
	if err != nil {
		panic(err)
	}
	return v
}

func tenant(id string) context.Context {
	r := scope.NewTenantResolver(func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{ID: "clerk", Kind: "user"}, id, true
	})
	return must(r.Bind(context.Background(), scope.ScopeRef{TenantID: id, Kind: "tenant", ID: id}))
}

func main() {
	db := must(sqlite.Open(sqlite.Config{Path: "order-discounts", Memory: true}))
	defer db.Pool().Close()
	must(db.Pool().Exec(`CREATE TABLE orders (
    tenant_id TEXT, scope_kind TEXT, scope_id TEXT, id TEXT,
    subtotal INTEGER, discount INTEGER, version INTEGER,
    PRIMARY KEY (tenant_id, scope_kind, scope_id, id)
)`))
	must(db.Pool().Exec("INSERT INTO orders VALUES ('shop','tenant','shop','O-7',1000,0,1)"))
	m := must(uow.NewManager(db, uow.DefaultOptions{
		DefaultTimeout: 5 * time.Second, CleanupTimeout: time.Second,
		HookTimeout: time.Second, MaxRequiresNewDepth: 2, DefaultIsolation: uow.Serializable,
	}))
	var repo OrderRepository = store{dialect: db.Dialect()}
	load := func(ctx context.Context) (*Order, error) {
		var o *Order
		err := m.Within(ctx, uow.Options{Mode: uow.ReadOnly}, func(work context.Context) error {
			var err error
			o, err = repo.Load(work, "O-7")
			return err
		})
		if err != nil {
			return nil, err
		}
		return o, nil
	}
	ctx := tenant("shop")
	save := func(o *Order, amount int64) error {
		return m.Within(ctx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
			expected := o.Version
			if err := o.ApplyDiscount(amount); err != nil {
				return err
			}
			return repo.Save(work, o, expected)
		})
	}

	a, b := must(load(ctx)), must(load(ctx))
	fmt.Println("loaded", a.Version, b.Version)
	if err := save(a, 100); err != nil {
		panic(err)
	}
	err := save(b, 0)
	fmt.Println("conflict", errors.Is(err, domain.ErrVersionConflict))
	saved := must(load(ctx))
	fmt.Println("version", saved.Version, "discount", saved.discount)
	_, err = load(tenant("other"))
	fmt.Println("hidden", errors.Is(err, ErrNotFound))
}
```

```sh
go run ./playground/orders
```

```text
loaded 1 1
conflict true
version 2 discount 100
hidden true
```

## 結果の読み方

1. 2 回の `Load` でどちらも第 1 版を取得します。両方を読み込んでから順に保存するため、goroutine の実行順に依存せずに競合を再現できます。
2. 1 人目はメモリ上の版を 2 に進めます。`BuildOptimisticUpdate` が生成する 1 つの更新文で所有者、注文番号、元の版 1 を照合し、割引額を保存して DB の版を 1 つ進めます。`Within` の成功後に保存完了を伝えます。
3. 2 人目もメモリ上では第 2 版に進めますが、DB には第 1 版に一致する行がありません。`Save` は更新件数が 0 件なら競合とします。2 人目のオブジェクトを破棄して読み直すと、割引額は 100 のままです。再試行する場合は版だけを差し替えず、ルールを再評価します。
4. `OwnerModeScopeAware` はバインドされたテナント、スコープ種別、スコープ ID で検索範囲を絞ります。別のテナントが同じ番号を検索すると、注文が存在しない場合と同じ `ErrNotFound` が返ります。

## 実際のアプリケーションで使うには

- `tenant` とプール経由のテーブル作成、初期データ投入はサンプル用です。実運用では入口で認証とスコープの解決を行い、マイグレーションでスキーマを用意し、業務上の読み書きは作業単位内で行います。
- この `Save` は保存ごとに 1 回の変更で 1 版進む前提です。保存までに複数回版を進める場合は、元の版を照合しながら最終版を保存する方法を決め、明細も同じトランザクションに含めます。[Entity First](../data/entity-first.md) も参照してください。
- 管理画面の注文一覧には並び順とページサイズ上限を定めた専用の照会を用意し、表示項目だけを返します。他のモジュールのデータはそのモジュールの公開照会インターフェースから取得します。

[書店の会計](checkout.mdx)では `OrderRepository` と `OrderReader` を比較し、一つの実装で更新と照会に対応する方法を説明します。
