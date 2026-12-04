package database_test

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"path/filepath"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/modules/webhook"
	whdb "github.com/pangolin-framework/pangolin/modules/webhook/database"
	dbport "github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/migration"
	"github.com/pangolin-framework/pangolin/persistence/sqlite"
)

func TestSQLiteWebhookStore(t *testing.T) {
	if _, err := whdb.NewStore(nil, dbport.Dialect{Engine: dbport.EngineSQLite}); !errors.Is(err, webhook.ErrInvalid) {
		t.Fatal(err)
	}
	res, err := sqlite.Open(sqlite.Config{Path: filepath.Join(t.TempDir(), "wh.db"), MaxOpen: 2})
	if err != nil {
		t.Fatal(err)
	}
	defer res.Pool().Close()
	d := res.Dialect()
	r, _ := migration.New(res.Pool(), d, migration.JoinFS(map[string]fs.FS{
		"wh": whdb.MigrationsFor(d.Engine),
	}), 4700006, 5000000)
	ctx := context.Background()
	if err := r.Apply(ctx, []migration.ModuleMigrations{{Module: "wh", Directory: "wh"}}); err != nil {
		t.Fatal(err)
	}
	st, _ := whdb.NewStore(res.Pool(), d)
	now := time.Now().UTC().Truncate(time.Microsecond)
	exp := now.Add(time.Hour)
	sub := webhook.Subscription{
		ID: "s1", TenantID: "t1", ScopeKind: "tenant", ScopeID: "t1",
		TargetURL: "https://example.com/hook", Events: []string{"a.b"},
		PrimarySecret: "whsec_1", SecondarySecret: "whsec_0", SecondaryExpiresAt: &exp,
		Active: true, CreatedAt: now, UpdatedAt: now,
	}
	if err := st.CreateSubscription(ctx, sub); err != nil {
		t.Fatal(err)
	}
	got, ok, err := st.GetSubscription(ctx, "t1", "s1")
	if err != nil || !ok || got.TargetURL != sub.TargetURL {
		t.Fatalf("GetSubscription: %+v %v %v", got, ok, err)
	}
	active, err := st.FindActiveSubscriptions(ctx, "t1", "a.b")
	if err != nil || len(active) != 1 {
		t.Fatalf("FindActive: %+v %v", active, err)
	}
	sub.ConsecutiveFailures = 2
	if err := st.UpdateSubscription(ctx, sub); err != nil {
		t.Fatal(err)
	}

	del := webhook.Delivery{
		ID: "d1", SubscriptionID: "s1", TenantID: "t1", EventName: "a.b",
		Payload: json.RawMessage(`{}`), Status: webhook.DeliveryPending,
		NextAttemptAt: now, CreatedAt: now,
	}
	if err := st.EnqueueDelivery(ctx, del); err != nil {
		t.Fatal(err)
	}
	due, err := st.ListDueDeliveries(ctx, now.Add(time.Second), 10)
	if err != nil || len(due) != 1 {
		t.Fatalf("ListDue: %+v %v", due, err)
	}
	del.Status = webhook.DeliverySucceeded
	del.CompletedAt = &now
	if err := st.UpdateDelivery(ctx, del); err != nil {
		t.Fatal(err)
	}
	list, err := st.ListSubscriptionDeliveries(ctx, "t1", "s1", 10)
	if err != nil || len(list) != 1 {
		t.Fatalf("ListSubDeliveries: %+v %v", list, err)
	}
	if pruned, err := st.PruneDeliveries(ctx, now.Add(time.Minute)); err != nil || pruned != 1 {
		t.Fatalf("Prune: %d %v", pruned, err)
	}
	if err := st.DeleteSubscription(ctx, "t1", "s1"); err != nil {
		t.Fatal(err)
	}
	for _, eng := range []dbport.Engine{dbport.EnginePostgres, dbport.EngineMySQL, dbport.EngineSQLite} {
		if entries, err := fs.ReadDir(whdb.MigrationsFor(eng), "."); err != nil || len(entries) != 1 {
			t.Fatalf("migrations for %s: %v %v", eng, entries, err)
		}
	}
	if _, ok, err := st.GetSubscription(ctx, "t1", "missing"); err != nil || ok {
		t.Fatal(ok, err)
	}
	if list, err := st.ListSubscriptionDeliveries(ctx, "t1", "s1", 0); err != nil || len(list) != 0 {
		t.Fatal(list, err)
	}
	// Closed DB errors.
	_ = res.Pool().Close()
	if _, _, err := st.GetSubscription(ctx, "t1", "s1"); err == nil {
		t.Fatal("expected error")
	}
	if _, err := st.ListSubscriptions(ctx, "t1"); err == nil {
		t.Fatal("expected error")
	}
	if _, err := st.FindActiveSubscriptions(ctx, "t1", "a.b"); err == nil {
		t.Fatal("expected error")
	}
	if _, err := st.ListDueDeliveries(ctx, now, 10); err == nil {
		t.Fatal("expected error")
	}
	if _, err := st.ListSubscriptionDeliveries(ctx, "t1", "s1", 10); err == nil {
		t.Fatal("expected error")
	}
	if _, err := st.PruneDeliveries(ctx, now); err == nil {
		t.Fatal("expected error")
	}
}
