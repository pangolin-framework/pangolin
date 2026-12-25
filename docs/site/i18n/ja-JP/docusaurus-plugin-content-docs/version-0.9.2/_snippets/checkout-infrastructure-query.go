package infrastructure

import (
	"context"

	"example.com/pangolin-basics/checkout/application"
	"example.com/pangolin-basics/checkout/domain"
	"github.com/pangolin-framework/pangolin/persistence/database"
)

// Summary reads the persisted header and receipt without rebuilding the lines.
func (s Orders) Summary(ctx context.Context, id string) (application.Summary, error) {
	var view application.Summary
	err := orders.Select("id", "status", "version", "discount", "due").
		Where(func(w *database.WhereBuilder) { w.Eq("id", id) }).
		QueryRow(ctx, s.dialect).Scan(&view.OrderID, &view.Status, &view.Version, &view.Discount, &view.Due)
	if database.IsNotFound(err) {
		return view, domain.ErrNotFound
	}
	if err != nil {
		return view, err
	}

	// The primary key allows at most one receipt per owner and order.
	var receiptID string
	err = receipts.Select("order_id").Where(func(w *database.WhereBuilder) { w.Eq("order_id", id) }).
		QueryRow(ctx, s.dialect).Scan(&receiptID)
	if database.IsNotFound(err) {
		return view, nil
	}
	if err != nil {
		return view, err
	}
	view.Receipts = 1
	return view, nil
}
