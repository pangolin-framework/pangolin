package cache_test

import (
	"encoding/json"
	"sync"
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
		`{"Namespace":"ns","Kind":"kind","ID":"id","Partition":"host","Host":null}`,
		`{"Namespace":"ns","Kind":"kind","ID":"id","Partition":"host","Host":true,"host":false}`,
		`{"Namespace":"ns","Kind":"kind","ID":"id","Partition":"host","partition":"t","Host":false}`,
		`{"Namespace":"ns","Kind":"kind","ID":"id","Partition":"host"}`,
		`{"Namespace":"ns","Kind":"kind","ID":"id","Partition":"tenant","Host":true}`,
	} {
		if json.Unmarshal([]byte(bad), &rt) == nil || rt != a {
			t.Errorf("accepted invalid key or changed receiver: %s", bad)
		}
	}
}

func TestConcurrentHostTenantKeyRoundTrip(t *testing.T) {
	global, err := kcache.HostKey("a:b", "x/y", "one:two", "three/%")
	must(t, err)
	tenant, err := kcache.NewKey("a:b", "host", "x/y", "one:two", "three/%")
	must(t, err)
	normal, err := kcache.NewKey("a:b", "other", "x/y", "one:two", "three/%")
	must(t, err)
	index := map[kcache.Key]int{global: 1, tenant: 2, normal: 3}
	if len(index) != 3 {
		t.Fatal("aliased key")
	}
	var wg sync.WaitGroup
	for range 16 {
		wg.Go(func() {
			var out kcache.Key
			for _, k := range []kcache.Key{global, tenant, normal, tenant, global} {
				raw, e := json.Marshal(k)
				if e != nil {
					t.Error(e)
					return
				}
				if e := json.Unmarshal(raw, &out); e != nil || index[k] != index[out] {
					t.Error("lost scope", k, out, e)
				}
			}
		})
	}
	wg.Wait()
}

func TestZeroAndNullKeyJSONCompatibility(t *testing.T) {
	var zero kcache.Key
	raw, err := json.Marshal(zero)
	must(t, err)
	if string(raw) != "null" {
		t.Fatalf("zero Key MarshalJSON = %s, want null", raw)
	}
	var decoded kcache.Key
	must(t, json.Unmarshal(raw, &decoded))
	if decoded != zero {
		t.Fatalf("decoded zero Key = %+v, want zero", decoded)
	}

	type holder struct {
		Name string
		Key  kcache.Key
	}
	in := holder{Name: "optional"}
	data, err := json.Marshal(in)
	must(t, err)
	var out holder
	must(t, json.Unmarshal(data, &out))
	if out != in {
		t.Fatalf("holder round-trip = %+v, want %+v", out, in)
	}

	populated, err := kcache.NewKey("ns", "t1", "kind", "id")
	must(t, err)
	keep := populated
	must(t, json.Unmarshal([]byte(" null "), &keep))
	if keep != populated {
		t.Fatalf("unmarshaling null modified populated key: got %+v want %+v", keep, populated)
	}

	partial := kcache.Key{Namespace: "ns"}
	if _, err := json.Marshal(partial); err == nil {
		t.Fatal("partial non-zero Key should fail MarshalJSON")
	}
	if err := json.Unmarshal([]byte(`{"Namespace":"ns","Kind":"kind","ID":"id","Partition":"host","Host":null}`), &keep); err == nil || keep != populated {
		t.Fatalf("Host:null must still be rejected without mutating receiver: err=%v key=%+v", err, keep)
	}
}
