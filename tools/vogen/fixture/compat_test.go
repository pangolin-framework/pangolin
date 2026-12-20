package store

import (
	"bytes"
	"testing"
)

func TestPriorContract(t *testing.T) {
	x := Sample("Changed")
	v2 := []byte(`{"product":{"id":"A","caption":"Changed"},"price":{"cents":0,"currency":"TWD"},"lines":[{"id":"B","caption":"Bee"},{"id":"A","caption":"Changed"}],"labels":[{"id":"A","caption":"Changed"},{"id":"B","caption":"Bee"}],"amounts":[{"key":{"id":"A","caption":"Changed"},"value":{"cents":0,"currency":"TWD"}},{"key":{"id":"B","caption":"Bee"},"value":{"cents":73,"currency":"TWD"}}],"revision":7}`)
	v1 := []byte(`{"product":{"id":"A","caption":"Changed"},"price":{"cents":0,"currency":"TWD"},"lines":[{"id":"B","caption":"Bee"},{"id":"A","caption":"Changed"}],"labels":[{"id":"A","caption":"Changed"},{"id":"B","caption":"Bee"}],"amounts":[{"key":{"id":"A","caption":"Changed"},"value":{"cents":0,"currency":"TWD"}},{"key":{"id":"B","caption":"Bee"},"value":{"cents":73,"currency":"TWD"}}]}`)
	one, e := x.EncodeV1()
	must(e)
	two, e := x.EncodeV2()
	must(e)
	if !bytes.Equal(one, v1) || !bytes.Equal(two, v2) {
		t.Fatal("drift")
	}
	var prev Offer
	must(prev.ReadV1(v1))
	up, e := prev.EncodeV2()
	must(e)
	if !bytes.Equal(up, bytes.Replace(v2, []byte(`"revision":7`), []byte(`"revision":0`), 1)) {
		t.Fatal("upgrade mismatch")
	}
	must(prev.ReadV2(v2))
	z, e := prev.EncodeV2()
	must(e)
	if !bytes.Equal(z, v2) {
		t.Fatal("roundtrip mismatch")
	}
}
