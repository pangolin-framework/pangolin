package database_test

import (
	"context"
	"errors"
	"io/fs"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	modid "github.com/pangolin-framework/pangolin/modules/identity"
	iddb "github.com/pangolin-framework/pangolin/modules/identity/database"
	dbport "github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/migration"
	"github.com/pangolin-framework/pangolin/persistence/sqlite"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	secid "github.com/pangolin-framework/pangolin/security/identity"
	"github.com/pangolin-framework/pangolin/security/scope"
)

func TestSQLiteUpgradeToV070OptionalEmailPreservesFKData(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 7, 1, 10, 0, 0, 0, time.UTC)

	res, err := sqlite.Open(sqlite.Config{
		Path:    filepath.Join(t.TempDir(), "upgrade_optional_email.db"),
		MaxOpen: 1,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer res.Pool().Close()

	// 1. Apply ONLY pre-4910001 migrations (4400001 + 4800027) simulating an existing v0.6.0 database.
	fullFS := iddb.MigrationsFor(dbport.EngineSQLite)
	oldFS := fstest.MapFS{}
	for _, name := range []string{"4400001_identity.sql", "4800027_identity_v051.sql"} {
		raw, err := fs.ReadFile(fullFS, name)
		if err != nil {
			t.Fatal(err)
		}
		oldFS[name] = &fstest.MapFile{Data: raw}
	}
	oldRunner, err := migration.New(res.Pool(), res.Dialect(), migration.JoinFS(map[string]fs.FS{"identity": oldFS}), 4400001, 5000000)
	if err != nil {
		t.Fatal(err)
	}
	if err := oldRunner.Apply(ctx, []migration.ModuleMigrations{{Module: "identity", Directory: "identity"}}); err != nil {
		t.Fatalf("apply old migrations: %v", err)
	}

	if _, err := iddb.NewStore(res.Pool(), res.Dialect()); !errors.Is(err, modid.ErrUsernamePolicyInvalid) {
		t.Fatalf("legacy schema allowed: %v", err)
	}
	// Seed the released schema before the policy table existed.
	stamp := dbport.TimestampParam(res.Dialect(), now)
	exp := dbport.TimestampParam(res.Dialect(), now.Add(time.Hour))
	for _, q := range []string{
		"INSERT INTO pangolin_identity_accounts(id,tenant_id,unique_scope,username,username_norm,email,email_norm,state,password_hash,revision,totp_enabled,totp_secret_enc,last_totp_step,created_at,updated_at) VALUES('usr-old','t1','t1','Legacy','legacy','legacy@example.com','legacy@example.com','active','hash',1,1,'enc:secret',10,?1,?1)",
		"INSERT INTO pangolin_identity_totp_recovery_codes(tenant_id,account_id,code_hash) VALUES('t1','usr-old','rc-hash-1')",
		"INSERT INTO pangolin_identity_sessions(id,tenant_id,account_id,token_hash,expires_at,created_at,last_seen_at) VALUES('ses-old','t1','usr-old','tok-hash-old',?2,?1,?1)",
		"INSERT INTO pangolin_identity_refresh_tokens(id,family_id,tenant_id,account_id,session_id,token_hash,expires_at,created_at) VALUES('rt-old','fam-old','t1','usr-old','ses-old','rt-hash-old',?2,?1)",
	} {
		var args []any
		if strings.Contains(q, "?1") {
			args = append(args, stamp)
		}
		if strings.Contains(q, "?2") {
			args = append(args, exp)
		}
		if _, err := res.Pool().ExecContext(ctx, q, args...); err != nil {
			t.Fatal(err)
		}
	}

	// 2. Apply full migrations including 4910001_identity_optional_email.sql (SQLite 12-step rebuild).
	newRunner, err := migration.New(res.Pool(), res.Dialect(), migration.JoinFS(map[string]fs.FS{"identity": fullFS}), 4910001, 5000000)
	if err != nil {
		t.Fatal(err)
	}
	if err := newRunner.Apply(ctx, []migration.ModuleMigrations{{Module: "identity", Directory: "identity"}}); err != nil {
		t.Fatalf("apply 4910001 upgrade: %v", err)
	}

	// 3. PRAGMA foreign_keys MUST still be ON and all child rows (sessions, refresh_tokens, recovery_codes) MUST be preserved!
	var fk int
	if err := res.Pool().QueryRowContext(ctx, "PRAGMA foreign_keys").Scan(&fk); err != nil || fk != 1 {
		t.Fatalf("PRAGMA foreign_keys after upgrade = (%d, %v), want 1", fk, err)
	}
	store, err := iddb.NewStore(res.Pool(), res.Dialect())
	if err != nil {
		t.Fatal(err)
	}
	gotAcc, err := store.GetAccount(ctx, "t1", "usr-old")
	if err != nil || !gotAcc.TOTPEnabled || gotAcc.Email != "legacy@example.com" {
		t.Fatalf("upgraded account = (%+v, %v)", gotAcc, err)
	}
	if _, err := store.GetSession(ctx, "t1", "ses-old"); err != nil {
		t.Fatalf("existing session lost during table rebuild: %v", err)
	}
	if _, err := store.GetRefreshTokenByHash(ctx, "rt-hash-old"); err != nil {
		t.Fatalf("existing refresh token lost during table rebuild: %v", err)
	}
	consumed, err := store.ConsumeRecoveryCode(ctx, "t1", "usr-old", "rc-hash-1", now)
	if err != nil || !consumed {
		t.Fatalf("existing recovery code lost during table rebuild: (%v, %v)", consumed, err)
	}

	// 4. Multiple empty-email accounts now coexist under UNIQUE(unique_scope, email_norm).
	for _, uname := range []string{"local1", "local2"} {
		if err := store.CreateAccount(ctx, modid.Account{
			ID:        "usr-" + uname,
			TenantID:  "t1",
			Username:  uname,
			Email:     "",
			State:     modid.StateActive,
			Revision:  1,
			CreatedAt: now,
			UpdatedAt: now,
		}, "t1"); err != nil {
			t.Fatalf("CreateAccount(%s) empty email: %v", uname, err)
		}
	}
	if found, err := store.FindAccountByIdentifier(ctx, "t1", "local2"); err != nil || found.ID != "usr-local2" {
		t.Fatalf("FindAccountByIdentifier(local2) = (%+v, %v)", found, err)
	}
}

func TestIdentityDatabaseStoreUOWAndNewMethodsCoverage(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 7, 1, 10, 0, 0, 0, time.UTC)

	res, err := sqlite.Open(sqlite.Config{
		Path:    filepath.Join(t.TempDir(), "id_uow_cov.db"),
		MaxOpen: 1,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer res.Pool().Close()

	runner, err := migration.New(res.Pool(), res.Dialect(), migration.JoinFS(map[string]fs.FS{
		"identity": iddb.MigrationsFor(dbport.EngineSQLite),
	}), 4910001, 5000000)
	if err != nil {
		t.Fatal(err)
	}
	if err := runner.Apply(ctx, []migration.ModuleMigrations{{Module: "identity", Directory: "identity"}}); err != nil {
		t.Fatal(err)
	}
	store, err := iddb.NewStore(res.Pool(), res.Dialect())
	if err != nil {
		t.Fatal(err)
	}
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
	resolver := scope.NewTenantResolver(func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{Kind: secid.PrincipalUser, ID: "admin"}, "t1", true
	})
	bctx, err := resolver.Bind(ctx, scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"})
	if err != nil {
		t.Fatal(err)
	}

	// Exercise all multi-statement & new methods INSIDE a ReadWrite UOW (SQLite MaxOpen=1).
	var sessID string
	err = mgr.Within(bctx, uow.Options{Mode: uow.ReadWrite}, func(uctx context.Context) error {
		o := iddb.UsernameCaseOptions{Uniqueness: modid.UniquenessPerTenant, CaseSensitiveUsername: true}
		if _, e := iddb.InspectUsernameCase(uctx, res.Pool(), res.Dialect(), o); !errors.Is(e, modid.ErrInvalid) {
			return errors.New("inspection accepted application UOW")
		}
		if _, e := iddb.MigrateUsernameCase(uctx, res.Pool(), res.Dialect(), o, iddb.UsernamePolicy{Generation: 1}); !errors.Is(e, modid.ErrInvalid) {
			return errors.New("migration accepted application UOW")
		}
		acc := modid.Account{
			ID: "u1", TenantID: "t1", Username: "u1", Email: "u1@example.com",
			DisplayName: "U1", State: modid.StateActive, Revision: 1, CreatedAt: now, UpdatedAt: now,
		}
		if err := store.CreateAccount(uctx, acc, "t1"); err != nil {
			return err
		}
		if err := store.CreateAccount(uctx, modid.Account{
			ID: "u2", TenantID: "t1", Username: "u2", Email: "",
			DisplayName: "U2", State: modid.StateActive, Revision: 1, CreatedAt: now, UpdatedAt: now,
		}, "t1"); err != nil {
			return err
		}
		// UpdateAccountProfile: displayName only, with email, expectedRev=0, revision mismatch, missing.
		if _, err := store.UpdateAccountProfile(uctx, "t1", "u1", "U1 New", nil, "t1", 1, now); err != nil {
			return err
		}
		em := "u1-new@example.com"
		if _, err := store.UpdateAccountProfile(uctx, "t1", "u1", "U1 New2", &em, "t1", 0, now); err != nil {
			return err
		}
		if _, err := store.UpdateAccountProfile(uctx, "t1", "u1", "U1 BadRev", nil, "t1", 99, now); !errors.Is(err, modid.ErrConflict) {
			return errors.New("expected revision conflict")
		}
		if _, err := store.UpdateAccountProfile(uctx, "t1", "missing", "X", nil, "t1", 1, now); !errors.Is(err, modid.ErrNotFound) {
			return errors.New("expected ErrNotFound")
		}
		// TOTP Enable & Disable inside UOW.
		if err := store.SetPendingTOTPSecret(uctx, "t1", "u1", "enc:p", now); err != nil {
			return err
		}
		if err := store.EnableTOTP(uctx, "t1", "u1", 1, []string{"h1"}, now); err != nil {
			return err
		}
		if err := store.DisableTOTP(uctx, "t1", "u1", now); err != nil {
			return err
		}
		// Session, TouchSession, Refresh rotation, AdvanceSessionRevision, RevokeSession, RevokeRefreshFamily inside UOW.
		sessID = "s1"
		if err := store.CreateSession(uctx, modid.Session{
			ID: sessID, TenantID: "t1", AccountID: "u1", AccountRevision: 1,
			TokenHash: "sh1", ExpiresAt: now.Add(time.Hour), CreatedAt: now, LastSeenAt: now,
		}); err != nil {
			return err
		}
		if err := store.TouchSession(uctx, "t1", sessID, now.Add(time.Minute)); err != nil {
			return err
		}
		if err := store.CreateRefreshToken(uctx, modid.RefreshToken{
			ID: "rt1", FamilyID: "f1", TenantID: "t1", AccountID: "u1", SessionID: sessID,
			AccountRevision: 1, TokenHash: "rh1", ExpiresAt: now.Add(time.Hour), CreatedAt: now,
		}); err != nil {
			return err
		}
		if rot, err := store.MarkRefreshTokenUsedAndInsert(uctx, "rt1", now.Add(time.Minute), modid.RefreshToken{
			ID: "rt2", FamilyID: "f1", TenantID: "t1", AccountID: "u1", SessionID: sessID,
			AccountRevision: 1, TokenHash: "rh2", ExpiresAt: now.Add(time.Hour), CreatedAt: now,
		}); err != nil || !rot {
			return errors.New("expected rotation inside UOW")
		}
		if err := store.AdvanceSessionRevision(uctx, "t1", "u1", sessID, 1, 2); err != nil {
			return err
		}
		if err := store.RevokeSession(uctx, "t1", sessID); err != nil {
			return err
		}
		if err := store.RevokeRefreshFamily(uctx, "f1"); err != nil {
			return err
		}
		// DeleteAccount inside UOW.
		if err := store.DeleteAccount(uctx, "t1", "u2"); err != nil {
			return err
		}
		if err := store.DeleteAccount(uctx, "t1", "u2"); !errors.Is(err, modid.ErrNotFound) {
			return errors.New("expected ErrNotFound on second delete")
		}
		return nil
	})
	if err != nil {
		t.Fatalf("ReadWrite UOW failed: %v", err)
	}

	// Duplicate email update outside UOW returns ErrConflict cleanly.
	if err := store.CreateAccount(ctx, modid.Account{
		ID: "u3", TenantID: "t1", Username: "u3", Email: "",
		DisplayName: "U3", State: modid.StateActive, Revision: 1, CreatedAt: now, UpdatedAt: now,
	}, "t1"); err != nil {
		t.Fatal(err)
	}
	dupEmail := "u1-new@example.com"
	if _, err := store.UpdateAccountProfile(ctx, "t1", "u3", "U3 Dup", &dupEmail, "t1", 1, now); !errors.Is(err, modid.ErrConflict) {
		t.Fatalf("duplicate email UpdateAccountProfile = %v, want ErrConflict", err)
	}
	if _, err := store.UpdateAccountProfile(ctx, "t1", "u3", "U3 NoEmail", nil, "t1", 0, now); err != nil {
		t.Fatalf("displayName-only expectedRev=0 UpdateAccountProfile = %v", err)
	}

	// ReadOnly UOW: TouchSession MUST be a safe no-op without poisoning the UOW!
	if err := mgr.Within(bctx, uow.Options{Mode: uow.ReadOnly}, func(uctx context.Context) error {
		if _, err := store.GetAccount(uctx, "t1", "u1"); err != nil {
			return err
		}
		if _, err := store.ListAccounts(uctx, "t1", ""); err != nil {
			return err
		}
		if _, err := store.ListSessions(uctx, "t1", "u1"); err != nil {
			return err
		}
		if _, err := store.ListSecurityEvents(uctx, "t1", "u1", 10); err != nil {
			return err
		}
		return store.TouchSession(uctx, "t1", sessID, now.Add(2*time.Minute))
	}); err != nil {
		t.Fatalf("ReadOnly UOW with TouchSession MUST succeed cleanly: %v", err)
	}

	// Write multi-stmt methods inside a ReadOnly UOW MUST fail closed with ErrReadOnly.
	for name, fn := range map[string]func(context.Context) error{
		"EnableTOTP":             func(c context.Context) error { return store.EnableTOTP(c, "t1", "u1", 2, nil, now) },
		"DisableTOTP":            func(c context.Context) error { return store.DisableTOTP(c, "t1", "u1", now) },
		"RevokeSession":          func(c context.Context) error { return store.RevokeSession(c, "t1", sessID) },
		"RevokeRefreshFamily":    func(c context.Context) error { return store.RevokeRefreshFamily(c, "f1") },
		"AdvanceSessionRevision": func(c context.Context) error { return store.AdvanceSessionRevision(c, "t1", "u1", sessID, 2, 3) },
		"MarkRefreshToken": func(c context.Context) error {
			_, e := store.MarkRefreshTokenUsedAndInsert(c, "rt2", now, modid.RefreshToken{})
			return e
		},
	} {
		_ = mgr.Within(bctx, uow.Options{Mode: uow.ReadOnly}, func(uctx context.Context) error {
			if err := fn(uctx); !errors.Is(err, uow.ErrReadOnly) {
				t.Errorf("%s in ReadOnly UOW = %v, want ErrReadOnly", name, err)
			}
			return nil
		})
	}

	// Canceled context exercises resolveExec cancellation paths across methods.
	cctx, cancel := context.WithCancel(ctx)
	cancel()
	if err := store.CreateAccount(cctx, modid.Account{}, "t1"); !errors.Is(err, context.Canceled) {
		t.Fatalf("CreateAccount canceled = %v", err)
	}
	if _, err := store.GetAccount(cctx, "t1", "u1"); !errors.Is(err, context.Canceled) {
		t.Fatalf("GetAccount canceled = %v", err)
	}
	if _, err := store.FindAccountByIdentifier(cctx, "t1", "u1"); !errors.Is(err, context.Canceled) {
		t.Fatalf("FindAccountByIdentifier canceled = %v", err)
	}
	if _, err := store.ListAccounts(cctx, "t1", ""); !errors.Is(err, context.Canceled) {
		t.Fatalf("ListAccounts canceled = %v", err)
	}
	if _, err := store.UpdateAccountState(cctx, "t1", "u1", modid.StateActive, 1, now); !errors.Is(err, context.Canceled) {
		t.Fatalf("UpdateAccountState canceled = %v", err)
	}
	if _, err := store.UpdateAccountPassword(cctx, "t1", "u1", "h", 1, now); !errors.Is(err, context.Canceled) {
		t.Fatalf("UpdateAccountPassword canceled = %v", err)
	}
	if _, err := store.UpdateAccountProfile(cctx, "t1", "u1", "n", nil, "t1", 1, now); !errors.Is(err, context.Canceled) {
		t.Fatalf("UpdateAccountProfile canceled = %v", err)
	}
	if err := store.DeleteAccount(cctx, "t1", "u1"); !errors.Is(err, context.Canceled) {
		t.Fatalf("DeleteAccount canceled = %v", err)
	}
	if err := store.SetPendingTOTPSecret(cctx, "t1", "u1", "s", now); !errors.Is(err, context.Canceled) {
		t.Fatalf("SetPendingTOTPSecret canceled = %v", err)
	}
	if err := store.EnableTOTP(cctx, "t1", "u1", 1, nil, now); !errors.Is(err, context.Canceled) {
		t.Fatalf("EnableTOTP canceled = %v", err)
	}
	if err := store.DisableTOTP(cctx, "t1", "u1", now); !errors.Is(err, context.Canceled) {
		t.Fatalf("DisableTOTP canceled = %v", err)
	}
	if err := store.UpdateLastTOTPStep(cctx, "t1", "u1", 1); !errors.Is(err, context.Canceled) {
		t.Fatalf("UpdateLastTOTPStep canceled = %v", err)
	}
	if _, err := store.ConsumeRecoveryCode(cctx, "t1", "u1", "h", now); !errors.Is(err, context.Canceled) {
		t.Fatalf("ConsumeRecoveryCode canceled = %v", err)
	}
	if err := store.CreateSession(cctx, modid.Session{}); !errors.Is(err, context.Canceled) {
		t.Fatalf("CreateSession canceled = %v", err)
	}
	if _, err := store.GetSession(cctx, "t1", sessID); !errors.Is(err, context.Canceled) {
		t.Fatalf("GetSession canceled = %v", err)
	}
	if _, err := store.GetSessionByTokenHash(cctx, "h"); !errors.Is(err, context.Canceled) {
		t.Fatalf("GetSessionByTokenHash canceled = %v", err)
	}
	if _, err := store.ListSessions(cctx, "t1", "u1"); !errors.Is(err, context.Canceled) {
		t.Fatalf("ListSessions canceled = %v", err)
	}
	if err := store.TouchSession(cctx, "t1", sessID, now); !errors.Is(err, context.Canceled) {
		t.Fatalf("TouchSession canceled = %v", err)
	}
	if err := store.RevokeSession(cctx, "t1", sessID); !errors.Is(err, context.Canceled) {
		t.Fatalf("RevokeSession canceled = %v", err)
	}
	if err := store.RevokeOtherSessions(cctx, "t1", "u1", sessID); !errors.Is(err, context.Canceled) {
		t.Fatalf("RevokeOtherSessions canceled = %v", err)
	}
	if err := store.RevokeAllAccountSessions(cctx, "t1", "u1"); !errors.Is(err, context.Canceled) {
		t.Fatalf("RevokeAllAccountSessions canceled = %v", err)
	}
	if err := store.CreateRefreshToken(cctx, modid.RefreshToken{}); !errors.Is(err, context.Canceled) {
		t.Fatalf("CreateRefreshToken canceled = %v", err)
	}
	if _, err := store.GetRefreshTokenByHash(cctx, "h"); !errors.Is(err, context.Canceled) {
		t.Fatalf("GetRefreshTokenByHash canceled = %v", err)
	}
	if _, err := store.MarkRefreshTokenUsedAndInsert(cctx, "rt1", now, modid.RefreshToken{}); !errors.Is(err, context.Canceled) {
		t.Fatalf("MarkRefreshTokenUsedAndInsert canceled = %v", err)
	}
	if err := store.RevokeRefreshFamily(cctx, "f1"); !errors.Is(err, context.Canceled) {
		t.Fatalf("RevokeRefreshFamily canceled = %v", err)
	}
	if err := store.AdvanceSessionRevision(cctx, "t1", "u1", sessID, 1, 2); !errors.Is(err, context.Canceled) {
		t.Fatalf("AdvanceSessionRevision canceled = %v", err)
	}
	if err := store.RevokeAccountRefreshTokens(cctx, "t1", "u1", sessID); !errors.Is(err, context.Canceled) {
		t.Fatalf("RevokeAccountRefreshTokens canceled = %v", err)
	}
	if err := store.RecordSecurityEvent(cctx, modid.SecurityEvent{}); !errors.Is(err, context.Canceled) {
		t.Fatalf("RecordSecurityEvent canceled = %v", err)
	}
	if _, err := store.ListSecurityEvents(cctx, "t1", "u1", 10); !errors.Is(err, context.Canceled) {
		t.Fatalf("ListSecurityEvents canceled = %v", err)
	}
}
