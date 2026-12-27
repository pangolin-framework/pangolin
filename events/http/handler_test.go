package http_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	evdb "github.com/pangolin-framework/pangolin/events/database"
	"github.com/pangolin-framework/pangolin/events/distributed"
	evhttp "github.com/pangolin-framework/pangolin/events/http"
	"github.com/pangolin-framework/pangolin/events/outbox"
	"github.com/pangolin-framework/pangolin/kernel/clock"
	dbport "github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/migration"
	"github.com/pangolin-framework/pangolin/persistence/sqlite"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/platform/audit"
	"github.com/pangolin-framework/pangolin/security/scope"
)

type permAuthz map[string]bool

func (a permAuthz) Authorize(_ context.Context, perm string) error {
	if a[perm] {
		return nil
	}
	return scope.ErrDenied
}

func setupEventsHandler(t *testing.T, auth permAuthz) (*evhttp.Handler, *evdb.Store, uow.UnitOfWorkManager, context.Context, func(string, ...any)) {
	t.Helper()
	ctx := context.Background()
	res, err := sqlite.Open(sqlite.Config{Path: filepath.Join(t.TempDir(), "ev_http.db"), MaxOpen: 4})
	if err != nil {
		t.Fatal(err)
	}
	db := res.Pool()
	t.Cleanup(func() { _ = db.Close() })

	sources := migration.JoinFS(map[string]fs.FS{
		"audit":  audit.MigrationsFor(dbport.EngineSQLite),
		"scope":  migration.ScopeMigrationsFor(dbport.EngineSQLite),
		"events": evdb.MigrationsFor(dbport.EngineSQLite),
	})
	runner, err := migration.New(db, dbport.SQLiteDialect, sources, 0, 5000000)
	if err != nil {
		t.Fatal(err)
	}
	if err := runner.Apply(ctx, []migration.ModuleMigrations{
		{Module: "audit", Directory: "audit"},
		{Module: "scope", DependsOn: []string{"audit"}, Directory: "scope"},
		{Module: "events", DependsOn: []string{"scope"}, Directory: "events"},
	}); err != nil {
		t.Fatal(err)
	}
	exec := func(q string, args ...any) {
		if _, err := db.ExecContext(ctx, q, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO pangolin_resource_scopes(tenant_id,scope_kind,scope_id,state,version) VALUES('t1','tenant','t1','active',1)`)

	clk := clock.NewFake(time.Date(2026, 12, 26, 1, 0, 0, 0, time.UTC))
	pol := outbox.Policy{Lease: 5 * time.Second, SendTimeout: time.Second, RetryInitial: time.Second, RetryMax: 10 * time.Second, MaxAttempts: 1}
	st, err := evdb.NewStore(db, dbport.SQLiteDialect, pol, evdb.WithClock(clk))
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
		return scope.PrincipalRef{Kind: "user", ID: "ops"}, "t1", true
	}
	sReg, err := scope.NewRegistry(idFn, scope.TenantScopeProvider{Identity: idFn})
	if err != nil {
		t.Fatal(err)
	}
	aCtx, err := sReg.Bind(ctx, scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"})
	if err != nil {
		t.Fatal(err)
	}
	h, err := evhttp.NewHandler(st, mgr, auth)
	if err != nil {
		t.Fatal(err)
	}
	return h, st, mgr, aCtx, exec
}

func TestEventsHTTPHandler(t *testing.T) {
	if _, err := evhttp.NewHandler(nil, nil, nil); err == nil {
		t.Fatal("expected error for nil deps")
	}
	allow := permAuthz{
		evdb.PermissionQueueRead:   true,
		evdb.PermissionQueueReplay: true,
	}
	h, st, mgr, aCtx, exec := setupEventsHandler(t, allow)

	// Empty dead-letter list normalizes to [].
	req := httptest.NewRequest(http.MethodGet, "/events/queues/outbox/dead", nil).WithContext(aCtx)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"entries":[]`) {
		t.Fatalf("empty dead = %d %s", rec.Code, rec.Body.String())
	}
	if rec.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("missing security headers: %v", rec.Header())
	}

	// Seed one dead outbox event.
	env := distributed.Envelope{
		ID: "evt-1", Type: "order.created", SchemaVersion: 1,
		OccurredAt: time.Date(2026, 12, 26, 0, 50, 0, 0, time.UTC),
		TenantID:   "t1", ScopeKind: "tenant", ScopeID: "t1",
		Producer: "orders", CorrelationID: "c1", Payload: json.RawMessage(`{"x":1}`),
	}
	raw, _ := distributed.Encode(env)
	if err := mgr.Within(aCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(uCtx context.Context) error {
		return st.Append(uCtx, env, raw)
	}); err != nil {
		t.Fatal(err)
	}
	exec(`UPDATE pangolin_events_outbox SET state='dead', attempts=3, last_error='boom' WHERE event_id='evt-1'`)

	// Cross-tenant isolation: t2 dead event must not leak to t1; ?scope=global requires Host + global perm.
	exec("INSERT INTO pangolin_resource_scopes(tenant_id,scope_kind,scope_id,state,version) VALUES('t2','tenant','t2','active',1)")
	exec("UPDATE pangolin_events_outbox SET tenant_id='t2',scope_id='t2' WHERE event_id='evt-1'")
	req = httptest.NewRequest(http.MethodGet, "/events/queues/outbox/dead", nil).WithContext(aCtx)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), "t2") {
		t.Fatalf("t1 must not see t2 dead event: %d %s", rec.Code, rec.Body.String())
	}
	req = httptest.NewRequest(http.MethodGet, "/events/queues/outbox/stats", nil).WithContext(aCtx)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"dead":0`) {
		t.Fatalf("t1 stats must not count t2: %d %s", rec.Code, rec.Body.String())
	}
	// Non-host global request rejected.
	req = httptest.NewRequest(http.MethodGet, "/events/queues/outbox/dead?scope=global", nil).WithContext(aCtx)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("non-host global dead expected 403, got %d %s", rec.Code, rec.Body.String())
	}
	// Invalid scope filter rejected.
	req = httptest.NewRequest(http.MethodGet, "/events/queues/outbox/stats?scope=invalid", nil).WithContext(aCtx)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("invalid scope filter expected 400, got %d %s", rec.Code, rec.Body.String())
	}
	// Host checker without global perm rejected; Host checker with global perm allowed.
	hHostNoPerm, err := evhttp.NewHandler(st, mgr, allow, evhttp.WithHostChecker(func(context.Context) bool { return true }))
	if err != nil {
		t.Fatal(err)
	}
	req = httptest.NewRequest(http.MethodGet, "/events/queues/outbox/dead?scope=global", nil).WithContext(aCtx)
	rec = httptest.NewRecorder()
	hHostNoPerm.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("host without global perm expected 403, got %d %s", rec.Code, rec.Body.String())
	}
	allowGlobal := permAuthz{
		evdb.PermissionQueueRead:       true,
		evdb.PermissionQueueReadGlobal: true,
		evdb.PermissionQueueReplay:     true,
	}
	hGlobal, err := evhttp.NewHandler(st, mgr, allowGlobal, evhttp.WithHostChecker(func(context.Context) bool { return true }))
	if err != nil {
		t.Fatal(err)
	}
	req = httptest.NewRequest(http.MethodGet, "/events/queues/outbox/dead?scope=global", nil).WithContext(aCtx)
	rec = httptest.NewRecorder()
	hGlobal.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"evt-1"`) {
		t.Fatalf("host global dead expected evt-1: %d %s", rec.Code, rec.Body.String())
	}
	req = httptest.NewRequest(http.MethodGet, "/events/queues/outbox/stats?scope=global", nil).WithContext(aCtx)
	rec = httptest.NewRecorder()
	hGlobal.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"dead":1`) {
		t.Fatalf("host global stats expected dead=1: %d %s", rec.Code, rec.Body.String())
	}
	// Restore row to t1 for remaining tests.
	exec("UPDATE pangolin_events_outbox SET tenant_id='t1',scope_id='t1' WHERE event_id='evt-1'")

	// Stats
	req = httptest.NewRequest(http.MethodGet, "/events/queues/outbox/stats", nil).WithContext(aCtx)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"dead":1`) {
		t.Fatalf("stats = %d %s", rec.Code, rec.Body.String())
	}

	// Dead list with valid and invalid pagination
	req = httptest.NewRequest(http.MethodGet, "/events/queues/outbox/dead?limit=10&offset=0", nil).WithContext(aCtx)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"evt-1"`) {
		t.Fatalf("dead = %d %s", rec.Code, rec.Body.String())
	}
	for _, path := range []string{
		"/events/queues/bogus/stats",
		"/events/queues/bogus/dead",
		"/events/queues/outbox/dead?limit=0",
		"/events/queues/outbox/dead?limit=201",
		"/events/queues/outbox/dead?offset=-1",
	} {
		req = httptest.NewRequest(http.MethodGet, path, nil).WithContext(aCtx)
		rec = httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusBadRequest || rec.Header().Get("Content-Type") != "application/problem+json" {
			t.Fatalf("%s = %d %s", path, rec.Code, rec.Body.String())
		}
	}

	// Replay invalid cases
	badBodies := []struct {
		path string
		body string
		want int
	}{
		{"/events/queues/bogus/dead/replay", `{"event_ids":["evt-1"]}`, http.StatusBadRequest},
		{"/events/queues/outbox/dead/replay", ``, http.StatusBadRequest},
		{"/events/queues/outbox/dead/replay", `{"event_ids":["evt-1"],"extra":1}`, http.StatusBadRequest},
		{"/events/queues/outbox/dead/replay", `{"event_ids":["evt-1"]} {}`, http.StatusBadRequest},
		{"/events/queues/outbox/dead/replay", `{"event_ids":[]}`, http.StatusBadRequest},
		{"/events/queues/outbox/dead/replay", `{"event_ids":["evt-1"],"trace":"bad trace with spaces"}`, http.StatusBadRequest},
		{"/events/queues/outbox/dead/replay", `{"event_ids":["` + strings.Repeat("a", 70000) + `"]}`, http.StatusRequestEntityTooLarge},
	}
	for _, tc := range badBodies {
		req = httptest.NewRequest(http.MethodPost, tc.path, strings.NewReader(tc.body)).WithContext(aCtx)
		rec = httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != tc.want {
			t.Fatalf("POST %s (%d bytes) = %d, want %d (%s)", tc.path, len(tc.body), rec.Code, tc.want, rec.Body.String())
		}
	}

	// Replay happy path
	payload, _ := json.Marshal(map[string]any{"event_ids": []string{"evt-1"}, "trace": "tr-1"})
	req = httptest.NewRequest(http.MethodPost, "/events/queues/outbox/dead/replay", bytes.NewReader(payload)).WithContext(aCtx)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"replayed":1`) {
		t.Fatalf("replay = %d %s", rec.Code, rec.Body.String())
	}

	// Replay batch > 200 rejected
	tooMany := make([]string, 201)
	for i := range tooMany {
		tooMany[i] = "e"
	}
	over, _ := json.Marshal(map[string]any{"event_ids": tooMany})
	req = httptest.NewRequest(http.MethodPost, "/events/queues/outbox/dead/replay", bytes.NewReader(over)).WithContext(aCtx)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("replay >200 = %d", rec.Code)
	}

	// Authorization denials
	denyH, err := evhttp.NewHandler(st, mgr, permAuthz{})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ method, path, body string }{
		{http.MethodGet, "/events/queues/outbox/stats", ""},
		{http.MethodGet, "/events/queues/outbox/dead", ""},
		{http.MethodPost, "/events/queues/outbox/dead/replay", `{"event_ids":["evt-1"]}`},
	} {
		req = httptest.NewRequest(tc.method, tc.path, strings.NewReader(tc.body)).WithContext(aCtx)
		rec = httptest.NewRecorder()
		denyH.ServeHTTP(rec, req)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("denied %s %s = %d", tc.method, tc.path, rec.Code)
		}
	}

	// Internal DB error path via separate closed-DB handler.
	closedH, closedSt, _, closedCtx, _ := setupEventsHandler(t, allow)
	_ = closedSt
	req = httptest.NewRequest(http.MethodGet, "/events/queues/inbox/stats", nil).WithContext(closedCtx)
	rec = httptest.NewRecorder()
	closedH.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("inbox stats = %d", rec.Code)
	}
	req = httptest.NewRequest(http.MethodPost, "/events/queues/outbox/dead/replay", strings.NewReader(`{"event_ids":["evt-1"]}`)).WithContext(context.Background())
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("missing scope replay = %d", rec.Code)
	}
	// Missing store DB via closed connection triggers 500 paths.
	closedH2, closedCtx2, closeDB := setupEventsHandlerWithClose(t, allow)
	closeDB()
	for _, tc := range []struct{ method, path, body string }{
		{http.MethodGet, "/events/queues/outbox/stats", ""},
		{http.MethodGet, "/events/queues/outbox/dead", ""},
		{http.MethodPost, "/events/queues/outbox/dead/replay", `{"event_ids":["evt-1"]}`},
	} {
		req = httptest.NewRequest(tc.method, tc.path, strings.NewReader(tc.body)).WithContext(closedCtx2)
		rec = httptest.NewRecorder()
		closedH2.ServeHTTP(rec, req)
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("closed %s %s = %d", tc.method, tc.path, rec.Code)
		}
	}
}

func setupEventsHandlerWithClose(t *testing.T, auth permAuthz) (*evhttp.Handler, context.Context, func()) {
	t.Helper()
	ctx := context.Background()
	res, err := sqlite.Open(sqlite.Config{Path: filepath.Join(t.TempDir(), "ev_closed.db"), MaxOpen: 2})
	if err != nil {
		t.Fatal(err)
	}
	db := res.Pool()
	pol := outbox.Policy{Lease: 5 * time.Second, SendTimeout: time.Second, RetryInitial: time.Second, RetryMax: 10 * time.Second, MaxAttempts: 1}
	st, err := evdb.NewStore(db, dbport.SQLiteDialect, pol)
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
		return scope.PrincipalRef{Kind: "user", ID: "ops"}, "t1", true
	}
	sReg, err := scope.NewRegistry(idFn, scope.TenantScopeProvider{Identity: idFn})
	if err != nil {
		t.Fatal(err)
	}
	aCtx, err := sReg.Bind(ctx, scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"})
	if err != nil {
		t.Fatal(err)
	}
	h, err := evhttp.NewHandler(st, mgr, auth)
	if err != nil {
		t.Fatal(err)
	}
	return h, aCtx, func() { _ = db.Close() }
}
