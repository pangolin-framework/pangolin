// Package infrastructure implements owner-scoped storage in the current UOW.
package infrastructure

import (
	"context"

	"example.com/pangolin-basics/checkout/domain"
	framework "github.com/pangolin-framework/pangolin/domain"
	"github.com/pangolin-framework/pangolin/persistence/database"
)

type Orders struct{ dialect database.Dialect }

func NewOrders(d database.Dialect) Orders { return Orders{dialect: d} }

var _ domain.OrderRepository = Orders{}

var orders = database.MustEntityMeta[domain.OrderState](database.EntityConfig{
	Table: "orders", OwnerMode: database.OwnerModeScopeAware,
})
var lines = database.MustEntityMeta[domain.Line](database.EntityConfig{
	Table: "lines", OwnerMode: database.OwnerModeScopeAware,
	AllowedSorts: map[string]string{"id": "id"}, MaxLimit: 100,
})

func (s Orders) Load(ctx context.Context, id string) (*domain.Order, error) {
	var o domain.OrderState
	var items []domain.Line
	err := orders.Select("id", "customer", "status", "discount", "due", "version").
		Where(func(w *database.WhereBuilder) { w.Eq("id", id) }).
		QueryRow(ctx, s.dialect).Scan(&o.ID, &o.Customer, &o.Status, &o.Discount, &o.Due, &o.Version)
	if database.IsNotFound(err) {
		return nil, domain.ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	// One extra row exposes orders exceeding the 99-copy limit.
	rows, err := lines.Select("id", "price", "units", "version").
		Where(func(w *database.WhereBuilder) { w.Eq("order_id", id) }).
		OrderBy("id", false).Page(100, 0).Query(ctx, s.dialect)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var l domain.Line
		var units int64
		if err = rows.Scan(&l.ID, &l.Price, &units, &l.Version); err != nil {
			return nil, err
		}
		l.Qty, err = domain.NewQuantity(units)
		if err != nil {
			return nil, err
		}
		items = append(items, l)
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	return domain.RestoreOrder(o, items)
}

func (s Orders) Save(ctx context.Context, order *domain.Order, expected int64) error {
	o := order.State()
	if err := framework.ValidateNextVersion(expected); err != nil {
		return err
	}
	if o.Version != expected+1 {
		return framework.ErrVersionConflict
	}
	q, args, err := orders.BuildOptimisticUpdate(ctx, s.dialect, []database.ColumnValue{
		{Column: "status", Value: o.Status},
		{Column: "discount", Value: o.Discount},
		{Column: "due", Value: o.Due},
	}, expected, func(w *database.WhereBuilder) { w.Eq("id", o.ID) })
	if err != nil {
		return err
	}
	x, err := database.Current(ctx)
	if err != nil {
		return err
	}
	result, err := x.Exec(ctx, q, args...)
	if err != nil {
		return err
	}
	if result.RowsAffected != 1 {
		return framework.ErrVersionConflict
	}
	return nil
}
