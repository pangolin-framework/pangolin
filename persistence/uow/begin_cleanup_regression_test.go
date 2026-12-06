package uow_test

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/ambient"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/security/identity"
	"github.com/pangolin-framework/pangolin/security/scope"
)

type trackedTx struct {
	rollbacks atomic.Int32
	releases  atomic.Int32
	commits   atomic.Int32
}

func (t *trackedTx) Commit(context.Context) error {
	t.commits.Add(1)
	return nil
}
func (t *trackedTx) Rollback(context.Context) error {
	t.rollbacks.Add(1)
	return nil
}
func (t *trackedTx) Release(context.Context) error {
	t.releases.Add(1)
	return nil
}

type faultyBeginResource struct {
	fn func(context.Context, uow.EffectiveOptions) (context.Context, uow.Transaction, error)
}

func (r faultyBeginResource) Begin(ctx context.Context, o uow.EffectiveOptions) (context.Context, uow.Transaction, error) {
	return r.fn(ctx, o)
}
func (faultyBeginResource) DatabaseKey() string       { return "faulty-db" }
func (faultyBeginResource) RequiresTransaction() bool { return false }

func boundAuditScope(t *testing.T) context.Context {
	t.Helper()
	resolver := scope.NewTenantResolver(func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{Kind: "user", ID: "u-audit"}, "t-audit", true
	})
	ctx, err := resolver.Bind(context.Background(), scope.ScopeRef{TenantID: "t-audit", Kind: "tenant", ID: "t-audit"})
	if err != nil {
		t.Fatalf("Bind: %v", err)
	}
	return ctx
}

func TestPGL006BeginInvalidResultCleansUpAndRejectsTypedNil(t *testing.T) {
	defaults := uow.DefaultOptions{
		DefaultTimeout:      time.Second,
		CleanupTimeout:      time.Second,
		HookTimeout:         time.Second,
		MaxRequiresNewDepth: 4,
	}

	t.Run("nil-context-with-live-tx-rolls-back", func(t *testing.T) {
		tx := &trackedTx{}
		mgr, err := uow.NewManager(faultyBeginResource{
			fn: func(context.Context, uow.EffectiveOptions) (context.Context, uow.Transaction, error) {
				return nil, tx, nil
			},
		}, defaults)
		if err != nil {
			t.Fatalf("NewManager: %v", err)
		}
		err = mgr.Within(boundAuditScope(t), uow.Options{Mode: uow.ReadWrite}, func(context.Context) error { return nil })
		if err == nil {
			t.Fatalf("expected error for nil ctx")
		}
		if tx.rollbacks.Load() != 1 {
			t.Fatalf("PGL-006 REPRODUCED: leaked tx on nil context; rollbacks=%d want 1", tx.rollbacks.Load())
		}
	})

	t.Run("error-with-live-tx-rolls-back", func(t *testing.T) {
		tx := &trackedTx{}
		mgr, _ := uow.NewManager(faultyBeginResource{
			fn: func(ctx context.Context, _ uow.EffectiveOptions) (context.Context, uow.Transaction, error) {
				return ctx, tx, errors.New("partial begin failure")
			},
		}, defaults)
		err := mgr.Within(boundAuditScope(t), uow.Options{Mode: uow.ReadWrite}, func(context.Context) error { return nil })
		if err == nil {
			t.Fatalf("expected begin error")
		}
		if tx.rollbacks.Load() != 1 {
			t.Fatalf("PGL-006 REPRODUCED: leaked tx on begin error; rollbacks=%d want 1", tx.rollbacks.Load())
		}
	})

	t.Run("typed-nil-tx-rejected-without-panic", func(t *testing.T) {
		var typedNil *trackedTx
		mgr, _ := uow.NewManager(faultyBeginResource{
			fn: func(ctx context.Context, _ uow.EffectiveOptions) (context.Context, uow.Transaction, error) {
				return ctx, typedNil, nil
			},
		}, defaults)
		err := mgr.Within(boundAuditScope(t), uow.Options{Mode: uow.ReadWrite}, func(context.Context) error { return nil })
		if !errors.Is(err, uow.ErrOptionsInvalid) {
			t.Fatalf("PGL-006 REPRODUCED: expected ErrOptionsInvalid for typed-nil tx, got %v", err)
		}
	})

	t.Run("non-transactional-nil-context-releases-tx", func(t *testing.T) {
		tx := &trackedTx{}
		mgr, _ := uow.NewManager(faultyBeginResource{
			fn: func(context.Context, uow.EffectiveOptions) (context.Context, uow.Transaction, error) {
				return nil, tx, nil
			},
		}, defaults)
		err := mgr.Within(boundAuditScope(t), uow.Options{Mode: uow.ReadOnly, Transaction: uow.NonTransactional}, func(context.Context) error { return nil })
		if err == nil {
			t.Fatalf("expected error")
		}
		if tx.releases.Load() != 1 {
			t.Fatalf("PGL-006 REPRODUCED: leaked non-tx resource; releases=%d want 1", tx.releases.Load())
		}
	})
}

type staticVerifier struct{ res identity.Result }

func (v staticVerifier) Kind() string { return identity.BearerKind }
func (v staticVerifier) Verify(context.Context, identity.Credential) (identity.Result, error) {
	return v.res, nil
}

func TestImpersonateDetachesActiveUOWAndSlots(t *testing.T) {
	pipe, err := identity.NewPipeline(staticVerifier{res: identity.Result{
		Status:    identity.StatusAuthenticated,
		Principal: scope.PrincipalRef{Kind: identity.PrincipalUser, ID: "admin-1"},
		Tenant:    "t-imp",
		Method:    identity.MethodJWT,
	}})
	if err != nil {
		t.Fatalf("NewPipeline: %v", err)
	}
	authCtx, err := pipe.Authenticate(context.Background(), "tok")
	if err != nil {
		t.Fatalf("Authenticate: %v", err)
	}
	resolver := scope.NewTenantResolver(identity.Identity)
	boundCtx, err := resolver.Bind(authCtx, scope.ScopeRef{TenantID: "t-imp", Kind: "tenant", ID: "t-imp"})
	if err != nil {
		t.Fatalf("Bind: %v", err)
	}
	slot := ambient.New[string]()
	tx := &trackedTx{}
	mgr, err := uow.NewManager(faultyBeginResource{
		fn: func(ctx context.Context, _ uow.EffectiveOptions) (context.Context, uow.Transaction, error) {
			ctx = slot.With(ctx, "actor-executor")
			ctx = uow.AttachSlot(ctx, slot)
			return ctx, tx, nil
		},
	}, uow.DefaultOptions{
		DefaultTimeout:      time.Second,
		CleanupTimeout:      time.Second,
		HookTimeout:         time.Second,
		MaxRequiresNewDepth: 4,
	})
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	imp := &identity.Impersonator{
		Authorize: func(context.Context, scope.PrincipalRef, scope.PrincipalRef, string) error { return nil },
		Audit:     func(context.Context, scope.PrincipalRef, scope.PrincipalRef, string, string) error { return nil },
	}
	err = mgr.Within(boundCtx, uow.Options{Mode: uow.ReadWrite}, func(uowCtx context.Context) error {
		if _, ok := uow.Current(uowCtx); !ok {
			t.Fatalf("expected active UOW in callback")
		}
		if v, ok := slot.Current(uowCtx); !ok || v != "actor-executor" {
			t.Fatalf("expected attached slot in callback, got (%q, %v)", v, ok)
		}
		impCtx, err := imp.Impersonate(uowCtx, identity.ImpersonationRequest{
			Target: scope.PrincipalRef{Kind: identity.PrincipalUser, ID: "victim-1"},
			Tenant: "t-imp",
			Reason: "support",
		})
		if err != nil {
			return err
		}
		if _, ok := uow.Current(impCtx); ok {
			t.Fatalf("Impersonate leaked active UOW into impersonated context")
		}
		if _, ok := slot.Current(impCtx); ok {
			t.Fatalf("Impersonate leaked UOW resource slot into impersonated context")
		}
		if _, ok := scope.Current(impCtx); ok {
			t.Fatalf("Impersonate leaked prior ScopeBinding into impersonated context")
		}
		return nil
	})
	if err != nil {
		t.Fatalf("Within: %v", err)
	}
}
