package scim_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/modules/identity"
	"github.com/pangolin-framework/pangolin/modules/scim"
	"github.com/pangolin-framework/pangolin/persistence/sqlite"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	secid "github.com/pangolin-framework/pangolin/security/identity"
	"github.com/pangolin-framework/pangolin/security/keyring"
	"github.com/pangolin-framework/pangolin/security/policy"
	"github.com/pangolin-framework/pangolin/security/scope"
)

type stubKeyRevoker struct {
	mu      sync.Mutex
	revoked map[string]int
}

func (s *stubKeyRevoker) RevokeCreatorBoundByUser(_ context.Context, tenantID, userID, _ string) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.revoked == nil {
		s.revoked = map[string]int{}
	}
	s.revoked[tenantID+":"+userID]++
	return 1, nil
}

type stubOIDCRevoker struct {
	mu      sync.Mutex
	revoked map[string]int
}

func (s *stubOIDCRevoker) RevokeSubjectGrants(_ context.Context, subject, _ string) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.revoked == nil {
		s.revoked = map[string]int{}
	}
	s.revoked[subject]++
	return 2, nil
}

func bindTenant(t testing.TB, tenant string) context.Context {
	t.Helper()
	idFn := func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{Kind: "service", ID: "scim-sync"}, tenant, true
	}
	reg, err := scope.NewRegistry(idFn, scope.TenantScopeProvider{Identity: idFn})
	if err != nil {
		t.Fatal(err)
	}
	ctx, err := reg.Bind(context.Background(), scope.ScopeRef{TenantID: tenant, Kind: "tenant", ID: tenant})
	if err != nil {
		t.Fatal(err)
	}
	return ctx
}

func newSCIMTestEnv(t testing.TB) (context.Context, *scim.Service, *identity.Service, *policy.MemoryGrantStore, *stubKeyRevoker, *stubOIDCRevoker, *clock.Fake) {
	t.Helper()
	clk := clock.NewFake(time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC))
	ms, err := keyring.NewMemoryStore()
	if err != nil {
		t.Fatal(err)
	}
	kr, err := keyring.NewManager(ms, keyring.WithClock(clk), keyring.WithAutoInit(map[string]keyring.Algorithm{
		keyring.PurposeJWTSigning:         keyring.AlgHS256,
		keyring.PurposeSettingsEncryption: keyring.AlgAES256GCM,
	}))
	if err != nil {
		t.Fatal(err)
	}
	idSvc, err := identity.NewService(identity.Config{
		Store: identity.NewMemoryStore(), KeyRing: kr,
		Issuer: "https://id.test", Audience: "https://api.test", Clock: clk,
	})
	if err != nil {
		t.Fatal(err)
	}
	grants := policy.NewMemoryGrantStore(policy.WithGrantStoreClock(clk))
	keyRev := &stubKeyRevoker{}
	oidcRev := &stubOIDCRevoker{}
	svc, err := scim.NewService(scim.Config{
		ProviderID:  "entra",
		Store:       scim.NewMemoryStore(),
		Identity:    idSvc,
		Grants:      grants,
		APIKeys:     keyRev,
		OIDCRevoker: oidcRev,
		Clock:       clk,
		BaseURL:     "https://api.test/scim/v2",
		RoleMapper: func(g scim.GroupResource) []string {
			if g.DisplayName == "Engineering" {
				return []string{"r_eng"}
			}
			if g.DisplayName == "Finance" {
				return []string{"r_fin"}
			}
			return nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	return bindTenant(t, "t-1"), svc, idSvc, grants, keyRev, oidcRev, clk
}

func TestSCIMEntraAndOktaPatchQuirksAndDiscovery(t *testing.T) {
	ctx, svc, _, grants, _, _, _ := newSCIMTestEnv(t)
	tenantScope := scope.ScopeRef{TenantID: "t-1", Kind: "tenant", ID: "t-1"}
	if _, err := grants.CreateRole(ctx, policy.Role{Scope: tenantScope, ID: "r_eng", Name: "r_eng"}); err != nil {
		t.Fatal(err)
	}
	if !svc.ServiceProviderConfig().Patch.Supported || len(svc.ResourceTypes()) != 2 || len(svc.Schemas()) != 3 {
		t.Fatalf("unexpected discovery documents")
	}
	u, err := svc.CreateUser(ctx, scim.UserResource{
		UserName:    "alice@corp.example",
		DisplayName: "Alice",
		Emails:      []scim.EmailValue{{Value: "alice@corp.example", Type: "work", Primary: true}},
	})
	if err != nil {
		t.Fatal(err)
	}
	// Entra ID quirks: capitalized op, string bool "False", path-less enterprise URN map, filtered email path.
	patched, err := svc.PatchUser(ctx, u.ID, []scim.PatchOperation{
		{Op: "Replace", Value: map[string]any{
			"active": "False",
			scim.SchemaEnterpriseUser + ":department":     "Platform",
			scim.SchemaEnterpriseUser + ":employeeNumber": "E-1042",
			scim.SchemaEnterpriseUser + ":manager.value":  "mgr-9",
			"name.givenName": "Alicia",
		}},
		{Op: "Add", Path: `emails[type eq "work"].value`, Value: "alicia@corp.example"},
	})
	if err != nil {
		t.Fatalf("PatchUser Entra quirks: %v", err)
	}
	if patched.IsActive() || patched.EnterpriseUser == nil || patched.EnterpriseUser.Department != "Platform" ||
		patched.EnterpriseUser.EmployeeNumber != "E-1042" || patched.EnterpriseUser.Manager.Value != "mgr-9" ||
		patched.Name.GivenName != "Alicia" || patched.PrimaryEmail() != "alicia@corp.example" {
		t.Fatalf("unexpected patched user: %+v", patched)
	}
	// Reactivate with "True" string bool.
	react, err := svc.PatchUser(ctx, u.ID, []scim.PatchOperation{
		{Op: "Replace", Path: "active", Value: "True"},
	})
	if err != nil || !react.IsActive() {
		t.Fatalf("reactivate failed: %+v %v", react, err)
	}
	// Immutable id mutation MUST fail with ErrMutability.
	if _, err := svc.PatchUser(ctx, u.ID, []scim.PatchOperation{{Op: "replace", Path: "id", Value: "evil"}}); !errors.Is(err, scim.ErrMutability) {
		t.Fatalf("id mutate err = %v, want ErrMutability", err)
	}
	// Group PATCH with members[value eq "..."].
	g, err := svc.CreateGroup(ctx, scim.GroupResource{DisplayName: "Engineering"})
	if err != nil {
		t.Fatal(err)
	}
	g2, err := svc.PatchGroup(ctx, g.ID, []scim.PatchOperation{
		{Op: "Add", Path: "members", Value: []any{map[string]any{"value": u.ID, "display": "Alice"}}},
	})
	if err != nil || len(g2.Members) != 1 {
		t.Fatalf("group add member: %+v %v", g2, err)
	}
	g3, err := svc.PatchGroup(ctx, g.ID, []scim.PatchOperation{
		{Op: "Remove", Path: fmt.Sprintf(`members[value eq "%s"]`, u.ID)},
	})
	if err != nil || len(g3.Members) != 0 {
		t.Fatalf("group remove filtered member: %+v %v", g3, err)
	}
}

func TestSCIMImmediateDeprovisionRevokesAllAndFilterAllowlist(t *testing.T) {
	ctx, svc, idSvc, grants, keyRev, oidcRev, _ := newSCIMTestEnv(t)
	tenantScope := scope.ScopeRef{TenantID: "t-1", Kind: "tenant", ID: "t-1"}
	u, err := svc.CreateUser(ctx, scim.UserResource{
		UserName:    "bob@corp.example",
		DisplayName: "Bob",
		Emails:      []scim.EmailValue{{Value: "bob@corp.example", Type: "work", Primary: true}},
	})
	if err != nil {
		t.Fatal(err)
	}
	principal := scope.PrincipalRef{Kind: "user", ID: u.AccountID}
	// Seed manual and oidc:okta roles that SCIM MUST NEVER touch!
	for _, rID := range []string{"r_manual", "r_okta", "r_eng"} {
		if _, err := grants.CreateRole(ctx, policy.Role{Scope: tenantScope, ID: rID, Name: rID}); err != nil {
			t.Fatal(err)
		}
	}
	if err := grants.AssignRole(ctx, policy.RoleAssignment{Scope: tenantScope, Principal: principal, RoleID: "r_manual", Origin: policy.OriginManual}); err != nil {
		t.Fatal(err)
	}
	if err := grants.AssignRole(ctx, policy.RoleAssignment{Scope: tenantScope, Principal: principal, RoleID: "r_okta", Origin: "oidc:okta"}); err != nil {
		t.Fatal(err)
	}
	// Add Bob to SCIM Engineering group -> assigns r_eng under origin "scim:entra".
	if _, err := svc.CreateGroup(ctx, scim.GroupResource{
		DisplayName: "Engineering",
		Members:     []scim.GroupMember{{Value: u.ID}},
	}); err != nil {
		t.Fatal(err)
	}
	// Mint active session + access JWT for Bob.
	tokens, err := idSvc.IssueTokensForPasskeyLogin(ctx, "t-1", u.AccountID, []string{"webauthn"}, true, "", "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := idSvc.AccessTokenVerifier().Verify(ctx, secid.Credential{Kind: secid.BearerKind, Value: tokens.AccessToken}); err != nil {
		t.Fatalf("expected valid token before deprovision: %v", err)
	}
	// Deprovision via PATCH active=false (capitalized "Replace" + string "False").
	if _, err := svc.PatchUser(ctx, u.ID, []scim.PatchOperation{{Op: "Replace", Path: "active", Value: "False"}}); err != nil {
		t.Fatalf("deprovision PatchUser: %v", err)
	}
	// 1. Access JWT MUST fail immediately (Revision bumped + session revoked).
	if _, err := idSvc.AccessTokenVerifier().Verify(ctx, secid.Credential{Kind: secid.BearerKind, Value: tokens.AccessToken}); err == nil {
		t.Fatalf("expected access JWT rejected immediately after SCIM deprovision")
	}
	// 2. Refresh token MUST fail immediately.
	if _, err := idSvc.Refresh(ctx, tokens.RefreshToken, ""); err == nil {
		t.Fatalf("expected refresh token rejected immediately after SCIM deprovision")
	}
	// 3. Creator-bound API keys and OIDC grants MUST be revoked.
	if keyRev.revoked["t-1:"+u.AccountID] != 1 {
		t.Fatalf("APIKeys revoke count = %d, want 1", keyRev.revoked["t-1:"+u.AccountID])
	}
	if oidcRev.revoked[u.AccountID] != 1 {
		t.Fatalf("OIDC revoke count = %d, want 1", oidcRev.revoked[u.AccountID])
	}
	// 4. SCIM-origin role cleared, manual & oidc:okta roles preserved!
	roles, err := grants.PrincipalRoleIDs(ctx, tenantScope, principal)
	if err != nil {
		t.Fatal(err)
	}
	rawRoles, _ := json.Marshal(roles)
	for _, want := range []string{"r_manual", "r_okta"} {
		if !strings.Contains(string(rawRoles), want) {
			t.Fatalf("non-SCIM role %s lost: %s", want, rawRoles)
		}
	}
	if strings.Contains(string(rawRoles), "r_eng") {
		t.Fatalf("SCIM role r_eng was NOT revoked: %s", rawRoles)
	}
	// 5. Filter allowlist & depth/length enforcement.
	for _, bad := range []string{
		`password eq "secret"`,
		`meta.created gt "2026-01-01"`,
		strings.Repeat("(", 12) + `userName eq "a"` + strings.Repeat(")", 12),
		strings.Repeat("a", scim.MaxFilterLength+5),
	} {
		if _, err := scim.ParseFilter("User", bad); !errors.Is(err, scim.ErrInvalidFilter) {
			t.Fatalf("filter %q expected ErrInvalidFilter, got %v", bad[:min(len(bad), 40)], err)
		}
	}
	// Case-insensitive operator works.
	res, err := svc.ListUsers(ctx, `userName EQ "bob@corp.example" AND active eq false`, 1, 10)
	if err != nil || res.TotalResults != 1 {
		t.Fatalf("ListUsers CI filter = (%+v, %v)", res, err)
	}
}

func TestSCIMConcurrentDeprovisionAndRoleSyncIsolation(t *testing.T) {
	ctx, svc, _, grants, _, _, _ := newSCIMTestEnv(t)
	tenantScope := scope.ScopeRef{TenantID: "t-1", Kind: "tenant", ID: "t-1"}
	for _, rID := range []string{"r_manual", "r_eng", "r_fin"} {
		_, _ = grants.CreateRole(ctx, policy.Role{Scope: tenantScope, ID: rID, Name: rID})
	}
	const n = 8
	users := make([]scim.UserResource, n)
	for i := range n {
		u, err := svc.CreateUser(ctx, scim.UserResource{
			UserName: fmt.Sprintf("u%d@corp.example", i),
			Emails:   []scim.EmailValue{{Value: fmt.Sprintf("u%d@corp.example", i), Primary: true}},
		})
		if err != nil {
			t.Fatal(err)
		}
		users[i] = u
		_ = grants.AssignRole(ctx, policy.RoleAssignment{
			Scope: tenantScope, Principal: scope.PrincipalRef{Kind: "user", ID: u.AccountID},
			RoleID: "r_manual", Origin: policy.OriginManual,
		})
	}
	var members []scim.GroupMember
	for _, u := range users {
		members = append(members, scim.GroupMember{Value: u.ID})
	}
	if _, err := svc.CreateGroup(ctx, scim.GroupResource{DisplayName: "Engineering", Members: members}); err != nil {
		t.Fatal(err)
	}
	start := make(chan struct{})
	var wg sync.WaitGroup
	errs := make(chan error, n)
	for _, u := range users {
		wg.Add(1)
		go func(id string) {
			defer wg.Done()
			<-start
			if err := svc.DeleteUser(ctx, id); err != nil {
				errs <- err
			}
		}(u.ID)
	}
	close(start)
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("concurrent DeleteUser failed: %v", err)
	}
	for _, u := range users {
		roles, _ := grants.PrincipalRoleIDs(ctx, tenantScope, scope.PrincipalRef{Kind: "user", ID: u.AccountID})
		if len(roles) != 1 || roles[0] != "r_manual" {
			t.Fatalf("user %s roles = %v, want [r_manual]", u.ID, roles)
		}
	}
}

func FuzzSCIMFilterAndPatchDecode(f *testing.F) {
	f.Add(`userName eq "alice@corp.com" and active eq true`)
	f.Add(`(emails.value co "corp") or not (displayName sw "A")`)
	f.Add(`[{"op":"Replace","path":"active","value":"False"}]`)
	f.Fuzz(func(_ *testing.T, raw string) {
		_, _ = scim.ParseFilter("User", raw)
		_, _ = scim.ParseFilter("Group", raw)
		var ops []scim.PatchOperation
		if json.Unmarshal([]byte(raw), &ops) == nil {
			u := scim.UserResource{UserName: "seed"}
			_ = scim.ApplyUserPatch(&u, ops)
			g := scim.GroupResource{DisplayName: "seed"}
			_ = scim.ApplyGroupPatch(&g, ops)
		}
	})
}

func BenchmarkSCIMFilterParse(b *testing.B) {
	const expr = `userName eq "alice@corp.example" and (active eq true or emails.value ew "@corp.example")`
	b.ResetTimer()
	for range b.N {
		if _, err := scim.ParseFilter("User", expr); err != nil {
			b.Fatal(err)
		}
	}
}

func TestSCIMProvisioningWithSelfServiceRequireApprovalAndPendingGuard(t *testing.T) {
	clk := clock.NewFake(time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC))
	ms, err := keyring.NewMemoryStore()
	if err != nil {
		t.Fatal(err)
	}
	kr, err := keyring.NewManager(ms, keyring.WithClock(clk), keyring.WithAutoInit(map[string]keyring.Algorithm{
		keyring.PurposeJWTSigning:         keyring.AlgHS256,
		keyring.PurposeSettingsEncryption: keyring.AlgAES256GCM,
	}))
	if err != nil {
		t.Fatal(err)
	}
	idSvc, err := identity.NewService(identity.Config{
		Store:           identity.NewMemoryStore(),
		KeyRing:         kr,
		Issuer:          "https://id.test",
		Audience:        "https://api.test",
		Clock:           clk,
		RequireApproval: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	scimStore := scim.NewMemoryStore()
	svc, err := scim.NewService(scim.Config{
		ProviderID: "entra",
		Store:      scimStore,
		Identity:   idSvc,
		Clock:      clk,
		BaseURL:    "https://api.test/scim/v2",
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx := bindTenant(t, "t-1")

	// SCIM-created active user must bypass self-service approval and land in StateActive.
	u, err := svc.CreateUser(ctx, scim.UserResource{
		UserName:    "scim-active@corp.example",
		DisplayName: "SCIM Active",
		Emails:      []scim.EmailValue{{Value: "scim-active@corp.example", Type: "work", Primary: true}},
	})
	if err != nil {
		t.Fatalf("SCIM CreateUser with RequireApproval=true: %v", err)
	}
	if err := idSvc.CheckAccountActive(ctx, "t-1", u.AccountID); err != nil {
		t.Fatalf("SCIM-created user must be active: %v", err)
	}
	if _, err := svc.PatchUser(ctx, u.ID, []scim.PatchOperation{{Op: "replace", Path: "active", Value: false}}); err != nil {
		t.Fatalf("SCIM suspend: %v", err)
	}
	if _, err := svc.PatchUser(ctx, u.ID, []scim.PatchOperation{{Op: "replace", Path: "active", Value: true}}); err != nil {
		t.Fatalf("SCIM reactivate suspended: %v", err)
	}

	// Self-service pending or rejected account linked to a SCIM user must NOT be bypassed by PATCH active=true.
	pendingAcc, err := idSvc.Register(ctx, identity.RegisterRequest{
		TenantID: "t-1", Email: "pending@corp.example", Username: "pending", Password: "StrongPassword!123",
	})
	if err != nil {
		t.Fatal(err)
	}
	inactive := false
	if err := scimStore.CreateUser(ctx, scim.UserResource{
		ID: "scim-pend", TenantID: "t-1", AccountID: pendingAcc.ID,
		UserName: "pending@corp.example", Active: &inactive, Version: 1,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.PatchUser(ctx, "scim-pend", []scim.PatchOperation{{Op: "replace", Path: "active", Value: true}}); !errors.Is(err, scim.ErrInvalid) {
		t.Fatalf("reactivating pending account = %v, want ErrInvalid", err)
	}
}

type readUOWSpySCIMStore struct {
	scim.Store
	mu     sync.Mutex
	calls  []readUOWObs
}

type readUOWObs struct {
	op    string
	inUOW bool
	mode  uow.AccessMode
	id    string
}

func (s *readUOWSpySCIMStore) record(ctx context.Context, op string) {
	sc, ok := uow.Current(ctx)
	var obs readUOWObs
	obs.op = op
	obs.inUOW = ok
	if ok {
		obs.mode = sc.Options().Mode
		obs.id = sc.ID()
	}
	s.mu.Lock()
	s.calls = append(s.calls, obs)
	s.mu.Unlock()
}

func (s *readUOWSpySCIMStore) GetUser(ctx context.Context, tenantID, id string) (scim.UserResource, bool, error) {
	s.record(ctx, "GetUser")
	return s.Store.GetUser(ctx, tenantID, id)
}

func (s *readUOWSpySCIMStore) ListUsers(ctx context.Context, tenantID string, q scim.ListQuery) ([]scim.UserResource, int, error) {
	s.record(ctx, "ListUsers")
	return s.Store.ListUsers(ctx, tenantID, q)
}

func (s *readUOWSpySCIMStore) GetGroup(ctx context.Context, tenantID, id string) (scim.GroupResource, bool, error) {
	s.record(ctx, "GetGroup")
	return s.Store.GetGroup(ctx, tenantID, id)
}

func (s *readUOWSpySCIMStore) ListGroups(ctx context.Context, tenantID string, q scim.ListQuery) ([]scim.GroupResource, int, error) {
	s.record(ctx, "ListGroups")
	return s.Store.ListGroups(ctx, tenantID, q)
}

func TestSCIMReadsEnterReadOnlyUOWWhenConfigured(t *testing.T) {
	res, err := sqlite.Open(sqlite.Config{Path: "scim_read_uow", Memory: true, MaxOpen: 4})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = res.Pool().Close() })
	mgr, err := uow.NewManager(res, uow.DefaultOptions{
		DefaultTimeout:      5 * time.Second,
		CleanupTimeout:      2 * time.Second,
		HookTimeout:         2 * time.Second,
		MaxRequiresNewDepth: 2,
		DefaultIsolation:    uow.Serializable,
	})
	if err != nil {
		t.Fatal(err)
	}
	spy := &readUOWSpySCIMStore{Store: scim.NewMemoryStore()}
	svc, err := scim.NewService(scim.Config{
		ProviderID: "entra",
		Store:      spy,
		UOW:        mgr,
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx := bindTenant(t, "t-1")
	u, err := svc.CreateUser(ctx, scim.UserResource{UserName: "alice@corp.example"})
	if err != nil {
		t.Fatal(err)
	}
	g, err := svc.CreateGroup(ctx, scim.GroupResource{DisplayName: "Eng"})
	if err != nil {
		t.Fatal(err)
	}

	spy.calls = nil
	if _, err := svc.GetUser(ctx, u.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.ListUsers(ctx, "", 1, 10); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.GetGroup(ctx, g.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.ListGroups(ctx, "", 1, 10); err != nil {
		t.Fatal(err)
	}
	if len(spy.calls) != 4 {
		t.Fatalf("got %d read calls, want 4", len(spy.calls))
	}
	for _, c := range spy.calls {
		if !c.inUOW || c.mode != uow.ReadOnly {
			t.Errorf("%s outside ReadOnly UOW: inUOW=%v mode=%v", c.op, c.inUOW, c.mode)
		}
	}

	// Inside an existing ReadOnly UOW, reuse the outer scope ID.
	spy.calls = nil
	var outerID string
	if err := mgr.Within(ctx, uow.Options{Mode: uow.ReadOnly}, func(roCtx context.Context) error {
		sc, _ := uow.Current(roCtx)
		outerID = sc.ID()
		if _, err := svc.GetUser(roCtx, u.ID); err != nil {
			return err
		}
		if _, err := svc.ListUsers(roCtx, "", 1, 10); err != nil {
			return err
		}
		if _, err := svc.GetGroup(roCtx, g.ID); err != nil {
			return err
		}
		_, err := svc.ListGroups(roCtx, "", 1, 10)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	for _, c := range spy.calls {
		if !c.inUOW || c.id != outerID {
			t.Errorf("%s did not reuse outer UOW %q: got inUOW=%v id=%q", c.op, outerID, c.inUOW, c.id)
		}
	}
}
