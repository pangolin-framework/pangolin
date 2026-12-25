package infrastructure

import (
	"context"

	"example.com/pangolin-basics/checkout/domain"
	"github.com/pangolin-framework/pangolin/persistence/database"
)

type Receipts struct{ Dialect database.Dialect }

type Receipt struct {
	OrderID      string
	Version, Due int64
}

var receipts = database.MustEntityMeta[Receipt](database.EntityConfig{
	Table: "receipts", OwnerMode: database.OwnerModeScopeAware,
})

func (s Receipts) Record(ctx context.Context, e domain.OrderConfirmed) error {
	receipt := Receipt{OrderID: e.OrderID, Version: e.Version, Due: e.Due}
	q, args, err := receipts.BuildInsert(ctx, s.Dialect, []database.ColumnValue{
		{Column: "order_id", Value: receipt.OrderID},
		{Column: "version", Value: receipt.Version},
		{Column: "due", Value: receipt.Due},
	})
	if err != nil {
		return err
	}
	x, err := database.Current(ctx)
	if err != nil {
		return err
	}
	_, err = x.Exec(ctx, q, args...)
	return err
}
