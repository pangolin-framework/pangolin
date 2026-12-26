package redis

import (
	"bytes"
	"testing"
	"time"

	kcache "github.com/pangolin-framework/pangolin/kernel/cache"
)

func TestRegressionRedisData(t *testing.T) {
	ctx := t.Context()
	backend := newFakeRedis()
	c, err := NewKernelCache(backend, WithPrefix(""))
	if err != nil {
		t.Fatal(err)
	}
	key, err := kcache.NewKey("app", "tenant", "data", "legacy")
	if err != nil {
		t.Fatal(err)
	}
	ek, err := c.fullKey(key)
	if err != nil {
		t.Fatal(err)
	}
	// Literal bytes saved by the old raw writer. Do not construct with the current encoder.
	raw := []byte("\x00PGKC1\x00\x011234567890abcdefpayload")
	backend.kv[ek] = bytes.Clone(raw)
	verify := func() {
		t.Helper()
		one, ok, err := c.Get(ctx, key)
		if err != nil || !ok {
			t.Fatal(ok, err)
		}
		many, err := c.GetMany(ctx, []kcache.Key{key})
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(one, raw) || !bytes.Equal(many[key], raw) {
			t.Fatalf("old=%d Get=%d GetMany=%d", len(raw), len(one), len(many[key]))
		}
	}
	verify()
	// Even a long raw payload sharing the current prefix is not a frame.
	raw = append([]byte("\x00PGKC2\x00\x01"), make([]byte, 256)...)
	backend.kv[ek] = bytes.Clone(raw)
	verify()
	if err := c.Set(ctx, key, raw, time.Minute); err != nil {
		t.Fatal(err)
	}
	verify()
}
