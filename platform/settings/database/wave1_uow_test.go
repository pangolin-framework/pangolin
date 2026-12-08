package database_test

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"path/filepath"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/persistence/migration"
	"github.com/pangolin-framework/pangolin/persistence/sqlite"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/platform/settings"
	settingsdb "github.com/pangolin-framework/pangolin/platform/settings/database"
	"github.com/pangolin-framework/pangolin/security/scope"
)

func TestSettingsStoreUOWCommitRollbackAndDeferredPublish(t *testing.T) {
	ctx := context.Background()
	res, err := sqlite.Open(sqlite.Config{
		Path:    filepath.Join(t.TempDir(), "settings_uow.db"),
		MaxOpen: 1,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer res.Pool().Close()
	d := res.Dialect()
	runner, err := migration.New(res.Pool(), d, migration.JoinFS(map[string]fs.FS{
		"settings": settingsdb.MigrationsFor(d.Engine),
	}), 4300002, 5000000)
	if err != nil {
		t.Fatal(err)
	}
	if err := runner.Apply(ctx, []migration.ModuleMigrations{{Module: "settings", Directory: "settings"}}); err != nil {
		t.Fatal(err)
	}

	var published []settings.Change
	store, err := settingsdb.NewStore(res.Pool(), d, settings.PublisherFunc(func(_ context.Context, ch settings.Change) error {
		published = append(published, ch)
		return nil
	}))
	if err != nil {
		t.Fatal(err)
	}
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

	tenantRef := scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"}
	tenantLayer := settings.Layer{Ref: tenantRef}
	reg, err := scope.NewRegistry(func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{Kind: "user", ID: "alice"}, "t1", true
	}, tenantProv{})
	if err != nil {
		t.Fatal(err)
	}
	uowCtx, err := reg.Bind(ctx, tenantRef)
	if err != nil {
		t.Fatal(err)
	}

	// 1. ReadWrite UOW Put + Read + ReadDetailed defers Publish until commit.
	err = mgr.Within(uowCtx, uow.Options{Mode: uow.ReadWrite}, func(txCtx context.Context) error {
		if _, err := store.Put(txCtx, tenantLayer, "theme", json.RawMessage(`"dark"`)); err != nil {
			return err
		}
		if len(published) != 0 {
			t.Fatalf("publish fired before UOW commit: %+v", published)
		}
		snap, err := store.Read(txCtx, []settings.Layer{tenantLayer}, "theme")
		if err != nil || len(snap.Values) != 1 || string(snap.Values[0]) != `"dark"` {
			t.Fatalf("Read inside UOW = (%+v, %v)", snap, err)
		}
		det, err := store.ReadDetailed(txCtx, []settings.Layer{tenantLayer}, "theme")
		if err != nil || string(det.ByLayer[tenantLayer]) != `"dark"` {
			t.Fatalf("ReadDetailed inside UOW = (%+v, %v)", det, err)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("ReadWrite UOW commit: %v", err)
	}
	if len(published) != 1 || published[0].Key != "theme" {
		t.Fatalf("deferred publish after commit = %+v, want 1 event", published)
	}

	// 2. Rollback discards Put AND Delete and does NOT publish!
	sentinel := errors.New("rollback settings")
	err = mgr.Within(uowCtx, uow.Options{Mode: uow.ReadWrite}, func(txCtx context.Context) error {
		if _, err := store.Put(txCtx, tenantLayer, "temp.key", json.RawMessage(`"x"`)); err != nil {
			return err
		}
		if _, err := store.Delete(txCtx, tenantLayer, "theme"); err != nil {
			return err
		}
		return sentinel
	})
	if !errors.Is(err, sentinel) {
		t.Fatalf("rollback UOW err = %v", err)
	}
	if len(published) != 1 {
		t.Fatalf("rolled-back UOW must NOT publish, got %+v", published)
	}
	if snap, err := store.Read(ctx, []settings.Layer{tenantLayer}, "theme"); err != nil || len(snap.Values) != 1 || string(snap.Values[0]) != `"dark"` {
		t.Fatalf("theme should survive rollback, got (%+v, %v)", snap, err)
	}

	// 3. Committed Delete fires deferred publish.
	if err := mgr.Within(uowCtx, uow.Options{Mode: uow.ReadWrite}, func(txCtx context.Context) error {
		_, err := store.Delete(txCtx, tenantLayer, "theme")
		return err
	}); err != nil {
		t.Fatalf("Delete UOW commit: %v", err)
	}
	if len(published) != 2 || published[1].Key != "theme" {
		t.Fatalf("delete deferred publish = %+v", published)
	}

	// 4. ReadOnly UOW rejects Put and Delete.
	err = mgr.Within(uowCtx, uow.Options{Mode: uow.ReadOnly}, func(txCtx context.Context) error {
		if _, err := store.Put(txCtx, tenantLayer, "ro", json.RawMessage(`"no"`)); !errors.Is(err, uow.ErrReadOnly) {
			t.Fatalf("Put in ReadOnly UOW = %v, want ErrReadOnly", err)
		}
		if _, err := store.Delete(txCtx, tenantLayer, "ro"); !errors.Is(err, uow.ErrReadOnly) {
			t.Fatalf("Delete in ReadOnly UOW = %v, want ErrReadOnly", err)
		}
		return nil
	})
	if err != nil && !errors.Is(err, uow.ErrRollbackOnly) {
		t.Fatalf("ReadOnly UOW err = %v", err)
	}
}
