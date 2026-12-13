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

type auditScopeProv struct{}

func (auditScopeProv) Kinds() []string { return []string{"tenant"} }
func (auditScopeProv) Resolve(_ context.Context, p scope.PrincipalRef, ref scope.ScopeRef) (scope.ScopeBinding, error) {
	return scope.ScopeBinding{Ref: ref, Principal: p, AuthorityRevision: "1"}, nil
}
func (auditScopeProv) Authorize(context.Context, scope.ScopeBinding, string) error { return nil }

func openAuditSettingsDB(t *testing.T) (*sqlite.Resource, *settingsdb.Store, uow.UnitOfWorkManager, context.Context) {
	t.Helper()
	res, err := sqlite.Open(sqlite.Config{Path: filepath.Join(t.TempDir(), "settings_audit.db"), MaxOpen: 2})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = res.Pool().Close() })
	d := res.Dialect()
	r, err := migration.New(res.Pool(), d, migration.JoinFS(map[string]fs.FS{
		"settings": settingsdb.MigrationsFor(d.Engine),
	}), 4200001, 5000000)
	if err != nil {
		t.Fatal(err)
	}
	if err := r.Apply(context.Background(), []migration.ModuleMigrations{{Module: "settings", Directory: "settings"}}); err != nil {
		t.Fatal(err)
	}
	st, err := settingsdb.NewStore(res.Pool(), d, nil)
	if err != nil {
		t.Fatal(err)
	}
	scopeReg, err := scope.NewRegistry(func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{Kind: "user", ID: "u1"}, "t1", true
	}, auditScopeProv{})
	if err != nil {
		t.Fatal(err)
	}
	ctx, err := scopeReg.Bind(context.Background(), scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"})
	if err != nil {
		t.Fatal(err)
	}
	mgr, err := uow.NewManager(res, uow.DefaultOptions{
		DefaultTimeout: 5 * time.Second, CleanupTimeout: time.Second, HookTimeout: time.Second,
		MaxRequiresNewDepth: 2, DefaultIsolation: uow.Serializable,
	})
	if err != nil {
		t.Fatal(err)
	}
	return res, st, mgr, ctx
}

// D-04 & D-11: RunAtomic inside an active UOW MUST mark rollback-only when
// callback returns a business error OR panics (even if caller catches/recovers
// it and returns nil), AND must close the txProvider view on return.
func TestAuditD04AndD11RunAtomicInUOWRollbackOnlyAndEscapedTx(t *testing.T) {
	_, st, mgr, ctx := openAuditSettingsDB(t)
	layer := settings.Layer{}

	// Case 1: Callback writes key A then returns business error; outer UOW catches it and returns nil.
	var escapedInUOW settings.WritableProvider
	uowErr := mgr.Within(ctx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
		bizErr := errors.New("logical failure after partial write")
		err := st.RunAtomic(work, func(tx settings.WritableProvider) error {
			escapedInUOW = tx
			if _, err := tx.Put(work, layer, "partial.key", json.RawMessage(`"should-not-commit"`)); err != nil {
				return err
			}
			return bizErr
		})
		if !errors.Is(err, bizErr) {
			t.Fatalf("expected bizErr, got %v", err)
		}
		// Escaped txProvider MUST already be closed even while outer UOW is alive!
		if _, err := escapedInUOW.Put(work, layer, "sneaky.key", json.RawMessage(`"bad"`)); !errors.Is(err, settings.ErrTxClosed) {
			t.Fatalf("escaped txProvider.Put = %v, want ErrTxClosed", err)
		}
		// Intentionally swallow error and return nil -> UOW MUST still roll back!
		return nil
	})
	if !errors.Is(uowErr, uow.ErrRollbackOnly) {
		t.Fatalf("outer UOW after caught RunAtomic error = %v, want uow.ErrRollbackOnly", uowErr)
	}
	snap, err := st.Read(ctx, []settings.Layer{layer}, "partial.key")
	if err != nil || len(snap.Values) != 0 {
		t.Fatalf("partial write leaked into DB: %+v err=%v", snap, err)
	}

	// Case 2: Callback panics after partial write; outer UOW recovers and returns nil.
	uowErr = mgr.Within(ctx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
		func() {
			defer func() { _ = recover() }()
			_ = st.RunAtomic(work, func(tx settings.WritableProvider) error {
				_, _ = tx.Put(work, layer, "panic.key", json.RawMessage(`"should-not-commit"`))
				panic("boom")
			})
		}()
		return nil
	})
	if !errors.Is(uowErr, uow.ErrRollbackOnly) {
		t.Fatalf("outer UOW after recovered RunAtomic panic = %v, want uow.ErrRollbackOnly", uowErr)
	}
	snap, err = st.Read(ctx, []settings.Layer{layer}, "panic.key")
	if err != nil || len(snap.Values) != 0 {
		t.Fatalf("panic partial write leaked into DB: %+v err=%v", snap, err)
	}

	// Case 3: Escaped txProvider after standalone RunAtomic commit also returns ErrTxClosed.
	var escapedStandalone settings.WritableProvider
	if err := st.RunAtomic(ctx, func(tx settings.WritableProvider) error {
		escapedStandalone = tx
		_, err := tx.Put(ctx, layer, "ok.key", json.RawMessage(`"ok"`))
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := escapedStandalone.Put(ctx, layer, "ok.key", json.RawMessage(`"mutated"`)); !errors.Is(err, settings.ErrTxClosed) {
		t.Fatalf("standalone escaped Put = %v, want ErrTxClosed", err)
	}
}
