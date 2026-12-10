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
	"github.com/pangolin-framework/pangolin/security/scope"
	tenancydb "github.com/pangolin-framework/pangolin/tenancy/database"
)

type uowTestTenantProv struct{}

func (uowTestTenantProv) Kinds() []string { return []string{"tenant"} }
func (uowTestTenantProv) Resolve(_ context.Context, p scope.PrincipalRef, ref scope.ScopeRef) (scope.ScopeBinding, error) {
	return scope.ScopeBinding{Ref: ref, Principal: p, AuthorityRevision: "1"}, nil
}
func (uowTestTenantProv) Authorize(context.Context, scope.ScopeBinding, string) error { return nil }

func TestAuthorityParticipatesInActiveUOWOnSQLiteMaxOpenOne(t *testing.T) {
	ctx := context.Background()
	res, err := sqlite.Open(sqlite.Config{
		Path:    filepath.Join(t.TempDir(), "tenancy_uow.db"),
		MaxOpen: 1,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer res.Pool().Close()

	d := res.Dialect()
	runner, err := migration.New(res.Pool(), d, migration.JoinFS(map[string]fs.FS{
		"tenancy": tenancydb.MigrationsFor(d.Engine),
	}), 3000001, 5000000)
	if err != nil {
		t.Fatal(err)
	}
	if err := runner.Apply(ctx, []migration.ModuleMigrations{{Module: "tenancy", Directory: "tenancy"}}); err != nil {
		t.Fatal(err)
	}
	tmTbl := d.Table("pangolin_security", "tenant_memberships")
	if _, err := res.Pool().ExecContext(ctx,
		"INSERT INTO "+tmTbl+"(tenant_id,principal_kind,principal_id,state,revision) VALUES('t1','user','alice','active',7)",
	); err != nil {
		t.Fatal(err)
	}

	auth := tenancydb.Authority{DB: res.Pool(), Dialect: d}
	mgr, err := uow.NewManager(res, uow.DefaultOptions{
		DefaultTimeout: 5 * time.Second, CleanupTimeout: 2 * time.Second, HookTimeout: 2 * time.Second,
		MaxRequiresNewDepth: 2, DefaultIsolation: uow.Serializable,
	})
	if err != nil {
		t.Fatal(err)
	}
	t1 := scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"}
	workerP := scope.PrincipalRef{Kind: "service", ID: "worker-1"}
	aliceP := scope.PrincipalRef{Kind: "user", ID: "alice"}
	reg, _ := scope.NewRegistry(func(context.Context) (scope.PrincipalRef, string, bool) {
		return workerP, "t1", true
	}, uowTestTenantProv{})
	workerCtx, err := reg.Bind(ctx, t1)
	if err != nil {
		t.Fatal(err)
	}

	var staleTxCtx context.Context
	if err := mgr.Within(workerCtx, uow.Options{Mode: uow.ReadWrite}, func(txCtx context.Context) error {
		staleTxCtx = txCtx
		rev, err := auth.Check(txCtx, aliceP, "t1")
		if err != nil || rev != "7" {
			t.Fatalf("Check inside ReadWrite UOW (MaxOpen=1) = (%q, %v), want (7, nil)", rev, err)
		}
		return nil
	}); err != nil {
		t.Fatalf("ReadWrite UOW failed: %v", err)
	}

	// Closed/stale UOW context fails closed with ErrAuthorityUnavailable rather than silently falling back to a raw DB pool query.
	if _, err := auth.Check(staleTxCtx, aliceP, "t1"); !errors.Is(err, scope.ErrAuthorityUnavailable) {
		t.Fatalf("Check with closed UOW ctx = %v, want ErrAuthorityUnavailable", err)
	}
	// Nit #10: Untrimmed tenant or principal ID fails closed with scope.ErrDenied.
	if _, err := auth.Check(ctx, aliceP, " t1 "); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("Check untrimmed tenant = %v, want ErrDenied", err)
	}
	if _, err := auth.Check(ctx, scope.PrincipalRef{Kind: "user", ID: " alice"}, "t1"); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("Check untrimmed principal ID = %v, want ErrDenied", err)
	}
}
