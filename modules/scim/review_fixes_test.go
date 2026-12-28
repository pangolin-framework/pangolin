package scim_test

import (
	"context"
	"errors"
	"io/fs"
	"strings"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/modules/identity"
	"github.com/pangolin-framework/pangolin/modules/scim"
	scimdb "github.com/pangolin-framework/pangolin/modules/scim/database"
	dbport "github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/migration"
	"github.com/pangolin-framework/pangolin/persistence/sqlite"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/security/keyring"
	"github.com/pangolin-framework/pangolin/security/scope"
)

func bindSCIMTenant(t *testing.T, tenant string) context.Context {
	t.Helper()
	idFn := func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{Kind: "service", ID: "scim"}, tenant, true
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

func TestSCIMFilterTypingAndSQLiteNormParity(t *testing.T) {
	// Invalid op/value combos rejected in both ParseFilter and CompileFilterSQL.
	for _, bad := range []string{
		`active gt true`,
		`active eq "true"`,
		`active co "t"`,
		`userName eq 123`,
		`userName eq true`,
		`userName co 123`,
		`displayName gt false`,
	} {
		if _, err := scim.ParseFilter("User", bad); !errors.Is(err, scim.ErrInvalidFilter) {
			t.Fatalf("ParseFilter(%q) err = %v, want ErrInvalidFilter", bad, err)
		}
	}
	cols := map[string]scim.FilterColumn{"active": {Column: "active"}, "userName": {Column: "user_name_norm", Lowercase: true}}
	if _, err := scim.CompileFilterSQL(&scim.FilterAttrExpr{Attr: "active", Op: "eq", Value: "true"}, cols); !errors.Is(err, scim.ErrInvalidFilter) {
		t.Fatal("CompileFilterSQL should reject string for active")
	}
	if _, err := scim.CompileFilterSQL(&scim.FilterAttrExpr{Attr: "userName", Op: "eq", Value: 123}, cols); !errors.Is(err, scim.ErrInvalidFilter) {
		t.Fatal("CompileFilterSQL should reject number for userName")
	}

	// Real SQLite *_norm case-insensitive uniqueness, filter parity, MatchLiteral, eq/ne null, Count==0.
	ctx := bindSCIMTenant(t, "t-1")
	res, err := sqlite.Open(sqlite.Config{Path: ":memory:", MaxOpen: 1})
	if err != nil {
		t.Fatal(err)
	}
	defer res.Pool().Close()
	runner, err := migration.New(res.Pool(), res.Dialect(), migration.JoinFS(map[string]fs.FS{"scim": scimdb.MigrationsFor(dbport.EngineSQLite)}), 4970005, 5000000)
	if err != nil {
		t.Fatal(err)
	}
	if err := runner.Apply(ctx, []migration.ModuleMigrations{{Module: "scim", Directory: "scim"}}); err != nil {
		t.Fatal(err)
	}
	st, err := scimdb.NewStore(res.Pool(), res.Dialect())
	if err != nil {
		t.Fatal(err)
	}
	mgr, err := uow.NewManager(res, uow.DefaultOptions{
		DefaultTimeout: 5 * time.Second, CleanupTimeout: 2 * time.Second,
		HookTimeout: 2 * time.Second, MaxRequiresNewDepth: 4, DefaultIsolation: uow.Serializable,
	})
	if err != nil {
		t.Fatal(err)
	}
	svc, err := scim.NewService(scim.Config{ProviderID: "idp", Store: st, UOW: mgr, Clock: clock.NewSentinelFake()})
	if err != nil {
		t.Fatal(err)
	}
	u1, err := svc.CreateUser(ctx, scim.UserResource{UserName: "Alice_100%_a\\b", DisplayName: "Alice Smith", Emails: []scim.EmailValue{{Value: "Alice@Corp.Test", Primary: true}}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.CreateUser(ctx, scim.UserResource{UserName: "alice_100%_a\\b"}); !errors.Is(err, scim.ErrConflict) {
		t.Fatalf("case-insensitive duplicate userName err = %v, want ErrConflict", err)
	}
	if _, err := svc.CreateUser(ctx, scim.UserResource{UserName: "Bob", DisplayName: "Bob"}); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		filter string
		want   int
	}{
		{`userName eq "ALICE_100%_A\\B"`, 1},
		{`userName co "100%_A\\B"`, 1},
		{`emails.value eq "alice@corp.test"`, 1},
		{`externalId eq null`, 2},
		{`externalId ne null`, 0},
	} {
		resp, err := svc.ListUsers(ctx, tc.filter, 1, 10)
		if err != nil || resp.TotalResults != tc.want {
			t.Fatalf("ListUsers(%q) = (%d, %v), want %d", tc.filter, resp.TotalResults, err, tc.want)
		}
	}
	// Count == 0 on Store returns total only with empty slice.
	items, total, err := st.ListUsers(ctx, "t-1", scim.ListQuery{StartIndex: 1, Count: 0})
	if err != nil || total != 2 || len(items) != 0 {
		t.Fatalf("Store.ListUsers(count=0) = (%d, %d, %v)", len(items), total, err)
	}
	g, err := svc.CreateGroup(ctx, scim.GroupResource{DisplayName: "Eng", Members: []scim.GroupMember{{Value: u1.ID}}})
	if err != nil {
		t.Fatal(err)
	}
	gItems, gTotal, err := st.ListGroups(ctx, "t-1", scim.ListQuery{StartIndex: 1, Count: 0})
	if err != nil || gTotal != 1 || len(gItems) != 0 {
		t.Fatalf("Store.ListGroups(count=0) = (%d, %d, %v)", len(gItems), gTotal, err)
	}
	// RemoveUserFromAllGroups bumps Meta.Version in DB store.
	if err := mgr.Within(ctx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(tx context.Context) error {
		return st.RemoveUserFromAllGroups(tx, "t-1", u1.ID)
	}); err != nil {
		t.Fatal(err)
	}
	gAfter, err := svc.GetGroup(ctx, g.ID)
	if err != nil || gAfter.Meta.Version != `W/"2"` {
		t.Fatalf("group Meta.Version after RemoveUserFromAllGroups = %q (%v)", gAfter.Meta.Version, err)
	}
}

func TestSCIMIdentitySyncPatchAndMemoryStore(t *testing.T) {
	ctx := bindSCIMTenant(t, "t-1")
	ks, err := keyring.NewMemoryStore()
	if err != nil {
		t.Fatal(err)
	}
	kr, err := keyring.NewManager(ks, keyring.WithAutoInit(map[string]keyring.Algorithm{keyring.PurposeJWTSigning: keyring.AlgHS256}))
	if err != nil {
		t.Fatal(err)
	}
	idSvc, err := identity.NewService(identity.Config{
		Store: identity.NewMemoryStore(), KeyRing: kr, Issuer: "https://t", Audience: "api",
		AllowOptionalEmail: true, Clock: clock.NewSentinelFake(),
	})
	if err != nil {
		t.Fatal(err)
	}
	mem := scim.NewMemoryStore()
	svc, err := scim.NewService(scim.Config{ProviderID: "idp", Store: mem, Identity: idSvc, Clock: clock.NewSentinelFake()})
	if err != nil {
		t.Fatal(err)
	}

	// Non-email userName without email leaves identity Email empty.
	u, err := svc.CreateUser(ctx, scim.UserResource{UserName: "alice", DisplayName: "Alice"})
	if err != nil {
		t.Fatal(err)
	}
	acc, err := idSvc.GetAccount(ctx, "t-1", u.AccountID)
	if err != nil || acc.Email != "" {
		t.Fatalf("expected empty email for non-email userName, got %q (%v)", acc.Email, err)
	}
	// Duplicate userName maps identity.ErrConflict -> scim.ErrConflict.
	if _, err := svc.CreateUser(ctx, scim.UserResource{UserName: "alice"}); !errors.Is(err, scim.ErrConflict) {
		t.Fatalf("expected scim.ErrConflict, got %v", err)
	}
	// PatchUser & ReplaceUser sync DisplayName and Email to identity.
	u, err = svc.PatchUser(ctx, u.ID, []scim.PatchOperation{
		{Op: "replace", Path: "displayName", Value: "Alice Two"},
		{Op: "replace", Path: "emails", Value: []any{map[string]any{"value": "alice@corp.test", "primary": true}}},
		{Op: "replace", Path: scim.SchemaEnterpriseUser + ":manager", Value: map[string]any{"VALUE": "m1", "DISPLAYNAME": "Mgr One"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	acc, err = idSvc.GetAccount(ctx, "t-1", u.AccountID)
	if err != nil || acc.DisplayName != "Alice Two" || acc.Email != "alice@corp.test" {
		t.Fatalf("identity not synced after PatchUser: %+v (%v)", acc, err)
	}
	// Replacing manager clears omitted displayName.
	if err := scim.ApplyUserPatch(&u, []scim.PatchOperation{
		{Op: "replace", Path: scim.SchemaEnterpriseUser + ":manager", Value: map[string]any{"value": "m2"}},
	}); err != nil {
		t.Fatal(err)
	}
	if u.EnterpriseUser == nil || u.EnterpriseUser.Manager == nil || u.EnterpriseUser.Manager.Value != "m2" || u.EnterpriseUser.Manager.DisplayName != "" {
		t.Fatalf("manager replace did not clear omitted displayName: %+v", u.EnterpriseUser)
	}
	// Remove email does not mutate original backing slice.
	origEmails := u.Emails
	if err := scim.ApplyUserPatch(&u, []scim.PatchOperation{{Op: "remove", Path: `emails[value eq "alice@corp.test"]`}}); err != nil {
		t.Fatal(err)
	}
	if len(origEmails) != 1 || origEmails[0].Value != "alice@corp.test" {
		t.Fatalf("backing slice mutated: %+v", origEmails)
	}
	// MemoryStore.RemoveUserFromAllGroups bumps Meta.Version.
	g, err := svc.CreateGroup(ctx, scim.GroupResource{DisplayName: "Team", Members: []scim.GroupMember{{Value: u.ID}}})
	if err != nil {
		t.Fatal(err)
	}
	if err := mem.RemoveUserFromAllGroups(ctx, "t-1", u.ID); err != nil {
		t.Fatal(err)
	}
	g2, _, err := mem.GetGroup(ctx, "t-1", g.ID)
	if err != nil || g2.Meta.Version != `W/"2"` || !strings.Contains(g2.Meta.Version, "2") {
		t.Fatalf("MemoryStore Meta.Version = %q", g2.Meta.Version)
	}
}

func TestEmailFallbackOnDisable(t *testing.T) {
	c := bindSCIMTenant(t, "t-1")
	ks, e := keyring.NewMemoryStore()
	if e != nil {
		t.Fatal(e)
	}
	kr, e := keyring.NewManager(ks, keyring.WithAutoInit(map[string]keyring.Algorithm{keyring.PurposeJWTSigning: keyring.AlgHS256}))
	if e != nil {
		t.Fatal(e)
	}
	ids, e := identity.NewService(identity.Config{Store: identity.NewMemoryStore(), KeyRing: kr, Issuer: "https://t", Audience: "api"})
	if e != nil {
		t.Fatal(e)
	}
	svc, e := scim.NewService(scim.Config{ProviderID: "p", Store: scim.NewMemoryStore(), Identity: ids})
	if e != nil {
		t.Fatal(e)
	}
	u, e := svc.CreateUser(c, scim.UserResource{UserName: "alice@example.test", Emails: []scim.EmailValue{{Value: "alice@example.test"}}})
	if e != nil {
		t.Fatal(e)
	}
	active := false
	_, err := svc.ReplaceUser(c, u.ID, scim.UserResource{UserName: u.UserName, Active: &active})
	acc, e := ids.GetAccount(c, "t-1", u.AccountID)
	if e != nil {
		t.Fatal(e)
	}
	if err != nil || acc.State != identity.StateSuspended {
		t.Fatalf("PUT active=false error=%v identity=%s", err, acc.State)
	}

	u, err = svc.PatchUser(c, u.ID, []scim.PatchOperation{{Op: "replace", Path: "active", Value: true}, {Op: "replace", Path: "emails", Value: []any{map[string]any{"value": "different@example.test"}}}})
	if err != nil {
		t.Fatal(err)
	}
	acc, e = ids.GetAccount(c, "t-1", u.AccountID)
	if e != nil || acc.State != identity.StateActive || acc.Email != "different@example.test" {
		t.Fatalf("reactivate: %v %v %s", e, acc.State, acc.Email)
	}
	_, err = svc.PatchUser(c, u.ID, []scim.PatchOperation{{Op: "remove", Path: "emails"}, {Op: "replace", Path: "active", Value: false}})
	if err != nil {
		t.Fatal(err)
	}
	acc, e = ids.GetAccount(c, "t-1", u.AccountID)
	if e != nil || acc.State != identity.StateSuspended || acc.Email != u.UserName {
		t.Fatalf("remove: %v %v %s", e, acc.State, acc.Email)
	}

	plain, err := svc.CreateUser(c, scim.UserResource{UserName: "plain", Emails: []scim.EmailValue{{Value: "plain@example.test"}}})
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		disabled, err := svc.ReplaceUser(c, plain.ID, scim.UserResource{UserName: plain.UserName, Active: &active})
		if err != nil || disabled.IsActive() || disabled.PrimaryEmail() != "plain@example.test" {
			t.Fatalf("disable non-email username: %+v %v", disabled, err)
		}
	}
	acc, err = ids.GetAccount(c, "t-1", plain.AccountID)
	if err != nil || acc.State != identity.StateSuspended || acc.Email != "plain@example.test" {
		t.Fatalf("identity state %v email %q err %v", acc.State, acc.Email, err)
	}
}

func TestConditionalMutationIsolation(t *testing.T) {
	ctx := bindSCIMTenant(t, "t-1")
	st := scim.NewMemoryStore()
	svc, err := scim.NewService(scim.Config{ProviderID: "p", Store: st})
	if err != nil {
		t.Fatal(err)
	}
	u, err := svc.CreateUser(ctx, scim.UserResource{UserName: "alice"})
	if err != nil {
		t.Fatal(err)
	}
	g, err := svc.CreateGroup(ctx, scim.GroupResource{DisplayName: "dev", Members: []scim.GroupMember{{Value: u.ID}}})
	if err != nil {
		t.Fatal(err)
	}
	stale := svc.WithIfMatch(`W/"7",W/"8"`)
	ops := []scim.PatchOperation{{Op: "replace", Path: "displayName", Value: "new"}}
	check := func(err error) {
		t.Helper()
		if !errors.Is(err, scim.ErrPreconditionFailed) {
			t.Fatalf("expected precondition failure, got %v", err)
		}
	}
	_, err = stale.ReplaceUser(ctx, u.ID, u)
	check(err)
	_, err = stale.PatchUser(ctx, u.ID, ops)
	check(err)
	_, err = stale.ReplaceGroup(ctx, g.ID, g)
	check(err)
	_, err = stale.PatchGroup(ctx, g.ID, ops)
	check(err)
	check(stale.DeleteGroup(ctx, g.ID))
	check(stale.DeleteUser(ctx, u.ID))
	check(svc.WithIfMatch("*").DeleteGroup(ctx, "missing"))
	valid := svc.WithIfMatch(` W/"9", W/"1" `)
	updated, err := valid.PatchGroup(ctx, g.ID, ops)
	if err != nil || updated.Version != 2 {
		t.Fatalf("conditional group patch: %+v %v", updated, err)
	}
	if err := st.DeleteGroup(ctx, "t-1", g.ID, g.Version); !errors.Is(err, scim.ErrVersionConflict) {
		t.Fatal(err)
	}
	sentinel := errors.New("revoke")
	err = st.DeleteUser(ctx, "t-1", u.ID, u.Version, func() error {
		if _, e := valid.PatchUser(ctx, u.ID, ops); !errors.Is(e, scim.ErrPreconditionFailed) {
			t.Fatalf("update during delete: %v", e)
		}
		check(valid.DeleteUser(ctx, u.ID))
		return sentinel
	})
	if !errors.Is(err, sentinel) {
		t.Fatal(err)
	}
	if err := valid.DeleteUser(ctx, u.ID); err != nil {
		t.Fatal(err)
	}
	check(valid.DeleteUser(ctx, u.ID))
	if err := svc.DeleteGroup(ctx, g.ID); err != nil {
		t.Fatal(err)
	}
}

func TestRenameAndDisableWithImplicitEmail(t *testing.T) {
	for _, method := range []string{"PUT", "PATCH", "pathless"} {
		t.Run(method, func(t *testing.T) {
			c := bindSCIMTenant(t, "t-1")
			ks, err := keyring.NewMemoryStore()
			if err != nil {
				t.Fatal(err)
			}
			kr, err := keyring.NewManager(ks, keyring.WithAutoInit(map[string]keyring.Algorithm{keyring.PurposeJWTSigning: keyring.AlgHS256}))
			if err != nil {
				t.Fatal(err)
			}
			ids, err := identity.NewService(identity.Config{Store: identity.NewMemoryStore(), KeyRing: kr, Issuer: "https://t", Audience: "api"})
			if err != nil {
				t.Fatal(err)
			}
			svc, err := scim.NewService(scim.Config{ProviderID: "p", Store: scim.NewMemoryStore(), Identity: ids})
			if err != nil {
				t.Fatal(err)
			}
			const email = "alice@example.test"
			req := scim.UserResource{UserName: email}
			if method == "pathless" {
				req.Emails = []scim.EmailValue{}
			}
			u, err := svc.CreateUser(c, req)
			if err != nil {
				t.Fatal(err)
			}
			tok, err := ids.IssueTokensForPasskeyLogin(c, "t-1", u.AccountID, nil, true, "", "")
			if err != nil {
				t.Fatal(err)
			}
			change := func(name string, active bool) {
				t.Helper()
				old := u
				writer := svc.WithIfMatch(old.Meta.Version)
				switch method {
				case "PUT":
					u, err = writer.ReplaceUser(c, old.ID, scim.UserResource{UserName: name, Active: &active})
				case "PATCH":
					u, err = writer.PatchUser(c, old.ID, []scim.PatchOperation{{Op: "replace", Path: "active", Value: active}, {Op: "replace", Path: "userName", Value: name}})
				case "pathless":
					u, err = writer.PatchUser(c, old.ID, []scim.PatchOperation{{Op: "replace", Value: map[string]any{"userName": name, "active": active}}})
				}
				if err != nil {
					t.Fatal(err)
				}
				if u.Version != old.Version+1 || u.UserName != name || u.IsActive() != active || u.AccountID != old.AccountID {
					t.Fatalf("unexpected user: %+v", u)
				}
				if name == "alice" && u.PrimaryEmail() != email {
					t.Fatalf("lost derived email: %+v", u.Emails)
				}
				acc, e := ids.GetAccount(c, "t-1", u.AccountID)
				if e != nil || acc.Email != email || active && acc.State != identity.StateActive || !active && acc.State != identity.StateSuspended {
					t.Fatalf("identity: %s %s %v", acc.Email, acc.State, e)
				}
				if _, _, e := ids.VerifySession(c, tok.SessionToken); e == nil {
					t.Fatal("revoked session restored")
				}
				if _, e := writer.PatchUser(c, u.ID, []scim.PatchOperation{{Op: "replace", Path: "active", Value: !active}}); !errors.Is(e, scim.ErrPreconditionFailed) {
					t.Fatalf("stale retry: %v", e)
				}
			}
			change("alice", false)
			change("alice", false)
			change("alice", true)
			change("alice", true)
			change(email, true)
			// An explicit replacement wins over the old implicit address.
			off := false
			u, err = svc.ReplaceUser(c, u.ID, scim.UserResource{UserName: "alice", Active: &off, Emails: []scim.EmailValue{{Value: "other@example.test"}}})
			if err != nil {
				t.Fatal(err)
			}
			acc, err := ids.GetAccount(c, "t-1", u.AccountID)
			if err != nil || acc.Email != "other@example.test" || acc.State != identity.StateSuspended {
				t.Fatalf("explicit replacement: %s %s %v", acc.Email, acc.State, err)
			}
			// A rename-and-disable racing a profile update must not execute
			// the losing writer's identity or session side effects.
			u, err = svc.ReplaceUser(c, u.ID, scim.UserResource{UserName: email})
			if err != nil {
				t.Fatal(err)
			}
			writer := svc.WithIfMatch(u.Meta.Version)
			start := make(chan struct{})
			done := make(chan error, 2)
			go func() {
				<-start
				_, err := writer.ReplaceUser(c, u.ID, scim.UserResource{UserName: "alice", Active: &off})
				done <- err
			}()
			go func() {
				<-start
				_, err := writer.PatchUser(c, u.ID, []scim.PatchOperation{{Op: "replace", Path: "displayName", Value: "Winner"}})
				done <- err
			}()
			close(start)
			first, second := <-done, <-done
			if first == nil {
				first, second = second, first
			}
			if !errors.Is(first, scim.ErrPreconditionFailed) || second != nil {
				t.Fatalf("race results: %v %v", first, second)
			}
			got, err := svc.GetUser(c, u.ID)
			if err != nil {
				t.Fatal(err)
			}
			acc, err = ids.GetAccount(c, "t-1", u.AccountID)
			if err != nil || got.Version != u.Version+1 || got.IsActive() != (acc.State == identity.StateActive) || got.DisplayName != acc.DisplayName || acc.Email != email {
				t.Fatalf("divergent race result: user=%+v state=%s display=%s err=%v", got, acc.State, acc.DisplayName, err)
			}

		})
	}
}
