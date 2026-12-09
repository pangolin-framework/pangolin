package http_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/clock"
	modid "github.com/pangolin-framework/pangolin/modules/identity"
	idhttp "github.com/pangolin-framework/pangolin/modules/identity/http"
	"github.com/pangolin-framework/pangolin/security/keyring"
	"github.com/pangolin-framework/pangolin/security/scope"
	transport "github.com/pangolin-framework/pangolin/transport/http"
)

type denyAll struct{}

func (denyAll) Authorize(context.Context, string) error { return scope.ErrDenied }

type failingStore struct {
	modid.Store
	listSessionsErr error
	listEventsErr   error
}

func (f *failingStore) ListSessions(ctx context.Context, tenantID, accountID string) ([]modid.Session, error) {
	if f.listSessionsErr != nil {
		return nil, f.listSessionsErr
	}
	return f.Store.ListSessions(ctx, tenantID, accountID)
}

func (f *failingStore) ListSecurityEvents(ctx context.Context, tenantID, accountID string, limit int) ([]modid.SecurityEvent, error) {
	if f.listEventsErr != nil {
		return nil, f.listEventsErr
	}
	return f.Store.ListSecurityEvents(ctx, tenantID, accountID, limit)
}

func newTestServiceAndClock(t *testing.T, store modid.Store, requireApproval bool) (*modid.Service, *time.Time) {
	t.Helper()
	now := time.Date(2026, 12, 4, 10, 0, 0, 0, time.UTC)
	krStore, err := keyring.NewMemoryStore()
	if err != nil {
		t.Fatal(err)
	}
	krMgr, err := keyring.NewManager(krStore, keyring.WithAutoInit(map[string]keyring.Algorithm{
		keyring.PurposeJWTSigning:         keyring.AlgHS256,
		keyring.PurposeSettingsEncryption: keyring.AlgAES256GCM,
	}))
	if err != nil {
		t.Fatal(err)
	}
	enc, err := keyring.NewAESGCMEncryptor(krMgr, true)
	if err != nil {
		t.Fatal(err)
	}
	svc, err := modid.NewService(modid.Config{
		Store:           store,
		KeyRing:         krMgr,
		Encryptor:       enc,
		Issuer:          "https://id.test",
		Audience:        "api",
		RequireApproval: requireApproval,
		PasswordParams:  modid.PasswordParams{MemoryKiB: 8 * 1024, Iterations: 1, Parallelism: 1, MinLength: 8},
		Clock:           clock.Func(func() time.Time { return now }),
		ImpersonationAudit: func(context.Context, scope.PrincipalRef, scope.PrincipalRef, string, string) error {
			return nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	return svc, &now
}

func bindUserScope(t *testing.T, tenantID, userID string) context.Context {
	t.Helper()
	reg, err := scope.NewRegistry(func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{Kind: "user", ID: userID}, tenantID, true
	}, staticTenant{})
	if err != nil {
		t.Fatal(err)
	}
	ctx, err := reg.Bind(context.Background(), scope.ScopeRef{TenantID: tenantID, Kind: "tenant", ID: tenantID})
	if err != nil {
		t.Fatal(err)
	}
	return ctx
}

func doJSON(h http.Handler, ctx context.Context, method, target, body string) *httptest.ResponseRecorder {
	var r *http.Request
	if body != "" {
		r = httptest.NewRequest(method, target, bytes.NewBufferString(body))
	} else {
		r = httptest.NewRequest(method, target, http.NoBody)
	}
	if ctx != nil {
		r = r.WithContext(ctx)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, r)
	return rec
}

func TestNewHandlerValidationAndOptions(t *testing.T) {
	if _, err := idhttp.NewHandler(idhttp.Options{}); !errors.Is(err, modid.ErrInvalid) {
		t.Fatalf("NewHandler(nil service) = %v, want ErrInvalid", err)
	}

	store := modid.NewMemoryStore()
	svc, _ := newTestServiceAndClock(t, store, false)

	// Custom MaxBodyBytes and TOTPIssuer + ResolveContext
	var resolveErr error
	var resolveCtx context.Context
	h, err := idhttp.NewHandler(idhttp.Options{
		Service:      svc,
		Authorizer:   allowAll{},
		TOTPIssuer:   "CustomApp",
		MaxBodyBytes: 64,
		ResolveContext: func(r *http.Request) (context.Context, error) {
			if resolveErr != nil {
				return nil, resolveErr
			}
			return resolveCtx, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	// Decode errors: empty, whitespace, too large, invalid JSON, unknown field, trailing data
	badBodies := []string{
		"",
		"   \t\n ",
		`{"tenant_id":"t1","email":"` + strings.Repeat("a", 80) + `@example.com"}`,
		`{not-json}`,
		`{"tenant_id":"t1","unknown_field":"x"}`,
		`{"tenant_id":"t1"}{"extra":true}`,
	}
	for i, body := range badBodies {
		rec := doJSON(h, nil, http.MethodPost, "/auth/register", body)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("badBodies[%d]: status=%d, want 400, body=%s", i, rec.Code, rec.Body.String())
		}
	}

	// ResolveContext error -> 500 INTERNAL_ERROR
	resolveErr = errors.New("resolver crashed")
	rec := doJSON(h, nil, http.MethodGet, "/me", "")
	if rec.Code != http.StatusInternalServerError || !strings.Contains(rec.Body.String(), "INTERNAL_ERROR") {
		t.Fatalf("ResolveContext error: status=%d body=%s", rec.Code, rec.Body.String())
	}

	// ResolveContext returns ctx without scope -> 403
	resolveErr = nil
	resolveCtx = context.Background()
	rec = doJSON(h, nil, http.MethodGet, "/me", "")
	if rec.Code != http.StatusForbidden {
		t.Fatalf("missing scope: status=%d body=%s", rec.Code, rec.Body.String())
	}

	// ResolveContext returns valid scoped context -> reaches handler (404 because user does not exist)
	resolveCtx = bindUserScope(t, "t1", "nonexistent")
	rec = doJSON(h, nil, http.MethodGet, "/me", "")
	if rec.Code != http.StatusNotFound {
		t.Fatalf("valid ResolveContext nonexistent user: status=%d body=%s", rec.Code, rec.Body.String())
	}

	// ClientMiddleware injects ClientInfo.IP so clientIP(r) takes the ClientFromContext branch
	resolver, err := transport.NewClientResolver([]string{"10.0.0.0/8"})
	if err != nil {
		t.Fatal(err)
	}
	hBig, err := idhttp.NewHandler(idhttp.Options{Service: svc, Authorizer: allowAll{}, TOTPIssuer: "CustomApp"})
	if err != nil {
		t.Fatal(err)
	}
	wrapped := transport.ClientMiddleware(resolver)(hBig)
	req := httptest.NewRequest(http.MethodPost, "/auth/register", bytes.NewBufferString(`{"tenant_id":"t1","username":"ipuser","email":"ipuser@example.com","password":"Password#1234"}`))
	req.RemoteAddr = "10.1.2.3:4567"
	req.Header.Set("X-Forwarded-For", "203.0.113.42")
	rec = httptest.NewRecorder()
	wrapped.ServeHTTP(rec, req)
	if rec.Code != http.StatusCreated {
		t.Fatalf("register behind proxy status=%d body=%s", rec.Code, rec.Body.String())
	}
	events, err := svc.ListSecurityEvents(context.Background(), "t1", "", 10)
	if err != nil || len(events) == 0 || events[0].ClientIP != "203.0.113.42" {
		t.Fatalf("expected ClientIP 203.0.113.42, got events=%+v err=%v", events, err)
	}
}

func TestAllEndpointsAndErrors(t *testing.T) {
	baseStore := modid.NewMemoryStore()
	fStore := &failingStore{Store: baseStore}
	svc, now := newTestServiceAndClock(t, fStore, false)
	h, err := idhttp.NewHandler(idhttp.Options{Service: svc, Authorizer: allowAll{}, TOTPIssuer: "TestIssuer"})
	if err != nil {
		t.Fatal(err)
	}
	hDeny, err := idhttp.NewHandler(idhttp.Options{Service: svc, Authorizer: denyAll{}})
	if err != nil {
		t.Fatal(err)
	}

	adminCtx := bindUserScope(t, "t1", "admin-1")

	// Register: invalid email -> 400
	rec := doJSON(h, nil, http.MethodPost, "/auth/register", `{"tenant_id":"t1","email":"not-an-email","password":"Password#1234"}`)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("invalid email status=%d body=%s", rec.Code, rec.Body.String())
	}

	// Register user1 -> 201
	rec = doJSON(h, nil, http.MethodPost, "/auth/register", `{"tenant_id":"t1","username":"alice","email":"alice@example.com","password":"Password#1234"}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("register alice status=%d body=%s", rec.Code, rec.Body.String())
	}
	var alice modid.Account
	_ = json.Unmarshal(rec.Body.Bytes(), &alice)
	aliceCtx := bindUserScope(t, "t1", alice.ID)

	// Register duplicate -> 409 Conflict
	rec = doJSON(h, nil, http.MethodPost, "/auth/register", `{"tenant_id":"t1","username":"alice","email":"alice@example.com","password":"Password#1234"}`)
	if rec.Code != http.StatusConflict {
		t.Fatalf("duplicate register status=%d body=%s", rec.Code, rec.Body.String())
	}

	// Register user2 -> 201
	rec = doJSON(h, nil, http.MethodPost, "/auth/register", `{"tenant_id":"t1","username":"bob","email":"bob@example.com","password":"Password#1234"}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("register bob status=%d body=%s", rec.Code, rec.Body.String())
	}
	var bob modid.Account
	_ = json.Unmarshal(rec.Body.Bytes(), &bob)
	bobCtx := bindUserScope(t, "t1", bob.ID)

	// GET /me/sessions when empty -> [] (nil slice normalized)
	rec = doJSON(h, aliceCtx, http.MethodGet, "/me/sessions", "")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"sessions":[]`) {
		t.Fatalf("empty sessions status=%d body=%s", rec.Code, rec.Body.String())
	}
	// GET /me/sessions store error -> 500
	fStore.listSessionsErr = errors.New("db down")
	rec = doJSON(h, aliceCtx, http.MethodGet, "/me/sessions", "")
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("sessions store error status=%d body=%s", rec.Code, rec.Body.String())
	}
	fStore.listSessionsErr = nil

	// Login: bad JSON -> 400, bad password -> 401
	if rec := doJSON(h, nil, http.MethodPost, "/auth/login", `{bad}`); rec.Code != http.StatusBadRequest {
		t.Fatalf("login bad json status=%d", rec.Code)
	}
	if rec := doJSON(h, nil, http.MethodPost, "/auth/login", `{"tenant_id":"t1","identifier":"alice","password":"WrongPassword!"}`); rec.Code != http.StatusUnauthorized {
		t.Fatalf("login wrong pass status=%d", rec.Code)
	}

	// Login alice twice (s1 and s2)
	rec = doJSON(h, nil, http.MethodPost, "/auth/login", `{"tenant_id":"t1","identifier":"alice","password":"Password#1234"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("login s1 status=%d body=%s", rec.Code, rec.Body.String())
	}
	var s1 modid.AuthTokens
	_ = json.Unmarshal(rec.Body.Bytes(), &s1)

	rec = doJSON(h, nil, http.MethodPost, "/auth/login", `{"tenant_id":"t1","identifier":"alice","password":"Password#1234"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("login s2 status=%d body=%s", rec.Code, rec.Body.String())
	}
	var s2 modid.AuthTokens
	_ = json.Unmarshal(rec.Body.Bytes(), &s2)

	// GET /me/sessions non-empty -> 200
	rec = doJSON(h, aliceCtx, http.MethodGet, "/me/sessions", "")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), s1.SessionID) {
		t.Fatalf("GET /me/sessions status=%d body=%s", rec.Code, rec.Body.String())
	}

	// POST /auth/refresh: bad JSON -> 400, unknown token -> 401, valid -> 200, replay -> 401
	if rec := doJSON(h, nil, http.MethodPost, "/auth/refresh", ``); rec.Code != http.StatusBadRequest {
		t.Fatalf("refresh empty status=%d", rec.Code)
	}
	if rec := doJSON(h, nil, http.MethodPost, "/auth/refresh", `{"refresh_token":"unknown"}`); rec.Code != http.StatusUnauthorized {
		t.Fatalf("refresh unknown status=%d", rec.Code)
	}
	if rec := doJSON(h, nil, http.MethodPost, "/auth/refresh", `{"refresh_token":"`+s1.RefreshToken+`"}`); rec.Code != http.StatusOK {
		t.Fatalf("refresh valid status=%d body=%s", rec.Code, rec.Body.String())
	}
	if rec := doJSON(h, nil, http.MethodPost, "/auth/refresh", `{"refresh_token":"`+s1.RefreshToken+`"}`); rec.Code != http.StatusUnauthorized {
		t.Fatalf("refresh replay status=%d body=%s", rec.Code, rec.Body.String())
	}

	// POST /auth/logout: bad JSON -> 400, not found -> 404, wrong owner -> 403, valid -> 200
	if rec := doJSON(h, aliceCtx, http.MethodPost, "/auth/logout", ``); rec.Code != http.StatusBadRequest {
		t.Fatalf("logout empty status=%d", rec.Code)
	}
	if rec := doJSON(h, aliceCtx, http.MethodPost, "/auth/logout", `{"session_id":"missing"}`); rec.Code != http.StatusNotFound {
		t.Fatalf("logout missing status=%d", rec.Code)
	}
	if rec := doJSON(h, bobCtx, http.MethodPost, "/auth/logout", `{"session_id":"`+s2.SessionID+`"}`); rec.Code != http.StatusForbidden {
		t.Fatalf("logout wrong owner status=%d", rec.Code)
	}
	if rec := doJSON(h, aliceCtx, http.MethodPost, "/auth/logout", `{"session_id":"`+s2.SessionID+`"}`); rec.Code != http.StatusOK {
		t.Fatalf("logout valid status=%d body=%s", rec.Code, rec.Body.String())
	}

	// Login s3 for DELETE /me/sessions/{id}
	rec = doJSON(h, nil, http.MethodPost, "/auth/login", `{"tenant_id":"t1","identifier":"alice","password":"Password#1234"}`)
	var s3 modid.AuthTokens
	_ = json.Unmarshal(rec.Body.Bytes(), &s3)

	if rec := doJSON(h, aliceCtx, http.MethodDelete, "/me/sessions/missing", ""); rec.Code != http.StatusNotFound {
		t.Fatalf("delete session missing status=%d", rec.Code)
	}
	if rec := doJSON(h, bobCtx, http.MethodDelete, "/me/sessions/"+s3.SessionID, ""); rec.Code != http.StatusForbidden {
		t.Fatalf("delete session wrong owner status=%d", rec.Code)
	}
	if rec := doJSON(h, aliceCtx, http.MethodDelete, "/me/sessions/"+s3.SessionID, ""); rec.Code != http.StatusOK {
		t.Fatalf("delete session valid status=%d body=%s", rec.Code, rec.Body.String())
	}

	// POST /me/password: bad JSON -> 400, wrong current -> 401, valid -> 200
	if rec := doJSON(h, aliceCtx, http.MethodPost, "/me/password", `{bad`); rec.Code != http.StatusBadRequest {
		t.Fatalf("password bad json status=%d", rec.Code)
	}
	if rec := doJSON(h, aliceCtx, http.MethodPost, "/me/password", `{"current_password":"wrong","new_password":"NewPassword#5678"}`); rec.Code != http.StatusUnauthorized {
		t.Fatalf("password wrong current status=%d", rec.Code)
	}
	if rec := doJSON(h, aliceCtx, http.MethodPost, "/me/password", `{"current_password":"Password#1234","new_password":"NewPassword#5678"}`); rec.Code != http.StatusOK {
		t.Fatalf("password change valid status=%d body=%s", rec.Code, rec.Body.String())
	}

	// TOTP: enroll (not found -> 404, valid -> 200), confirm (bad JSON -> 400, bad code -> 401, valid -> 200),
	// login without TOTP -> 428, login with bad TOTP -> 401, disable (bad JSON -> 400, bad pass -> 401, valid -> 200)
	missingCtx := bindUserScope(t, "t1", "no-such-user")
	if rec := doJSON(h, missingCtx, http.MethodPost, "/me/totp/enroll", ""); rec.Code != http.StatusNotFound {
		t.Fatalf("totp enroll missing status=%d", rec.Code)
	}
	rec = doJSON(h, aliceCtx, http.MethodPost, "/me/totp/enroll", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("totp enroll status=%d body=%s", rec.Code, rec.Body.String())
	}
	var enr modid.TOTPEnrollment
	_ = json.Unmarshal(rec.Body.Bytes(), &enr)
	if !strings.Contains(enr.URI, "TestIssuer") {
		t.Fatalf("expected custom TOTP issuer in URI, got %q", enr.URI)
	}

	if rec := doJSON(h, aliceCtx, http.MethodPost, "/me/totp/confirm", ``); rec.Code != http.StatusBadRequest {
		t.Fatalf("totp confirm empty status=%d", rec.Code)
	}
	if rec := doJSON(h, aliceCtx, http.MethodPost, "/me/totp/confirm", `{"code":"000000"}`); rec.Code != http.StatusUnauthorized {
		t.Fatalf("totp confirm invalid code status=%d", rec.Code)
	}
	code, _, err := modid.GenerateTOTPCode(enr.Secret, *now)
	if err != nil {
		t.Fatal(err)
	}
	if rec := doJSON(h, aliceCtx, http.MethodPost, "/me/totp/confirm", `{"code":"`+code+`"}`); rec.Code != http.StatusOK {
		t.Fatalf("totp confirm valid status=%d body=%s", rec.Code, rec.Body.String())
	}

	// Login without TOTP -> 428 StatusPreconditionRequired
	if rec := doJSON(h, nil, http.MethodPost, "/auth/login", `{"tenant_id":"t1","identifier":"alice","password":"NewPassword#5678"}`); rec.Code != http.StatusPreconditionRequired {
		t.Fatalf("login totp required status=%d body=%s", rec.Code, rec.Body.String())
	}

	// DELETE /me/totp
	if rec := doJSON(h, aliceCtx, http.MethodDelete, "/me/totp", ``); rec.Code != http.StatusBadRequest {
		t.Fatalf("disable totp empty status=%d", rec.Code)
	}
	if rec := doJSON(h, aliceCtx, http.MethodDelete, "/me/totp", `{"password":"wrong"}`); rec.Code != http.StatusUnauthorized {
		t.Fatalf("disable totp wrong pass status=%d", rec.Code)
	}
	if rec := doJSON(h, aliceCtx, http.MethodDelete, "/me/totp", `{"password":"NewPassword#5678"}`); rec.Code != http.StatusOK {
		t.Fatalf("disable totp valid status=%d body=%s", rec.Code, rec.Body.String())
	}

	// Admin endpoints: GET /admin/accounts & /admin/accounts/pending
	if rec := doJSON(hDeny, adminCtx, http.MethodGet, "/admin/accounts", ""); rec.Code != http.StatusForbidden {
		t.Fatalf("admin list denied status=%d", rec.Code)
	}
	if rec := doJSON(h, adminCtx, http.MethodGet, "/admin/accounts?state=rejected", ""); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"accounts":[]`) {
		t.Fatalf("admin list empty status=%d body=%s", rec.Code, rec.Body.String())
	}
	if rec := doJSON(h, adminCtx, http.MethodGet, "/admin/accounts?state=active", ""); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), alice.ID) {
		t.Fatalf("admin list active status=%d body=%s", rec.Code, rec.Body.String())
	}
	if rec := doJSON(hDeny, adminCtx, http.MethodGet, "/admin/accounts/pending", ""); rec.Code != http.StatusForbidden {
		t.Fatalf("admin pending denied status=%d", rec.Code)
	}
	if rec := doJSON(h, adminCtx, http.MethodGet, "/admin/accounts/pending", ""); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"accounts":[]`) {
		t.Fatalf("admin pending empty status=%d body=%s", rec.Code, rec.Body.String())
	}

	// Approve / Reject errors on non-pending & missing accounts
	if rec := doJSON(h, adminCtx, http.MethodPost, "/admin/accounts/"+alice.ID+"/approve", ""); rec.Code != http.StatusBadRequest {
		t.Fatalf("approve active account status=%d", rec.Code)
	}
	if rec := doJSON(h, adminCtx, http.MethodPost, "/admin/accounts/"+alice.ID+"/reject", `{"reason":"nope"}`); rec.Code != http.StatusBadRequest {
		t.Fatalf("reject active account status=%d", rec.Code)
	}

	// Suspend & Activate
	if rec := doJSON(hDeny, adminCtx, http.MethodPost, "/admin/accounts/"+alice.ID+"/suspend", `{"reason":"x"}`); rec.Code != http.StatusForbidden {
		t.Fatalf("suspend denied status=%d", rec.Code)
	}
	if rec := doJSON(h, adminCtx, http.MethodPost, "/admin/accounts/"+alice.ID+"/suspend", `{"reason":"audit"}`); rec.Code != http.StatusOK {
		t.Fatalf("suspend valid status=%d body=%s", rec.Code, rec.Body.String())
	}
	// Login suspended -> 403
	if rec := doJSON(h, nil, http.MethodPost, "/auth/login", `{"tenant_id":"t1","identifier":"alice","password":"NewPassword#5678"}`); rec.Code != http.StatusForbidden {
		t.Fatalf("login suspended status=%d body=%s", rec.Code, rec.Body.String())
	}
	if rec := doJSON(hDeny, adminCtx, http.MethodPost, "/admin/accounts/"+alice.ID+"/activate", ""); rec.Code != http.StatusForbidden {
		t.Fatalf("activate denied status=%d", rec.Code)
	}
	if rec := doJSON(h, adminCtx, http.MethodPost, "/admin/accounts/"+alice.ID+"/activate", ""); rec.Code != http.StatusOK {
		t.Fatalf("activate valid status=%d body=%s", rec.Code, rec.Body.String())
	}

	// Impersonate: bad JSON -> 400, empty reason -> 403 (ErrImpersonationDenied), valid -> 200
	if rec := doJSON(h, adminCtx, http.MethodPost, "/admin/accounts/"+alice.ID+"/impersonate", ``); rec.Code != http.StatusBadRequest {
		t.Fatalf("impersonate empty body status=%d", rec.Code)
	}
	if rec := doJSON(h, adminCtx, http.MethodPost, "/admin/accounts/"+alice.ID+"/impersonate", `{"reason":""}`); rec.Code != http.StatusForbidden {
		t.Fatalf("impersonate empty reason status=%d body=%s", rec.Code, rec.Body.String())
	}
	if rec := doJSON(h, adminCtx, http.MethodPost, "/admin/accounts/"+alice.ID+"/impersonate", `{"reason":"support ticket 42"}`); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"access_token"`) {
		t.Fatalf("impersonate valid status=%d body=%s", rec.Code, rec.Body.String())
	}

	// Security events: denied -> 403, store error -> 500, empty -> [], non-empty -> 200
	if rec := doJSON(hDeny, adminCtx, http.MethodGet, "/admin/security-events", ""); rec.Code != http.StatusForbidden {
		t.Fatalf("security-events denied status=%d", rec.Code)
	}
	fStore.listEventsErr = errors.New("events query failed")
	if rec := doJSON(h, adminCtx, http.MethodGet, "/admin/security-events", ""); rec.Code != http.StatusInternalServerError {
		t.Fatalf("security-events store err status=%d", rec.Code)
	}
	fStore.listEventsErr = nil
	if rec := doJSON(h, adminCtx, http.MethodGet, "/admin/security-events?account_id=nobody", ""); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"events":[]`) {
		t.Fatalf("security-events empty status=%d body=%s", rec.Code, rec.Body.String())
	}
	if rec := doJSON(h, adminCtx, http.MethodGet, "/admin/security-events?account_id="+alice.ID, ""); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"events":[{`) {
		t.Fatalf("security-events non-empty status=%d body=%s", rec.Code, rec.Body.String())
	}
}

func TestPendingApprovalAndRejectHTTPFlow(t *testing.T) {
	store := modid.NewMemoryStore()
	svc, _ := newTestServiceAndClock(t, store, true)
	h, err := idhttp.NewHandler(idhttp.Options{Service: svc, Authorizer: allowAll{}})
	if err != nil {
		t.Fatal(err)
	}
	adminCtx := bindUserScope(t, "t1", "admin-1")

	// Register two pending users
	rec := doJSON(h, nil, http.MethodPost, "/auth/register", `{"tenant_id":"t1","username":"p1","email":"p1@example.com","password":"Password#1234"}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("register p1 status=%d", rec.Code)
	}
	var p1 modid.Account
	_ = json.Unmarshal(rec.Body.Bytes(), &p1)

	rec = doJSON(h, nil, http.MethodPost, "/auth/register", `{"tenant_id":"t1","username":"p2","email":"p2@example.com","password":"Password#1234"}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("register p2 status=%d", rec.Code)
	}
	var p2 modid.Account
	_ = json.Unmarshal(rec.Body.Bytes(), &p2)

	// Login while pending -> 403
	if rec := doJSON(h, nil, http.MethodPost, "/auth/login", `{"tenant_id":"t1","identifier":"p1","password":"Password#1234"}`); rec.Code != http.StatusForbidden {
		t.Fatalf("pending login status=%d", rec.Code)
	}

	// GET /admin/accounts/pending returns both
	rec = doJSON(h, adminCtx, http.MethodGet, "/admin/accounts/pending", "")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), p1.ID) || !strings.Contains(rec.Body.String(), p2.ID) {
		t.Fatalf("pending list status=%d body=%s", rec.Code, rec.Body.String())
	}

	// Approve p1 -> 200
	rec = doJSON(h, adminCtx, http.MethodPost, "/admin/accounts/"+p1.ID+"/approve", "")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"state":"active"`) {
		t.Fatalf("approve p1 status=%d body=%s", rec.Code, rec.Body.String())
	}

	// Reject p2 -> 200
	rec = doJSON(h, adminCtx, http.MethodPost, "/admin/accounts/"+p2.ID+"/reject", `{"reason":"spam"}`)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"state":"rejected"`) {
		t.Fatalf("reject p2 status=%d body=%s", rec.Code, rec.Body.String())
	}
}
