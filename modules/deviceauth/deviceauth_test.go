package deviceauth_test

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
	"strings"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/modules/deviceauth"
	devdb "github.com/pangolin-framework/pangolin/modules/deviceauth/database"
	dbport "github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/migration"
	"github.com/pangolin-framework/pangolin/persistence/sqlite"
	secid "github.com/pangolin-framework/pangolin/security/identity"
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
		Clock:           func() time.Time { return now },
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
