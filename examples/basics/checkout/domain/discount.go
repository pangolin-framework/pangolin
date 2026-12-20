package domain

type Membership struct {
	Customer string
	Active   bool
}

type DiscountPolicy struct{}

func (DiscountPolicy) Quote(customer string, subtotal int64, m Membership) (int64, error) {
	if customer == "" || customer != m.Customer || subtotal < 0 {
		return 0, ErrInvalid
	}
	if m.Active && subtotal >= 1000 {
		return 100, nil
	}
	return 0, nil
}
