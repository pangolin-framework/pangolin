package pubkeyauth_test

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/modules/pubkeyauth"
	pkdb "github.com/pangolin-framework/pangolin/modules/pubkeyauth/database"
	dbport "github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/migration"
	"github.com/pangolin-framework/pangolin/persistence/sqlite"
	secid "github.com/pangolin-framework/pangolin/security/identity"
	"github.com/pangolin-framework/pangolin/security/policy"
	"github.com/pangolin-framework/pangolin/security/scope"
)

type allowAll struct{}

func (allowAll) Authorize(context.Context, string) error { return nil }

type denyAll struct{}

func (denyAll) Authorize(context.Context, string) error { return scope.ErrDenied }

type tenantProv struct{}

func (tenantProv) Kinds() []string { return []string{"tenant"} }
func (tenantProv) Resolve(_ context.Context, p scope.PrincipalRef, ref scope.ScopeRef) (scope.ScopeBinding, error) {
	return scope.ScopeBinding{Ref: ref, Principal: p, AuthorityRevision: "1"}, nil
}
func (tenantProv) Authorize(context.Context, scope.ScopeBinding, string) error { return nil }

type errReader struct{ err error }

func (e errReader) Read([]byte) (int, error) { return 0, e.err }
func (e errReader) Close() error             { return nil }

func newSQLiteStore(t *testing.T, maxOpen int) (*pkdb.Store, func()) {
	t.Helper()
	res, err := sqlite.Open(sqlite.Config{Path: filepath.Join(t.TempDir(), "pubkeyauth.db"), MaxOpen: maxOpen})
	if err != nil {
		t.Fatal(err)
	}
	dialect := res.Dialect()
	runner, err := migration.New(res.Pool(), dialect, migration.JoinFS(map[string]fs.FS{
		"pubkeyauth": pkdb.MigrationsFor(dialect.Engine),
	}), 4900001, 5000000)
	if err != nil {
		_ = res.Pool().Close()
		t.Fatal(err)
	}
	if err := runner.Apply(context.Background(), []migration.ModuleMigrations{{Module: "pubkeyauth", Directory: "pubkeyauth"}}); err != nil {
		_ = res.Pool().Close()
		t.Fatal(err)
	}
	store, err := pkdb.NewStore(res.Pool(), dialect)
	if err != nil {
		_ = res.Pool().Close()
		t.Fatal(err)
	}
	return store, func() { _ = res.Pool().Close() }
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

func bindImpersonatedUser(t *testing.T, actorID, subjectID, tenantID string) context.Context {
	t.Helper()
	var impVer secid.Verifier = impStubVerifier{actor: actorID, subject: subjectID, tenant: tenantID}
	pipe, err := secid.NewPipeline(impVer)
	if err != nil {
		t.Fatal(err)
	}
	authed, err := pipe.AuthenticateCredential(context.Background(), secid.Credential{Kind: "imp", Value: "ok"})
	if err != nil {
		t.Fatal(err)
	}
	reg, err := scope.NewRegistry(secid.Identity, tenantProv{})
	if err != nil {
		t.Fatal(err)
	}
	ctx, err := reg.Bind(authed, scope.ScopeRef{TenantID: tenantID, Kind: "tenant", ID: tenantID})
	if err != nil {
		t.Fatal(err)
	}
	return ctx
}

type impStubVerifier struct {
	actor, subject, tenant string
}

func (v impStubVerifier) Kind() string { return "imp" }
func (v impStubVerifier) Verify(context.Context, secid.Credential) (secid.Result, error) {
	actor := scope.PrincipalRef{Kind: secid.PrincipalUser, ID: v.actor}
	return secid.Result{
		Status:    secid.StatusAuthenticated,
		Principal: scope.PrincipalRef{Kind: secid.PrincipalUser, ID: v.subject},
		Actor:     &actor,
		Tenant:    v.tenant,
		Method:    secid.MethodImpersonation,
	}, nil
}

// TestPortholeQalumExactWireVectorsAndFullFlow verifies byte-for-byte compatibility
// with the porthole/qalum wire protocol:
//   - StartEnrollment returns handle + login_url + fingerprint (NO confirm code)
//   - ApproveEnrollment (with account confirm policy) issues code for browser & enters awaiting_confirmation
//   - PollEnrollment returns awaiting_confirmation without leaking code/hash
//   - ConfirmEnrollment returns InvalidCodeError{AttemptsLeft} on wrong code and activates key on match
//   - Control-channel challenge signs "qalum-device-key-challenge-v2\x00<aud>\x00<keyID>\x00<raw32BNonce>"
//   - Management HTTP request signs "qalum-device-key-request-v1\x00<aud>\x00<keyID>\x00<METHOD>\x00<requestURI>\x00<sha256Hex(body)>\x00<raw32BNonce>"
//   - 3 headers: Qalum-Device-Key-Id, Qalum-Challenge, Qalum-Signature
//   - Manual public-key import (ImportKey) skips enrollment/poll
func TestPortholeQalumExactWireVectorsAndFullFlow(t *testing.T) {
	ctx := context.Background()
	store, cleanup := newSQLiteStore(t, 2)
	defer cleanup()

	now := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)
	var revokedKey string
	qalumProto := pubkeyauth.Protocol{
		Audience:        "https://qalum.example.com",
		ChallengeDomain: "qalum-device-key-challenge-v2",
		RequestDomain:   "qalum-device-key-request-v1",
		Headers: pubkeyauth.HeaderNames{
			KeyID:     "Qalum-Device-Key-Id",
			Challenge: "Qalum-Challenge",
			Signature: "Qalum-Signature",
		},
	}
	svc, err := pubkeyauth.NewService(pubkeyauth.Config{
		Store:              store,
		Accounts:           pubkeyauth.WithoutAccountCheck(),
		Protocol:           qalumProto,
		ApprovalBaseURL:    "https://qalum.example.com/console/devices/approve",
		EnrollmentTTL:      10 * time.Minute,
		ConfirmTTL:         5 * time.Minute,
		PollInterval:       3 * time.Second,
		ChallengeTTL:       2 * time.Minute,
		MaxConfirmAttempts: 3,
		Clock:              clock.Func(func() time.Time { return now }),
		OnRevoked: func(_ context.Context, _, id string) {
			revokedKey = id
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	// Tolerant DecodePublicKey across all 4 base64 variants.
	for _, encoded := range []string{
		base64.RawURLEncoding.EncodeToString(pub),
		base64.StdEncoding.EncodeToString(pub),
		base64.RawStdEncoding.EncodeToString(pub),
		base64.URLEncoding.EncodeToString(pub),
	} {
		decoded, err := pubkeyauth.DecodePublicKey(encoded)
		if err != nil || !bytes.Equal(decoded, pub) {
			t.Fatalf("DecodePublicKey(%q) = (%x, %v)", encoded, decoded, err)
		}
	}

	// 1. StartEnrollment (CLI/Desktop) — NO confirmation code generated yet.
	enr, err := svc.StartEnrollment(ctx, pubkeyauth.StartEnrollmentRequest{
		TenantID:              "t1",
		PublicKey:             pub,
		Hostname:              "workstation-01",
		Label:                 "Dev Laptop",
		RegisteredFrom:        "203.0.113.10",
		RegisteredFromTrusted: true,
	})
	if err != nil {
		t.Fatalf("StartEnrollment: %v", err)
	}
	if enr.Status != pubkeyauth.StatusPending || enr.ConfirmCodeHash != "" ||
		!strings.Contains(enr.LoginURL, "/console/devices/approve?handle="+enr.Handle) ||
		!strings.HasPrefix(enr.Fingerprint, "SHA256:") ||
		enr.PollIntervalSeconds != 3 || enr.ExpiresInSeconds != 600 {
		t.Fatalf("unexpected Enrollment: %+v", enr)
	}

	// 2. Browser user authenticates and approves; account requires confirmation code (RFC 10027).
	aliceCtx := bindUser(t, "alice", "t1")
	appr, err := svc.ApproveEnrollment(aliceCtx, allowAll{}, pubkeyauth.ApproveEnrollmentRequest{
		Handle:             enr.Handle,
		RequireConfirmCode: true,
		LabelOverride:      "Alice MacBook Pro",
	})
	if err != nil {
		t.Fatalf("ApproveEnrollment: %v", err)
	}
	if appr.Status != pubkeyauth.StatusAwaitingConfirmation || appr.ConfirmCode == "" || appr.Key != nil {
		t.Fatalf("unexpected ApprovalResult: %+v", appr)
	}

	// 3. CLI polls -> sees awaiting_confirmation and NEVER receives code or hash.
	polled, err := svc.PollEnrollment(ctx, enr.Handle)
	if err != nil || polled.Status != pubkeyauth.StatusAwaitingConfirmation || polled.ConfirmCodeHash != "" || polled.KeyID != "" {
		t.Fatalf("PollEnrollment awaiting_confirmation: (%+v, %v)", polled, err)
	}

	// 4. Wrong confirmation code returns typed InvalidCodeError with exact attempts_left.
	_, err = svc.ConfirmEnrollment(ctx, enr.Handle, "WRONG-CODE")
	var codeErr *pubkeyauth.InvalidCodeError
	if !errors.Is(err, pubkeyauth.ErrInvalidCode) || !errors.As(err, &codeErr) || codeErr.AttemptsLeft != 2 {
		t.Fatalf("wrong confirm code = %v, want InvalidCodeError{AttemptsLeft:2}", err)
	}

	// 5. Correct confirmation code (case-insensitive, dashless) activates key atomically.
	confirmRes, err := svc.ConfirmEnrollment(ctx, enr.Handle, strings.ToLower(strings.ReplaceAll(appr.ConfirmCode, "-", "")))
	if err != nil {
		t.Fatalf("ConfirmEnrollment: %v", err)
	}
	if confirmRes.Status != pubkeyauth.StatusApproved || confirmRes.KeyID == "" ||
		confirmRes.Key.Hostname != "workstation-01" ||
		confirmRes.Key.Label != "Alice MacBook Pro" ||
		confirmRes.Key.RegisteredFrom != "203.0.113.10" ||
		!confirmRes.Key.RegisteredFromTrusted {
		t.Fatalf("unexpected ConfirmResult: %+v", confirmRes)
	}
	polledApproved, err := svc.PollEnrollment(ctx, enr.Handle)
	if err != nil || polledApproved.Status != pubkeyauth.StatusApproved || polledApproved.KeyID != confirmRes.KeyID {
		t.Fatalf("PollEnrollment approved: (%+v, %v)", polledApproved, err)
	}

	// 6. Control-channel WebSocket challenge authentication — exact byte vector!
	ch, err := svc.IssueChallenge(ctx, confirmRes.KeyID)
	if err != nil || len(ch.RawNonce) != 32 || ch.ExpiresInSeconds != 120 {
		t.Fatalf("IssueChallenge: (%+v, %v)", ch, err)
	}
	// Independently construct exact qalum-device-key-challenge-v2 bytes without using package helper.
	rawNonce, err := base64.RawURLEncoding.DecodeString(ch.Challenge)
	if err != nil || !bytes.Equal(rawNonce, ch.RawNonce) {
		t.Fatalf("challenge base64url decode mismatch: %v", err)
	}
	manualChallengePayload := append(
		[]byte("qalum-device-key-challenge-v2\x00https://qalum.example.com\x00"+confirmRes.KeyID+"\x00"),
		rawNonce...,
	)
	manualChallengeSig := base64.RawURLEncoding.EncodeToString(ed25519.Sign(priv, manualChallengePayload))

	// Invalid signature MUST NOT consume the challenge!
	wsBadReq := httptest.NewRequest(http.MethodGet, "/v1/connect", nil)
	wsBadReq.Header.Set("Qalum-Device-Key-Id", confirmRes.KeyID)
	wsBadReq.Header.Set("Qalum-Challenge", ch.Challenge)
	wsBadReq.Header.Set("Qalum-Signature", base64.RawURLEncoding.EncodeToString(make([]byte, ed25519.SignatureSize)))
	if _, _, err := svc.VerifyChallengeRequest(ctx, wsBadReq); !errors.Is(err, pubkeyauth.ErrInvalidSig) {
		t.Fatalf("bad sig = %v, want ErrInvalidSig", err)
	}

	// Valid manual Qalum-signed WebSocket request MUST succeed (proving challenge wasn't burned!).
	wsReq := httptest.NewRequest(http.MethodGet, "/v1/connect", nil)
	wsReq.Header.Set("Qalum-Device-Key-Id", confirmRes.KeyID)
	wsReq.Header.Set("Qalum-Challenge", ch.Challenge)
	wsReq.Header.Set("Qalum-Signature", manualChallengeSig)
	vKey, idRes, err := svc.VerifyChallengeRequest(ctx, wsReq)
	if err != nil || vKey.ID != confirmRes.KeyID || idRes.Principal.ID != "alice" || idRes.Method != secid.MethodPublicKey {
		t.Fatalf("VerifyChallengeRequest = (%+v, %+v, %v)", vKey, idRes, err)
	}
	// Replay of consumed challenge MUST fail closed!
	if _, _, err := svc.VerifyChallengeRequest(ctx, wsReq); !errors.Is(err, pubkeyauth.ErrReplayDetected) {
		t.Fatalf("replayed challenge = %v, want ErrReplayDetected", err)
	}

	// 7. Management HTTP request signing — exact qalum-device-key-request-v1 byte vector!
	chHTTP, err := svc.IssueChallenge(ctx, confirmRes.KeyID)
	if err != nil {
		t.Fatal(err)
	}
	bodyBytes := []byte(`{"action":"drain","force":true}`)
	bodySum := sha256.Sum256(bodyBytes)
	manualReqPayload := append(
		[]byte("qalum-device-key-request-v1\x00https://qalum.example.com\x00"+
			confirmRes.KeyID+"\x00POST\x00/v1/admin/nodes?region=ap\x00"+
			hex.EncodeToString(bodySum[:])+"\x00"),
		chHTTP.RawNonce...,
	)
	manualReqSig := base64.RawURLEncoding.EncodeToString(ed25519.Sign(priv, manualReqPayload))
	apiReq := httptest.NewRequest(http.MethodPost, "/v1/admin/nodes?region=ap", bytes.NewReader(bodyBytes))
	apiReq.Header.Set("Qalum-Device-Key-Id", confirmRes.KeyID)
	apiReq.Header.Set("Qalum-Challenge", chHTTP.Challenge)
	apiReq.Header.Set("Qalum-Signature", manualReqSig)

	httpKey, httpRes, err := svc.VerifyHTTPRequest(ctx, apiReq)
	if err != nil || httpKey.ID != confirmRes.KeyID || httpRes.Principal.ID != "alice" {
		t.Fatalf("VerifyHTTPRequest = (%+v, %+v, %v)", httpKey, httpRes, err)
	}
	restoredBody, _ := io.ReadAll(apiReq.Body)
	if !bytes.Equal(restoredBody, bodyBytes) {
		t.Fatalf("restored body = %q, want %q", restoredBody, bodyBytes)
	}
	// Verify last_used_at was updated on DB key.
	gotKey, err := svc.GetKey(aliceCtx, nil, confirmRes.KeyID)
	if err != nil || gotKey.LastUsedAt == nil || !gotKey.LastUsedAt.Equal(now) {
		t.Fatalf("GetKey last_used_at = (%+v, %v)", gotKey.LastUsedAt, err)
	}

	// 8. Manual public-key import (AUTH-014) + identity.Pipeline integration + RevokeKey.
	pubManual, privManual, _ := ed25519.GenerateKey(rand.Reader)
	manualKey, err := svc.ImportKey(aliceCtx, allowAll{}, pubkeyauth.ImportKeyRequest{
		PublicKey:             pubManual,
		Hostname:              "bastion-01",
		Label:                 "Manual CI Key",
		RegisteredFrom:        "198.51.100.7",
		RegisteredFromTrusted: false,
	})
	if err != nil || manualKey.ID == "" || manualKey.Hostname != "bastion-01" || manualKey.RegisteredFrom != "198.51.100.7" {
		t.Fatalf("ImportKey = (%+v, %v)", manualKey, err)
	}
	chPipe, err := svc.IssueChallenge(ctx, manualKey.ID)
	if err != nil {
		t.Fatal(err)
	}
	sigPipe, err := svc.Protocol().SignChallenge(manualKey.ID, chPipe.Challenge, privManual)
	if err != nil {
		t.Fatal(err)
	}
	pipe, err := secid.NewPipeline(svc)
	if err != nil {
		t.Fatal(err)
	}
	authedCtx, err := pipe.AuthenticateCredential(ctx, secid.Credential{
		Kind:  secid.PublicKeyKind,
		Value: manualKey.ID + "." + chPipe.Challenge + "." + sigPipe,
	})
	if err != nil {
		t.Fatalf("Pipeline.AuthenticateCredential: %v", err)
	}
	p, tenant, ok := secid.Identity(authedCtx)
	if !ok || p.ID != "alice" || tenant != "t1" {
		t.Fatalf("Identity = (%+v, %q, %v)", p, tenant, ok)
	}

	// ListKeys returns both keys.
	keys, err := svc.ListKeys(aliceCtx)
	if err != nil || len(keys) != 2 {
		t.Fatalf("ListKeys = (%d, %v), want 2", len(keys), err)
	}

	// RevokeKey immediately blocks challenges and signed HTTP requests.
	if err := svc.RevokeKey(aliceCtx, allowAll{}, manualKey.ID); err != nil {
		t.Fatalf("RevokeKey: %v", err)
	}
	if revokedKey != manualKey.ID {
		t.Fatalf("OnRevoked = %q, want %q", revokedKey, manualKey.ID)
	}
	if _, err := svc.IssueChallenge(ctx, manualKey.ID); !errors.Is(err, pubkeyauth.ErrRevoked) {
		t.Fatalf("IssueChallenge after revoke = %v, want ErrRevoked", err)
	}
}

func TestConfirmCodeRedactionBruteForceLockoutAndAttemptsLeft(t *testing.T) {
	ctx := context.Background()
	store, cleanup := newSQLiteStore(t, 2)
	defer cleanup()

	now := time.Date(2026, 12, 7, 13, 0, 0, 0, time.UTC)
	svc, err := pubkeyauth.NewService(pubkeyauth.Config{
		Store:              store,
		Accounts:           pubkeyauth.WithoutAccountCheck(),
		MaxConfirmAttempts: 3,
		Clock:              clock.Func(func() time.Time { return now }),
	})
	if err != nil {
		t.Fatal(err)
	}
	aliceT1 := bindUser(t, "alice", "t1")
	bobT1 := bindUser(t, "bob", "t1")
	aliceT2 := bindUser(t, "alice", "t2")
	impAlice := bindImpersonatedUser(t, "admin", "alice", "t1")

	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	enr, err := svc.StartEnrollment(ctx, pubkeyauth.StartEnrollmentRequest{
		TenantID: "t1", PublicKey: pub, Hostname: "host-a",
	})
	if err != nil {
		t.Fatal(err)
	}
	// Impersonated actor, wrong tenant, and denied authz cannot approve, reject, or import.
	if _, err := svc.ApproveEnrollment(impAlice, allowAll{}, pubkeyauth.ApproveEnrollmentRequest{Handle: enr.Handle}); !errors.Is(err, secid.ErrImpersonationDenied) {
		t.Fatalf("impersonated ApproveEnrollment = %v, want ErrImpersonationDenied", err)
	}
	if _, err := svc.ApproveEnrollment(aliceT2, nil, pubkeyauth.ApproveEnrollmentRequest{Handle: enr.Handle}); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("cross-tenant ApproveEnrollment = %v, want ErrDenied", err)
	}
	if _, err := svc.ApproveEnrollment(aliceT1, denyAll{}, pubkeyauth.ApproveEnrollmentRequest{Handle: enr.Handle}); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("denied ApproveEnrollment = %v, want ErrDenied", err)
	}
	if _, err := svc.ImportKey(impAlice, allowAll{}, pubkeyauth.ImportKeyRequest{PublicKey: pub, Hostname: "x"}); !errors.Is(err, secid.ErrImpersonationDenied) {
		t.Fatalf("impersonated ImportKey = %v, want ErrImpersonationDenied", err)
	}

	appr, err := svc.ApproveEnrollment(aliceT1, nil, pubkeyauth.ApproveEnrollmentRequest{
		Handle: enr.Handle, RequireConfirmCode: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	// 3 wrong attempts decrement attempts_left 2 -> 1 -> 0 and lock enrollment to rejected.
	for wantLeft := 2; wantLeft >= 0; wantLeft-- {
		_, err := svc.ConfirmEnrollment(ctx, enr.Handle, "0000-0000")
		var ce *pubkeyauth.InvalidCodeError
		if !errors.Is(err, pubkeyauth.ErrInvalidCode) || !errors.As(err, &ce) || ce.AttemptsLeft != wantLeft {
			t.Fatalf("attempt wantLeft=%d got err=%v", wantLeft, err)
		}
	}
	// Even real code fails after lockout.
	if _, err := svc.ConfirmEnrollment(ctx, enr.Handle, appr.ConfirmCode); !errors.Is(err, pubkeyauth.ErrInvalid) {
		t.Fatalf("confirm after lockout = %v, want ErrInvalid", err)
	}
	polled, err := svc.PollEnrollment(ctx, enr.Handle)
	if err != nil || polled.Status != pubkeyauth.StatusRejected {
		t.Fatalf("status after lockout = (%+v, %v), want rejected", polled, err)
	}

	// Immediate approval (RequireConfirmCode == false) + cross-user/cross-tenant/impersonation revoke & get guards.
	enr2, err := svc.StartEnrollment(ctx, pubkeyauth.StartEnrollmentRequest{
		TenantID: "t1", PublicKey: pub, Label: "direct-approve",
	})
	if err != nil {
		t.Fatal(err)
	}
	appr2, err := svc.ApproveEnrollment(aliceT1, nil, pubkeyauth.ApproveEnrollmentRequest{
		Handle: enr2.Handle, RequireConfirmCode: false,
	})
	if err != nil || appr2.Status != pubkeyauth.StatusApproved || appr2.Key == nil {
		t.Fatalf("immediate ApproveEnrollment = (%+v, %v)", appr2, err)
	}
	keyID := appr2.Key.ID
	if err := svc.RevokeKey(bobT1, nil, keyID); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("cross-user self-revoke = %v, want ErrDenied", err)
	}
	if err := svc.RevokeKey(impAlice, nil, keyID); !errors.Is(err, secid.ErrImpersonationDenied) {
		t.Fatalf("impersonated self-revoke = %v, want ErrImpersonationDenied", err)
	}
	if err := svc.RevokeKey(aliceT2, allowAll{}, keyID); !errors.Is(err, pubkeyauth.ErrNotFound) {
		t.Fatalf("cross-tenant revoke = %v, want ErrNotFound", err)
	}
	if _, err := svc.GetKey(bobT1, nil, keyID); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("cross-user GetKey = %v, want ErrDenied", err)
	}
	if _, err := svc.GetKey(aliceT2, allowAll{}, keyID); !errors.Is(err, pubkeyauth.ErrNotFound) {
		t.Fatalf("cross-tenant GetKey = %v, want ErrNotFound", err)
	}

	// Duplicate auth header smuggling rejected on both VerifyChallengeRequest and VerifyHTTPRequest.
	ch, err := svc.IssueChallenge(ctx, keyID)
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, "/admin/op", strings.NewReader("payload"))
	if err := svc.Protocol().SignHTTPRequest(req, keyID, ch.Challenge, priv); err != nil {
		t.Fatal(err)
	}
	req.Header.Add(pubkeyauth.DefaultHeaderKeyID, keyID)
	if _, _, err := svc.VerifyHTTPRequest(ctx, req); !errors.Is(err, pubkeyauth.ErrInvalidSig) {
		t.Fatalf("duplicate header VerifyHTTPRequest = %v, want ErrInvalidSig", err)
	}
	wsReq := httptest.NewRequest(http.MethodGet, "/connect", nil)
	if err := svc.Protocol().SignChallengeRequest(wsReq, keyID, ch.Challenge, priv); err != nil {
		t.Fatal(err)
	}
	wsReq.Header.Add(pubkeyauth.DefaultHeaderSignature, "dup")
	if _, _, err := svc.VerifyChallengeRequest(ctx, wsReq); !errors.Is(err, pubkeyauth.ErrInvalidSig) {
		t.Fatalf("duplicate header VerifyChallengeRequest = %v, want ErrInvalidSig", err)
	}

	// RejectEnrollment flow (pending and awaiting_confirmation).
	enr3, _ := svc.StartEnrollment(ctx, pubkeyauth.StartEnrollmentRequest{TenantID: "t1", PublicKey: pub, Hostname: "rej-1"})
	if err := svc.RejectEnrollment(aliceT2, nil, enr3.Handle); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("cross-tenant RejectEnrollment = %v", err)
	}
	if err := svc.RejectEnrollment(aliceT1, nil, enr3.Handle); err != nil {
		t.Fatalf("RejectEnrollment pending: %v", err)
	}
	if err := svc.RejectEnrollment(aliceT1, nil, enr3.Handle); !errors.Is(err, pubkeyauth.ErrInvalid) {
		t.Fatalf("RejectEnrollment twice = %v, want ErrInvalid", err)
	}
}

func TestConcurrentEnrollmentConfirmationChallengeAndRotateKeyCAS(t *testing.T) {
	ctx := context.Background()
	store, cleanup := newSQLiteStore(t, 4)
	defer cleanup()

	now := time.Date(2026, 12, 7, 14, 0, 0, 0, time.UTC)
	svc, err := pubkeyauth.NewService(pubkeyauth.Config{
		Store:    store,
		Accounts: pubkeyauth.WithoutAccountCheck(),
		Clock:    clock.Func(func() time.Time { return now }),
	})
	if err != nil {
		t.Fatal(err)
	}
	aliceCtx := bindUser(t, "alice", "t1")
	pub1, priv1, _ := ed25519.GenerateKey(rand.Reader)
	enr, err := svc.StartEnrollment(ctx, pubkeyauth.StartEnrollmentRequest{
		TenantID: "t1", PublicKey: pub1, Hostname: "race-host",
	})
	if err != nil {
		t.Fatal(err)
	}
	appr, err := svc.ApproveEnrollment(aliceCtx, nil, pubkeyauth.ApproveEnrollmentRequest{
		Handle: enr.Handle, RequireConfirmCode: true,
	})
	if err != nil {
		t.Fatal(err)
	}

	// Barrier race on ConfirmEnrollment: exactly ONE goroutine succeeds.
	const workers = 6
	var (
		wg        sync.WaitGroup
		start     = make(chan struct{})
		confirmed atomic.Int32
		keyIDVal  atomic.Value
	)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			res, err := svc.ConfirmEnrollment(ctx, enr.Handle, appr.ConfirmCode)
			if err == nil {
				confirmed.Add(1)
				keyIDVal.Store(res.KeyID)
			}
		}()
	}
	close(start)
	wg.Wait()
	if confirmed.Load() != 1 {
		t.Fatalf("concurrent ConfirmEnrollment successes = %d, want 1", confirmed.Load())
	}
	keyID := keyIDVal.Load().(string)

	// Barrier race on single-use challenge consumption: exactly ONE goroutine succeeds.
	ch, err := svc.IssueChallenge(ctx, keyID)
	if err != nil {
		t.Fatal(err)
	}
	sig, err := svc.Protocol().SignChallenge(keyID, ch.Challenge, priv1)
	if err != nil {
		t.Fatal(err)
	}
	var chWins atomic.Int32
	start2 := make(chan struct{})
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start2
			if _, _, err := svc.VerifyChallenge(ctx, keyID, ch.Challenge, sig); err == nil {
				chWins.Add(1)
			}
		}()
	}
	close(start2)
	wg.Wait()
	if chWins.Load() != 1 {
		t.Fatalf("concurrent VerifyChallenge wins = %d, want 1", chWins.Load())
	}

	// Dual-proof RotateKey + replay/swap rollback protection + concurrent CAS race.
	pub2, priv2, _ := ed25519.GenerateKey(rand.Reader)
	fp1 := pubkeyauth.PublicKeyFingerprint(pub1)
	fp2 := pubkeyauth.PublicKeyFingerprint(pub2)
	oldProof := ed25519.Sign(priv1, svc.Protocol().RotationPayload(keyID, fp2))
	newProof := ed25519.Sign(priv2, svc.Protocol().RotationPayload(keyID, fp1))
	rotated, err := svc.RotateKey(ctx, keyID, pub2, oldProof, newProof)
	if err != nil || rotated.Fingerprint != fp2 {
		t.Fatalf("RotateKey = (%+v, %v)", rotated, err)
	}
	// Swapped proof rollback back to pub1 MUST be rejected as ErrReplayDetected!
	if _, err := svc.RotateKey(ctx, keyID, pub1, newProof, oldProof); !errors.Is(err, pubkeyauth.ErrReplayDetected) {
		t.Fatalf("swapped rotation proof rollback = %v, want ErrReplayDetected", err)
	}

	// Concurrent RotateKey from pub2 -> different keys: at most 1 succeeds.
	var rotWins atomic.Int32
	start3 := make(chan struct{})
	for i := 0; i < 4; i++ {
		pNext, prNext, _ := ed25519.GenerateKey(rand.Reader)
		fpNext := pubkeyauth.PublicKeyFingerprint(pNext)
		op := ed25519.Sign(priv2, svc.Protocol().RotationPayload(keyID, fpNext))
		np := ed25519.Sign(prNext, svc.Protocol().RotationPayload(keyID, fp2))
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start3
			if _, err := svc.RotateKey(ctx, keyID, pNext, op, np); err == nil {
				rotWins.Add(1)
			}
		}()
	}
	close(start3)
	wg.Wait()
	if rotWins.Load() != 1 {
		t.Fatalf("concurrent RotateKey wins = %d, want 1", rotWins.Load())
	}
}

func TestPubKeyAuthEdgeCasesAndValidation(t *testing.T) {
	ctx := context.Background()
	store, cleanup := newSQLiteStore(t, 2)
	defer cleanup()

	// Permissions registration.
	if err := pubkeyauth.RegisterPermissions(nil); !errors.Is(err, pubkeyauth.ErrInvalid) {
		t.Fatal(err)
	}
	pb := policy.NewDefinitionBuilder()
	if err := pubkeyauth.RegisterPermissions(pb); err != nil {
		t.Fatal(err)
	}
	reg, err := pb.Build()
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := reg.Get(pubkeyauth.PermissionManage); !ok {
		t.Fatal("PermissionManage missing")
	}

	// NewService validation & defaults.
	if _, err := pubkeyauth.NewService(pubkeyauth.Config{}); !errors.Is(err, pubkeyauth.ErrInvalid) {
		t.Fatal(err)
	}
	var nilSvc *pubkeyauth.Service
	if nilSvc.Protocol().Audience != pubkeyauth.DefaultAudience {
		t.Fatal("nilSvc Protocol default mismatch")
	}
	if _, err := nilSvc.StartEnrollment(ctx, pubkeyauth.StartEnrollmentRequest{}); !errors.Is(err, pubkeyauth.ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := nilSvc.ApproveEnrollment(ctx, nil, pubkeyauth.ApproveEnrollmentRequest{}); !errors.Is(err, pubkeyauth.ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := nilSvc.PollEnrollment(ctx, "h"); !errors.Is(err, pubkeyauth.ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := nilSvc.ConfirmEnrollment(ctx, "h", "c"); !errors.Is(err, pubkeyauth.ErrInvalid) {
		t.Fatal(err)
	}
	if err := nilSvc.RejectEnrollment(ctx, nil, "h"); !errors.Is(err, pubkeyauth.ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := nilSvc.ImportKey(ctx, nil, pubkeyauth.ImportKeyRequest{}); !errors.Is(err, pubkeyauth.ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := nilSvc.IssueChallenge(ctx, "k"); !errors.Is(err, pubkeyauth.ErrInvalid) {
		t.Fatal(err)
	}
	if _, _, err := nilSvc.VerifyChallenge(ctx, "k", "c", "s"); !errors.Is(err, pubkeyauth.ErrInvalid) {
		t.Fatal(err)
	}
	if _, _, err := nilSvc.VerifyChallengeRequest(ctx, nil); !errors.Is(err, pubkeyauth.ErrInvalid) {
		t.Fatal(err)
	}
	if _, _, err := nilSvc.VerifyHTTPRequest(ctx, nil); !errors.Is(err, pubkeyauth.ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := nilSvc.RotateKey(ctx, "k", nil, nil, nil); !errors.Is(err, pubkeyauth.ErrInvalid) {
		t.Fatal(err)
	}
	if err := nilSvc.RevokeKey(ctx, nil, "k"); !errors.Is(err, pubkeyauth.ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := nilSvc.GetKey(ctx, nil, "k"); !errors.Is(err, pubkeyauth.ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := nilSvc.ListKeys(ctx); !errors.Is(err, pubkeyauth.ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := nilSvc.PruneExpiredChallenges(ctx); !errors.Is(err, pubkeyauth.ErrInvalid) {
		t.Fatal(err)
	}

	// DecodePublicKey / HashConfirmCode edge cases.
	for _, bad := range []string{"", "!!!", base64.RawURLEncoding.EncodeToString([]byte("short"))} {
		if _, err := pubkeyauth.DecodePublicKey(bad); !errors.Is(err, pubkeyauth.ErrInvalid) {
			t.Fatalf("DecodePublicKey(%q) = %v, want ErrInvalid", bad, err)
		}
	}
	if pubkeyauth.HashConfirmCode("  --- ") != "" {
		t.Fatal("expected empty hash for blank code")
	}
	if (&pubkeyauth.InvalidCodeError{AttemptsLeft: 2}).Error() == "" {
		t.Fatal("empty InvalidCodeError.Error()")
	}

	now := time.Date(2026, 12, 7, 15, 0, 0, 0, time.UTC)
	svc, err := pubkeyauth.NewService(pubkeyauth.Config{
		Store:        store,
		Accounts:     pubkeyauth.WithoutAccountCheck(),
		MaxBodyBytes: 16,
		Clock:        clock.Func(func() time.Time { return now }),
		ApprovalURLBuilder: func(handle, fp string) (string, error) {
			return "https://custom.local/approve?h=" + handle + "&fp=" + fp, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	aliceCtx := bindUser(t, "alice", "t1")

	// StartEnrollment validation errors.
	if _, err := svc.StartEnrollment(ctx, pubkeyauth.StartEnrollmentRequest{TenantID: "", PublicKey: pub, Hostname: "h"}); !errors.Is(err, pubkeyauth.ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := svc.StartEnrollment(ctx, pubkeyauth.StartEnrollmentRequest{TenantID: "t1", PublicKey: []byte("short"), Hostname: "h"}); !errors.Is(err, pubkeyauth.ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := svc.StartEnrollment(ctx, pubkeyauth.StartEnrollmentRequest{TenantID: "t1", PublicKey: pub}); !errors.Is(err, pubkeyauth.ErrInvalid) {
		t.Fatal(err)
	}

	// Bad ApprovalBaseURL and bad ApprovalURLBuilder.
	badURLSvc, _ := pubkeyauth.NewService(pubkeyauth.Config{Store: store, Accounts: pubkeyauth.WithoutAccountCheck(), ApprovalBaseURL: "http://[::1]:bad"})
	if _, err := badURLSvc.StartEnrollment(ctx, pubkeyauth.StartEnrollmentRequest{TenantID: "t1", PublicKey: pub, Hostname: "h"}); !errors.Is(err, pubkeyauth.ErrInvalid) {
		t.Fatal(err)
	}
	badBuilderSvc, _ := pubkeyauth.NewService(pubkeyauth.Config{
		Store:    store,
		Accounts: pubkeyauth.WithoutAccountCheck(),
		ApprovalURLBuilder: func(string, string) (string, error) {
			return "", errors.New("builder boom")
		},
	})
	if _, err := badBuilderSvc.StartEnrollment(ctx, pubkeyauth.StartEnrollmentRequest{TenantID: "t1", PublicKey: pub, Hostname: "h"}); !errors.Is(err, pubkeyauth.ErrInvalid) {
		t.Fatal(err)
	}

	// Enrollment expiration on Poll, Approve, and Confirm.
	enrExp, err := svc.StartEnrollment(ctx, pubkeyauth.StartEnrollmentRequest{TenantID: "t1", PublicKey: pub, Hostname: "exp-1"})
	if err != nil || !strings.HasPrefix(enrExp.LoginURL, "https://custom.local/approve?h=") {
		t.Fatalf("StartEnrollment custom builder: (%+v, %v)", enrExp, err)
	}
	enrExpConfirm, _ := svc.StartEnrollment(ctx, pubkeyauth.StartEnrollmentRequest{TenantID: "t1", PublicKey: pub, Hostname: "exp-2"})
	apprExp, err := svc.ApproveEnrollment(aliceCtx, nil, pubkeyauth.ApproveEnrollmentRequest{Handle: enrExpConfirm.Handle, RequireConfirmCode: true})
	if err != nil {
		t.Fatal(err)
	}
	now = now.Add(20 * time.Minute)
	if p, err := svc.PollEnrollment(ctx, enrExp.Handle); err != nil || p.Status != pubkeyauth.StatusExpired {
		t.Fatalf("PollEnrollment expired = (%+v, %v)", p, err)
	}
	if _, err := svc.ApproveEnrollment(aliceCtx, nil, pubkeyauth.ApproveEnrollmentRequest{Handle: enrExp.Handle}); !errors.Is(err, pubkeyauth.ErrExpired) {
		t.Fatalf("ApproveEnrollment expired = %v, want ErrExpired", err)
	}
	if _, err := svc.ConfirmEnrollment(ctx, enrExpConfirm.Handle, apprExp.ConfirmCode); !errors.Is(err, pubkeyauth.ErrExpired) {
		t.Fatalf("ConfirmEnrollment expired = %v, want ErrExpired", err)
	}

	// Protocol signing validation + oversized body + expired challenge + pruning + Verifier edge cases.
	key, err := svc.ImportKey(aliceCtx, nil, pubkeyauth.ImportKeyRequest{PublicKey: pub, Hostname: "edge-host"})
	if err != nil {
		t.Fatal(err)
	}
	ch, err := svc.IssueChallenge(ctx, key.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Protocol().SignChallenge("", ch.Challenge, priv); !errors.Is(err, pubkeyauth.ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := svc.Protocol().SignChallenge(key.ID, "!!!", priv); !errors.Is(err, pubkeyauth.ErrInvalidSig) {
		t.Fatal(err)
	}
	if err := svc.Protocol().SignChallengeRequest(nil, key.ID, ch.Challenge, priv); !errors.Is(err, pubkeyauth.ErrInvalid) {
		t.Fatal(err)
	}
	if err := svc.Protocol().SignHTTPRequest(nil, key.ID, ch.Challenge, priv); !errors.Is(err, pubkeyauth.ErrInvalid) {
		t.Fatal(err)
	}
	errBodyReq := httptest.NewRequest(http.MethodPost, "/x", nil)
	errBodyReq.Body = errReader{err: errors.New("read fail")}
	if err := svc.Protocol().SignHTTPRequest(errBodyReq, key.ID, ch.Challenge, priv); err == nil {
		t.Fatal("expected body read error")
	}
	bigReq := httptest.NewRequest(http.MethodPost, "/big", strings.NewReader(strings.Repeat("x", 32)))
	_ = svc.Protocol().SignHTTPRequest(bigReq, key.ID, ch.Challenge, priv)
	if _, _, err := svc.VerifyHTTPRequest(ctx, bigReq); !errors.Is(err, pubkeyauth.ErrInvalid) {
		t.Fatalf("oversized body = %v, want ErrInvalid", err)
	}

	// Expire challenge and verify ErrExpired + PruneExpiredChallenges.
	now = now.Add(5 * time.Minute)
	okReq := httptest.NewRequest(http.MethodGet, "/ok", nil)
	_ = svc.Protocol().SignHTTPRequest(okReq, key.ID, ch.Challenge, priv)
	if _, _, err := svc.VerifyHTTPRequest(ctx, okReq); !errors.Is(err, pubkeyauth.ErrExpired) {
		t.Fatalf("expired challenge VerifyHTTPRequest = %v, want ErrExpired", err)
	}
	pruned, err := svc.PruneExpiredChallenges(ctx)
	if err != nil || pruned < 1 {
		t.Fatalf("PruneExpiredChallenges = (%d, %v)", pruned, err)
	}

	// Verifier malformed credential values.
	if _, err := svc.Verify(ctx, secid.Credential{Kind: secid.APIKeyKind, Value: "a.b.c"}); !errors.Is(err, secid.ErrUnauthenticated) {
		t.Fatal(err)
	}
	for _, bad := range []string{"", "a", "a.b", ".b.c", "a..c", "a.b."} {
		if _, err := svc.Verify(ctx, secid.Credential{Kind: secid.PublicKeyKind, Value: bad}); !errors.Is(err, secid.ErrUnauthenticated) {
			t.Fatalf("Verify(%q) = %v, want ErrUnauthenticated", bad, err)
		}
	}

	// RotateKey error branches.
	if _, err := svc.RotateKey(ctx, key.ID, pub, nil, nil); !errors.Is(err, pubkeyauth.ErrInvalid) {
		t.Fatal("same key must fail")
	}
	pub2, _, _ := ed25519.GenerateKey(rand.Reader)
	if _, err := svc.RotateKey(ctx, key.ID, pub2, []byte("bad"), []byte("bad")); !errors.Is(err, pubkeyauth.ErrInvalidSig) {
		t.Fatal("bad sigs must fail")
	}

	// MigrationsFor returns embedded files for all 3 engines.
	for _, eng := range []dbport.Engine{dbport.EnginePostgres, dbport.EngineMySQL, dbport.EngineSQLite} {
		entries, err := fs.ReadDir(pkdb.MigrationsFor(eng), ".")
		if err != nil || len(entries) != 2 {
			t.Fatalf("MigrationsFor(%s) = (%v, %v)", eng, entries, err)
		}
	}

	// Exercise remaining error/authorization branches via unbound ctx, service principal, missing records, and store fault injection.
	svcReg, _ := scope.NewRegistry(func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{Kind: secid.PrincipalService, ID: "svc-1"}, "t1", true
	}, tenantProv{})
	serviceCtx, _ := svcReg.Bind(ctx, scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"})

	if _, err := svc.ApproveEnrollment(ctx, nil, pubkeyauth.ApproveEnrollmentRequest{Handle: "x"}); !errors.Is(err, scope.ErrDenied) {
		t.Fatal(err)
	}
	if _, err := svc.ApproveEnrollment(serviceCtx, nil, pubkeyauth.ApproveEnrollmentRequest{Handle: "x"}); !errors.Is(err, scope.ErrDenied) {
		t.Fatal(err)
	}
	if _, err := svc.ApproveEnrollment(aliceCtx, nil, pubkeyauth.ApproveEnrollmentRequest{Handle: ""}); !errors.Is(err, pubkeyauth.ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := svc.ApproveEnrollment(aliceCtx, nil, pubkeyauth.ApproveEnrollmentRequest{Handle: "missing"}); !errors.Is(err, pubkeyauth.ErrNotFound) {
		t.Fatal(err)
	}
	if _, err := svc.PollEnrollment(ctx, "missing"); !errors.Is(err, pubkeyauth.ErrNotFound) {
		t.Fatal(err)
	}
	if _, err := svc.ConfirmEnrollment(ctx, "missing", "code"); !errors.Is(err, pubkeyauth.ErrNotFound) {
		t.Fatal(err)
	}
	if err := svc.RejectEnrollment(aliceCtx, nil, "missing"); !errors.Is(err, pubkeyauth.ErrNotFound) {
		t.Fatal(err)
	}
	if err := svc.RejectEnrollment(aliceCtx, denyAll{}, "missing"); !errors.Is(err, scope.ErrDenied) {
		t.Fatal(err)
	}
	if _, err := svc.ImportKey(aliceCtx, nil, pubkeyauth.ImportKeyRequest{PublicKey: []byte("short"), Hostname: "h"}); !errors.Is(err, pubkeyauth.ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := svc.ImportKey(aliceCtx, denyAll{}, pubkeyauth.ImportKeyRequest{PublicKey: pub, Hostname: "h"}); !errors.Is(err, scope.ErrDenied) {
		t.Fatal(err)
	}
	if _, err := svc.IssueChallenge(ctx, "missing"); !errors.Is(err, pubkeyauth.ErrNotFound) {
		t.Fatal(err)
	}
	if _, _, err := svc.VerifyChallenge(ctx, "", "", ""); !errors.Is(err, pubkeyauth.ErrInvalidSig) {
		t.Fatal(err)
	}
	if _, _, err := svc.VerifyChallenge(ctx, "k", "!!!", "sig"); !errors.Is(err, pubkeyauth.ErrInvalidSig) {
		t.Fatal(err)
	}
	validCh := base64.RawURLEncoding.EncodeToString(make([]byte, 32))
	validSig := base64.RawURLEncoding.EncodeToString(make([]byte, ed25519.SignatureSize))
	if _, _, err := svc.VerifyChallenge(ctx, "k", validCh, "!!!"); !errors.Is(err, pubkeyauth.ErrInvalidSig) {
		t.Fatal(err)
	}
	if _, _, err := svc.VerifyChallenge(ctx, "missing", validCh, validSig); !errors.Is(err, pubkeyauth.ErrNotFound) {
		t.Fatal(err)
	}
	// VerifyHTTPRequest header / encoding / missing-key / revoked-key / wrong-sig error paths.
	noHdrReq := httptest.NewRequest(http.MethodGet, "/x", nil)
	if _, _, err := svc.VerifyHTTPRequest(ctx, noHdrReq); !errors.Is(err, pubkeyauth.ErrInvalidSig) {
		t.Fatal(err)
	}
	badChReq := httptest.NewRequest(http.MethodGet, "/x", nil)
	badChReq.Header.Set(pubkeyauth.DefaultHeaderKeyID, key.ID)
	badChReq.Header.Set(pubkeyauth.DefaultHeaderChallenge, "!!!")
	badChReq.Header.Set(pubkeyauth.DefaultHeaderSignature, validSig)
	if _, _, err := svc.VerifyHTTPRequest(ctx, badChReq); !errors.Is(err, pubkeyauth.ErrInvalidSig) {
		t.Fatal(err)
	}
	badSigReq := httptest.NewRequest(http.MethodGet, "/x", nil)
	badSigReq.Header.Set(pubkeyauth.DefaultHeaderKeyID, key.ID)
	badSigReq.Header.Set(pubkeyauth.DefaultHeaderChallenge, validCh)
	badSigReq.Header.Set(pubkeyauth.DefaultHeaderSignature, "!!!")
	if _, _, err := svc.VerifyHTTPRequest(ctx, badSigReq); !errors.Is(err, pubkeyauth.ErrInvalidSig) {
		t.Fatal(err)
	}
	missingKeyReq := httptest.NewRequest(http.MethodGet, "/x", nil)
	missingKeyReq.Header.Set(pubkeyauth.DefaultHeaderKeyID, "missing")
	missingKeyReq.Header.Set(pubkeyauth.DefaultHeaderChallenge, validCh)
	missingKeyReq.Header.Set(pubkeyauth.DefaultHeaderSignature, validSig)
	if _, _, err := svc.VerifyHTTPRequest(ctx, missingKeyReq); !errors.Is(err, pubkeyauth.ErrNotFound) {
		t.Fatal(err)
	}
	wrongSigHTTPReq := httptest.NewRequest(http.MethodGet, "/x", nil)
	wrongSigHTTPReq.Header.Set(pubkeyauth.DefaultHeaderKeyID, key.ID)
	wrongSigHTTPReq.Header.Set(pubkeyauth.DefaultHeaderChallenge, validCh)
	wrongSigHTTPReq.Header.Set(pubkeyauth.DefaultHeaderSignature, validSig)
	if _, _, err := svc.VerifyHTTPRequest(ctx, wrongSigHTTPReq); !errors.Is(err, pubkeyauth.ErrInvalidSig) {
		t.Fatal(err)
	}
	if err := svc.Protocol().SignChallengeRequest(httptest.NewRequest(http.MethodGet, "/x", nil), "", validCh, priv); !errors.Is(err, pubkeyauth.ErrInvalid) {
		t.Fatal(err)
	}
	if err := svc.Protocol().SignHTTPRequest(httptest.NewRequest(http.MethodGet, "/x", nil), key.ID, "!!!", priv); !errors.Is(err, pubkeyauth.ErrInvalidSig) {
		t.Fatal(err)
	}

	// RevokeKey, GetKey, ListKeys, RotateKey missing/revoked/unbound/denied checks.
	if err := svc.RevokeKey(ctx, nil, key.ID); !errors.Is(err, scope.ErrDenied) {
		t.Fatal(err)
	}
	if err := svc.RevokeKey(aliceCtx, denyAll{}, key.ID); !errors.Is(err, scope.ErrDenied) {
		t.Fatal(err)
	}
	if err := svc.RevokeKey(aliceCtx, nil, "missing"); !errors.Is(err, pubkeyauth.ErrNotFound) {
		t.Fatal(err)
	}
	if _, err := svc.GetKey(ctx, nil, key.ID); !errors.Is(err, scope.ErrDenied) {
		t.Fatal(err)
	}
	if _, err := svc.GetKey(aliceCtx, denyAll{}, key.ID); !errors.Is(err, scope.ErrDenied) {
		t.Fatal(err)
	}
	if _, err := svc.GetKey(aliceCtx, nil, "missing"); !errors.Is(err, pubkeyauth.ErrNotFound) {
		t.Fatal(err)
	}
	if _, err := svc.ListKeys(ctx); !errors.Is(err, scope.ErrDenied) {
		t.Fatal(err)
	}
	if _, err := svc.RotateKey(ctx, "missing", pub2, nil, nil); !errors.Is(err, pubkeyauth.ErrNotFound) {
		t.Fatal(err)
	}
	// Revoke key then test VerifyChallenge, VerifyHTTPRequest, RotateKey -> ErrRevoked.
	if err := svc.RevokeKey(aliceCtx, nil, key.ID); err != nil {
		t.Fatal(err)
	}
	if _, _, err := svc.VerifyChallenge(ctx, key.ID, validCh, validSig); !errors.Is(err, pubkeyauth.ErrRevoked) {
		t.Fatal(err)
	}
	if _, _, err := svc.VerifyHTTPRequest(ctx, wrongSigHTTPReq); !errors.Is(err, pubkeyauth.ErrRevoked) {
		t.Fatal(err)
	}
	if _, err := svc.RotateKey(ctx, key.ID, pub2, nil, nil); !errors.Is(err, pubkeyauth.ErrRevoked) {
		t.Fatal(err)
	}

	// ConfirmCodeGenerator error & empty code branches.
	badGenSvc, _ := pubkeyauth.NewService(pubkeyauth.Config{
		Store:    store,
		Accounts: pubkeyauth.WithoutAccountCheck(),
		Clock:    clock.Func(func() time.Time { return now }),
		ConfirmCodeGenerator: func() (string, error) {
			return "", errors.New("gen fail")
		},
	})
	enrGen, _ := badGenSvc.StartEnrollment(ctx, pubkeyauth.StartEnrollmentRequest{TenantID: "t1", PublicKey: pub, Hostname: "g"})
	if _, err := badGenSvc.ApproveEnrollment(aliceCtx, nil, pubkeyauth.ApproveEnrollmentRequest{Handle: enrGen.Handle, RequireConfirmCode: true}); err == nil {
		t.Fatal("expected generator error")
	}
	emptyGenSvc, _ := pubkeyauth.NewService(pubkeyauth.Config{
		Store:    store,
		Accounts: pubkeyauth.WithoutAccountCheck(),
		Clock:    clock.Func(func() time.Time { return now }),
		ConfirmCodeGenerator: func() (string, error) {
			return "---", nil
		},
	})
	if _, err := emptyGenSvc.ApproveEnrollment(aliceCtx, nil, pubkeyauth.ApproveEnrollmentRequest{Handle: enrGen.Handle, RequireConfirmCode: true}); !errors.Is(err, pubkeyauth.ErrInvalid) {
		t.Fatalf("empty confirm code = %v, want ErrInvalid", err)
	}
}

type barrierCheckedStore struct {
	*pkdb.Store
	beforeConsume func()
}

func (b *barrierCheckedStore) ConsumeChallenge(ctx context.Context, keyID, expectedFingerprint, challenge string, now time.Time) (pubkeyauth.Challenge, error) {
	if b.beforeConsume != nil {
		b.beforeConsume()
	}
	return b.Store.ConsumeChallenge(ctx, keyID, expectedFingerprint, challenge, now)
}

type plainDecoratorStore struct {
	pubkeyauth.Store
}

func TestVerifyChallengeAndHTTPRejectConcurrentRevokeAndRotate(t *testing.T) {
	store, cleanup := newSQLiteStore(t, 4)
	defer cleanup()
	fk := clock.NewFake(clock.SentinelTime)
	ctx := bindUser(t, "alice", "t1")

	svcAdmin, err := pubkeyauth.NewService(pubkeyauth.Config{Store: store, Accounts: pubkeyauth.WithoutAccountCheck(), Clock: fk})
	if err != nil {
		t.Fatal(err)
	}

	// 1. VerifyChallenge vs concurrent RevokeKey (R-14).
	pub1, priv1, _ := ed25519.GenerateKey(rand.Reader)
	key1, err := svcAdmin.ImportKey(ctx, nil, pubkeyauth.ImportKeyRequest{Label: "rev-ch", PublicKey: pub1})
	if err != nil {
		t.Fatal(err)
	}
	ch1, err := svcAdmin.IssueChallenge(ctx, key1.ID)
	if err != nil {
		t.Fatal(err)
	}
	sig1, err := svcAdmin.Protocol().SignChallenge(key1.ID, ch1.Challenge, priv1)
	if err != nil {
		t.Fatal(err)
	}

	atConsume1 := make(chan struct{})
	release1 := make(chan struct{})
	svcVerify1, _ := pubkeyauth.NewService(pubkeyauth.Config{
		Store:    &barrierCheckedStore{Store: store, beforeConsume: func() { close(atConsume1); <-release1 }},
		Accounts: pubkeyauth.WithoutAccountCheck(),
		Clock:    fk,
	})
	var wg sync.WaitGroup
	var err1 error
	wg.Add(1)
	go func() {
		defer wg.Done()
		_, _, err1 = svcVerify1.VerifyChallenge(ctx, key1.ID, ch1.Challenge, sig1)
	}()
	<-atConsume1
	if err := svcAdmin.RevokeKey(ctx, nil, key1.ID); err != nil {
		t.Fatalf("RevokeKey: %v", err)
	}
	close(release1)
	wg.Wait()
	if !errors.Is(err1, pubkeyauth.ErrRevoked) {
		t.Fatalf("VerifyChallenge after concurrent RevokeKey = %v, want ErrRevoked", err1)
	}

	// 2. VerifyHTTPRequest vs concurrent RotateKey (R-14).
	pubOld, privOld, _ := ed25519.GenerateKey(rand.Reader)
	pubNew, privNew, _ := ed25519.GenerateKey(rand.Reader)
	key2, err := svcAdmin.ImportKey(ctx, nil, pubkeyauth.ImportKeyRequest{Label: "rot-http", PublicKey: pubOld})
	if err != nil {
		t.Fatal(err)
	}
	ch2, err := svcAdmin.IssueChallenge(ctx, key2.ID)
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, "/api/v1/nodes", strings.NewReader(`{"ok":true}`))
	if err := svcAdmin.Protocol().SignHTTPRequest(req, key2.ID, ch2.Challenge, privOld); err != nil {
		t.Fatal(err)
	}

	atConsume2 := make(chan struct{})
	release2 := make(chan struct{})
	svcVerify2, _ := pubkeyauth.NewService(pubkeyauth.Config{
		Store:    &barrierCheckedStore{Store: store, beforeConsume: func() { close(atConsume2); <-release2 }},
		Accounts: pubkeyauth.WithoutAccountCheck(),
		Clock:    fk,
	})
	var err2 error
	wg.Add(1)
	go func() {
		defer wg.Done()
		_, _, err2 = svcVerify2.VerifyHTTPRequest(ctx, req)
	}()
	<-atConsume2
	newFP := pubkeyauth.PublicKeyFingerprint(pubNew)
	oldProof := ed25519.Sign(privOld, svcAdmin.Protocol().RotationPayload(key2.ID, newFP))
	newProof := ed25519.Sign(privNew, svcAdmin.Protocol().RotationPayload(key2.ID, key2.Fingerprint))
	if _, err := svcAdmin.RotateKey(ctx, key2.ID, pubNew, oldProof, newProof); err != nil {
		t.Fatalf("RotateKey: %v", err)
	}
	close(release2)
	wg.Wait()
	if !errors.Is(err2, pubkeyauth.ErrInvalidSig) {
		t.Fatalf("VerifyHTTPRequest after concurrent RotateKey = %v, want ErrInvalidSig", err2)
	}

	// 3. D-10: Any decorator wrapping pubkeyauth.Store automatically enforces
	// fingerprint-checked ConsumeChallenge at compile time (zero unchecked fallback).
	pub3, priv3, _ := ed25519.GenerateKey(rand.Reader)
	key3, err := svcAdmin.ImportKey(ctx, nil, pubkeyauth.ImportKeyRequest{Label: "decorator-store", PublicKey: pub3})
	if err != nil {
		t.Fatal(err)
	}
	ch3, _ := svcAdmin.IssueChallenge(ctx, key3.ID)
	sig3, _ := svcAdmin.Protocol().SignChallenge(key3.ID, ch3.Challenge, priv3)
	svcPlain, _ := pubkeyauth.NewService(pubkeyauth.Config{
		Store:    plainDecoratorStore{Store: store},
		Accounts: pubkeyauth.WithoutAccountCheck(),
		Clock:    fk,
	})
	if _, res, err := svcPlain.VerifyChallenge(ctx, key3.ID, ch3.Challenge, sig3); err != nil || res.Status != secid.StatusAuthenticated {
		t.Fatalf("decorator store VerifyChallenge = (%+v, %v)", res, err)
	}
	if _, err := store.ConsumeChallenge(ctx, key3.ID, "", ch3.Challenge, fk.Now()); !errors.Is(err, pubkeyauth.ErrInvalid) {
		t.Fatalf("empty expectedFingerprint ConsumeChallenge = %v, want ErrInvalid", err)
	}
}
