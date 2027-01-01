package http_test

import (
	"context"
	"encoding/csv"
	"errors"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/pangolin-framework/pangolin/domain"
	"github.com/pangolin-framework/pangolin/persistence/migration"
	"github.com/pangolin-framework/pangolin/persistence/sqlite"
	"github.com/pangolin-framework/pangolin/platform/audit"
	audithttp "github.com/pangolin-framework/pangolin/platform/audit/http"
	"github.com/pangolin-framework/pangolin/security/scope"
)

type stubAuth struct{ deny bool }

func (a stubAuth) Authorize(context.Context, string) error {
	if a.deny {
		return errors.New("denied")
	}
	return nil
}

type stubProv struct{}

func (stubProv) Kinds() []string { return []string{"tenant", "org.organization"} }
func (stubProv) Resolve(_ context.Context, p scope.PrincipalRef, ref scope.ScopeRef) (scope.ScopeBinding, error) {
	return scope.ScopeBinding{Ref: ref, Principal: p, AuthorityRevision: "1"}, nil
}
func (stubProv) Authorize(context.Context, scope.ScopeBinding, string) error { return nil }

func TestAuditHTTPHandlerCoverage(t *testing.T) {
	if _, err := audithttp.NewHandler(nil, stubAuth{}); !errors.Is(err, audit.ErrInvalid) {
		t.Fatal(err)
	}
	res, err := sqlite.Open(sqlite.Config{Path: filepath.Join(t.TempDir(), "ahttp.db"), MaxOpen: 2})
	if err != nil {
		t.Fatal(err)
	}
	defer res.Pool().Close()
	d := res.Dialect()
	r, _ := migration.New(res.Pool(), d, migration.JoinFS(map[string]fs.FS{
		"audit": audit.MigrationsFor(d.Engine), "chain": audit.ChainMigrationsFor(d.Engine),
	}), 4800023, 5000000)
	if err := r.Apply(context.Background(), []migration.ModuleMigrations{{Module: "audit", Directory: "audit"}, {Module: "chain", Directory: "chain"}}); err != nil {
		t.Fatal(err)
	}

	mgr, _ := audit.NewManager(res.Pool(), d, audit.WithHashChain(true))
	h, _ := audithttp.NewHandler(mgr, stubAuth{})
	deniedH, _ := audithttp.NewHandler(mgr, stubAuth{deny: true})

	reg, _ := scope.NewRegistry(func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{Kind: "user", ID: "=HYPERLINK(1)"}, "t1", true
	}, stubProv{})
	ctx, _ := reg.Bind(context.Background(), scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"})
	orgCtx, _ := reg.Bind(context.Background(), scope.ScopeRef{TenantID: "t1", Kind: "org.organization", ID: "org-1"})
	_, _ = mgr.Record(ctx, audit.Record{Action: "x.act", Resource: "x:1", Result: "ok", Trace: "-t"})

	for _, tc := range []struct {
		handler http.Handler
		reqCtx  context.Context
		method  string
		path    string
		want    int
	}{
		{h, ctx, http.MethodGet, "/audit/records?limit=5&offset=0&from=2020-01-01T00:00:00Z&to=2030-01-01T00:00:00Z", http.StatusOK},
		{h, ctx, http.MethodGet, "/audit/export?format=csv", http.StatusOK},
		{h, ctx, http.MethodGet, "/audit/export", http.StatusOK},
		{h, ctx, http.MethodGet, "/audit/export?format=xml", http.StatusBadRequest},
		// M10: invalid filter parameters return 400 Bad Request on both /records and /export.
		{h, ctx, http.MethodGet, "/audit/records?limit=1&cursor=%zz", http.StatusBadRequest},
		{h, ctx, http.MethodGet, "/audit/records?limit=2&limit=3", http.StatusBadRequest},
		{h, ctx, http.MethodGet, "/audit/records?limit=0", http.StatusBadRequest},
		{h, ctx, http.MethodGet, "/audit/records?limit=abc", http.StatusBadRequest},
		{h, ctx, http.MethodGet, "/audit/records?offset=-1", http.StatusBadRequest},
		{h, ctx, http.MethodGet, "/audit/records?offset=abc", http.StatusBadRequest},
		{h, ctx, http.MethodGet, "/audit/records?from=not-a-date", http.StatusBadRequest},
		{h, ctx, http.MethodGet, "/audit/records?to=not-a-date", http.StatusBadRequest},
		{h, ctx, http.MethodGet, "/audit/records?from=2030-01-01T00:00:00Z&to=2020-01-01T00:00:00Z", http.StatusBadRequest},
		{h, ctx, http.MethodGet, "/audit/export?format=csv&from=invalid", http.StatusBadRequest},
		// H3: verify requires tenant scope (403 on org scope or missing scope); records/export return 403 on missing scope.
		{h, ctx, http.MethodPost, "/audit/verify", http.StatusOK},
		{h, orgCtx, http.MethodPost, "/audit/verify", http.StatusForbidden},
		{h, context.Background(), http.MethodPost, "/audit/verify", http.StatusForbidden},
		{h, context.Background(), http.MethodGet, "/audit/records", http.StatusForbidden},
		{h, context.Background(), http.MethodGet, "/audit/export?format=csv", http.StatusForbidden},
		{deniedH, ctx, http.MethodGet, "/audit/records", http.StatusForbidden},
		{deniedH, ctx, http.MethodGet, "/audit/export", http.StatusForbidden},
		{deniedH, ctx, http.MethodPost, "/audit/verify", http.StatusForbidden},
	} {
		rec := httptest.NewRecorder()
		tc.handler.ServeHTTP(rec, httptest.NewRequest(tc.method, tc.path, nil).WithContext(tc.reqCtx))
		if rec.Code != tc.want {
			t.Fatalf("%s %s: got %d want %d body=%s", tc.method, tc.path, rec.Code, tc.want, rec.Body.String())
		}
	}

	// H2: Verify CSV attachment headers, nosniff, and formula sanitization.
	csvRec := httptest.NewRecorder()
	h.ServeHTTP(csvRec, httptest.NewRequest(http.MethodGet, "/audit/export?format=csv&action=x.act", nil).WithContext(ctx))
	if csvRec.Code != http.StatusOK {
		t.Fatalf("csv export status: %d", csvRec.Code)
	}
	if got := csvRec.Header().Get("Content-Disposition"); got != `attachment; filename="audit-export.csv"` {
		t.Fatalf("unexpected Content-Disposition: %q", got)
	}
	if got := csvRec.Header().Get("X-Content-Type-Options"); got != "nosniff" {
		t.Fatalf("unexpected X-Content-Type-Options: %q", got)
	}
	parsedCSV, err := csv.NewReader(strings.NewReader(csvRec.Body.String())).ReadAll()
	if err != nil || len(parsedCSV) < 2 || !strings.HasPrefix(parsedCSV[1][5], "'=HYPERLINK") {
		t.Fatalf("CSV formula was not sanitized: rows=%v err=%v", parsedCSV, err)
	}

	// Tampered chain returns 200 OK with valid=false report (not 500 Internal Error).
	_, _ = res.Pool().ExecContext(ctx, "UPDATE pangolin_audit_records SET action = 'TAMPERED' WHERE tenant_id = 't1'")
	recTamper := httptest.NewRecorder()
	h.ServeHTTP(recTamper, httptest.NewRequest(http.MethodPost, "/audit/verify", nil).WithContext(ctx))
	if recTamper.Code != http.StatusOK || !strings.Contains(recTamper.Body.String(), `"valid":false`) {
		t.Fatalf("tampered /audit/verify: got %d body=%s", recTamper.Code, recTamper.Body.String())
	}

	// H3: Closed DB triggers 500 error branches in queryRecords, exportRecords (buffered!), & verifyChain.
	_ = res.Pool().Close()
	for _, tc := range []struct{ method, path string }{
		{http.MethodGet, "/audit/records"},
		{http.MethodGet, "/audit/export?format=csv"},
		{http.MethodPost, "/audit/verify"},
	} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(tc.method, tc.path, nil).WithContext(ctx))
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("%s %s on closed DB: got %d want 500", tc.method, tc.path, rec.Code)
		}
	}
}

func TestAuditHTTPHandlerV060OptionsCursorAndProjector(t *testing.T) {
	res, err := sqlite.Open(sqlite.Config{Path: filepath.Join(t.TempDir(), "ahttp_v060.db"), MaxOpen: 2})
	if err != nil {
		t.Fatal(err)
	}
	defer res.Pool().Close()
	d := res.Dialect()
	r, _ := migration.New(res.Pool(), d, migration.JoinFS(map[string]fs.FS{
		"audit": audit.MigrationsFor(d.Engine), "chain": audit.ChainMigrationsFor(d.Engine),
	}), 4900002, 5000000)
	if err := r.Apply(context.Background(), []migration.ModuleMigrations{{Module: "audit", Directory: "audit"}, {Module: "chain", Directory: "chain"}}); err != nil {
		t.Fatal(err)
	}
	mgr, _ := audit.NewManager(res.Pool(), d,
		audit.WithHashChain(true),
		audit.WithIndexedProperties("credential_id", "source"),
	)
	h, err := audithttp.NewHandler(mgr, stubAuth{},
		audithttp.WithNextCursorHeader("X-Qalum-Next-Cursor"),
		audithttp.WithActionQueryParam("action", "event_type"),
		audithttp.WithFilterParser(func(req *http.Request, f *audit.QueryFilter) error {
			if cid := req.URL.Query().Get("credential_id"); cid != "" {
				if cid == "INVALID" {
					return errors.New("bad credential_id")
				}
				if f.Attributes == nil {
					f.Attributes = map[string]string{}
				}
				f.Attributes["credential_id"] = cid
			}
			return nil
		}),
		audithttp.WithRecordProjector(func(rec audit.StoredRecord) any {
			return map[string]any{
				"id":         rec.ID,
				"event_type": rec.Action,
				"detail":     rec.Extra.Map(),
			}
		}),
	)
	if err != nil {
		t.Fatal(err)
	}

	reg, _ := scope.NewRegistry(func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{Kind: "user", ID: "alice"}, "t1", true
	}, stubProv{})
	ctx, _ := reg.Bind(context.Background(), scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"})

	for _, ev := range []struct{ act, cid, src string }{
		{"role.grant", "pk_1", "claim"},
		{"role.revoke", "pk_1", "claim"},
		{"device.login", "pk_2", "manual"},
		{"role.grant", "pk_1", "manual"},
	} {
		_, err := mgr.Record(ctx, audit.Record{
			Action: ev.act, Resource: "r:1", Result: "ok", Trace: "tr",
			Extra: domain.NewExtraProperties(map[string]any{"credential_id": ev.cid, "source": ev.src}),
		})
		if err != nil {
			t.Fatal(err)
		}
	}

	// Query with multi-action comma-separated + repeated param, custom filter parser, projector, and custom cursor header.
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/audit/records?event_type=role.grant,role.revoke&credential_id=pk_1&limit=2&order=desc", nil).WithContext(ctx))
	if rec.Code != http.StatusOK {
		t.Fatalf("projected query status=%d body=%s", rec.Code, rec.Body.String())
	}
	nextCur := rec.Header().Get("X-Qalum-Next-Cursor")
	if nextCur == "" || !strings.Contains(rec.Body.String(), `"event_type"`) || !strings.Contains(rec.Body.String(), `"detail"`) {
		t.Fatalf("unexpected projected response header=%q body=%s", nextCur, rec.Body.String())
	}

	// Follow next cursor -> remaining 1 record, no next cursor header.
	rec2 := httptest.NewRecorder()
	h.ServeHTTP(rec2, httptest.NewRequest(http.MethodGet, "/audit/records?event_type=role.grant&event_type=role.revoke&credential_id=pk_1&limit=2&order=desc&cursor="+nextCur, nil).WithContext(ctx))
	if rec2.Code != http.StatusOK || rec2.Header().Get("X-Qalum-Next-Cursor") != "" {
		t.Fatalf("page 2 status=%d cursor=%q body=%s", rec2.Code, rec2.Header().Get("X-Qalum-Next-Cursor"), rec2.Body.String())
	}

	// Export JSONL with projector emits X-Qalum-Next-Cursor.
	expRec := httptest.NewRecorder()
	h.ServeHTTP(expRec, httptest.NewRequest(http.MethodGet, "/audit/export?format=jsonl&limit=2&order=asc", nil).WithContext(ctx))
	if expRec.Code != http.StatusOK || expRec.Header().Get("X-Qalum-Next-Cursor") == "" || !strings.Contains(expRec.Body.String(), `"event_type"`) {
		t.Fatalf("projected export status=%d cursor=%q body=%s", expRec.Code, expRec.Header().Get("X-Qalum-Next-Cursor"), expRec.Body.String())
	}

	// Error cases: invalid order, cursor+offset, invalid cursor, custom parser error.
	for _, badPath := range []string{
		"/audit/records?order=bogus",
		"/audit/records?cursor=2&offset=1",
		"/audit/records?cursor=bad",
		"/audit/records?credential_id=INVALID",
		"/audit/export?cursor=bad",
	} {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, badPath, nil).WithContext(ctx))
		if w.Code != http.StatusBadRequest {
			t.Fatalf("%s status=%d, want 400 body=%s", badPath, w.Code, w.Body.String())
		}
	}

	// Forbidden and closed-DB branches on projected export path.
	wForbid := httptest.NewRecorder()
	h.ServeHTTP(wForbid, httptest.NewRequest(http.MethodGet, "/audit/export?format=jsonl", nil))
	if wForbid.Code != http.StatusForbidden {
		t.Fatalf("projected export missing scope status=%d, want 403", wForbid.Code)
	}
	_ = res.Pool().Close()
	wErr := httptest.NewRecorder()
	h.ServeHTTP(wErr, httptest.NewRequest(http.MethodGet, "/audit/export?format=jsonl", nil).WithContext(ctx))
	if wErr.Code != http.StatusInternalServerError {
		t.Fatalf("projected export closed DB status=%d, want 500", wErr.Code)
	}
}
