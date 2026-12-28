package cache_test

import (
	"encoding/json"
	"testing"

	kcache "github.com/pangolin-framework/pangolin/kernel/cache"
)

func must(t *testing.T, e error) {
	t.Helper()
	if e != nil {
		t.Fatal(e)
	}
}

func TestHostKeyJSON(t *testing.T) {
	h, e := kcache.HostKey("ns", "kind", "id")
	must(t, e)
	a, e := kcache.NewKey("ns", "host", "kind", "id")
	must(t, e)
	b, e := json.Marshal(h)
	must(t, e)
	var rt kcache.Key
	must(t, json.Unmarshal(b, &rt))
	old, _ := kcache.Encode("", h)
	now, _ := kcache.Encode("", rt)
	if rt == a || h != rt || old != now {
		t.Errorf("after JSON round-trip %s -> %s", old, now)
	}

	b, e = json.Marshal(a)
	must(t, e)
	must(t, json.Unmarshal(b, &rt))
	if rt != a {
		t.Fatal("tenant host became global")
	}
	for _, bad := range []string{
		`{"Namespace":"ns","Kind":"kind","ID":"id","Partition":"host"}`,
		`{"Namespace":"ns","Kind":"kind","ID":"id","Partition":"tenant","Host":true}`,
	} {
		if json.Unmarshal([]byte(bad), &rt) == nil || rt != a {
			t.Errorf("accepted invalid key or changed receiver: %s", bad)
		}
	}
}
