package portability_test

import (
	"errors"
	"strings"
	"testing"

	id "github.com/pangolin-framework/pangolin/modules/identity"
	db "github.com/pangolin-framework/pangolin/modules/identity/database"
	port "github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/security/keyring"
)

// Run on the clean, migrated deployment before any other platform accounts exist.
func testUsernameCase(t *testing.T, h engineHarness, d port.Dialect) {
	ctx := t.Context()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	ks, err := keyring.NewMemoryStore()
	must(err)
	keys, err := keyring.NewManager(ks, keyring.WithAutoInit(map[string]keyring.Algorithm{keyring.PurposeJWTSigning: keyring.AlgEd25519}))
	must(err)
	opts := db.UsernameCaseOptions{Uniqueness: id.UniquenessPerTenant}
	open := func() (*db.Store, *id.Service) {
		t.Helper()
		s, e := db.NewStoreWithUsernameCase(ctx, h.AuthorityDB, d, opts.CaseSensitiveUsername)
		must(e)
		svc, e := id.NewService(id.Config{Store: s, KeyRing: keys, Issuer: "case", Audience: "test", AllowOptionalEmail: true, Uniqueness: opts.Uniqueness, CaseSensitiveUsername: opts.CaseSensitiveUsername, PasswordParams: id.PasswordParams{MemoryKiB: 8192, Iterations: 1, Parallelism: 1, MinLength: 8}})
		must(e)
		return s, svc
	}
	inspect := func() db.UsernameCaseReport {
		t.Helper()
		r, e := db.InspectUsernameCase(ctx, h.AdminDB, d, opts)
		must(e)
		return r
	}
	apply := func(p db.UsernamePolicy) db.UsernameCaseReport {
		t.Helper()
		r, e := db.MigrateUsernameCase(ctx, h.AdminDB, d, opts, p)
		must(e)
		return r
	}
	r := inspect()
	if r.Source.Generation != 1 || r.Source.CaseSensitiveUsername || r.Total != 0 || apply(r.Source).Committed {
		t.Fatal("initial mode or no-op", r)
	}
	_, svc := open()
	const p = "FirstPass-123!"
	const q = "OtherPass-123!"
	reg := func(tenant, name, email, pw string) id.Account {
		t.Helper()
		a, e := svc.Register(ctx, id.RegisterRequest{TenantID: tenant, Username: name, Email: email, Password: pw})
		must(e)
		return a
	}
	login := func(tenant, name, pw, want string) id.AuthTokens {
		t.Helper()
		tok, e := svc.Login(ctx, id.LoginRequest{TenantID: tenant, Identifier: name, Password: pw})
		if want == "" {
			if !errors.Is(e, id.ErrInvalidCredentials) || tok.SessionToken != "" {
				t.Fatalf("expected rejection for %s: %v", name, e)
			}
		} else if e != nil || tok.Account.ID != want {
			t.Fatalf("wrong account for %s: %v", name, e)
		}
		return tok
	}
	dup := func(tenant, name, email string) {
		t.Helper()
		if _, e := svc.Register(ctx, id.RegisterRequest{TenantID: tenant, Username: name, Password: p, Email: email}); !errors.Is(e, id.ErrConflict) {
			t.Fatalf("wanted conflict: %v", e)
		}
	}
	a := reg("case-t", "Alice", "a@example.com", p)
	other := reg("case-u", "alice", "", q)
	u := reg("case-t", "ÉLODIE", "", q)
	dup("case-t", "alice", "")
	original := login("case-t", "ALICE", p, a.ID)
	login("case-t", "élodie", q, u.ID)
	opts.CaseSensitiveUsername = true
	pre := inspect()
	if !pre.CanApply() || pre.Changed != 2 || pre.Total != 3 {
		t.Fatal(pre)
	}
	if _, e := db.NewStoreWithUsernameCase(ctx, h.AuthorityDB, d, true); !errors.Is(e, id.ErrUsernamePolicyMismatch) {
		t.Fatal(e)
	}
	// A failure after the mode update must roll back even with an active session.
	limited := opts
	limited.MaxAccounts = 1
	if _, e := db.MigrateUsernameCase(ctx, h.AdminDB, d, limited, pre.Source); !errors.Is(e, db.ErrUsernamePolicyLimit) {
		t.Fatal(e)
	}
	if again := inspect(); again.Source != pre.Source || again.Changed != pre.Changed || !again.CanApply() {
		t.Fatal(again)
	}
	login("case-t", "ALICE", p, a.ID)
	// Two independent transactions using the same offline snapshot. Only one may commit.
	start := make(chan struct{})
	results := make(chan error, 2)
	for range 2 {
		go func() { <-start; _, e := db.MigrateUsernameCase(ctx, h.AdminDB, d, opts, pre.Source); results <- e }()
	}
	close(start)
	e1, e2 := <-results, <-results
	if e1 != nil {
		e1, e2 = e2, e1
	}
	if e1 != nil || !errors.Is(e2, db.ErrUsernamePolicyStale) {
		t.Fatal(e1, e2)
	}
	if _, e := db.NewStore(h.AuthorityDB, d); !errors.Is(e, id.ErrUsernamePolicyMismatch) {
		t.Fatal(e)
	}
	store, next := open()
	svc = next
	_, got, e := svc.VerifySession(ctx, original.SessionToken)
	must(e)
	if got.ID != a.ID || got.Revision != a.Revision || got.PasswordHash != a.PasswordHash {
		t.Fatal("account identity changed")
	}
	login("case-t", "Alice", p, a.ID)
	login("case-t", "alice", p, "")
	login("case-u", "alice", q, other.ID)
	login("case-t", "A@EXAMPLE.COM", p, a.ID)
	dup("case-t", "unrelated", "A@Example.Com")
	login("case-t", "élodie", q, "")
	// A duplicate race is settled by the DB unique constraint on the exact key.
	type registration struct {
		account id.Account
		err     error
	}
	registered := make(chan registration, 2)
	gate := make(chan struct{})
	for range 2 {
		go func() {
			<-gate
			acc, err := svc.Register(ctx, id.RegisterRequest{TenantID: "case-t", Username: "alice", Password: q})
			registered <- registration{acc, err}
		}()
	}
	close(gate)
	first, second := <-registered, <-registered
	if first.err != nil {
		first, second = second, first
	}
	must(first.err)
	if !errors.Is(second.err, id.ErrConflict) {
		t.Fatalf("second registration: %v", second.err)
	}
	b := first.account
	v := reg("case-t", "élodie", "", p)
	login("case-t", " Alice ", p, a.ID)
	login("case-t", "alice", q, b.ID)
	login("case-t", "ALICE", p, "")
	login("case-t", "Alice", q, "")
	login("case-t", "alice", p, "")
	login("case-t", "ÉLODIE", q, u.ID)
	login("case-t", "élodie", p, v.ID)
	dup("case-t", " Alice ", "")
	raw := a
	raw.ID = "case-direct"
	raw.Username = "Alice "
	raw.Email = ""
	if e := store.CreateAccount(ctx, raw, "case-t"); !errors.Is(e, id.ErrConflict) {
		t.Fatal("direct store whitespace", e)
	}
	opts.CaseSensitiveUsername = false
	clash := inspect()
	if clash.CanApply() || clash.ConflictGroups != 2 || len(clash.Issues) != 4 {
		t.Fatal(clash)
	}
	if _, e := db.MigrateUsernameCase(ctx, h.AdminDB, d, opts, clash.Source); !errors.Is(e, id.ErrConflict) {
		t.Fatal(e)
	}
	if after := inspect(); after.Source != clash.Source || after.ConflictGroups != 2 {
		t.Fatal(after)
	}
	login("case-t", "Alice", p, a.ID)
	login("case-t", "alice", q, b.ID)
	must(store.DeleteAccount(ctx, "case-t", b.ID))
	must(store.DeleteAccount(ctx, "case-t", v.ID))
	if after := apply(clash.Source); !after.Committed || after.Updated != 2 || after.Target.Generation != 3 {
		t.Fatal(after)
	}
	store, svc = open()
	login("case-t", "ALICE", p, a.ID)
	login("case-t", "élodie", q, u.ID)
	_, _, e = svc.VerifySession(ctx, original.SessionToken)
	must(e)
	_, e = svc.Refresh(ctx, original.RefreshToken, "")
	must(e)
	if _, e = svc.Refresh(ctx, original.RefreshToken, ""); !errors.Is(e, id.ErrRefreshReplay) {
		t.Fatal(e)
	}
	if _, e = db.MigrateUsernameCase(ctx, h.AdminDB, d, opts, pre.Source); !errors.Is(e, db.ErrUsernamePolicyStale) {
		t.Fatal(e)
	}
	for _, x := range []id.Account{a, other, u} {
		must(store.DeleteAccount(ctx, x.TenantID, x.ID))
	}
	// Exercise the opposite insertion order, with cross-tenant global uniqueness.
	opts.Uniqueness = id.UniquenessGlobal
	opts.CaseSensitiveUsername = true
	apply(inspect().Source)
	store, svc = open()
	lo := reg("case-t", "alice", "", q)
	hi := reg("case-u", "Alice", "", p)
	dup("case-t", "Alice", "")
	login("", "Alice", p, hi.ID)
	login("", "alice", q, lo.ID)
	opts.CaseSensitiveUsername = false
	if r = inspect(); r.ConflictGroups != 1 {
		t.Fatal(r)
	}
	must(store.DeleteAccount(ctx, hi.TenantID, hi.ID))
	apply(r.Source)
	store, svc = open()
	login("", strings.ToUpper(lo.Username), q, lo.ID)
	dup("case-u", "Alice", "")
	must(store.DeleteAccount(ctx, lo.TenantID, lo.ID))
}
