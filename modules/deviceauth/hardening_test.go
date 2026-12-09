package deviceauth_test

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/modules/deviceauth"
	devdb "github.com/pangolin-framework/pangolin/modules/deviceauth/database"
	"github.com/pangolin-framework/pangolin/persistence/migration"
	"github.com/pangolin-framework/pangolin/persistence/sqlite"
	secid "github.com/pangolin-framework/pangolin/security/identity"
	"github.com/pangolin-framework/pangolin/security/scope"
)

func bindPrincipalKind(t *testing.T, p scope.PrincipalRef, tenantID string) context.Context {
	t.Helper()
	reg, err := scope.NewRegistry(func(context.Context) (scope.PrincipalRef, string, bool) {
		return p, tenantID, true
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

type impersonatingVerifier struct {
	actor  scope.PrincipalRef
	target scope.PrincipalRef
	tenant string
}

func (impersonatingVerifier) Kind() string { return secid.BearerKind }
func (v impersonatingVerifier) Verify(context.Context, secid.Credential) (secid.Result, error) {
	a := v.actor
	return secid.Result{
		Status:     secid.StatusAuthenticated,
		Principal:  v.target,
		Actor:      &a,
		Tenant:     v.tenant,
		Method:     secid.MethodImpersonation,
		Assurances: []string{"impersonated"},
	}, nil
}

func bindImpersonatedUser(t *testing.T, actorID, targetID, tenantID string) context.Context {
	t.Helper()
	pipe, err := secid.NewPipeline(impersonatingVerifier{
		actor:  scope.PrincipalRef{Kind: secid.PrincipalUser, ID: actorID},
		target: scope.PrincipalRef{Kind: secid.PrincipalUser, ID: targetID},
		tenant: tenantID,
	})
	if err != nil {
		t.Fatal(err)
	}
	impAuthCtx, err := pipe.Authenticate(context.Background(), "fake-imp-tok")
	if err != nil {
		t.Fatal(err)
	}
	reg, err := scope.NewRegistry(func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{Kind: secid.PrincipalUser, ID: targetID}, tenantID, true
	}, tenantProv{})
	if err != nil {
		t.Fatal(err)
	}
	ctx, err := reg.Bind(impAuthCtx, scope.ScopeRef{TenantID: tenantID, Kind: "tenant", ID: tenantID})
	if err != nil {
		t.Fatal(err)
	}
	return ctx
}

func TestConfirmCodeRedactionAndBruteForceLockout(t *testing.T) {
	ctx := context.Background()
	store := newTestDevStore(t)
	now := time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)

	svc, err := deviceauth.NewService(deviceauth.Config{
		Store:              store,
		MaxConfirmAttempts: 5,
		Clock:              clock.Func(func() time.Time { return now }),
	})
	if err != nil {
		t.Fatal(err)
	}
	pub, _, _ := ed25519.GenerateKey(rand.Reader)
	reg, err := svc.StartRegistration(ctx, deviceauth.StartRegistrationRequest{
		TenantID:           "t1",
		DeviceName:         "cli-bf",
		PublicKey:          pub,
		RequireConfirmCode: true,
	})
	if err != nil || reg.ConfirmCode == "" {
		t.Fatalf("StartRegistration = (%+v, %v)", reg, err)
	}

	// High #10: PollRegistration MUST NEVER return plaintext ConfirmCode or ConfirmCodeHash!
	polled, err := svc.PollRegistration(ctx, reg.ID)
	if err != nil {
		t.Fatal(err)
	}
	if polled.ConfirmCode != "" || polled.ConfirmCodeHash != "" {
		t.Fatalf("PollRegistration leaked confirm code: code=%q hash=%q", polled.ConfirmCode, polled.ConfirmCodeHash)
	}

	// High #10: 5 failed confirmation attempts auto-reject the registration!
	aliceCtx := bindUser(t, "alice", "t1")
	for i := 0; i < 5; i++ {
		if _, err := svc.ApproveRegistration(aliceCtx, nil, reg.ID, "XXXX-YYYY"); !errors.Is(err, deviceauth.ErrInvalidCode) {
			t.Fatalf("attempt %d = %v, want ErrInvalidCode", i+1, err)
		}
	}
	polledAfter, err := svc.PollRegistration(ctx, reg.ID)
	if err != nil || polledAfter.Status != "rejected" {
		t.Fatalf("status after 5 failed attempts = (%q, %v), want rejected", polledAfter.Status, err)
	}
	// Even with the REAL confirm code, attempt 6 is rejected with ErrInvalid!
	if _, err := svc.ApproveRegistration(aliceCtx, nil, reg.ID, reg.ConfirmCode); !errors.Is(err, deviceauth.ErrInvalid) {
		t.Fatalf("approve after brute-force lockout = %v, want ErrInvalid", err)
	}
}

func TestHigh11AuthzNilSelfServiceImpersonationCrossUserAndCrossTenantRevoke(t *testing.T) {
	ctx := context.Background()
	store := newTestDevStore(t)
	now := time.Date(2026, 12, 5, 11, 0, 0, 0, time.UTC)

	var revokedHookCalls int
	svc, err := deviceauth.NewService(deviceauth.Config{
		Store: store,
		Clock: clock.Func(func() time.Time { return now }),
		OnRevoked: func(context.Context, string, string) {
			revokedHookCalls++
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	pub, _, _ := ed25519.GenerateKey(rand.Reader)
	reg, err := svc.StartRegistration(ctx, deviceauth.StartRegistrationRequest{
		TenantID:   "t1",
		DeviceName: "alice-dev",
		PublicKey:  pub,
	})
	if err != nil {
		t.Fatal(err)
	}

	// Service principal with authz == nil cannot self-approve a device!
	svcCtx := bindPrincipalKind(t, scope.PrincipalRef{Kind: secid.PrincipalService, ID: "apikey:ak_1"}, "t1")
	if _, err := svc.ApproveRegistration(svcCtx, nil, reg.ID, ""); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("service ApproveRegistration(authz=nil) = %v, want ErrDenied", err)
	}
	// Impersonated caller cannot approve a device!
	impCtx := bindImpersonatedUser(t, "admin", "alice", "t1")
	if _, err := svc.ApproveRegistration(impCtx, allowAll{}, reg.ID, ""); !errors.Is(err, secid.ErrImpersonationDenied) {
		t.Fatalf("impersonated ApproveRegistration = %v, want ErrImpersonationDenied", err)
	}

	// Alice approves legitimately.
	aliceT1 := bindUser(t, "alice", "t1")
	bobT1 := bindUser(t, "bob", "t1")
	aliceT2 := bindUser(t, "alice", "t2")
	dev, err := svc.ApproveRegistration(aliceT1, nil, reg.ID, "")
	if err != nil {
		t.Fatal(err)
	}

	// Impersonated caller with authz == nil cannot self-revoke!
	if err := svc.Revoke(impCtx, nil, dev.ID); !errors.Is(err, secid.ErrImpersonationDenied) {
		t.Fatalf("impersonated Revoke(authz=nil) = %v, want ErrImpersonationDenied", err)
	}
	// Cross-user self-service (bob with authz == nil trying to revoke alice's device) -> ErrDenied!
	if err := svc.Revoke(bobT1, nil, dev.ID); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("cross-user Revoke(authz=nil) = %v, want ErrDenied", err)
	}
	// Cross-tenant admin (alice in t2 with allowAll trying to revoke t1 device) -> ErrNotFound, OnRevoked NOT called!
	if err := svc.Revoke(aliceT2, allowAll{}, dev.ID); !errors.Is(err, deviceauth.ErrNotFound) {
		t.Fatalf("cross-tenant Revoke = %v, want ErrNotFound", err)
	}
	if revokedHookCalls != 0 {
		t.Fatalf("OnRevoked fired %d times on rejected revokes, want 0", revokedHookCalls)
	}
	// Admin in same scope holding PermissionManage CAN revoke alice's device.
	if err := svc.Revoke(bobT1, allowAll{}, dev.ID); err != nil {
		t.Fatalf("same-tenant admin Revoke = %v", err)
	}
	if revokedHookCalls != 1 {
		t.Fatalf("OnRevoked fired %d times, want 1", revokedHookCalls)
	}
}

func TestHigh12RotateKeyProofSwapReplayAndConcurrentCAS(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "dev_race.db")
	res, err := sqlite.Open(sqlite.Config{Path: dbPath + "?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)", MaxOpen: 4})
	if err != nil {
		t.Fatal(err)
	}
	defer res.Pool().Close()

	dialect := res.Dialect()
	runner, err := migration.New(res.Pool(), dialect, migration.JoinFS(map[string]fs.FS{
		"deviceauth": devdb.MigrationsFor(dialect.Engine),
	}), 4800030, 5000000)
	if err != nil {
		t.Fatal(err)
	}
	if err := runner.Apply(ctx, []migration.ModuleMigrations{{Module: "deviceauth", Directory: "deviceauth"}}); err != nil {
		t.Fatal(err)
	}
	store, _ := devdb.NewStore(res.Pool(), dialect)
	now := time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)

	svc, err := deviceauth.NewService(deviceauth.Config{
		Store:        store,
		ReplayWindow: 2 * time.Minute,
		Clock:        clock.Func(func() time.Time { return now }),
	})
	if err != nil {
		t.Fatal(err)
	}

	pub1, priv1, _ := ed25519.GenerateKey(rand.Reader)
	pub2, priv2, _ := ed25519.GenerateKey(rand.Reader)
	reg, err := svc.StartRegistration(ctx, deviceauth.StartRegistrationRequest{
		TenantID: "t1", DeviceName: "rot-dev", PublicKey: pub1,
	})
	if err != nil {
		t.Fatal(err)
	}
	dev, err := svc.ApproveRegistration(bindUser(t, "alice", "t1"), nil, reg.ID, "")
	if err != nil {
		t.Fatal(err)
	}

	// Rotate K1 -> K2 legitimately.
	fp1 := dev.Fingerprint
	fp2 := deviceauth.PublicKeyFingerprint(pub2)
	oldProof := ed25519.Sign(priv1, deviceauth.RotationProofPayload(dev.ID, fp2))
	newProof := ed25519.Sign(priv2, deviceauth.RotationProofPayload(dev.ID, fp1))
	if _, err := svc.RotateKey(ctx, dev.ID, pub2, oldProof, newProof); err != nil {
		t.Fatalf("RotateKey K1->K2: %v", err)
	}

	// High #12: Proof-swap rollback attack (attacker swaps oldProof & newProof to roll K2 back to K1) MUST fail with ErrReplayDetected!
	if _, err := svc.RotateKey(ctx, dev.ID, pub1, newProof, oldProof); !errors.Is(err, deviceauth.ErrReplayDetected) {
		t.Fatalf("proof-swap rollback attack = %v, want ErrReplayDetected", err)
	}
	// PruneExpiredNonces at now+10h MUST NOT prune burned rotation proof hashes!
	now = now.Add(10 * time.Hour)
	if _, err := svc.PruneExpiredNonces(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.RotateKey(ctx, dev.ID, pub1, newProof, oldProof); !errors.Is(err, deviceauth.ErrReplayDetected) {
		t.Fatalf("proof-swap after nonce prune = %v, want ErrReplayDetected", err)
	}

	// Barrier concurrency test: 8 goroutines racing RotateKey from K2 to distinct K3_i -> strictly 1 succeeds, 7 get ErrConflict!
	const workers = 8
	pubs := make([]ed25519.PublicKey, workers)
	oldSigs := make([][]byte, workers)
	newSigs := make([][]byte, workers)
	for i := 0; i < workers; i++ {
		p, pr, _ := ed25519.GenerateKey(rand.Reader)
		pubs[i] = p
		fpi := deviceauth.PublicKeyFingerprint(p)
		oldSigs[i] = ed25519.Sign(priv2, deviceauth.RotationProofPayload(dev.ID, fpi))
		newSigs[i] = ed25519.Sign(pr, deviceauth.RotationProofPayload(dev.ID, fp2))
	}

	start := make(chan struct{})
	var wg sync.WaitGroup
	var okCount atomic.Int32
	var conflictCount atomic.Int32
	var invalidSigCount atomic.Int32
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			<-start
			_, err := svc.RotateKey(ctx, dev.ID, pubs[idx], oldSigs[idx], newSigs[idx])
			if err == nil {
				okCount.Add(1)
			} else if errors.Is(err, deviceauth.ErrConflict) {
				conflictCount.Add(1)
			} else if errors.Is(err, deviceauth.ErrInvalidSig) {
				// Goroutine ran GetDevice after winner had already committed K3_winner.
				invalidSigCount.Add(1)
			} else {
				t.Errorf("worker %d unexpected RotateKey error: %v", idx, err)
			}
		}(i)
	}
	close(start)
	wg.Wait()
	if okCount.Load() != 1 || okCount.Load()+conflictCount.Load()+invalidSigCount.Load() != workers {
		t.Fatalf("concurrent RotateKey: ok=%d conflict=%d invalidSig=%d total=%d",
			okCount.Load(), conflictCount.Load(), invalidSigCount.Load(), workers)
	}

	// Deterministic Store.RotateDeviceKey CAS barrier: all workers present the exact same expectedFingerprint -> strictly 1 ok, 7 ErrConflict!
	curDev, err := store.GetDevice(ctx, dev.ID)
	if err != nil {
		t.Fatal(err)
	}
	startCAS := make(chan struct{})
	var wgCAS sync.WaitGroup
	var casOK atomic.Int32
	var casConflict atomic.Int32
	for i := 0; i < workers; i++ {
		p, _, _ := ed25519.GenerateKey(rand.Reader)
		fp := deviceauth.PublicKeyFingerprint(p)
		wgCAS.Add(1)
		go func(newPub ed25519.PublicKey, newFP string) {
			defer wgCAS.Done()
			<-startCAS
			_, err := store.RotateDeviceKey(ctx, dev.ID, curDev.Fingerprint, newPub, newFP, now)
			if err == nil {
				casOK.Add(1)
			} else if errors.Is(err, deviceauth.ErrConflict) {
				casConflict.Add(1)
			} else {
				t.Errorf("unexpected Store.RotateDeviceKey error: %v", err)
			}
		}(p, fp)
	}
	close(startCAS)
	wgCAS.Wait()
	if casOK.Load() != 1 || casConflict.Load() != workers-1 {
		t.Fatalf("Store.RotateDeviceKey CAS barrier: ok=%d conflict=%d, want 1 and %d", casOK.Load(), casConflict.Load(), workers-1)
	}
}

func TestMedium23NonceTTLPruningAndLow28DuplicateHeadersAndNilURL(t *testing.T) {
	ctx := context.Background()
	store := newTestDevStore(t)
	now := time.Date(2026, 12, 5, 14, 0, 0, 0, time.UTC)

	svc, err := deviceauth.NewService(deviceauth.Config{
		Store:        store,
		ReplayWindow: 2 * time.Minute,
		Clock:        clock.Func(func() time.Time { return now }),
	})
	if err != nil {
		t.Fatal(err)
	}
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	reg, _ := svc.StartRegistration(ctx, deviceauth.StartRegistrationRequest{
		TenantID: "t1", DeviceName: "hdr-dev", PublicKey: pub,
	})
	dev, err := svc.ApproveRegistration(bindUser(t, "alice", "t1"), nil, reg.ID, "")
	if err != nil {
		t.Fatal(err)
	}

	// Low #28: nil URL rejected in SignHTTPRequest and VerifyHTTPRequest.
	reqNilURL := &http.Request{Method: http.MethodGet, Header: http.Header{}}
	if err := deviceauth.SignHTTPRequest(reqNilURL, dev.ID, priv, now); !errors.Is(err, deviceauth.ErrInvalid) {
		t.Fatalf("SignHTTPRequest nil URL = %v, want ErrInvalid", err)
	}
	if _, err := svc.VerifyHTTPRequest(ctx, reqNilURL); !errors.Is(err, deviceauth.ErrInvalid) {
		t.Fatalf("VerifyHTTPRequest nil URL = %v, want ErrInvalid", err)
	}
	if _, err := svc.PruneExpiredNonces(nil); !errors.Is(err, deviceauth.ErrInvalid) {
		t.Fatalf("PruneExpiredNonces nil ctx = %v, want ErrInvalid", err)
	}

	// Low #28: Duplicate X-Device-* headers rejected with ErrInvalidSig!
	for _, hdr := range []string{
		deviceauth.HeaderDeviceID,
		deviceauth.HeaderDeviceTimestamp,
		deviceauth.HeaderDeviceNonce,
		deviceauth.HeaderDeviceSignature,
	} {
		req := httptest.NewRequest(http.MethodGet, "/admin/check", nil)
		if err := deviceauth.SignHTTPRequest(req, dev.ID, priv, now); err != nil {
			t.Fatal(err)
		}
		req.Header.Add(hdr, "duplicate-smuggled-value")
		if _, err := svc.VerifyHTTPRequest(ctx, req); !errors.Is(err, deviceauth.ErrInvalidSig) {
			t.Fatalf("duplicate header %s = %v, want ErrInvalidSig", hdr, err)
		}
	}

	// Medium #23: Future-skewed request (+90s inside 2m window) gets nonce TTL = ts + 2m (now + 3m30s), NOT now + 2m!
	futureReq := httptest.NewRequest(http.MethodGet, "/admin/future", nil)
	if err := deviceauth.SignHTTPRequest(futureReq, dev.ID, priv, now.Add(90*time.Second)); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.VerifyHTTPRequest(ctx, futureReq); err != nil {
		t.Fatalf("future-skewed VerifyHTTPRequest: %v", err)
	}
	// Advance +2m30s (past old buggy now+2m TTL, STILL within ts+2m validity window of request!):
	now = now.Add(150 * time.Second)
	prunedEarly, err := svc.PruneExpiredNonces(ctx)
	if err != nil || prunedEarly != 0 {
		t.Fatalf("PruneExpiredNonces early = (%d, %v), want (0, nil)", prunedEarly, err)
	}
	// Replay MUST STILL be blocked!
	if _, err := svc.VerifyHTTPRequest(ctx, futureReq); !errors.Is(err, deviceauth.ErrReplayDetected) {
		t.Fatalf("future-skewed replay after early prune = %v, want ErrReplayDetected", err)
	}
	// Advance past ts+2m -> PruneExpiredNonces cleans up the expired nonce!
	now = now.Add(2 * time.Minute)
	prunedLate, err := svc.PruneExpiredNonces(ctx)
	if err != nil || prunedLate != 1 {
		t.Fatalf("PruneExpiredNonces late = (%d, %v), want (1, nil)", prunedLate, err)
	}
}
