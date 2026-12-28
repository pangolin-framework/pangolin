package database_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/modules/identity"
	"github.com/pangolin-framework/pangolin/persistence/sqlite"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/security/scope"
)

// SQLite RAISE(IGNORE) succeeds with zero rows affected. A nil driver error
// alone cannot prove that all login records were created.
func TestLoginIgnoredInsertRollsBack(t *testing.T) {
	store, closeStore := openMigratedSQLiteStore(t)
	defer closeStore()
	store.DB.SetMaxOpenConns(1)
	ctx := t.Context()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	must(store.CreateAccount(ctx, identity.Account{TenantID: "t", ID: "u", Username: "user", Email: "user@example.org", PasswordHash: "hash", State: identity.StateActive, Revision: 1, CreatedAt: now, UpdatedAt: now}, "t"))
	sess := identity.Session{MFAVerified: true, TenantID: "t", AccountID: "u", ID: "s", TokenHash: "session", CreatedAt: now, LastSeenAt: now, ExpiresAt: now.Add(time.Hour)}
	rt := identity.RefreshToken{TenantID: "t", AccountID: "u", ID: "r", SessionID: "s", FamilyID: "f", TokenHash: "refresh", CreatedAt: now, ExpiresAt: now.Add(time.Hour)}
	res, err := sqlite.Wrap(store.DB, "login")
	must(err)
	mgr, err := uow.NewManager(res, uow.DefaultOptions{DefaultTimeout: 2 * time.Second, CleanupTimeout: time.Second, HookTimeout: time.Second, MaxRequiresNewDepth: 2, DefaultIsolation: uow.Serializable})
	must(err)
	bound, err := scope.NewTenantResolver(func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{Kind: "user", ID: "u"}, "t", true
	}).Bind(ctx, scope.ScopeRef{Kind: "tenant", ID: "t", TenantID: "t"})
	must(err)
	for _, table := range []string{"sessions", "refresh_tokens", "session_authentications"} {
		_, err = store.DB.ExecContext(ctx, "CREATE TRIGGER silent_failure BEFORE INSERT ON pangolin_identity_"+table+" BEGIN SELECT RAISE(IGNORE); END")
		must(err)
		write := func(c context.Context) error {
			if e := store.CreateAuthenticatedSession(c, sess, rt, "webauthn"); !errors.Is(e, identity.ErrConflict) {
				t.Fatalf("%s: %v", table, e)
			}
			return nil // Deliberately swallow the insert error.
		}
		must(write(ctx))
		if e := mgr.Within(bound, uow.Options{Mode: uow.ReadWrite}, write); !errors.Is(e, identity.ErrConflict) {
			t.Fatalf("lost transaction failure: %v", e)
		}
		if _, e := store.GetSession(ctx, "t", "s"); !errors.Is(e, identity.ErrNotFound) {
			t.Fatal("session leaked", e)
		}
		if _, e := store.GetRefreshTokenByHash(ctx, "refresh"); !errors.Is(e, identity.ErrNotFound) {
			t.Fatal("refresh leaked", e)
		}
		if found, e := store.HasSessionAuthentication(ctx, "t", "s", "webauthn"); e != nil || found {
			t.Fatal("evidence leaked", e)
		}
		_, err = store.DB.ExecContext(ctx, "DROP TRIGGER silent_failure")
		must(err)
	}
	must(store.CreateAuthenticatedSession(ctx, sess, rt, "webauthn"))
	for _, pair := range [][2]string{{"t", "webauthn"}, {"other", "webauthn"}, {"t", "totp"}} {
		if found, e := store.HasSessionAuthentication(ctx, pair[0], "s", pair[1]); e != nil || found != (pair[0] == "t" && pair[1] == "webauthn") {
			t.Fatal(pair, found, e)
		}
	}
	if _, e := store.DB.ExecContext(ctx, "DELETE FROM pangolin_identity_sessions WHERE tenant_id='t' AND id='s'"); e != nil {
		t.Fatal(e)
	}
	if found, e := store.HasSessionAuthentication(ctx, "t", "s", "webauthn"); e != nil || found {
		t.Fatal("orphaned evidence", e)
	}
}
