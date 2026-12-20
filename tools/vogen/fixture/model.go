package store

import (
	vo "github.com/pangolin-framework/pangolin/domain"
	"strings"
	"unicode/utf8"
)

type Price struct {
	vo.ValueObject
	cents    int64  `wire:"cents"`
	currency string `wire:"currency"`
}

func (x Price) Validate() error {
	if x.cents < 0 || x.currency != "TWD" {
		return vo.Invalid
	}
	return nil
}

type Product struct {
	vo.ValueObject
	id     string `wire:"id"`
	title  string `wire:"caption"`
	secret string
}

func (x Product) Validate() error {
	if x.id == "" || x.title == "" || !utf8.ValidString(x.id+x.title) {
		return vo.Invalid
	}
	return nil
}
func (x Product) EqualityComponents() []string { return []string{strings.ToUpper(x.id)} }

type Offer struct {
	vo.ValueObject
	product  Product                 `wire:"product"`
	price    Price                   `wire:"price"`
	lines    vo.List[Product]        `wire:"lines"`
	labels   vo.Set[Product]         `wire:"labels"`
	amounts  vo.Dict[Product, Price] `wire:"amounts"`
	revision int64                   `wire:"revision" since:"2"`
}

func (x Offer) Validate() error {
	if x.revision < 0 {
		return vo.Invalid
	}
	return nil
}
func Sample(title string) Offer {
	a, b := Product{id: "A", title: title, secret: "PRIVATE_KEYWORD"}, Product{id: "B", title: "Bee"}
	p := Price{cents: 0, currency: "TWD"}
	l, e := vo.NewList(b, a)
	if e != nil {
		panic(e)
	}
	k, e := vo.NewSet(b, a)
	if e != nil {
		panic(e)
	}
	d, e := vo.FromEntries(vo.Entry[Product, Price]{K: a, V: p}, vo.Entry[Product, Price]{K: b, V: Price{cents: 73, currency: "TWD"}})
	if e != nil {
		panic(e)
	}
	return Offer{product: a, price: p, lines: l, labels: k, amounts: d, revision: 7}
}
func (x Offer) Caption() string { return x.product.title }
func (x Offer) Revision() int64 { return x.revision }

type Catalog struct {
	vo.ValueObject
	keys  vo.Set[Offer]         `wire:"keys"`
	index vo.Dict[Offer, Offer] `wire:"index"`
}

func (c Catalog) Validate() error {
	if c.keys.Len() == 0 || c.keys.Len() != len(c.index.Entries()) {
		return vo.Invalid
	}
	for _, k := range c.keys.Values() {
		if _, ok := c.index.Get(k); !ok {
			return vo.Invalid
		}
	}
	return nil
}
func Pack(x ...Offer) (Catalog, error) {
	a, e := vo.NewSet(x...)
	if e != nil {
		return Catalog{}, e
	}
	var rows []vo.Entry[Offer, Offer]
	for _, k := range x {
		rows = append(rows, vo.Entry[Offer, Offer]{K: k, V: k})
	}
	b, e := vo.FromEntries(rows...)
	return Catalog{keys: a, index: b}, e
}
func (c Catalog) Lookup(k Offer) (Offer, bool) { return c.index.Get(k) }
func (x Offer) AtRevision(r int64) Offer       { x.revision = r; return x }
func (x Offer) Other() Offer                   { x.price.cents = 11; return x }
