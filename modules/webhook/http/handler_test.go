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

	"github.com/pangolin-framework/pangolin/modules/webhook"
	whdb "github.com/pangolin-framework/pangolin/modules/webhook/database"
	whhttp "github.com/pangolin-framework/pangolin/modules/webhook/http"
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

func (scopeStub) Kinds() []string { return []string{"tenant", "org.organization"} }
func (scopeStub) Resolve(_ context.Context, p scope.PrincipalRef, ref scope.ScopeRef) (scope.ScopeBinding, error) {
	return scope.ScopeBinding{Ref: ref, Principal: p, AuthorityRevision: "1"}, nil
}
func (scopeStub) Authorize(context.Context, scope.ScopeBinding, string) error { return nil }

func TestWebhookHTTPHandlerCoverage(t *testing.T) {
	if _, err := whhttp.NewHandler(nil, authStub{}); !errors.Is(err, webhook.ErrInvalid) {
		t.Fatal(err)
	}
	res, _ := sqlite.Open(sqlite.Config{Path: filepath.Join(t.TempDir(), "whh.db"), MaxOpen: 2})
	defer res.Pool().Close()
	d := res.Dialect()
	r, _ := migration.New(res.Pool(), d, migration.JoinFS(map[string]fs.FS{"wh": whdb.MigrationsFor(d.Engine)}), 4700006, 5000000)
	_ = r.Apply(context.Background(), []migration.ModuleMigrations{{Module: "wh", Directory: "wh"}})
	st, _ := whdb.NewStore(res.Pool(), d)
	reg, _ := webhook.NewEventRegistry(webhook.EventDefinition{Name: "ev.1", Version: "v1"})
	svc, _ := webhook.NewService(reg, st, webhook.DefaultDeliveryPolicy())
	h, _ := whhttp.NewHandler(svc, authStub{})
	deniedH, _ := whhttp.NewHandler(svc, authStub{deny: true})

	sr, _ := scope.NewRegistry(func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{Kind: "user", ID: "u1"}, "t1", true
	}, scopeStub{})
	ctx, _ := sr.Bind(context.Background(), scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"})

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/webhooks/subscriptions", bytes.NewBufferString(`{"target_url":"https://hooks.example.com/a","events":["ev.1"]}`)).WithContext(ctx))
	if rec.Code != http.StatusCreated {
		t.Fatalf("create: %d", rec.Code)
	}
	var created struct {
		Subscription webhook.Subscription `json:"subscription"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &created)

	for _, tc := range []struct {
		handler http.Handler
		method  string
		path    string
		body    string
		want    int
	}{
		{h, http.MethodGet, "/webhooks/events", "", http.StatusOK},
		{h, http.MethodGet, "/webhooks/subscriptions", "", http.StatusOK},
		{h, http.MethodPost, "/webhooks/subscriptions/" + created.Subscription.ID + "/rotate", `{"grace_seconds":60}`, http.StatusOK},
		{h, http.MethodPost, "/webhooks/subscriptions/missing/rotate", `{}`, http.StatusNotFound},
		{h, http.MethodGet, "/webhooks/subscriptions/" + created.Subscription.ID + "/deliveries", "", http.StatusOK},
		{h, http.MethodDelete, "/webhooks/subscriptions/" + created.Subscription.ID, "", http.StatusNoContent},
		{h, http.MethodPost, "/webhooks/subscriptions", `{bad`, http.StatusBadRequest},
		{h, http.MethodPost, "/webhooks/subscriptions", `{"target_url":"https://hooks.example.com/a","events":["ev.1"]}{"extra":1}`, http.StatusBadRequest},
		{h, http.MethodPost, "/webhooks/subscriptions", `{"target_url":"http://127.0.0.1/x","events":["ev.1"]}`, http.StatusBadRequest},
		{h, http.MethodPost, "/webhooks/subscriptions", `{"target_url":"https://hooks.example.com/a","events":[]}`, http.StatusBadRequest},
		{h, http.MethodPost, "/webhooks/subscriptions/x/rotate", `{"grace_seconds":9223372036854775807}`, http.StatusBadRequest},
		{h, http.MethodPost, "/webhooks/subscriptions/x/rotate", `{"grace_seconds":-1}`, http.StatusBadRequest},
		{h, http.MethodPost, "/webhooks/subscriptions/missing/rotate", ``, http.StatusNotFound},
		{h, http.MethodPost, "/webhooks/subscriptions", `{"target_url":"https://hooks.example.com/` + strings.Repeat("a", 70*1024) + `","events":["ev.1"]}`, http.StatusRequestEntityTooLarge},
		{deniedH, http.MethodGet, "/webhooks/events", "", http.StatusForbidden},
		{deniedH, http.MethodPost, "/webhooks/subscriptions", `{}`, http.StatusForbidden},
		{deniedH, http.MethodGet, "/webhooks/subscriptions", "", http.StatusForbidden},
		{deniedH, http.MethodPost, "/webhooks/subscriptions/x/rotate", `{}`, http.StatusForbidden},
		{deniedH, http.MethodDelete, "/webhooks/subscriptions/x", "", http.StatusForbidden},
		{deniedH, http.MethodGet, "/webhooks/subscriptions/x/deliveries", "", http.StatusForbidden},
	} {
		rec := httptest.NewRecorder()
		tc.handler.ServeHTTP(rec, httptest.NewRequest(tc.method, tc.path, bytes.NewBufferString(tc.body)).WithContext(ctx))
		if rec.Code != tc.want {
			t.Fatalf("%s %s: got %d want %d body=%s", tc.method, tc.path, rec.Code, tc.want, rec.Body.String())
		}
		if got := rec.Header().Get("Cache-Control"); !strings.Contains(got, "no-store") {
			t.Fatalf("missing admin security header Cache-Control no-store, got %q", got)
		}
	}
	// Cross-scope isolation in HTTP handler (org-a vs org-b inside same tenant t1).
	orgACtx, _ := sr.Bind(context.Background(), scope.ScopeRef{TenantID: "t1", Kind: "org.organization", ID: "org-a"})
	orgBCtx, _ := sr.Bind(context.Background(), scope.ScopeRef{TenantID: "t1", Kind: "org.organization", ID: "org-b"})
	recA := httptest.NewRecorder()
	h.ServeHTTP(recA, httptest.NewRequest(http.MethodPost, "/webhooks/subscriptions", bytes.NewBufferString(`{"target_url":"https://hooks.example.com/orga","events":["ev.1"]}`)).WithContext(orgACtx))
	if recA.Code != http.StatusCreated {
		t.Fatalf("create org-a: %d", recA.Code)
	}
	var createdA struct {
		Subscription webhook.Subscription `json:"subscription"`
	}
	_ = json.Unmarshal(recA.Body.Bytes(), &createdA)
	recBList := httptest.NewRecorder()
	h.ServeHTTP(recBList, httptest.NewRequest(http.MethodGet, "/webhooks/subscriptions", nil).WithContext(orgBCtx))
	if recBList.Code != http.StatusOK || strings.Contains(recBList.Body.String(), createdA.Subscription.ID) {
		t.Fatalf("cross-scope list leaked org-a subscription to org-b: %s", recBList.Body.String())
	}
	recBRot := httptest.NewRecorder()
	h.ServeHTTP(recBRot, httptest.NewRequest(http.MethodPost, "/webhooks/subscriptions/"+createdA.Subscription.ID+"/rotate", bytes.NewBufferString(`{}`)).WithContext(orgBCtx))
	if recBRot.Code != http.StatusNotFound {
		t.Fatalf("cross-scope rotate expected 404, got %d", recBRot.Code)
	}

	// Closed DB triggers sanitized 500 error branches (never leaking sql: database is closed!).
	_ = res.Pool().Close()
	for _, tc := range []struct{ method, path, body string }{
		{http.MethodGet, "/webhooks/subscriptions", ""},
		{http.MethodPost, "/webhooks/subscriptions", `{"target_url":"https://hooks.example.com/x","events":["ev.1"]}`},
		{http.MethodPost, "/webhooks/subscriptions/x/rotate", `{}`},
		{http.MethodDelete, "/webhooks/subscriptions/x", ""},
		{http.MethodGet, "/webhooks/subscriptions/x/deliveries", ""},
	} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(tc.method, tc.path, bytes.NewBufferString(tc.body)).WithContext(ctx))
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("%s %s on closed DB: got %d want 500 body=%s", tc.method, tc.path, rec.Code, rec.Body.String())
		}
		if strings.Contains(rec.Body.String(), "database is closed") {
			t.Fatalf("%s %s leaked raw DB error: %s", tc.method, tc.path, rec.Body.String())
		}
	}
}
