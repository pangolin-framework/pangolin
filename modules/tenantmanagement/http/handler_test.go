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

	"github.com/pangolin-framework/pangolin/kernel/clock"
	tm "github.com/pangolin-framework/pangolin/modules/tenantmanagement"
	tmdb "github.com/pangolin-framework/pangolin/modules/tenantmanagement/database"
	tmhttp "github.com/pangolin-framework/pangolin/modules/tenantmanagement/http"
	dbport "github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/migration"
	"github.com/pangolin-framework/pangolin/persistence/sqlite"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/security/keyring"
	"github.com/pangolin-framework/pangolin/security/scope"
)

type permAuthz map[string]bool

func (a permAuthz) Authorize(_ context.Context, perm string) error {
	if a[perm] {
		return nil
	}
	return scope.ErrDenied
}

func setupTMHandler(t *testing.T, auth permAuthz, isHost *bool) (*tmhttp.Handler, context.Context) {
	t.Helper()
	ctx := context.Background()
	res, err := sqlite.Open(sqlite.Config{Path: filepath.Join(t.TempDir(), "tm_http.db"), MaxOpen: 4})
	if err != nil {
		t.Fatal(err)
	}
	db := res.Pool()
	t.Cleanup(func() { _ = db.Close() })

	runner, err := migration.New(db, dbport.SQLiteDialect, migration.JoinFS(map[string]fs.FS{
		"tm": tmdb.MigrationsFor(dbport.EngineSQLite),
	}), 4960011, 5000000)
	if err != nil {
		t.Fatal(err)
	}
	if err := runner.Apply(ctx, []migration.ModuleMigrations{{Module: "tm", Directory: "tm"}}); err != nil {
		t.Fatal(err)
	}
	store, err := tmdb.NewStore(db, dbport.SQLiteDialect)
	if err != nil {
		t.Fatal(err)
	}
	clk := clock.NewFake(time.Date(2026, 12, 26, 1, 0, 0, 0, time.UTC))
	mem, err := keyring.NewMemoryStore()
	if err != nil {
		t.Fatal(err)
	}
	kr, err := keyring.NewManager(mem, keyring.WithClock(clk))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := kr.EnsureActive(ctx, tm.PurposeTenantDSN, keyring.AlgAES256GCM); err != nil {
		t.Fatal(err)
	}
	svc, err := tm.NewService(store, func(context.Context) bool { return *isHost },
		tm.WithClock(clk),
		tm.WithKeyRing(kr),
	)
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
		return scope.PrincipalRef{Kind: "user", ID: "admin"}, "host", true
	}
	sReg, err := scope.NewRegistry(idFn, scope.TenantScopeProvider{Identity: idFn})
	if err != nil {
		t.Fatal(err)
	}
	hCtx, err := sReg.Bind(ctx, scope.ScopeRef{TenantID: "host", Kind: "tenant", ID: "host"})
	if err != nil {
		t.Fatal(err)
	}
	h, err := tmhttp.NewHandler(svc, mgr, auth)
	if err != nil {
		t.Fatal(err)
	}
	return h, hCtx
}

func TestTenantManagementHTTPHandler(t *testing.T) {
	if _, err := tmhttp.NewHandler(nil, nil, nil); err == nil {
		t.Fatal("expected error for nil deps")
	}
	isHost := true
	allow := permAuthz{
		tmhttp.PermissionRead:  true,
		tmhttp.PermissionWrite: true,
	}
	h, hCtx := setupTMHandler(t, allow, &isHost)

	do := func(method, path, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader(body)).WithContext(hCtx)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}

	// Create with dedicated DSN — secret must NEVER appear in response.
	secret := "postgres://user:supersecret@db.local/acme"
	body, _ := json.Marshal(map[string]any{
		"id":            "t-acme",
		"name":          "Acme",
		"dedicated_dsn": secret,
	})
	rec := do(http.MethodPost, "/tenants", string(body))
	if rec.Code != http.StatusCreated {
		t.Fatalf("create = %d %s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), secret) || strings.Contains(rec.Body.String(), "dsn_ciphertext") {
		t.Fatalf("response leaked secret: %s", rec.Body.String())
	}
	if rec.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("missing security headers")
	}

	// Duplicate create -> 409 Conflict
	if rec := do(http.MethodPost, "/tenants", string(body)); rec.Code != http.StatusConflict {
		t.Fatalf("dup create = %d %s", rec.Code, rec.Body.String())
	}

	// Invalid UUID name -> 400
	if rec := do(http.MethodPost, "/tenants", `{"id":"t-2","name":"11111111-1111-4111-8111-111111111111"}`); rec.Code != http.StatusBadRequest {
		t.Fatalf("uuid name = %d %s", rec.Code, rec.Body.String())
	}

	// Lookup by name (case-insensitive) and missing -> 404
	if rec := do(http.MethodGet, "/tenants/ACME", ""); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"t-acme"`) {
		t.Fatalf("lookup = %d %s", rec.Code, rec.Body.String())
	}
	if rec := do(http.MethodGet, "/tenants/missing", ""); rec.Code != http.StatusNotFound {
		t.Fatalf("lookup missing = %d %s", rec.Code, rec.Body.String())
	}
	if rec := do(http.MethodGet, "/tenants/"+strings.Repeat("x", 200), ""); rec.Code != http.StatusBadRequest {
		t.Fatalf("lookup oversized = %d %s", rec.Code, rec.Body.String())
	}

	// Rename (version 1 -> 2), reject bad expected_version
	if rec := do(http.MethodPatch, "/tenants/t-acme/name", `{"name":"Acme Corp","expected_version":0}`); rec.Code != http.StatusBadRequest {
		t.Fatalf("rename bad ver = %d", rec.Code)
	}
	if rec := do(http.MethodPatch, "/tenants/t-acme/name", `{"name":"Acme Corp","expected_version":1}`); rec.Code != http.StatusNoContent {
		t.Fatalf("rename = %d %s", rec.Code, rec.Body.String())
	}
	if rec := do(http.MethodPatch, "/tenants/t-acme/name", `{"name":"Acme Corp 2","expected_version":1}`); rec.Code != http.StatusConflict {
		t.Fatalf("stale rename = %d", rec.Code)
	}

	// Rotate DSN (version 2 -> 3), never echoes plaintext
	newSecret := "postgres://user:rotated@db.local/acme"
	rotBody, _ := json.Marshal(map[string]any{"dsn": newSecret, "expected_version": 2})
	if rec := do(http.MethodPost, "/tenants/t-acme/dsn", `{"dsn":"x","expected_version":0}`); rec.Code != http.StatusBadRequest {
		t.Fatalf("rotate bad ver = %d", rec.Code)
	}
	rec = do(http.MethodPost, "/tenants/t-acme/dsn", string(rotBody))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"dsn_version":2`) || strings.Contains(rec.Body.String(), newSecret) {
		t.Fatalf("rotate = %d %s", rec.Code, rec.Body.String())
	}

	// Suspend (version 3 -> 4)
	if rec := do(http.MethodPost, "/tenants/t-acme/suspend", `{"expected_version":0}`); rec.Code != http.StatusBadRequest {
		t.Fatalf("suspend bad ver = %d", rec.Code)
	}
	if rec := do(http.MethodPost, "/tenants/t-acme/suspend", `{"expected_version":3}`); rec.Code != http.StatusNoContent {
		t.Fatalf("suspend = %d %s", rec.Code, rec.Body.String())
	}

	// Soft-delete validation and query-param + JSON body paths
	if rec := do(http.MethodDelete, "/tenants/t-acme?expected_version=0", ""); rec.Code != http.StatusBadRequest {
		t.Fatalf("delete bad query = %d", rec.Code)
	}
	if rec := do(http.MethodDelete, "/tenants/t-acme", `{"expected_version":0}`); rec.Code != http.StatusBadRequest {
		t.Fatalf("delete bad body ver = %d", rec.Code)
	}
	if rec := do(http.MethodDelete, "/tenants/t-acme", `{"expected_version":4}`); rec.Code != http.StatusNoContent {
		t.Fatalf("delete body = %d %s", rec.Code, rec.Body.String())
	}
	if rec := do(http.MethodDelete, "/tenants/missing?expected_version=1", ""); rec.Code != http.StatusNotFound {
		t.Fatalf("delete missing = %d", rec.Code)
	}

	// Bad JSON / unknown field / trailing / empty / oversized
	for _, tc := range []struct {
		body string
		want int
	}{
		{"", http.StatusBadRequest},
		{`{"id":"x","unknown":1}`, http.StatusBadRequest},
		{`{"id":"x","name":"y"} {}`, http.StatusBadRequest},
		{`{"id":"` + strings.Repeat("a", 70000) + `"}`, http.StatusRequestEntityTooLarge},
	} {
		req := httptest.NewRequest(http.MethodPost, "/tenants", bytes.NewBufferString(tc.body)).WithContext(hCtx)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != tc.want {
			t.Fatalf("bad body len=%d -> %d, want %d", len(tc.body), rec.Code, tc.want)
		}
	}

	// Non-host caller gets 403 HOST_ONLY on both mutations and lookups
	isHost = false
	if rec := do(http.MethodPost, "/tenants", `{"id":"t-no","name":"NoHost"}`); rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "HOST_ONLY") {
		t.Fatalf("non-host create = %d %s", rec.Code, rec.Body.String())
	}
	if rec := do(http.MethodGet, "/tenants/acme", ""); rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "HOST_ONLY") {
		t.Fatalf("non-host lookup = %d %s", rec.Code, rec.Body.String())
	}

	// Permission denial -> 403 ACCESS_DENIED
	isHost = true
	denyH, _ := setupTMHandler(t, permAuthz{}, &isHost)
	for _, tc := range []struct{ method, path, body string }{
		{http.MethodPost, "/tenants", `{"id":"x","name":"x"}`},
		{http.MethodGet, "/tenants/x", ""},
		{http.MethodPatch, "/tenants/x/name", `{"name":"y","expected_version":1}`},
		{http.MethodPost, "/tenants/x/suspend", `{"expected_version":1}`},
		{http.MethodDelete, "/tenants/x?expected_version=1", ""},
		{http.MethodPost, "/tenants/x/dsn", `{"dsn":"d","expected_version":1}`},
	} {
		req := httptest.NewRequest(tc.method, tc.path, strings.NewReader(tc.body)).WithContext(hCtx)
		rec := httptest.NewRecorder()
		denyH.ServeHTTP(rec, req)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("denied %s %s = %d", tc.method, tc.path, rec.Code)
		}
	}
}
