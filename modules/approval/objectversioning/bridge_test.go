package objectversioning_test

import (
	"context"
	"io/fs"
	"path/filepath"
	"testing"

	apov "github.com/pangolin-framework/pangolin/modules/approval/objectversioning"
	ov "github.com/pangolin-framework/pangolin/modules/objectversioning"
	ovdb "github.com/pangolin-framework/pangolin/modules/objectversioning/database"
	"github.com/pangolin-framework/pangolin/persistence/migration"
	"github.com/pangolin-framework/pangolin/persistence/sqlite"
	"github.com/pangolin-framework/pangolin/security/scope"
)

func TestPinAndUnpinForApproval(t *testing.T) {
	res, err := sqlite.Open(sqlite.Config{Path: filepath.Join(t.TempDir(), "apov.db"), MaxOpen: 2})
	if err != nil {
		t.Fatal(err)
	}
	defer res.Pool().Close()
	d := res.Dialect()
	mig, _ := migration.New(res.Pool(), d, migration.JoinFS(map[string]fs.FS{"ov": ovdb.MigrationsFor(d.Engine)}), 4800010, 5000000)
	if err := mig.Apply(context.Background(), []migration.ModuleMigrations{{Module: "ov", Directory: "ov"}}); err != nil {
		t.Fatal(err)
	}
	st, _ := ovdb.NewStore(res.Pool(), d)
	svc, _ := ov.NewService(st)
	idFn := func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{Kind: "user", ID: "u1"}, "t1", true
	}
	sReg, _ := scope.NewRegistry(idFn, scope.TenantScopeProvider{Identity: idFn})
	aCtx, _ := sReg.Bind(context.Background(), scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"})
	ver, _, err := svc.Commit(aCtx, ov.CommitRequest{ObjectType: "po", ObjectID: "po-1", State: map[string]int{"amount": 10}})
	if err != nil {
		t.Fatal(err)
	}
	if err := apov.PinForApproval(aCtx, svc, ver.ID, "apr-1"); err != nil {
		t.Fatal(err)
	}
	if err := apov.UnpinAfterApproval(aCtx, svc, ver.ID, "apr-1"); err != nil {
		t.Fatal(err)
	}
}
