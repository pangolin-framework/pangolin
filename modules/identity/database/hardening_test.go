package database_test

import (
	"context"
	"errors"
	"io/fs"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"testing/fstest"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/clock"
	modid "github.com/pangolin-framework/pangolin/modules/identity"
	iddb "github.com/pangolin-framework/pangolin/modules/identity/database"
	dbport "github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/migration"
	"github.com/pangolin-framework/pangolin/persistence/sqlite"
	"github.com/pangolin-framework/pangolin/security/keyring"
)

func TestSQLiteUpgradeV050ToV051(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "upgrade_id.db")
	res, err := sqlite.Open(sqlite.Config{Path: dbPath + "?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)", MaxOpen: 2})
	if err != nil {
		t.Fatal(err)
	}
	defer res.Pool().Close()

	dialect := res.Dialect()
	allFS := iddb.MigrationsFor(dbport.EngineSQLite)
	v050Bytes, err := fs.ReadFile(allFS, "4400001_identity.sql")
	if err != nil {
		t.Fatal(err)
	}

	// Step 1: Apply ONLY released v0.5.0 migration 4400001.
	v050FS := fstest.MapFS{
		"4400001_identity.sql": &fstest.MapFile{Data: v050Bytes},
	}
	r1, err := migration.New(res.Pool(), dialect, migration.JoinFS(map[string]fs.FS{
		"identity": v050FS,
	}), 4400001, 4400001)
	if err != nil {
		t.Fatal(err)
	}
	if err := r1.Apply(ctx, []migration.ModuleMigrations{{Module: "identity", Directory: "identity"}}); err != nil {
		t.Fatalf("apply v0.5.0: %v", err)
	}

	// Seed v0.5.0 data with account revision=3, session, and refresh token.
	now := time.Date(2026, 12, 5, 8, 0, 0, 0, time.UTC)
	tsNow := dbport.TimestampParam(dialect, now)
	tsExp := dbport.TimestampParam(dialect, now.Add(time.Hour))
	if _, err := res.Pool().ExecContext(ctx,
		"INSERT INTO pangolin_identity_accounts(id, tenant_id, unique_scope, username, username_norm, email, email_norm, display_name, state, password_hash, revision, totp_enabled, totp_secret_enc, last_totp_step, created_at, updated_at) VALUES('u1','t1','t1','alice','alice','alice@example.com','alice@example.com','Alice','active','h',3,0,'',0,?,?)",
		tsNow, tsNow,
	); err != nil {
		t.Fatal(err)
	}
	if _, err := res.Pool().ExecContext(ctx,
		"INSERT INTO pangolin_identity_sessions(id, tenant_id, account_id, token_hash, client_ip, user_agent, revoked, expires_at, created_at, last_seen_at) VALUES('s1','t1','u1','sh1','1.1.1.1','ua',0,?,?,?)",
		tsExp, tsNow, tsNow,
	); err != nil {
		t.Fatal(err)
	}
	if _, err := res.Pool().ExecContext(ctx,
		"INSERT INTO pangolin_identity_refresh_tokens(id, family_id, tenant_id, account_id, session_id, token_hash, used_at, revoked, expires_at, created_at) VALUES('rt1','fam1','t1','u1','s1','rh1',NULL,0,?,?)",
		tsExp, tsNow,
	); err != nil {
		t.Fatal(err)
	}

	// Step 2: Upgrade to v0.5.1 (applies 4800027_identity_v051.sql).
	r2, err := migration.New(res.Pool(), dialect, migration.JoinFS(map[string]fs.FS{
		"identity": allFS,
	}), 4800027, 5000000)
	if err != nil {
		t.Fatal(err)
	}
	if err := r2.Apply(ctx, []migration.ModuleMigrations{{Module: "identity", Directory: "identity"}}); err != nil {
		t.Fatalf("apply v0.5.1: %v", err)
	}

	store, err := iddb.NewStore(res.Pool(), dialect)
	if err != nil {
		t.Fatal(err)
	}
	acc, err := store.GetAccount(ctx, "t1", "u1")
	if err != nil || acc.Revision != 3 || acc.PendingTOTPSecretEnc != "" {
		t.Fatalf("upgraded account = (%+v, %v)", acc, err)
	}
	sess, err := store.GetSession(ctx, "t1", "s1")
	if err != nil || sess.AccountRevision != 3 || sess.MFAVerified {
		t.Fatalf("upgraded session = (%+v, %v), want AccountRevision=3 MFAVerified=false", sess, err)
	}
	rt, err := store.GetRefreshTokenByHash(ctx, "rh1")
	if err != nil || rt.AccountRevision != 3 {
		t.Fatalf("upgraded refresh token = (%+v, %v), want AccountRevision=3", rt, err)
	}
}

func TestSQLiteConcurrentTOTPAndRefreshReplayRace(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "race_id.db")
	res, err := sqlite.Open(sqlite.Config{Path: dbPath + "?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)", MaxOpen: 4})
	if err != nil {
		t.Fatal(err)
	}
	defer res.Pool().Close()

	dialect := res.Dialect()
	runner, err := migration.New(res.Pool(), dialect, migration.JoinFS(map[string]fs.FS{
		"identity": iddb.MigrationsFor(dialect.Engine),
	}), 4800027, 5000000)
	if err != nil {
		t.Fatal(err)
	}
	if err := runner.Apply(ctx, []migration.ModuleMigrations{{Module: "identity", Directory: "identity"}}); err != nil {
		t.Fatal(err)
	}
	store, _ := iddb.NewStore(res.Pool(), dialect)
	krStore, _ := keyring.NewMemoryStore()
	krMgr, _ := keyring.NewManager(krStore, keyring.WithAutoInit(map[string]keyring.Algorithm{
		keyring.PurposeJWTSigning:         keyring.AlgHS256,
		keyring.PurposeSettingsEncryption: keyring.AlgAES256GCM,
	}))
	enc, _ := keyring.NewAESGCMEncryptor(krMgr, true)
	now := time.Date(2026, 12, 5, 9, 0, 0, 0, time.UTC)

	svc, err := modid.NewService(modid.Config{
		Store:          store,
		KeyRing:        krMgr,
		Encryptor:      enc,
		Issuer:         "https://id.test",
		Audience:       "api",
		PasswordParams: modid.PasswordParams{MemoryKiB: 8 * 1024, Iterations: 1, Parallelism: 1, MinLength: 8},
		Clock:          clock.Func(func() time.Time { return now }),
	})
	if err != nil {
		t.Fatal(err)
	}

	acc, err := svc.Register(ctx, modid.RegisterRequest{
		TenantID: "t1", Email: "sqlrace@example.com", Username: "sqlrace", Password: "Password123!",
	})
	if err != nil {
		t.Fatal(err)
	}
	enr, err := svc.EnrollTOTP(ctx, "t1", acc.ID, "panGOlin")
	if err != nil {
		t.Fatal(err)
	}
	c0, _, _ := modid.GenerateTOTPCode(enr.Secret, now)
	if _, err := svc.ConfirmTOTP(ctx, "t1", acc.ID, c0); err != nil {
		t.Fatal(err)
	}

	now = now.Add(30 * time.Second)
	c1, _, _ := modid.GenerateTOTPCode(enr.Secret, now)

	// Barrier concurrency test: TOTP replay on SQLite.
	const workers = 10
	start := make(chan struct{})
	var wg sync.WaitGroup
	var okCount atomic.Int32
	var tokMu sync.Mutex
	var winningTok modid.AuthTokens
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			tok, err := svc.Login(ctx, modid.LoginRequest{
				TenantID: "t1", Identifier: "sqlrace", Password: "Password123!", TOTPCode: c1,
			})
			if err == nil {
				okCount.Add(1)
				tokMu.Lock()
				winningTok = tok
				tokMu.Unlock()
			} else if !errors.Is(err, modid.ErrInvalidTOTP) {
				t.Errorf("unexpected TOTP race error: %v", err)
			}
		}()
	}
	close(start)
	wg.Wait()
	if okCount.Load() != 1 {
		t.Fatalf("SQLite concurrent TOTP ok=%d, want 1", okCount.Load())
	}

	// Barrier concurrency test: Refresh token replay race on SQLite revokes entire family + session.
	startRef := make(chan struct{})
	var wgRef sync.WaitGroup
	var refOK atomic.Int32
	var refReplay atomic.Int32
	var nextRT string
	for i := 0; i < 6; i++ {
		wgRef.Add(1)
		go func() {
			defer wgRef.Done()
			<-startRef
			t2, err := svc.Refresh(ctx, winningTok.RefreshToken, "127.0.0.1")
			if err == nil {
				refOK.Add(1)
				tokMu.Lock()
				nextRT = t2.RefreshToken
				tokMu.Unlock()
			} else if errors.Is(err, modid.ErrRefreshReplay) || errors.Is(err, modid.ErrSessionRevoked) {
				refReplay.Add(1)
			} else {
				t.Errorf("unexpected refresh race error: %v", err)
			}
		}()
	}
	close(startRef)
	wgRef.Wait()
	if refOK.Load() > 1 || refReplay.Load() == 0 {
		t.Fatalf("SQLite concurrent refresh: ok=%d replay/revoked=%d", refOK.Load(), refReplay.Load())
	}
	// Session and any rotated token must now be revoked!
	if _, _, err := svc.VerifySession(ctx, winningTok.SessionToken); !errors.Is(err, modid.ErrSessionRevoked) {
		t.Fatalf("session must be revoked after concurrent refresh replay, got %v", err)
	}
	if nextRT != "" {
		if _, err := svc.Refresh(ctx, nextRT, "127.0.0.1"); !errors.Is(err, modid.ErrSessionRevoked) {
			t.Fatalf("rotated token must be revoked after replay, got %v", err)
		}
	}
}

func TestSQLiteStoreHardeningAndParity(t *testing.T) {
	store, cleanup := openMigratedSQLiteStore(t)
	defer cleanup()
	ctx := context.Background()
	t0 := time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)

	// Low #26: ErrNotFound parity on missing account/session across EnableTOTP, DisableTOTP, UpdateLastTOTPStep, RevokeSession.
	if err := store.EnableTOTP(ctx, "t1", "missing", 1, nil, t0); !errors.Is(err, modid.ErrNotFound) {
		t.Fatalf("EnableTOTP missing = %v, want ErrNotFound", err)
	}
	if err := store.DisableTOTP(ctx, "t1", "missing", t0); !errors.Is(err, modid.ErrNotFound) {
		t.Fatalf("DisableTOTP missing = %v, want ErrNotFound", err)
	}
	if err := store.UpdateLastTOTPStep(ctx, "t1", "missing", 1); !errors.Is(err, modid.ErrNotFound) {
		t.Fatalf("UpdateLastTOTPStep missing = %v, want ErrNotFound", err)
	}
	if err := store.RevokeSession(ctx, "t1", "missing"); !errors.Is(err, modid.ErrNotFound) {
		t.Fatalf("RevokeSession missing = %v, want ErrNotFound", err)
	}
	if _, err := store.FindAccountByIdentifier(ctx, "t1", "   "); !errors.Is(err, modid.ErrNotFound) {
		t.Fatalf("FindAccountByIdentifier blank = %v, want ErrNotFound", err)
	}

	acc := modid.Account{
		ID: "u1", TenantID: "t1", Email: "u1@example.com", Username: "u1name",
		PasswordHash: "h", State: modid.StateActive, Revision: 1, CreatedAt: t0, UpdatedAt: t0,
	}
	if err := store.CreateAccount(ctx, acc, "t1"); err != nil {
		t.Fatal(err)
	}

	// EnableTOTP without pending secret -> ErrInvalidTOTP.
	if err := store.EnableTOTP(ctx, "t1", acc.ID, 1, nil, t0); !errors.Is(err, modid.ErrInvalidTOTP) {
		t.Fatalf("EnableTOTP no pending = %v, want ErrInvalidTOTP", err)
	}
	if err := store.SetPendingTOTPSecret(ctx, "t1", acc.ID, "plain:SECRET", t0); err != nil {
		t.Fatal(err)
	}
	if err := store.EnableTOTP(ctx, "t1", acc.ID, 10, []string{"h1"}, t0); err != nil {
		t.Fatal(err)
	}
	// Re-enrolling or re-enabling while TOTP is active -> ErrConflict.
	if err := store.SetPendingTOTPSecret(ctx, "t1", acc.ID, "plain:EVIL", t0); !errors.Is(err, modid.ErrConflict) {
		t.Fatalf("SetPendingTOTPSecret while enabled = %v, want ErrConflict", err)
	}
	if err := store.EnableTOTP(ctx, "t1", acc.ID, 11, []string{"h2"}, t0); !errors.Is(err, modid.ErrConflict) {
		t.Fatalf("EnableTOTP while enabled = %v, want ErrConflict", err)
	}

	// High #6: RevokeSession revokes session AND its refresh tokens atomically.
	s1 := modid.Session{ID: "ses_a", AccountID: acc.ID, TenantID: "t1", AccountRevision: 1, TokenHash: "sha", MFAVerified: true, ExpiresAt: t0.Add(time.Hour), CreatedAt: t0, LastSeenAt: t0}
	if err := store.CreateSession(ctx, s1); err != nil {
		t.Fatal(err)
	}
	rt1 := modid.RefreshToken{ID: "rt_a", FamilyID: "fam_a", AccountID: acc.ID, TenantID: "t1", SessionID: s1.ID, AccountRevision: 1, TokenHash: "rha", ExpiresAt: t0.Add(time.Hour), CreatedAt: t0}
	if err := store.CreateRefreshToken(ctx, rt1); err != nil {
		t.Fatal(err)
	}
	if err := store.RevokeSession(ctx, "t1", s1.ID); err != nil {
		t.Fatal(err)
	}
	gotRT, err := store.GetRefreshTokenByHash(ctx, "rha")
	if err != nil || !gotRT.Revoked {
		t.Fatalf("refresh token not revoked by RevokeSession: (%+v, %v)", gotRT, err)
	}

	// RevokeRefreshFamily revokes BOTH refresh family AND its session!
	s2 := modid.Session{ID: "ses_b", AccountID: acc.ID, TenantID: "t1", AccountRevision: 1, TokenHash: "shb", ExpiresAt: t0.Add(time.Hour), CreatedAt: t0, LastSeenAt: t0}
	if err := store.CreateSession(ctx, s2); err != nil {
		t.Fatal(err)
	}
	rt2 := modid.RefreshToken{ID: "rt_b", FamilyID: "fam_b", AccountID: acc.ID, TenantID: "t1", SessionID: s2.ID, AccountRevision: 1, TokenHash: "rhb", ExpiresAt: t0.Add(time.Hour), CreatedAt: t0}
	if err := store.CreateRefreshToken(ctx, rt2); err != nil {
		t.Fatal(err)
	}
	if err := store.RevokeRefreshFamily(ctx, "fam_b"); err != nil {
		t.Fatal(err)
	}
	gotS2, err := store.GetSession(ctx, "t1", s2.ID)
	if err != nil || !gotS2.Revoked {
		t.Fatalf("session not revoked by RevokeRefreshFamily: (%+v, %v)", gotS2, err)
	}

	// AdvanceSessionRevision updates active session & refresh token atomically; suspended account blocks rotation.
	s3 := modid.Session{ID: "ses_c", AccountID: acc.ID, TenantID: "t1", AccountRevision: 1, TokenHash: "shc", ExpiresAt: t0.Add(2 * time.Hour), CreatedAt: t0, LastSeenAt: t0}
	if err := store.CreateSession(ctx, s3); err != nil {
		t.Fatal(err)
	}
	rt3 := modid.RefreshToken{ID: "rt_c", FamilyID: "fam_c", AccountID: acc.ID, TenantID: "t1", SessionID: s3.ID, AccountRevision: 1, TokenHash: "rhc", ExpiresAt: t0.Add(2 * time.Hour), CreatedAt: t0}
	if err := store.CreateRefreshToken(ctx, rt3); err != nil {
		t.Fatal(err)
	}
	if _, err := store.UpdateAccountPassword(ctx, "t1", acc.ID, "h2", 1, t0.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	// Before advancing session revision, MarkRefreshTokenUsedAndInsert rejects stale revision!
	if ok, err := store.MarkRefreshTokenUsedAndInsert(ctx, rt3.ID, t0.Add(2*time.Minute), modid.RefreshToken{
		ID: "rt_c2", FamilyID: "fam_c", AccountID: acc.ID, TenantID: "t1", SessionID: s3.ID, TokenHash: "rhc2", ExpiresAt: t0.Add(3 * time.Hour), CreatedAt: t0,
	}); ok || !errors.Is(err, modid.ErrSessionRevoked) {
		t.Fatalf("stale revision rotation = (%v, %v), want (false, ErrSessionRevoked)", ok, err)
	}
	if err := store.AdvanceSessionRevision(ctx, "t1", acc.ID, s3.ID, 1, 2); err != nil {
		t.Fatal(err)
	}
	// After advancing revision, rotation succeeds!
	if ok, err := store.MarkRefreshTokenUsedAndInsert(ctx, rt3.ID, t0.Add(2*time.Minute), modid.RefreshToken{
		ID: "rt_c2", FamilyID: "fam_c", AccountID: acc.ID, TenantID: "t1", SessionID: s3.ID, TokenHash: "rhc2", ExpiresAt: t0.Add(3 * time.Hour), CreatedAt: t0,
	}); err != nil || !ok {
		t.Fatalf("advanced revision rotation = (%v, %v), want (true, nil)", ok, err)
	}
	// Suspended account blocks rotation in MarkRefreshTokenUsedAndInsert!
	if _, err := store.UpdateAccountState(ctx, "t1", acc.ID, modid.StateSuspended, 2, t0.Add(3*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if ok, err := store.MarkRefreshTokenUsedAndInsert(ctx, "rt_c2", t0.Add(4*time.Minute), modid.RefreshToken{
		ID: "rt_c3", FamilyID: "fam_c", AccountID: acc.ID, TenantID: "t1", SessionID: s3.ID, TokenHash: "rhc3", ExpiresAt: t0.Add(4 * time.Hour), CreatedAt: t0,
	}); ok || !errors.Is(err, modid.ErrAccountSuspended) {
		t.Fatalf("suspended account rotation = (%v, %v), want (false, ErrAccountSuspended)", ok, err)
	}

	// MarkRefreshTokenUsedAndInsert on missing oldID returns (false, nil).
	if ok, err := store.MarkRefreshTokenUsedAndInsert(ctx, "no-such-rt", t0, modid.RefreshToken{}); err != nil || ok {
		t.Fatalf("missing oldID = (%v, %v), want (false, nil)", ok, err)
	}

	// Default AccountRevision normalization (<= 0 -> 1) and expired refresh token / expired session checks.
	if _, err := store.UpdateAccountState(ctx, "t1", acc.ID, modid.StateActive, 3, t0.Add(5*time.Minute)); err != nil {
		t.Fatal(err)
	}
	sExp := modid.Session{ID: "ses_exp", AccountID: acc.ID, TenantID: "t1", AccountRevision: 4, TokenHash: "shexp", ExpiresAt: t0.Add(-time.Minute), CreatedAt: t0, LastSeenAt: t0}
	if err := store.CreateSession(ctx, sExp); err != nil {
		t.Fatal(err)
	}
	rtExpSess := modid.RefreshToken{ID: "rt_expsess", FamilyID: "fam_expsess", AccountID: acc.ID, TenantID: "t1", SessionID: sExp.ID, AccountRevision: 0, TokenHash: "rhexpsess", ExpiresAt: t0.Add(time.Hour), CreatedAt: t0}
	if err := store.CreateRefreshToken(ctx, rtExpSess); err != nil {
		t.Fatal(err)
	}
	if ok, err := store.MarkRefreshTokenUsedAndInsert(ctx, rtExpSess.ID, t0, modid.RefreshToken{ID: "n1", FamilyID: "fam_expsess", AccountID: acc.ID, TenantID: "t1", SessionID: sExp.ID, TokenHash: "nh1", ExpiresAt: t0.Add(time.Hour), CreatedAt: t0}); ok || !errors.Is(err, modid.ErrSessionRevoked) {
		t.Fatalf("expired session rotation = (%v, %v), want ErrSessionRevoked", ok, err)
	}

	// Corrupt refresh token timestamps + closed DB error paths on new methods.
	sCorr := modid.Session{ID: "ses_corr", AccountID: acc.ID, TenantID: "t1", AccountRevision: 4, TokenHash: "shcorr", ExpiresAt: t0.Add(time.Hour), CreatedAt: t0, LastSeenAt: t0}
	if err := store.CreateSession(ctx, sCorr); err != nil {
		t.Fatal(err)
	}
	rtCorr := modid.RefreshToken{ID: "rt_corr", FamilyID: "fam_corr", AccountID: acc.ID, TenantID: "t1", SessionID: sCorr.ID, AccountRevision: 4, TokenHash: "rhcorr", ExpiresAt: t0.Add(time.Hour), CreatedAt: t0}
	if err := store.CreateRefreshToken(ctx, rtCorr); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ col, val string }{
		{"used_at", "bad-ts"},
		{"expires_at", "bad-ts"},
		{"created_at", "bad-ts"},
	} {
		_, _ = store.DB.ExecContext(ctx, "UPDATE pangolin_identity_refresh_tokens SET used_at = NULL, expires_at = ?, created_at = ? WHERE id = ?",
			dbport.TimestampParam(store.Dialect, t0.Add(time.Hour)), dbport.TimestampParam(store.Dialect, t0), rtCorr.ID)
		_, _ = store.DB.ExecContext(ctx, "UPDATE pangolin_identity_refresh_tokens SET "+tc.col+" = ? WHERE id = ?", tc.val, rtCorr.ID)
		if _, err := store.GetRefreshTokenByHash(ctx, rtCorr.TokenHash); err == nil {
			t.Fatalf("GetRefreshTokenByHash corrupt %s succeeded, want error", tc.col)
		}
		if tc.col == "expires_at" {
			if _, err := store.MarkRefreshTokenUsedAndInsert(ctx, rtCorr.ID, t0, rtCorr); err == nil {
				t.Fatalf("MarkRefreshTokenUsedAndInsert corrupt expires_at succeeded, want error")
			}
		}
	}

	// Corrupt session expires_at during MarkRefreshTokenUsedAndInsert.
	_, _ = store.DB.ExecContext(ctx, "UPDATE pangolin_identity_refresh_tokens SET used_at = NULL, expires_at = ?, created_at = ? WHERE id = ?",
		dbport.TimestampParam(store.Dialect, t0.Add(time.Hour)), dbport.TimestampParam(store.Dialect, t0), rtCorr.ID)
	_, _ = store.DB.ExecContext(ctx, "UPDATE pangolin_identity_sessions SET expires_at = 'bad-ts' WHERE id = ?", sCorr.ID)
	if _, err := store.MarkRefreshTokenUsedAndInsert(ctx, rtCorr.ID, t0, rtCorr); err == nil {
		t.Fatalf("MarkRefreshTokenUsedAndInsert corrupt session expires_at succeeded, want error")
	}

	// Closed DB errors for RevokeSession, RevokeRefreshFamily, AdvanceSessionRevision, UpdateLastTOTPStep.
	cleanup()
	if err := store.RevokeSession(ctx, "t1", "s1"); err == nil {
		t.Fatal("expected RevokeSession error on closed db")
	}
	if err := store.RevokeRefreshFamily(ctx, "fam_a"); err == nil {
		t.Fatal("expected RevokeRefreshFamily error on closed db")
	}
	if err := store.AdvanceSessionRevision(ctx, "t1", "u1", "s1", 1, 2); err == nil {
		t.Fatal("expected AdvanceSessionRevision error on closed db")
	}
	if err := store.UpdateLastTOTPStep(ctx, "t1", "u1", 99); err == nil {
		t.Fatal("expected UpdateLastTOTPStep error on closed db")
	}
}
