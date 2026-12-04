package http_test

import (
	"context"
	"errors"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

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

func (stubProv) Kinds() []string { return []string{"tenant"} }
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
	}), 4700004, 5000000)
	_ = r.Apply(context.Background(), []migration.ModuleMigrations{{Module: "audit", Directory: "audit"}, {Module: "chain", Directory: "chain"}})

	mgr, _ := audit.NewManager(res.Pool(), d, audit.WithHashChain(true))
	h, _ := audithttp.NewHandler(mgr, stubAuth{})
	deniedH, _ := audithttp.NewHandler(mgr, stubAuth{deny: true})

	reg, _ := scope.NewRegistry(func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{Kind: "user", ID: "auditor"}, "t1", true
	}, stubProv{})
	ctx, _ := reg.Bind(context.Background(), scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"})
	_, _ = mgr.Record(ctx, audit.Record{Action: "x.act", Resource: "x:1", Result: "ok", Trace: "t"})

	for _, tc := range []struct {
		handler http.Handler
		method  string
		path    string
		want    int
	}{
		{h, http.MethodGet, "/audit/records?limit=5&offset=0&from=2020-01-01T00:00:00Z&to=2030-01-01T00:00:00Z", http.StatusOK},
		{h, http.MethodGet, "/audit/export?format=csv", http.StatusOK},
		{h, http.MethodGet, "/audit/export", http.StatusOK},
		{h, http.MethodGet, "/audit/export?format=xml", http.StatusBadRequest},
		{h, http.MethodPost, "/audit/verify", http.StatusOK},
		{deniedH, http.MethodGet, "/audit/records", http.StatusForbidden},
		{deniedH, http.MethodGet, "/audit/export", http.StatusForbidden},
		{deniedH, http.MethodPost, "/audit/verify", http.StatusForbidden},
	} {
		rec := httptest.NewRecorder()
		tc.handler.ServeHTTP(rec, httptest.NewRequest(tc.method, tc.path, nil).WithContext(ctx))
		if rec.Code != tc.want {
			t.Fatalf("%s %s: got %d want %d", tc.method, tc.path, rec.Code, tc.want)
		}
	}
	// Closed DB triggers 500 error branches in queryRecords & verifyChain.
	_ = res.Pool().Close()
	for _, tc := range []struct{ method, path string }{
		{http.MethodGet, "/audit/records"},
		{http.MethodPost, "/audit/verify"},
	} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(tc.method, tc.path, nil).WithContext(ctx))
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("%s %s on closed DB: got %d want 500", tc.method, tc.path, rec.Code)
		}
	}
}
