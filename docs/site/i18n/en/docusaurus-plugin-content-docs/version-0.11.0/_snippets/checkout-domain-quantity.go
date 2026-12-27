package domain

import framework "github.com/pangolin-framework/pangolin/domain"

type Quantity struct {
	framework.ValueObject
	units int64
}

func (q Quantity) Validate() error {
	if q.units < 1 || q.units > 99 {
		return ErrInvalid
	}
	return nil
}

func NewQuantity(units int64) (Quantity, error) {
	q := Quantity{units: units}
	if err := framework.Check(q); err != nil {
		return Quantity{}, err
	}
	return q, nil
}
