package pii_test

import (
	"context"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/security/keyring"
	"github.com/pangolin-framework/pangolin/security/pii"
)

func FuzzPIICodecAndBlindIndex(f *testing.F) {
	f.Add("t-alpha", "customers", "email", "alice@example.com")
	f.Add("t-beta", "orders", "phone", "0912-345-678")
	f.Add("t1", "tbl", "col", "")

	clk := clock.NewFake(time.Date(2026, 12, 25, 0, 0, 0, 0, time.UTC))
	mem, _ := keyring.NewMemoryStore()
	kr, _ := keyring.NewManager(mem, keyring.WithClock(clk))
	_, _ = kr.EnsureActive(context.Background(), pii.PurposeEncryption, keyring.AlgAES256GCM)
	_, _ = kr.EnsureActive(context.Background(), pii.PurposeBlindIndex, keyring.AlgHS256)
	codec, _ := pii.NewCodec(kr)

	f.Fuzz(func(t *testing.T, tenant, table, col, val string) {
		ctx := context.Background()
		ct, err := codec.Encrypt(ctx, tenant, table, col, val)
		if err != nil {
			return
		}
		got, err := codec.Decrypt(ctx, tenant, table, col, ct)
		if err != nil || got != val {
			t.Fatalf("roundtrip mismatch: got=%q want=%q err=%v", got, val, err)
		}
		if _, err := codec.BlindIndex(ctx, tenant, col, val, nil, 32); err != nil {
			t.Fatalf("BlindIndex failed on valid inputs: %v", err)
		}
	})
}
