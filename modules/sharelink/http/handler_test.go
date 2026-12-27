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
	"time"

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
	// Verify SuspendMiddleware strips active share grant.
	var seenActive bool
	susMW := shhttp.SuspendMiddleware()(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		_, seenActive = sharelink.ActiveGrant(r.Context())
	}))
	susReq := httptest.NewRequest(http.MethodPost, "/share-links", nil).WithContext(sharelink.WithGrant(context.Background(), sharelink.Grant{LinkID: "l1", Action: "write"}))
	susMW.ServeHTTP(httptest.NewRecorder(), susReq)
	if seenActive {
		t.Fatal("SuspendMiddleware failed to disable delegated share grant")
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
	// Short-code assign + redeem-short (valid, normalized i/l/o, rate-limited 429, denials, bad JSON).
	limiter := &failLimiterStub{allow: true}
	shH, err := shhttp.NewHandler(svc, authStub{}, shhttp.WithFailureLimiter(limiter))
	if err != nil {
		t.Fatal(err)
	}
	rec = httptest.NewRecorder()
	shH.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/share-links", bytes.NewBufferString(`{"resource_type":"doc","resource_id":"d2","allowed_actions":["read"],"allow_anonymous":true,"max_uses":2,"ttl_seconds":60}`)).WithContext(ctx))
	if rec.Code != http.StatusCreated {
		t.Fatalf("create short link: %d", rec.Code)
	}
	var scCreated struct {
		Link sharelink.Link `json:"link"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &scCreated)
	rec = httptest.NewRecorder()
	shH.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/share-links/"+scCreated.Link.ID+"/short-code", nil).WithContext(ctx))
	if rec.Code != http.StatusOK {
		t.Fatalf("assign short code: %d %s", rec.Code, rec.Body.String())
	}
	var scResp struct {
		ShortCode string `json:"short_code"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &scResp)
	if scResp.ShortCode == "" {
		t.Fatal("empty short_code")
	}
	// Redeem with lowercase code.
	rec = httptest.NewRecorder()
	shH.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/share-links/redeem-short", bytes.NewBufferString(`{"code":"`+strings.ToLower(scResp.ShortCode)+`","action":"read"}`)))
	if rec.Code != http.StatusOK {
		t.Fatalf("redeem-short valid: %d %s", rec.Code, rec.Body.String())
	}
	// Denied short-code assign & missing link & bad action & missing code & rate limited.
	for _, tc := range []struct {
		handler http.Handler
		method  string
		path    string
		body    string
		withCtx bool
		want    int
	}{
		{deniedH, http.MethodPost, "/share-links/" + scCreated.Link.ID + "/short-code", "", true, http.StatusForbidden},
		{shH, http.MethodPost, "/share-links/missing/short-code", "", true, http.StatusNotFound},
		{shH, http.MethodPost, "/share-links/redeem-short", `{bad`, false, http.StatusBadRequest},
		{shH, http.MethodPost, "/share-links/redeem-short", `{"code":"` + scResp.ShortCode + `","action":"write"}`, false, http.StatusForbidden},
		{shH, http.MethodPost, "/share-links/redeem-short", `{"code":"2345-6789","action":"read"}`, false, http.StatusNotFound},
	} {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(tc.method, tc.path, bytes.NewBufferString(tc.body))
		if tc.withCtx {
			req = req.WithContext(ctx)
		}
		tc.handler.ServeHTTP(rec, req)
		if rec.Code != tc.want {
			t.Fatalf("short %s %s = %d, want %d (%s)", tc.method, tc.path, rec.Code, tc.want, rec.Body.String())
		}
	}
	limiter.allow = false
	rec = httptest.NewRecorder()
	shH.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/share-links/redeem-short", bytes.NewBufferString(`{"code":"2345-6789","action":"read"}`)))
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("rate-limited redeem-short = %d, want 429", rec.Code)
	}

	// Additional short-code & redeem-short edge cases (auth required, empty code, revoked, exhausted, closed DB).
	limiter.allow = true
	rec = httptest.NewRecorder()
	shH.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/share-links/redeem-short", bytes.NewBufferString(`{"code":"","action":"read"}`)))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("empty short code = %d, want 400", rec.Code)
	}
	// Auth-only short code.
	rec = httptest.NewRecorder()
	shH.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/share-links", bytes.NewBufferString(`{"resource_type":"doc","resource_id":"d3","allowed_actions":["read"],"allow_anonymous":false,"max_uses":1,"ttl_seconds":60}`)).WithContext(ctx))
	var scAuth struct {
		Link sharelink.Link `json:"link"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &scAuth)
	rec = httptest.NewRecorder()
	shH.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/share-links/"+scAuth.Link.ID+"/short-code", nil).WithContext(ctx))
	var scAuthCode struct {
		ShortCode string `json:"short_code"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &scAuthCode)
	limiter.allow = true
	rec = httptest.NewRecorder()
	shH.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/share-links/redeem-short", bytes.NewBufferString(`{"code":"`+scAuthCode.ShortCode+`","action":"read"}`)))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("auth-only redeem-short = %d, want 401", rec.Code)
	}
	// Valid redeem exhausts max_uses=1; next attempt returns 403.
	rec = httptest.NewRecorder()
	shH.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/share-links/redeem-short", bytes.NewBufferString(`{"code":"`+scAuthCode.ShortCode+`","action":"read"}`)).WithContext(ctx))
	if rec.Code != http.StatusOK {
		t.Fatalf("auth redeem-short = %d, want 200", rec.Code)
	}
	rec = httptest.NewRecorder()
	shH.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/share-links/redeem-short", bytes.NewBufferString(`{"code":"`+scAuthCode.ShortCode+`","action":"read"}`)).WithContext(ctx))
	if rec.Code != http.StatusForbidden {
		t.Fatalf("exhausted redeem-short = %d, want 403", rec.Code)
	}
	// Revoke a fresh short-code link and retry returns 403.
	rec = httptest.NewRecorder()
	shH.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/share-links", bytes.NewBufferString(`{"resource_type":"doc","resource_id":"d4","allowed_actions":["read"],"allow_anonymous":true,"max_uses":2,"ttl_seconds":60}`)).WithContext(ctx))
	var scRev struct {
		Link sharelink.Link `json:"link"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &scRev)
	rec = httptest.NewRecorder()
	shH.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/share-links/"+scRev.Link.ID+"/short-code", nil).WithContext(ctx))
	var scRevCode struct {
		ShortCode string `json:"short_code"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &scRevCode)
	rec = httptest.NewRecorder()
	shH.ServeHTTP(rec, httptest.NewRequest(http.MethodDelete, "/share-links/"+scRev.Link.ID, nil).WithContext(ctx))
	rec = httptest.NewRecorder()
	shH.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/share-links/redeem-short", bytes.NewBufferString(`{"code":"`+scRevCode.ShortCode+`","action":"read"}`)))
	if rec.Code != http.StatusForbidden {
		t.Fatalf("revoked redeem-short = %d, want 403", rec.Code)
	}

	// Closed DB triggers sanitized 500 across create, list, revoke, redeem, assignShortCode, and redeemShort (never leaking raw DB error!).
	_ = res.Pool().Close()
	for _, tc := range []struct {
		method, path, body string
		withCtx            bool
	}{
		{http.MethodPost, "/share-links", `{"resource_type":"doc","resource_id":"d1","allowed_actions":["read"]}`, true},
		{http.MethodGet, "/share-links", "", true},
		{http.MethodDelete, "/share-links/x", "", true},
		{http.MethodPost, "/share-links/redeem", `{"token":"tok","action":"read"}`, false},
		{http.MethodPost, "/share-links/x/short-code", "", true},
		{http.MethodPost, "/share-links/redeem-short", `{"code":"2345-6789","action":"read"}`, false},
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

type failLimiterStub struct{ allow bool }

func (f *failLimiterStub) AllowFailure(context.Context, string, string) (bool, time.Duration, error) {
	return f.allow, time.Minute, nil
}
