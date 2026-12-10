package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/pangolin-framework/pangolin/platform/jobs"
	"github.com/pangolin-framework/pangolin/security/scope"
)

type pgCredTenantProv struct{}

func (pgCredTenantProv) Kinds() []string { return []string{"tenant"} }
func (pgCredTenantProv) Resolve(_ context.Context, p scope.PrincipalRef, ref scope.ScopeRef) (scope.ScopeBinding, error) {
	return scope.ScopeBinding{Ref: ref, Principal: p, AuthorityRevision: "1"}, nil
}
func (pgCredTenantProv) Authorize(context.Context, scope.ScopeBinding, string) error { return nil }

func TestPostgresJobsEnqueueCredentialIDBinding(t *testing.T) {
	reg, err := jobs.NewRegistry(1024, jobs.Definition{
		Type:     "site.deploy",
		Version:  1,
		Validate: func(json.RawMessage) error { return nil },
		Handle:   func(context.Context, jobs.Job) error { return nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	pol := jobs.Policy{
		Lease: 5 * time.Second, ExecutionTimeout: 2 * time.Second, CleanupTimeout: time.Second,
		PollInterval: 50 * time.Millisecond, RetryInitial: 100 * time.Millisecond, RetryMax: time.Second,
		MaxAttempts: 3, Concurrency: 1, BatchSize: 1, MaxPending: 10, Retention: time.Hour,
	}
	store, err := NewStore(&pgxpool.Pool{}, reg, pol, func(context.Context, string) error { return nil })
	if err != nil {
		t.Fatal(err)
	}

	t1 := scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"}
	bind := func(p scope.PrincipalRef) context.Context {
		sreg, _ := scope.NewRegistry(func(context.Context) (scope.PrincipalRef, string, bool) { return p, "t1", true }, pgCredTenantProv{})
		bctx, err := sreg.Bind(context.Background(), t1)
		if err != nil {
			t.Fatal(err)
		}
		return bctx
	}
	now := time.Date(2026, 12, 9, 16, 0, 0, 0, time.UTC)

	// 1. User principal forging CredentialID MUST be denied before touching PostgreSQL.
	userP := scope.PrincipalRef{Kind: "user", ID: "alice"}
	if err := store.Enqueue(bind(userP), jobs.Job{
		ID: "pg-j-user", Type: "site.deploy", Version: 1, Owner: t1, Actor: userP,
		Delegated: true, CredentialID: "ak_other", Payload: json.RawMessage(`{}`),
		DueAt: now, Deadline: now.Add(time.Minute),
	}); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("user forging CredentialID = %v, want ErrDenied", err)
	}

	// 2. API key principal spoofing another key's CredentialID MUST be denied before touching PostgreSQL.
	keyP := scope.PrincipalRef{Kind: "service", ID: "apikey:ak_real"}
	if err := store.Enqueue(bind(keyP), jobs.Job{
		ID: "pg-j-spoof", Type: "site.deploy", Version: 1, Owner: t1, Actor: keyP,
		Delegated: true, CredentialID: "ak_other", Payload: json.RawMessage(`{}`),
		DueAt: now, Deadline: now.Add(time.Minute),
	}); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("API key spoofing CredentialID = %v, want ErrDenied", err)
	}
}
