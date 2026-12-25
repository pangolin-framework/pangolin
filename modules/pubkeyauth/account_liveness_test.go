package pubkeyauth_test

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/clock"
	modid "github.com/pangolin-framework/pangolin/modules/identity"
	iddb "github.com/pangolin-framework/pangolin/modules/identity/database"
	"github.com/pangolin-framework/pangolin/modules/pubkeyauth"
	pkdb "github.com/pangolin-framework/pangolin/modules/pubkeyauth/database"
	"github.com/pangolin-framework/pangolin/persistence/migration"
	"github.com/pangolin-framework/pangolin/persistence/sqlite"
	secid "github.com/pangolin-framework/pangolin/security/identity"
	"github.com/pangolin-framework/pangolin/security/keyring"
	"github.com/pangolin-framework/pangolin/security/scope"
)

type membershipStub struct {
	rev string
	err error
}

type cancelOnGetKeyStore struct {
	pubkeyauth.Store
	onGet func()
}

func (c *cancelOnGetKeyStore) GetKey(ctx context.Context, keyID string) (pubkeyauth.Key, error) {
	k, err := c.Store.GetKey(ctx, keyID)
	if err == nil && c.onGet != nil {
		c.onGet()
	}
	return k, err
}

func (m membershipStub) CheckMembership(_ context.Context, _ scope.PrincipalRef, _ scope.ScopeRef) (string, error) {
	if m.err != nil {
		return "", m.err
	}
	return m.rev, nil
}

func setupIdentityAndPubKeyDB(t *testing.T, now *time.Time) (*modid.Service, *pkdb.Store, *iddb.Store) {
	t.Helper()
	ctx := context.Background()
	res, err := sqlite.Open(sqlite.Config{Path: filepath.Join(t.TempDir(), "pk_liveness.db"), MaxOpen: 2})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = res.Pool().Close() })
	d := res.Dialect()
	runner, err := migration.New(res.Pool(), d, migration.JoinFS(map[string]fs.FS{
		"identity":   iddb.MigrationsFor(d.Engine),
		"pubkeyauth": pkdb.MigrationsFor(d.Engine),
	}), 4400001, 5000000)
	if err != nil {
		t.Fatal(err)
	}
	if err := runner.Apply(ctx, []migration.ModuleMigrations{
		{Module: "identity", Directory: "identity"},
		{Module: "pubkeyauth", Directory: "pubkeyauth"},
	}); err != nil {
		t.Fatal(err)
	}
	idStore, err := iddb.NewStore(res.Pool(), d)
	if err != nil {
		t.Fatal(err)
	}
	pkStore, err := pkdb.NewStore(res.Pool(), d)
	if err != nil {
		t.Fatal(err)
	}
	krStore, _ := keyring.NewMemoryStore()
	krMgr, err := keyring.NewManager(krStore, keyring.WithAutoInit(map[string]keyring.Algorithm{
		keyring.PurposeJWTSigning: keyring.AlgEd25519,
	}))
	if err != nil {
		t.Fatal(err)
	}
	idSvc, err := modid.NewService(modid.Config{
		Store:          idStore,
		KeyRing:        krMgr,
		Issuer:         "https://id.pangolin.test",
		Audience:       "pangolin-api",
		PasswordParams: modid.PasswordParams{MemoryKiB: 8 * 1024, Iterations: 1, Parallelism: 1, MinLength: 8},
		Clock:          clock.Func(func() time.Time { return *now }),
	})
	if err != nil {
		t.Fatal(err)
	}
	return idSvc, pkStore, idStore
}

func TestPubKeyAuthNewServiceFailClosedAndOwnerKindBoundary(t *testing.T) {
	ctx := context.Background()
	store, cleanup := newSQLiteStore(t, 2)
	defer cleanup()

	// 1. Missing Accounts fails closed with ErrAccountCheckerRequired + ErrInvalid.
	if _, err := pubkeyauth.NewService(pubkeyauth.Config{Store: store}); !errors.Is(err, pubkeyauth.ErrAccountCheckerRequired) || !errors.Is(err, pubkeyauth.ErrInvalid) {
		t.Fatalf("nil Accounts = %v, want ErrAccountCheckerRequired+ErrInvalid", err)
	}
	// 2. Typed-nil *identity.Service is rejected.
	var typedNilID *modid.Service
	if _, err := pubkeyauth.NewService(pubkeyauth.Config{Store: store, Accounts: typedNilID}); !errors.Is(err, pubkeyauth.ErrAccountCheckerRequired) || !errors.Is(err, pubkeyauth.ErrInvalid) {
		t.Fatalf("typed-nil *identity.Service = %v, want ErrAccountCheckerRequired+ErrInvalid", err)
	}
	// 3. Nil AccountCheckerFunc is rejected both at NewService and when invoked directly.
	var nilFunc pubkeyauth.AccountCheckerFunc
	if _, err := pubkeyauth.NewService(pubkeyauth.Config{Store: store, Accounts: nilFunc}); !errors.Is(err, pubkeyauth.ErrAccountCheckerRequired) || !errors.Is(err, pubkeyauth.ErrInvalid) {
		t.Fatalf("nil AccountCheckerFunc = %v, want ErrAccountCheckerRequired+ErrInvalid", err)
	}
	if err := nilFunc.CheckAccountActive(ctx, "t1", "u1"); !errors.Is(err, pubkeyauth.ErrAccountCheckerRequired) || !errors.Is(err, pubkeyauth.ErrInvalid) {
		t.Fatalf("nil AccountCheckerFunc.CheckAccountActive = %v", err)
	}
	// 4. Typed-nil *scope.Registry passed as Membership is rejected.
	var typedNilReg *scope.Registry
	if _, err := pubkeyauth.NewService(pubkeyauth.Config{
		Store:      store,
		Accounts:   pubkeyauth.WithoutAccountCheck(),
		Membership: typedNilReg,
	}); !errors.Is(err, pubkeyauth.ErrInvalid) {
		t.Fatalf("typed-nil Membership = %v, want ErrInvalid", err)
	}
	// 5. Typed-nil Store is rejected.
	var typedNilStore *pkdb.Store
	if _, err := pubkeyauth.NewService(pubkeyauth.Config{
		Store:    typedNilStore,
		Accounts: pubkeyauth.WithoutAccountCheck(),
	}); !errors.Is(err, pubkeyauth.ErrInvalid) {
		t.Fatalf("typed-nil Store = %v, want ErrInvalid", err)
	}
	// 6. WithoutAccountCheck still rejects blank/untrimmed tenantID or accountID.
	noop := pubkeyauth.WithoutAccountCheck()
	for _, tc := range [][2]string{{"", "u1"}, {" t1 ", "u1"}, {"t1", ""}, {"t1", " u1 "}} {
		if err := noop.CheckAccountActive(ctx, tc[0], tc[1]); !errors.Is(err, scope.ErrDenied) || !errors.Is(err, pubkeyauth.ErrInvalid) {
			t.Fatalf("WithoutAccountCheck(%q, %q) = %v, want ErrDenied+ErrInvalid", tc[0], tc[1], err)
		}
	}

	// 7. Service principal MUST be rejected by authorizeUserScope even when authz != nil.
	svc, err := pubkeyauth.NewService(pubkeyauth.Config{
		Store:    store,
		Accounts: pubkeyauth.WithoutAccountCheck(),
	})
	if err != nil {
		t.Fatal(err)
	}
	svcReg, err := scope.NewRegistry(func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{Kind: secid.PrincipalService, ID: "svc-1"}, "t1", true
	}, tenantProv{})
	if err != nil {
		t.Fatal(err)
	}
	svcCtx, err := svcReg.Bind(ctx, scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"})
	if err != nil {
		t.Fatal(err)
	}
	pub, _, _ := ed25519.GenerateKey(rand.Reader)
	enr, err := svc.StartEnrollment(ctx, pubkeyauth.StartEnrollmentRequest{TenantID: "t1", PublicKey: pub, Hostname: "h"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.ApproveEnrollment(svcCtx, allowAll{}, pubkeyauth.ApproveEnrollmentRequest{Handle: enr.Handle}); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("service ApproveEnrollment(allowAll) = %v, want ErrDenied", err)
	}
	if _, err := svc.ImportKey(svcCtx, allowAll{}, pubkeyauth.ImportKeyRequest{PublicKey: pub, Hostname: "h"}); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("service ImportKey(allowAll) = %v, want ErrDenied", err)
	}
}

func TestPubKeyAuthEnforcesLiveIdentityAccountSuspensionAndReactivation(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 24, 10, 0, 0, 0, time.UTC)
	idSvc, pkStore, _ := setupIdentityAndPubKeyDB(t, &now)

	var checkerCalls atomic.Int64
	countingChecker := pubkeyauth.AccountCheckerFunc(func(c context.Context, tenantID, accountID string) error {
		checkerCalls.Add(1)
		return idSvc.CheckAccountActive(c, tenantID, accountID)
	})
	svc, err := pubkeyauth.NewService(pubkeyauth.Config{
		Store:              pkStore,
		Accounts:           countingChecker,
		EnrollmentTTL:      30 * time.Minute,
		ConfirmTTL:         30 * time.Minute,
		ChallengeTTL:       30 * time.Minute,
		MaxConfirmAttempts: 3,
		Clock:              clock.Func(func() time.Time { return now }),
	})
	if err != nil {
		t.Fatal(err)
	}
	pipe, err := secid.NewPipeline(svc)
	if err != nil {
		t.Fatal(err)
	}

	adminCtx := bindUser(t, "admin", "t1")
	alice, err := idSvc.Register(ctx, modid.RegisterRequest{
		TenantID: "t1", Email: "alice@example.com", Username: "alice", Password: "StrongPassword123!",
	})
	if err != nil {
		t.Fatal(err)
	}
	aliceCtx := bindUser(t, alice.ID, "t1")

	// Enroll key1 with RFC 10027 confirmation while active.
	pub1, priv1, _ := ed25519.GenerateKey(rand.Reader)
	enr1, err := svc.StartEnrollment(ctx, pubkeyauth.StartEnrollmentRequest{
		TenantID: "t1", PublicKey: pub1, Hostname: "laptop", Label: "Alice Laptop",
	})
	if err != nil {
		t.Fatal(err)
	}
	appr1, err := svc.ApproveEnrollment(aliceCtx, nil, pubkeyauth.ApproveEnrollmentRequest{
		Handle: enr1.Handle, RequireConfirmCode: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	conf1, err := svc.ConfirmEnrollment(ctx, enr1.Handle, appr1.ConfirmCode)
	if err != nil {
		t.Fatal(err)
	}
	keyID := conf1.KeyID

	// Baseline active verification sets LastUsedAt = now.
	chBase, err := svc.IssueChallenge(ctx, keyID)
	if err != nil {
		t.Fatal(err)
	}
	sigBase, _ := svc.Protocol().SignChallenge(keyID, chBase.Challenge, priv1)
	if _, _, err := svc.VerifyChallenge(ctx, keyID, chBase.Challenge, sigBase); err != nil {
		t.Fatalf("active VerifyChallenge failed: %v", err)
	}
	baselineKey, err := svc.GetKey(aliceCtx, nil, keyID)
	if err != nil || baselineKey.LastUsedAt == nil || !baselineKey.LastUsedAt.Equal(now) {
		t.Fatalf("baseline LastUsedAt = (%+v, %v), want %v", baselineKey.LastUsedAt, err, now)
	}

	// Pre-issue challenges and approve a second enrollment BEFORE suspension.
	chPreWS, err := svc.IssueChallenge(ctx, keyID)
	if err != nil {
		t.Fatal(err)
	}
	sigPreWS, _ := svc.Protocol().SignChallenge(keyID, chPreWS.Challenge, priv1)
	wsReq := httptest.NewRequest(http.MethodGet, "/v1/connect", nil)
	_ = svc.Protocol().SignChallengeRequest(wsReq, keyID, chPreWS.Challenge, priv1)

	chPreHTTP, err := svc.IssueChallenge(ctx, keyID)
	if err != nil {
		t.Fatal(err)
	}
	httpReq := httptest.NewRequest(http.MethodPost, "/v1/admin/op", bytes.NewReader([]byte(`{"ok":true}`)))
	_ = svc.Protocol().SignHTTPRequest(httpReq, keyID, chPreHTTP.Challenge, priv1)

	pubAwait, _, _ := ed25519.GenerateKey(rand.Reader)
	enrAwait, err := svc.StartEnrollment(ctx, pubkeyauth.StartEnrollmentRequest{
		TenantID: "t1", PublicKey: pubAwait, Hostname: "awaiting-box",
	})
	if err != nil {
		t.Fatal(err)
	}
	apprAwait, err := svc.ApproveEnrollment(aliceCtx, nil, pubkeyauth.ApproveEnrollmentRequest{
		Handle: enrAwait.Handle, RequireConfirmCode: true,
	})
	if err != nil {
		t.Fatal(err)
	}

	// Advance clock and suspend alice.
	baselineTime := now
	now = now.Add(time.Minute)
	if _, err := idSvc.SuspendAccount(adminCtx, allowAll{}, alice.ID, "security hold"); err != nil {
		t.Fatal(err)
	}

	// 1. IssueChallenge fails closed.
	if _, err := svc.IssueChallenge(ctx, keyID); !errors.Is(err, pubkeyauth.ErrOwnerInactive) || !errors.Is(err, scope.ErrDenied) || !errors.Is(err, modid.ErrAccountSuspended) {
		t.Fatalf("suspended IssueChallenge = %v, want ErrOwnerInactive+ErrDenied+ErrAccountSuspended", err)
	}

	// 2. Anti-probing: wrong signature MUST fail with ErrInvalidSig WITHOUT calling AccountChecker.
	callsBefore := checkerCalls.Load()
	badSig := make([]byte, ed25519.SignatureSize)
	badSigB64 := svc.Protocol().EncodeSignature(badSig)
	if _, _, err := svc.VerifyChallenge(ctx, keyID, chPreWS.Challenge, badSigB64); !errors.Is(err, pubkeyauth.ErrInvalidSig) {
		t.Fatalf("wrong sig VerifyChallenge = %v, want ErrInvalidSig", err)
	}
	badHTTPReq := httptest.NewRequest(http.MethodPost, "/v1/admin/op", bytes.NewReader([]byte(`{"ok":true}`)))
	badHTTPReq.Header.Set(pubkeyauth.DefaultHeaderKeyID, keyID)
	badHTTPReq.Header.Set(pubkeyauth.DefaultHeaderChallenge, chPreHTTP.Challenge)
	badHTTPReq.Header.Set(pubkeyauth.DefaultHeaderSignature, badSigB64)
	if _, _, err := svc.VerifyHTTPRequest(ctx, badHTTPReq); !errors.Is(err, pubkeyauth.ErrInvalidSig) {
		t.Fatalf("wrong sig VerifyHTTPRequest = %v, want ErrInvalidSig", err)
	}
	pubRot, privRot, _ := ed25519.GenerateKey(rand.Reader)
	if _, err := svc.RotateKey(ctx, keyID, pubRot, badSig, badSig); !errors.Is(err, pubkeyauth.ErrInvalidSig) {
		t.Fatalf("wrong proofs RotateKey = %v, want ErrInvalidSig", err)
	}
	if checkerCalls.Load() != callsBefore {
		t.Fatalf("AccountChecker called %d times on invalid signatures (anti-probing violated)", checkerCalls.Load()-callsBefore)
	}

	// 3. Valid signatures on pre-issued challenges are rejected and NEVER touch LastUsedAt or burn challenges.
	if _, _, err := svc.VerifyChallenge(ctx, keyID, chPreWS.Challenge, sigPreWS); !errors.Is(err, pubkeyauth.ErrOwnerInactive) || !errors.Is(err, scope.ErrDenied) || !errors.Is(err, modid.ErrAccountSuspended) {
		t.Fatalf("suspended VerifyChallenge = %v", err)
	}
	if _, _, err := svc.VerifyChallengeRequest(ctx, wsReq); !errors.Is(err, pubkeyauth.ErrOwnerInactive) || !errors.Is(err, modid.ErrAccountSuspended) {
		t.Fatalf("suspended VerifyChallengeRequest = %v", err)
	}
	if _, err := pipe.AuthenticateCredential(ctx, secid.Credential{
		Kind:  secid.PublicKeyKind,
		Value: keyID + "." + chPreWS.Challenge + "." + sigPreWS,
	}); !errors.Is(err, secid.ErrUnauthenticated) || errors.Is(err, pubkeyauth.ErrAuthorityUnavailable) {
		t.Fatalf("suspended Pipeline.AuthenticateCredential = %v, want ErrUnauthenticated without ErrAuthorityUnavailable", err)
	}
	if _, _, err := svc.VerifyHTTPRequest(ctx, httpReq); !errors.Is(err, pubkeyauth.ErrOwnerInactive) || !errors.Is(err, scope.ErrDenied) || !errors.Is(err, modid.ErrAccountSuspended) {
		t.Fatalf("suspended VerifyHTTPRequest = %v", err)
	}
	afterKey, err := svc.GetKey(adminCtx, allowAll{}, keyID)
	if err != nil || afterKey.LastUsedAt == nil || !afterKey.LastUsedAt.Equal(baselineTime) {
		t.Fatalf("suspended verification mutated LastUsedAt: got %v, want %v (err=%v)", afterKey.LastUsedAt, baselineTime, err)
	}

	// 4. ConfirmEnrollment: wrong code still returns InvalidCodeError (no probing); valid code fails closed and creates no key.
	var codeErr *pubkeyauth.InvalidCodeError
	if _, err := svc.ConfirmEnrollment(ctx, enrAwait.Handle, "WRONG-CODE"); !errors.Is(err, pubkeyauth.ErrInvalidCode) || !errors.As(err, &codeErr) {
		t.Fatalf("suspended wrong confirm code = %v, want *InvalidCodeError", err)
	}
	if _, err := svc.ConfirmEnrollment(ctx, enrAwait.Handle, apprAwait.ConfirmCode); !errors.Is(err, pubkeyauth.ErrOwnerInactive) || !errors.Is(err, scope.ErrDenied) || !errors.Is(err, modid.ErrAccountSuspended) {
		t.Fatalf("suspended ConfirmEnrollment = %v", err)
	}
	if polled, err := svc.PollEnrollment(ctx, enrAwait.Handle); err != nil || polled.Status != pubkeyauth.StatusAwaitingConfirmation || polled.KeyID != "" {
		t.Fatalf("enrollment after blocked confirm = (%+v, %v)", polled, err)
	}

	// 5. ApproveEnrollment & ImportKey with stale aliceCtx fail closed.
	pubNew, _, _ := ed25519.GenerateKey(rand.Reader)
	enrStale, err := svc.StartEnrollment(ctx, pubkeyauth.StartEnrollmentRequest{
		TenantID: "t1", PublicKey: pubNew, Hostname: "stale-box",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.ApproveEnrollment(aliceCtx, nil, pubkeyauth.ApproveEnrollmentRequest{Handle: enrStale.Handle}); !errors.Is(err, pubkeyauth.ErrOwnerInactive) || !errors.Is(err, modid.ErrAccountSuspended) {
		t.Fatalf("suspended ApproveEnrollment = %v", err)
	}
	if _, err := svc.ImportKey(aliceCtx, nil, pubkeyauth.ImportKeyRequest{PublicKey: pubNew, Hostname: "stale-imp"}); !errors.Is(err, pubkeyauth.ErrOwnerInactive) || !errors.Is(err, modid.ErrAccountSuspended) {
		t.Fatalf("suspended ImportKey = %v", err)
	}

	// 6. RotateKey with valid dual proofs fails closed.
	fpOld := pubkeyauth.PublicKeyFingerprint(pub1)
	fpRot := pubkeyauth.PublicKeyFingerprint(pubRot)
	oldProof := ed25519.Sign(priv1, svc.Protocol().RotationPayload(keyID, fpRot))
	newProof := ed25519.Sign(privRot, svc.Protocol().RotationPayload(keyID, fpOld))
	if _, err := svc.RotateKey(ctx, keyID, pubRot, oldProof, newProof); !errors.Is(err, pubkeyauth.ErrOwnerInactive) || !errors.Is(err, modid.ErrAccountSuspended) {
		t.Fatalf("suspended RotateKey = %v", err)
	}

	// 7. Admin inspection and listing of suspended owner's keys still succeed.
	if listed, err := svc.ListKeysForOwner(adminCtx, allowAll{}, scope.PrincipalRef{Kind: secid.PrincipalUser, ID: alice.ID}); err != nil || len(listed) != 1 {
		t.Fatalf("admin ListKeysForOwner on suspended user = (%d, %v)", len(listed), err)
	}

	// 8. Reactivate alice -> unrevoked key, pre-issued challenge, rotation, and confirmation immediately work again!
	now = now.Add(time.Minute)
	if _, err := idSvc.ActivateAccount(adminCtx, allowAll{}, alice.ID); err != nil {
		t.Fatal(err)
	}
	if _, _, err := svc.VerifyChallenge(ctx, keyID, chPreWS.Challenge, sigPreWS); err != nil {
		t.Fatalf("reactivated VerifyChallenge failed: %v", err)
	}
	if _, _, err := svc.VerifyHTTPRequest(ctx, httpReq); err != nil {
		t.Fatalf("reactivated VerifyHTTPRequest failed: %v", err)
	}
	if _, err := svc.ConfirmEnrollment(ctx, enrAwait.Handle, apprAwait.ConfirmCode); err != nil {
		t.Fatalf("reactivated ConfirmEnrollment failed: %v", err)
	}
	if _, err := svc.RotateKey(ctx, keyID, pubRot, oldProof, newProof); err != nil {
		t.Fatalf("reactivated RotateKey failed: %v", err)
	}
	reusedKey, err := svc.GetKey(aliceCtx, nil, keyID)
	if err != nil || reusedKey.LastUsedAt == nil || !reusedKey.LastUsedAt.Equal(now) {
		t.Fatalf("reactivated LastUsedAt = (%+v, %v), want %v", reusedKey.LastUsedAt, err, now)
	}

	// 9. Pending, rejected, and deleted accounts fail closed with ErrOwnerInactive + ErrDenied + identity sentinel.
	pendingAcc, err := idSvc.Register(ctx, modid.RegisterRequest{
		TenantID: "t1", Email: "pend@example.com", Username: "pend", Password: "StrongPassword123!", InitialState: modid.StatePending,
	})
	if err != nil {
		t.Fatal(err)
	}
	pendCtx := bindUser(t, pendingAcc.ID, "t1")
	if _, err := svc.ImportKey(pendCtx, nil, pubkeyauth.ImportKeyRequest{PublicKey: pubNew, Hostname: "p"}); !errors.Is(err, pubkeyauth.ErrOwnerInactive) || !errors.Is(err, modid.ErrAccountPending) {
		t.Fatalf("pending ImportKey = %v", err)
	}
	if _, err := idSvc.RejectAccount(adminCtx, allowAll{}, pendingAcc.ID, "no"); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.ImportKey(pendCtx, nil, pubkeyauth.ImportKeyRequest{PublicKey: pubNew, Hostname: "r"}); !errors.Is(err, pubkeyauth.ErrOwnerInactive) || !errors.Is(err, modid.ErrAccountSuspended) {
		t.Fatalf("rejected ImportKey = %v", err)
	}
	if err := idSvc.DeleteAccount(adminCtx, allowAll{}, alice.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.IssueChallenge(ctx, keyID); !errors.Is(err, pubkeyauth.ErrOwnerInactive) || !errors.Is(err, scope.ErrDenied) || !errors.Is(err, modid.ErrNotFound) {
		t.Fatalf("deleted owner IssueChallenge = %v, want ErrOwnerInactive+ErrDenied+ErrNotFound", err)
	}
}

func TestPubKeyAuthAuthorityOutageMembershipAndRevokeOwnerKeys(t *testing.T) {
	ctx := context.Background()
	store, cleanup := newSQLiteStore(t, 2)
	defer cleanup()

	now := time.Date(2026, 12, 24, 11, 0, 0, 0, time.UTC)
	outage := errors.New("account db unreachable")
	var failOutage atomic.Bool
	var mem membershipStub
	mem.rev = "rev-1"

	var revokedIDs []string
	svc, err := pubkeyauth.NewService(pubkeyauth.Config{
		Store: store,
		Accounts: pubkeyauth.AccountCheckerFunc(func(_ context.Context, _, _ string) error {
			if failOutage.Load() {
				return outage
			}
			return nil
		}),
		Membership: &mem,
		Clock:      clock.Func(func() time.Time { return now }),
		OnRevoked: func(_ context.Context, _, keyID string) {
			revokedIDs = append(revokedIDs, keyID)
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	pipe, err := secid.NewPipeline(svc)
	if err != nil {
		t.Fatal(err)
	}

	aliceCtx := bindUser(t, "alice", "t1")
	adminCtx := bindUser(t, "admin", "t1")
	pub1, priv1, _ := ed25519.GenerateKey(rand.Reader)
	pub2, _, _ := ed25519.GenerateKey(rand.Reader)
	key1, err := svc.ImportKey(aliceCtx, nil, pubkeyauth.ImportKeyRequest{PublicKey: pub1, Hostname: "k1"})
	if err != nil {
		t.Fatal(err)
	}
	key2, err := svc.ImportKey(aliceCtx, nil, pubkeyauth.ImportKeyRequest{PublicKey: pub2, Hostname: "k2"})
	if err != nil {
		t.Fatal(err)
	}
	ch, err := svc.IssueChallenge(ctx, key1.ID)
	if err != nil {
		t.Fatal(err)
	}
	sig, _ := svc.Protocol().SignChallenge(key1.ID, ch.Challenge, priv1)
	httpReq := httptest.NewRequest(http.MethodGet, "/v1/ping", nil)
	_ = svc.Protocol().SignHTTPRequest(httpReq, key1.ID, ch.Challenge, priv1)

	// 1. Account authority outage -> ErrAuthorityUnavailable (NOT ErrDenied / ErrOwnerInactive).
	failOutage.Store(true)
	if _, err := svc.IssueChallenge(ctx, key1.ID); !errors.Is(err, pubkeyauth.ErrAuthorityUnavailable) || !errors.Is(err, scope.ErrAuthorityUnavailable) || !errors.Is(err, outage) || errors.Is(err, scope.ErrDenied) {
		t.Fatalf("outage IssueChallenge = %v", err)
	}
	if _, _, err := svc.VerifyChallenge(ctx, key1.ID, ch.Challenge, sig); !errors.Is(err, pubkeyauth.ErrAuthorityUnavailable) || errors.Is(err, scope.ErrDenied) {
		t.Fatalf("outage VerifyChallenge = %v", err)
	}
	if _, _, err := svc.VerifyHTTPRequest(ctx, httpReq); !errors.Is(err, pubkeyauth.ErrAuthorityUnavailable) || errors.Is(err, scope.ErrDenied) {
		t.Fatalf("outage VerifyHTTPRequest = %v", err)
	}
	if _, err := pipe.AuthenticateCredential(ctx, secid.Credential{
		Kind:  secid.PublicKeyKind,
		Value: key1.ID + "." + ch.Challenge + "." + sig,
	}); !errors.Is(err, secid.ErrUnauthenticated) || !errors.Is(err, pubkeyauth.ErrAuthorityUnavailable) || !errors.Is(err, scope.ErrAuthorityUnavailable) {
		t.Fatalf("outage Pipeline.AuthenticateCredential = %v", err)
	}
	// Canceled ctx returned by Store.GetKey propagates context.Canceled, and canceled ctx inside checkOwnerActive surfaces as ErrAuthorityUnavailable.
	canceledCtx, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := svc.IssueChallenge(canceledCtx, key1.ID); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled IssueChallenge = %v, want context.Canceled", err)
	}
	failOutage.Store(false)

	var cancelAfterGet context.CancelFunc
	cancelStore := &cancelOnGetKeyStore{Store: store, onGet: func() {
		if cancelAfterGet != nil {
			cancelAfterGet()
		}
	}}
	svcCancelCheck, err := pubkeyauth.NewService(pubkeyauth.Config{
		Store:    cancelStore,
		Accounts: pubkeyauth.WithoutAccountCheck(),
		Clock:    clock.Func(func() time.Time { return now }),
	})
	if err != nil {
		t.Fatal(err)
	}
	liveCtx, liveCancel := context.WithCancel(ctx)
	cancelAfterGet = liveCancel
	if _, err := svcCancelCheck.IssueChallenge(liveCtx, key1.ID); !errors.Is(err, pubkeyauth.ErrAuthorityUnavailable) || !errors.Is(err, context.Canceled) {
		t.Fatalf("ctx canceled before checkOwnerActive = %v, want ErrAuthorityUnavailable+context.Canceled", err)
	}

	// 2. Membership checks: denied, empty revision, and outage.
	mem.err = scope.ErrDenied
	if _, err := svc.IssueChallenge(ctx, key1.ID); !errors.Is(err, pubkeyauth.ErrOwnerInactive) || !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("membership denied IssueChallenge = %v", err)
	}
	mem.err = nil
	mem.rev = "   "
	if _, err := svc.IssueChallenge(ctx, key1.ID); !errors.Is(err, pubkeyauth.ErrAuthorityUnavailable) || !errors.Is(err, scope.ErrAuthorityUnavailable) {
		t.Fatalf("membership empty rev IssueChallenge = %v", err)
	}
	mem.err = errors.New("membership down")
	if _, err := svc.IssueChallenge(ctx, key1.ID); !errors.Is(err, pubkeyauth.ErrAuthorityUnavailable) || !errors.Is(err, scope.ErrAuthorityUnavailable) {
		t.Fatalf("membership outage IssueChallenge = %v", err)
	}
	mem.err = nil
	mem.rev = "rev-1"

	// 3. RevokeOwnerKeys authorization, idempotency, metadata, and OnRevoked semantics.
	aliceOwner := scope.PrincipalRef{Kind: secid.PrincipalUser, ID: "alice"}
	bobCtx := bindUser(t, "bob", "t1")
	impAlice := bindImpersonatedUser(t, "admin", "alice", "t1")

	if _, err := svc.RevokeOwnerKeys(ctx, nil, aliceOwner, "x"); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("unbound RevokeOwnerKeys = %v", err)
	}
	if _, err := svc.RevokeOwnerKeys(adminCtx, allowAll{}, scope.PrincipalRef{Kind: secid.PrincipalService, ID: "svc"}, "x"); !errors.Is(err, pubkeyauth.ErrInvalid) {
		t.Fatalf("service owner RevokeOwnerKeys = %v", err)
	}
	if _, err := svc.RevokeOwnerKeys(impAlice, nil, aliceOwner, "x"); !errors.Is(err, secid.ErrImpersonationDenied) {
		t.Fatalf("impersonated self RevokeOwnerKeys = %v", err)
	}
	if _, err := svc.RevokeOwnerKeys(bobCtx, nil, aliceOwner, "x"); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("cross-user self RevokeOwnerKeys = %v", err)
	}
	if _, err := svc.RevokeOwnerKeys(bobCtx, denyAll{}, aliceOwner, "x"); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("denied admin RevokeOwnerKeys = %v", err)
	}
	// Pre-revoke key1 once so RevokeOwnerKeys must only revoke key2 and fire OnRevoked once for key2.
	if err := svc.RevokeKeyWithReason(aliceCtx, nil, key1.ID, "old reason"); err != nil {
		t.Fatal(err)
	}
	revokedIDs = nil
	count, err := svc.RevokeOwnerKeys(adminCtx, allowAll{}, aliceOwner, "  account offboarded  ")
	if err != nil || count != 1 || len(revokedIDs) != 1 || revokedIDs[0] != key2.ID {
		t.Fatalf("RevokeOwnerKeys = (count=%d, ids=%v, err=%v), want (1, [%s], nil)", count, revokedIDs, err, key2.ID)
	}
	// Re-running RevokeOwnerKeys is a clean no-op.
	count2, err := svc.RevokeOwnerKeys(adminCtx, allowAll{}, aliceOwner, "again")
	if err != nil || count2 != 0 || len(revokedIDs) != 1 {
		t.Fatalf("second RevokeOwnerKeys = (count=%d, ids=%v, err=%v), want (0, 1 total, nil)", count2, revokedIDs, err)
	}
	// Verify original reason on key1 preserved and new reason recorded on key2.
	k1After, _ := svc.GetKey(adminCtx, allowAll{}, key1.ID)
	k2After, _ := svc.GetKey(adminCtx, allowAll{}, key2.ID)
	if k1After.RevokeReason != "old reason" || k2After.RevokeReason != "account offboarded" || k2After.RevokedAt == nil {
		t.Fatalf("post-RevokeOwnerKeys metadata k1=%+v k2=%+v", k1After, k2After)
	}
	// Self-revocation with authz == nil works for a fresh active key.
	pub3, _, _ := ed25519.GenerateKey(rand.Reader)
	key3, err := svc.ImportKey(aliceCtx, nil, pubkeyauth.ImportKeyRequest{PublicKey: pub3, Hostname: "k3"})
	if err != nil {
		t.Fatal(err)
	}
	countSelf, err := svc.RevokeOwnerKeys(aliceCtx, nil, aliceOwner, "self cleanup")
	if err != nil || countSelf != 1 {
		t.Fatalf("self RevokeOwnerKeys = (%d, %v), want (1, nil)", countSelf, err)
	}
	k3After, _ := svc.GetKey(aliceCtx, nil, key3.ID)
	if !k3After.Revoked || k3After.RevokeReason != "self cleanup" {
		t.Fatalf("key3 after self RevokeOwnerKeys = %+v", k3After)
	}
}
