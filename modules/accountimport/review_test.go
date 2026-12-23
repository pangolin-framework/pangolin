package accountimport

import (
	"context"
	"errors"
	"testing"

	"github.com/pangolin-framework/pangolin/modules/apikey"
	id "github.com/pangolin-framework/pangolin/modules/identity"
	"github.com/pangolin-framework/pangolin/modules/pubkeyauth"
	"github.com/pangolin-framework/pangolin/security/policy"
	"github.com/pangolin-framework/pangolin/security/scope"
)

type orphanKeys struct {
	testKeys
	err error
}

func (s orphanKeys) ListByCreator(context.Context, scope.ScopeRef, scope.PrincipalRef) ([]apikey.APIKey, error) {
	if s.err != nil {
		return nil, s.err
	}
	return []apikey.APIKey{{ID: "unknown-key"}}, nil
}

type orphanDevices struct {
	testDevices
	err error
}

func (s orphanDevices) ListKeys(context.Context, scope.ScopeRef, scope.PrincipalRef) ([]pubkeyauth.Key, error) {
	if s.err != nil {
		return nil, s.err
	}
	return []pubkeyauth.Key{{ID: "unknown-device"}}, nil
}

type changedRoles struct{ policy.GrantStore }

// Inject an additional permission between role creation and assignment.
func (s changedRoles) CreateRole(c context.Context, role policy.Role) (policy.Role, error) {
	saved, err := s.GrantStore.CreateRole(c, role)
	if err != nil {
		return saved, err
	}
	return saved, s.SetGrant(c, policy.Grant{Scope: role.Scope, Provider: policy.ProviderRole, ProviderKey: role.ID, Permission: PermissionImport, Decision: policy.Allow})
}

func TestReviewImportReusedIdentityAndRole(t *testing.T) {
	c, err := scope.NewTenantResolver(func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{Kind: "user", ID: "admin"}, "t", true
	}).Bind(t.Context(), scope.ScopeRef{Kind: "tenant", ID: "t", TenantID: "t"})
	if err != nil {
		t.Fatal(err)
	}
	phc, err := id.HashPassword("password", id.PasswordParams{MemoryKiB: 8192, Iterations: 1, Parallelism: 1})
	if err != nil {
		t.Fatal(err)
	}
	reg, err := policy.NewRegistry(policy.DefinitionProviderFunc(RegisterPermissions))
	if err != nil {
		t.Fatal(err)
	}
	for _, kind := range []string{"old-key", "old-device", "changed-role", "truncated-hash", "orphan-role", "zero-key", "identity-key", "invalid-text", "invalid-utf8", "key-lookup-failure", "device-lookup-failure", "short-salt", "bad-memory", "newline"} {
		t.Run(kind, func(t *testing.T) {
			cfg := Config{Manager: testManager{}, Authorizer: allow{}, Registry: reg, Accounts: id.NewMemoryStore(), Roles: policy.NewMemoryGrantStore(), Keys: testKeys{}, Devices: testDevices{}, Uniqueness: id.UniquenessPerTenant, AllowOptionalEmail: true}
			batch := Batch{Accounts: []Account{{ID: "reused", Username: "reused", PasswordPHC: phc}}}
			want := Conflict
			switch kind {
			case "key-lookup-failure":
				cfg.Keys = orphanKeys{err: context.Canceled}
				want = Failed
			case "device-lookup-failure":
				cfg.Devices = orphanDevices{err: context.Canceled}
				want = Failed
			case "short-salt":
				batch.Accounts[0].PasswordPHC = "$argon2id$v=19$m=8192,t=1,p=1$YQ$YWJjZGVmZ2hpamtsbW5vcA"
				want = Invalid
			case "bad-memory":
				batch.Accounts[0].PasswordPHC = "$argon2id$v=19$m=8,t=1,p=2$YWJjZGVmZ2g$YWJjZGVmZ2hpamtsbW5vcA"
				want = Invalid
			case "newline":
				batch.Accounts[0].PasswordPHC = phc + "\n"
				want = Invalid
			case "old-key":
				cfg.Keys = orphanKeys{}
			case "old-device":
				cfg.Devices = orphanDevices{}
			case "changed-role":
				cfg.Roles = &changedRoles{GrantStore: cfg.Roles}
				batch.Roles = []Role{{ID: "r", Name: "reader"}}
				batch.Accounts[0].RoleIDs = []string{"r"}
				want = Dependency
			case "orphan-role":
				target, _ := scope.Current(c)
				if err := cfg.Roles.SetGrant(c, policy.Grant{Scope: target.Ref, Provider: policy.ProviderRole, ProviderKey: "r", Permission: PermissionImport, Decision: policy.Allow}); err != nil {
					t.Fatal(err)
				}
				batch.Roles = []Role{{ID: "r", Name: "reader"}}
				batch.Accounts = nil
			case "zero-key", "identity-key":
				raw := make([]byte, 32)
				if kind == "identity-key" {
					raw[0] = 1
				}
				batch.Accounts[0].Devices = []Device{{ID: "device", Label: "sensor", PublicKey: raw}}
				want = Invalid
			case "invalid-text":
				batch.Accounts[0].DisplayName = "bad\x00text"
				want = Invalid
			case "invalid-utf8":
				batch.Accounts[0].ID = "invalid\xff"
				want = Invalid
			case "truncated-hash":
				batch.Accounts[0].PasswordPHC = "$argon2id$v=19$m=8192,t=1,p=1$YWJjZGVmZ2g$YQ"
				want = Invalid
			}
			svc, e := New(cfg)
			if e != nil {
				t.Fatal(e)
			}
			for _, dry := range []bool{true, false} {
				if kind == "changed-role" && dry {
					continue
				}
				result, e := svc.Run(c, batch, dry)
				if want == Failed {
					if !errors.Is(e, context.Canceled) || len(result) != 1 || result[0].Status != Failed {
						t.Errorf("lost lookup failure dry=%v: %+v %v", dry, result, e)
					}
					continue
				}
				if e != nil || len(result) == 0 || result[len(result)-1].Status != want {
					t.Errorf("dry=%v: %+v %v", dry, result, e)
				}
			}
			if _, e = cfg.Accounts.GetAccount(c, "t", "reused"); !errors.Is(e, id.ErrNotFound) {
				t.Error("unsafe account committed")
			}
		})
	}
}
