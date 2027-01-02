package database_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/application/paging"
	"github.com/pangolin-framework/pangolin/kernel/clock"
	mmail "github.com/pangolin-framework/pangolin/modules/mail"
	maildb "github.com/pangolin-framework/pangolin/modules/mail/database"
	"github.com/pangolin-framework/pangolin/persistence/migration"
	"github.com/pangolin-framework/pangolin/persistence/sqlite"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/security/scope"
	"io/fs"
)

func scopeCtx(tenant, user string) context.Context {
	idFn := func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{Kind: "user", ID: user}, tenant, true
	}
	reg, _ := scope.NewRegistry(idFn, scope.TenantScopeProvider{Identity: idFn})
	ctx, _ := reg.Bind(context.Background(), scope.ScopeRef{TenantID: tenant, Kind: "tenant", ID: tenant})
	return ctx
}

func TestMailDatabaseStoreSQLiteCRUDIsolationAndUOW(t *testing.T) {
	ctx := context.Background()
	res, err := sqlite.Open(sqlite.Config{Path: ":memory:", MaxOpen: 1})
	if err != nil {
		t.Fatal(err)
	}
	defer res.Pool().Close()
	d := res.Dialect()
	runner, err := migration.New(res.Pool(), d, migration.JoinFS(map[string]fs.FS{"mail": maildb.MigrationsFor(d.Engine)}), 4990001, 4990001)
	if err != nil {
		t.Fatal(err)
	}
	if err := runner.Apply(ctx, []migration.ModuleMigrations{{Module: "mail", Directory: "mail"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := maildb.NewStore(nil, d); !errors.Is(err, mmail.ErrInvalid) {
		t.Fatal(err)
	}
	clk := clock.NewFake(time.Date(2026, 12, 26, 10, 0, 0, 0, time.UTC))
	store, err := maildb.NewStore(res.Pool(), d)
	if err != nil {
		t.Fatal(err)
	}
	store.Clock = clk

	t1 := scopeCtx("t-1", "alice")
	t2 := scopeCtx("t-2", "bob")

	// Standalone Create + idempotency dedup + cross-tenant isolation.
	rec1, created, err := store.Create(t1, mmail.DeliveryRecord{
		ID: "ml_1", IdempotencyKey: "k1", Status: mmail.StatusQueued,
		FromAddress: "a@example.com", Recipients: []string{"b@example.com"}, Subject: "S1",
	})
	if err != nil || !created || rec1.Version != 1 {
		t.Fatalf("Create 1: rec=%+v created=%v err=%v", rec1, created, err)
	}
	dup, created, err := store.Create(t1, mmail.DeliveryRecord{
		ID: "ml_1_dup", IdempotencyKey: "k1", Status: mmail.StatusQueued,
		FromAddress: "a@example.com", Recipients: []string{"b@example.com"}, Subject: "S1",
	})
	if err != nil || created || dup.ID != "ml_1" {
		t.Fatalf("Idempotent Create: rec=%+v created=%v err=%v", dup, created, err)
	}
	if _, err := store.GetByID(t2, "ml_1"); !errors.Is(err, mmail.ErrNotFound) {
		t.Fatalf("cross-tenant GetByID = %v, want ErrNotFound", err)
	}
	if _, found, err := store.GetByIdempotencyKey(t1, "k1"); err != nil || !found {
		t.Fatalf("GetByIdempotencyKey failed: found=%v err=%v", found, err)
	}

	// UpdateState with optimistic CAS.
	sentAt := clk.Now().Add(time.Second)
	upd, err := store.UpdateState(t1, "ml_1", 1, mmail.StatusSent, 1, "", &sentAt)
	if err != nil || upd.Version != 2 || upd.Status != mmail.StatusSent || upd.SentAt == nil {
		t.Fatalf("UpdateState: %+v err=%v", upd, err)
	}
	if _, err := store.UpdateState(t1, "ml_1", 1, mmail.StatusFailed, 2, "stale", nil); !errors.Is(err, mmail.ErrConflict) {
		t.Fatalf("expected ErrConflict, got %v", err)
	}

	// Non-idempotent rows with empty IdempotencyKey must not collide.
	clk.Advance(time.Second)
	if _, created, err := store.Create(t1, mmail.DeliveryRecord{ID: "ml_2", Status: mmail.StatusQueued, FromAddress: "a@example.com", Recipients: []string{"c@example.com"}, Subject: "S2"}); err != nil || !created {
		t.Fatalf("Create 2: created=%v err=%v", created, err)
	}
	clk.Advance(time.Second)
	if _, created, err := store.Create(t1, mmail.DeliveryRecord{ID: "ml_3", Status: mmail.StatusFailed, FromAddress: "a@example.com", Recipients: []string{"d@example.com"}, Subject: "S3"}); err != nil || !created {
		t.Fatalf("Create 3: created=%v err=%v", created, err)
	}

	// Paging + cursor + status filter.
	p1, err := store.List(t1, mmail.ListDeliveriesRequest{Page: paging.PageRequest{Limit: 2}})
	if err != nil || len(p1.Items) != 2 || !p1.HasMore || p1.Total != 3 {
		t.Fatalf("List p1: %+v err=%v", p1, err)
	}
	p2, err := store.List(t1, mmail.ListDeliveriesRequest{Page: paging.PageRequest{Limit: 2, Cursor: p1.NextCursor}})
	if err != nil || len(p2.Items) != 1 || p2.HasMore {
		t.Fatalf("List p2: %+v err=%v", p2, err)
	}
	pf, err := store.List(t1, mmail.ListDeliveriesRequest{Status: mmail.StatusFailed})
	if err != nil || len(pf.Items) != 1 || pf.Items[0].ID != "ml_3" {
		t.Fatalf("List filtered: %+v err=%v", pf, err)
	}

	// Active UOW rollback leaves zero rows persisted (SQLite MaxOpen(1) safe).
	mgr, err := uow.NewManager(res, uow.DefaultOptions{
		DefaultTimeout:      5 * time.Second,
		CleanupTimeout:      2 * time.Second,
		HookTimeout:         2 * time.Second,
		MaxRequiresNewDepth: 2,
		DefaultIsolation:    uow.Serializable,
	})
	if err != nil {
		t.Fatal(err)
	}
	rbErr := errors.New("abort")
	_ = mgr.Within(t1, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
		if _, _, err := store.Create(txCtx, mmail.DeliveryRecord{ID: "ml_rb", Status: mmail.StatusQueued, FromAddress: "a@example.com", Recipients: []string{"x@example.com"}, Subject: "RB"}); err != nil {
			return err
		}
		return rbErr
	})
	if _, err := store.GetByID(t1, "ml_rb"); !errors.Is(err, mmail.ErrNotFound) {
		t.Fatalf("rolled-back row survived: %v", err)
	}
}
