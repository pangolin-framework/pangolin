package database_test

import (
	"context"
	"errors"
	"io/fs"
	"path/filepath"
	"testing"
	"time"

	modid "github.com/pangolin-framework/pangolin/modules/identity"
	iddb "github.com/pangolin-framework/pangolin/modules/identity/database"
	dbport "github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/migration"
	"github.com/pangolin-framework/pangolin/persistence/sqlite"
)

func openMigratedSQLiteStore(t *testing.T) (*iddb.Store, func()) {
	t.Helper()
	ctx := context.Background()
	res, err := sqlite.Open(sqlite.Config{Path: filepath.Join(t.TempDir(), "id_cov.db"), MaxOpen: 4})
	if err != nil {
		t.Fatal(err)
	}
	dialect := res.Dialect()
	runner, err := migration.New(res.Pool(), dialect, migration.JoinFS(map[string]fs.FS{
		"identity": iddb.MigrationsFor(dialect.Engine),
	}), 4400001, 5000000)
	if err != nil {
		_ = res.Pool().Close()
		t.Fatal(err)
	}
	if err := runner.Apply(ctx, []migration.ModuleMigrations{{Module: "identity", Directory: "identity"}}); err != nil {
		_ = res.Pool().Close()
		t.Fatal(err)
	}
	store, err := iddb.NewStore(res.Pool(), dialect)
	if err != nil {
		_ = res.Pool().Close()
		t.Fatal(err)
	}
	return store, func() { _ = res.Pool().Close() }
}

func TestNewStoreValidationAndMigrations(t *testing.T) {
	if _, err := iddb.NewStore(nil, dbport.Dialect{}); !errors.Is(err, modid.ErrInvalid) {
		t.Fatalf("NewStore(nil) = %v, want ErrInvalid", err)
	}
	// Default engine branch in MigrationsFor
	if entries, err := fs.ReadDir(iddb.MigrationsFor(dbport.Engine("unknown")), "."); err != nil || len(entries) == 0 {
		t.Fatalf("MigrationsFor(default) = (%v, %v)", entries, err)
	}
}

func TestStoreAccountsAndTOTPCoverage(t *testing.T) {
	store, cleanup := openMigratedSQLiteStore(t)
	defer cleanup()
	ctx := context.Background()
	t0 := time.Date(2026, 12, 4, 8, 0, 0, 0, time.UTC)

	a1 := modid.Account{
		ID:           "usr_1",
		TenantID:     "t1",
		Email:        "alice@example.com",
		Username:     "alice",
		DisplayName:  "Alice",
		PasswordHash: "hash1",
		State:        modid.StatePending,
		Revision:     1,
		CreatedAt:    t0,
		UpdatedAt:    t0,
	}
	a2 := modid.Account{
		ID:           "usr_2",
		TenantID:     "t1",
		Email:        "bob@example.com",
		Username:     "bob",
		DisplayName:  "Bob",
		PasswordHash: "hash2",
		State:        modid.StateActive,
		Revision:     1,
		CreatedAt:    t0.Add(time.Minute),
		UpdatedAt:    t0.Add(time.Minute),
	}
	a3 := modid.Account{
		ID:           "usr_3",
		TenantID:     "t2",
		Email:        "alice@example.com",
		Username:     "alice",
		DisplayName:  "Alice T2",
		PasswordHash: "hash3",
		State:        modid.StateActive,
		Revision:     1,
		CreatedAt:    t0,
		UpdatedAt:    t0,
	}

	if err := store.CreateAccount(ctx, a1, "t1"); err != nil {
		t.Fatal(err)
	}
	// Duplicate email/username in same uniqueScope -> ErrConflict
	dup := a1
	dup.ID = "usr_dup"
	if err := store.CreateAccount(ctx, dup, "t1"); !errors.Is(err, modid.ErrConflict) {
		t.Fatalf("duplicate CreateAccount = %v, want ErrConflict", err)
	}
	if err := store.CreateAccount(ctx, a2, "t1"); err != nil {
		t.Fatal(err)
	}
	// Same email/username in different uniqueScope -> succeeds
	if err := store.CreateAccount(ctx, a3, "t2"); err != nil {
		t.Fatal(err)
	}

	// GetAccount not found
	if _, err := store.GetAccount(ctx, "t1", "missing"); !errors.Is(err, modid.ErrNotFound) {
		t.Fatalf("GetAccount missing = %v, want ErrNotFound", err)
	}

	// FindAccountByIdentifier: per-tenant and global (empty tenantID)
	got, err := store.FindAccountByIdentifier(ctx, "t1", "ALICE")
	if err != nil || got.ID != a1.ID {
		t.Fatalf("FindAccountByIdentifier(t1) = (%+v, %v)", got, err)
	}
	got, err = store.FindAccountByIdentifier(ctx, "", "BOB@EXAMPLE.COM")
	if err != nil || got.ID != a2.ID {
		t.Fatalf("FindAccountByIdentifier(global) = (%+v, %v)", got, err)
	}
	if _, err := store.FindAccountByIdentifier(ctx, "", "nobody"); !errors.Is(err, modid.ErrNotFound) {
		t.Fatalf("FindAccountByIdentifier(global missing) = %v, want ErrNotFound", err)
	}

	// ListAccounts: all & filtered by state
	all, err := store.ListAccounts(ctx, "t1", "")
	if err != nil || len(all) != 2 || all[0].ID != a1.ID || all[1].ID != a2.ID {
		t.Fatalf("ListAccounts(all) = (%+v, %v)", all, err)
	}
	pending, err := store.ListAccounts(ctx, "t1", modid.StatePending)
	if err != nil || len(pending) != 1 || pending[0].ID != a1.ID {
		t.Fatalf("ListAccounts(pending) = (%+v, %v)", pending, err)
	}

	// UpdateAccountState: missing -> ErrNotFound, stale rev -> ErrConflict, ok -> rev=2
	if _, err := store.UpdateAccountState(ctx, "t1", "missing", modid.StateActive, 1, t0); !errors.Is(err, modid.ErrNotFound) {
		t.Fatalf("UpdateAccountState missing = %v, want ErrNotFound", err)
	}
	if _, err := store.UpdateAccountState(ctx, "t1", a1.ID, modid.StateActive, 99, t0); !errors.Is(err, modid.ErrConflict) {
		t.Fatalf("UpdateAccountState stale rev = %v, want ErrConflict", err)
	}
	u1, err := store.UpdateAccountState(ctx, "t1", a1.ID, modid.StateActive, 1, t0.Add(2*time.Minute))
	if err != nil || u1.State != modid.StateActive || u1.Revision != 2 {
		t.Fatalf("UpdateAccountState = (%+v, %v)", u1, err)
	}

	// UpdateAccountPassword: missing -> ErrNotFound, stale rev -> ErrConflict, ok -> rev=3
	if _, err := store.UpdateAccountPassword(ctx, "t1", "missing", "newhash", 1, t0); !errors.Is(err, modid.ErrNotFound) {
		t.Fatalf("UpdateAccountPassword missing = %v, want ErrNotFound", err)
	}
	if _, err := store.UpdateAccountPassword(ctx, "t1", a1.ID, "newhash", 1, t0); !errors.Is(err, modid.ErrConflict) {
		t.Fatalf("UpdateAccountPassword stale rev = %v, want ErrConflict", err)
	}
	u1, err = store.UpdateAccountPassword(ctx, "t1", a1.ID, "newhash", 2, t0.Add(3*time.Minute))
	if err != nil || u1.PasswordHash != "newhash" || u1.Revision != 3 {
		t.Fatalf("UpdateAccountPassword = (%+v, %v)", u1, err)
	}

	// SetPendingTOTPSecret: missing -> ErrNotFound, ok
	if err := store.SetPendingTOTPSecret(ctx, "t1", "missing", "plain:SEC", t0); !errors.Is(err, modid.ErrNotFound) {
		t.Fatalf("SetPendingTOTPSecret missing = %v, want ErrNotFound", err)
	}
	if err := store.SetPendingTOTPSecret(ctx, "t1", a1.ID, "plain:SEC", t0.Add(4*time.Minute)); err != nil {
		t.Fatal(err)
	}

	// EnableTOTP: duplicate recovery hash fails tx insert; valid hashes succeed
	if err := store.EnableTOTP(ctx, "t1", a1.ID, 100, []string{"dup_hash", "dup_hash"}, t0.Add(5*time.Minute)); err == nil {
		t.Fatal("expected EnableTOTP duplicate hash error")
	}
	if err := store.EnableTOTP(ctx, "t1", a1.ID, 100, []string{"h1", "h2"}, t0.Add(5*time.Minute)); err != nil {
		t.Fatal(err)
	}

	// UpdateLastTOTPStep: increases forward, rejects non-increasing step (replay guard)
	if err := store.UpdateLastTOTPStep(ctx, "t1", a1.ID, 105); err != nil {
		t.Fatal(err)
	}
	if err := store.UpdateLastTOTPStep(ctx, "t1", a1.ID, 102); !errors.Is(err, modid.ErrInvalidTOTP) {
		t.Fatalf("UpdateLastTOTPStep replay = %v, want ErrInvalidTOTP", err)
	}
	got, err = store.GetAccount(ctx, "t1", a1.ID)
	if err != nil || !got.TOTPEnabled || got.LastTOTPStep != 105 {
		t.Fatalf("after UpdateLastTOTPStep got = (%+v, %v)", got, err)
	}

	// ConsumeRecoveryCode: first time true, second time false
	ok, err := store.ConsumeRecoveryCode(ctx, "t1", a1.ID, "h1", t0.Add(6*time.Minute))
	if err != nil || !ok {
		t.Fatalf("ConsumeRecoveryCode first = (%v, %v)", ok, err)
	}
	ok, err = store.ConsumeRecoveryCode(ctx, "t1", a1.ID, "h1", t0.Add(6*time.Minute))
	if err != nil || ok {
		t.Fatalf("ConsumeRecoveryCode reuse = (%v, %v)", ok, err)
	}

	// DisableTOTP clears enabled, secret, step, and recovery codes
	if err := store.DisableTOTP(ctx, "t1", a1.ID, t0.Add(7*time.Minute)); err != nil {
		t.Fatal(err)
	}
	got, err = store.GetAccount(ctx, "t1", a1.ID)
	if err != nil || got.TOTPEnabled || got.TOTPSecretEnc != "" || got.LastTOTPStep != 0 {
		t.Fatalf("after DisableTOTP got = (%+v, %v)", got, err)
	}
	ok, err = store.ConsumeRecoveryCode(ctx, "t1", a1.ID, "h2", t0.Add(7*time.Minute))
	if err != nil || ok {
		t.Fatalf("ConsumeRecoveryCode after DisableTOTP = (%v, %v)", ok, err)
	}
}

func TestStoreSessionsRefreshAndEventsCoverage(t *testing.T) {
	store, cleanup := openMigratedSQLiteStore(t)
	defer cleanup()
	ctx := context.Background()
	t0 := time.Date(2026, 12, 4, 9, 0, 0, 0, time.UTC)

	acc := modid.Account{
		ID: "usr_s1", TenantID: "t1", Email: "s1@example.com", Username: "s1",
		PasswordHash: "h", State: modid.StateActive, Revision: 1, CreatedAt: t0, UpdatedAt: t0,
	}
	if err := store.CreateAccount(ctx, acc, "t1"); err != nil {
		t.Fatal(err)
	}

	s1 := modid.Session{ID: "ses_1", AccountID: acc.ID, TenantID: "t1", TokenHash: "sh1", ClientIP: "1.1.1.1", UserAgent: "ua1", ExpiresAt: t0.Add(time.Hour), CreatedAt: t0, LastSeenAt: t0}
	s2 := modid.Session{ID: "ses_2", AccountID: acc.ID, TenantID: "t1", TokenHash: "sh2", ClientIP: "2.2.2.2", UserAgent: "ua2", ExpiresAt: t0.Add(time.Hour), CreatedAt: t0.Add(time.Minute), LastSeenAt: t0.Add(time.Minute)}
	s3 := modid.Session{ID: "ses_3", AccountID: acc.ID, TenantID: "t1", TokenHash: "sh3", ClientIP: "3.3.3.3", UserAgent: "ua3", ExpiresAt: t0.Add(time.Hour), CreatedAt: t0.Add(2 * time.Minute), LastSeenAt: t0.Add(2 * time.Minute)}
	for _, s := range []modid.Session{s1, s2, s3} {
		if err := store.CreateSession(ctx, s); err != nil {
			t.Fatal(err)
		}
	}

	if _, err := store.GetSession(ctx, "t1", "missing"); !errors.Is(err, modid.ErrNotFound) {
		t.Fatalf("GetSession missing = %v, want ErrNotFound", err)
	}
	if _, err := store.GetSessionByTokenHash(ctx, "missing"); !errors.Is(err, modid.ErrNotFound) {
		t.Fatalf("GetSessionByTokenHash missing = %v, want ErrNotFound", err)
	}

	list, err := store.ListSessions(ctx, "t1", acc.ID)
	if err != nil || len(list) != 3 || list[0].ID != "ses_3" || list[2].ID != "ses_1" {
		t.Fatalf("ListSessions = (%+v, %v)", list, err)
	}

	// RevokeOtherSessions keeping s1
	if err := store.RevokeOtherSessions(ctx, "t1", acc.ID, s1.ID); err != nil {
		t.Fatal(err)
	}
	got1, _ := store.GetSession(ctx, "t1", s1.ID)
	got2, _ := store.GetSession(ctx, "t1", s2.ID)
	if got1.Revoked || !got2.Revoked {
		t.Fatalf("after RevokeOtherSessions: s1.Revoked=%v s2.Revoked=%v", got1.Revoked, got2.Revoked)
	}
	// RevokeOtherSessions with empty keepSessionID delegates to RevokeAllAccountSessions
	if err := store.RevokeOtherSessions(ctx, "t1", acc.ID, ""); err != nil {
		t.Fatal(err)
	}
	got1, _ = store.GetSession(ctx, "t1", s1.ID)
	if !got1.Revoked {
		t.Fatal("expected s1 revoked when keepSessionID is empty")
	}

	// Create an active session s4 for refresh token rotation tests (s1..s3 are revoked above).
	s4 := modid.Session{ID: "ses_4", AccountID: acc.ID, TenantID: "t1", AccountRevision: 1, TokenHash: "sh4", ClientIP: "4.4.4.4", UserAgent: "ua4", ExpiresAt: t0.Add(2 * time.Hour), CreatedAt: t0, LastSeenAt: t0}
	s5 := modid.Session{ID: "ses_5", AccountID: acc.ID, TenantID: "t1", AccountRevision: 1, TokenHash: "sh5", ClientIP: "5.5.5.5", UserAgent: "ua5", ExpiresAt: t0.Add(2 * time.Hour), CreatedAt: t0, LastSeenAt: t0}
	if err := store.CreateSession(ctx, s4); err != nil {
		t.Fatal(err)
	}
	if err := store.CreateSession(ctx, s5); err != nil {
		t.Fatal(err)
	}

	// Refresh tokens
	rtRevokedSess := modid.RefreshToken{ID: "rt_rev_sess", FamilyID: "fam_rev", AccountID: acc.ID, TenantID: "t1", SessionID: s1.ID, AccountRevision: 1, TokenHash: "rh_rev", ExpiresAt: t0.Add(time.Hour), CreatedAt: t0}
	if err := store.CreateRefreshToken(ctx, rtRevokedSess); err != nil {
		t.Fatal(err)
	}
	if rotated, err := store.MarkRefreshTokenUsedAndInsert(ctx, rtRevokedSess.ID, t0.Add(time.Minute), modid.RefreshToken{ID: "rt_rev_next", FamilyID: "fam_rev", AccountID: acc.ID, TenantID: "t1", SessionID: s1.ID, TokenHash: "rh_rev2", ExpiresAt: t0.Add(2 * time.Hour), CreatedAt: t0}); !errors.Is(err, modid.ErrSessionRevoked) || rotated {
		t.Fatalf("rotate on revoked session = (%v, %v), want (false, ErrSessionRevoked)", rotated, err)
	}

	rt1 := modid.RefreshToken{ID: "rt_1", FamilyID: "fam_1", AccountID: acc.ID, TenantID: "t1", SessionID: s4.ID, AccountRevision: 1, TokenHash: "rh1", ExpiresAt: t0.Add(time.Hour), CreatedAt: t0}
	rt2 := modid.RefreshToken{ID: "rt_2", FamilyID: "fam_2", AccountID: acc.ID, TenantID: "t1", SessionID: s5.ID, AccountRevision: 1, TokenHash: "rh2", ExpiresAt: t0.Add(time.Hour), CreatedAt: t0}
	if err := store.CreateRefreshToken(ctx, rt1); err != nil {
		t.Fatal(err)
	}
	if err := store.CreateRefreshToken(ctx, rt2); err != nil {
		t.Fatal(err)
	}
	if _, err := store.GetRefreshTokenByHash(ctx, "missing"); !errors.Is(err, modid.ErrNotFound) {
		t.Fatalf("GetRefreshTokenByHash missing = %v, want ErrNotFound", err)
	}

	// Rotate rt1 -> rt1b
	rt1b := modid.RefreshToken{ID: "rt_1b", FamilyID: "fam_1", AccountID: acc.ID, TenantID: "t1", SessionID: s4.ID, AccountRevision: 1, TokenHash: "rh1b", ExpiresAt: t0.Add(2 * time.Hour), CreatedAt: t0.Add(time.Minute)}
	rotated, err := store.MarkRefreshTokenUsedAndInsert(ctx, rt1.ID, t0.Add(time.Minute), rt1b)
	if err != nil || !rotated {
		t.Fatalf("MarkRefreshTokenUsedAndInsert = (%v, %v)", rotated, err)
	}
	// GetRefreshTokenByHash on used token parses UsedAt != nil
	usedRT, err := store.GetRefreshTokenByHash(ctx, rt1.TokenHash)
	if err != nil || usedRT.UsedAt == nil {
		t.Fatalf("used RefreshToken = (%+v, %v)", usedRT, err)
	}
	// Rotating already-used rt1 returns (false, nil)
	rotated, err = store.MarkRefreshTokenUsedAndInsert(ctx, rt1.ID, t0.Add(2*time.Minute), modid.RefreshToken{ID: "rt_1c", FamilyID: "fam_1", AccountID: acc.ID, TenantID: "t1", SessionID: s4.ID, TokenHash: "rh1c", ExpiresAt: t0.Add(2 * time.Hour), CreatedAt: t0})
	if err != nil || rotated {
		t.Fatalf("re-rotate used token = (%v, %v), want (false, nil)", rotated, err)
	}
	// Rotating rt1b with duplicate next ID fails INSERT inside tx
	if rotated, err := store.MarkRefreshTokenUsedAndInsert(ctx, rt1b.ID, t0.Add(2*time.Minute), rt2); err == nil || rotated {
		t.Fatalf("duplicate next ID = (%v, %v), want error", rotated, err)
	}

	// RevokeAccountRefreshTokens keeping s4 (revokes rt2, keeps rt1b)
	if err := store.RevokeAccountRefreshTokens(ctx, "t1", acc.ID, s4.ID); err != nil {
		t.Fatal(err)
	}
	gotRT1b, _ := store.GetRefreshTokenByHash(ctx, rt1b.TokenHash)
	gotRT2, _ := store.GetRefreshTokenByHash(ctx, rt2.TokenHash)
	if gotRT1b.Revoked || !gotRT2.Revoked {
		t.Fatalf("after RevokeAccountRefreshTokens(keep s4): rt1b=%v rt2=%v", gotRT1b.Revoked, gotRT2.Revoked)
	}
	// RevokeAccountRefreshTokens with empty keepSessionID revokes all
	if err := store.RevokeAccountRefreshTokens(ctx, "t1", acc.ID, ""); err != nil {
		t.Fatal(err)
	}
	gotRT1b, _ = store.GetRefreshTokenByHash(ctx, rt1b.TokenHash)
	if !gotRT1b.Revoked {
		t.Fatal("expected rt1b revoked when keepSessionID empty")
	}

	// Security events: Record & List (with/without accountID, default limit <= 0, explicit limit)
	for i, id := range []string{"sev_1", "sev_2", "sev_3"} {
		acctID := acc.ID
		if i == 2 {
			acctID = "other_acc"
		}
		if err := store.RecordSecurityEvent(ctx, modid.SecurityEvent{
			ID: id, TenantID: "t1", AccountID: acctID, Kind: "test.event", ClientIP: "127.0.0.1", Details: "d", CreatedAt: t0.Add(time.Duration(i) * time.Second),
		}); err != nil {
			t.Fatal(err)
		}
	}
	evtsAll, err := store.ListSecurityEvents(ctx, "t1", "", 0)
	if err != nil || len(evtsAll) != 3 {
		t.Fatalf("ListSecurityEvents(all, 0) = (%d, %v)", len(evtsAll), err)
	}
	evtsFiltered, err := store.ListSecurityEvents(ctx, "t1", acc.ID, 1)
	if err != nil || len(evtsFiltered) != 1 || evtsFiltered[0].ID != "sev_2" {
		t.Fatalf("ListSecurityEvents(filtered, 1) = (%+v, %v)", evtsFiltered, err)
	}
}

func TestStoreClosedDBErrorPaths(t *testing.T) {
	store, cleanup := openMigratedSQLiteStore(t)
	cleanup() // close immediately to exercise DB error paths

	ctx := context.Background()
	now := time.Now().UTC()

	if err := store.CreateAccount(ctx, modid.Account{ID: "a", TenantID: "t1", Email: "a@b.c", Username: "a", State: modid.StateActive, CreatedAt: now, UpdatedAt: now}, "t1"); err == nil {
		t.Fatal("expected CreateAccount error on closed db")
	}
	if _, err := store.GetAccount(ctx, "t1", "a"); err == nil {
		t.Fatal("expected GetAccount error on closed db")
	}
	if _, err := store.ListAccounts(ctx, "t1", ""); err == nil {
		t.Fatal("expected ListAccounts error on closed db")
	}
	if _, err := store.UpdateAccountState(ctx, "t1", "a", modid.StateActive, 1, now); err == nil {
		t.Fatal("expected UpdateAccountState error on closed db")
	}
	if _, err := store.UpdateAccountPassword(ctx, "t1", "a", "h", 1, now); err == nil {
		t.Fatal("expected UpdateAccountPassword error on closed db")
	}
	if err := store.SetPendingTOTPSecret(ctx, "t1", "a", "s", now); err == nil {
		t.Fatal("expected SetPendingTOTPSecret error on closed db")
	}
	if err := store.EnableTOTP(ctx, "t1", "a", 1, []string{"h"}, now); err == nil {
		t.Fatal("expected EnableTOTP error on closed db")
	}
	if err := store.DisableTOTP(ctx, "t1", "a", now); err == nil {
		t.Fatal("expected DisableTOTP error on closed db")
	}
	if _, err := store.ConsumeRecoveryCode(ctx, "t1", "a", "h", now); err == nil {
		t.Fatal("expected ConsumeRecoveryCode error on closed db")
	}
	if _, err := store.GetSession(ctx, "t1", "s"); err == nil {
		t.Fatal("expected GetSession error on closed db")
	}
	if _, err := store.ListSessions(ctx, "t1", "a"); err == nil {
		t.Fatal("expected ListSessions error on closed db")
	}
	if _, err := store.GetRefreshTokenByHash(ctx, "h"); err == nil {
		t.Fatal("expected GetRefreshTokenByHash error on closed db")
	}
	if _, err := store.MarkRefreshTokenUsedAndInsert(ctx, "rt", now, modid.RefreshToken{}); err == nil {
		t.Fatal("expected MarkRefreshTokenUsedAndInsert error on closed db")
	}
	if _, err := store.ListSecurityEvents(ctx, "t1", "", 10); err == nil {
		t.Fatal("expected ListSecurityEvents error on closed db")
	}
}
