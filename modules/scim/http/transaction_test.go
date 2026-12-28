package http_test

import (
	"context"
	"errors"
	"io/fs"
	"net/http/httptest"
	"strings"
	"sync/atomic"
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

// Pause the first read only. A second writer commits before the first resumes.
type pausedRead struct {
	*scim.MemoryStore
	once         atomic.Bool
	read, resume chan struct{}
}

func (p *pausedRead) pause() {
	if p.once.CompareAndSwap(false, true) {
		close(p.read)
		<-p.resume
	}
}
func (p *pausedRead) GetUser(c context.Context, tid, id string) (scim.UserResource, bool, error) {
	u, ok, e := p.MemoryStore.GetUser(c, tid, id)
	p.pause()
	return u, ok, e
}
func (p *pausedRead) GetGroup(c context.Context, tid, id string) (scim.GroupResource, bool, error) {
	g, ok, e := p.MemoryStore.GetGroup(c, tid, id)
	p.pause()
	return g, ok, e
}
func TestConcurrentPreconditions(t *testing.T) {
	for _, kind := range []string{"Users", "Groups"} {
		for _, method := range []string{"PATCH", "PUT", "DELETE"} {
			t.Run(kind+"/"+method, func(t *testing.T) {
				ctx := bound(t)
				st := &pausedRead{MemoryStore: scim.NewMemoryStore(), read: make(chan struct{}), resume: make(chan struct{})}
				rev := &grantStub{}
				svc, e := scim.NewService(scim.Config{ProviderID: "test", Store: st, OIDCRevoker: rev})
				must(t, e)
				var id string
				if kind == "Users" {
					u, e := svc.CreateUser(ctx, scim.UserResource{UserName: "alice"})
					must(t, e)
					id = u.ID
				} else {
					g, e := svc.CreateGroup(ctx, scim.GroupResource{DisplayName: "team"})
					must(t, e)
					id = g.ID
				}
				h, e := scimhttp.NewHandler(scimhttp.Options{Service: svc, Authorizer: rev})
				must(t, e)
				do := func(method, etag string) int {
					body := `{"userName":"alice","displayName":"changed"}`
					if method == "PATCH" {
						body = `{"Operations":[{"op":"replace","path":"displayName","value":"patched"}]}`
					}
					r := httptest.NewRequest(method, "/scim/v2/"+kind+"/"+id, strings.NewReader(body)).WithContext(ctx)
					r.Header.Set("If-Match", etag)
					w := httptest.NewRecorder()
					h.ServeHTTP(w, r)
					return w.Code
				}
				first := make(chan int, 1)
				go func() { first <- do(method, `W/"1"`) }()
				select {
				case <-st.read:
				case <-time.After(2 * time.Second):
					t.Fatal("read didn't start")
				}
				code := do("PUT", `W/"8", W/"1"`)
				close(st.resume)
				if got := <-first; got != 412 || code != 200 || rev.calls != 0 {
					t.Fatalf("first=%d second=%d revocations=%d", got, code, rev.calls)
				}
				if got := do("PATCH", `W/"2"`); got != 200 {
					t.Fatalf("retry=%d", got)
				}
				rev.calls = 2
				if got := do("DELETE", `W/"3"`); got != 204 {
					t.Fatalf("delete=%d", got)
				}
				if got := do("DELETE", "*"); got != 412 {
					t.Fatalf("missing with wildcard=%d", got)
				}
				if got := do("DELETE", ""); got != 404 {
					t.Fatalf("missing=%d", got)
				}
			})
		}
	}
}

func TestConditionalDeleteFailurePreservesMembership(t *testing.T) {
	ctx := bound(t)
	rev := &grantStub{}
	svc, e := scim.NewService(scim.Config{ProviderID: "test", Store: scim.NewMemoryStore(), OIDCRevoker: rev})
	must(t, e)
	user, e := svc.CreateUser(ctx, scim.UserResource{UserName: "alice"})
	must(t, e)
	_, e = svc.CreateUser(ctx, scim.UserResource{UserName: "bob"})
	must(t, e)
	group, e := svc.CreateGroup(ctx, scim.GroupResource{DisplayName: "team", Members: []scim.GroupMember{{Value: user.ID}}})
	must(t, e)
	conditional := svc.WithIfMatch(user.Meta.Version)
	if _, err := conditional.ReplaceUser(ctx, user.ID, scim.UserResource{UserName: "bob"}); !errors.Is(err, scim.ErrConflict) || errors.Is(err, scim.ErrPreconditionFailed) {
		t.Fatalf("uniqueness conflict: %v", err)
	}
	for range 2 {
		if err := conditional.DeleteUser(ctx, user.ID); err == nil {
			t.Fatal("expected revocation failure")
		}
		g, err := svc.GetGroup(ctx, group.ID)
		must(t, err)
		if len(g.Members) != 1 || g.Version != group.Version {
			t.Fatalf("failed delete modified group: %+v", g)
		}
	}
	must(t, svc.WithIfMatch("*").DeleteUser(ctx, user.ID))
	if err := svc.WithIfMatch(group.Meta.Version).DeleteGroup(ctx, group.ID); !errors.Is(err, scim.ErrPreconditionFailed) {
		t.Fatalf("stale group: %v", err)
	}
	must(t, svc.WithIfMatch("*").DeleteGroup(ctx, group.ID))
}

type pausedMembershipCleanup struct {
	*scim.MemoryStore
	once         atomic.Bool
	read, resume chan struct{}
}

func (s *pausedMembershipCleanup) RemoveUserFromAllGroups(ctx context.Context, tid, id string) error {
	if s.once.CompareAndSwap(false, true) {
		groups, err := s.ListUserGroups(ctx, tid, id)
		if err != nil {
			return err
		}
		g := groups[0]
		close(s.read)
		select {
		case <-s.resume:
		case <-ctx.Done():
			return ctx.Err()
		}
		g.Members = nil
		g.Version++
		return s.UpdateGroup(ctx, g, g.Version-1)
	}
	return s.MemoryStore.RemoveUserFromAllGroups(ctx, tid, id)
}

func TestDeleteGroupConflictIsNotUserPrecondition(t *testing.T) {
	for _, tag := range []string{`W/"1"`, "*", ""} {
		t.Run("tag="+tag, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(bound(t), 5*time.Second)
			defer cancel()
			st := &pausedMembershipCleanup{MemoryStore: scim.NewMemoryStore(), read: make(chan struct{}), resume: make(chan struct{})}
			svc, e := scim.NewService(scim.Config{ProviderID: "p", Store: st})
			must(t, e)
			user, e := svc.CreateUser(ctx, scim.UserResource{UserName: "alice"})
			must(t, e)
			g, e := svc.CreateGroup(ctx, scim.GroupResource{DisplayName: "team", Members: []scim.GroupMember{{Value: user.ID}}})
			must(t, e)
			h, e := scimhttp.NewHandler(scimhttp.Options{Service: svc, Authorizer: &grantStub{}})
			must(t, e)
			del := func(etag string) *httptest.ResponseRecorder {
				r := httptest.NewRequest("DELETE", "/scim/v2/Users/"+user.ID, nil).WithContext(ctx)
				if etag != "" {
					r.Header.Set("If-Match", etag)
				}
				w := httptest.NewRecorder()
				h.ServeHTTP(w, r)
				return w
			}
			first := make(chan *httptest.ResponseRecorder, 1)
			go func() { first <- del(tag) }()
			select {
			case <-st.read:
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
			g.DisplayName = "renamed"
			g, e = svc.WithIfMatch(g.Meta.Version).ReplaceGroup(ctx, g.ID, g)
			must(t, e)
			close(st.resume)
			w := <-first
			if w.Code != 409 || strings.Contains(w.Body.String(), "uniqueness") {
				t.Errorf("group conflict: %d %s", w.Code, w.Body.String())
			}
			got, e := svc.GetUser(ctx, user.ID)
			must(t, e)
			if got.Meta.Version != user.Meta.Version {
				t.Fatal("user changed on group conflict")
			}
			if w := del(`W/"8"`); w.Code != 412 {
				t.Fatalf("stale user: %d", w.Code)
			}
			if w := del(user.Meta.Version); w.Code != 204 {
				t.Fatalf("retry: %d", w.Code)
			}
			after, e := svc.GetGroup(ctx, g.ID)
			must(t, e)
			if after.DisplayName != "renamed" || len(after.Members) != 0 || after.Version != g.Version+1 {
				t.Fatalf("lost group change: %+v", after)
			}
		})
	}
}
