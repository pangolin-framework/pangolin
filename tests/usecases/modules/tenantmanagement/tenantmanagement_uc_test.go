package tenantmanagement_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	evdb "github.com/pangolin-framework/pangolin/events/database"
	"github.com/pangolin-framework/pangolin/events/distributed"
	evhttp "github.com/pangolin-framework/pangolin/events/http"
	"github.com/pangolin-framework/pangolin/events/outbox"
	"github.com/pangolin-framework/pangolin/kernel/clock"
	tm "github.com/pangolin-framework/pangolin/modules/tenantmanagement"
	tmdb "github.com/pangolin-framework/pangolin/modules/tenantmanagement/database"
	tmhttp "github.com/pangolin-framework/pangolin/modules/tenantmanagement/http"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/platform/jobs"
	jobsdb "github.com/pangolin-framework/pangolin/platform/jobs/database"
	jobshttp "github.com/pangolin-framework/pangolin/platform/jobs/http"
	"github.com/pangolin-framework/pangolin/security/keyring"
	"github.com/pangolin-framework/pangolin/security/scope"
	"github.com/pangolin-framework/pangolin/tests/usecases/internal/ucharness"
)

// Only the host control plane owns tenant lifecycle operations. Queue requests
// below retain the exact tenant binding that owns the event and job.
type hostScopeProvider struct{}

func (hostScopeProvider) Kinds() []string { return []string{"host"} }
func (hostScopeProvider) Resolve(_ context.Context, principal scope.PrincipalRef, ref scope.ScopeRef) (scope.ScopeBinding, error) {
	if ref != (scope.ScopeRef{TenantID: "host", Kind: "host", ID: "host"}) || principal.ID != "ops" {
		return scope.ScopeBinding{}, scope.ErrDenied
	}
	return scope.ScopeBinding{Ref: ref, Principal: principal, AuthorityRevision: "1"}, nil
}
func (hostScopeProvider) Authorize(context.Context, scope.ScopeBinding, string) error { return nil }

type permAuthz map[string]bool

func (a permAuthz) Authorize(_ context.Context, perm string) error {
	if a[perm] {
		return nil
	}
	return scope.ErrDenied
}

func TestUC_TM_01_HostControlPlaneIsolationAndReplay(t *testing.T) {
	ucharness.ForEachEngine(t, func(t *testing.T, env *ucharness.Env) {
		ucharness.Migrate(t, env,
			ucharness.TenancyMigration(env.Engine),
			ucharness.AuditMigration(env.Engine),
			ucharness.ScopeMigration(env.Engine),
			ucharness.EventsMigration(env.Engine),
			ucharness.JobsMigration(env.Engine),
			ucharness.TenantManagementMigration(env.Engine),
		)
		env.Observer.Exec(t,
			fmt.Sprintf("INSERT INTO %s(tenant_id,scope_kind,scope_id,state,version) VALUES(%s)",
				env.Observer.Table("pangolin", "resource_scopes"), env.Dialect.Placeholders(1, 5)),
			"t-host", "tenant", "t-host", "active", 1,
		)
		clk := clock.NewFake(time.Date(2026, 12, 26, 10, 0, 0, 0, time.UTC))
		tmStore, err := tmdb.NewStore(env.AppDB, env.Dialect)
		if err != nil {
			t.Fatal(err)
		}
		memKR, err := keyring.NewMemoryStore()
		if err != nil {
			t.Fatal(err)
		}
		kr, err := keyring.NewManager(memKR, keyring.WithClock(clk))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := kr.EnsureActive(context.Background(), tm.PurposeTenantDSN, keyring.AlgAES256GCM); err != nil {
			t.Fatal(err)
		}
		tmSvc, err := tm.NewService(tmStore, func(ctx context.Context) bool {
			b, ok := scope.Current(ctx)
			return ok && b.Ref.Kind == "host"
		},
			tm.WithClock(clk),
			tm.WithKeyRing(kr),
		)
		if err != nil {
			t.Fatal(err)
		}
		mgr := env.NewUOW()
		allowAll := permAuthz{
			tmhttp.PermissionRead:      true,
			tmhttp.PermissionWrite:     true,
			evdb.PermissionQueueRead:   true,
			evdb.PermissionQueueReplay: true,
			"jobs.enqueue":             true,
			jobshttp.PermissionRead:    true,
			jobshttp.PermissionReplay:  true,
			jobshttp.PermissionCancel:  true,
		}
		tmH, err := tmhttp.NewHandler(tmSvc, mgr, allowAll)
		if err != nil {
			t.Fatal(err)
		}
		evPol := outbox.Policy{Lease: 5 * time.Second, SendTimeout: time.Second, RetryInitial: time.Second, RetryMax: 10 * time.Second, MaxAttempts: 1}
		evStore, err := evdb.NewStore(env.AppDB, env.Dialect, evPol, evdb.WithClock(clk))
		if err != nil {
			t.Fatal(err)
		}
		// The application can append events, but only the worker can replay them.
		evH, err := evhttp.NewHandler(evStore, env.NewWorkerUOW(), allowAll)
		if err != nil {
			t.Fatal(err)
		}
		jReg, err := jobs.NewRegistry(64<<10, jobs.Definition{
			Type:     "ops.sync",
			Version:  1,
			Validate: func(json.RawMessage) error { return nil },
			Handle:   func(context.Context, jobs.Job) error { return nil },
		})
		if err != nil {
			t.Fatal(err)
		}
		jPol := jobs.Policy{
			Lease: 5 * time.Second, ExecutionTimeout: 3 * time.Second, CleanupTimeout: time.Second,
			PollInterval: 50 * time.Millisecond, RetryInitial: 50 * time.Millisecond, RetryMax: time.Second,
			MaxAttempts: 2, Concurrency: 1, BatchSize: 1, MaxPending: 10, Retention: time.Hour,
		}
		jStore, err := jobsdb.NewStore(env.AppDB, env.Dialect, jReg, jPol, allowAll.Authorize, jobsdb.WithClock(clk))
		if err != nil {
			t.Fatal(err)
		}
		jH, err := jobshttp.NewHandler(jStore, nil, mgr, allowAll, clk)
		if err != nil {
			t.Fatal(err)
		}
		bind := func(ref scope.ScopeRef) context.Context {
			t.Helper()
			idFn := func(context.Context) (scope.PrincipalRef, string, bool) {
				return scope.PrincipalRef{Kind: "user", ID: "ops"}, ref.TenantID, true
			}
			reg, err := scope.NewRegistry(idFn, scope.TenantScopeProvider{Identity: idFn}, hostScopeProvider{})
			if err != nil {
				t.Fatal(err)
			}
			ctx, err := reg.Bind(context.Background(), ref)
			if err != nil {
				t.Fatal(err)
			}
			return ctx
		}
		hostCtx := bind(scope.ScopeRef{TenantID: "host", Kind: "host", ID: "host"})
		tenantCtx := bind(scope.ScopeRef{TenantID: "t-host", Kind: "tenant", ID: "t-host"})

		t.Run("happy-host-lifecycle-create-lookup-rename-suspend", func(t *testing.T) {
			rec := httptest.NewRecorder()
			tmH.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/tenants", bytes.NewBufferString(`{"id":"t-acme","name":"Acme Corp","dedicated_dsn":"postgres://secret:pw@db/acme"}`)).WithContext(hostCtx))
			if rec.Code != http.StatusCreated || strings.Contains(rec.Body.String(), "secret:pw") {
				t.Fatalf("create tenant = %d %s", rec.Code, rec.Body.String())
			}
			rec = httptest.NewRecorder()
			tmH.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/tenants/acme%20corp", nil).WithContext(hostCtx))
			if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"id":"t-acme"`) {
				t.Fatalf("lookup tenant = %d %s", rec.Code, rec.Body.String())
			}
			rec = httptest.NewRecorder()
			tmH.ServeHTTP(rec, httptest.NewRequest(http.MethodPatch, "/tenants/t-acme/name", bytes.NewBufferString(`{"name":"Acme Global","expected_version":1}`)).WithContext(hostCtx))
			if rec.Code != http.StatusNoContent {
				t.Fatalf("rename tenant = %d %s", rec.Code, rec.Body.String())
			}
			rec = httptest.NewRecorder()
			tmH.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/tenants/t-acme/suspend", bytes.NewBufferString(`{"expected_version":2}`)).WithContext(hostCtx))
			if rec.Code != http.StatusNoContent {
				t.Fatalf("suspend tenant = %d %s", rec.Code, rec.Body.String())
			}
			var state string
			if err := env.Observer.Row(
				"SELECT state FROM "+env.Observer.Table("pangolin_tenantmanagement", "tenants")+" WHERE id = "+env.Dialect.Placeholder(1),
				"t-acme",
			).Scan(&state); err != nil || state != tm.StateSuspended {
				t.Fatalf("observer tenant state = (%q, %v), want suspended", state, err)
			}
		})

		t.Run("negative-non-host-403-and-invalid-trace-rejected", func(t *testing.T) {
			for _, tc := range []struct {
				method, path, body string
			}{
				{http.MethodPost, "/tenants", `{"id":"t-bad","name":"Bad"}`},
				{http.MethodGet, "/tenants/t-acme", ""},
			} {
				rec := httptest.NewRecorder()
				tmH.ServeHTTP(rec, httptest.NewRequest(tc.method, tc.path, bytes.NewBufferString(tc.body)).WithContext(tenantCtx))
				if rec.Code != http.StatusForbidden {
					t.Fatalf("non-host %s %s = %d, want 403", tc.method, tc.path, rec.Code)
				}
			}
			rec := httptest.NewRecorder()
			evH.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/events/queues/outbox/dead/replay", bytes.NewBufferString(`{"event_ids":["e1"],"trace":"bad trace!"}`)).WithContext(tenantCtx))
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("invalid events trace = %d, want 400", rec.Code)
			}
			rec = httptest.NewRecorder()
			jH.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/jobs/dead/replay", bytes.NewBufferString(`{"ids":["j1"],"trace":"bad trace!"}`)).WithContext(tenantCtx))
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("invalid jobs trace = %d, want 400", rec.Code)
			}
		})

		t.Run("boundary-events-dead-replay-and-jobs-cancel-in-uow", func(t *testing.T) {
			evtEnv := distributed.Envelope{
				ID: "evt-uc-1", Type: "tenant.updated", SchemaVersion: 1,
				OccurredAt: clk.Now(), TenantID: "t-host", ScopeKind: "tenant", ScopeID: "t-host",
				Producer: "ops", CorrelationID: "c1", Payload: json.RawMessage(`{"id":"t-acme"}`),
			}
			rawEvt, _ := distributed.Encode(evtEnv)
			if err := mgr.Within(tenantCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
				return evStore.Append(txCtx, evtEnv, rawEvt)
			}); err != nil {
				t.Fatal(err)
			}
			env.Observer.Exec(t,
				"UPDATE "+env.Observer.Table("pangolin_events", "outbox")+" SET state = 'dead', attempts = 3 WHERE event_id = "+env.Dialect.Placeholder(1),
				"evt-uc-1",
			)
			rec := httptest.NewRecorder()
			evH.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/events/queues/outbox/dead/replay", bytes.NewBufferString(`{"event_ids":["evt-uc-1"],"trace":"uc-tm-replay"}`)).WithContext(tenantCtx))
			if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"replayed":1`) {
				t.Fatalf("events replay = %d %s", rec.Code, rec.Body.String())
			}
			b, _ := scope.Current(tenantCtx)
			job := jobs.Job{
				ID: "job-uc-cancel", Type: "ops.sync", Version: 1, Owner: b.Ref, Actor: b.Principal,
				Payload: json.RawMessage(`{}`), DueAt: clk.Now(), Deadline: clk.Now().Add(time.Hour),
			}
			if err := mgr.Within(tenantCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
				return jStore.Enqueue(txCtx, job)
			}); err != nil {
				t.Fatal(err)
			}
			rec = httptest.NewRecorder()
			jH.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/jobs/job-uc-cancel/cancel", bytes.NewBufferString(`{"trace":"uc-tm-cancel"}`)).WithContext(tenantCtx))
			if rec.Code != http.StatusNoContent {
				t.Fatalf("jobs cancel = %d %s", rec.Code, rec.Body.String())
			}
			if cnt := env.Observer.Count(t, env.Observer.Table("pangolin_audit", "records"),
				fmt.Sprintf("tenant_id = %s AND trace IN (%s, %s)", env.Dialect.Placeholder(1), env.Dialect.Placeholder(2), env.Dialect.Placeholder(3)),
				"t-host", "uc-tm-replay", "uc-tm-cancel",
			); cnt < 2 {
				t.Fatalf("observer replay/cancel audit count = %d, want >= 2", cnt)
			}
		})
	})
}
