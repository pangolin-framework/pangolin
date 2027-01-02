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
	"github.com/pangolin-framework/pangolin/persistence/migration"
	"github.com/pangolin-framework/pangolin/persistence/sqlite"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/security/scope"
)

func scopeCtx(tenant, user string) context.Context {
	idFn := func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{Kind: "user", ID: user}, tenant, true
	}
	reg, _ := scope.NewRegistry(idFn, scope.TenantScopeProvider{Identity: idFn})
	ctx, _ := reg.Bind(context.Background(), scope.ScopeRef{TenantID: tenant, Kind: "tenant", ID: tenant})
	return ctx
}

func TestMailTemplateDatabaseStoreSQLiteCASAndIsolation(t *testing.T) {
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
	if _, err := mtdb.NewStore(nil, d); !errors.Is(err, mmt.ErrInvalid) {
		t.Fatal(err)
	}
	clk := clock.NewFake(time.Date(2026, 12, 26, 10, 0, 0, 0, time.UTC))
	store, err := mtdb.NewStore(res.Pool(), d)
	if err != nil {
		t.Fatal(err)
	}
	store.Clock = clk

	t1 := scopeCtx("t-1", "alice")
	t2 := scopeCtx("t-2", "bob")

	v1, err := store.Upsert(t1, mmt.OverrideRecord{
		Kind: mmt.KindTemplate, Name: "welcome", Locale: "zh_TW",
		Subject: "你好", HTMLBody: "<p>你好</p>", TextBody: "你好", UpdatedBy: "alice",
	}, 0)
	if err != nil || v1.Version != 1 || v1.Locale != "zh-TW" {
		t.Fatalf("Upsert v1: %+v err=%v", v1, err)
	}
	// Cross-tenant isolation.
	if _, found, err := store.Get(t2, mmt.KindTemplate, "welcome", "zh-TW"); err != nil || found {
		t.Fatalf("cross-tenant Get: found=%v err=%v", found, err)
	}
	// CAS update succeeds on matching version, fails on stale version.
	v2, err := store.Upsert(t1, mmt.OverrideRecord{
		Kind: mmt.KindTemplate, Name: "welcome", Locale: "zh-TW",
		Subject: "歡迎", HTMLBody: "<p>歡迎</p>", TextBody: "歡迎", UpdatedBy: "alice",
	}, 1)
	if err != nil || v2.Version != 2 {
		t.Fatalf("Upsert v2: %+v err=%v", v2, err)
	}
	if _, err := store.Upsert(t1, mmt.OverrideRecord{
		Kind: mmt.KindTemplate, Name: "welcome", Locale: "zh-TW", Subject: "Stale",
	}, 1); !errors.Is(err, mmt.ErrConflict) {
		t.Fatalf("expected ErrConflict, got %v", err)
	}
	list, err := store.ListForName(t1, mmt.KindTemplate, "welcome")
	if err != nil || len(list) != 1 || list[0].Version != 2 {
		t.Fatalf("ListForName: %+v err=%v", list, err)
	}
	// Rollback inside UOW leaves override intact.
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
	_ = mgr.Within(t1, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
		if err := store.Delete(txCtx, mmt.KindTemplate, "welcome", "zh-TW"); err != nil {
			return err
		}
		return errors.New("rollback")
	})
	if got, found, err := store.Get(t1, mmt.KindTemplate, "welcome", "zh-TW"); err != nil || !found || got.Version != 2 {
		t.Fatalf("delete survived rollback: %+v found=%v err=%v", got, found, err)
	}
	if err := store.Delete(t1, mmt.KindTemplate, "welcome", "zh-TW"); err != nil {
		t.Fatal(err)
	}
	if err := store.Delete(t1, mmt.KindTemplate, "welcome", "zh-TW"); !errors.Is(err, mmt.ErrNotFound) {
		t.Fatalf("second Delete = %v, want ErrNotFound", err)
	}
}
