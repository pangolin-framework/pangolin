package oidcserver_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"sync/atomic"
	"testing"

	oidc "github.com/coreos/go-oidc/v3/oidc"
	op "github.com/pangolin-framework/pangolin/modules/oidcserver"
	ui "github.com/pangolin-framework/pangolin/modules/oidcserver/interactionui"
	"github.com/pangolin-framework/pangolin/security/policy"
	"github.com/pangolin-framework/pangolin/security/scope"
	"golang.org/x/oauth2"
)

type membership struct {
	ref        scope.ScopeRef
	user       scope.PrincipalRef
	revision   atomic.Int64
	restricted atomic.Bool
}

func (m *membership) CheckMembership(ctx context.Context, p scope.PrincipalRef, r scope.ScopeRef) (string, error) {
	b, ok := scope.Current(ctx)
	if !ok || b.Ref.TenantID != r.TenantID || p != m.user || r != m.ref {
		return "", scope.ErrDenied
	}
	switch m.revision.Load() {
	case 1:
		return "first", nil
	case 2:
		return "rejoined", nil
	case -1:
		return "", scope.ErrAuthorityUnavailable
	case -2:
		return "", nil
	}
	return "", scope.ErrDenied
}

func ownerFixture(ctx context.Context, cfg *op.Config, account string) (*membership, *policy.MemoryGrantStore) {
	m := &membership{ref: scope.ScopeRef{TenantID: cfg.Tenant, Kind: "org.organization", ID: "d16083cc-291c-48a4-9dde-5fb874cc3aca"}, user: scope.PrincipalRef{Kind: "user", ID: account}}
	m.revision.Store(1)
	authorize := cfg.Authorize
	cfg.Authorize = func(c context.Context, access op.Access) error {
		if access.Action == "owner.access" && (m.restricted.Load() || access.Subject != account || access.Owner != m.ref || access.Resource != "reports.read") {
			return scope.ErrDenied
		}
		return authorize(c, access)
	}
	db := policy.NewMemoryGrantStore()
	for _, role := range []string{"reader", "foreign"} {
		ref := m.ref
		if role == "foreign" {
			ref.ID = "494b7485-f258-45d6-ae29-c41177206936"
		}
		must(db.CreateRole(ctx, policy.Role{Scope: ref, ID: role, Name: role}))
		ok(db.AssignRole(ctx, policy.RoleAssignment{Scope: ref, Principal: m.user, RoleID: role}))
		ok(db.SetGrant(ctx, policy.Grant{Scope: ref, Provider: policy.ProviderRole, ProviderKey: role, Permission: "reports.read", Decision: policy.Allow}))
	}
	cfg.Owners = map[string]op.OwnerPolicy{"owned": {Ref: m.ref, Membership: m, Permissions: &policy.GrantAuthorizer{Store: db}, Permission: "reports.read"}}
	cfg.Mappings["pg_owner_roles"] = op.Mapping{Scope: "api.read", Resolve: func(c context.Context, x op.Access) ([]string, error) {
		if x.Owner != m.ref || x.Subject != account {
			return nil, errors.New("wrong owner")
		}
		return db.PrincipalRoleIDs(c, x.Owner, m.user)
	}}
	return m, db
}

func exerciseOwner(t *testing.T, ctx context.Context, m *membership, db *policy.MemoryGrantStore, oa oauth2.Config, issuer string, req func(string, string, string, string, string, int) []byte) {
	t.Helper()
	const form = "application/x-www-form-urlencoded"
	origin := issuer[:len(issuer)-len("/t/"+m.ref.TenantID)]
	req("POST", issuer+"/api/v1/oidc-admin/clients", `{"id":"owned","name":"Owned","kind":"public","claims":["pg_owner_roles"],"redirectUris":["https://rp.test/cb"],"scopes":["openid","api.read"]}`, "application/json", "admin", 201)
	oa.ClientID = "owned"
	issue := func() map[string]any {
		v := oauth2.GenerateVerifier()
		var step ui.View
		ok(json.Unmarshal(req("GET", oa.AuthCodeURL("state", oauth2.S256ChallengeOption(v)), "", form, "", 200), &step))
		if step.Step == "login" {
			body := url.Values{"username": {"demo"}, "password": {"Test-only-3xy!"}, "csrf": {step.CSRF}}
			ok(json.Unmarshal(req("POST", origin+step.Action, body.Encode(), form, "", 200), &step))
		}
		if step.Step != "consent" || step.Owner != m.ref.ID {
			t.Fatal("owner omitted from consent", step.Step)
		}
		response := url.Values{"csrf": {step.CSRF}, "decision": {"allow"}}
		u := must(url.Parse(string(req("POST", origin+step.Action, response.Encode(), form, "", 303))))
		body := url.Values{"code": {u.Query().Get("code")}, "client_id": {"owned"}, "grant_type": {"authorization_code"}, "redirect_uri": {oa.RedirectURL}, "code_verifier": {v}}
		var pair map[string]any
		ok(json.Unmarshal(req("POST", issuer+"/token", body.Encode(), form, "", 200), &pair))
		rp := must(oidc.NewProvider(ctx, issuer))
		id := must(rp.Verifier(&oidc.Config{ClientID: "owned"}).Verify(ctx, pair["id_token"].(string)))
		var claims struct {
			Roles []string `json:"pg_owner_roles"`
		}
		ok(id.Claims(&claims))
		if len(claims.Roles) != 1 || claims.Roles[0] != "reader" {
			t.Fatal("mixed owner roles")
		}
		return pair
	}
	pair := issue()
	refresh := func(want int) {
		body := url.Values{"client_id": {"owned"}, "grant_type": {"refresh_token"}, "refresh_token": {pair["refresh_token"].(string)}}
		req("POST", issuer+"/token", body.Encode(), form, "", want)
	}
	m.revision.Store(-1)
	refresh(400)
	m.revision.Store(-2)
	refresh(400)
	m.revision.Store(1)
	m.restricted.Store(true)
	refresh(400)
	m.restricted.Store(false)
	m.revision.Store(0)
	refresh(400)
	m.revision.Store(2)
	refresh(400)
	pair = issue()
	grant := policy.Grant{Scope: m.ref, Provider: policy.ProviderUser, ProviderKey: policy.PrincipalKey(m.user), Permission: "reports.read", Decision: policy.Deny}
	ok(db.SetGrant(ctx, grant))
	refresh(400)
	grant.Decision = policy.Abstain
	ok(db.SetGrant(ctx, grant))
	ok(db.UnassignRole(ctx, m.ref, m.user, "reader"))
	refresh(400)
}
