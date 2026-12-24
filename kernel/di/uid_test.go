package di_test

import (
	"context"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/kernel/di"
	"github.com/pangolin-framework/pangolin/kernel/uid"
)

func TestUIDGeneratorDI(t *testing.T) {
	ctx := context.Background()
	if err := di.ProvideUIDGenerator(nil, nil, nil); err == nil {
		t.Fatal("expected nil builder error on ProvideUIDGenerator")
	}
	if err := di.ReplaceUIDGenerator(nil, nil, nil, "test"); err == nil {
		t.Fatal("expected nil builder error on ReplaceUIDGenerator")
	}

	reg, err := di.NewRegistry(time.Second)
	if err != nil {
		t.Fatalf("NewRegistry: %v", err)
	}
	fakeClk := clock.NewFake(time.Date(2026, 12, 24, 9, 30, 0, 0, time.UTC))
	if err := di.ProvideClock(reg, fakeClk); err != nil {
		t.Fatalf("ProvideClock: %v", err)
	}
	if err := di.ProvideUIDGenerator(reg, nil, nil); err != nil {
		t.Fatalf("ProvideUIDGenerator default: %v", err)
	}
	if err := di.ProvideUIDGenerator(reg, nil, nil); err == nil {
		t.Fatal("expected duplicate ProvideUIDGenerator error")
	}

	c, err := reg.Seal(ctx)
	if err != nil {
		t.Fatalf("Seal: %v", err)
	}
	t.Cleanup(func() { _ = c.Close(ctx) })

	gen, err := di.ResolveUIDGenerator(ctx, c)
	if err != nil {
		t.Fatalf("ResolveUIDGenerator: %v", err)
	}
	u1, err := gen.NewUUID()
	if err != nil || u1.Version() != 7 {
		t.Fatalf("default resolved v7 = %s, %v", u1, err)
	}
	// Verify timestamp prefix came from the container's fakeClk.
	wantMs := fakeClk.Now().UnixMilli()
	gotMs := int64(u1[0])<<40 | int64(u1[1])<<32 | int64(u1[2])<<24 | int64(u1[3])<<16 | int64(u1[4])<<8 | int64(u1[5])
	if gotMs != wantMs {
		t.Fatalf("v7 ms=%d, want fakeClk ms=%d", gotMs, wantMs)
	}

	// Replace with deterministic fake.
	reg2, err := di.NewRegistry(time.Second)
	if err != nil {
		t.Fatalf("NewRegistry2: %v", err)
	}
	if err := di.ProvideUIDGenerator(reg2, nil, fakeClk); err != nil {
		t.Fatalf("ProvideUIDGenerator2: %v", err)
	}
	fakeUID := uid.NewFake(uid.MustParse("aaaaaaaa-aaaa-7aaa-8aaa-aaaaaaaaaaaa"))
	if err := di.ReplaceUIDGenerator(reg2, fakeUID, fakeClk, "deterministic test"); err != nil {
		t.Fatalf("ReplaceUIDGenerator: %v", err)
	}
	c2, err := reg2.Seal(ctx)
	if err != nil {
		t.Fatalf("Seal2: %v", err)
	}
	t.Cleanup(func() { _ = c2.Close(ctx) })

	gen2, err := di.ResolveUIDGenerator(ctx, c2)
	if err != nil {
		t.Fatalf("ResolveUIDGenerator2: %v", err)
	}
	u2, err := gen2.NewUUID()
	if err != nil || u2.String() != "aaaaaaaa-aaaa-7aaa-8aaa-aaaaaaaaaaaa" {
		t.Fatalf("replaced uid = %s, %v", u2, err)
	}
}
