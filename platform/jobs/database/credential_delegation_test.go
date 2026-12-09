package database_test

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"path/filepath"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/clock"
	dbport "github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/migration"
	"github.com/pangolin-framework/pangolin/persistence/sqlite"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/platform/jobs"
	jobsdb "github.com/pangolin-framework/pangolin/platform/jobs/database"
	"github.com/pangolin-framework/pangolin/security/scope"
	tenancydb "github.com/pangolin-framework/pangolin/tenancy/database"
)

type credTestTenantProv struct{}

func (credTestTenantProv) Kinds() []string { return []string{"tenant"} }
func (credTestTenantProv) Resolve(_ context.Context, p scope.PrincipalRef, ref scope.ScopeRef) (scope.ScopeBinding, error) {
	return scope.ScopeBinding{Ref: ref, Principal: p, AuthorityRevision: "1"}, nil
}
func (credTestTenantProv) Authorize(context.Context, scope.ScopeBinding, string) error { return nil }

func TestJobsDatabaseEnqueueCredentialIDBinding(t *testing.T) {
	ctx := context.Background()
	clk := clock.NewFake(time.Date(2026, 12, 9, 14, 0, 0, 0, time.UTC))
	res, err := sqlite.Open(sqlite.Config{
		Path:    filepath.Join(t.TempDir(), "jobs_cred.db") + "?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)",
		MaxOpen: 2,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer res.Pool().Close()

	d := res.Dialect()
	runner, err := migration.New(res.Pool(), d, migration.JoinFS(map[string]fs.FS{
		"tenancy": tenancydb.MigrationsFor(d.Engine),
		"scope":   migration.ScopeMigrationsFor(d.Engine),
		"jobs":    jobsdb.MigrationsFor(d.Engine),
	}), 3000001, 5000000)
	if err != nil {
		t.Fatal(err)
	}
	if err := runner.Apply(ctx, []migration.ModuleMigrations{
		{Module: "tenancy", Directory: "tenancy"},
		{Module: "scope", Directory: "scope", DependsOn: []string{"tenancy"}},
		{Module: "jobs", Directory: "jobs", DependsOn: []string{"scope"}},
	}); err != nil {
		t.Fatal(err)
	}

	// Provision tenant scope row in resource_scopes.
	if _, err := res.Pool().ExecContext(ctx,
		`INSERT INTO pangolin_resource_scopes(tenant_id, scope_kind, scope_id, state, version) VALUES('t1','tenant','t1','active',1)`,
	); err != nil {
		t.Fatal(err)
	}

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
	store, err := jobsdb.NewStore(res.Pool(), d, reg, pol, func(context.Context, string) error { return nil }, jobsdb.WithClock(clk))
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

	t1 := scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"}
	bind := func(p scope.PrincipalRef) context.Context {
		sreg, _ := scope.NewRegistry(func(context.Context) (scope.PrincipalRef, string, bool) { return p, "t1", true }, credTestTenantProv{})
		bctx, err := sreg.Bind(ctx, t1)
		if err != nil {
			t.Fatal(err)
		}
		return bctx
	}
	now := clk.Now()

	// 1. User principal CANNOT forge CredentialID.
	userP := scope.PrincipalRef{Kind: "user", ID: "alice"}
	err = mgr.Within(bind(userP), uow.Options{Mode: uow.ReadWrite}, func(txCtx context.Context) error {
		return store.Enqueue(txCtx, jobs.Job{
			ID: "j-user-forge", Type: "site.deploy", Version: 1, Owner: t1, Actor: userP,
			Delegated: true, CredentialID: "ak_other", Payload: json.RawMessage(`{}`),
			DueAt: now, Deadline: now.Add(time.Minute),
		})
	})
	if !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("user forging CredentialID = %v, want ErrDenied", err)
	}

	// 2. API key principal CANNOT spoof another key's CredentialID.
	keyP := scope.PrincipalRef{Kind: "service", ID: "apikey:ak_real"}
	err = mgr.Within(bind(keyP), uow.Options{Mode: uow.ReadWrite}, func(txCtx context.Context) error {
		return store.Enqueue(txCtx, jobs.Job{
			ID: "j-key-spoof", Type: "site.deploy", Version: 1, Owner: t1, Actor: keyP,
			Delegated: true, CredentialID: "ak_other", Payload: json.RawMessage(`{}`),
			DueAt: now, Deadline: now.Add(time.Minute),
		})
	})
	if !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("API key spoofing CredentialID = %v, want ErrDenied", err)
	}

	// 3. Matching API key CredentialID enqueues cleanly.
	err = mgr.Within(bind(keyP), uow.Options{Mode: uow.ReadWrite}, func(txCtx context.Context) error {
		return store.Enqueue(txCtx, jobs.Job{
			ID: "j-key-ok", Type: "site.deploy", Version: 1, Owner: t1, Actor: keyP,
			Delegated: true, CredentialID: "ak_real", Payload: json.RawMessage(`{"site":"s1"}`),
			DueAt: now, Deadline: now.Add(time.Minute),
		})
	})
	if err != nil {
		t.Fatalf("matching CredentialID Enqueue = %v, want nil", err)
	}
	_ = dbport.EngineSQLite
}
