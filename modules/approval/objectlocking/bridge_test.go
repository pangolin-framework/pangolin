package objectlocking_test

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	apol "github.com/pangolin-framework/pangolin/modules/approval/objectlocking"
	ol "github.com/pangolin-framework/pangolin/modules/objectlocking"
	"github.com/pangolin-framework/pangolin/persistence/sqlite"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/security/scope"
)

type memLockStore struct{ l *ol.Lock }

func (m *memLockStore) Acquire(_ context.Context, lock ol.Lock, _ time.Time) (bool, error) {
	cp := lock
	m.l = &cp
	return true, nil
}
func (m *memLockStore) Get(context.Context, ol.Target) (ol.Lock, bool, error) {
	if m.l == nil {
		return ol.Lock{}, false, nil
	}
	return *m.l, true, nil
}
func (m *memLockStore) Refresh(_ context.Context, _ ol.Target, _ string, _, exp time.Time) (ol.Lock, error) {
	m.l.ExpiresAt = exp
	return *m.l, nil
}
func (m *memLockStore) Release(context.Context, ol.Target, string) error {
	m.l = nil
	return nil
}
func (m *memLockStore) ForceBreak(context.Context, ol.Target) (ol.Lock, bool, error) {
	return ol.Lock{}, false, nil
}

func TestLockAndUnlockForApproval(t *testing.T) {
	res, err := sqlite.Open(sqlite.Config{Path: filepath.Join(t.TempDir(), "apol.db"), MaxOpen: 1})
	if err != nil {
		t.Fatal(err)
	}
	defer res.Pool().Close()
	mgr, _ := uow.NewManager(res, uow.DefaultOptions{
		DefaultTimeout: 5 * time.Second, CleanupTimeout: 2 * time.Second, HookTimeout: 2 * time.Second,
		MaxRequiresNewDepth: 2, DefaultIsolation: uow.Serializable,
	})
	idFn := func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{Kind: "user", ID: "alice"}, "t1", true
	}
	sReg, _ := scope.NewRegistry(idFn, scope.TenantScopeProvider{Identity: idFn})
	aCtx, _ := sReg.Bind(context.Background(), scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"})
	st := &memLockStore{}
	svc, _ := ol.NewService(st)
	if err := mgr.Within(aCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(uCtx context.Context) error {
		_, tok, err := apol.LockForApproval(uCtx, svc, "po", "po-1", 5*time.Minute)
		if err != nil || tok == "" {
			t.Fatalf("LockForApproval = (%q, %v)", tok, err)
		}
		return apol.UnlockAfterApproval(uCtx, svc, "po", "po-1", tok)
	}); err != nil {
		t.Fatal(err)
	}
}
