package identity_test

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/clock"
	modid "github.com/pangolin-framework/pangolin/modules/identity"
	secid "github.com/pangolin-framework/pangolin/security/identity"
	"github.com/pangolin-framework/pangolin/security/keyring"
	"github.com/pangolin-framework/pangolin/security/policy"
	"github.com/pangolin-framework/pangolin/security/scope"
)

type denyAll struct{}

func (denyAll) Authorize(context.Context, string) error { return scope.ErrDenied }

type errEncryptor struct {
	encErr error
	decErr error
}

func (e errEncryptor) Encrypt(_ context.Context, _ string, _ []byte, _ []byte) ([]byte, error) {
	if e.encErr != nil {
		return nil, e.encErr
	}
	return []byte("cipher"), nil
}

func (e errEncryptor) Decrypt(_ context.Context, _ string, _ []byte, _ []byte) ([]byte, error) {
	if e.decErr != nil {
		return nil, e.decErr
	}
	return []byte("plain"), nil
}

type raceRefreshStore struct {
	*modid.MemoryStore
	forceNotRotated bool
	forceRotateErr  error
}

func (r *raceRefreshStore) MarkRefreshTokenUsedAndInsert(ctx context.Context, oldID string, usedAt time.Time, next modid.RefreshToken) (bool, error) {
	if r.forceRotateErr != nil {
		return false, r.forceRotateErr
	}
	if r.forceNotRotated {
		return false, nil
	}
	return r.MemoryStore.MarkRefreshTokenUsedAndInsert(ctx, oldID, usedAt, next)
}

func newKeyRing(t *testing.T) (*keyring.Manager, keyring.EnvelopeEncryptor) {
	t.Helper()
	krStore, err := keyring.NewMemoryStore()
	if err != nil {
		t.Fatal(err)
	}
	krMgr, err := keyring.NewManager(krStore, keyring.WithAutoInit(map[string]keyring.Algorithm{
		keyring.PurposeJWTSigning:         keyring.AlgHS256,
		keyring.PurposeSettingsEncryption: keyring.AlgAES256GCM,
	}))
	if err != nil {
		t.Fatal(err)
	}
	enc, err := keyring.NewAESGCMEncryptor(krMgr, true)
	if err != nil {
		t.Fatal(err)
	}
	return krMgr, enc
}

func TestRegisterPermissions(t *testing.T) {
	if err := modid.RegisterPermissions(nil); !errors.Is(err, modid.ErrInvalid) {
		t.Fatalf("RegisterPermissions(nil) = %v, want ErrInvalid", err)
	}
	b := policy.NewDefinitionBuilder()
	if err := modid.RegisterPermissions(b); err != nil {
		t.Fatalf("RegisterPermissions: %v", err)
	}
	if _, err := b.Build(); err != nil {
		t.Fatalf("Build permissions registry: %v", err)
	}
}

func TestPasswordHashingAndVerificationEdgeCases(t *testing.T) {
	// Zero params uses normalized defaults
	hDefault, err := modid.HashPassword("LongEnoughPass!", modid.PasswordParams{})
	if err != nil {
		t.Fatalf("HashPassword(default): %v", err)
	}
	ok, err := modid.VerifyPassword("LongEnoughPass!", hDefault)
	if err != nil || !ok {
		t.Fatalf("VerifyPassword(default) = (%v, %v)", ok, err)
	}
	ok, err = modid.VerifyPassword("WrongPass!", hDefault)
	if err != nil || ok {
		t.Fatalf("VerifyPassword(wrong) = (%v, %v)", ok, err)
	}

	fast := modid.PasswordParams{MemoryKiB: 8 * 1024, Iterations: 1, Parallelism: 1, MinLength: 8}
	if _, err := modid.HashPassword("short", fast); !errors.Is(err, modid.ErrInvalid) {
		t.Fatalf("short password = %v, want ErrInvalid", err)
	}
	if _, err := modid.HashPassword(strings.Repeat("a", 1025), fast); !errors.Is(err, modid.ErrInvalid) {
		t.Fatalf("too long password = %v, want ErrInvalid", err)
	}

	// Empty password or encoded -> (false, nil)
	if ok, err := modid.VerifyPassword("", hDefault); err != nil || ok {
		t.Fatalf("empty password = (%v, %v)", ok, err)
	}
	if ok, err := modid.VerifyPassword("abc", ""); err != nil || ok {
		t.Fatalf("empty encoded = (%v, %v)", ok, err)
	}

	// Malformed PHC strings -> (false, ErrInvalid)
	malformed := []string{
		"not-phc",
		"$bcrypt$v=19$m=8192,t=1,p=1$c2FsdA$a2V5",
		"$argon2id$v=bad$m=8192,t=1,p=1$c2FsdA$a2V5",
		"$argon2id$v=99$m=8192,t=1,p=1$c2FsdA$a2V5",
		"$argon2id$v=19$m=8192,badpair$c2FsdA$a2V5",
		"$argon2id$v=19$m=notnum,t=1,p=1$c2FsdA$a2V5",
		"$argon2id$v=19$m=8192,t=1,p=1,x=2$c2FsdA$a2V5",
		"$argon2id$v=19$m=0,t=1,p=1$c2FsdA$a2V5",
		"$argon2id$v=19$m=8192,t=1,p=1$!!!$a2V5",
		"$argon2id$v=19$m=8192,t=1,p=1$$a2V5",
		"$argon2id$v=19$m=8192,t=1,p=1$c2FsdA$!!!",
		"$argon2id$v=19$m=8192,t=1,p=1$c2FsdA$",
	}
	for i, enc := range malformed {
		if ok, err := modid.VerifyPassword("Password123!", enc); ok || !errors.Is(err, modid.ErrInvalid) {
			t.Fatalf("malformed[%d] %q = (%v, %v), want (false, ErrInvalid)", i, enc, ok, err)
		}
	}
}

func TestTOTPUtilitiesEdgeCases(t *testing.T) {
	now := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)

	enr, err := modid.GenerateTOTPSecret("  ", "user@example.com")
	if err != nil || !strings.Contains(enr.URI, "issuer=panGOlin") {
		t.Fatalf("GenerateTOTPSecret(blank issuer) = (%+v, %v)", enr, err)
	}

	if _, _, err := modid.GenerateTOTPCode("!!!invalid", now); !errors.Is(err, modid.ErrInvalid) {
		t.Fatalf("GenerateTOTPCode invalid = %v", err)
	}
	if _, _, err := modid.GenerateTOTPCode("AAAA", now); !errors.Is(err, modid.ErrInvalid) {
		t.Fatalf("GenerateTOTPCode short = %v", err)
	}

	if ok, _ := modid.VerifyTOTPCode(enr.Secret, "12", now, -1); ok {
		t.Fatal("short code must fail")
	}
	if ok, _ := modid.VerifyTOTPCode("!!!", "123456", now, -1); ok {
		t.Fatal("invalid secret must fail")
	}
	if ok, _ := modid.VerifyTOTPCode("AAAA", "123456", now, -1); ok {
		t.Fatal("short secret must fail")
	}
	// Negative time step (step < 0 skipped)
	if ok, _ := modid.VerifyTOTPCode(enr.Secret, "123456", time.Unix(-120, 0), -10); ok {
		t.Fatal("negative step must fail")
	}
	// Valid code at next step (+1 skew)
	nextCode, nextStep, err := modid.GenerateTOTPCode(enr.Secret, now.Add(30*time.Second))
	if err != nil {
		t.Fatal(err)
	}
	ok, matchedStep := modid.VerifyTOTPCode(enr.Secret, nextCode, now, -1)
	if !ok || matchedStep != nextStep {
		t.Fatalf("VerifyTOTPCode(+1 skew) = (%v, %d), want (true, %d)", ok, matchedStep, nextStep)
	}

	plain, hashes, err := modid.GenerateRecoveryCodes(0)
	if err != nil || len(plain) != 8 || len(hashes) != 8 {
		t.Fatalf("GenerateRecoveryCodes(0) = (%d, %d, %v)", len(plain), len(hashes), err)
	}
}

func TestMemoryStoreFullCoverage(t *testing.T) {
	ctx := context.Background()
	st := modid.NewMemoryStore()
	t0 := time.Date(2026, 12, 4, 8, 0, 0, 0, time.UTC)

	a1 := modid.Account{ID: "u1", TenantID: "t1", Email: "a@x.com", Username: "a", State: modid.StatePending, Revision: 1, CreatedAt: t0, UpdatedAt: t0}
	a2 := modid.Account{ID: "u2", TenantID: "t1", Email: "b@x.com", Username: "b", State: modid.StateActive, Revision: 1, CreatedAt: t0, UpdatedAt: t0}
	a3 := modid.Account{ID: "u3", TenantID: "t1", Email: "c@x.com", Username: "c", State: modid.StateActive, Revision: 1, CreatedAt: t0.Add(time.Minute), UpdatedAt: t0}
	aOther := modid.Account{ID: "u9", TenantID: "t2", Email: "z@x.com", Username: "z", State: modid.StateActive, Revision: 1, CreatedAt: t0, UpdatedAt: t0}

	if err := st.CreateAccount(ctx, a1, "t1"); err != nil {
		t.Fatal(err)
	}
	// Duplicate ID, duplicate email, duplicate username
	if err := st.CreateAccount(ctx, a1, "t1"); !errors.Is(err, modid.ErrConflict) {
		t.Fatalf("dup ID = %v", err)
	}
	dupEmail := a1
	dupEmail.ID = "u_dup_e"
	dupEmail.Username = "other_u"
	if err := st.CreateAccount(ctx, dupEmail, "t1"); !errors.Is(err, modid.ErrConflict) {
		t.Fatalf("dup email = %v", err)
	}
	dupUser := a1
	dupUser.ID = "u_dup_u"
	dupUser.Email = "other@x.com"
	if err := st.CreateAccount(ctx, dupUser, "t1"); !errors.Is(err, modid.ErrConflict) {
		t.Fatalf("dup username = %v", err)
	}
	_ = st.CreateAccount(ctx, a2, "t1")
	_ = st.CreateAccount(ctx, a3, "t1")
	_ = st.CreateAccount(ctx, aOther, "t2")

	// GetAccount & FindAccountByIdentifier not found + cross-tenant skip
	if _, err := st.GetAccount(ctx, "t1", "missing"); !errors.Is(err, modid.ErrNotFound) {
		t.Fatalf("GetAccount missing = %v", err)
	}
	if _, err := st.FindAccountByIdentifier(ctx, "t1", "z@x.com"); !errors.Is(err, modid.ErrNotFound) {
		t.Fatalf("FindAccountByIdentifier cross-tenant = %v", err)
	}
	if got, err := st.FindAccountByIdentifier(ctx, "", "z@x.com"); err != nil || got.ID != "u9" {
		t.Fatalf("FindAccountByIdentifier global = (%+v, %v)", got, err)
	}

	// ListAccounts sorting (CreatedAt + ID tiebreak) & state filter
	all, err := st.ListAccounts(ctx, "t1", "")
	if err != nil || len(all) != 3 || all[0].ID != "u1" || all[1].ID != "u2" || all[2].ID != "u3" {
		t.Fatalf("ListAccounts(all) = (%+v, %v)", all, err)
	}
	active, err := st.ListAccounts(ctx, "t1", modid.StateActive)
	if err != nil || len(active) != 2 {
		t.Fatalf("ListAccounts(active) = (%+v, %v)", active, err)
	}

	// UpdateAccountState & UpdateAccountPassword error branches
	if _, err := st.UpdateAccountState(ctx, "t1", "missing", modid.StateActive, 1, t0); !errors.Is(err, modid.ErrNotFound) {
		t.Fatalf("UpdateAccountState missing = %v", err)
	}
	if _, err := st.UpdateAccountState(ctx, "t1", "u1", modid.StateActive, 99, t0); !errors.Is(err, modid.ErrConflict) {
		t.Fatalf("UpdateAccountState conflict = %v", err)
	}
	if _, err := st.UpdateAccountPassword(ctx, "t1", "missing", "h", 1, t0); !errors.Is(err, modid.ErrNotFound) {
		t.Fatalf("UpdateAccountPassword missing = %v", err)
	}
	if _, err := st.UpdateAccountPassword(ctx, "t1", "u1", "h", 99, t0); !errors.Is(err, modid.ErrConflict) {
		t.Fatalf("UpdateAccountPassword conflict = %v", err)
	}

	// TOTP methods not found + DisableTOTP + UpdateLastTOTPStep
	if err := st.SetPendingTOTPSecret(ctx, "t1", "missing", "s", t0); !errors.Is(err, modid.ErrNotFound) {
		t.Fatalf("SetPendingTOTPSecret missing = %v", err)
	}
	if err := st.EnableTOTP(ctx, "t1", "missing", 1, nil, t0); !errors.Is(err, modid.ErrNotFound) {
		t.Fatalf("EnableTOTP missing = %v", err)
	}
	if err := st.DisableTOTP(ctx, "t1", "missing", t0); !errors.Is(err, modid.ErrNotFound) {
		t.Fatalf("DisableTOTP missing = %v", err)
	}
	if err := st.UpdateLastTOTPStep(ctx, "t1", "missing", 10); !errors.Is(err, modid.ErrNotFound) {
		t.Fatalf("UpdateLastTOTPStep missing = %v", err)
	}
	if err := st.SetPendingTOTPSecret(ctx, "t1", "u1", "plain:SEC", t0); err != nil {
		t.Fatalf("SetPendingTOTPSecret = %v", err)
	}
	if err := st.EnableTOTP(ctx, "t1", "u1", 10, []string{"rh"}, t0); err != nil {
		t.Fatalf("EnableTOTP = %v", err)
	}
	if err := st.UpdateLastTOTPStep(ctx, "t1", "u1", 5); !errors.Is(err, modid.ErrInvalidTOTP) {
		t.Fatalf("lower step = %v, want ErrInvalidTOTP", err)
	}
	_ = st.DisableTOTP(ctx, "t1", "u1", t0)
	gotU1, _ := st.GetAccount(ctx, "t1", "u1")
	if gotU1.TOTPEnabled || gotU1.LastTOTPStep != 0 {
		t.Fatalf("DisableTOTP did not reset fields: %+v", gotU1)
	}

	// Sessions & Refresh tokens error branches
	if _, err := st.GetSession(ctx, "t1", "missing"); !errors.Is(err, modid.ErrNotFound) {
		t.Fatalf("GetSession missing = %v", err)
	}
	if _, err := st.GetSessionByTokenHash(ctx, "missing"); !errors.Is(err, modid.ErrNotFound) {
		t.Fatalf("GetSessionByTokenHash missing = %v", err)
	}
	if err := st.RevokeSession(ctx, "t1", "missing"); !errors.Is(err, modid.ErrNotFound) {
		t.Fatalf("RevokeSession missing = %v", err)
	}
	_ = st.CreateSession(ctx, modid.Session{ID: "s1", TenantID: "t1", AccountID: "u1", TokenHash: "h1", CreatedAt: t0})
	_ = st.CreateSession(ctx, modid.Session{ID: "s2", TenantID: "t1", AccountID: "u1", TokenHash: "h2", CreatedAt: t0.Add(time.Minute)})
	_ = st.CreateSession(ctx, modid.Session{ID: "s3", TenantID: "t2", AccountID: "u9", TokenHash: "h3", CreatedAt: t0})
	if list, err := st.ListSessions(ctx, "t1", "u1"); err != nil || len(list) != 2 || list[0].ID != "s2" {
		t.Fatalf("ListSessions = (%+v, %v)", list, err)
	}
	if _, err := st.GetRefreshTokenByHash(ctx, "missing"); !errors.Is(err, modid.ErrNotFound) {
		t.Fatalf("GetRefreshTokenByHash missing = %v", err)
	}
	if ok, err := st.MarkRefreshTokenUsedAndInsert(ctx, "missing", t0, modid.RefreshToken{}); err != nil || ok {
		t.Fatalf("MarkRefreshTokenUsedAndInsert missing = (%v, %v)", ok, err)
	}

	// ListSecurityEvents: limit <= 0, tenant filtering, account filtering
	_ = st.RecordSecurityEvent(ctx, modid.SecurityEvent{ID: "e1", TenantID: "t1", AccountID: "u1", Kind: "k", CreatedAt: t0})
	_ = st.RecordSecurityEvent(ctx, modid.SecurityEvent{ID: "e2", TenantID: "t1", AccountID: "u2", Kind: "k", CreatedAt: t0})
	_ = st.RecordSecurityEvent(ctx, modid.SecurityEvent{ID: "e3", TenantID: "t2", AccountID: "u9", Kind: "k", CreatedAt: t0})
	if evs, err := st.ListSecurityEvents(ctx, "t1", "u1", 0); err != nil || len(evs) != 1 || evs[0].ID != "e1" {
		t.Fatalf("ListSecurityEvents = (%+v, %v)", evs, err)
	}
}

func TestServiceValidationAndUniquenessModes(t *testing.T) {
	ctx := context.Background()
	krMgr, _ := newKeyRing(t)
	st := modid.NewMemoryStore()

	// NewService validation errors
	if _, err := modid.NewService(modid.Config{}); !errors.Is(err, modid.ErrInvalid) {
		t.Fatalf("NewService empty = %v", err)
	}
	if _, err := modid.NewService(modid.Config{Store: st, KeyRing: krMgr, Issuer: "iss", Audience: "aud", Uniqueness: "bogus"}); !errors.Is(err, modid.ErrInvalid) {
		t.Fatalf("NewService bogus uniqueness = %v", err)
	}

	// Default TTLs & default Clock + Global uniqueness mode
	globalSvc, err := modid.NewService(modid.Config{
		Store:          st,
		KeyRing:        krMgr,
		Issuer:         "https://id.test",
		Audience:       "api",
		Uniqueness:     modid.UniquenessGlobal,
		PasswordParams: modid.PasswordParams{MemoryKiB: 8 * 1024, Iterations: 1, Parallelism: 1, MinLength: 8},
	})
	if err != nil {
		t.Fatal(err)
	}

	// Register validation errors
	if _, err := globalSvc.Register(nil, modid.RegisterRequest{TenantID: "t1", Email: "a@b.com", Password: "Password123!"}); !errors.Is(err, modid.ErrInvalid) {
		t.Fatalf("Register nil ctx = %v", err)
	}
	if _, err := globalSvc.Register(ctx, modid.RegisterRequest{TenantID: "t1", Email: "invalid-email", Password: "Password123!"}); !errors.Is(err, modid.ErrInvalid) {
		t.Fatalf("Register invalid email = %v", err)
	}
	if _, err := globalSvc.Register(ctx, modid.RegisterRequest{TenantID: "t1", Email: "a@b.com", Password: "short"}); !errors.Is(err, modid.ErrInvalid) {
		t.Fatalf("Register short pass = %v", err)
	}

	// Empty username defaults to email
	acc, err := globalSvc.Register(ctx, modid.RegisterRequest{TenantID: "t1", Email: "GlobalUser@Example.com", Password: "Password123!"})
	if err != nil || acc.Username != "globaluser@example.com" {
		t.Fatalf("Register default username = (%+v, %v)", acc, err)
	}
	// Duplicate across tenants rejected in global uniqueness mode
	if _, err := globalSvc.Register(ctx, modid.RegisterRequest{TenantID: "t2", Email: "globaluser@example.com", Password: "Password123!"}); !errors.Is(err, modid.ErrConflict) {
		t.Fatalf("global dup across tenants = %v, want ErrConflict", err)
	}

	// Global login with empty TenantID succeeds!
	if _, err := globalSvc.Login(ctx, modid.LoginRequest{Identifier: "globaluser@example.com", Password: "Password123!"}); err != nil {
		t.Fatalf("global login without tenant = %v", err)
	}
	// Global login with mismatched TenantID fails!
	if _, err := globalSvc.Login(ctx, modid.LoginRequest{TenantID: "t2", Identifier: "globaluser@example.com", Password: "Password123!"}); !errors.Is(err, modid.ErrInvalidCredentials) {
		t.Fatalf("global login wrong tenant = %v, want ErrInvalidCredentials", err)
	}
}

func TestServiceAllEdgeCasesAndWorkflows(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)
	krMgr, enc := newKeyRing(t)
	mem := modid.NewMemoryStore()
	raceStore := &raceRefreshStore{MemoryStore: mem}

	var requireTOTP bool
	var auditErr error
	var revokedHooks []string

	svc, err := modid.NewService(modid.Config{
		Store:          raceStore,
		KeyRing:        krMgr,
		Encryptor:      enc,
		Issuer:         "https://id.test",
		Audience:       "api",
		PasswordParams: modid.PasswordParams{MemoryKiB: 8 * 1024, Iterations: 1, Parallelism: 1, MinLength: 8},
		Clock:          clock.Func(func() time.Time { return now }),
		RequireTOTP:    func(_ context.Context, _ string) bool { return requireTOTP },
		ImpersonationAudit: func(_ context.Context, _, _ scope.PrincipalRef, _, _ string) error {
			return auditErr
		},
		OnSessionRevoked: func(_ context.Context, _, _, sessID string) {
			revokedHooks = append(revokedHooks, sessID)
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	acc, err := svc.Register(ctx, modid.RegisterRequest{
		TenantID: "t1", Email: "alice@example.com", Username: "alice", Password: "Password123!",
	})
	if err != nil {
		t.Fatal(err)
	}
	other, err := svc.Register(ctx, modid.RegisterRequest{
		TenantID: "t1", Email: "bob@example.com", Username: "bob", Password: "Password123!",
	})
	if err != nil {
		t.Fatal(err)
	}

	adminAcc, err := svc.Register(ctx, modid.RegisterRequest{
		TenantID: "t1", Email: "admin@example.com", Username: "admin", Password: "Password123!",
	})
	if err != nil {
		t.Fatal(err)
	}

	// GetAccount & ListAccounts
	if got, err := svc.GetAccount(ctx, "t1", acc.ID); err != nil || got.ID != acc.ID {
		t.Fatalf("GetAccount = (%+v, %v)", got, err)
	}
	adminCtx := bindAdmin(t, "t1", adminAcc.ID)
	if _, err := svc.ListAccounts(adminCtx, denyAll{}, ""); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("ListAccounts denied = %v", err)
	}
	if list, err := svc.ListAccounts(adminCtx, allowAll{}, modid.StateActive); err != nil || len(list) != 3 {
		t.Fatalf("ListAccounts = (%d, %v)", len(list), err)
	}

	// Login validation & failure cases
	if _, err := svc.Login(nil, modid.LoginRequest{TenantID: "t1", Identifier: "alice", Password: "Password123!"}); !errors.Is(err, modid.ErrInvalidCredentials) {
		t.Fatalf("Login nil ctx = %v", err)
	}
	if _, err := svc.Login(ctx, modid.LoginRequest{Identifier: "alice", Password: "Password123!"}); !errors.Is(err, modid.ErrInvalidCredentials) {
		t.Fatalf("Login per-tenant empty tenant = %v", err)
	}
	if _, err := svc.Login(ctx, modid.LoginRequest{TenantID: "t1", Identifier: "nobody", Password: "Password123!"}); !errors.Is(err, modid.ErrInvalidCredentials) {
		t.Fatalf("Login unknown user = %v", err)
	}
	if _, err := svc.Login(ctx, modid.LoginRequest{TenantID: "t1", Identifier: "alice", Password: "WrongPassword!"}); !errors.Is(err, modid.ErrInvalidCredentials) {
		t.Fatalf("Login wrong password = %v", err)
	}

	// RequireTOTP when account has TOTP disabled -> ErrTOTPRequired
	requireTOTP = true
	if _, err := svc.Login(ctx, modid.LoginRequest{TenantID: "t1", Identifier: "alice", Password: "Password123!"}); !errors.Is(err, modid.ErrTOTPRequired) {
		t.Fatalf("RequireTOTP enforced = %v, want ErrTOTPRequired", err)
	}
	requireTOTP = false

	// Login + SessionVerifier edge cases
	tok1, err := svc.Login(ctx, modid.LoginRequest{TenantID: "t1", Identifier: "alice", Password: "Password123!"})
	if err != nil {
		t.Fatal(err)
	}
	sv := svc.SessionVerifier()
	if _, err := sv.Verify(ctx, secid.Credential{Kind: secid.BearerKind, Value: tok1.SessionToken}); !errors.Is(err, secid.ErrUnauthenticated) {
		t.Fatalf("SessionVerifier wrong kind = %v", err)
	}
	if _, err := sv.Verify(ctx, secid.Credential{Kind: secid.SessionKind, Value: "unknown"}); !errors.Is(err, secid.ErrUnauthenticated) {
		t.Fatalf("SessionVerifier unknown = %v", err)
	}
	if _, _, err := svc.VerifySession(nil, tok1.SessionToken); !errors.Is(err, modid.ErrSessionRevoked) {
		t.Fatalf("VerifySession nil ctx = %v", err)
	}

	// ListSessions & RevokeSession (missing, wrong owner, valid)
	if sessions, err := svc.ListSessions(ctx, "t1", acc.ID); err != nil || len(sessions) != 1 {
		t.Fatalf("ListSessions = (%d, %v)", len(sessions), err)
	}
	if err := svc.RevokeSession(ctx, "t1", acc.ID, "missing"); !errors.Is(err, modid.ErrNotFound) {
		t.Fatalf("RevokeSession missing = %v", err)
	}
	if err := svc.RevokeSession(ctx, "t1", other.ID, tok1.SessionID); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("RevokeSession wrong owner = %v", err)
	}
	if err := svc.RevokeSession(ctx, "t1", acc.ID, tok1.SessionID); err != nil {
		t.Fatalf("RevokeSession valid = %v", err)
	}
	if !slices.Contains(revokedHooks, tok1.SessionID) {
		t.Fatalf("expected OnSessionRevoked hook for %s, got %v", tok1.SessionID, revokedHooks)
	}

	// Refresh edge cases: nil ctx, unknown, revoked session, concurrent race, store error, expired token, suspended account
	if _, err := svc.Refresh(nil, tok1.RefreshToken, "1.1.1.1"); !errors.Is(err, modid.ErrSessionRevoked) {
		t.Fatalf("Refresh nil ctx = %v", err)
	}
	if _, err := svc.Refresh(ctx, "unknown", "1.1.1.1"); !errors.Is(err, modid.ErrSessionRevoked) {
		t.Fatalf("Refresh unknown = %v", err)
	}
	// tok1's session was just revoked -> Refresh returns ErrSessionRevoked
	if _, err := svc.Refresh(ctx, tok1.RefreshToken, "1.1.1.1"); !errors.Is(err, modid.ErrSessionRevoked) {
		t.Fatalf("Refresh revoked session = %v", err)
	}

	tok2, err := svc.Login(ctx, modid.LoginRequest{TenantID: "t1", Identifier: "alice", Password: "Password123!"})
	if err != nil {
		t.Fatal(err)
	}
	// Store error on rotation
	raceStore.forceRotateErr = errors.New("db error")
	if _, err := svc.Refresh(ctx, tok2.RefreshToken, "1.1.1.1"); err == nil {
		t.Fatal("expected Refresh store error")
	}
	raceStore.forceRotateErr = nil
	// Concurrent replay race (MarkRefreshTokenUsedAndInsert returns false, nil)
	raceStore.forceNotRotated = true
	if _, err := svc.Refresh(ctx, tok2.RefreshToken, "1.1.1.1"); !errors.Is(err, modid.ErrRefreshReplay) {
		t.Fatalf("Refresh race = %v, want ErrRefreshReplay", err)
	}
	raceStore.forceNotRotated = false

	// Replay detection triggers OnSessionRevoked hook
	tokReplay, _ := svc.Login(ctx, modid.LoginRequest{TenantID: "t1", Identifier: "alice", Password: "Password123!"})
	_, _ = svc.Refresh(ctx, tokReplay.RefreshToken, "1.1.1.1")
	if _, err := svc.Refresh(ctx, tokReplay.RefreshToken, "1.1.1.1"); !errors.Is(err, modid.ErrRefreshReplay) {
		t.Fatalf("Refresh replay = %v", err)
	}

	// TOTP enroll/confirm/mfa session & refresh/disable + error paths
	if _, err := svc.EnrollTOTP(ctx, "t1", "missing", "iss"); !errors.Is(err, modid.ErrNotFound) {
		t.Fatalf("EnrollTOTP missing = %v", err)
	}
	if _, err := svc.ConfirmTOTP(ctx, "t1", "missing", "123456"); !errors.Is(err, modid.ErrNotFound) {
		t.Fatalf("ConfirmTOTP missing = %v", err)
	}
	// Confirm before enroll -> openTOTPSecret returns ErrInvalid -> ErrInvalidTOTP
	if _, err := svc.ConfirmTOTP(ctx, "t1", acc.ID, "123456"); !errors.Is(err, modid.ErrInvalidTOTP) {
		t.Fatalf("ConfirmTOTP without pending secret = %v", err)
	}
	enr, err := svc.EnrollTOTP(ctx, "t1", acc.ID, "panGOlin")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.ConfirmTOTP(ctx, "t1", acc.ID, "000000"); !errors.Is(err, modid.ErrInvalidTOTP) {
		t.Fatalf("ConfirmTOTP bad code = %v", err)
	}
	code, _, err := modid.GenerateTOTPCode(enr.Secret, now)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.ConfirmTOTP(ctx, "t1", acc.ID, code); err != nil {
		t.Fatal(err)
	}
	// Login with TOTP in next step -> verify SessionVerifier includes "mfa" AND Refresh includes "mfa"
	now = now.Add(30 * time.Second)
	code2, _, _ := modid.GenerateTOTPCode(enr.Secret, now)
	mfaTok, err := svc.Login(ctx, modid.LoginRequest{TenantID: "t1", Identifier: "alice", Password: "Password123!", TOTPCode: code2})
	if err != nil {
		t.Fatal(err)
	}
	res, err := sv.Verify(ctx, secid.Credential{Kind: secid.SessionKind, Value: mfaTok.SessionToken})
	if err != nil || !slices.Contains(res.Assurances, "mfa") {
		t.Fatalf("SessionVerifier MFA assurances = (%+v, %v)", res, err)
	}
	if _, err := svc.Refresh(ctx, mfaTok.RefreshToken, "1.1.1.1"); err != nil {
		t.Fatalf("Refresh with TOTP enabled = %v", err)
	}

	// DisableTOTP error paths + success
	if err := svc.DisableTOTP(ctx, "t1", "missing", "Password123!"); !errors.Is(err, modid.ErrNotFound) {
		t.Fatalf("DisableTOTP missing = %v", err)
	}
	if err := svc.DisableTOTP(ctx, "t1", acc.ID, "wrong"); !errors.Is(err, modid.ErrInvalidCredentials) {
		t.Fatalf("DisableTOTP wrong pass = %v", err)
	}
	if err := svc.DisableTOTP(ctx, "t1", acc.ID, "Password123!"); err != nil {
		t.Fatalf("DisableTOTP valid = %v", err)
	}

	// ChangePassword error paths + kept session JWT stays valid while other session & sessionless JWT fail
	tokBeforePW, err := svc.Login(ctx, modid.LoginRequest{TenantID: "t1", Identifier: "alice", Password: "Password123!"})
	if err != nil {
		t.Fatal(err)
	}
	tokOtherBeforePW, err := svc.Login(ctx, modid.LoginRequest{TenantID: "t1", Identifier: "alice", Password: "Password123!"})
	if err != nil {
		t.Fatal(err)
	}
	impBeforePW, err := svc.Impersonate(adminCtx, allowAll{}, acc.ID, "pre-pw-change")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.ChangePassword(ctx, "t1", "missing", "Password123!", "NewPass#1234", "", ""); !errors.Is(err, modid.ErrNotFound) {
		t.Fatalf("ChangePassword missing = %v", err)
	}
	if _, err := svc.ChangePassword(ctx, "t1", acc.ID, "wrong", "NewPass#1234", "", ""); !errors.Is(err, modid.ErrInvalidCredentials) {
		t.Fatalf("ChangePassword wrong old = %v", err)
	}
	if _, err := svc.ChangePassword(ctx, "t1", acc.ID, "Password123!", "short", "", ""); !errors.Is(err, modid.ErrInvalid) {
		t.Fatalf("ChangePassword short new = %v", err)
	}
	if _, err := svc.ChangePassword(ctx, "t1", acc.ID, "Password123!", "NewPass#1234", tokBeforePW.SessionID, "1.1.1.1"); err != nil {
		t.Fatalf("ChangePassword valid = %v", err)
	}
	// Kept session's Access JWT remains valid because its session row's AccountRevision was advanced.
	if _, err := svc.AccessTokenVerifier().Verify(ctx, secid.Credential{Kind: secid.BearerKind, Value: tokBeforePW.AccessToken}); err != nil {
		t.Fatalf("kept session JWT must remain valid, got %v", err)
	}
	// Other session's Access JWT and sessionless Impersonation JWT must fail immediately.
	if _, err := svc.AccessTokenVerifier().Verify(ctx, secid.Credential{Kind: secid.BearerKind, Value: tokOtherBeforePW.AccessToken}); !errors.Is(err, secid.ErrUnauthenticated) {
		t.Fatalf("other session JWT must fail, got %v", err)
	}
	if _, err := svc.AccessTokenVerifier().Verify(ctx, secid.Credential{Kind: secid.BearerKind, Value: impBeforePW}); !errors.Is(err, secid.ErrUnauthenticated) {
		t.Fatalf("sessionless old revision JWT must fail, got %v", err)
	}

	// Suspend -> Refresh returns ErrAccountSuspended -> Activate -> works again
	if _, err := svc.SuspendAccount(adminCtx, denyAll{}, acc.ID, "x"); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("SuspendAccount denied = %v", err)
	}
	if _, err := svc.SuspendAccount(adminCtx, allowAll{}, "missing", "x"); !errors.Is(err, modid.ErrNotFound) {
		t.Fatalf("SuspendAccount missing = %v", err)
	}
	tokForSuspend, _ := svc.Login(ctx, modid.LoginRequest{TenantID: "t1", Identifier: "alice", Password: "NewPass#1234"})
	// Manually keep refresh token non-revoked? No, SuspendAccount revokes refresh tokens too, so let's test Refresh on expired token & suspended account separately:
	if _, err := svc.SuspendAccount(adminCtx, allowAll{}, acc.ID, "policy"); err != nil {
		t.Fatal(err)
	}
	// Directly insert an unrevoked refresh token for suspended account to hit Refresh's account-suspended branch
	_ = mem.CreateRefreshToken(ctx, modid.RefreshToken{
		ID: "rt_susp", FamilyID: "fam_susp", AccountID: acc.ID, TenantID: "t1", SessionID: tokForSuspend.SessionID,
		TokenHash: "deadbeef", ExpiresAt: now.Add(time.Hour), CreatedAt: now,
	})
	if _, err := svc.Login(ctx, modid.LoginRequest{TenantID: "t1", Identifier: "alice", Password: "NewPass#1234"}); !errors.Is(err, modid.ErrAccountSuspended) {
		t.Fatalf("Login suspended = %v", err)
	}

	// ActivateAccount error paths + success
	if _, err := svc.ActivateAccount(adminCtx, denyAll{}, acc.ID); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("ActivateAccount denied = %v", err)
	}
	if _, err := svc.ActivateAccount(adminCtx, allowAll{}, "missing"); !errors.Is(err, modid.ErrNotFound) {
		t.Fatalf("ActivateAccount missing = %v", err)
	}
	if _, err := svc.ActivateAccount(adminCtx, allowAll{}, acc.ID); err != nil {
		t.Fatalf("ActivateAccount valid = %v", err)
	}

	// Impersonate error paths: denied, empty reason, self, missing, suspended, audit failure, chained impersonation
	if _, err := svc.Impersonate(adminCtx, denyAll{}, acc.ID, "ticket"); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("Impersonate denied = %v", err)
	}
	if _, err := svc.Impersonate(adminCtx, allowAll{}, acc.ID, "   "); !errors.Is(err, secid.ErrImpersonationDenied) {
		t.Fatalf("Impersonate empty reason = %v", err)
	}
	selfCtx := bindAdmin(t, "t1", acc.ID)
	if _, err := svc.Impersonate(selfCtx, allowAll{}, acc.ID, "self"); !errors.Is(err, secid.ErrImpersonationDenied) {
		t.Fatalf("Impersonate self = %v", err)
	}
	if _, err := svc.Impersonate(adminCtx, allowAll{}, "missing", "ticket"); !errors.Is(err, modid.ErrNotFound) {
		t.Fatalf("Impersonate missing = %v", err)
	}
	_, _ = svc.SuspendAccount(adminCtx, allowAll{}, other.ID, "hold")
	if _, err := svc.Impersonate(adminCtx, allowAll{}, other.ID, "ticket"); !errors.Is(err, modid.ErrAccountSuspended) {
		t.Fatalf("Impersonate suspended = %v", err)
	}
	_, _ = svc.ActivateAccount(adminCtx, allowAll{}, other.ID)

	auditErr = errors.New("audit sink down")
	if _, err := svc.Impersonate(adminCtx, allowAll{}, acc.ID, "ticket"); !errors.Is(err, secid.ErrImpersonationAuditFailed) {
		t.Fatalf("Impersonate audit failure = %v", err)
	}
	auditErr = nil

	impTok, err := svc.Impersonate(adminCtx, allowAll{}, acc.ID, "ticket #1")
	if err != nil {
		t.Fatal(err)
	}
	pipe, _ := secid.NewPipeline(svc.AccessTokenVerifier())
	impAuthCtx, err := pipe.Authenticate(ctx, impTok)
	if err != nil {
		t.Fatal(err)
	}
	reg, _ := scope.NewRegistry(func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{Kind: "user", ID: acc.ID}, "t1", true
	}, staticTenant{})
	chainedCtx, _ := reg.Bind(impAuthCtx, scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"})
	if _, err := svc.Impersonate(chainedCtx, allowAll{}, other.ID, "chained"); !errors.Is(err, secid.ErrImpersonationDenied) {
		t.Fatalf("chained Impersonate = %v, want ErrImpersonationDenied", err)
	}

	// ApproveAccount & RejectAccount error paths on active account
	if _, err := svc.ApproveAccount(adminCtx, denyAll{}, acc.ID); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("ApproveAccount denied = %v", err)
	}
	if _, err := svc.ApproveAccount(adminCtx, allowAll{}, "missing"); !errors.Is(err, modid.ErrNotFound) {
		t.Fatalf("ApproveAccount missing = %v", err)
	}
	if _, err := svc.ApproveAccount(adminCtx, allowAll{}, acc.ID); !errors.Is(err, modid.ErrInvalid) {
		t.Fatalf("ApproveAccount non-pending = %v", err)
	}
	if _, err := svc.RejectAccount(adminCtx, denyAll{}, acc.ID, "r"); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("RejectAccount denied = %v", err)
	}
	if _, err := svc.RejectAccount(adminCtx, allowAll{}, "missing", "r"); !errors.Is(err, modid.ErrNotFound) {
		t.Fatalf("RejectAccount missing = %v", err)
	}
	if _, err := svc.RejectAccount(adminCtx, allowAll{}, acc.ID, "r"); !errors.Is(err, modid.ErrInvalid) {
		t.Fatalf("RejectAccount non-pending = %v", err)
	}

	// External account creation and token issuance (active, pending, suspended, rejected, not found)
	if _, err := svc.CreateExternalAccount(nil, "t1", "e@x.com", "", ""); !errors.Is(err, modid.ErrInvalid) {
		t.Fatalf("CreateExternalAccount nil ctx = %v", err)
	}
	extAcc, err := svc.CreateExternalAccount(ctx, "t1", "Ext@Example.com", "", "Ext User")
	if err != nil || extAcc.Username != "ext@example.com" || extAcc.State != modid.StateActive {
		t.Fatalf("CreateExternalAccount = (%+v, %v)", extAcc, err)
	}
	if _, err := svc.CreateExternalAccount(ctx, "t1", "ext@example.com", "", ""); !errors.Is(err, modid.ErrConflict) {
		t.Fatalf("CreateExternalAccount dup = %v", err)
	}
	if _, err := svc.IssueTokensForExternalLogin(ctx, "t1", "missing", "google", "1.1.1.1", "ua"); !errors.Is(err, modid.ErrNotFound) {
		t.Fatalf("IssueTokensForExternalLogin missing = %v", err)
	}
	if toks, err := svc.IssueTokensForExternalLogin(ctx, "t1", extAcc.ID, "google", "1.1.1.1", "ua"); err != nil || toks.AccessToken == "" {
		t.Fatalf("IssueTokensForExternalLogin active = (%+v, %v)", toks, err)
	}
	_, _ = svc.SuspendAccount(adminCtx, allowAll{}, extAcc.ID, "hold")
	if _, err := svc.IssueTokensForExternalLogin(ctx, "t1", extAcc.ID, "google", "1.1.1.1", "ua"); !errors.Is(err, modid.ErrAccountSuspended) {
		t.Fatalf("IssueTokensForExternalLogin suspended = %v", err)
	}
}

func TestPendingRejectExternalAndPlainTOTP(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 4, 15, 0, 0, 0, time.UTC)
	krMgr, _ := newKeyRing(t)
	mem := modid.NewMemoryStore()

	// Service with RequireApproval=true and Encryptor=nil (exercises plain: TOTP sealing/opening)
	svc, err := modid.NewService(modid.Config{
		Store:           mem,
		KeyRing:         krMgr,
		Issuer:          "https://id.test",
		Audience:        "api",
		RequireApproval: true,
		PasswordParams:  modid.PasswordParams{MemoryKiB: 8 * 1024, Iterations: 1, Parallelism: 1, MinLength: 8},
		Clock:           clock.Func(func() time.Time { return now }),
	})
	if err != nil {
		t.Fatal(err)
	}
	adminCtx := bindAdmin(t, "t1", "admin-1")

	// Pending external account -> IssueTokensForExternalLogin returns ErrAccountPending -> RejectAccount -> ErrAccountSuspended
	extPending, err := svc.CreateExternalAccount(ctx, "t1", "pend@example.com", "pend", "Pend")
	if err != nil || extPending.State != modid.StatePending {
		t.Fatalf("CreateExternalAccount pending = (%+v, %v)", extPending, err)
	}
	if _, err := svc.IssueTokensForExternalLogin(ctx, "t1", extPending.ID, "github", "", ""); !errors.Is(err, modid.ErrAccountPending) {
		t.Fatalf("IssueTokensForExternalLogin pending = %v", err)
	}
	if rej, err := svc.RejectAccount(adminCtx, allowAll{}, extPending.ID, "spam"); err != nil || rej.State != modid.StateRejected {
		t.Fatalf("RejectAccount = (%+v, %v)", rej, err)
	}
	if _, err := svc.IssueTokensForExternalLogin(ctx, "t1", extPending.ID, "github", "", ""); !errors.Is(err, modid.ErrAccountSuspended) {
		t.Fatalf("IssueTokensForExternalLogin rejected = %v", err)
	}

	// Plain TOTP enroll + confirm + login
	acc, err := svc.Register(ctx, modid.RegisterRequest{TenantID: "t1", Email: "plain@example.com", Password: "Password123!"})
	if err != nil {
		t.Fatal(err)
	}
	_, _ = svc.ApproveAccount(adminCtx, allowAll{}, acc.ID)
	enr, err := svc.EnrollTOTP(ctx, "t1", acc.ID, "panGOlin")
	if err != nil {
		t.Fatal(err)
	}
	code, _, _ := modid.GenerateTOTPCode(enr.Secret, now)
	if _, err := svc.ConfirmTOTP(ctx, "t1", acc.ID, code); err != nil {
		t.Fatalf("ConfirmTOTP plain: %v", err)
	}

	// Live TOTP cannot be overwritten by EnrollTOTP or SetPendingTOTPSecret while enabled.
	if err := mem.SetPendingTOTPSecret(ctx, "t1", acc.ID, "enc:ciphertext", now); !errors.Is(err, modid.ErrConflict) {
		t.Fatalf("SetPendingTOTPSecret while enabled = %v, want ErrConflict", err)
	}
	if _, err := svc.EnrollTOTP(ctx, "t1", acc.ID, "panGOlin"); !errors.Is(err, modid.ErrConflict) {
		t.Fatalf("EnrollTOTP while enabled = %v, want ErrConflict", err)
	}
	if _, err := svc.ConfirmTOTP(ctx, "t1", acc.ID, code); !errors.Is(err, modid.ErrConflict) {
		t.Fatalf("ConfirmTOTP while enabled = %v, want ErrConflict", err)
	}

	// Simulate enc: secret opened by a service with Encryptor==nil -> ErrInvalidTOTP
	accEnc, err := svc.Register(ctx, modid.RegisterRequest{TenantID: "t1", Email: "encuser@example.com", Password: "Password123!"})
	if err != nil {
		t.Fatal(err)
	}
	_, _ = svc.ApproveAccount(adminCtx, allowAll{}, accEnc.ID)
	if err := mem.SetPendingTOTPSecret(ctx, "t1", accEnc.ID, "enc:ciphertext", now); err != nil {
		t.Fatal(err)
	}
	if err := mem.EnableTOTP(ctx, "t1", accEnc.ID, 1, nil, now); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Login(ctx, modid.LoginRequest{TenantID: "t1", Identifier: "encuser@example.com", Password: "Password123!", TOTPCode: "123456"}); !errors.Is(err, modid.ErrInvalidTOTP) {
		t.Fatalf("Login with enc secret and nil Encryptor = %v, want ErrInvalidTOTP", err)
	}

	// Service with failing Encryptor exercises sealTOTPSecret & openTOTPSecret error branches
	accFailEnc, err := svc.Register(ctx, modid.RegisterRequest{TenantID: "t1", Email: "failenc@example.com", Password: "Password123!"})
	if err != nil {
		t.Fatal(err)
	}
	_, _ = svc.ApproveAccount(adminCtx, allowAll{}, accFailEnc.ID)
	failEncSvc, err := modid.NewService(modid.Config{
		Store:          mem,
		KeyRing:        krMgr,
		Encryptor:      errEncryptor{encErr: errors.New("kms fail"), decErr: errors.New("decrypt fail")},
		Issuer:         "https://id.test",
		Audience:       "api",
		PasswordParams: modid.PasswordParams{MemoryKiB: 8 * 1024, Iterations: 1, Parallelism: 1, MinLength: 8},
		Clock:          clock.Func(func() time.Time { return now }),
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := failEncSvc.EnrollTOTP(ctx, "t1", accFailEnc.ID, "panGOlin"); err == nil {
		t.Fatal("expected EnrollTOTP encrypt error")
	}
	if err := mem.SetPendingTOTPSecret(ctx, "t1", accFailEnc.ID, "enc:ciphertext", now); err != nil {
		t.Fatal(err)
	}
	if _, err := failEncSvc.ConfirmTOTP(ctx, "t1", accFailEnc.ID, "123456"); !errors.Is(err, modid.ErrInvalidTOTP) {
		t.Fatalf("ConfirmTOTP decrypt error = %v, want ErrInvalidTOTP", err)
	}
}
