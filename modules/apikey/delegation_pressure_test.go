package apikey_test

import (
	"errors"
	"sync"
	"testing"

	"github.com/pangolin-framework/pangolin/modules/apikey"
	akdb "github.com/pangolin-framework/pangolin/modules/apikey/database"
	id "github.com/pangolin-framework/pangolin/modules/identity"
	sec "github.com/pangolin-framework/pangolin/security/identity"
	"github.com/pangolin-framework/pangolin/security/policy"
	"github.com/pangolin-framework/pangolin/security/scope"
	"github.com/pangolin-framework/pangolin/tenancy"
)

// Two independent API services share the persisted authority. Only checks
// started after the mutation commits are required to observe the new state.
func TestDelegatedConcurrentRevalidation(t *testing.T) {
	for _, change := range []string{"suspend", "deny", "revoke"} {
		t.Run(change, func(t *testing.T) {
			f := newCreatorBoundFixture(t)
			ctx := t.Context()
			check := func(e error) {
				t.Helper()
				if e != nil {
					t.Fatal(e)
				}
			}
			acc, e := f.idSvc.Register(ctx, id.RegisterRequest{TenantID: "t1", Username: "owner", Email: "owner@example.org", Password: "StrongPassword123!"})
			check(e)
			user := scope.PrincipalRef{Kind: "user", ID: acc.ID}
			admin := scope.PrincipalRef{Kind: "user", ID: "admin"}
			target := scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"}
			grant := func(p scope.PrincipalRef, code string, decision policy.Decision) {
				check(f.polStore.SetGrant(ctx, policy.Grant{Scope: target, Provider: policy.ProviderUser, ProviderKey: policy.PrincipalKey(p), Permission: code, Decision: decision}))
			}
			f.tenantAuth.active["t1:user:"+acc.ID] = true
			f.tenantAuth.active["t1:user:admin"] = true
			grant(admin, id.PermissionAccountsManage, policy.Allow)
			grant(admin, apikey.PermissionManage, policy.Allow)
			grant(user, apikey.PermissionManage, policy.Allow)
			grant(user, "deployments.write", policy.Allow)
			grant(user, "billing.admin", policy.Allow)
			cfg := apikey.Config{Store: f.akStore, Clock: f.clk, CreatorAsPrincipal: true, DefaultMode: apikey.AuthorityModeCreatorBound, CreatorAuthority: f.creatorCA}
			issuer, e := apikey.NewService(cfg)
			check(e)
			cfg.Store, e = akdb.NewStore(f.db.Pool(), f.db.Dialect())
			check(e)
			verifier, e := apikey.NewService(cfg)
			check(e)
			az, e := verifier.NewAuthorizer(apikey.AuthorizerConfig{Base: f.ga, Restrictions: f.ga})
			check(e)
			key, e := issuer.Create(bindPrincipal(t, user, "t1"), f.ga, apikey.CreateRequest{Name: "deploy", Permissions: []string{"deployments.write"}})
			check(e)
			cred := sec.Credential{Kind: sec.APIKeyKind, Value: key.Secret}
			pipe, e := sec.NewPipeline(verifier)
			check(e)
			auth, e := pipe.AuthenticateCredential(ctx, cred)
			check(e)
			resolver, e := tenancy.NewResolver(sec.Identity, f.tenantAuth)
			check(e)
			auth, e = resolver.Resolve(auth, "t1", "")
			check(e)
			bound, e := f.scopeReg.Bind(auth, target)
			check(e)
			check(policy.Require(bound, az, "deployments.write", nil))
			if err := az.Authorize(bound, "billing.admin"); !errors.Is(err, scope.ErrDenied) {
				t.Fatal("ceiling bypass", err)
			}
			outage := errors.New("membership unavailable")
			f.tenantAuth.err = outage
			if err := az.Authorize(bound, "deployments.write"); !errors.Is(err, scope.ErrAuthorityUnavailable) {
				t.Fatal("failed open", err)
			}
			f.tenantAuth.err = nil
			gate, committed := make(chan struct{}), make(chan struct{})
			var workers sync.WaitGroup
			for range 12 {
				workers.Go(func() {
					<-gate
					// May observe either side of the commit, but never a wider permission.
					if err := az.Authorize(bound, "billing.admin"); !errors.Is(err, scope.ErrDenied) {
						t.Error(err)
					}
					_ = az.Authorize(bound, "deployments.write")
					<-committed
					for _, a := range []policy.Authorizer{az, f.ga} {
						if err := a.Authorize(bound, "deployments.write"); !errors.Is(err, scope.ErrDenied) {
							t.Errorf("stale permission: %v", err)
						}
					}
					if change != "deny" {
						if _, err := verifier.CurrentKey(bound); !errors.Is(err, scope.ErrDenied) {
							t.Errorf("stale current key: %v", err)
						}
						if _, err := verifier.Verify(ctx, cred); !errors.Is(err, sec.ErrUnauthenticated) {
							t.Errorf("credential still accepted: %v", err)
						}
					}
				})
			}
			adminCtx := bindPrincipal(t, admin, "t1")
			close(gate)
			func() {
				defer close(committed)
				switch change {
				case "suspend":
					_, e = f.idSvc.SuspendAccount(adminCtx, f.ga, acc.ID, "offboarded")
				case "revoke":
					e = issuer.Revoke(adminCtx, f.ga, key.Key.ID)
				case "deny":
					e = f.polStore.SetGrant(ctx, policy.Grant{Scope: target, Provider: policy.ProviderUser, ProviderKey: policy.PrincipalKey(user), Permission: "deployments.write", Decision: policy.Deny})
				}
			}()
			workers.Wait()
			check(e)
			if change == "suspend" {
				saved, e := f.idSvc.GetAccount(ctx, "t1", acc.ID)
				check(e)
				if saved.State != id.StateSuspended {
					t.Fatal(saved.State)
				}
			}
		})
	}
}
