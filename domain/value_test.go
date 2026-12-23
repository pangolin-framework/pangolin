package domain_test

import (
	"errors"
	vo "github.com/pangolin-framework/pangolin/domain"
	"strings"
	"testing"
)

type sku struct {
	vo.ValueObject
	code, label string
}

func (s sku) Validate() error {
	if s.code == "" {
		return vo.Invalid
	}
	return nil
}
func (s sku) EqualityComponents() []string { return []string{strings.ToUpper(s.code)} }

type bag struct {
	vo.ValueObject
	items vo.List[sku]
}

func (b bag) Validate() error          { return nil }
func (b bag) NestedValues() []vo.Value { return []vo.Value{b.items} }

type unsafeValue struct {
	vo.ValueObject
	items []string
}

func (unsafeValue) Validate() error { return nil }
func TestValueIdentity(t *testing.T) {
	a, b := sku{code: "a", label: "first"}, sku{code: "A", label: "second"}
	if vo.Check(unsafeValue{}) == nil || vo.Check(&a) == nil || vo.Check(sku{}) == nil {
		t.Fatal("invalid value accepted")
	}
	h, e := vo.Hash(a)
	k, f := vo.Hash(b)
	if e != nil || f != nil || h != k || !vo.Equal(a, b) {
		t.Fatal(h, k, e, f)
	}
	set, e := vo.NewSet(a, b)
	if e != nil || set.Len() != 1 || set.Values()[0].label != "first" {
		t.Fatal(e)
	}
	x, _ := vo.NewList(a)
	y, _ := vo.NewList(b)
	p, q := bag{items: x}, bag{items: y}
	if !vo.Equal(p, q) {
		t.Fatal("nested semantic identity")
	}
	row := vo.Entry[bag, sku]{K: p, V: a}
	d, e := vo.FromEntries(row)
	if e != nil {
		t.Fatal(e)
	}
	if v, ok := d.Get(q); !ok || v.label != "first" {
		t.Fatal(v)
	}
	if _, e := vo.FromEntries(row, vo.Entry[bag, sku]{K: q, V: b}); !errors.Is(e, vo.Duplicate) {
		t.Fatal(e)
	}
}
