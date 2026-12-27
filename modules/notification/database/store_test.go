package database_test

import (
	"context"
	"errors"
	"io/fs"
	"path/filepath"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/modules/notification"
	ndb "github.com/pangolin-framework/pangolin/modules/notification/database"
	dbport "github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/migration"
	"github.com/pangolin-framework/pangolin/persistence/sqlite"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/security/scope"
)

func TestNotificationStoreSQLiteInboxAndPreferences(t *testing.T) {
	ctx := context.Background()
	for _, eng := range []dbport.Engine{dbport.EnginePostgres, dbport.EngineMySQL, dbport.EngineSQLite} {
		if entries, err := fs.ReadDir(ndb.MigrationsFor(eng), "."); err != nil || len(entries) != 1 {
			t.Fatalf("MigrationsFor(%s): %v %v", eng, entries, err)
		}
	}
	if _, err := ndb.NewStore(nil, dbport.SQLiteDialect); !errors.Is(err, notification.ErrInvalid) {
		t.Fatal(err)
	}
	res, err := sqlite.Open(sqlite.Config{Path: filepath.Join(t.TempDir(), "ntf.db"), MaxOpen: 2})
	if err != nil {
		t.Fatal(err)
	}
	defer res.Pool().Close()
	r, _ := migration.New(res.Pool(), dbport.SQLiteDialect, migration.JoinFS(map[string]fs.FS{"ntf": ndb.MigrationsFor(dbport.EngineSQLite)}), 4960007, 5000000)
	if err := r.Apply(ctx, []migration.ModuleMigrations{{Module: "ntf", Directory: "ntf"}}); err != nil {
		t.Fatal(err)
	}
	st, _ := ndb.NewStore(res.Pool(), dbport.SQLiteDialect)
	mgr, _ := uow.NewManager(res, uow.DefaultOptions{
		DefaultTimeout: 5 * time.Second, CleanupTimeout: 2 * time.Second, HookTimeout: 2 * time.Second,
		MaxRequiresNewDepth: 2, DefaultIsolation: uow.Serializable,
	})
	idFn := func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{Kind: "user", ID: "alice"}, "t1", true
	}
	sReg, _ := scope.NewRegistry(idFn, scope.TenantScopeProvider{Identity: idFn})
	aCtx, _ := sReg.Bind(ctx, scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"})
	alice := scope.PrincipalRef{Kind: "user", ID: "alice"}
	now := time.Date(2026, 12, 25, 0, 0, 0, 0, time.UTC)

	if err := mgr.Within(aCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(uCtx context.Context) error {
		if err := st.InsertMessage(uCtx, notification.Message{ID: "m1", TenantID: "t1", ScopeKind: "tenant", ScopeID: "t1", Recipient: alice, Category: "sys", Severity: "info", Title: "T1", CreatedAt: now}); err != nil {
			return err
		}
		if err := st.InsertMessage(uCtx, notification.Message{ID: "m2", TenantID: "t1", ScopeKind: "tenant", ScopeID: "t1", Recipient: alice, Category: "sys", Severity: "warn", Title: "T2", CreatedAt: now.Add(time.Minute)}); err != nil {
			return err
		}
		if err := st.MarkRead(uCtx, alice, "m1", now.Add(2*time.Minute)); err != nil {
			return err
		}
		if err := st.SetPreference(uCtx, alice, "sys", "email", false, now); err != nil {
			return err
		}
		return st.SetPreference(uCtx, alice, "sys", "email", true, now.Add(time.Minute))
	}); err != nil {
		t.Fatal(err)
	}
	unread, err := st.UnreadCount(aCtx, alice)
	if err != nil || unread != 1 {
		t.Fatalf("UnreadCount = (%d, %v), want 1", unread, err)
	}
	list, err := st.ListInbox(aCtx, alice, true, 0, -1)
	if err != nil || len(list) != 1 || list[0].ID != "m2" {
		t.Fatalf("ListInbox(unreadOnly) = (%+v, %v)", list, err)
	}
	all, err := st.ListInbox(aCtx, alice, false, 500, 0)
	if err != nil || len(all) != 2 || all[1].ReadAt == nil {
		t.Fatalf("ListInbox(all) = (%+v, %v)", all, err)
	}
	en, ok, err := st.GetPreference(aCtx, alice, "sys", "email")
	if err != nil || !ok || !en {
		t.Fatalf("GetPreference = (%v, %v, %v)", en, ok, err)
	}
	if _, ok, err := st.GetPreference(aCtx, alice, "sys", "missing"); err != nil || ok {
		t.Fatal(err)
	}
	if err := mgr.Within(aCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(uCtx context.Context) error {
		n, err := st.MarkAllRead(uCtx, alice, now.Add(3*time.Minute))
		if err != nil || n != 1 {
			t.Fatalf("MarkAllRead = (%d, %v)", n, err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	// Missing scope denied + MySQL upsert branch.
	if _, err := st.UnreadCount(ctx, alice); !errors.Is(err, scope.ErrDenied) {
		t.Fatal(err)
	}
	mySt, _ := ndb.NewStore(res.Pool(), dbport.MySQLDialect)
	_ = mgr.Within(aCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(uCtx context.Context) error {
		_ = mySt.SetPreference(uCtx, alice, "sys", "email", false, now)
		return nil
	})
	// Active UOW reads, closed UOW, missing scope, outside UOW, read-only UOW, corrupt bool, closed DB.
	var closedCtx context.Context
	if err := mgr.Within(aCtx, uow.Options{Mode: uow.ReadOnly, Transaction: uow.Transactional}, func(uCtx context.Context) error {
		closedCtx = uCtx
		if _, err := st.UnreadCount(uCtx, alice); err != nil {
			return err
		}
		if _, err := st.ListInbox(uCtx, alice, false, 10, 0); err != nil {
			return err
		}
		if _, _, err := st.GetPreference(uCtx, alice, "sys", "email"); err != nil {
			return err
		}
		if err := st.InsertMessage(uCtx, notification.Message{ID: "ro"}); !errors.Is(err, uow.ErrReadOnly) {
			t.Fatal(err)
		}
		return nil
	}); err != nil && !errors.Is(err, uow.ErrRollbackOnly) {
		t.Fatal(err)
	}
	if err := st.InsertMessage(aCtx, notification.Message{ID: "no-uow"}); !errors.Is(err, uow.ErrRequired) {
		t.Fatal(err)
	}
	if _, err := st.ListInbox(ctx, alice, false, 10, 0); !errors.Is(err, scope.ErrDenied) {
		t.Fatal(err)
	}
	if err := st.MarkRead(ctx, alice, "m1", now); !errors.Is(err, scope.ErrDenied) {
		t.Fatal(err)
	}
	if err := st.MarkRead(aCtx, alice, "m1", now); !errors.Is(err, uow.ErrRequired) {
		t.Fatal(err)
	}
	if _, err := st.MarkAllRead(ctx, alice, now); !errors.Is(err, scope.ErrDenied) {
		t.Fatal(err)
	}
	if _, err := st.MarkAllRead(aCtx, alice, now); !errors.Is(err, uow.ErrRequired) {
		t.Fatal(err)
	}
	if err := st.SetPreference(ctx, alice, "sys", "email", true, now); !errors.Is(err, scope.ErrDenied) {
		t.Fatal(err)
	}
	if err := st.SetPreference(aCtx, alice, "sys", "email", true, now); !errors.Is(err, uow.ErrRequired) {
		t.Fatal(err)
	}
	if _, _, err := st.GetPreference(ctx, alice, "sys", "email"); !errors.Is(err, scope.ErrDenied) {
		t.Fatal(err)
	}
	if _, err := st.UnreadCount(closedCtx, alice); !errors.Is(err, uow.ErrClosed) {
		t.Fatal(err)
	}
	if _, err := st.ListInbox(closedCtx, alice, false, 10, 0); !errors.Is(err, uow.ErrClosed) {
		t.Fatal(err)
	}
	if _, _, err := st.GetPreference(closedCtx, alice, "sys", "email"); !errors.Is(err, uow.ErrClosed) {
		t.Fatal(err)
	}
	_ = res.Pool().Close()
	if _, err := st.ListInbox(aCtx, alice, false, 10, 0); err == nil {
		t.Fatal("expected closed DB ListInbox error")
	}
	if _, err := st.UnreadCount(aCtx, alice); err == nil {
		t.Fatal("expected closed DB UnreadCount error")
	}
}
