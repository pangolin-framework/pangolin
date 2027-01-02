package database_test

import (
	"context"
	"errors"
	"io/fs"
	"strings"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/application/paging"
	"github.com/pangolin-framework/pangolin/kernel/clock"
	mmail "github.com/pangolin-framework/pangolin/modules/mail"
	maildb "github.com/pangolin-framework/pangolin/modules/mail/database"
	dbport "github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/migration"
	"github.com/pangolin-framework/pangolin/persistence/sqlite"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/security/scope"
)

func TestMailDatabaseStoreCoverageEdges(t *testing.T) {
	// Exercise MigrationsFor for all 3 engines.
	for _, eng := range []dbport.Engine{dbport.EnginePostgres, dbport.EngineMySQL, dbport.EngineSQLite} {
		entries, err := fs.ReadDir(maildb.MigrationsFor(eng), ".")
		if err != nil || len(entries) == 0 {
			t.Fatalf("MigrationsFor(%v): entries=%v err=%v", eng, entries, err)
		}
	}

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
	store, err := maildb.NewStore(res.Pool(), d)
	if err != nil {
		t.Fatal(err)
	}
	store.Clock = clock.NewFake(time.Date(2026, 12, 26, 10, 0, 0, 0, time.UTC))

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

	t1 := scopeCtx("t-1", "alice")
	// Missing scope and invalid arguments.
	if _, _, err := store.Create(ctx, mmail.DeliveryRecord{ID: "x"}); !errors.Is(err, scope.ErrDenied) {
		t.Fatal(err)
	}
	if _, err := store.GetByID(t1, " "); !errors.Is(err, mmail.ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := store.UpdateState(t1, "x", 0, mmail.StatusSent, 1, "", nil); !errors.Is(err, mmail.ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := store.UpdateState(t1, "missing", 1, mmail.StatusSent, 1, "", nil); !errors.Is(err, mmail.ErrNotFound) {
		t.Fatal(err)
	}
	if _, found, err := store.GetByIdempotencyKey(t1, " "); err != nil || found {
		t.Fatalf("blank idem key: found=%v err=%v", found, err)
	}
	if _, found, err := store.GetByIdempotencyKey(t1, "nope"); err != nil || found {
		t.Fatalf("missing idem key: found=%v err=%v", found, err)
	}
	if _, err := store.List(t1, mmail.ListDeliveriesRequest{Page: paging.PageRequest{Cursor: "nope"}}); !errors.Is(err, paging.ErrCursorInvalid) {
		t.Fatal(err)
	}

	// Exercise uowExec queryRow & query inside a committed writable UOW.
	if err := mgr.Within(t1, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
		sentNow := store.Clock.Now()
		rec, created, err := store.Create(txCtx, mmail.DeliveryRecord{
			ID: "uow_1", IdempotencyKey: "uk1", Status: mmail.StatusSent,
			FromAddress: "a@example.com", Recipients: []string{"b@example.com"}, Subject: "UOW",
			SentAt: &sentNow,
		})
		if err != nil || !created {
			return err
		}
		if _, err := store.GetByID(txCtx, rec.ID); err != nil {
			return err
		}
		if _, err := store.UpdateState(txCtx, rec.ID, rec.Version, mmail.StatusFailed, 2, strings.Repeat("e", 300), nil); err != nil {
			return err
		}
		if _, _, err := store.GetByIdempotencyKey(txCtx, "uk1"); err != nil {
			return err
		}
		page, err := store.List(txCtx, mmail.ListDeliveriesRequest{Page: paging.PageRequest{Limit: 10, Sorts: []paging.SortField{{Field: "created_at", Desc: false}, {Field: "id", Desc: false}}}})
		if err != nil || len(page.Items) != 1 {
			return errors.New("uow list failed")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	var nilStore *maildb.Store
	if _, _, err := nilStore.Create(t1, mmail.DeliveryRecord{}); !errors.Is(err, mmail.ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := nilStore.GetByID(t1, "x"); !errors.Is(err, mmail.ErrInvalid) {
		t.Fatal(err)
	}
	if _, _, err := nilStore.GetByIdempotencyKey(t1, "k"); !errors.Is(err, mmail.ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := nilStore.UpdateState(t1, "x", 1, mmail.StatusSent, 1, "", nil); !errors.Is(err, mmail.ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := nilStore.List(t1, mmail.ListDeliveriesRequest{}); !errors.Is(err, mmail.ErrInvalid) {
		t.Fatal(err)
	}
	// Empty result slice branch when offset exceeds total.
	pEmpty, err := store.List(t1, mmail.ListDeliveriesRequest{Page: paging.PageRequest{Offset: 50}})
	if err != nil || len(pEmpty.Items) != 0 {
		t.Fatalf("pEmpty=%+v err=%v", pEmpty, err)
	}
	// Closed DB forces error paths cleanly.
	closedRes, err := sqlite.Open(sqlite.Config{Path: ":memory:", MaxOpen: 1})
	if err != nil {
		t.Fatal(err)
	}
	closedStore, _ := maildb.NewStore(closedRes.Pool(), closedRes.Dialect())
	_ = closedRes.Pool().Close()
	if _, _, err := closedStore.Create(t1, mmail.DeliveryRecord{ID: "c1"}); err == nil {
		t.Fatal("expected error on closed DB")
	}
	if _, err := closedStore.GetByID(t1, "c1"); err == nil {
		t.Fatal("expected error on closed DB")
	}
	if _, _, err := closedStore.GetByIdempotencyKey(t1, "k1"); err == nil {
		t.Fatal("expected error on closed DB")
	}
	if _, err := closedStore.UpdateState(t1, "c1", 1, mmail.StatusSent, 1, "", nil); err == nil {
		t.Fatal("expected error on closed DB")
	}
	if _, err := closedStore.List(t1, mmail.ListDeliveriesRequest{}); err == nil {
		t.Fatal("expected error on closed DB")
	}
	// Duplicate idempotency key inside UOW returns existing row; bad scan values return errors.
	if err := mgr.Within(t1, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
		dup, created, err := store.Create(txCtx, mmail.DeliveryRecord{
			ID: "uow_dup", IdempotencyKey: "uk1", Status: mmail.StatusQueued,
			FromAddress: "a@example.com", Recipients: []string{"b@example.com"}, Subject: "DUP",
		})
		if err != nil || created || dup.ID != "uow_1" {
			return errors.New("expected uow idempotent return")
		}
		if _, err := store.UpdateState(txCtx, "missing", 1, mmail.StatusSent, 1, "", nil); !errors.Is(err, mmail.ErrNotFound) {
			return errors.New("expected ErrNotFound in UOW")
		}
		if _, err := store.UpdateState(txCtx, "uow_1", 99, mmail.StatusSent, 1, "", nil); !errors.Is(err, mmail.ErrConflict) {
			return errors.New("expected ErrConflict in UOW")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := res.Pool().ExecContext(ctx, "UPDATE pangolin_mail_deliveries SET recipients_json = '{bad' WHERE id = 'uow_1'"); err != nil {
		t.Fatal(err)
	}
	if _, err := store.GetByID(t1, "uow_1"); err == nil {
		t.Fatal("expected JSON scan error")
	}
	if _, err := res.Pool().ExecContext(ctx, "UPDATE pangolin_mail_deliveries SET recipients_json = '[]', created_at = 'not-a-ts' WHERE id = 'uow_1'"); err != nil {
		t.Fatal(err)
	}
	if _, err := store.GetByID(t1, "uow_1"); err == nil {
		t.Fatal("expected created_at parse error")
	}
	if _, err := res.Pool().ExecContext(ctx, "UPDATE pangolin_mail_deliveries SET created_at = '2026-12-26T10:00:00Z', updated_at = 'not-a-ts' WHERE id = 'uow_1'"); err != nil {
		t.Fatal(err)
	}
	if _, err := store.GetByID(t1, "uow_1"); err == nil {
		t.Fatal("expected updated_at parse error")
	}
	if _, err := res.Pool().ExecContext(ctx, "UPDATE pangolin_mail_deliveries SET updated_at = '2026-12-26T10:00:00Z', sent_at = 'not-a-ts' WHERE id = 'uow_1'"); err != nil {
		t.Fatal(err)
	}
	if _, err := store.GetByID(t1, "uow_1"); err == nil {
		t.Fatal("expected sent_at parse error")
	}
}
