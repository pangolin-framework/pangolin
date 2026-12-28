package uow_test

import (
	"context"
	"errors"
	"testing"
	"time"

	kcache "github.com/pangolin-framework/pangolin/kernel/cache"
	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/security/identity"
	"github.com/pangolin-framework/pangolin/security/scope"
)

type bcHookTx struct {
	beforeCommit func(context.Context) error
	commitErr    error
	events       *[]string
}

func (t *bcHookTx) BeforeCommit(ctx context.Context) error {
	if t.beforeCommit != nil {
		return t.beforeCommit(ctx)
	}
	return nil
}

func (t *bcHookTx) Commit(context.Context) error {
	if t.commitErr != nil {
		return t.commitErr
	}
	*t.events = append(*t.events, "commit")
	return nil
}

func (t *bcHookTx) Rollback(context.Context) error {
	*t.events = append(*t.events, "rollback")
	return nil
}

type bcHookRes struct {
	makeTx func() *bcHookTx
}

func (r bcHookRes) Begin(ctx context.Context, _ uow.EffectiveOptions) (context.Context, uow.Transaction, error) {
	return ctx, r.makeTx(), nil
}

func TestOnRootDisposedFromBeforeCommit(t *testing.T) {
	idFn := func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{Kind: identity.PrincipalUser, ID: "u1"}, "t1", true
	}
	reg, err := scope.NewRegistry(idFn, scope.TenantScopeProvider{Identity: idFn})
	if err != nil {
		t.Fatal(err)
	}
	ctx, err := reg.Bind(t.Context(), scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"})
	if err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		name      string
		commitErr error
		wantFinal string
	}{
		{"commit", nil, "commit"},
		{"rollback", errors.New("commit fail"), "rollback"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var events []string
			res := bcHookRes{makeTx: func() *bcHookTx {
				return &bcHookTx{
					events:    &events,
					commitErr: tc.commitErr,
					beforeCommit: func(c context.Context) error {
						events = append(events, "beforeCommit")
						return uow.OnRootDisposed(c, func(context.Context, uow.Completion) error {
							events = append(events, "disposed")
							return nil
						})
					},
				}
			}}
			mgr, err := uow.NewManager(res, uow.DefaultOptions{
				DefaultTimeout: 5 * time.Second, CleanupTimeout: 2 * time.Second,
				HookTimeout: 2 * time.Second, MaxRequiresNewDepth: 2, DefaultIsolation: uow.ReadCommitted,
			})
			if err != nil {
				t.Fatal(err)
			}
			_ = mgr.Within(ctx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(context.Context) error {
				return nil
			})
			if len(events) != 3 || events[0] != "beforeCommit" || events[1] != tc.wantFinal || events[2] != "disposed" {
				t.Fatalf("events = %v, want [beforeCommit %s disposed]", events, tc.wantFinal)
			}
		})
	}
}

func TestAuthCacheGuardInvalidateNoOps(t *testing.T) {
	ctx := t.Context()
	mem, err := kcache.NewMemory(8, clock.NewSentinelFake())
	if err != nil {
		t.Fatal(err)
	}
	k, err := kcache.NewKey("t", "t1", "k", "1")
	if err != nil {
		t.Fatal(err)
	}
	var g1, g2, g3 uow.AuthCacheGuard
	g1.Invalidate(ctx, nil, time.Minute, k)
	g2.Invalidate(ctx, kcache.Nop(), time.Minute, k)
	g3.Invalidate(ctx, mem, time.Minute)
	if g1.Bypass() || g2.Bypass() || g3.Bypass() {
		t.Fatal("nil/nop/empty AuthCacheGuard.Invalidate must not set Bypass")
	}
}
