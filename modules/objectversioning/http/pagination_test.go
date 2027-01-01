package http_test

import (
	"encoding/json"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/pangolin-framework/pangolin/modules/objectversioning"
	ovdb "github.com/pangolin-framework/pangolin/modules/objectversioning/database"
	ovhttp "github.com/pangolin-framework/pangolin/modules/objectversioning/http"
	"github.com/pangolin-framework/pangolin/persistence/migration"
	"github.com/pangolin-framework/pangolin/persistence/sqlite"
)

func TestObjectVersioningHTTPListCursorAndConflicts(t *testing.T) {
	res, err := sqlite.Open(sqlite.Config{Path: filepath.Join(t.TempDir(), "ovhpg.db"), MaxOpen: 2})
	if err != nil {
		t.Fatal(err)
	}
	defer res.Pool().Close()
	d := res.Dialect()
	mig, _ := migration.New(res.Pool(), d, migration.JoinFS(map[string]fs.FS{"ov": ovdb.MigrationsFor(d.Engine)}), 4800010, 5000000)
	if err := mig.Apply(scopedReq(t, "GET", "/", nil).Context(), []migration.ModuleMigrations{{Module: "ov", Directory: "ov"}}); err != nil {
		t.Fatal(err)
	}
	st, _ := ovdb.NewStore(res.Pool(), d)
	svc, _ := objectversioning.NewService(st)
	h, err := ovhttp.NewHandler(svc, fakeAuth{allow: map[string]bool{
		objectversioning.PermissionRead: true, objectversioning.PermissionManage: true,
	}})
	if err != nil {
		t.Fatal(err)
	}
	for _, body := range []string{`{"state":{"v":1}}`, `{"state":{"v":2}}`, `{"state":{"v":3}}`} {
		rr := httptest.NewRecorder()
		h.ServeHTTP(rr, scopedReq(t, http.MethodPost, "/object-versions/doc/d1/commit", []byte(body)))
		if rr.Code != http.StatusCreated {
			t.Fatalf("commit %s: %d %s", body, rr.Code, rr.Body.String())
		}
	}

	rr1 := httptest.NewRecorder()
	h.ServeHTTP(rr1, scopedReq(t, http.MethodGet, "/object-versions/doc/d1?limit=2", nil))
	if rr1.Code != http.StatusOK {
		t.Fatalf("page1: %d %s", rr1.Code, rr1.Body.String())
	}
	var p1 struct {
		Versions   []objectversioning.Version `json:"versions"`
		Total      int64                      `json:"total"`
		HasMore    bool                       `json:"has_more"`
		NextCursor string                     `json:"next_cursor"`
	}
	_ = json.Unmarshal(rr1.Body.Bytes(), &p1)
	if p1.Total != 3 || !p1.HasMore || p1.NextCursor == "" || len(p1.Versions) != 2 {
		t.Fatalf("unexpected page1: %+v", p1)
	}
	rr2 := httptest.NewRecorder()
	h.ServeHTTP(rr2, scopedReq(t, http.MethodGet, "/object-versions/doc/d1?limit=2&cursor="+p1.NextCursor, nil))
	if rr2.Code != http.StatusOK {
		t.Fatalf("page2: %d %s", rr2.Code, rr2.Body.String())
	}
	var p2 struct {
		Versions []objectversioning.Version `json:"versions"`
		HasMore  bool                       `json:"has_more"`
	}
	_ = json.Unmarshal(rr2.Body.Bytes(), &p2)
	if p2.HasMore || len(p2.Versions) != 1 || p2.Versions[0].Number != 1 {
		t.Fatalf("unexpected page2: %+v", p2)
	}

	// Cursor + offset together returns 400.
	rrBad := httptest.NewRecorder()
	h.ServeHTTP(rrBad, scopedReq(t, http.MethodGet, "/object-versions/doc/d1?offset=1&cursor="+p1.NextCursor, nil))
	if rrBad.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for cursor+offset, got %d", rrBad.Code)
	}
}
