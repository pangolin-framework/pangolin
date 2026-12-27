package pii_test

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/persistence/sqlite"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/platform/audit"
	"github.com/pangolin-framework/pangolin/security/keyring"
	"github.com/pangolin-framework/pangolin/security/pii"
	"github.com/pangolin-framework/pangolin/security/scope"
)

type denyAuthz struct{ err error }

func (d denyAuthz) Authorize(context.Context, string) error { return d.err }

func TestPIICodecCoverageAndEdgeCases(t *testing.T) {
	ctx := context.Background()
	clk := clock.NewFake(time.Date(2026, 12, 25, 0, 0, 0, 0, time.UTC))
	if _, err := pii.NewCodec(nil); !errors.Is(err, pii.ErrInvalid) {
		t.Fatal(err)
	}
	if pii.NormalizeEmail("  Alice@Example.COM ") != "alice@example.com" {
		t.Fatal("NormalizeEmail mismatch")
	}
	if pii.MaskEmail("bad") != "[REDACTED]" || pii.MaskKeepLast("ab", 4) != "[REDACTED]" || pii.MaskPhone("123") != "[REDACTED]" || pii.MaskPhone("1234567") != "***567" {
		t.Fatal("mask edge case mismatch")
	}

	mem, _ := keyring.NewMemoryStore()
	kr, _ := keyring.NewManager(mem, keyring.WithClock(clk))
	_, _ = kr.EnsureActive(ctx, "custom.enc", keyring.AlgAES256GCM)
	_, _ = kr.EnsureActive(ctx, "custom.bidx", keyring.AlgHS256)
	_, _ = kr.EnsureActive(ctx, "bad.alg", keyring.AlgEd25519)

	codec, err := pii.NewCodec(kr, pii.WithEncryptionPurpose("custom.enc"), pii.WithBlindIndexPurpose("custom.bidx"))
	if err != nil {
		t.Fatal(err)
	}
	// Invalid binding arguments rejected.
	if _, err := codec.Encrypt(ctx, "", "t", "c", "x"); !errors.Is(err, pii.ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := codec.Decrypt(ctx, "t1", "", "c", "x"); !errors.Is(err, pii.ErrInvalid) {
		t.Fatal(err)
	}
	ct1, err := codec.Encrypt(ctx, "t1", "users", "email", "secret@example.com")
	if err != nil {
		t.Fatal(err)
	}
	if need, err := codec.NeedsReencrypt(ctx, ct1); err != nil || need {
		t.Fatalf("NeedsReencrypt active = (%v, %v)", need, err)
	}
	if _, err := codec.NeedsReencrypt(ctx, "bad"); !errors.Is(err, pii.ErrDecryptFailed) {
		t.Fatal(err)
	}
	// Rotate key -> NeedsReencrypt true -> Reencrypt seals under new key.
	if _, err := kr.Rotate(ctx, "custom.enc", keyring.AlgAES256GCM); err != nil {
		t.Fatal(err)
	}
	if need, err := codec.NeedsReencrypt(ctx, ct1); err != nil || !need {
		t.Fatalf("NeedsReencrypt after rotate = (%v, %v)", need, err)
	}
	ct2, err := codec.Reencrypt(ctx, "t1", "users", "email", ct1)
	if err != nil {
		t.Fatal(err)
	}
	if need, err := codec.NeedsReencrypt(ctx, ct2); err != nil || need {
		t.Fatalf("NeedsReencrypt after reencrypt = (%v, %v)", need, err)
	}
	// Malformed ciphertexts fail closed.
	for _, bad := range []string{"", "pii:v1:onlykid", "pii:v1:kid:!!!", "pii:v1:missing:AAAA"} {
		if _, err := codec.Decrypt(ctx, "t1", "users", "email", bad); !errors.Is(err, pii.ErrDecryptFailed) {
			t.Fatalf("Decrypt(%q) = %v, want ErrDecryptFailed", bad, err)
		}
	}
	// BlindIndex invalid hexLen & non-symmetric key algorithm rejected.
	if _, err := codec.BlindIndex(ctx, "t1", "email", "x", nil, 15); !errors.Is(err, pii.ErrInvalid) {
		t.Fatal(err)
	}
	badCodec, _ := pii.NewCodec(kr, pii.WithEncryptionPurpose("bad.alg"), pii.WithBlindIndexPurpose("bad.alg"))
	if _, err := badCodec.Encrypt(ctx, "t1", "t", "c", "x"); !errors.Is(err, pii.ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := badCodec.BlindIndex(ctx, "t1", "c", "x", nil, 32); !errors.Is(err, pii.ErrInvalid) {
		t.Fatal(err)
	}

	// Encrypted Scan / GoString / default redaction.
	enc := pii.NewEncrypted(ct2, "")
	if enc.GoString() != "[REDACTED]" || enc.String() != "[REDACTED]" {
		t.Fatal("default redaction failed")
	}
	if err := enc.Scan(nil); err != nil || enc.Ciphertext() != "" {
		t.Fatal("Scan(nil) failed")
	}
	if err := enc.Scan([]byte("bytes-ct")); err != nil || enc.Ciphertext() != "bytes-ct" {
		t.Fatal("Scan([]byte) failed")
	}
	if err := enc.Scan("str-ct"); err != nil || enc.Ciphertext() != "str-ct" {
		t.Fatal("Scan(string) failed")
	}
	if err := enc.Scan(12345); !errors.Is(err, pii.ErrInvalid) {
		t.Fatal("Scan(int) should fail")
	}

	// Unmask guardrails: nil args, missing req fields, missing scope, denied authz, missing UOW.
	if _, err := pii.Unmask(ctx, nil, denyAuthz{}, audit.Recorder{}, pii.UnmaskRequest{}); !errors.Is(err, pii.ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := pii.Unmask(ctx, codec, denyAuthz{}, audit.Recorder{}, pii.UnmaskRequest{}); !errors.Is(err, pii.ErrInvalid) {
		t.Fatal(err)
	}
	req := pii.UnmaskRequest{Permission: "pii.read", Resource: "u:1", Field: "email", Table: "users", Column: "email", Ciphertext: ct2}
	if _, err := pii.Unmask(ctx, codec, denyAuthz{}, audit.Recorder{}, req); !errors.Is(err, scope.ErrDenied) {
		t.Fatal(err)
	}
	res, err := sqlite.Open(sqlite.Config{Path: filepath.Join(t.TempDir(), "pii.db"), MaxOpen: 1})
	if err != nil {
		t.Fatal(err)
	}
	defer res.Pool().Close()
	_, _ = uow.NewManager(res, uow.DefaultOptions{DefaultTimeout: time.Second, CleanupTimeout: time.Second, HookTimeout: time.Second, MaxRequiresNewDepth: 1, DefaultIsolation: uow.Serializable})
	idFn := func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{Kind: "user", ID: "alice"}, "t1", true
	}
	sReg, _ := scope.NewRegistry(idFn, scope.TenantScopeProvider{Identity: idFn})
	aCtx, _ := sReg.Bind(ctx, scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"})
	if _, err := pii.Unmask(aCtx, codec, denyAuthz{err: scope.ErrDenied}, audit.Recorder{}, req); !errors.Is(err, scope.ErrDenied) {
		t.Fatal(err)
	}
	if _, err := pii.Unmask(aCtx, codec, denyAuthz{}, audit.Recorder{}, req); !errors.Is(err, pii.ErrAuditRequired) {
		t.Fatal(err)
	}
}
