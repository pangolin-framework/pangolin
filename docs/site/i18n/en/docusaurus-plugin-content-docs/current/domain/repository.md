---
title: Load orders and prevent lost updates with a Repository
sidebar_label: Repository
description: Define an order repository, restrict access to the current owner and reject stale changes in a unit of work.
---

:::tip[New in v0.9.0]

Two clerks open version 1 of an order. One applies a member discount. The other submits the full price from a stale screen. How can you keep the first change from being lost?

:::

## Design the repository around the aggregate root

**A repository loads and saves business objects.** Checkout needs to find one order by ID and save changes if its version still matches. Even when the order and its lines occupy several tables, the caller works with one [order aggregate root](aggregate-root.md).

- **Domain** defines the `OrderRepository` interface. `Load` retrieves the facts required by the rules. `Save` takes the changed order and the original version. `Order` checks that the discount falls within the subtotal.
- **Application** authorizes the operation, runs a [unit of work](../data/unit-of-work.md), gets a quote from the [domain service](domain-service.md), asks the order to apply it and saves the order.
- **Infrastructure** implements the interface, maps columns and enforces owner and version predicates. The `store` retains only the SQL dialect. Each call uses the `work` context supplied by `Within` and keeps no connection or transaction.

## Reproduce a stale write with SQLite

Create `playground/orders/main.go` at the root of a v0.9.0 development checkout. This standalone example puts the layers in one file and only handles orders still open for repricing. The amounts 100 and 0 stand in for two server quotes. At checkout, recalculate eligibility and the amount on the server.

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

## Read the results

1. Both calls to `Load` read version 1. Doing both reads before either write reproduces the conflict without depending on goroutine scheduling.
2. The first clerk advances the in-memory version to 2. `BuildOptimisticUpdate` generates one statement that matches the owner, order ID and original version 1, sets the discount and increments the stored version. Report success only after `Within` succeeds.
3. The second copy also reaches version 2 in memory, but version 1 no longer matches in the database. `Save` treats zero affected rows as a conflict. Discard the second object. A fresh read shows the discount is still 100. Reevaluate the rules before retrying. Simply substituting the newer version could overwrite the first change.
4. `OwnerModeScopeAware` filters by the bound tenant, scope kind and scope ID. Looking up the same ID as a different tenant yields `ErrNotFound`, just like an absent order.

## Use the pattern in an application

- The `tenant` helper and pool calls that create and populate the table are fixtures. Authenticate and resolve scope at the application boundary, use migrations for the schema and perform business operations inside a unit of work.
- This `Save` supports one change per save and advances one version. If several operations advance the root before a save, define how to persist the final version while checking the original one. Write the lines in the same transaction. See [Entity First](../data/entity-first.md).
- Give the back office a separate ordered, bounded and paginated query that returns just the list fields. Access other modules through their public query interfaces and keep their tables private.

Compare `OrderRepository` and `OrderReader` in [bookstore checkout](checkout.mdx) to see one implementation serve commands and queries.
