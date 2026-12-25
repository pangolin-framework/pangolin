package application

import (
	"context"

	"github.com/pangolin-framework/pangolin/persistence/uow"
)

type Summary struct {
	Result
	Receipts int
}

type OrderReader interface {
	Summary(ctx context.Context, id string) (Summary, error)
}

type Orders struct {
	Manager uow.UnitOfWorkManager
	Reader  OrderReader
}

func NewOrders(manager uow.UnitOfWorkManager, reader OrderReader) Orders {
	return Orders{Manager: manager, Reader: reader}
}

// Get reads the order and receipt in one read-only transaction.
func (q Orders) Get(ctx context.Context, id string) (Summary, error) {
	var result Summary
	err := q.Manager.Within(ctx, uow.Options{Mode: uow.ReadOnly, Transaction: uow.Transactional}, func(work context.Context) error {
		var err error
		result, err = q.Reader.Summary(work, id)
		return err
	})
	if err != nil {
		return Summary{}, err
	}
	return result, nil
}
