package database_test

import (
	"context"
	"errors"
	"io/fs"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/clock"
	mmt "github.com/pangolin-framework/pangolin/modules/mailtemplate"
	mtdb "github.com/pangolin-framework/pangolin/modules/mailtemplate/database"
	dbport "github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/migration"
	"github.com/pangolin-framework/pangolin/persistence/sqlite"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/security/scope"
)

func TestMailTemplateDatabaseStoreCoverageEdges(t *testing.T) {
	for _, eng := range []dbport.Engine{dbport.EnginePostgres, dbport.EngineMySQL, dbport.EngineSQLite} {
		entries, err := fs.ReadDir(mtdb.MigrationsFor(eng), ".")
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
	runner, err := migration.New(res.Pool(), d, migration.JoinFS(map[string]fs.FS{"mailtemplate": mtdb.MigrationsFor(d.Engine)}), 4990002, 4990002)
	if err != nil {
		t.Fatal(err)
	}
	if err := runner.Apply(ctx, []migration.ModuleMigrations{{Module: "mailtemplate", Directory: "mailtemplate"}}); err != nil {
		t.Fatal(err)
	}
	store, err := mtdb.NewStore(res.Pool(), d)
	if err != nil {
		t.Fatal(err)
	}
	store.Clock = clock.NewFake(time.Date(2026, 12, 26, 10, 0, 0, 0, time.UTC))

	// Missing scope / negative expectedVersion.
	if _, _, err := store.Get(ctx, mmt.KindTemplate, "w", "en"); !errors.Is(err, scope.ErrDenied) {
		t.Fatal(err)
	}
	if _, err := store.Upsert(scopeCtx("t1", "a"), mmt.OverrideRecord{}, -1); !errors.Is(err, mmt.ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := store.ListForName(ctx, mmt.KindTemplate, "w"); !errors.Is(err, scope.ErrDenied) {
		t.Fatal(err)
	}

	// Exercise uowExec queryRow & query inside committed writable UOW.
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
	t1 := scopeCtx("t1", "alice")
	if err := mgr.Within(t1, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
		if _, err := store.Upsert(txCtx, mmt.OverrideRecord{Kind: mmt.KindTemplate, Name: "u", Locale: "en", Subject: "S"}, 0); err != nil {
			return err
		}
		if _, err := store.Upsert(txCtx, mmt.OverrideRecord{Kind: mmt.KindTemplate, Name: "u", Locale: "en", Subject: "S2"}, 1); err != nil {
			return err
		}
		if _, found, err := store.Get(txCtx, mmt.KindTemplate, "u", "en"); err != nil || !found {
			return errors.New("uow get failed")
		}
		if list, err := store.ListForName(txCtx, mmt.KindTemplate, "u"); err != nil || len(list) != 1 {
			return errors.New("uow list failed")
		}
		if err := store.Delete(txCtx, mmt.KindTemplate, "u", "en"); err != nil {
			return err
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	var nilStore *mtdb.Store
	if _, _, err := nilStore.Get(t1, mmt.KindTemplate, "u", "en"); !errors.Is(err, mmt.ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := nilStore.Upsert(t1, mmt.OverrideRecord{}, 0); !errors.Is(err, mmt.ErrInvalid) {
		t.Fatal(err)
	}
	if err := nilStore.Delete(t1, mmt.KindTemplate, "u", "en"); !errors.Is(err, mmt.ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := nilStore.ListForName(t1, mmt.KindTemplate, "u"); !errors.Is(err, mmt.ErrInvalid) {
		t.Fatal(err)
	}
	// Closed DB exercises error paths cleanly.
	closedRes, err := sqlite.Open(sqlite.Config{Path: ":memory:", MaxOpen: 1})
	if err != nil {
		t.Fatal(err)
	}
	closedStore, _ := mtdb.NewStore(closedRes.Pool(), closedRes.Dialect())
	_ = closedRes.Pool().Close()
	if _, _, err := closedStore.Get(t1, mmt.KindTemplate, "u", "en"); err == nil {
		t.Fatal("expected error on closed DB")
	}
	if _, err := closedStore.Upsert(t1, mmt.OverrideRecord{Kind: mmt.KindTemplate, Name: "u", Locale: "en"}, 0); err == nil {
		t.Fatal("expected error on closed DB")
	}
	if err := closedStore.Delete(t1, mmt.KindTemplate, "u", "en"); err == nil {
		t.Fatal("expected error on closed DB")
	}
	if _, err := closedStore.ListForName(t1, mmt.KindTemplate, "u"); err == nil {
		t.Fatal("expected error on closed DB")
	}
}
