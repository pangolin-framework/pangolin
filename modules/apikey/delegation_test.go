package apikey_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"strings"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/modules/apikey"
	id "github.com/pangolin-framework/pangolin/modules/identity"
	"github.com/pangolin-framework/pangolin/persistence/migration"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/platform/audit"
	sec "github.com/pangolin-framework/pangolin/security/identity"
	"github.com/pangolin-framework/pangolin/security/policy"
	"github.com/pangolin-framework/pangolin/security/scope"
	"github.com/pangolin-framework/pangolin/tenancy"
)

func TestDelegatedPrincipal(t *testing.T) {
	f := newCreatorBoundFixture(t)
	ctx := t.Context()
	acc, e := f.idSvc.Register(ctx, id.RegisterRequest{TenantID: "t1", Username: "alice", Email: "a@example.com", Password: "StrongPassword123!"})
	if e != nil {
		t.Fatal(e)
	}
	user := scope.PrincipalRef{Kind: "user", ID: acc.ID}
	target := scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"}
	f.tenantAuth.active["t1:user:"+acc.ID] = true
	for _, p := range []string{apikey.PermissionManage, "deployments.write", "billing.admin"} {
		if err := f.polStore.SetGrant(ctx, policy.Grant{Scope: target, Provider: policy.ProviderUser, ProviderKey: policy.PrincipalKey(user), Permission: p, Decision: policy.Allow}); err != nil {
			t.Fatal(err)
		}
	}
	s, e := apikey.NewService(apikey.Config{Store: f.akStore, Clock: f.clk, CreatorAsPrincipal: true, DefaultMode: apikey.AuthorityModeCreatorBound, CreatorAuthority: f.creatorCA})
	if e != nil {
		t.Fatal(e)
	}
	a, e := s.NewAuthorizer(apikey.AuthorizerConfig{Base: f.ga, Restrictions: f.ga})
	if e != nil {
		t.Fatal(e)
	}
	key, e := s.Create(bindPrincipal(t, user, "t1"), f.ga, apikey.CreateRequest{Name: "owner", Permissions: []string{"deployments.write", apikey.PermissionManage}})
	if e != nil {
		t.Fatal(e)
	}
	pipe, e := sec.NewPipeline(s)
	if e != nil {
		t.Fatal(e)
	}
	cred := sec.Credential{Kind: sec.APIKeyKind, Value: key.Secret}
	auth, e := pipe.AuthenticateCredential(ctx, cred)
	if e != nil {
		t.Fatal(e)
	}
	tr, e := tenancy.NewResolver(sec.Identity, f.tenantAuth)
	if e != nil {
		t.Fatal(e)
	}
	auth, e = tr.Resolve(auth, "t1", "")
	if e != nil {
		t.Fatal(e)
	}
	bound, e := f.scopeReg.Bind(auth, target)
	if e != nil {
		t.Fatal(e)
	}
	if p, _, _ := sec.Identity(bound); p != user || sec.IsImpersonating(bound) {
		t.Fatal(p)
	}
	if k, err := s.CurrentKey(bound); err != nil || k.ID != key.Key.ID || k.SecretHash != "" {
		t.Fatal(err)
	}
	for _, az := range []policy.Authorizer{a, f.ga} {
		if err := az.Authorize(bound, "deployments.write"); err != nil {
			t.Fatal(err)
		}
		if err := az.Authorize(bound, "billing.admin"); !errors.Is(err, scope.ErrDenied) {
			t.Fatal("ceiling", err)
		}
	}
	if _, err := s.Create(bound, a, apikey.CreateRequest{Name: "nested", Permissions: []string{"deployments.write"}}); !errors.Is(err, scope.ErrDenied) {
		t.Fatal(err)
	}
	if err := f.polStore.SetGrant(ctx, policy.Grant{Scope: target, Provider: policy.ProviderUser, ProviderKey: policy.PrincipalKey(user), Permission: "deployments.write", Decision: policy.Abstain}); err != nil {
		t.Fatal(err)
	}
	if err := a.Authorize(bound, "deployments.write"); !errors.Is(err, scope.ErrDenied) {
		t.Fatal("removed grant", err)
	}
	if err := f.polStore.SetGrant(ctx, policy.Grant{Scope: target, Provider: policy.ProviderUser, ProviderKey: policy.PrincipalKey(user), Permission: "deployments.write", Decision: policy.Allow}); err != nil {
		t.Fatal(err)
	}
	d := f.db.Dialect()
	migrations := migration.JoinFS(map[string]fs.FS{"audit": audit.MigrationsFor(d.Engine), "chain": audit.ChainMigrationsFor(d.Engine)})
	runner, err := migration.New(f.db.Pool(), d, migrations, 3000002, 5000000)
	if err != nil {
		t.Fatal(err)
	}
	if err = runner.Apply(ctx, []migration.ModuleMigrations{{Module: "audit", Directory: "audit"}, {Module: "chain", Directory: "chain", DependsOn: []string{"audit"}}}); err != nil {
		t.Fatal(err)
	}
	mgr, err := uow.NewManager(f.db, uow.DefaultOptions{DefaultTimeout: 5 * time.Second, CleanupTimeout: time.Second, HookTimeout: time.Second, MaxRequiresNewDepth: 2, DefaultIsolation: uow.Serializable})
	if err != nil {
		t.Fatal(err)
	}
	record := audit.Record{Action: "deploy", Resource: "server", Result: "ok", Trace: "tr"}
	record.Extra.Set("delegated_key_id", "forged")
	err = mgr.Within(bound, uow.Options{Mode: uow.ReadWrite}, func(c context.Context) error {
		if err := policy.Require(c, a, "deployments.write", nil); err != nil {
			return err
		}
		return audit.NewRecorder(d).Record(c, record)
	})
	if err != nil {
		t.Fatal(err)
	}
	var principal, kind, raw string
	err = f.db.Pool().QueryRow("SELECT principal_id, principal_kind, extra_properties FROM pangolin_audit_records WHERE trace='tr'").Scan(&principal, &kind, &raw)
	if err != nil {
		t.Fatal(err)
	}
	var extra map[string]any
	if err = json.Unmarshal([]byte(raw), &extra); err != nil || extra["delegated_key_id"] != key.Key.ID || principal != user.ID || kind != user.Kind || strings.Contains(raw, key.Secret) {
		t.Fatal("persisted attribution", err)
	}
	var out bytes.Buffer
	log, _ := audit.NewSecurityLog(&out)
	if err := log.Write(bound, audit.Record{Action: "deploy", Resource: "server", Result: "ok", Trace: "tr"}); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{user.ID, key.Key.ID, "delegated_key_id"} {
		if !strings.Contains(out.String(), id) || strings.Contains(out.String(), key.Secret) {
			t.Fatal("audit source")
		}
	}
	f.tenantAuth.active["t1:user:"+acc.ID] = false
	if _, err := s.Verify(ctx, cred); err == nil {
		t.Fatal("creator removed")
	}
	if err := a.Authorize(bound, "deployments.write"); err == nil {
		t.Fatal("stale grant")
	}

	f.tenantAuth.active["t1:user:"+acc.ID] = true
	if _, err := s.Rotate(bound, a, key.Key.ID, 0); !errors.Is(err, scope.ErrDenied) {
		t.Fatal("delegated credential rotation", err)
	}
	if err := f.akStore.Revoke(ctx, target, key.Key.ID, f.clk.Now()); err != nil {
		t.Fatal(err)
	}
	if err := policy.Require(bound, f.ga, "deployments.write", nil); !errors.Is(err, scope.ErrDenied) {
		t.Fatal("revoked key", err)
	}
}
