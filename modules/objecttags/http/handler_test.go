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

	"github.com/pangolin-framework/pangolin/modules/objecttags"
	otdb "github.com/pangolin-framework/pangolin/modules/objecttags/database"
	othttp "github.com/pangolin-framework/pangolin/modules/objecttags/http"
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

func TestObjectTagsHTTPHandler(t *testing.T) {
	if _, err := othttp.NewHandler(nil, nil); err == nil {
		t.Fatal("expected error on nil deps")
	}
	res, err := sqlite.Open(sqlite.Config{Path: filepath.Join(t.TempDir(), "othttp.db"), MaxOpen: 2})
	if err != nil {
		t.Fatal(err)
	}
	defer res.Pool().Close()
	d := res.Dialect()
	mig, _ := migration.New(res.Pool(), d, migration.JoinFS(map[string]fs.FS{"ot": otdb.MigrationsFor(d.Engine)}), 4800003, 5000000)
	if err := mig.Apply(context.Background(), []migration.ModuleMigrations{{Module: "ot", Directory: "ot"}}); err != nil {
		t.Fatal(err)
	}
	st, _ := otdb.NewStore(res.Pool(), d)
	svc, _ := objecttags.NewService(st)
	_ = svc.RegisterTaggable(objecttags.TaggableSpec{
		Type: "doc",
		VisibleFilter: func(_ context.Context, req objecttags.VisibilityRequest) ([]string, error) {
			var out []string
			for _, id := range req.CandidateIDs {
				if id != "hidden" {
					out = append(out, id)
				}
			}
			return out, nil
		},
	})
	auth := fakeAuth{allow: map[string]bool{
		objecttags.PermissionView:   true,
		objecttags.PermissionManage: true,
	}}
	h, err := othttp.NewHandler(svc, auth)
	if err != nil {
		t.Fatal(err)
	}
	hDenied, _ := othttp.NewHandler(svc, fakeAuth{})

	// Forbidden checks on all routes.
	for _, tc := range []struct{ m, p string }{
		{"GET", "/object-tags"},
		{"POST", "/object-tags"},
		{"PUT", "/object-tags/x"},
		{"DELETE", "/object-tags/x"},
		{"GET", "/object-tags/x/impact"},
		{"GET", "/object-tags/objects/doc/d1"},
		{"PUT", "/object-tags/objects/doc/d1"},
		{"POST", "/object-tags/search"},
	} {
		rr := httptest.NewRecorder()
		hDenied.ServeHTTP(rr, scopedReq(t, tc.m, tc.p, nil))
		if rr.Code != http.StatusForbidden {
			t.Fatalf("%s %s expected 403, got %d", tc.m, tc.p, rr.Code)
		}
	}

	// Create tag + conflict + bad JSON.
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, scopedReq(t, "POST", "/object-tags", []byte(`{"name":"Alpha"}`)))
	if rr.Code != http.StatusCreated {
		t.Fatalf("create: %d %s", rr.Code, rr.Body.String())
	}
	var created objecttags.Tag
	_ = json.Unmarshal(rr.Body.Bytes(), &created)

	rr = httptest.NewRecorder()
	h.ServeHTTP(rr, scopedReq(t, "POST", "/object-tags", []byte(`{"name":"alpha"}`)))
	if rr.Code != http.StatusConflict {
		t.Fatalf("dup create expected 409, got %d", rr.Code)
	}
	rr = httptest.NewRecorder()
	h.ServeHTTP(rr, scopedReq(t, "POST", "/object-tags", []byte(`{bad`)))
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("bad json expected 400, got %d", rr.Code)
	}

	// List, Update, Replace object tags, Get object tags, Impact, Search, Delete.
	rr = httptest.NewRecorder()
	h.ServeHTTP(rr, scopedReq(t, "GET", "/object-tags?q=alp", nil))
	if rr.Code != http.StatusOK {
		t.Fatalf("list: %d", rr.Code)
	}
	rr = httptest.NewRecorder()
	h.ServeHTTP(rr, scopedReq(t, "PUT", "/object-tags/"+created.ID, []byte(`{"name":"Alpha Updated"}`)))
	if rr.Code != http.StatusOK {
		t.Fatalf("update: %d", rr.Code)
	}
	rr = httptest.NewRecorder()
	h.ServeHTTP(rr, scopedReq(t, "PUT", "/object-tags/missing", []byte(`{"name":"X"}`)))
	if rr.Code != http.StatusNotFound {
		t.Fatalf("update missing expected 404, got %d", rr.Code)
	}
	rr = httptest.NewRecorder()
	h.ServeHTTP(rr, scopedReq(t, "PUT", "/object-tags/objects/doc/d1", []byte(`{"tag_ids":["`+created.ID+`"]}`)))
	if rr.Code != http.StatusNoContent {
		t.Fatalf("replace: %d %s", rr.Code, rr.Body.String())
	}
	rr = httptest.NewRecorder()
	h.ServeHTTP(rr, scopedReq(t, "GET", "/object-tags/objects/doc/d1", nil))
	if rr.Code != http.StatusOK {
		t.Fatalf("get obj tags: %d", rr.Code)
	}
	rr = httptest.NewRecorder()
	h.ServeHTTP(rr, scopedReq(t, "GET", "/object-tags/objects/unreg/d1", nil))
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("unreg type expected 400, got %d", rr.Code)
	}
	rr = httptest.NewRecorder()
	h.ServeHTTP(rr, scopedReq(t, "GET", "/object-tags/"+created.ID+"/impact", nil))
	if rr.Code != http.StatusOK {
		t.Fatalf("impact: %d", rr.Code)
	}
	rr = httptest.NewRecorder()
	h.ServeHTTP(rr, scopedReq(t, "POST", "/object-tags/search", []byte(`{"tag_ids":["`+created.ID+`"]}`)))
	if rr.Code != http.StatusOK {
		t.Fatalf("search: %d", rr.Code)
	}
	rr = httptest.NewRecorder()
	h.ServeHTTP(rr, scopedReq(t, "POST", "/object-tags/search", []byte(`{bad`)))
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("search bad json: %d", rr.Code)
	}
	rr = httptest.NewRecorder()
	h.ServeHTTP(rr, scopedReq(t, "DELETE", "/object-tags/"+created.ID, nil))
	if rr.Code != http.StatusNoContent {
		t.Fatalf("delete: %d", rr.Code)
	}
	rr = httptest.NewRecorder()
	h.ServeHTTP(rr, scopedReq(t, "DELETE", "/object-tags/missing", nil))
	if rr.Code != http.StatusNotFound {
		t.Fatalf("delete missing: %d", rr.Code)
	}
	// Remaining bad JSON / error paths.
	rr = httptest.NewRecorder()
	h.ServeHTTP(rr, scopedReq(t, "PUT", "/object-tags/x", []byte(`{bad`)))
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("update bad json: %d", rr.Code)
	}
	rr = httptest.NewRecorder()
	h.ServeHTTP(rr, scopedReq(t, "PUT", "/object-tags/objects/doc/d1", []byte(`{bad`)))
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("replace bad json: %d", rr.Code)
	}
	rr = httptest.NewRecorder()
	h.ServeHTTP(rr, scopedReq(t, "PUT", "/object-tags/objects/unreg/d1", []byte(`{"tag_ids":[]}`)))
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("replace unreg: %d", rr.Code)
	}
	rr = httptest.NewRecorder()
	h.ServeHTTP(rr, scopedReq(t, "GET", "/object-tags/missing/impact", nil))
	if rr.Code != http.StatusNotFound {
		t.Fatalf("impact missing: %d", rr.Code)
	}
	rr = httptest.NewRecorder()
	h.ServeHTTP(rr, scopedReq(t, "POST", "/object-tags/search", []byte(`{"tag_ids":[]}`)))
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("search empty tags: %d", rr.Code)
	}

	// OT-1: VisibleFilter enforced on GET and PUT /object-tags/objects/{type}/{id} -> 404 for hidden object!
	rr = httptest.NewRecorder()
	h.ServeHTTP(rr, scopedReq(t, "GET", "/object-tags/objects/doc/hidden", nil))
	if rr.Code != http.StatusNotFound {
		t.Fatalf("hidden object GET expected 404, got %d (%s)", rr.Code, rr.Body.String())
	}
	rr = httptest.NewRecorder()
	h.ServeHTTP(rr, scopedReq(t, "PUT", "/object-tags/objects/doc/hidden", []byte(`{"tag_ids":[]}`)))
	if rr.Code != http.StatusNotFound {
		t.Fatalf("hidden object PUT expected 404, got %d (%s)", rr.Code, rr.Body.String())
	}

	// Trimmed path ID indexes byObj[id] properly (not null).
	rr = httptest.NewRecorder()
	h.ServeHTTP(rr, scopedReq(t, "GET", "/object-tags/objects/doc/%20d1%20", nil))
	if rr.Code != http.StatusOK || bytes.Contains(rr.Body.Bytes(), []byte(`"tags":null`)) {
		t.Fatalf("trimmed id GET failed: %d %s", rr.Code, rr.Body.String())
	}

	// Oversized request body (> 1 MiB) returns 413.
	huge := bytes.Repeat([]byte("a"), (1<<20)+64)
	rr = httptest.NewRecorder()
	h.ServeHTTP(rr, scopedReq(t, "POST", "/object-tags", append([]byte(`{"name":"`), append(huge, []byte(`"}`)...)...)))
	if rr.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversized body expected 413, got %d", rr.Code)
	}

	// Closed DB maps to 500 with sanitized message (never leaks raw DB error!).
	_ = res.Pool().Close()
	rr = httptest.NewRecorder()
	h.ServeHTTP(rr, scopedReq(t, "GET", "/object-tags", nil))
	if rr.Code != http.StatusInternalServerError {
		t.Fatalf("closed db expected 500, got %d", rr.Code)
	}
	if !bytes.Contains(rr.Body.Bytes(), []byte("Internal server error.")) || bytes.Contains(rr.Body.Bytes(), []byte("closed")) {
		t.Fatalf("500 response leaked raw error: %s", rr.Body.String())
	}
}
