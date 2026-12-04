package database_test

import (
	"context"
	"errors"
	"io/fs"
	"path/filepath"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/persistence/migration"
	"github.com/pangolin-framework/pangolin/persistence/sqlite"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/platform/blob"
	blobdb "github.com/pangolin-framework/pangolin/platform/blob/database"
	"github.com/pangolin-framework/pangolin/security/scope"
)

type uowScopeProv struct{}

func (uowScopeProv) Kinds() []string { return []string{"tenant"} }
func (uowScopeProv) Resolve(_ context.Context, p scope.PrincipalRef, ref scope.ScopeRef) (scope.ScopeBinding, error) {
	return scope.ScopeBinding{Ref: ref, Principal: p, AuthorityRevision: "1"}, nil
}
func (uowScopeProv) Authorize(context.Context, scope.ScopeBinding, string) error { return nil }

func TestSQLiteBlobStoreUOWAndErrorBranches(t *testing.T) {
	res, err := sqlite.Open(sqlite.Config{Path: filepath.Join(t.TempDir(), "uowblob.db"), MaxOpen: 2})
	if err != nil {
		t.Fatal(err)
	}
	defer res.Pool().Close()
	d := res.Dialect()
	r, _ := migration.New(res.Pool(), d, migration.JoinFS(map[string]fs.FS{"blob": blobdb.MigrationsFor(d.Engine)}), 4700003, 5000000)
	ctx := context.Background()
	_ = r.Apply(ctx, []migration.ModuleMigrations{{Module: "blob", Directory: "blob"}})

	st, _ := blobdb.NewStore(res.Pool(), d)
	if err := st.InsertStaged(ctx, blob.Object{}); !errors.Is(err, blob.ErrInvalid) {
		t.Fatal(err)
	}

	// Exercise UOW transaction path (exec & queryRow using database.Current(ctx)).
	mgr, err := uow.NewManager(res, uow.DefaultOptions{
		DefaultTimeout: 5 * time.Second, CleanupTimeout: time.Second, HookTimeout: time.Second,
		MaxRequiresNewDepth: 2, DefaultIsolation: uow.Serializable,
	})
	if err != nil {
		t.Fatal(err)
	}
	sreg, _ := scope.NewRegistry(func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{Kind: "user", ID: "u1"}, "t1", true
	}, uowScopeProv{})
	scopedCtx, _ := sreg.Bind(ctx, scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"})

	now := time.Now().UTC().Truncate(time.Microsecond)
	exp := now.Add(time.Hour)
	obj := blob.Object{
		ID: "u1", Container: "docs", TenantID: "t1", ScopeKind: "tenant", ScopeID: "t1",
		LogicalName: "f.txt", StorageKey: "t1/tenant/t1/docs/u1", ContentType: "text/plain",
		SizeBytes: 10, SHA256: "h", State: blob.StateStaged, ExpiresAt: &exp, CreatedAt: now,
	}
	if err := st.InsertStaged(ctx, obj); err != nil {
		t.Fatal(err)
	}
	if err := mgr.Within(scopedCtx, uow.Options{Mode: uow.ReadWrite}, func(txCtx context.Context) error {
		if _, err := st.Commit(txCtx, "u1", "docs", "t1", "tenant", "t1", now); err != nil {
			return err
		}
		if _, err := st.MarkDeleting(txCtx, "u1", "docs", "t1", "tenant", "t1"); err != nil {
			return err
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.Commit(ctx, "missing", "docs", "t1", "tenant", "t1", now); !errors.Is(err, blob.ErrNotFound) {
		t.Fatal(err)
	}
	if _, err := st.MarkDeleting(ctx, "missing", "docs", "t1", "tenant", "t1"); !errors.Is(err, blob.ErrNotFound) {
		t.Fatal(err)
	}
	if _, ok, err := st.Get(ctx, "missing", "docs", "t1", "tenant", "t1"); err != nil || ok {
		t.Fatal(ok, err)
	}

	// Closed DB errors.
	_ = res.Pool().Close()
	if err := st.InsertStaged(ctx, obj); err == nil {
		t.Fatal("expected error")
	}
	if _, err := st.Commit(ctx, "u1", "docs", "t1", "tenant", "t1", now); err == nil {
		t.Fatal("expected error")
	}
	if _, err := st.MarkDeleting(ctx, "u1", "docs", "t1", "tenant", "t1"); err == nil {
		t.Fatal("expected error")
	}
	if _, err := st.ListOrphans(ctx, now, 10); err == nil {
		t.Fatal("expected error")
	}
	if _, err := st.Usage(ctx, "docs", "t1"); err == nil {
		t.Fatal("expected error")
	}
}
