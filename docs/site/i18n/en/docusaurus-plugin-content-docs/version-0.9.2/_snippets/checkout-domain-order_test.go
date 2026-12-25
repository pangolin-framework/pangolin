package domain

import (
	"errors"
	"testing"
)

func TestCheckoutRules(t *testing.T) {
	for _, tc := range []struct {
		name          string
		first, second int64
		member        Membership
		due           int64
		wantErr       error
	}{
		{"threshold", 2, 1, Membership{"C-1", true}, 900, nil},
		{"inactive", 2, 1, Membership{"C-1", false}, 1000, nil},
		{"below", 1, 1, Membership{"C-1", true}, 650, nil},
		{"wrong customer", 2, 1, Membership{"C-2", true}, 0, ErrInvalid},
		{"99 copies", 98, 1, Membership{"C-1", true}, 34500, nil},
		{"100 copies", 99, 1, Membership{"C-1", true}, 0, ErrInvalid},
	} {
		t.Run(tc.name, func(t *testing.T) {
			state := OrderState{ID: "O-7", Customer: "C-1", Status: "draft"}
			state.StampInitial()
			var lines []Line
			for i, n := range []int64{tc.first, tc.second} {
				qty, err := NewQuantity(n)
				if err != nil {
					t.Fatal(err)
				}
				l := Line{ID: []string{"L-1", "L-2"}[i], Price: []int64{350, 300}[i], Qty: qty}
				l.StampInitial()
				lines = append(lines, l)
			}
			o, err := RestoreOrder(state, lines)
			if err != nil {
				t.Fatal(err)
			}
			e, err := o.Confirm(tc.member, DiscountPolicy{})
			got := o.State()
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("Confirm: %v, want %v", err, tc.wantErr)
			}
			if err != nil {
				if e != (OrderConfirmed{}) || got.Version != 1 || got.Status != "draft" || got.Due != 0 || got.Discount != 0 {
					t.Fatalf("rejected change: %+v, event %+v", o, e)
				}
				return
			}
			if e != (OrderConfirmed{OrderID: got.ID, Version: 2, Due: tc.due}) || got.Status != "confirmed" || got.Version != 2 || got.Due != tc.due {
				t.Fatalf("order %+v, event %+v", o, e)
			}
		})
	}
}

func TestInvalidQuantity(t *testing.T) {
	for _, n := range []int64{0, 100} {
		if _, err := NewQuantity(n); err == nil {
			t.Fatalf("accepted quantity %d", n)
		}
	}
}

func TestRestoreKeepsVersionAndOwnsLines(t *testing.T) {
	state := OrderState{ID: "O-7", Customer: "C-1", Status: "draft"}
	state.Version = 7
	qty, err := NewQuantity(2)
	if err != nil {
		t.Fatal(err)
	}
	lines := []Line{{ID: "L-1", Price: 500, Qty: qty}}
	lines[0].StampInitial()
	order, err := RestoreOrder(state, lines)
	if err != nil {
		t.Fatal(err)
	}
	lines[0].Price = 1
	copy := order.State()
	copy.Status = "confirmed"
	event, err := order.Confirm(Membership{"C-1", true}, DiscountPolicy{})
	if err != nil || event.Version != 8 || event.Due != 900 {
		t.Fatalf("restored order: %+v, %v", event, err)
	}
}
