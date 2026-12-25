// Package domain owns the checkout rules. It does not open transactions.
package domain

import (
	"errors"
	"slices"

	framework "github.com/pangolin-framework/pangolin/domain"
)

var (
	ErrNotFound  = errors.New("order not found")
	ErrConfirmed = errors.New("already confirmed")
	ErrInvalid   = errors.New("invalid order")
)

type Line struct {
	framework.Versioned
	ID    string
	Price int64
	Qty   Quantity
}

// OrderState carries only scalar values, safe to pass to and from a repository.
type OrderState struct {
	framework.Versioned
	ID, Customer, Status string
	Discount, Due        int64
}

type Order struct {
	state OrderState
	lines []Line
}

// RestoreOrder keeps the stored version and takes ownership of its own slice.
func RestoreOrder(state OrderState, lines []Line) (*Order, error) {
	if state.ID == "" || state.Customer == "" || state.Version < 1 ||
		(state.Status != "draft" && state.Status != "confirmed") {
		return nil, ErrInvalid
	}
	return &Order{state: state, lines: slices.Clone(lines)}, nil
}

func (o *Order) State() OrderState { return o.state }

type OrderConfirmed struct {
	OrderID      string
	Version, Due int64
}

func (o *Order) Confirm(m Membership, policy DiscountPolicy) (OrderConfirmed, error) {
	if o.state.Status == "confirmed" {
		return OrderConfirmed{}, ErrConfirmed
	}
	if o.state.Status != "draft" || len(o.lines) == 0 {
		return OrderConfirmed{}, ErrInvalid
	}
	var copies, subtotal int64
	for _, line := range o.lines {
		if err := framework.Check(line.Qty); err != nil {
			return OrderConfirmed{}, err
		}
		copies += line.Qty.units
		if copies > 99 || line.ID == "" || line.Version < 1 ||
			line.Price < 1 || line.Price > 1_000_000 {
			return OrderConfirmed{}, ErrInvalid
		}
		subtotal += line.Price * line.Qty.units
	}
	discount, err := policy.Quote(o.state.Customer, subtotal, m)
	if err != nil {
		return OrderConfirmed{}, err
	}
	if discount < 0 || discount > subtotal {
		return OrderConfirmed{}, ErrInvalid
	}
	if err = o.state.Advance(o.state.Version); err != nil {
		return OrderConfirmed{}, err
	}
	o.state.Status, o.state.Discount, o.state.Due = "confirmed", discount, subtotal-discount
	return OrderConfirmed{OrderID: o.state.ID, Version: o.state.Version, Due: o.state.Due}, nil
}
