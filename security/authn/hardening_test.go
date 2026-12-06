package authn

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"errors"
	"net/http"
	"sync"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/security/identity"
	"github.com/pangolin-framework/pangolin/security/keyring"
)

type stubKeyRing struct {
	activeKey keyring.Key
	activeErr error
	getKey    keyring.Key
	getErr    error
}

func (s stubKeyRing) Active(context.Context, string) (keyring.Key, error) {
	return s.activeKey.Clone(), s.activeErr
}
func (s stubKeyRing) EnsureActive(context.Context, string, keyring.Algorithm) (keyring.Key, error) {
	return s.activeKey.Clone(), s.activeErr
}
func (s stubKeyRing) Get(context.Context, string, string) (keyring.Key, error) {
	return s.getKey.Clone(), s.getErr
}
func (s stubKeyRing) List(context.Context, string) ([]keyring.KeyMetadata, error) { return nil, nil }
func (s stubKeyRing) Rotate(context.Context, string, keyring.Algorithm) (keyring.Key, error) {
	return s.activeKey.Clone(), s.activeErr
}
func (s stubKeyRing) Revoke(context.Context, string, string) error { return nil }

func TestJWKSCancelledLeaderDoesNotPoisonJoiners(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	fixture := &jwksFixture{
		status:  http.StatusOK,
		entered: make(chan struct{}, 4),
		release: make(chan struct{}),
	}
	fixture.serve(http.StatusOK, jwksDocument(t, rsaJWK("current", key)))
	v, clock := clockedValidator(t, fixture, KeyPolicy{
		CacheTTL:      time.Minute,
		FetchCooldown: 5 * time.Second,
		FetchTimeout:  5 * time.Second,
	})
	tok := mint(t, key, "current", bearerClaims(*clock))
	cred := identity.Credential{Kind: identity.BearerKind, Value: tok}

	// Start leader with cancelable context.
	leaderCtx, cancelLeader := context.WithCancel(context.Background())
	leaderDone := make(chan error, 1)
	go func() {
		_, e := v.Verify(leaderCtx, cred)
		leaderDone <- e
	}()
	<-fixture.entered

	// Join 4 honest verifiers onto the same single-flight fetch.
	const joiners = 4
	watchers := make([]*watchedCtx, joiners)
	joinerErrs := make(chan error, joiners)
	var wg sync.WaitGroup
	for i := 0; i < joiners; i++ {
		watchers[i] = watchContext(context.Background())
		wg.Add(1)
		go func(w *watchedCtx) {
			defer wg.Done()
			_, e := v.Verify(w, cred)
			joinerErrs <- e
		}(watchers[i])
	}
	for _, w := range watchers {
		<-w.waiting
	}

	// Cancel leader BEFORE releasing the upstream JWKS fetch!
	cancelLeader()
	if err := <-leaderDone; !errors.Is(err, identity.ErrUnauthenticated) {
		t.Fatalf("cancelled leader must fail closed, got %v", err)
	}

	// Now release the upstream response: every honest joiner must SUCCEED with attempts == 1!
	close(fixture.release)
	wg.Wait()
	close(joinerErrs)
	for err := range joinerErrs {
		if err != nil {
			t.Fatalf("honest joiner was poisoned by cancelled leader: %v", err)
		}
	}
	if fixture.attempts() != 1 {
		t.Fatalf("expected single fetch attempt, got %d", fixture.attempts())
	}
}

func TestKeyRingJWTWhitelistsActiveAndRetiringStatesOnly(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 5, 0, 0, 0, 0, time.UTC)
	k, err := keyring.GenerateKey(keyring.PurposeJWTSigning, keyring.AlgHS256, now)
	if err != nil {
		t.Fatal(err)
	}
	validSvc, err := NewKeyRingJWT(stubKeyRing{activeKey: k, getKey: k}, KeyRingJWTConfig{
		Issuer:   "https://iss.local",
		Audience: "api",
		Clock:    func() time.Time { return now },
	})
	if err != nil {
		t.Fatal(err)
	}
	tok, err := validSvc.Sign(ctx, TokenClaims{Subject: "u1", TenantID: "t1"})
	if err != nil {
		t.Fatalf("Sign: %v", err)
	}

	// Active and Retiring are accepted for verification.
	for _, allowedState := range []keyring.State{keyring.StateActive, keyring.StateRetiring} {
		probe := k.Clone()
		probe.State = allowedState
		svc, _ := NewKeyRingJWT(stubKeyRing{activeKey: probe, getKey: probe}, KeyRingJWTConfig{
			Issuer:   "https://iss.local",
			Audience: "api",
			Clock:    func() time.Time { return now },
		})
		if _, err := svc.ParseAndVerify(ctx, tok); err != nil {
			t.Fatalf("expected state %q accepted for verify, got %v", allowedState, err)
		}
	}

	// Revoked, empty, or unknown states MUST fail closed!
	for _, rejectedState := range []keyring.State{keyring.StateRevoked, keyring.State(""), keyring.State("pending"), keyring.State("compromised")} {
		probe := k.Clone()
		probe.State = rejectedState
		svc, _ := NewKeyRingJWT(stubKeyRing{activeKey: probe, getKey: probe}, KeyRingJWTConfig{
			Issuer:   "https://iss.local",
			Audience: "api",
			Clock:    func() time.Time { return now },
		})
		if _, err := svc.ParseAndVerify(ctx, tok); !errors.Is(err, identity.ErrUnauthenticated) {
			t.Fatalf("state %q must be rejected on verify, got %v", rejectedState, err)
		}
		if _, err := svc.Sign(ctx, TokenClaims{Subject: "u1", TenantID: "t1"}); !errors.Is(err, keyring.ErrKeyRevoked) {
			t.Fatalf("state %q must be rejected on Sign, got %v", rejectedState, err)
		}
	}
}

func TestKeyRingJWTConcurrentSignVerifyAndRotate(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 5, 0, 0, 0, 0, time.UTC)
	store, _ := keyring.NewMemoryStore()
	mgr, _ := keyring.NewManager(store,
		keyring.WithClock(func() time.Time { return now }),
		keyring.WithAutoInit(map[string]keyring.Algorithm{keyring.PurposeJWTSigning: keyring.AlgHS256}),
	)
	svc, _ := NewKeyRingJWT(mgr, KeyRingJWTConfig{
		Issuer:   "https://iss.local",
		Audience: "api",
		Clock:    func() time.Time { return now },
	})

	const workers = 12
	start := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(workers)
	for i := 0; i < workers; i++ {
		go func(id int) {
			defer wg.Done()
			<-start
			if id == 0 {
				for j := 0; j < 5; j++ {
					if _, err := mgr.Rotate(ctx, keyring.PurposeJWTSigning, keyring.AlgHS256); err != nil {
						t.Errorf("Rotate: %v", err)
						return
					}
				}
				return
			}
			for j := 0; j < 10; j++ {
				tok, err := svc.Sign(ctx, TokenClaims{Subject: "u1", TenantID: "t1"})
				if err != nil {
					t.Errorf("Sign: %v", err)
					return
				}
				if _, err := svc.ParseAndVerify(ctx, tok); err != nil {
					t.Errorf("ParseAndVerify: %v", err)
					return
				}
			}
		}(i)
	}
	close(start)
	wg.Wait()
}
