package objectversioning_test

import (
	"context"
	"errors"
	"io/fs"
	"path/filepath"
	"testing"

	fm "github.com/pangolin-framework/pangolin/modules/filemanagement"
	fmov "github.com/pangolin-framework/pangolin/modules/filemanagement/objectversioning"
	ov "github.com/pangolin-framework/pangolin/modules/objectversioning"
	ovdb "github.com/pangolin-framework/pangolin/modules/objectversioning/database"
	"github.com/pangolin-framework/pangolin/persistence/migration"
	"github.com/pangolin-framework/pangolin/persistence/sqlite"
	"github.com/pangolin-framework/pangolin/security/scope"
)

func TestFileManagementVersioningBridge(t *testing.T) {
	if _, err := fmov.NewBridge(nil); !errors.Is(err, fmov.ErrInvalid) {
		t.Fatal(err)
	}
	res, err := sqlite.Open(sqlite.Config{Path: filepath.Join(t.TempDir(), "fmov.db"), MaxOpen: 2})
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
	br, err := fmov.NewBridge(svc)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := br.RecordVersion(context.Background(), fm.Entry{Kind: fm.KindDirectory}, "nope"); !errors.Is(err, fmov.ErrInvalid) {
		t.Fatal(err)
	}
	idFn := func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{Kind: "user", ID: "u1"}, "t1", true
	}
	sReg, _ := scope.NewRegistry(idFn, scope.TenantScopeProvider{Identity: idFn})
	aCtx, _ := sReg.Bind(context.Background(), scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"})
	ver, created, err := br.RecordVersion(aCtx, fm.Entry{ID: "f1", Kind: fm.KindFile, Name: "a.txt", StorageKey: "k/1", ContentType: "text/plain", SizeBytes: 5, SHA256: "abc"}, "v1")
	if err != nil || !created || ver.ObjectType != "fm.file" {
		t.Fatalf("RecordVersion = (%+v, %v, %v)", ver, created, err)
	}
}
