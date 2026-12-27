package objectlocking_test

import (
	"context"
	"errors"
	"io/fs"
	"path/filepath"
	"testing"
	"time"

	ol "github.com/pangolin-framework/pangolin/modules/objectlocking"
	oldb "github.com/pangolin-framework/pangolin/modules/objectlocking/database"
	ov "github.com/pangolin-framework/pangolin/modules/objectversioning"
	ovdb "github.com/pangolin-framework/pangolin/modules/objectversioning/database"
	ovol "github.com/pangolin-framework/pangolin/modules/objectversioning/objectlocking"
	"github.com/pangolin-framework/pangolin/persistence/migration"
	"github.com/pangolin-framework/pangolin/persistence/sqlite"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/security/scope"
)

func TestObjectVersioningLockingBridge(t *testing.T) {
	if _, err := ovol.NewBridge(nil, nil); !errors.Is(err, ovol.ErrInvalid) {
		t.Fatal(err)
	}
	res, err := sqlite.Open(sqlite.Config{Path: filepath.Join(t.TempDir(), "ovol.db"), MaxOpen: 2})
	if err != nil {
		t.Fatal(err)
	}
	defer res.Pool().Close()
	d := res.Dialect()
	r, _ := migration.New(res.Pool(), d, migration.JoinFS(map[string]fs.FS{
		"ov": ovdb.MigrationsFor(d.Engine),
		"ol": oldb.MigrationsFor(d.Engine),
	}), 4800010, 5000000)
	if err := r.Apply(context.Background(), []migration.ModuleMigrations{
		{Module: "ov", Directory: "ov"},
		{Module: "ol", Directory: "ol"},
	}); err != nil {
		t.Fatal(err)
	}
	ovSt, _ := ovdb.NewStore(res.Pool(), d)
	ovSvc, _ := ov.NewService(ovSt)
	olSt, _ := oldb.NewStore(res.Pool(), d)
	olSvc, _ := ol.NewService(olSt)
	br, err := ovol.NewBridge(ovSvc, olSvc)
	if err != nil {
		t.Fatal(err)
	}
	var nilBr *ovol.Bridge
	if _, _, err := nilBr.Commit(context.Background(), ov.CommitRequest{}, ""); !errors.Is(err, ovol.ErrInvalid) {
		t.Fatal(err)
	}
	if _, _, err := nilBr.CheckInAndCommit(context.Background(), ov.CommitRequest{}, ""); !errors.Is(err, ovol.ErrInvalid) {
		t.Fatal(err)
	}
	mgr, _ := uow.NewManager(res, uow.DefaultOptions{
		DefaultTimeout: 5 * time.Second, CleanupTimeout: 2 * time.Second, HookTimeout: 2 * time.Second,
		MaxRequiresNewDepth: 2, DefaultIsolation: uow.Serializable,
	})
	idFn := func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{Kind: "user", ID: "alice"}, "t1", true
	}
	sReg, _ := scope.NewRegistry(idFn, scope.TenantScopeProvider{Identity: idFn})
	aCtx, _ := sReg.Bind(context.Background(), scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"})

	// CheckInAndCommit outside UOW rejected.
	if _, _, err := br.CheckInAndCommit(aCtx, ov.CommitRequest{}, ""); err == nil {
		t.Fatal("expected UOW required")
	}
	if err := mgr.Within(aCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(uCtx context.Context) error {
		_, tok, err := olSvc.Acquire(uCtx, ol.Target{ObjectType: "doc", ObjectID: "d1"}, 5*time.Minute, "edit")
		if err != nil {
			return err
		}
		req := ov.CommitRequest{ObjectType: "doc", ObjectID: "d1", State: map[string]string{"v": "1"}}
		if _, _, err := br.Commit(uCtx, req, tok); err != nil {
			return err
		}
		if _, _, err := br.CheckInAndCommit(uCtx, ov.CommitRequest{ObjectType: "doc", ObjectID: "d1", State: map[string]string{"v": "2"}}, tok); err != nil {
			return err
		}
		if _, found, err := olSt.Get(uCtx, ol.Target{ObjectType: "doc", ObjectID: "d1"}); err != nil || found {
			t.Fatalf("expected lock released after CheckInAndCommit: found=%v err=%v", found, err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	// Wrong token rejected.
	err = mgr.Within(aCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(uCtx context.Context) error {
		_, _, err := olSvc.Acquire(uCtx, ol.Target{ObjectType: "doc", ObjectID: "d2"}, 5*time.Minute, "edit")
		if err != nil {
			return err
		}
		_, _, cErr := br.Commit(uCtx, ov.CommitRequest{ObjectType: "doc", ObjectID: "d2", State: map[string]string{"v": "1"}}, "wrong")
		return cErr
	})
	if err == nil {
		t.Fatal("expected error with wrong lock token")
	}
	// CheckInAndCommit with wrong token also fails cleanly without committing.
	_ = mgr.Within(aCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(uCtx context.Context) error {
		_, _, err := olSvc.Acquire(uCtx, ol.Target{ObjectType: "doc", ObjectID: "d3"}, 5*time.Minute, "edit")
		return err
	})
	err = mgr.Within(aCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(uCtx context.Context) error {
		_, _, cErr := br.CheckInAndCommit(uCtx, ov.CommitRequest{ObjectType: "doc", ObjectID: "d3", State: map[string]string{"v": "2"}}, "wrong")
		return cErr
	})
	if err == nil {
		t.Fatal("expected CheckInAndCommit error with wrong token")
	}
}
