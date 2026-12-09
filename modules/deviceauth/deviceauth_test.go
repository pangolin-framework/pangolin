package deviceauth_test

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/modules/deviceauth"
	devdb "github.com/pangolin-framework/pangolin/modules/deviceauth/database"
	dbport "github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/migration"
	"github.com/pangolin-framework/pangolin/persistence/sqlite"
	secid "github.com/pangolin-framework/pangolin/security/identity"
	"github.com/pangolin-framework/pangolin/security/policy"
	"github.com/pangolin-framework/pangolin/security/scope"
)

type allowAll struct{}

func (allowAll) Authorize(context.Context, string) error { return nil }

type tenantProv struct{}

func (tenantProv) Kinds() []string { return []string{"tenant"} }
func (tenantProv) Resolve(_ context.Context, p scope.PrincipalRef, ref scope.ScopeRef) (scope.ScopeBinding, error) {
	return scope.ScopeBinding{Ref: ref, Principal: p, AuthorityRevision: "1"}, nil
}
func (tenantProv) Authorize(context.Context, scope.ScopeBinding, string) error { return nil }

func TestDeviceAuthFullFlowHTTPRequestSigningRotationAndRevocation(t *testing.T) {
	ctx := context.Background()
	res, err := sqlite.Open(sqlite.Config{Path: filepath.Join(t.TempDir(), "deviceauth.db"), MaxOpen: 2})
	if err != nil {
		t.Fatal(err)
	}
	defer res.Pool().Close()

	dialect := res.Dialect()
	runner, err := migration.New(res.Pool(), dialect, migration.JoinFS(map[string]fs.FS{
		"deviceauth": devdb.MigrationsFor(dialect.Engine),
	}), 4600001, 5000000)
	if err != nil {
		t.Fatal(err)
	}
	if err := runner.Apply(ctx, []migration.ModuleMigrations{{Module: "deviceauth", Directory: "deviceauth"}}); err != nil {
		t.Fatal(err)
	}

	now := time.Date(2026, 12, 4, 3, 0, 0, 0, time.UTC)
	var revokedID string
	store, _ := devdb.NewStore(res.Pool(), dialect)
	svc, err := deviceauth.NewService(deviceauth.Config{
		Store:           store,
		ApprovalBaseURL: "https://console.pangolin.local/device/approve",
		Clock:           clock.Func(func() time.Time { return now }),
		OnRevoked: func(_ context.Context, _, id string) {
			revokedID = id
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	// 1. Client generates local Ed25519 keypair and initiates browser approval registration.
	pub1, priv1, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	reg, err := svc.StartRegistration(ctx, deviceauth.StartRegistrationRequest{
		TenantID:           "t1",
		DeviceName:         "macbook-cli",
		PublicKey:          pub1,
		RequireConfirmCode: true,
	})
	if err != nil || reg.ConfirmCode == "" || !strings.Contains(reg.ApprovalURL, reg.ID) {
		t.Fatalf("StartRegistration = (%+v, %v)", reg, err)
	}

	scopeReg, _ := scope.NewRegistry(func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{Kind: "user", ID: "alice"}, "t1", true
	}, tenantProv{})
	aliceCtx, _ := scopeReg.Bind(ctx, scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"})

	// Wrong confirmation code rejected.
	if _, err := svc.ApproveRegistration(aliceCtx, allowAll{}, reg.ID, "WRONG-CODE"); !errors.Is(err, deviceauth.ErrInvalidCode) {
		t.Fatalf("wrong confirm code = %v, want ErrInvalidCode", err)
	}
	// Correct confirmation code activates the device.
	dev, err := svc.ApproveRegistration(aliceCtx, allowAll{}, reg.ID, reg.ConfirmCode)
	if err != nil || dev.Fingerprint != reg.Fingerprint {
		t.Fatalf("ApproveRegistration = (%+v, %v)", dev, err)
	}
	polled, err := svc.PollRegistration(ctx, reg.ID)
	if err != nil || polled.Status != "approved" || polled.DeviceID != dev.ID {
		t.Fatalf("PollRegistration = (%+v, %v)", polled, err)
	}

	// 2. Challenge-Response authentication through security/identity.Pipeline!
	ch, err := svc.IssueChallenge(ctx, dev.ID)
	if err != nil {
		t.Fatal(err)
	}
	sig := deviceauth.SignChallenge(ch, priv1)
	pipe, err := secid.NewPipeline(svc)
	if err != nil {
		t.Fatal(err)
	}
	cred := secid.Credential{Kind: secid.DeviceKind, Value: ch.ID + "." + sig}
	authedCtx, err := pipe.AuthenticateCredential(ctx, cred)
	if err != nil {
		t.Fatalf("Challenge-Response auth: %v", err)
	}
	p, tenant, ok := secid.Identity(authedCtx)
	if !ok || p.ID != "alice" || tenant != "t1" {
		t.Fatalf("Identity = (%+v, %q, %v)", p, tenant, ok)
	}
	// Replaying the same challenge fails closed!
	if _, err := pipe.AuthenticateCredential(ctx, cred); !errors.Is(err, secid.ErrUnauthenticated) {
		t.Fatalf("replayed challenge accepted: %v", err)
	}

	// 3. HTTP Management Request Signing (Method + URI + Body + Timestamp + Nonce) + Replay Protection!
	body := []byte(`{"action":"rotate-cache"}`)
	httpReq := httptest.NewRequest(http.MethodPost, "/admin/v1/cache/flush?scope=tenant", bytes.NewReader(body))
	if err := deviceauth.SignHTTPRequest(httpReq, dev.ID, priv1, now); err != nil {
		t.Fatalf("SignHTTPRequest: %v", err)
	}
	verifiedDev, err := svc.VerifyHTTPRequest(ctx, httpReq)
	if err != nil || verifiedDev.ID != dev.ID {
		t.Fatalf("VerifyHTTPRequest = (%+v, %v)", verifiedDev, err)
	}
	// Exact replay of the same signed request fails closed with ErrReplayDetected!
	replayReq := httpReq.Clone(ctx)
	replayReq.Body = http.NoBody
	replayReq.Body = httptest.NewRequest(http.MethodPost, "/admin/v1/cache/flush?scope=tenant", bytes.NewReader(body)).Body
	if _, err := svc.VerifyHTTPRequest(ctx, replayReq); !errors.Is(err, deviceauth.ErrReplayDetected) {
		t.Fatalf("replayed signed HTTP request = %v, want ErrReplayDetected", err)
	}
	// Tampering with body fails signature verification!
	tamperedReq := httptest.NewRequest(http.MethodPost, "/admin/v1/cache/flush?scope=tenant", bytes.NewReader([]byte(`{"action":"drop-all"}`)))
	tamperedReq.Header = httpReq.Header.Clone()
	tamperedReq.Header.Set(deviceauth.HeaderDeviceNonce, "fresh-nonce")
	if _, err := svc.VerifyHTTPRequest(ctx, tamperedReq); !errors.Is(err, deviceauth.ErrInvalidSig) {
		t.Fatalf("tampered body = %v, want ErrInvalidSig", err)
	}

	// 4. Safe Dual-Proof Key Rotation!
	pub2, priv2, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	fp2 := deviceauth.PublicKeyFingerprint(pub2)
	oldProof := ed25519.Sign(priv1, deviceauth.RotationProofPayload(dev.ID, fp2))
	newProof := ed25519.Sign(priv2, deviceauth.RotationProofPayload(dev.ID, dev.Fingerprint))
	rotated, err := svc.RotateKey(ctx, dev.ID, pub2, oldProof, newProof)
	if err != nil || rotated.Fingerprint != fp2 {
		t.Fatalf("RotateKey = (%+v, %v)", rotated, err)
	}
	// Requests signed by new key succeed; old key fails.
	reqNew := httptest.NewRequest(http.MethodGet, "/admin/v1/status", nil)
	_ = deviceauth.SignHTTPRequest(reqNew, dev.ID, priv2, now)
	if _, err := svc.VerifyHTTPRequest(ctx, reqNew); err != nil {
		t.Fatalf("VerifyHTTPRequest with rotated key: %v", err)
	}
	reqOld := httptest.NewRequest(http.MethodGet, "/admin/v1/status", nil)
	_ = deviceauth.SignHTTPRequest(reqOld, dev.ID, priv1, now)
	if _, err := svc.VerifyHTTPRequest(ctx, reqOld); !errors.Is(err, deviceauth.ErrInvalidSig) {
		t.Fatalf("old key accepted after rotation: %v", err)
	}

	// 5. Instant Revocation!
	if err := svc.Revoke(aliceCtx, allowAll{}, dev.ID); err != nil {
		t.Fatalf("Revoke: %v", err)
	}
	if revokedID != dev.ID {
		t.Fatalf("OnRevoked = %q, want %q", revokedID, dev.ID)
	}
	reqAfterRev := httptest.NewRequest(http.MethodGet, "/admin/v1/status", nil)
	_ = deviceauth.SignHTTPRequest(reqAfterRev, dev.ID, priv2, now)
	if _, err := svc.VerifyHTTPRequest(ctx, reqAfterRev); !errors.Is(err, deviceauth.ErrRevoked) {
		t.Fatalf("revoked device accepted: %v", err)
	}
}

func TestDeviceAuthMigrationsForAllEngines(t *testing.T) {
	for _, eng := range []dbport.Engine{dbport.EnginePostgres, dbport.EngineMySQL, dbport.EngineSQLite} {
		entries, err := fs.ReadDir(devdb.MigrationsFor(eng), ".")
		if err != nil || len(entries) == 0 {
			t.Fatalf("MigrationsFor(%s) = (%v, %v)", eng, entries, err)
		}
	}
}

type denyAll struct{}

func (denyAll) Authorize(context.Context, string) error { return scope.ErrDenied }

type errReader struct{ err error }

func (e errReader) Read([]byte) (int, error) { return 0, e.err }
func (e errReader) Close() error             { return nil }

type stubDevStore struct {
	base             deviceauth.Store
	createRegErr     error
	approveRegErr    error
	getDevErr        error
	createChErr      error
	recordNonceErr   error
	revokeDevErr     error
	consumeChFactory func(ctx context.Context, id string, now time.Time) (deviceauth.Challenge, error)
}

func (s *stubDevStore) CreateRegistration(ctx context.Context, reg deviceauth.Registration) error {
	if s.createRegErr != nil {
		return s.createRegErr
	}
	return s.base.CreateRegistration(ctx, reg)
}
func (s *stubDevStore) GetRegistration(ctx context.Context, id string) (deviceauth.Registration, error) {
	return s.base.GetRegistration(ctx, id)
}
func (s *stubDevStore) ApproveRegistration(ctx context.Context, regID string, device deviceauth.Device) error {
	if s.approveRegErr != nil {
		return s.approveRegErr
	}
	return s.base.ApproveRegistration(ctx, regID, device)
}
func (s *stubDevStore) RejectRegistration(ctx context.Context, regID string) error {
	return s.base.RejectRegistration(ctx, regID)
}
func (s *stubDevStore) RecordFailedConfirmAttempt(ctx context.Context, regID string, maxAttempts int) error {
	return s.base.RecordFailedConfirmAttempt(ctx, regID, maxAttempts)
}
func (s *stubDevStore) GetDevice(ctx context.Context, deviceID string) (deviceauth.Device, error) {
	if s.getDevErr != nil {
		return deviceauth.Device{}, s.getDevErr
	}
	return s.base.GetDevice(ctx, deviceID)
}
func (s *stubDevStore) ListDevices(ctx context.Context, target scope.ScopeRef, owner scope.PrincipalRef) ([]deviceauth.Device, error) {
	return s.base.ListDevices(ctx, target, owner)
}
func (s *stubDevStore) RotateDeviceKey(ctx context.Context, deviceID, expectedFingerprint string, newPub []byte, newFingerprint string, now time.Time) (deviceauth.Device, error) {
	return s.base.RotateDeviceKey(ctx, deviceID, expectedFingerprint, newPub, newFingerprint, now)
}
func (s *stubDevStore) RevokeDevice(ctx context.Context, target scope.ScopeRef, deviceID string, now time.Time) error {
	if s.revokeDevErr != nil {
		return s.revokeDevErr
	}
	return s.base.RevokeDevice(ctx, target, deviceID, now)
}
func (s *stubDevStore) CreateChallenge(ctx context.Context, ch deviceauth.Challenge) error {
	if s.createChErr != nil {
		return s.createChErr
	}
	return s.base.CreateChallenge(ctx, ch)
}
func (s *stubDevStore) ConsumeChallenge(ctx context.Context, challengeID string, now time.Time) (deviceauth.Challenge, error) {
	if s.consumeChFactory != nil {
		return s.consumeChFactory(ctx, challengeID, now)
	}
	return s.base.ConsumeChallenge(ctx, challengeID, now)
}
func (s *stubDevStore) RecordRequestNonce(ctx context.Context, deviceID, nonce string, expiresAt time.Time) (bool, error) {
	if s.recordNonceErr != nil {
		return false, s.recordNonceErr
	}
	return s.base.RecordRequestNonce(ctx, deviceID, nonce, expiresAt)
}
func (s *stubDevStore) PruneExpiredNonces(ctx context.Context, now time.Time) (int64, error) {
	return s.base.PruneExpiredNonces(ctx, now)
}

func newTestDevStore(t *testing.T) deviceauth.Store {
	t.Helper()
	ctx := context.Background()
	res, err := sqlite.Open(sqlite.Config{Path: filepath.Join(t.TempDir(), "dev_unit.db"), MaxOpen: 2})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = res.Pool().Close() })
	dialect := res.Dialect()
	runner, err := migration.New(res.Pool(), dialect, migration.JoinFS(map[string]fs.FS{
		"deviceauth": devdb.MigrationsFor(dialect.Engine),
	}), 4600001, 5000000)
	if err != nil {
		t.Fatal(err)
	}
	if err := runner.Apply(ctx, []migration.ModuleMigrations{{Module: "deviceauth", Directory: "deviceauth"}}); err != nil {
		t.Fatal(err)
	}
	store, err := devdb.NewStore(res.Pool(), dialect)
	if err != nil {
		t.Fatal(err)
	}
	return store
}

func bindUser(t *testing.T, userID, tenantID string) context.Context {
	t.Helper()
	reg, err := scope.NewRegistry(func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{Kind: "user", ID: userID}, tenantID, true
	}, tenantProv{})
	if err != nil {
		t.Fatal(err)
	}
	ctx, err := reg.Bind(context.Background(), scope.ScopeRef{TenantID: tenantID, Kind: "tenant", ID: tenantID})
	if err != nil {
		t.Fatal(err)
	}
	return ctx
}

func TestRegisterPermissionsAndNewServiceDefaults(t *testing.T) {
	if err := deviceauth.RegisterPermissions(nil); !errors.Is(err, deviceauth.ErrInvalid) {
		t.Fatalf("RegisterPermissions(nil) = %v, want ErrInvalid", err)
	}
	b := policy.NewDefinitionBuilder()
	if err := deviceauth.RegisterPermissions(b); err != nil {
		t.Fatalf("RegisterPermissions: %v", err)
	}
	reg, err := b.Build()
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	if _, ok := reg.Get(deviceauth.PermissionManage); !ok {
		t.Fatalf("PermissionManage not registered")
	}

	if _, err := deviceauth.NewService(deviceauth.Config{}); !errors.Is(err, deviceauth.ErrInvalid) {
		t.Fatalf("NewService(nil store) = %v, want ErrInvalid", err)
	}
	// Verify all default config values work (ApprovalBaseURL, TTLs, ReplayWindow, MaxBodyBytes, Clock).
	svc, err := deviceauth.NewService(deviceauth.Config{Store: newTestDevStore(t)})
	if err != nil {
		t.Fatalf("NewService defaults: %v", err)
	}
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	r, err := svc.StartRegistration(context.Background(), deviceauth.StartRegistrationRequest{
		TenantID:   "t1",
		DeviceName: "default-dev",
		PublicKey:  pub,
	})
	if err != nil || !strings.HasPrefix(r.ApprovalURL, "https://auth.pangolin.local/device/approve") {
		t.Fatalf("StartRegistration defaults = (%+v, %v)", r, err)
	}
}

func TestRegistrationPollingChallengeAndListDevicesEdgeCases(t *testing.T) {
	ctx := context.Background()
	stub := &stubDevStore{base: newTestDevStore(t)}
	now := time.Date(2026, 12, 4, 10, 0, 0, 0, time.UTC)

	svc, err := deviceauth.NewService(deviceauth.Config{
		Store:           stub,
		ApprovalBaseURL: "https://console.local/approve",
		RegistrationTTL: 5 * time.Minute,
		ChallengeTTL:    time.Minute,
		ReplayWindow:    2 * time.Minute,
		MaxBodyBytes:    32,
		Clock:           clock.Func(func() time.Time { return now }),
	})
	if err != nil {
		t.Fatal(err)
	}

	pub1, priv1, _ := ed25519.GenerateKey(rand.Reader)
	pub2, priv2, _ := ed25519.GenerateKey(rand.Reader)
	aliceT1 := bindUser(t, "alice", "t1")
	aliceT2 := bindUser(t, "alice", "t2")

	// StartRegistration validation & bad ApprovalBaseURL & store error.
	if _, err := svc.StartRegistration(ctx, deviceauth.StartRegistrationRequest{TenantID: "", DeviceName: "d", PublicKey: pub1}); !errors.Is(err, deviceauth.ErrInvalid) {
		t.Fatalf("empty tenant = %v", err)
	}
	if _, err := svc.StartRegistration(ctx, deviceauth.StartRegistrationRequest{TenantID: "t1", DeviceName: "  ", PublicKey: pub1}); !errors.Is(err, deviceauth.ErrInvalid) {
		t.Fatalf("empty name = %v", err)
	}
	if _, err := svc.StartRegistration(ctx, deviceauth.StartRegistrationRequest{TenantID: "t1", DeviceName: "d", PublicKey: []byte("short")}); !errors.Is(err, deviceauth.ErrInvalid) {
		t.Fatalf("short pubkey = %v", err)
	}
	badURLSvc, _ := deviceauth.NewService(deviceauth.Config{Store: stub, ApprovalBaseURL: "http://[::1]:namedport"})
	if _, err := badURLSvc.StartRegistration(ctx, deviceauth.StartRegistrationRequest{TenantID: "t1", DeviceName: "d", PublicKey: pub1}); !errors.Is(err, deviceauth.ErrInvalid) {
		t.Fatalf("bad ApprovalBaseURL = %v, want ErrInvalid", err)
	}
	boom := errors.New("boom-reg")
	stub.createRegErr = boom
	if _, err := svc.StartRegistration(ctx, deviceauth.StartRegistrationRequest{TenantID: "t1", DeviceName: "d", PublicKey: pub1}); !errors.Is(err, boom) {
		t.Fatalf("CreateRegistration store err = %v", err)
	}
	stub.createRegErr = nil

	// Registration with confirm code -> test authz deny, unbound ctx, missing reg, cross-tenant, store error, case-insensitive code.
	reg1, err := svc.StartRegistration(ctx, deviceauth.StartRegistrationRequest{
		TenantID:           "t1",
		DeviceName:         "cli-1",
		PublicKey:          pub1,
		RequireConfirmCode: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.ApproveRegistration(aliceT1, denyAll{}, reg1.ID, reg1.ConfirmCode); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("ApproveRegistration denied = %v", err)
	}
	if _, err := svc.ApproveRegistration(ctx, nil, reg1.ID, reg1.ConfirmCode); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("ApproveRegistration unbound = %v", err)
	}
	if _, err := svc.ApproveRegistration(aliceT1, nil, "missing-reg", ""); !errors.Is(err, deviceauth.ErrNotFound) {
		t.Fatalf("ApproveRegistration missing = %v", err)
	}
	if _, err := svc.ApproveRegistration(aliceT2, nil, reg1.ID, reg1.ConfirmCode); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("ApproveRegistration cross-tenant = %v, want ErrDenied", err)
	}
	stub.approveRegErr = boom
	if _, err := svc.ApproveRegistration(aliceT1, nil, reg1.ID, strings.ToLower(strings.ReplaceAll(reg1.ConfirmCode, "-", ""))); !errors.Is(err, boom) {
		t.Fatalf("ApproveRegistration store err = %v", err)
	}
	stub.approveRegErr = nil

	// Approve with lowercase dashless code succeeds (authz == nil path).
	dev1, err := svc.ApproveRegistration(aliceT1, nil, reg1.ID, strings.ToLower(strings.ReplaceAll(reg1.ConfirmCode, "-", "")))
	if err != nil {
		t.Fatalf("ApproveRegistration lowercase code: %v", err)
	}
	// Approving already-approved registration returns ErrInvalid.
	if _, err := svc.ApproveRegistration(aliceT1, nil, reg1.ID, reg1.ConfirmCode); !errors.Is(err, deviceauth.ErrInvalid) {
		t.Fatalf("ApproveRegistration non-pending = %v, want ErrInvalid", err)
	}

	// PollRegistration: missing -> ErrNotFound, pending -> pending, expired -> expired, Approve expired -> ErrExpired.
	if _, err := svc.PollRegistration(ctx, "missing-reg"); !errors.Is(err, deviceauth.ErrNotFound) {
		t.Fatalf("PollRegistration missing = %v", err)
	}
	regExp, err := svc.StartRegistration(ctx, deviceauth.StartRegistrationRequest{
		TenantID:   "t1",
		DeviceName: "expiring-dev",
		PublicKey:  pub2,
	})
	if err != nil {
		t.Fatal(err)
	}
	if p, err := svc.PollRegistration(ctx, regExp.ID); err != nil || p.Status != "pending" {
		t.Fatalf("PollRegistration pending = (%+v, %v)", p, err)
	}
	now = now.Add(10 * time.Minute)
	if p, err := svc.PollRegistration(ctx, regExp.ID); err != nil || p.Status != "expired" {
		t.Fatalf("PollRegistration expired = (%+v, %v)", p, err)
	}
	if _, err := svc.ApproveRegistration(aliceT1, nil, regExp.ID, ""); !errors.Is(err, deviceauth.ErrExpired) {
		t.Fatalf("ApproveRegistration expired = %v, want ErrExpired", err)
	}

	// ListDevices: unbound -> ErrDenied, bound -> returns dev1.
	if _, err := svc.ListDevices(ctx); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("ListDevices unbound = %v", err)
	}
	devs, err := svc.ListDevices(aliceT1)
	if err != nil || len(devs) != 1 || devs[0].ID != dev1.ID {
		t.Fatalf("ListDevices = (%+v, %v)", devs, err)
	}

	// IssueChallenge errors: missing device, store error.
	if _, err := svc.IssueChallenge(ctx, "missing-dev"); !errors.Is(err, deviceauth.ErrNotFound) {
		t.Fatalf("IssueChallenge missing = %v", err)
	}
	stub.createChErr = boom
	if _, err := svc.IssueChallenge(ctx, dev1.ID); !errors.Is(err, boom) {
		t.Fatalf("IssueChallenge store err = %v", err)
	}
	stub.createChErr = nil

	// VerifyChallenge errors: missing challenge, GetDevice error, invalid base64, wrong sig, revoked device.
	if _, _, err := svc.VerifyChallenge(ctx, "missing-ch", "sig"); !errors.Is(err, deviceauth.ErrNotFound) {
		t.Fatalf("VerifyChallenge missing = %v", err)
	}
	ch1, err := svc.IssueChallenge(ctx, dev1.ID)
	if err != nil {
		t.Fatal(err)
	}
	stub.getDevErr = boom
	if _, _, err := svc.VerifyChallenge(ctx, ch1.ID, deviceauth.SignChallenge(ch1, priv1)); !errors.Is(err, boom) {
		t.Fatalf("VerifyChallenge GetDevice err = %v", err)
	}
	stub.getDevErr = nil

	ch2, _ := svc.IssueChallenge(ctx, dev1.ID)
	if _, _, err := svc.VerifyChallenge(ctx, ch2.ID, "!!!bad-base64!!!"); !errors.Is(err, deviceauth.ErrInvalidSig) {
		t.Fatalf("VerifyChallenge bad b64 = %v, want ErrInvalidSig", err)
	}
	ch3, _ := svc.IssueChallenge(ctx, dev1.ID)
	if _, _, err := svc.VerifyChallenge(ctx, ch3.ID, deviceauth.SignChallenge(ch3, priv2)); !errors.Is(err, deviceauth.ErrInvalidSig) {
		t.Fatalf("VerifyChallenge wrong key = %v, want ErrInvalidSig", err)
	}

	// Verify (secid.Verifier) edge cases: wrong kind, malformed credential value.
	if _, err := svc.Verify(ctx, secid.Credential{Kind: secid.APIKeyKind, Value: "a.b"}); !errors.Is(err, secid.ErrUnauthenticated) {
		t.Fatalf("Verify wrong kind = %v", err)
	}
	for _, badVal := range []string{"", "nodot", ".sig", "ch."} {
		if _, err := svc.Verify(ctx, secid.Credential{Kind: secid.DeviceKind, Value: badVal}); !errors.Is(err, secid.ErrUnauthenticated) {
			t.Fatalf("Verify bad value %q = %v", badVal, err)
		}
	}

	// RotateKey error branches: invalid args, missing device, same key, bad oldProofSig, bad newProofSig.
	if _, err := svc.RotateKey(ctx, "", pub2, nil, nil); !errors.Is(err, deviceauth.ErrInvalid) {
		t.Fatalf("RotateKey empty id = %v", err)
	}
	if _, err := svc.RotateKey(ctx, dev1.ID, []byte("short"), nil, nil); !errors.Is(err, deviceauth.ErrInvalid) {
		t.Fatalf("RotateKey short key = %v", err)
	}
	if _, err := svc.RotateKey(ctx, "missing", pub2, nil, nil); !errors.Is(err, deviceauth.ErrNotFound) {
		t.Fatalf("RotateKey missing = %v", err)
	}
	if _, err := svc.RotateKey(ctx, dev1.ID, pub1, nil, nil); !errors.Is(err, deviceauth.ErrInvalid) {
		t.Fatalf("RotateKey same key = %v, want ErrInvalid", err)
	}
	fp2 := deviceauth.PublicKeyFingerprint(pub2)
	validOld := ed25519.Sign(priv1, deviceauth.RotationProofPayload(dev1.ID, fp2))
	if _, err := svc.RotateKey(ctx, dev1.ID, pub2, []byte("short"), validOld); !errors.Is(err, deviceauth.ErrInvalidSig) {
		t.Fatalf("RotateKey bad old proof = %v, want ErrInvalidSig", err)
	}
	if _, err := svc.RotateKey(ctx, dev1.ID, pub2, validOld, []byte("short")); !errors.Is(err, deviceauth.ErrInvalidSig) {
		t.Fatalf("RotateKey bad new proof = %v, want ErrInvalidSig", err)
	}

	// Revoke error branches: authz denied, unbound ctx, store error, then revoke without OnRevoked hook.
	if err := svc.Revoke(aliceT1, denyAll{}, dev1.ID); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("Revoke denied = %v", err)
	}
	if err := svc.Revoke(ctx, nil, dev1.ID); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("Revoke unbound = %v", err)
	}
	stub.revokeDevErr = boom
	if err := svc.Revoke(aliceT1, nil, dev1.ID); !errors.Is(err, boom) {
		t.Fatalf("Revoke store err = %v", err)
	}
	stub.revokeDevErr = nil

	// Issue a challenge before revoking, then revoke, then verify both IssueChallenge, VerifyChallenge, and RotateKey reject with ErrRevoked.
	chBeforeRev, err := svc.IssueChallenge(ctx, dev1.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.Revoke(aliceT1, nil, dev1.ID); err != nil {
		t.Fatalf("Revoke: %v", err)
	}
	if _, err := svc.IssueChallenge(ctx, dev1.ID); !errors.Is(err, deviceauth.ErrRevoked) {
		t.Fatalf("IssueChallenge revoked = %v, want ErrRevoked", err)
	}
	if _, _, err := svc.VerifyChallenge(ctx, chBeforeRev.ID, deviceauth.SignChallenge(chBeforeRev, priv1)); !errors.Is(err, deviceauth.ErrRevoked) {
		t.Fatalf("VerifyChallenge revoked = %v, want ErrRevoked", err)
	}
	if _, err := svc.RotateKey(ctx, dev1.ID, pub2, validOld, validOld); !errors.Is(err, deviceauth.ErrRevoked) {
		t.Fatalf("RotateKey revoked = %v, want ErrRevoked", err)
	}
}

func TestSignAndVerifyHTTPRequestEdgeCases(t *testing.T) {
	ctx := context.Background()
	stub := &stubDevStore{base: newTestDevStore(t)}
	now := time.Date(2026, 12, 4, 15, 0, 0, 0, time.UTC)

	svc, err := deviceauth.NewService(deviceauth.Config{
		Store:        stub,
		ReplayWindow: 2 * time.Minute,
		MaxBodyBytes: 16,
		Clock:        clock.Func(func() time.Time { return now }),
	})
	if err != nil {
		t.Fatal(err)
	}

	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	reg, err := svc.StartRegistration(ctx, deviceauth.StartRegistrationRequest{
		TenantID:   "t1",
		DeviceName: "http-dev",
		PublicKey:  pub,
	})
	if err != nil {
		t.Fatal(err)
	}
	dev, err := svc.ApproveRegistration(bindUser(t, "alice", "t1"), nil, reg.ID, "")
	if err != nil {
		t.Fatal(err)
	}

	// SignHTTPRequest validation & body read error & zero timestamp default.
	if err := deviceauth.SignHTTPRequest(nil, dev.ID, priv, now); !errors.Is(err, deviceauth.ErrInvalid) {
		t.Fatalf("SignHTTPRequest nil req = %v", err)
	}
	reqBad := httptest.NewRequest(http.MethodPost, "/x", nil)
	if err := deviceauth.SignHTTPRequest(reqBad, "", priv, now); !errors.Is(err, deviceauth.ErrInvalid) {
		t.Fatalf("SignHTTPRequest empty id = %v", err)
	}
	if err := deviceauth.SignHTTPRequest(reqBad, dev.ID, []byte("short"), now); !errors.Is(err, deviceauth.ErrInvalid) {
		t.Fatalf("SignHTTPRequest short key = %v", err)
	}
	readBoom := errors.New("read-failed")
	reqErrBody := httptest.NewRequest(http.MethodPost, "/x", nil)
	reqErrBody.Body = errReader{err: readBoom}
	if err := deviceauth.SignHTTPRequest(reqErrBody, dev.ID, priv, now); !errors.Is(err, readBoom) {
		t.Fatalf("SignHTTPRequest err body = %v, want %v", err, readBoom)
	}
	// Zero time defaults to time.Now().UTC().
	reqZeroTime := httptest.NewRequest(http.MethodGet, "/status", nil)
	if err := deviceauth.SignHTTPRequest(reqZeroTime, dev.ID, priv, time.Time{}); err != nil {
		t.Fatalf("SignHTTPRequest zero time: %v", err)
	}
	if reqZeroTime.Header.Get(deviceauth.HeaderDeviceTimestamp) == "" {
		t.Fatalf("missing timestamp header")
	}

	// VerifyHTTPRequest nil checks.
	var nilSvc *deviceauth.Service
	if _, err := nilSvc.VerifyHTTPRequest(ctx, reqZeroTime); !errors.Is(err, deviceauth.ErrInvalid) {
		t.Fatalf("nilSvc.VerifyHTTPRequest = %v", err)
	}
	if _, err := svc.VerifyHTTPRequest(ctx, nil); !errors.Is(err, deviceauth.ErrInvalid) {
		t.Fatalf("VerifyHTTPRequest nil req = %v", err)
	}
	if _, err := svc.VerifyHTTPRequest(nil, reqZeroTime); !errors.Is(err, deviceauth.ErrInvalid) {
		t.Fatalf("VerifyHTTPRequest nil ctx = %v", err)
	}

	// Missing headers and oversized nonce (>128 chars).
	reqNoHeaders := httptest.NewRequest(http.MethodGet, "/status", nil)
	if _, err := svc.VerifyHTTPRequest(ctx, reqNoHeaders); !errors.Is(err, deviceauth.ErrInvalidSig) {
		t.Fatalf("VerifyHTTPRequest missing headers = %v", err)
	}
	reqLongNonce := httptest.NewRequest(http.MethodGet, "/status", nil)
	_ = deviceauth.SignHTTPRequest(reqLongNonce, dev.ID, priv, now)
	reqLongNonce.Header.Set(deviceauth.HeaderDeviceNonce, strings.Repeat("a", 129))
	if _, err := svc.VerifyHTTPRequest(ctx, reqLongNonce); !errors.Is(err, deviceauth.ErrInvalidSig) {
		t.Fatalf("VerifyHTTPRequest long nonce = %v", err)
	}

	// Non-integer timestamp.
	reqBadTS := httptest.NewRequest(http.MethodGet, "/status", nil)
	_ = deviceauth.SignHTTPRequest(reqBadTS, dev.ID, priv, now)
	reqBadTS.Header.Set(deviceauth.HeaderDeviceTimestamp, "not-a-number")
	if _, err := svc.VerifyHTTPRequest(ctx, reqBadTS); !errors.Is(err, deviceauth.ErrInvalidSig) {
		t.Fatalf("VerifyHTTPRequest bad ts = %v", err)
	}

	// Past timestamp outside skew window -> ErrExpired.
	reqPast := httptest.NewRequest(http.MethodGet, "/status", nil)
	_ = deviceauth.SignHTTPRequest(reqPast, dev.ID, priv, now.Add(-5*time.Minute))
	if _, err := svc.VerifyHTTPRequest(ctx, reqPast); !errors.Is(err, deviceauth.ErrExpired) {
		t.Fatalf("VerifyHTTPRequest past skew = %v, want ErrExpired", err)
	}

	// Future timestamp outside skew window (exercises skew < 0 negation) -> ErrExpired.
	reqFutureFar := httptest.NewRequest(http.MethodGet, "/status", nil)
	_ = deviceauth.SignHTTPRequest(reqFutureFar, dev.ID, priv, now.Add(5*time.Minute))
	if _, err := svc.VerifyHTTPRequest(ctx, reqFutureFar); !errors.Is(err, deviceauth.ErrExpired) {
		t.Fatalf("VerifyHTTPRequest future skew = %v, want ErrExpired", err)
	}

	// Slight future timestamp within window -> succeeds and restores body.
	reqFutureNear := httptest.NewRequest(http.MethodPost, "/ok", bytes.NewReader([]byte("hello")))
	_ = deviceauth.SignHTTPRequest(reqFutureNear, dev.ID, priv, now.Add(30*time.Second))
	if _, err := svc.VerifyHTTPRequest(ctx, reqFutureNear); err != nil {
		t.Fatalf("VerifyHTTPRequest slight future skew: %v", err)
	}
	restored, _ := io.ReadAll(reqFutureNear.Body)
	if string(restored) != "hello" {
		t.Fatalf("restored body = %q, want hello", string(restored))
	}

	// Invalid base64 signature.
	reqBadSig := httptest.NewRequest(http.MethodGet, "/status", nil)
	_ = deviceauth.SignHTTPRequest(reqBadSig, dev.ID, priv, now)
	reqBadSig.Header.Set(deviceauth.HeaderDeviceSignature, "!!!bad!!!")
	if _, err := svc.VerifyHTTPRequest(ctx, reqBadSig); !errors.Is(err, deviceauth.ErrInvalidSig) {
		t.Fatalf("VerifyHTTPRequest bad sig = %v", err)
	}

	// Unknown device -> ErrNotFound.
	reqMissingDev := httptest.NewRequest(http.MethodGet, "/status", nil)
	_ = deviceauth.SignHTTPRequest(reqMissingDev, "dev_unknown", priv, now)
	if _, err := svc.VerifyHTTPRequest(ctx, reqMissingDev); !errors.Is(err, deviceauth.ErrNotFound) {
		t.Fatalf("VerifyHTTPRequest missing dev = %v, want ErrNotFound", err)
	}

	// Body exceeds MaxBodyBytes (16) -> ErrInvalid.
	reqBigBody := httptest.NewRequest(http.MethodPost, "/big", bytes.NewReader([]byte(strings.Repeat("x", 32))))
	_ = deviceauth.SignHTTPRequest(reqBigBody, dev.ID, priv, now)
	if _, err := svc.VerifyHTTPRequest(ctx, reqBigBody); !errors.Is(err, deviceauth.ErrInvalid) {
		t.Fatalf("VerifyHTTPRequest oversized body = %v, want ErrInvalid", err)
	}

	// Store.RecordRequestNonce error propagation.
	reqNonceErr := httptest.NewRequest(http.MethodGet, "/status", nil)
	_ = deviceauth.SignHTTPRequest(reqNonceErr, dev.ID, priv, now)
	nonceBoom := errors.New("boom-nonce")
	stub.recordNonceErr = nonceBoom
	if _, err := svc.VerifyHTTPRequest(ctx, reqNonceErr); !errors.Is(err, nonceBoom) {
		t.Fatalf("VerifyHTTPRequest nonce err = %v, want %v", err, nonceBoom)
	}
	stub.recordNonceErr = nil
}
