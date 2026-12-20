package shipment

import (
	vo "github.com/pangolin-framework/pangolin/domain"
	s "github.com/pangolin-framework/pangolin/tools/vogen/fixture"
)

type Batch struct {
	vo.ValueObject
	items s.Catalog `wire:"offers"`
}

func (b Batch) Validate() error { return nil }
func Sample(title string) Batch {
	a := s.Sample(title)
	c, e := s.Pack(a, a.Other())
	if e != nil {
		panic(e)
	}
	return Batch{items: c}
}
func (b Batch) get() s.Offer {
	for _, rev := range []int64{7, 0} {
		if x, ok := b.items.Lookup(s.Sample("Other").AtRevision(rev)); ok {
			return x
		}
	}
	panic("lookup")
}
func (b Batch) Caption() string { return b.get().Caption() }
func (b Batch) Revision() int64 { return b.get().Revision() }
