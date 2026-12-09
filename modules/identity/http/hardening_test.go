package http_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/clock"
	modid "github.com/pangolin-framework/pangolin/modules/identity"
	idhttp "github.com/pangolin-framework/pangolin/modules/identity/http"
	secid "github.com/pangolin-framework/pangolin/security/identity"
	"github.com/pangolin-framework/pangolin/security/keyring"
	"github.com/pangolin-framework/pangolin/security/scope"
)

func TestHTTPImpersonationBlockedAndErrorCodeSanitization(t *testing.T) {
	store := modid.NewMemoryStore()
	svc, now := newTestServiceAndClock(t, store, false)
	h, err := idhttp.NewHandler(idhttp.Options{Service: svc, Authorizer: allowAll{}, TOTPIssuer: "TestApp"})
	if err != nil {
		t.Fatal(err)
	}

	ctx := context.Background()
	adminAcc, err := svc.Register(ctx, modid.RegisterRequest{
		TenantID: "t1", Email: "admin@example.com", Username: "admin", Password: "Password#1234",
	})
	if err != nil {
		t.Fatal(err)
	}
	alice, err := svc.Register(ctx, modid.RegisterRequest{
		TenantID: "t1", Email: "alice@example.com", Username: "alice", Password: "Password#1234",
	})
	if err != nil {
		t.Fatal(err)
	}
	toks, err := svc.Login(ctx, modid.LoginRequest{TenantID: "t1", Identifier: "alice", Password: "Password#1234"})
	if err != nil {
		t.Fatal(err)
	}

	// Mint real impersonation JWT and bind scope on impersonated context.
	adminCtx := bindUserScope(t, "t1", adminAcc.ID)
	impJWT, err := svc.Impersonate(adminCtx, allowAll{}, alice.ID, "support ticket #77")
	if err != nil {
		t.Fatal(err)
	}
	pipe, err := secid.NewPipeline(svc.AccessTokenVerifier())
	if err != nil {
		t.Fatal(err)
	}
	impAuthCtx, err := pipe.Authenticate(ctx, impJWT)
	if err != nil {
		t.Fatal(err)
	}
	reg, err := scope.NewRegistry(func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{Kind: "user", ID: alice.ID}, "t1", true
	}, staticTenant{})
	if err != nil {
		t.Fatal(err)
	}
	impScopeCtx, err := reg.Bind(impAuthCtx, scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"})
	if err != nil {
		t.Fatal(err)
	}

	// High #4: Impersonated context is allowed on GET /me, but BLOCKED (403 IMPERSONATION_DENIED) on sensitive endpoints!
	if rec := doJSON(h, impScopeCtx, http.MethodGet, "/me", ""); rec.Code != http.StatusOK {
		t.Fatalf("GET /me while impersonating = %d, want 200", rec.Code)
	}
	blocked := []struct {
		method, path, body string
	}{
		{http.MethodPost, "/auth/logout", `{"session_id":"` + toks.SessionID + `"}`},
		{http.MethodPost, "/me/password", `{"current_password":"Password#1234","new_password":"NewPassword#5678"}`},
		{http.MethodDelete, "/me/sessions/" + toks.SessionID, ""},
		{http.MethodPost, "/me/totp/enroll", ""},
		{http.MethodPost, "/me/totp/confirm", `{"code":"123456"}`},
		{http.MethodDelete, "/me/totp", `{"password":"Password#1234"}`},
	}
	for _, tc := range blocked {
		rec := doJSON(h, impScopeCtx, tc.method, tc.path, tc.body)
		if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), `"code":"IMPERSONATION_DENIED"`) {
			t.Fatalf("%s %s while impersonating: status=%d body=%s", tc.method, tc.path, rec.Code, rec.Body.String())
		}
	}

	// Medium #18: /reject and /suspend MUST NOT ignore decode errors (bad JSON -> 400 IDENTITY_INVALID).
	if rec := doJSON(h, adminCtx, http.MethodPost, "/admin/accounts/"+alice.ID+"/reject", `{bad`); rec.Code != http.StatusBadRequest {
		t.Fatalf("reject bad JSON = %d, want 400", rec.Code)
	}
	if rec := doJSON(h, adminCtx, http.MethodPost, "/admin/accounts/"+alice.ID+"/suspend", `{bad`); rec.Code != http.StatusBadRequest {
		t.Fatalf("suspend bad JSON = %d, want 400", rec.Code)
	}
	if rec := doJSON(h, adminCtx, http.MethodPost, "/admin/accounts/"+alice.ID+"/suspend", `{"unknown":1}`); rec.Code != http.StatusBadRequest {
		t.Fatalf("suspend unknown field = %d, want 400", rec.Code)
	}

	// Medium #18: writeError returns static sentinel code even when error wraps internal details.
	krStore, _ := keyring.NewMemoryStore()
	krMgr, _ := keyring.NewManager(krStore, keyring.WithAutoInit(map[string]keyring.Algorithm{
		keyring.PurposeJWTSigning: keyring.AlgHS256,
	}))
	auditFailSvc, _ := modid.NewService(modid.Config{
		Store:          store,
		KeyRing:        krMgr,
		Issuer:         "https://id.test",
		Audience:       "api",
		PasswordParams: modid.PasswordParams{MemoryKiB: 8 * 1024, Iterations: 1, Parallelism: 1, MinLength: 8},
		Clock:          clock.Func(func() time.Time { return *now }),
		ImpersonationAudit: func(context.Context, scope.PrincipalRef, scope.PrincipalRef, string, string) error {
			return errors.New("secret-sql-error-details")
		},
	})
	hAuditFail, _ := idhttp.NewHandler(idhttp.Options{Service: auditFailSvc, Authorizer: allowAll{}})
	rec := doJSON(hAuditFail, adminCtx, http.MethodPost, "/admin/accounts/"+alice.ID+"/impersonate", `{"reason":"ticket"}`)
	if rec.Code != http.StatusServiceUnavailable || strings.Contains(rec.Body.String(), "secret-sql-error-details") || !strings.Contains(rec.Body.String(), `"code":"IMPERSONATION_AUDIT_FAILED"`) {
		t.Fatalf("impersonate audit failure leaked details or wrong code: status=%d body=%s", rec.Code, rec.Body.String())
	}

	// Medium #18: Bounded pagination on /admin/accounts, /admin/accounts/pending, and /me/sessions.
	aliceCtx := bindUserScope(t, "t1", alice.ID)
	_, _ = svc.Login(ctx, modid.LoginRequest{TenantID: "t1", Identifier: "alice", Password: "Password#1234"})
	_, _ = svc.Login(ctx, modid.LoginRequest{TenantID: "t1", Identifier: "alice", Password: "Password#1234"})

	// Bad limit / offset -> 400
	for _, q := range []string{"limit=0", "limit=-1", "limit=abc", "offset=-1", "offset=xyz"} {
		for _, ep := range []string{"/admin/accounts", "/admin/accounts/pending", "/me/sessions"} {
			c := adminCtx
			if ep == "/me/sessions" {
				c = aliceCtx
			}
			if rec := doJSON(h, c, http.MethodGet, ep+"?"+q, ""); rec.Code != http.StatusBadRequest {
				t.Fatalf("%s?%s status=%d, want 400", ep, q, rec.Code)
			}
		}
	}

	// Valid bounded pagination + clamp limit > 500 + offset >= total -> empty slice.
	rec = doJSON(h, aliceCtx, http.MethodGet, "/me/sessions?limit=2&offset=1", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("/me/sessions paged status=%d body=%s", rec.Code, rec.Body.String())
	}
	var sessPage struct {
		Sessions []modid.Session `json:"sessions"`
		Total    int             `json:"total"`
		Limit    int             `json:"limit"`
		Offset   int             `json:"offset"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &sessPage); err != nil || len(sessPage.Sessions) != 2 || sessPage.Total != 3 || sessPage.Limit != 2 || sessPage.Offset != 1 {
		t.Fatalf("sessPage = %+v err=%v", sessPage, err)
	}
	rec = doJSON(h, adminCtx, http.MethodGet, "/admin/accounts?limit=9999&offset=999", "")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"accounts":[]`) || !strings.Contains(rec.Body.String(), `"limit":500`) {
		t.Fatalf("/admin/accounts clamped/empty = status=%d body=%s", rec.Code, rec.Body.String())
	}
}
