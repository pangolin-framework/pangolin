package shipment

import (
	"bytes"
	"errors"
	vo "github.com/pangolin-framework/pangolin/domain"
	s "github.com/pangolin-framework/pangolin/tools/vogen/fixture"
	"reflect"
	"sync"
	"testing"
)

func must(e error) {
	if e != nil {
		panic(e)
	}
}
func TestNonComparable(t *testing.T) {
	a, b := s.Sample("A"), s.Sample("B")
	if reflect.TypeOf(a).Comparable() || !vo.Equal(a, b) {
		t.Fatal()
	}
	c, e := s.Pack(a, a.Other())
	must(e)
	d, e := s.Pack(a.Other(), a)
	must(e)
	if !vo.Equal(c, d) {
		t.Fatal()
	}
	h, e := vo.Hash(c)
	must(e)
	k, e := vo.Hash(d)
	must(e)
	if h != k {
		t.Fatal()
	}
	if x, ok := c.Lookup(b); !ok || x.Caption() != "A" {
		t.Fatal()
	}
	if _, e := s.Pack(a, b); !errors.Is(e, vo.Duplicate) {
		t.Fatal(e)
	}
	coll, e := s.Pack(a, b.AtRevision(8))
	must(e)
	if _, e := coll.EncodeV1(); !errors.Is(e, vo.Duplicate) {
		t.Fatal("V1 loses distinction", e)
	}
	raw, e := coll.EncodeV2()
	must(e)
	var got s.Catalog
	must(got.ReadV2(raw))
	if x, ok := got.Lookup(a.AtRevision(8)); !ok || x.Caption() != "B" {
		t.Fatal()
	}
	x, e := c.EncodeV2()
	must(e)
	y, e := d.EncodeV2()
	must(e)
	if !bytes.Equal(x, y) {
		t.Fatal()
	}
}
func TestVersions(t *testing.T) {
	orig := Sample("A")
	a, e := orig.EncodeV1()
	must(e)
	b, e := orig.EncodeV2()
	must(e)
	if !bytes.Contains(b, []byte("caption")) || bytes.Contains(b, []byte("PRIVATE")) {
		t.Fatal()
	}
	for _, bad := range [][]byte{a, append([]byte("{\"offers\":null,"), b[1:]...), bytes.Replace(b, []byte("TWD"), []byte("USD"), 1), append(bytes.Clone(b), '1')} {
		if orig.ReadV2(bad) == nil {
			t.Fatal()
		}
		r, e := orig.EncodeV2()
		must(e)
		if !bytes.Equal(b, r) {
			t.Fatal()
		}
	}
	for _, v := range []int{-1, 0, 3} {
		if _, e := Upgrade(v, b); !errors.Is(e, Unsupported) {
			t.Fatal()
		}
	}
	if _, e := Upgrade(1, b); e == nil {
		t.Fatal()
	}
	r, e := Upgrade(1, a)
	must(e)
	var z Batch
	must(z.ReadV2(r))
	if z.Revision() != 0 || z.Caption() != "A" {
		t.Fatal()
	}
	second, e := Upgrade(2, r)
	must(e)
	if !bytes.Equal(r, second) {
		t.Fatal()
	}
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			for range 20 {
				x, e := orig.EncodeV2()
				if e != nil || !bytes.Equal(x, b) {
					t.Error("parallel")
				}
			}
		})
	}
	wg.Wait()
}
