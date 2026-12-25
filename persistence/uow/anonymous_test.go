package uow_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/security/scope"
)

type anonScopeProv struct{}

func (anonScopeProv) Kinds() []string { return []string{"harbor.project"} }
func (anonScopeProv) Resolve(_ context.Context, p scope.PrincipalRef, ref scope.ScopeRef) (scope.ScopeBinding, error) {
	return scope.ScopeBinding{Ref: ref, Principal: p, AuthorityRevision: "v1"}, nil
}
func (anonScopeProv) ResolveAnonymous(_ context.Context, ref scope.ScopeRef) (scope.ScopeBinding, error) {
	return scope.ScopeBinding{
		Ref:               ref,
		Principal:         scope.PrincipalRef{Kind: scope.PrincipalAnonymous, ID: scope.PrincipalAnonymous},
		AuthorityRevision: "anon-v1",
	}, nil
}
func (anonScopeProv) Authorize(context.Context, scope.ScopeBinding, string) error { return nil }

type noopRes struct{}

func (noopRes) DatabaseKey() string       { return "noop" }
func (noopRes) RequiresTransaction() bool { return false }
func (noopRes) Begin(ctx context.Context, _ uow.EffectiveOptions) (context.Context, uow.Transaction, error) {
	return ctx, noopTx{}, nil
}

type noopTx struct{}

func (noopTx) Commit(context.Context) error   { return nil }
func (noopTx) Rollback(context.Context) error { return nil }

func TestAnonymousPrincipalBlockedFromReadWriteUOW(t *testing.T) {
	sr, err := scope.NewRegistry(func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{Kind: scope.PrincipalAnonymous, ID: scope.PrincipalAnonymous}, "t1", true
	}, anonScopeProv{})
	if err != nil {
		t.Fatalf("NewRegistry: %v", err)
	}
	ctx, err := sr.Bind(context.Background(), scope.ScopeRef{TenantID: "t1", Kind: "harbor.project", ID: "pub"})
	if err != nil {
		t.Fatalf("Bind anonymous: %v", err)
	}
	mgr, err := uow.NewManager(noopRes{}, uow.DefaultOptions{
		DefaultTimeout:      time.Second,
		CleanupTimeout:      time.Second,
		HookTimeout:         time.Second,
		MaxRequiresNewDepth: 2,
	})
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	if err := mgr.Within(ctx, uow.Options{Mode: uow.ReadWrite}, func(context.Context) error {
		t.Fatal("anonymous ReadWrite callback must never run")
		return nil
	}); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("expected scope.ErrDenied for anonymous ReadWrite, got %v", err)
	}
	if err := mgr.Within(ctx, uow.Options{Mode: uow.ReadOnly}, func(context.Context) error {
		return nil
	}); err != nil {
		t.Fatalf("expected anonymous ReadOnly allowed, got %v", err)
	}
}
