package database

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"path/filepath"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/modules/webhook"
	"github.com/pangolin-framework/pangolin/persistence/migration"
	"github.com/pangolin-framework/pangolin/persistence/sqlite"
)

type zeroAffectedRenewRunner struct {
	sqlRunner
}

func (z zeroAffectedRenewRunner) exec(ctx context.Context, q string, args ...any) (int64, error) {
	if _, err := z.sqlRunner.exec(ctx, q, args...); err != nil {
		return 0, err
	}
	return 0, nil
}

func TestRenewDeliveryLeaseSameTimestampClientFoundRows(t *testing.T) {
	ctx := context.Background()
	res, err := sqlite.Open(sqlite.Config{Path: filepath.Join(t.TempDir(), "wh-cfr.db"), MaxOpen: 1})
	if err != nil {
		t.Fatal(err)
	}
	defer res.Pool().Close()
	d := res.Dialect()
	r, err := migration.New(res.Pool(), d, migration.JoinFS(map[string]fs.FS{"wh": MigrationsFor(d.Engine)}), 4700001, 5000000)
	if err != nil {
		t.Fatal(err)
	}
	if err := r.Apply(ctx, []migration.ModuleMigrations{{Module: "wh", Directory: "wh"}}); err != nil {
		t.Fatal(err)
	}
	st, err := NewStore(res.Pool(), d)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	if err := st.CreateSubscription(ctx, webhook.Subscription{
		ID: "s1", TenantID: "t1", ScopeKind: "tenant", ScopeID: "t1",
		TargetURL: "https://example.com/hook", Events: []string{"ev"},
		PrimarySecret: "sec", Active: true, CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatal(err)
	}
	if err := st.EnqueueDelivery(ctx, webhook.Delivery{
		ID: "d1", SubscriptionID: "s1", TenantID: "t1", ScopeKind: "tenant", ScopeID: "t1",
		EventName: "ev", Payload: json.RawMessage(`{}`), Status: webhook.DeliveryPending,
		NextAttemptAt: now, CreatedAt: now,
	}); err != nil {
		t.Fatal(err)
	}
	leaseUntil := now.Add(time.Minute)
	claimed, err := st.ClaimDueDeliveries(ctx, now, leaseUntil, 1)
	if err != nil || len(claimed) != 1 {
		t.Fatalf("claim: %+v %v", claimed, err)
	}

	// Simulate MySQL clientFoundRows=false (UPDATE reports 0 affected rows on identical lease_until):
	// active matching lease MUST succeed instead of returning ErrLeaseLost!
	baseR, _, err := st.runner(ctx)
	if err != nil {
		t.Fatal(err)
	}
	wrapped := zeroAffectedRenewRunner{sqlRunner: baseR}
	if err := st.renewDeliveryLeaseWith(ctx, wrapped, "d1", claimed[0].LeaseToken, now, leaseUntil); err != nil {
		t.Fatalf("active lease with clientFoundRows=false failed: %v", err)
	}
	// Expired lease MUST still return ErrLeaseLost!
	if err := st.renewDeliveryLeaseWith(ctx, wrapped, "d1", claimed[0].LeaseToken, leaseUntil.Add(time.Second), leaseUntil.Add(time.Minute)); !errors.Is(err, webhook.ErrLeaseLost) {
		t.Fatalf("expired lease = %v, want ErrLeaseLost", err)
	}
	// Wrong token MUST still return ErrLeaseLost!
	if err := st.renewDeliveryLeaseWith(ctx, wrapped, "d1", "other-tok", now, leaseUntil); !errors.Is(err, webhook.ErrLeaseLost) {
		t.Fatalf("wrong token = %v, want ErrLeaseLost", err)
	}
	// Missing delivery MUST return ErrLeaseLost!
	if err := st.renewDeliveryLeaseWith(ctx, wrapped, "missing", claimed[0].LeaseToken, now, leaseUntil); !errors.Is(err, webhook.ErrLeaseLost) {
		t.Fatalf("missing = %v, want ErrLeaseLost", err)
	}
}
