package application

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/security/scope"
)

type ptrAuthorizer struct {
	allow bool
}

func (a *ptrAuthorizer) Authorize(context.Context, string) error {
	if !a.allow {
		return scope.ErrDenied
	}
	return nil
}

type typedNilContext struct{ context.Context }

type typedNilManager struct{ uow.UnitOfWorkManager }

func TestAuthorizedRejectsUntypedAndTypedNilAuthorizer(t *testing.T) {
	resolver := scope.NewTenantResolver(func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{ID: "alice", Kind: "user"}, "t1", true
	})
	ctx, err := resolver.Bind(context.Background(), scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"})
	if err != nil {
		t.Fatal(err)
	}
	res := &authorizedResource{}
	mgr, err := uow.NewManager(res, uow.DefaultOptions{
		DefaultTimeout:      time.Second,
		CleanupTimeout:      time.Second,
		HookTimeout:         time.Second,
		MaxRequiresNewDepth: 2,
	})
	if err != nil {
		t.Fatal(err)
	}

	var typedNilAuth *ptrAuthorizer
	for _, tc := range []struct {
		name string
		auth *ptrAuthorizer
		raw  bool
	}{
		{"untyped-nil", nil, true},
		{"typed-nil", typedNilAuth, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			called := 0
			var err error
			if tc.raw {
				err = AuthorizedCommand(ctx, mgr, nil, "books.write", nil, func(context.Context) error { called++; return nil })
			} else {
				err = AuthorizedCommand(ctx, mgr, tc.auth, "books.write", nil, func(context.Context) error { called++; return nil })
			}
			if !errors.Is(err, scope.ErrDenied) || called != 0 {
				t.Fatalf("AuthorizedCommand(%s) = %v called=%d", tc.name, err, called)
			}

			if tc.raw {
				_, err = AuthorizedCommandResult(ctx, mgr, nil, "books.write", nil, func(context.Context) (string, error) { called++; return "ok", nil })
			} else {
				_, err = AuthorizedCommandResult(ctx, mgr, tc.auth, "books.write", nil, func(context.Context) (string, error) { called++; return "ok", nil })
			}
			if !errors.Is(err, scope.ErrDenied) || called != 0 {
				t.Fatalf("AuthorizedCommandResult(%s) = %v called=%d", tc.name, err, called)
			}

			if tc.raw {
				err = AuthorizedQuery(ctx, mgr, nil, "books.read", nil, func(context.Context) error { called++; return nil })
			} else {
				err = AuthorizedQuery(ctx, mgr, tc.auth, "books.read", nil, func(context.Context) error { called++; return nil })
			}
			if !errors.Is(err, scope.ErrDenied) || called != 0 {
				t.Fatalf("AuthorizedQuery(%s) = %v called=%d", tc.name, err, called)
			}

			if tc.raw {
				_, err = AuthorizedQueryResult(ctx, mgr, nil, "books.read", nil, func(context.Context) (string, error) { called++; return "ok", nil })
			} else {
				_, err = AuthorizedQueryResult(ctx, mgr, tc.auth, "books.read", nil, func(context.Context) (string, error) { called++; return "ok", nil })
			}
			if !errors.Is(err, scope.ErrDenied) || called != 0 {
				t.Fatalf("AuthorizedQueryResult(%s) = %v called=%d", tc.name, err, called)
			}
		})
	}
	if res.begins != 0 {
		t.Fatalf("UOW began %d times despite nil authorizer", res.begins)
	}

	// AuthorizedQuery / AuthorizedQueryResult happy path, resource policy denial, and invalid args.
	goodAuth := &ptrAuthorizer{allow: true}
	var tnCtx *typedNilContext
	var tnMgr *typedNilManager
	if err := AuthorizedQuery(ctx, mgr, goodAuth, "books.read", nil, nil); !errors.Is(err, uow.ErrOptionsInvalid) {
		t.Fatalf("AuthorizedQuery nil work = %v", err)
	}
	if err := AuthorizedCommand(tnCtx, mgr, goodAuth, "books.write", nil, func(context.Context) error { return nil }); !errors.Is(err, uow.ErrOptionsInvalid) {
		t.Fatalf("AuthorizedCommand typed-nil ctx = %v", err)
	}
	if _, err := AuthorizedCommandResult(ctx, tnMgr, goodAuth, "books.write", nil, func(context.Context) (int, error) { return 1, nil }); !errors.Is(err, uow.ErrOptionsInvalid) {
		t.Fatalf("AuthorizedCommandResult typed-nil mgr = %v", err)
	}
	if _, err := AuthorizedQueryResult(ctx, tnMgr, goodAuth, "books.read", nil, func(context.Context) (int, error) { return 1, nil }); !errors.Is(err, uow.ErrOptionsInvalid) {
		t.Fatalf("AuthorizedQueryResult typed-nil mgr = %v", err)
	}
	if err := AuthorizedQuery(ctx, mgr, goodAuth, "books.read", func(context.Context) error { return scope.ErrDenied }, func(context.Context) error { return nil }); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("AuthorizedQuery resource denied = %v", err)
	}
	got, err := AuthorizedQueryResult(ctx, mgr, goodAuth, "books.read", nil, func(context.Context) (string, error) { return "books-ok", nil })
	if err != nil || got != "books-ok" {
		t.Fatalf("AuthorizedQueryResult = %q, %v", got, err)
	}
	if err := AuthorizedQuery(ctx, mgr, goodAuth, "books.read", nil, func(context.Context) error { return nil }); err != nil {
		t.Fatalf("AuthorizedQuery = %v", err)
	}
}

func TestAuthorizedConcurrentExecution(t *testing.T) {
	resolver := scope.NewTenantResolver(func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{ID: "alice", Kind: "user"}, "t1", true
	})
	ctx, err := resolver.Bind(context.Background(), scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"})
	if err != nil {
		t.Fatal(err)
	}
	var begins atomic.Int64
	res := &concurrentResource{begins: &begins}
	mgr, err := uow.NewManager(res, uow.DefaultOptions{
		DefaultTimeout:      time.Second,
		CleanupTimeout:      time.Second,
		HookTimeout:         time.Second,
		MaxRequiresNewDepth: 2,
	})
	if err != nil {
		t.Fatal(err)
	}
	goodAuth := &ptrAuthorizer{allow: true}
	var typedNilAuth *ptrAuthorizer

	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			if id%2 == 0 {
				if v, err := AuthorizedQueryResult(ctx, mgr, goodAuth, "books.read", nil, func(context.Context) (int, error) { return id, nil }); err != nil || v != id {
					t.Errorf("concurrent AuthorizedQueryResult: v=%d err=%v", v, err)
				}
			} else {
				if _, err := AuthorizedCommandResult(ctx, mgr, typedNilAuth, "books.write", nil, func(context.Context) (int, error) { return id, nil }); !errors.Is(err, scope.ErrDenied) {
					t.Errorf("concurrent typedNilAuth: err=%v", err)
				}
			}
		}(i)
	}
	wg.Wait()
}

type concurrentResource struct{ begins *atomic.Int64 }

func (r *concurrentResource) Begin(c context.Context, _ uow.EffectiveOptions) (context.Context, uow.Transaction, error) {
	r.begins.Add(1)
	return c, authorizedTx{}, nil
}
