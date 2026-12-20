package store

import (
	"bytes"
	vo "github.com/pangolin-framework/pangolin/domain"
	"testing"
)

func TestReviewUnicode(t *testing.T) {
	x := Product{id: "\xc2", title: "\xa2"}
	if e := vo.Check(x); e != nil {
		t.Fatal(e)
	}
	b, e := x.EncodeV2()
	if e == nil || b != nil {
		t.Fatal("invalid source accepted")
	}
	var y Product
	r := y.ReadV2(b)
	t.Logf("source %x/%x raw %s encode=%v decode=%v read %x/%x", x.id, x.title, b, e, r, y.id, y.title)
	for _, s := range []string{"\\ud800", "\\udc00", "\\ud83c\\udf4e", "\\ufffd"} {
		p := Product{id: "original", title: "untouched"}
		e := p.ReadV2([]byte(`{"id":"a","caption":"` + s + `"}`))
		bad := len(s) == 6 && s[2] == 'd'
		if (e != nil) != bad || bad && p.title != "untouched" || len(s) > 6 && p.title != "🍎" || s[2] == 'f' && p.title != "�" {
			t.Fatal(s, e, p)
		}
		t.Logf("input %s err=%v result=%q", s, e, p.title)
	}
	for _, b := range [][]byte{[]byte(`{"id":"a","caption":"x"}`), bytes.ReplaceAll([]byte(`{"id":"a","caption":"x"}`), []byte("x"), []byte{0xff})} {
		p := Product{id: "original", title: "untouched"}
		e := p.ReadV2(b)
		if bytes.Contains(b, []byte{255}) && (e == nil || p.title != "untouched") {
			t.Fatal(e, p)
		}
		t.Logf("raw=%x err=%v result=%q", b, e, p.title)
	}
}
func TestReviewSet(t *testing.T) {
	a, b := Product{id: "sku", title: "Old"}, Product{id: "SKU", title: "New"}
	left, e := vo.NewSet(a, b)
	if e != nil {
		t.Fatal(e)
	}
	right, e := vo.NewSet(b, a)
	if e != nil {
		t.Fatal(e)
	}
	x, y := Sample("normal"), Sample("normal")
	x.labels = left
	y.labels = right
	p, e := x.EncodeV2()
	if e != nil {
		t.Fatal(e)
	}
	q, e := y.EncodeV2()
	if e != nil {
		t.Fatal(e)
	}
	if left.Values()[0].title != "Old" || right.Values()[0].title != "New" || !vo.Equal(left, right) || !vo.Equal(x, y) || bytes.Equal(p, q) {
		t.Fatal("representative")
	}
	t.Log("sets equal", vo.Equal(left, right), "offers equal", vo.Equal(x, y), "left", left.Values()[0].title, "right", right.Values()[0].title, "wire identical", bytes.Equal(p, q))
}
