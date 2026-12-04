package http_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/modules/objectversioning"
	ovdb "github.com/pangolin-framework/pangolin/modules/objectversioning/database"
	ovhttp "github.com/pangolin-framework/pangolin/modules/objectversioning/http"
	"github.com/pangolin-framework/pangolin/persistence/migration"
	"github.com/pangolin-framework/pangolin/persistence/sqlite"
	"github.com/pangolin-framework/pangolin/security/scope"
)

type fakeAuth struct{ allow map[string]bool }

func (a fakeAuth) Authorize(_ context.Context, p string) error {
	if a.allow[p] {
		return nil
	}
	return scope.ErrDenied
}

func scopedReq(t *testing.T, method, target string, body []byte) *http.Request {
	t.Helper()
	resolver := scope.NewTenantResolver(func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{Kind: "user", ID: "u1"}, "t1", true
	})
	ctx, err := resolver.Bind(context.Background(), scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"})
	if err != nil {
		t.Fatal(err)
	}
	return httptest.NewRequest(method, target, bytes.NewReader(body)).WithContext(ctx)
}

func TestObjectVersioningHTTPHandler(t *testing.T) {
	if _, err := ovhttp.NewHandler(nil, nil); err == nil {
		t.Fatal("expected error on nil deps")
	}
	res, err := sqlite.Open(sqlite.Config{Path: filepath.Join(t.TempDir(), "ovhttp.db"), MaxOpen: 2})
	if err != nil {
		t.Fatal(err)
	}
	defer res.Pool().Close()
	d := res.Dialect()
	mig, _ := migration.New(res.Pool(), d, migration.JoinFS(map[string]fs.FS{"ov": ovdb.MigrationsFor(d.Engine)}), 4800004, 5000000)
	if err := mig.Apply(context.Background(), []migration.ModuleMigrations{{Module: "ov", Directory: "ov"}}); err != nil {
		t.Fatal(err)
	}
	st, _ := ovdb.NewStore(res.Pool(), d)
	svc, _ := objectversioning.NewService(st)
	auth := fakeAuth{allow: map[string]bool{
		objectversioning.PermissionRead:   true,
		objectversioning.PermissionManage: true,
	}}
	h, err := ovhttp.NewHandler(svc, auth)
	if err != nil {
		t.Fatal(err)
	}
	hDenied, _ := ovhttp.NewHandler(svc, fakeAuth{})

	// Forbidden checks on all routes.
	for _, tc := range []struct{ m, p string }{
		{"GET", "/object-versions/doc/d1"},
		{"POST", "/object-versions/doc/d1/commit"},
		{"POST", "/object-versions/doc/d1/publish"},
		{"POST", "/object-versions/doc/d1/restore"},
		{"GET", "/object-versions/doc/d1/diff"},
		{"GET", "/object-versions/doc/d1/as-of"},
		{"PUT", "/object-versions/doc/d1/labels/pub"},
		{"GET", "/object-versions/doc/d1/labels/pub"},
		{"POST", "/object-versions/versions/v1/pins/h1"},
		{"DELETE", "/object-versions/versions/v1/pins/h1"},
	} {
		rr := httptest.NewRecorder()
		hDenied.ServeHTTP(rr, scopedReq(t, tc.m, tc.p, nil))
		if rr.Code != http.StatusForbidden {
			t.Fatalf("%s %s expected 403, got %d", tc.m, tc.p, rr.Code)
		}
	}

	// Commit v1 (201) and dedup commit (200).
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, scopedReq(t, "POST", "/object-versions/doc/d1/commit", []byte(`{"state":{"a":1},"note":"v1"}`)))
	if rr.Code != http.StatusCreated {
		t.Fatalf("commit: %d %s", rr.Code, rr.Body.String())
	}
	var commitResp struct {
		Version objectversioning.Version `json:"version"`
		Created bool                     `json:"created"`
	}
	_ = json.Unmarshal(rr.Body.Bytes(), &commitResp)

	rr = httptest.NewRecorder()
	h.ServeHTTP(rr, scopedReq(t, "POST", "/object-versions/doc/d1/commit", []byte(`{"state":{"a":1}}`)))
	if rr.Code != http.StatusOK {
		t.Fatalf("dedup commit expected 200, got %d", rr.Code)
	}
	rr = httptest.NewRecorder()
	h.ServeHTTP(rr, scopedReq(t, "POST", "/object-versions/doc/d1/commit", []byte(`{bad`)))
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("bad json expected 400, got %d", rr.Code)
	}

	// Publish v2 with effective_from.
	eff := time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC).Format(time.RFC3339)
	rr = httptest.NewRecorder()
	h.ServeHTTP(rr, scopedReq(t, "POST", "/object-versions/doc/d1/publish", []byte(`{"state":{"a":2},"effective_from":"`+eff+`"}`)))
	if rr.Code != http.StatusOK {
		t.Fatalf("publish: %d %s", rr.Code, rr.Body.String())
	}
	var v2 objectversioning.Version
	_ = json.Unmarshal(rr.Body.Bytes(), &v2)

	// List, Diff, As-Of, Label, Pin/Unpin, Restore.
	rr = httptest.NewRecorder()
	h.ServeHTTP(rr, scopedReq(t, "GET", "/object-versions/doc/d1", nil))
	if rr.Code != http.StatusOK {
		t.Fatalf("list: %d", rr.Code)
	}
	rr = httptest.NewRecorder()
	h.ServeHTTP(rr, scopedReq(t, "GET", "/object-versions/doc/d1/diff?from="+commitResp.Version.ID+"&to="+v2.ID, nil))
	if rr.Code != http.StatusOK {
		t.Fatalf("diff: %d %s", rr.Code, rr.Body.String())
	}
	rr = httptest.NewRecorder()
	h.ServeHTTP(rr, scopedReq(t, "GET", "/object-versions/doc/d1/as-of?at="+eff, nil))
	if rr.Code != http.StatusOK {
		t.Fatalf("as-of: %d %s", rr.Code, rr.Body.String())
	}
	rr = httptest.NewRecorder()
	h.ServeHTTP(rr, scopedReq(t, "GET", "/object-versions/doc/d1/as-of?at=bad", nil))
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("as-of bad: %d", rr.Code)
	}
	rr = httptest.NewRecorder()
	h.ServeHTTP(rr, scopedReq(t, "PUT", "/object-versions/doc/d1/labels/stable", []byte(`{"version_id":"`+v2.ID+`"}`)))
	if rr.Code != http.StatusNoContent {
		t.Fatalf("setLabel: %d", rr.Code)
	}
	rr = httptest.NewRecorder()
	h.ServeHTTP(rr, scopedReq(t, "GET", "/object-versions/doc/d1/labels/stable", nil))
	if rr.Code != http.StatusOK {
		t.Fatalf("getByLabel: %d", rr.Code)
	}
	rr = httptest.NewRecorder()
	h.ServeHTTP(rr, scopedReq(t, "GET", "/object-versions/doc/d1/labels/missing", nil))
	if rr.Code != http.StatusNotFound {
		t.Fatalf("missing label: %d", rr.Code)
	}
	rr = httptest.NewRecorder()
	h.ServeHTTP(rr, scopedReq(t, "POST", "/object-versions/versions/"+v2.ID+"/pins/case-1", nil))
	if rr.Code != http.StatusNoContent {
		t.Fatalf("pin: %d", rr.Code)
	}
	rr = httptest.NewRecorder()
	h.ServeHTTP(rr, scopedReq(t, "DELETE", "/object-versions/versions/"+v2.ID+"/pins/case-1", nil))
	if rr.Code != http.StatusNoContent {
		t.Fatalf("unpin: %d", rr.Code)
	}
	rr = httptest.NewRecorder()
	h.ServeHTTP(rr, scopedReq(t, "POST", "/object-versions/doc/d1/restore", []byte(`{"target_version_id":"`+commitResp.Version.ID+`","current_state":{"a":3}}`)))
	if rr.Code != http.StatusCreated {
		t.Fatalf("restore: %d %s", rr.Code, rr.Body.String())
	}
	// Bad JSON & service error paths.
	for _, tc := range []struct {
		m, p string
		body []byte
		want int
	}{
		{"POST", "/object-versions/doc/d1/commit", []byte(`{}`), http.StatusBadRequest},
		{"POST", "/object-versions/doc/d1/publish", []byte(`{bad`), http.StatusBadRequest},
		{"POST", "/object-versions/doc/d1/publish", []byte(`{}`), http.StatusBadRequest},
		{"POST", "/object-versions/doc/d1/restore", []byte(`{bad`), http.StatusBadRequest},
		{"POST", "/object-versions/doc/d1/restore", []byte(`{"target_version_id":"missing"}`), http.StatusNotFound},
		{"GET", "/object-versions/doc/d1/diff?from=missing&to=missing", nil, http.StatusNotFound},
		{"GET", "/object-versions/doc/d1/as-of?at=2020-01-01T00:00:00Z", nil, http.StatusNotFound},
		{"PUT", "/object-versions/doc/d1/labels/x", []byte(`{bad`), http.StatusBadRequest},
		{"PUT", "/object-versions/doc/d1/labels/x", []byte(`{"version_id":"missing"}`), http.StatusNotFound},
		{"POST", "/object-versions/versions/missing/pins/h1", nil, http.StatusNotFound},
	} {
		rr = httptest.NewRecorder()
		h.ServeHTTP(rr, scopedReq(t, tc.m, tc.p, tc.body))
		if rr.Code != tc.want {
			t.Fatalf("%s %s expected %d, got %d (%s)", tc.m, tc.p, tc.want, rr.Code, rr.Body.String())
		}
	}
}
