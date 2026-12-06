package http_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/pangolin-framework/pangolin/modules/sharelink"
	shdb "github.com/pangolin-framework/pangolin/modules/sharelink/database"
	shhttp "github.com/pangolin-framework/pangolin/modules/sharelink/http"
	"github.com/pangolin-framework/pangolin/persistence/migration"
	"github.com/pangolin-framework/pangolin/persistence/sqlite"
	"github.com/pangolin-framework/pangolin/security/scope"
)

type authStub struct{ deny bool }

func (a authStub) Authorize(context.Context, string) error {
	if a.deny {
		return errors.New("denied")
	}
	return nil
}

type scopeStub struct{}

func (scopeStub) Kinds() []string { return []string{"tenant"} }
func (scopeStub) Resolve(_ context.Context, p scope.PrincipalRef, ref scope.ScopeRef) (scope.ScopeBinding, error) {
	return scope.ScopeBinding{Ref: ref, Principal: p, AuthorityRevision: "1"}, nil
}
func (scopeStub) Authorize(context.Context, scope.ScopeBinding, string) error { return nil }

func TestShareLinkHTTPHandlerCoverage(t *testing.T) {
	if _, err := shhttp.NewHandler(nil, authStub{}); !errors.Is(err, sharelink.ErrInvalid) {
		t.Fatal(err)
	}
	res, _ := sqlite.Open(sqlite.Config{Path: filepath.Join(t.TempDir(), "shh.db"), MaxOpen: 2})
	defer res.Pool().Close()
	d := res.Dialect()
	r, _ := migration.New(res.Pool(), d, migration.JoinFS(map[string]fs.FS{"sh": shdb.MigrationsFor(d.Engine)}), 4700007, 5000000)
	_ = r.Apply(context.Background(), []migration.ModuleMigrations{{Module: "sh", Directory: "sh"}})
	st, _ := shdb.NewStore(res.Pool(), d)
	svc, _ := sharelink.NewService(st)
	h, _ := shhttp.NewHandler(svc, authStub{})
	deniedH, _ := shhttp.NewHandler(svc, authStub{deny: true})

	sr, _ := scope.NewRegistry(func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{Kind: "user", ID: "u1"}, "t1", true
	}, scopeStub{})
	ctx, _ := sr.Bind(context.Background(), scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"})

	// Create authenticated-only link.
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/share-links", bytes.NewBufferString(`{"resource_type":"doc","resource_id":"d1","allowed_actions":["read"],"allow_anonymous":false,"max_uses":1,"ttl_seconds":60}`)).WithContext(ctx))
	if rec.Code != http.StatusCreated {
		t.Fatalf("create: %d", rec.Code)
	}
	var created struct {
		Link  sharelink.Link `json:"link"`
		Token string         `json:"token"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &created)

	for _, tc := range []struct {
		handler http.Handler
		method  string
		path    string
		body    string
		withCtx bool
		want    int
	}{
		{h, http.MethodGet, "/share-links?resource_type=doc", "", true, http.StatusOK},
		{h, http.MethodPost, "/share-links/redeem", `{"token":"bad","action":"read"}`, false, http.StatusNotFound},
		{h, http.MethodPost, "/share-links/redeem", `{"token":"` + created.Token + `","action":"read"}`, false, http.StatusUnauthorized},
		{h, http.MethodPost, "/share-links/redeem", `{"token":"` + created.Token + `","action":"write"}`, true, http.StatusForbidden},
		{h, http.MethodPost, "/share-links/redeem", `{"token":"` + created.Token + `","action":"read"}`, true, http.StatusOK},
		{h, http.MethodPost, "/share-links/redeem", `{"token":"` + created.Token + `","action":"read"}`, true, http.StatusForbidden},
		{h, http.MethodDelete, "/share-links/" + created.Link.ID, "", true, http.StatusNoContent},
		{h, http.MethodDelete, "/share-links/missing", "", true, http.StatusNotFound},
		{h, http.MethodPost, "/share-links", `{bad`, true, http.StatusBadRequest},
		{h, http.MethodPost, "/share-links/redeem", `{bad`, false, http.StatusBadRequest},
		{deniedH, http.MethodGet, "/share-links", "", true, http.StatusForbidden},
		{deniedH, http.MethodPost, "/share-links", `{}`, true, http.StatusForbidden},
		{deniedH, http.MethodDelete, "/share-links/x", "", true, http.StatusForbidden},
		{h, http.MethodPost, "/share-links", `{"resource_type":""}`, true, http.StatusBadRequest},
		{h, http.MethodPost, "/share-links", `{"resource_type":"doc","resource_id":"d1","allowed_actions":["read"],"ttl_seconds":9223372036854775807}`, true, http.StatusBadRequest},
		{h, http.MethodPost, "/share-links", `{"resource_type":"doc","resource_id":"d1","allowed_actions":["read"],"ttl_seconds":-5}`, true, http.StatusBadRequest},
		{h, http.MethodPost, "/share-links", `{"resource_type":"doc","resource_id":"d1","allowed_actions":["read"]}{"extra":1}`, true, http.StatusBadRequest},
		{h, http.MethodPost, "/share-links", `{"resource_type":"doc","resource_id":"` + strings.Repeat("a", 70*1024) + `","allowed_actions":["read"]}`, true, http.StatusRequestEntityTooLarge},
		{h, http.MethodPost, "/share-links/redeem", `{"token":"","action":""}`, false, http.StatusBadRequest},
		{h, http.MethodPost, "/share-links/redeem", ``, false, http.StatusBadRequest},
		{h, http.MethodPost, "/share-links/redeem", `{"token":"` + strings.Repeat("x", 70*1024) + `","action":"read"}`, false, http.StatusRequestEntityTooLarge},
	} {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(tc.method, tc.path, bytes.NewBufferString(tc.body))
		if tc.withCtx {
			req = req.WithContext(ctx)
		}
		tc.handler.ServeHTTP(rec, req)
		if rec.Code != tc.want {
			t.Fatalf("%s %s: got %d want %d body=%s", tc.method, tc.path, rec.Code, tc.want, rec.Body.String())
		}
		if got := rec.Header().Get("Cache-Control"); !strings.Contains(got, "no-store") {
			t.Fatalf("missing admin Cache-Control no-store header, got %q", got)
		}
	}
	// Closed DB triggers sanitized 500 across create, list, revoke, and redeem (never leaking raw DB error!).
	_ = res.Pool().Close()
	for _, tc := range []struct {
		method, path, body string
		withCtx            bool
	}{
		{http.MethodPost, "/share-links", `{"resource_type":"doc","resource_id":"d1","allowed_actions":["read"]}`, true},
		{http.MethodGet, "/share-links", "", true},
		{http.MethodDelete, "/share-links/x", "", true},
		{http.MethodPost, "/share-links/redeem", `{"token":"tok","action":"read"}`, false},
	} {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(tc.method, tc.path, bytes.NewBufferString(tc.body))
		if tc.withCtx {
			req = req.WithContext(ctx)
		}
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("%s %s closed DB expected 500, got %d body=%s", tc.method, tc.path, rec.Code, rec.Body.String())
		}
		if strings.Contains(rec.Body.String(), "database is closed") {
			t.Fatalf("%s %s leaked raw DB error: %s", tc.method, tc.path, rec.Body.String())
		}
	}
}
