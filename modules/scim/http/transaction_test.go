package http_test

import (
	"context"
	"errors"
	"io/fs"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/modules/scim"
	scimdb "github.com/pangolin-framework/pangolin/modules/scim/database"
	scimhttp "github.com/pangolin-framework/pangolin/modules/scim/http"
	dbport "github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/migration"
	"github.com/pangolin-framework/pangolin/persistence/sqlite"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/security/scope"
)

func must(t *testing.T, e error) {
	t.Helper()
	if e != nil {
		t.Fatal(e)
	}
}

func bound(t *testing.T) context.Context {
	idFn := func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{Kind: "service", ID: "scim"}, "t-1", true
	}
	reg, e := scope.NewRegistry(idFn, scope.TenantScopeProvider{Identity: idFn})
	must(t, e)
	c, e := reg.Bind(context.Background(), scope.ScopeRef{TenantID: "t-1", Kind: "tenant", ID: "t-1"})
	must(t, e)
	return c
}

type grantStub struct{ calls int }

func (s *grantStub) RevokeSubjectGrants(context.Context, string, string) (int, error) {
	s.calls++
	if s.calls > 2 {
		return 1, nil
	}
	return 0, errors.New("revocation failed")
}

func (s *grantStub) Authorize(context.Context, string) error { return nil }

type failCompletion struct{ uow.UnitOfWorkManager }

func (s failCompletion) Within(c context.Context, o uow.Options, fn func(context.Context) error) error {
	return s.UnitOfWorkManager.Within(c, o, func(tx context.Context) error {
		if e := fn(tx); e != nil {
			return e
		}
		return errors.New("failure after callback")
	})
}

func TestProvisioningRollback(t *testing.T) {
	c := bound(t)
	res, e := sqlite.Open(sqlite.Config{Path: ":memory:", MaxOpen: 1})
	must(t, e)
	defer res.Pool().Close()
	runner, e := migration.New(res.Pool(), res.Dialect(), migration.JoinFS(map[string]fs.FS{"scim": scimdb.MigrationsFor(dbport.EngineSQLite)}), 4970005, 5000000)
	must(t, e)
	must(t, runner.Apply(c, []migration.ModuleMigrations{{Module: "scim", Directory: "scim"}}))
	st, e := scimdb.NewStore(res.Pool(), res.Dialect())
	must(t, e)
	mgr, e := uow.NewManager(res, uow.DefaultOptions{DefaultTimeout: 5 * time.Second, CleanupTimeout: 2 * time.Second, HookTimeout: 2 * time.Second, MaxRequiresNewDepth: 4, DefaultIsolation: uow.Serializable})
	must(t, e)
	g := &grantStub{}
	svc, e := scim.NewService(scim.Config{ProviderID: "test", Store: st, UOW: mgr, OIDCRevoker: g})
	must(t, e)
	user, e := svc.CreateUser(c, scim.UserResource{UserName: "alice"})
	must(t, e)
	do := func(m uow.UnitOfWorkManager, method, url, body string) int {
		h, e := scimhttp.NewHandler(scimhttp.Options{Service: svc, UOW: m, Authorizer: g})
		must(t, e)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(method, url, strings.NewReader(body)).WithContext(c))
		return w.Code
	}
	for attempt := range 4 {
		code := do(mgr, "PATCH", "/scim/v2/Users/"+user.ID, `{"Operations":[{"op":"replace","path":"active","value":false}]}`)
		got, e := svc.GetUser(c, user.ID)
		must(t, e)
		t.Logf("PATCH status=%d persisted active=%v revocation attempts=%d", code, got.IsActive(), g.calls)
		if attempt >= 2 {
			if code != 200 || got.IsActive() || g.calls != attempt+1 {
				t.Error("expected successful deprovision and idempotent retry")
			}
		} else if code != 500 || g.calls != attempt+1 || !got.IsActive() {
			t.Error("expected rollback on revocation failure")
		}
	}
	status := do(failCompletion{mgr}, "POST", "/scim/v2/Users", `{"userName":"bob"}`)
	var n int
	must(t, res.Pool().QueryRow("select count(*) from pangolin_scim_users where user_name='bob'").Scan(&n))
	if status != 500 || n != 0 {
		t.Errorf("POST status=%d, persisted rows=%d", status, n)
	}
}
