package database_test

import (
	"context"
	"errors"
	"io/fs"
	"path/filepath"
	"testing"
	"time"

	fm "github.com/pangolin-framework/pangolin/modules/filemanagement"
	fmdb "github.com/pangolin-framework/pangolin/modules/filemanagement/database"
	dbport "github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/migration"
	"github.com/pangolin-framework/pangolin/persistence/sqlite"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/security/scope"
)

func TestFileManagementStorePaginationSQLite(t *testing.T) {
	ctx := context.Background()
	res, err := sqlite.Open(sqlite.Config{Path: filepath.Join(t.TempDir(), "fmpg.db"), MaxOpen: 2})
	if err != nil {
		t.Fatal(err)
	}
	defer res.Pool().Close()
	r, err := migration.New(res.Pool(), dbport.SQLiteDialect, migration.JoinFS(map[string]fs.FS{
		"fm": fmdb.MigrationsFor(dbport.EngineSQLite),
	}), 4960008, 5000000)
	if err != nil {
		t.Fatal(err)
	}
	if err := r.Apply(ctx, []migration.ModuleMigrations{{Module: "fm", Directory: "fm"}}); err != nil {
		t.Fatal(err)
	}
	st, err := fmdb.NewStore(res.Pool(), dbport.SQLiteDialect)
	if err != nil {
		t.Fatal(err)
	}
	mgr, err := uow.NewManager(res, uow.DefaultOptions{
		DefaultTimeout: 5 * time.Second, CleanupTimeout: 2 * time.Second, HookTimeout: 2 * time.Second,
		MaxRequiresNewDepth: 2, DefaultIsolation: uow.Serializable,
	})
	if err != nil {
		t.Fatal(err)
	}
	idFn := func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{Kind: "user", ID: "alice"}, "t1", true
	}
	sReg, _ := scope.NewRegistry(idFn, scope.TenantScopeProvider{Identity: idFn})
	aCtx, _ := sReg.Bind(ctx, scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"})
	now := time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)

	mkDir := func(id, parent, name string) fm.Entry {
		return fm.Entry{
			ID: id, TenantID: "t1", ScopeKind: "tenant", ScopeID: "t1", Kind: fm.KindDirectory,
			ParentID: parent, Name: name, NormalizedName: fm.NormalizeName(name),
			State: fm.StateReady, CreatedBy: "alice", Version: 1, CreatedAt: now, UpdatedAt: now,
		}
	}
	if err := mgr.Within(aCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(uCtx context.Context) error {
		for _, d := range []fm.Entry{
			mkDir("d-parent", "", "Parent"),
			mkDir("d-a", "d-parent", "Alpha"),
			mkDir("d-b", "d-parent", "Beta"),
			mkDir("d-c", "d-parent", "Gamma"),
			mkDir("d-del", "", "DeletedRoot"),
			mkDir("d-del-child", "d-del", "DeletedChild"),
		} {
			if err := st.CreateDirectory(uCtx, d); err != nil {
				return err
			}
		}
		_, err := st.SoftDeleteSubtree(uCtx, "d-del", now.Add(time.Minute))
		return err
	}); err != nil {
		t.Fatal(err)
	}

	// Invalid inputs and missing scope fail closed.
	if _, _, err := st.ListChildrenPage(aCtx, fm.ChildrenPageQuery{Limit: 0}); !errors.Is(err, fm.ErrInvalid) {
		t.Fatalf("limit=0: %v", err)
	}
	if _, _, err := st.ListChildrenPage(aCtx, fm.ChildrenPageQuery{Limit: 1, Offset: -1}); !errors.Is(err, fm.ErrInvalid) {
		t.Fatalf("offset=-1: %v", err)
	}
	if _, _, err := st.ListChildrenPage(ctx, fm.ChildrenPageQuery{Limit: 1}); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("unbound children: %v", err)
	}
	if _, _, err := st.ListTrashPage(aCtx, fm.TrashPageQuery{Limit: 0}); !errors.Is(err, fm.ErrInvalid) {
		t.Fatalf("trash limit=0: %v", err)
	}
	if _, _, err := st.ListTrashPage(aCtx, fm.TrashPageQuery{Limit: 1, Offset: -1}); !errors.Is(err, fm.ErrInvalid) {
		t.Fatalf("trash offset=-1: %v", err)
	}
	if _, _, err := st.ListTrashPage(ctx, fm.TrashPageQuery{Limit: 1}); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("unbound trash: %v", err)
	}

	// Non-empty ParentID + offset + keyset cursor.
	kids1, total, err := st.ListChildrenPage(aCtx, fm.ChildrenPageQuery{ParentID: "d-parent", Limit: 2})
	if err != nil || total != 3 || len(kids1) != 2 || kids1[0].ID != "d-a" || kids1[1].ID != "d-b" {
		t.Fatalf("kids1: %+v total=%d err=%v", kids1, total, err)
	}
	kids2, total, err := st.ListChildrenPage(aCtx, fm.ChildrenPageQuery{
		ParentID: "d-parent",
		Limit:    2,
		After:    &fm.EntryCursor{Kind: kids1[1].Kind, NormalizedName: kids1[1].NormalizedName, ID: kids1[1].ID},
	})
	if err != nil || total != 3 || len(kids2) != 1 || kids2[0].ID != "d-c" {
		t.Fatalf("kids2: %+v total=%d err=%v", kids2, total, err)
	}
	kidsOff, _, err := st.ListChildrenPage(aCtx, fm.ChildrenPageQuery{ParentID: "d-parent", Limit: 2, Offset: 1})
	if err != nil || len(kidsOff) != 2 || kidsOff[0].ID != "d-b" {
		t.Fatalf("kidsOff: %+v err=%v", kidsOff, err)
	}
	// Run inside ReadOnly UOW to exercise queryCount UOW branch.
	if err := mgr.Within(aCtx, uow.Options{Mode: uow.ReadOnly, Transaction: uow.Transactional}, func(uCtx context.Context) error {
		got, tot, e := st.ListChildrenPage(uCtx, fm.ChildrenPageQuery{Limit: 5})
		if e != nil || tot != 1 || len(got) != 1 || got[0].ID != "d-parent" {
			t.Fatalf("uow root children: %+v tot=%d err=%v", got, tot, e)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	// Trash pagination: all vs rootsOnly, offset + cursor.
	tr1, trTot, err := st.ListTrashPage(aCtx, fm.TrashPageQuery{Limit: 1})
	if err != nil || trTot != 2 || len(tr1) != 1 {
		t.Fatalf("tr1: %+v tot=%d err=%v", tr1, trTot, err)
	}
	tr2, _, err := st.ListTrashPage(aCtx, fm.TrashPageQuery{
		Limit: 2,
		After: &fm.TrashCursor{DeletedBatchAt: *tr1[0].DeletedBatchAt, ID: tr1[0].ID},
	})
	if err != nil || len(tr2) != 1 {
		t.Fatalf("tr2: %+v err=%v", tr2, err)
	}
	trOff, _, err := st.ListTrashPage(aCtx, fm.TrashPageQuery{Limit: 1, Offset: 1})
	if err != nil || len(trOff) != 1 {
		t.Fatalf("trOff: %+v err=%v", trOff, err)
	}
	trRoots, rtTot, err := st.ListTrashPage(aCtx, fm.TrashPageQuery{RootsOnly: true, Limit: 5})
	if err != nil || rtTot != 1 || len(trRoots) != 1 || trRoots[0].ID != "d-del" {
		t.Fatalf("trRoots: %+v tot=%d err=%v", trRoots, rtTot, err)
	}
}
