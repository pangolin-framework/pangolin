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

	modid "github.com/pangolin-framework/pangolin/modules/identity"
	iddb "github.com/pangolin-framework/pangolin/modules/identity/database"
	idhttp "github.com/pangolin-framework/pangolin/modules/identity/http"
	"github.com/pangolin-framework/pangolin/persistence/migration"
	"github.com/pangolin-framework/pangolin/persistence/sqlite"
	"github.com/pangolin-framework/pangolin/security/keyring"
	"github.com/pangolin-framework/pangolin/security/scope"
)

type allowAll struct{}

func (allowAll) Authorize(context.Context, string) error { return nil }

type staticTenant struct{}

func (staticTenant) Kinds() []string { return []string{"tenant"} }
func (staticTenant) Resolve(_ context.Context, p scope.PrincipalRef, ref scope.ScopeRef) (scope.ScopeBinding, error) {
	return scope.ScopeBinding{Ref: ref, Principal: p, AuthorityRevision: "1"}, nil
}
func (staticTenant) Authorize(context.Context, scope.ScopeBinding, string) error { return nil }

func TestIdentityHTTPFlow(t *testing.T) {
	testHTTPUsernameCase(t, false)
}

func TestHTTPUsernameCase(t *testing.T) {
	testHTTPUsernameCase(t, true)
}

func testHTTPUsernameCase(t *testing.T, exact bool) {
	ctx := context.Background()
	res, err := sqlite.Open(sqlite.Config{Path: filepath.Join(t.TempDir(), "idhttp.db"), MaxOpen: 2})
	if err != nil {
		t.Fatal(err)
	}
	defer res.Pool().Close()

	dialect := res.Dialect()
	runner, _ := migration.New(res.Pool(), dialect, migration.JoinFS(map[string]fs.FS{
		"identity": iddb.MigrationsFor(dialect.Engine),
	}), 4400001, 5000000)
	if err := runner.Apply(ctx, []migration.ModuleMigrations{{Module: "identity", Directory: "identity"}}); err != nil {
		t.Fatal(err)
	}
	if exact {
		o := iddb.UsernameCaseOptions{Uniqueness: modid.UniquenessPerTenant, CaseSensitiveUsername: true}
		pre, err := iddb.InspectUsernameCase(ctx, res.Pool(), dialect, o)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = iddb.MigrateUsernameCase(ctx, res.Pool(), dialect, o, pre.Source); err != nil {
			t.Fatal(err)
		}
	}
	store, err := iddb.NewStoreWithUsernameCase(ctx, res.Pool(), dialect, exact)
	if err != nil {
		t.Fatal(err)
	}
	krStore, _ := keyring.NewMemoryStore()
	krMgr, _ := keyring.NewManager(krStore, keyring.WithAutoInit(map[string]keyring.Algorithm{
		keyring.PurposeJWTSigning: keyring.AlgHS256,
	}))
	svc, err := modid.NewService(modid.Config{
		Store: store, CaseSensitiveUsername: exact,
		KeyRing:        krMgr,
		Issuer:         "https://id.test",
		Audience:       "api",
		PasswordParams: modid.PasswordParams{MemoryKiB: 8 * 1024, Iterations: 1, Parallelism: 1, MinLength: 8},
	})
	if err != nil {
		t.Fatal(err)
	}
	h, err := idhttp.NewHandler(idhttp.Options{Service: svc, Authorizer: allowAll{}})
	if err != nil {
		t.Fatal(err)
	}

	// Register
	req := httptest.NewRequest(http.MethodPost, "/auth/register", bytes.NewBufferString(`{"tenant_id":"t1","username":"bob","email":"bob@example.com","password":"Password#1234"}`))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusCreated || rec.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("register status=%d cc=%q body=%s", rec.Code, rec.Header().Get("Cache-Control"), rec.Body.String())
	}
	var acc modid.Account
	_ = json.Unmarshal(rec.Body.Bytes(), &acc)

	if exact {
		req = httptest.NewRequest(http.MethodPost, "/auth/login", bytes.NewBufferString(`{"tenant_id":"t1","identifier":"Bob","password":"Password#1234"}`))
		rec = httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusUnauthorized || !bytes.Contains(rec.Body.Bytes(), []byte("IDENTITY_INVALID_CREDENTIALS")) {
			t.Fatalf("case mismatch status=%d", rec.Code)
		}
	}

	// Login
	req = httptest.NewRequest(http.MethodPost, "/auth/login", bytes.NewBufferString(`{"tenant_id":"t1","identifier":"bob","password":"Password#1234"}`))
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("login status=%d body=%s", rec.Code, rec.Body.String())
	}
	var pair modid.AuthTokens
	_ = json.Unmarshal(rec.Body.Bytes(), &pair)

	// Self-service /me
	reg, _ := scope.NewRegistry(func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{Kind: "user", ID: acc.ID}, "t1", true
	}, staticTenant{})
	userCtx, _ := reg.Bind(ctx, scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"})
	req = httptest.NewRequest(http.MethodGet, "/me", nil).WithContext(userCtx)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /me status=%d body=%s", rec.Code, rec.Body.String())
	}

	// Refresh
	req = httptest.NewRequest(http.MethodPost, "/auth/refresh", bytes.NewBufferString(`{"refresh_token":"`+pair.RefreshToken+`"}`))
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /auth/refresh status=%d body=%s", rec.Code, rec.Body.String())
	}

	// Admin suspend
	req = httptest.NewRequest(http.MethodPost, "/admin/accounts/"+acc.ID+"/suspend", bytes.NewBufferString(`{"reason":"abuse"}`)).WithContext(userCtx)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("suspend status=%d body=%s", rec.Code, rec.Body.String())
	}
}
