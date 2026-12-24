package pubkeyauth_test

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/modules/pubkeyauth"
	pkdb "github.com/pangolin-framework/pangolin/modules/pubkeyauth/database"
	"github.com/pangolin-framework/pangolin/persistence/migration"
	"github.com/pangolin-framework/pangolin/persistence/sqlite"
	"github.com/pangolin-framework/pangolin/security/scope"
)

type wave3Authz struct {
	allowed []string
}

func (a wave3Authz) Authorize(_ context.Context, perm string) error {
	if slices.Contains(a.allowed, perm) {
		return nil
	}
	return scope.ErrDenied
}

func openWave3PubKeyService(t *testing.T, cfgMod func(*pubkeyauth.Config)) (*pubkeyauth.Service, *time.Time) {
	t.Helper()
	ctx := context.Background()
	res, err := sqlite.Open(sqlite.Config{Path: filepath.Join(t.TempDir(), "pk_w3.db"), MaxOpen: 1})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = res.Pool().Close() })
	d := res.Dialect()
	runner, err := migration.New(res.Pool(), d, migration.JoinFS(map[string]fs.FS{
		"pubkeyauth": pkdb.MigrationsFor(d.Engine),
	}), 4910003, 5000000)
	if err != nil {
		t.Fatal(err)
	}
	if err := runner.Apply(ctx, []migration.ModuleMigrations{{Module: "pubkeyauth", Directory: "pubkeyauth"}}); err != nil {
		t.Fatal(err)
	}
	st, err := pkdb.NewStore(res.Pool(), d)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 7, 16, 0, 0, 0, time.UTC)
	cfg := pubkeyauth.Config{
		Store:    st,
		Accounts: pubkeyauth.WithoutAccountCheck(),
		Clock:    clock.Func(func() time.Time { return now }),
	}
	if cfgMod != nil {
		cfgMod(&cfg)
	}
	svc, err := pubkeyauth.NewService(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return svc, &now
}

func TestPubKeyAuthWave3RevokeReasonListForOwnerAndViewer(t *testing.T) {
	ctx := context.Background()
	customManage := "custom.keys.manage"
	svc, now := openWave3PubKeyService(t, func(c *pubkeyauth.Config) {
		c.AllowEmptyDeviceLabel = true
		c.PermissionManage = customManage
	})

	aliceCtx := bindUser(t, "alice", "t1")
	bobCtx := bindUser(t, "bob", "t1")
	otherTenantCtx := bindUser(t, "charlie", "t2")
	adminAuthz := wave3Authz{allowed: []string{customManage}}
	noAuthz := wave3Authz{}

	// 1. AllowEmptyDeviceLabel allows empty Hostname & Label on StartEnrollment and ImportKey.
	pub1, _, _ := ed25519.GenerateKey(rand.Reader)
	start, err := svc.StartEnrollment(ctx, pubkeyauth.StartEnrollmentRequest{
		TenantID:  "t1",
		PublicKey: pub1,
	})
	if err != nil {
		t.Fatalf("StartEnrollment empty label: %v", err)
	}

	// 2. GetEnrollmentForViewer: unauthenticated denied, cross-tenant not found, same-tenant ok.
	if _, err := svc.GetEnrollmentForViewer(ctx, start.Handle); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("unauthenticated viewer = %v, want ErrDenied", err)
	}
	if _, err := svc.GetEnrollmentForViewer(aliceCtx, "  "); !errors.Is(err, pubkeyauth.ErrInvalid) {
		t.Fatalf("empty handle viewer = %v, want ErrInvalid", err)
	}
	if _, err := svc.GetEnrollmentForViewer(otherTenantCtx, start.Handle); !errors.Is(err, pubkeyauth.ErrNotFound) {
		t.Fatalf("cross-tenant viewer = %v, want ErrNotFound", err)
	}
	view1, err := svc.GetEnrollmentForViewer(aliceCtx, start.Handle)
	if err != nil || view1.Status != pubkeyauth.StatusPending || view1.ConfirmCodeHash != "" {
		t.Fatalf("pending viewer = (%+v, %v)", view1, err)
	}

	// Approve with confirmation -> ConfirmCodeHash MUST be scrubbed, ApprovedOwner/ApprovedScope preserved!
	appRes, err := svc.ApproveEnrollment(aliceCtx, nil, pubkeyauth.ApproveEnrollmentRequest{
		Handle:             start.Handle,
		RequireConfirmCode: true,
	})
	if err != nil || appRes.ConfirmCode == "" {
		t.Fatalf("ApproveEnrollment: (%+v, %v)", appRes, err)
	}
	view2, err := svc.GetEnrollmentForViewer(aliceCtx, start.Handle)
	if err != nil {
		t.Fatalf("awaiting viewer: %v", err)
	}
	if view2.Status != pubkeyauth.StatusAwaitingConfirmation || view2.ConfirmCodeHash != "" {
		t.Fatalf("viewer status/hash = (%s, %q)", view2.Status, view2.ConfirmCodeHash)
	}
	if view2.ApprovedOwner == nil || view2.ApprovedOwner.ID != "alice" || view2.ApprovedScope == nil || view2.ApprovedScope.TenantID != "t1" {
		t.Fatalf("viewer approved owner/scope = (%+v, %+v)", view2.ApprovedOwner, view2.ApprovedScope)
	}
	// Confirm enrollment to mint key1.
	confirmRes, err := svc.ConfirmEnrollment(ctx, start.Handle, appRes.ConfirmCode)
	if err != nil {
		t.Fatalf("ConfirmEnrollment: %v", err)
	}

	// Expired viewer status path.
	pubExp, _, _ := ed25519.GenerateKey(rand.Reader)
	startExp, err := svc.StartEnrollment(ctx, pubkeyauth.StartEnrollmentRequest{TenantID: "t1", PublicKey: pubExp})
	if err != nil {
		t.Fatal(err)
	}
	*now = now.Add(time.Hour)
	viewExp, err := svc.GetEnrollmentForViewer(aliceCtx, startExp.Handle)
	if err != nil || viewExp.Status != pubkeyauth.StatusExpired {
		t.Fatalf("expired viewer = (%+v, %v), want expired", viewExp, err)
	}

	// 3. ImportKey with empty Hostname/Label succeeds when AllowEmptyDeviceLabel=true.
	pub2, _, _ := ed25519.GenerateKey(rand.Reader)
	key2, err := svc.ImportKey(bobCtx, nil, pubkeyauth.ImportKeyRequest{
		PublicKey: pub2,
	})
	if err != nil {
		t.Fatalf("ImportKey empty label: %v", err)
	}

	// 4. ListKeysForOwner: unbound denied, self allowed without admin perm, other owner requires customManage!
	if _, err := svc.ListKeysForOwner(ctx, nil, scope.PrincipalRef{Kind: "user", ID: "alice"}); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("ListKeysForOwner unbound = %v, want ErrDenied", err)
	}
	if _, err := svc.ListKeysForOwner(aliceCtx, noAuthz, scope.PrincipalRef{}); !errors.Is(err, pubkeyauth.ErrInvalid) {
		t.Fatalf("ListKeysForOwner empty owner = %v, want ErrInvalid", err)
	}
	aliceOwn, err := svc.ListKeysForOwner(aliceCtx, noAuthz, scope.PrincipalRef{Kind: "user", ID: "alice"})
	if err != nil || len(aliceOwn) != 1 || aliceOwn[0].ID != confirmRes.Key.ID {
		t.Fatalf("ListKeysForOwner self = (%+v, %v)", aliceOwn, err)
	}
	// Non-admin cannot view bob's keys.
	if _, err := svc.ListKeysForOwner(aliceCtx, noAuthz, scope.PrincipalRef{Kind: "user", ID: "bob"}); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("ListKeysForOwner non-admin = %v, want ErrDenied", err)
	}
	// Default PermissionManage is NOT enough when custom PermissionManage is configured!
	if _, err := svc.ListKeysForOwner(aliceCtx, wave3Authz{allowed: []string{pubkeyauth.PermissionManage}}, scope.PrincipalRef{Kind: "user", ID: "bob"}); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("ListKeysForOwner default perm should be denied when custom perm set, got %v", err)
	}
	// Admin with customManage can list bob's keys.
	bobKeys, err := svc.ListKeysForOwner(aliceCtx, adminAuthz, scope.PrincipalRef{Kind: "user", ID: "bob"})
	if err != nil || len(bobKeys) != 1 || bobKeys[0].ID != key2.ID {
		t.Fatalf("ListKeysForOwner admin = (%+v, %v)", bobKeys, err)
	}

	// 5. RevokeKeyWithReason persists RevokedAt & RevokeReason.
	// Non-admin bob cannot revoke alice's key.
	if err := svc.RevokeKeyWithReason(bobCtx, noAuthz, confirmRes.Key.ID, "stolen"); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("RevokeKeyWithReason non-owner = %v, want ErrDenied", err)
	}
	// Admin revokes bob's key with reason.
	if err := svc.RevokeKeyWithReason(aliceCtx, adminAuthz, key2.ID, "  laptop lost  "); err != nil {
		t.Fatalf("RevokeKeyWithReason admin: %v", err)
	}
	bobKeysAfter, err := svc.ListKeysForOwner(aliceCtx, adminAuthz, scope.PrincipalRef{Kind: "user", ID: "bob"})
	if err != nil || len(bobKeysAfter) != 1 {
		t.Fatalf("ListKeysForOwner after revoke: (%+v, %v)", bobKeysAfter, err)
	}
	if !bobKeysAfter[0].Revoked || bobKeysAfter[0].RevokedAt == nil || bobKeysAfter[0].RevokeReason != "laptop lost" {
		t.Fatalf("revoked key meta = %+v, want revoked+timestamp+reason", bobKeysAfter[0])
	}
	// Default RevokeKey delegates cleanly with empty reason (authz == nil = self-revoke).
	if err := svc.RevokeKey(aliceCtx, nil, confirmRes.Key.ID); err != nil {
		t.Fatalf("RevokeKey self: %v", err)
	}
	aliceAfter, _ := svc.ListKeysForOwner(aliceCtx, noAuthz, scope.PrincipalRef{Kind: "user", ID: "alice"})
	if len(aliceAfter) != 1 || !aliceAfter[0].Revoked || aliceAfter[0].RevokedAt == nil || aliceAfter[0].RevokeReason != "" {
		t.Fatalf("RevokeKey meta = %+v", aliceAfter)
	}
}

func TestPubKeyAuthWave3AllowPaddedBase64ChallengeAndHTTP(t *testing.T) {
	ctx := context.Background()
	proto := pubkeyauth.Protocol{
		Audience:          "https://api.example.test",
		ChallengeDomain:   "test-ch-v1",
		RequestDomain:     "test-req-v1",
		ChallengeEncoding: base64.RawURLEncoding,
		SignatureEncoding: base64.RawStdEncoding,
		AllowPaddedBase64: true,
	}
	svc, _ := openWave3PubKeyService(t, func(c *pubkeyauth.Config) {
		c.Protocol = proto
	})
	ep := proto.Effective()

	aliceCtx := bindUser(t, "alice", "t1")
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	key, err := svc.ImportKey(aliceCtx, nil, pubkeyauth.ImportKeyRequest{
		PublicKey: pub,
		Label:     "cli-padded",
	})
	if err != nil {
		t.Fatal(err)
	}

	// 1. Challenge flow: server issues RawURL challenge, client sends PADDED URL challenge & PADDED Std signature!
	ch, err := svc.IssueChallenge(ctx, key.ID)
	if err != nil {
		t.Fatal(err)
	}
	rawNonce, err := base64.RawURLEncoding.DecodeString(ch.Challenge)
	if err != nil {
		t.Fatal(err)
	}
	paddedNonce := base64.URLEncoding.EncodeToString(rawNonce) // 32 bytes -> '=' padded
	msg := ep.ChallengePayload(key.ID, rawNonce)
	sig := ed25519.Sign(priv, msg)
	paddedSig := base64.StdEncoding.EncodeToString(sig) // 64 bytes -> '==' padded

	gotKey, _, err := svc.VerifyChallenge(ctx, key.ID, paddedNonce, paddedSig)
	if err != nil || gotKey.ID != key.ID {
		t.Fatalf("VerifyChallenge padded = (%+v, %v)", gotKey, err)
	}
	// Replay MUST fail because ConsumeChallenge consumed the canonical unpadded nonce!
	if _, _, err := svc.VerifyChallenge(ctx, key.ID, ch.Challenge, base64.RawStdEncoding.EncodeToString(sig)); !errors.Is(err, pubkeyauth.ErrReplayDetected) {
		t.Fatalf("replay with canonical nonce = %v, want ErrReplayDetected", err)
	}

	// Malformed padding (e.g. extra '=') MUST still be rejected!
	if _, _, err := svc.VerifyChallenge(ctx, key.ID, ch.Challenge+"==", paddedSig); !errors.Is(err, pubkeyauth.ErrInvalidSig) {
		t.Fatalf("malformed padded challenge = %v, want ErrInvalidSig", err)
	}

	// 2. HTTP request signing flow with padded challenge & padded signature.
	ch2, err := svc.IssueChallenge(ctx, key.ID)
	if err != nil {
		t.Fatal(err)
	}
	rawNonce2, _ := base64.RawURLEncoding.DecodeString(ch2.Challenge)
	body := []byte(`{"name":"demo"}`)
	req := httptest.NewRequest(http.MethodPost, "https://api.example.test/v1/items?a=1", bytes.NewReader(body))
	httpMsg := ep.RequestPayload(key.ID, http.MethodPost, "/v1/items?a=1", body, rawNonce2)
	httpSig := ed25519.Sign(priv, httpMsg)
	req.Header.Set(ep.Headers.KeyID, key.ID)
	req.Header.Set(ep.Headers.Challenge, base64.URLEncoding.EncodeToString(rawNonce2))
	req.Header.Set(ep.Headers.Signature, base64.StdEncoding.EncodeToString(httpSig))

	verified, _, err := svc.VerifyHTTPRequest(ctx, req)
	if err != nil || verified.ID != key.ID {
		t.Fatalf("VerifyHTTPRequest padded = (%+v, %v)", verified, err)
	}
	// Replay of HTTP request MUST fail.
	req2 := httptest.NewRequest(http.MethodPost, "https://api.example.test/v1/items?a=1", bytes.NewReader(body))
	req2.Header.Set(ep.Headers.KeyID, key.ID)
	req2.Header.Set(ep.Headers.Challenge, base64.URLEncoding.EncodeToString(rawNonce2))
	req2.Header.Set(ep.Headers.Signature, base64.StdEncoding.EncodeToString(httpSig))
	if _, _, err := svc.VerifyHTTPRequest(ctx, req2); !errors.Is(err, pubkeyauth.ErrReplayDetected) {
		t.Fatalf("HTTP replay = %v, want ErrReplayDetected", err)
	}
}
