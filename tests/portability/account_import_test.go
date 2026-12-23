package portability_test

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"testing"

	imp "github.com/pangolin-framework/pangolin/modules/accountimport"
	"github.com/pangolin-framework/pangolin/modules/apikey"
	id "github.com/pangolin-framework/pangolin/modules/identity"
	"github.com/pangolin-framework/pangolin/modules/pubkeyauth"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	sec "github.com/pangolin-framework/pangolin/security/identity"
	"github.com/pangolin-framework/pangolin/security/policy"
	"github.com/pangolin-framework/pangolin/security/scope"
)

// Force a real unique violation after the account, assignment and key have
// been written. This exercises rollback-only handling on each SQL engine.
type duplicateKeyStore struct{ apikey.Store }

func (s duplicateKeyStore) Create(ctx context.Context, k apikey.APIKey) error {
	if err := s.Store.Create(ctx, k); err != nil {
		return err
	}
	return s.Store.Create(ctx, k)
}

type allowImport bool

func (a allowImport) Authorize(_ context.Context, permission string) error {
	if !a || permission != imp.PermissionImport {
		return scope.ErrDenied
	}
	return nil
}

func testAccountImport(t *testing.T, c context.Context, m uow.UnitOfWorkManager, reg *policy.Registry, roles policy.GrantStore, accounts id.Store, login *id.Service, keys apikey.Store, verify *apikey.Service, devices pubkeyauth.Store, challenge *pubkeyauth.Service) {
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	b, _ := scope.Current(c)
	cfg := imp.Config{Manager: m, Registry: reg, Roles: roles, Accounts: accounts, Keys: keys, Devices: devices, Authorizer: allowImport(false), Uniqueness: id.UniquenessPerTenant}
	const password = "Old-password123!"
	phc, e := id.HashPassword(password, id.PasswordParams{MemoryKiB: 8192, Iterations: 1, Parallelism: 1})
	must(e)
	const secret = "legacy-api-credential-for-portability-only"
	pub, priv, e := ed25519.GenerateKey(rand.Reader)
	must(e)
	first := imp.Account{ID: "legacy-a", Username: "LegacyAlice", Email: "legacy-a@example.com", PasswordPHC: phc, RoleIDs: []string{"legacy-role"}, Grants: []imp.Grant{{Permission: "books.write", Decision: policy.Allow}},
		Keys:    []imp.APIKey{{ID: "legacy-key", Name: "legacy", SHA256: apikey.HashSecret(secret), Mode: apikey.AuthorityModeIndependentService, Permissions: []string{"books.read"}}},
		Devices: []imp.Device{{ID: "legacy-device", Label: "tablet", PublicKey: pub}}}
	batch := imp.Batch{Roles: []imp.Role{{ID: "legacy-role", Name: "ImportedReader", Grants: []imp.Grant{{Permission: "books.read", Decision: policy.Allow}}}}, Accounts: []imp.Account{
		first,
		{ID: "legacy-b", Username: "legacyalice", Email: "legacy-b@example.com", PasswordPHC: phc, Keys: []imp.APIKey{{ID: "wrong-owner", Name: "wrong", Mode: apikey.AuthorityModeIndependentService, SHA256: apikey.HashSecret("not-created"), Permissions: []string{"books.read"}}}},
		{ID: "legacy-c", Username: "legacy-c", Email: "legacy-c@example.com", PasswordPHC: phc},
		{ID: "legacy-d", Username: "legacy-d", Email: "legacy-d@example.com", PasswordPHC: "unsupported"},
	}}
	denied, e := imp.New(cfg)
	must(e)
	if _, e = denied.Run(c, batch, true); !errors.Is(e, scope.ErrDenied) {
		t.Fatal(e)
	}
	cfg.Authorizer = allowImport(true)
	s, e := imp.New(cfg)
	must(e)
	for _, dry := range []bool{true, false} {
		report, e := s.Run(c, batch, dry)
		must(e)
		want := imp.Imported
		if dry {
			want = imp.Ready
		}
		if len(report) != 5 || report[0].Status != want || report[1].Status != want || report[2].Status != imp.Conflict || report[3].Status != want || report[4].Status != imp.Invalid {
			t.Fatalf("report %+v", report)
		}
		if dry {
			if _, e = accounts.GetAccount(c, b.Ref.TenantID, first.ID); !errors.Is(e, id.ErrNotFound) {
				t.Fatal("dry run wrote", e)
			}
			if _, e = roles.GetRole(c, b.Ref, "legacy-role"); !errors.Is(e, policy.ErrNotFound) {
				t.Fatal(e)
			}
		}
	}
	report, e := s.Run(c, batch, false)
	must(e)
	if report[1].Status != imp.Exists || report[3].Status != imp.Exists || report[2].Status != imp.Conflict {
		t.Fatal(report)
	}
	if _, e = keys.Get(c, b.Ref, "wrong-owner"); !errors.Is(e, apikey.ErrNotFound) {
		t.Fatal("orphan", e)
	}
	// Stale credentials alone must block principal ID reuse on every engine.
	saved, err := accounts.GetAccount(c, b.Ref.TenantID, first.ID)
	must(err)
	now := saved.CreatedAt
	stale := scope.PrincipalRef{Kind: sec.PrincipalUser, ID: "stale-api"}
	must(keys.Create(c, apikey.APIKey{ID: "stale-key", Scope: b.Ref, Name: "stale", SecretHash: apikey.HashSecret("stale-secret"), Creator: stale, AuthorityMode: apikey.AuthorityModeCreatorBound, Permissions: []string{"books.read"}, CreatedAt: now, UpdatedAt: now}))
	stale.ID = "stale-device"
	other, _, err := ed25519.GenerateKey(rand.Reader)
	must(err)
	must(devices.CreateKey(c, pubkeyauth.Key{ID: "stale-device-key", Scope: b.Ref, Owner: stale, Label: "stale", PublicKey: other, Fingerprint: pubkeyauth.PublicKeyFingerprint(other), CreatedAt: now, UpdatedAt: now}))
	for _, owner := range []string{"stale-api", "stale-device"} {
		for _, dry := range []bool{true, false} {
			result, err := s.Run(c, imp.Batch{Accounts: []imp.Account{{ID: owner, Username: owner, Email: owner + "@example.com", PasswordPHC: phc}}}, dry)
			must(err)
			if len(result) != 1 || result[0].Status != imp.Conflict {
				t.Fatalf("reused %s dry=%v: %+v", owner, dry, result)
			}
			if _, err = accounts.GetAccount(c, b.Ref.TenantID, owner); !errors.Is(err, id.ErrNotFound) {
				t.Fatal("stale credential reclaimed", err)
			}
		}
	}
	must(roles.SetGrant(c, policy.Grant{Scope: b.Ref, Provider: policy.ProviderRole, ProviderKey: "stale-role", Permission: "books.write", Decision: policy.Allow}))
	for _, dry := range []bool{true, false} {
		result, err := s.Run(c, imp.Batch{Roles: []imp.Role{{ID: "stale-role", Name: "OldRole"}}}, dry)
		must(err)
		if len(result) != 1 || result[0].Status != imp.Conflict || result[0].Field != "role_grants" {
			t.Fatalf("role inherited stale grants: %+v", result)
		}
		if _, err = roles.GetRole(c, b.Ref, "stale-role"); !errors.Is(err, policy.ErrNotFound) {
			t.Fatal("stale role created", err)
		}
	}
	cfg.Keys = duplicateKeyStore{keys}
	racing, e := imp.New(cfg)
	must(e)
	duplicate := imp.Account{ID: "racing", Username: "racing", Email: "race@example.com", PasswordPHC: phc, RoleIDs: first.RoleIDs, Grants: first.Grants, Keys: []imp.APIKey{{ID: "racing-key", Name: "racing", SHA256: apikey.HashSecret("duplicate-test"), Mode: apikey.AuthorityModeIndependentService, Permissions: []string{"books.read"}}}}
	following := imp.Account{ID: "following", Username: "following", Email: "following@example.com", PasswordPHC: phc}
	report, e = racing.Run(c, imp.Batch{Roles: batch.Roles, Accounts: []imp.Account{duplicate, following}}, false)
	must(e)
	if len(report) != 3 || report[1].Status != imp.Conflict || report[1].Field != "unique_constraint" || report[2].Status != imp.Imported {
		t.Fatal(report)
	}
	if _, e = accounts.GetAccount(c, b.Ref.TenantID, duplicate.ID); !errors.Is(e, id.ErrNotFound) {
		t.Fatal("partial account", e)
	}
	if _, e = keys.Get(c, b.Ref, "racing-key"); !errors.Is(e, apikey.ErrNotFound) {
		t.Fatal("partial key", e)
	}
	orphan := scope.PrincipalRef{Kind: "user", ID: duplicate.ID}
	ids, e := roles.PrincipalRoleIDs(c, b.Ref, orphan)
	must(e)
	gs, e := roles.ListGrants(c, b.Ref, policy.ProviderUser, policy.PrincipalKey(orphan))
	must(e)
	if len(ids) != 0 || len(gs) != 0 {
		t.Fatal("partial assignments or grants")
	}
	_, e = accounts.GetAccount(c, b.Ref.TenantID, following.ID)
	must(e)
	tokens, e := login.Login(c, id.LoginRequest{TenantID: b.Ref.TenantID, Identifier: first.Username, Password: password})
	must(e)
	if tokens.Account.ID != first.ID {
		t.Fatal(tokens.Account.ID)
	}
	user := scope.PrincipalRef{Kind: "user", ID: first.ID}
	ga := &policy.GrantAuthorizer{Registry: reg, Store: roles}
	for _, p := range []string{"books.read", "books.write"} {
		must(ga.AuthorizePrincipal(c, b.Ref, user, p))
	}
	v, e := verify.Verify(c, sec.Credential{Kind: sec.APIKeyKind, Value: secret})
	must(e)
	if v.Principal.ID != "apikey:legacy-key" {
		t.Fatal(v.Principal)
	}
	ch, e := challenge.IssueChallenge(c, "legacy-device")
	must(e)
	sig, e := challenge.Protocol().SignChallenge("legacy-device", ch.Challenge, priv)
	must(e)
	_, result, e := challenge.VerifyChallenge(c, "legacy-device", ch.Challenge, sig)
	must(e)
	if result.Principal != user {
		t.Fatal(result.Principal)
	}
	if _, _, e = challenge.VerifyChallenge(c, "legacy-device", ch.Challenge, sig); e == nil {
		t.Fatal("replay")
	}
}
