// Package application coordinates one checkout through the caller's scope.
package application

import (
	"context"
	"errors"

	"example.com/pangolin-basics/checkout/domain"
	policy "github.com/pangolin-framework/pangolin/application"
	"github.com/pangolin-framework/pangolin/persistence/uow"
)

type MembershipLookup func(ctx context.Context, customer string) (domain.Membership, error)

type EventQueue interface {
	Enqueue(ctx context.Context, event any) error
}

type Checkout struct {
	manager    uow.UnitOfWorkManager
	orders     domain.OrderRepository
	membership MembershipLookup
	policy     domain.DiscountPolicy
	bus        EventQueue
}

func NewCheckout(manager uow.UnitOfWorkManager, orders domain.OrderRepository,
	membership MembershipLookup, policy domain.DiscountPolicy, bus EventQueue) *Checkout {
	return &Checkout{manager: manager, orders: orders, membership: membership, policy: policy, bus: bus}
}

var ErrReceiptCheck = errors.New("receipt check failed")

type Result struct {
	OrderID, Status        string
	Version, Discount, Due int64
}

// Run returns the result only after the root has completed.
func (c Checkout) Run(ctx context.Context, id string) (Result, error) {
	if _, active := c.manager.Current(ctx); active {
		return Result{}, uow.ErrBusy
	}
	return policy.CommandResult(ctx, c.manager, func(work context.Context) (Result, error) {
		order, err := c.orders.Load(work, id)
		if err != nil {
			return Result{}, err
		}
		before := order.State()
		member, err := c.membership(work, before.Customer)
		if err != nil {
			return Result{}, err
		}
		event, err := order.Confirm(member, c.policy)
		if err != nil {
			return Result{}, err
		}
		if err = c.orders.Save(work, order, before.Version); err != nil {
			return Result{}, err
		}
		if err = c.bus.Enqueue(work, event); err != nil {
			return Result{}, err
		}
		after := order.State()
		return Result{OrderID: after.ID, Status: after.Status, Version: after.Version, Discount: after.Discount, Due: after.Due}, nil
	})
}
