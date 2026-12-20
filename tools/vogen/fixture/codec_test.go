package store

import (
	"bytes"
	vo "github.com/pangolin-framework/pangolin/domain"
	"strings"
	"testing"
)

func TestCodec(t *testing.T) {
	x := Sample("Changed")
	old := Sample("Old")
	if !vo.Equal(x, old) {
		t.Fatal("business equivalence")
	}
	a, e := x.EncodeV1()
	must(e)
	b, e := x.EncodeV2()
	must(e)
	t.Log(string(b))
	if bytes.Contains(a, []byte("revision")) || !bytes.Contains(b, []byte(`"revision":7`)) || bytes.Contains(b, []byte("PRIVATE")) || !bytes.Contains(b, []byte(`"cents":0`)) {
		t.Fatal("wire contract")
	}
	var y Offer
	must(y.ReadV1(a))
	if y.Revision() != 0 || y.product.secret != "" || y.Caption() != "Changed" {
		t.Fatal(y)
	}
	must(y.ReadV2(b))
	if y.Revision() != 7 || y.lines.At(0).id != "B" || y.labels.Len() != 2 || len(y.amounts.Entries()) != 2 || !y.labels.Has(Product{id: "a", title: "diff"}) {
		t.Fatal(y)
	}
	got, ok := y.amounts.Get(Product{id: "b", title: "different"})
	if !ok || got.cents != 73 || got.currency != "TWD" {
		t.Fatal(got)
	}
	for i := 0; i < 32; i++ {
		copy, e := y.EncodeV2()
		must(e)
		if !bytes.Equal(copy, b) {
			t.Fatal("non deterministic")
		}
	}
	if y.ReadV1(b) == nil {
		t.Fatal("version mismatch")
	}
	original, e := old.EncodeV2()
	must(e)
	bad := map[string][]byte{"v1": a, "empty": {}, "trailing": append(bytes.Clone(b), 'x'), "null": []byte("null")}
	for k, p := range map[string][2]string{
		"missing": {`"cents":0,`, ""}, "private": {`"id":"A"`, `"secret":"oops","id":"A"`}, "duplicate": {`"cents":0`, `"cents":1,"cents":0`},
		"case": {`"currency"`, `"Currency"`}, "null_scalar": {`"cents":0`, `"cents":null`}, "null_list": {`"lines":[`, `"lines":null,"x":[`},
		"negative_nested": {`"cents":73`, `"cents":-1`}, "overflow": {`"cents":73`, `"cents":9223372036854775808`},
		"empty_caption": {"Changed", ""}, "set_collision": {`"labels":[`, `"labels":[{"id":"a","caption":"X"},`},
		"dict_collision": {`"amounts":[`, `"amounts":[{"key":{"id":"a","caption":"X"},"value":{"cents":4,"currency":"TWD"}},`},
		"dict_repeat":    {`"amounts":[`, `"amounts":[{"key":{"id":"A","caption":"Changed"},"value":{"cents":4,"currency":"TWD"}},`},
	} {
		v := strings.Replace(string(b), p[0], p[1], 1)
		if v == string(b) {
			t.Fatal(k)
		}
		bad[k] = []byte(v)
	}
	for name, raw := range bad {
		t.Run(name, func(t *testing.T) {
			if old.ReadV2(raw) == nil {
				t.Fatal("accepted")
			}
			z, e := old.EncodeV2()
			must(e)
			if !bytes.Equal(original, z) || old.product.secret != "PRIVATE_KEYWORD" {
				t.Fatal("partial assignment")
			}
		})
	}
}
func TestHiddenFieldAndKeyLimits(t *testing.T) {
	x := Sample("New")
	y := x
	y.product.secret = "Changed"
	a, e := x.EncodeV2()
	must(e)
	b, e := y.EncodeV2()
	must(e)
	if !bytes.Equal(a, b) {
		t.Fatal("secret leaked")
	}
	if x.product == y.product || !vo.Equal(x.product, y.product) {
		t.Fatal()
	}
	// A native map has already lost exact duplicates by the time NewDict sees it.
	m := map[Product]Price{}
	m[x.product] = x.price
	m[x.product] = Price{cents: 8, currency: "TWD"}
	d, e := vo.NewDict(m)
	must(e)
	if len(d.Entries()) != 1 {
		t.Fatal()
	}
}

func must(e error) {
	if e != nil {
		panic(e)
	}
}

func TestInvalidUnicode(t *testing.T) {
	x := Sample("Original")
	for _, bad := range []string{"\xff", "\x00", `\ud800`, `\udc00`} {
		b, e := x.EncodeV2()
		must(e)
		b = bytes.Replace(b, []byte("Original"), []byte(bad), 1)
		if x.ReadV2(b) == nil || x.Caption() != "Original" {
			t.Fatal("invalid Unicode accepted")
		}
	}
}
