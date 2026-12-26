package pii_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/platform/audit"
	"github.com/pangolin-framework/pangolin/security/keyring"
	"github.com/pangolin-framework/pangolin/security/pii"
	"github.com/pangolin-framework/pangolin/security/scope"
	"github.com/pangolin-framework/pangolin/tests/usecases/internal/ucharness"
)

type staticAuthz struct{ err error }

func (a staticAuthz) Authorize(context.Context, string) error { return a.err }

func newPIIRing(t *testing.T, clk clock.Clock) *keyring.Manager {
	t.Helper()
	mem, err := keyring.NewMemoryStore()
	if err != nil {
		t.Fatal(err)
	}
	kr, err := keyring.NewManager(mem, keyring.WithClock(clk))
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if _, err := kr.EnsureActive(ctx, pii.PurposeEncryption, keyring.AlgAES256GCM); err != nil {
		t.Fatal(err)
	}
	if _, err := kr.EnsureActive(ctx, pii.PurposeBlindIndex, keyring.AlgHS256); err != nil {
		t.Fatal(err)
	}
	return kr
}

func TestUC_PII_01_ClassificationMaskingAndAuditDiff(t *testing.T) {
	ucharness.ForEachEngine(t, func(t *testing.T, env *ucharness.Env) {
		ucharness.Migrate(t, env,
			ucharness.TenancyMigration(env.Engine),
			ucharness.AuditMigration(env.Engine),
			ucharness.AuditChainMigration(env.Engine),
		)
		clk := clock.NewFake(time.Date(2026, 12, 26, 10, 0, 0, 0, time.UTC))
		kr := newPIIRing(t, clk)
		codec, err := pii.NewCodec(kr)
		if err != nil {
			t.Fatal(err)
		}
		mgr := env.NewUOW()
		idFn := func(context.Context) (scope.PrincipalRef, string, bool) {
			return scope.PrincipalRef{Kind: "user", ID: "auditor"}, "t-alpha", true
		}
		sReg, err := scope.NewRegistry(idFn, scope.TenantScopeProvider{Identity: idFn})
		if err != nil {
			t.Fatal(err)
		}
		aCtx, err := sReg.Bind(context.Background(), scope.ScopeRef{TenantID: "t-alpha", Kind: "tenant", ID: "t-alpha"})
		if err != nil {
			t.Fatal(err)
		}
		rec := audit.NewRecorder(env.Dialect)
		rec.Clock = clk

		t.Run("happy-aad-encryption-masking-and-audited-unmask", func(t *testing.T) {
			ct, err := codec.Encrypt(aCtx, "t-alpha", "customers", "email", "alice@example.com")
			if err != nil {
				t.Fatal(err)
			}
			enc := pii.NewEncrypted(ct, pii.MaskEmail("alice@example.com"))
			rawJSON, err := json.Marshal(enc)
			if err != nil || strings.Contains(string(rawJSON), "alice@example.com") || strings.Contains(string(rawJSON), ct) {
				t.Fatalf("Encrypted JSON leaked secret/ciphertext: %s (%v)", rawJSON, err)
			}
			if got := enc.String(); got != "a***@example.com" {
				t.Fatalf("String() = %q, want a***@example.com", got)
			}
			var plain string
			if err := mgr.Within(aCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
				var uErr error
				plain, uErr = pii.Unmask(txCtx, codec, staticAuthz{}, rec, pii.UnmaskRequest{
					Permission: "customers.pii.unmask",
					Resource:   "customers:c1",
					Field:      "email",
					Table:      "customers",
					Column:     "email",
					Ciphertext: ct,
					Trace:      "uc-pii-01",
				})
				return uErr
			}); err != nil {
				t.Fatalf("Unmask failed: %v", err)
			}
			if plain != "alice@example.com" {
				t.Fatalf("plain = %q", plain)
			}
			cnt := env.Observer.Count(t, env.Observer.Table("pangolin_audit", "records"),
				fmt.Sprintf("tenant_id = %s AND action = %s AND resource = %s", env.Dialect.Placeholder(1), env.Dialect.Placeholder(2), env.Dialect.Placeholder(3)),
				"t-alpha", "pii.unmask", "customers:c1",
			)
			if cnt != 1 {
				t.Fatalf("independent observer audit count = %d, want 1", cnt)
			}
		})

		t.Run("negative-cross-scope-aad-and-unmasked-diff-rejected", func(t *testing.T) {
			ct, err := codec.Encrypt(aCtx, "t-alpha", "customers", "email", "secret@example.com")
			if err != nil {
				t.Fatal(err)
			}
			for _, tc := range []struct{ tid, tbl, col string }{
				{"t-beta", "customers", "email"},
				{"t-alpha", "orders", "email"},
				{"t-alpha", "customers", "phone"},
			} {
				if _, err := codec.Decrypt(aCtx, tc.tid, tc.tbl, tc.col, ct); !errors.Is(err, pii.ErrDecryptFailed) {
					t.Fatalf("cross-binding Decrypt(%s,%s,%s) = %v, want ErrDecryptFailed", tc.tid, tc.tbl, tc.col, err)
				}
			}
			if _, err := audit.NewDiff().String("password", "old", "new").Changes(); !errors.Is(err, audit.ErrSensitiveExtraKey) {
				t.Fatalf("unmasked password diff = %v, want ErrSensitiveExtraKey", err)
			}
			if _, err := pii.Unmask(aCtx, codec, staticAuthz{}, rec, pii.UnmaskRequest{
				Permission: "customers.pii.unmask",
				Resource:   "customers:c1",
				Field:      "email",
				Table:      "customers",
				Column:     "email",
				Ciphertext: ct,
			}); !errors.Is(err, pii.ErrAuditRequired) {
				t.Fatalf("Unmask outside writable UOW = %v, want ErrAuditRequired", err)
			}
		})

		t.Run("boundary-blind-index-tenant-isolation-and-masked-diff", func(t *testing.T) {
			idxA1, err := codec.BlindIndex(aCtx, "t-alpha", "email", "  Alice@Example.COM ", pii.NormalizeEmail, 0)
			if err != nil {
				t.Fatal(err)
			}
			idxA2, err := codec.BlindIndex(aCtx, "t-alpha", "email", "alice@example.com", pii.NormalizeEmail, 0)
			if err != nil || idxA1 != idxA2 || len(idxA1) != 64 {
				t.Fatalf("normalized blind index mismatch: %q vs %q (%v)", idxA1, idxA2, err)
			}
			idxB, err := codec.BlindIndex(aCtx, "t-beta", "email", "alice@example.com", pii.NormalizeEmail, 0)
			if err != nil || idxB == idxA1 {
				t.Fatalf("cross-tenant blind index must differ: %q vs %q (%v)", idxA1, idxB, err)
			}
			ar := audit.Record{Action: "customer.updated", Resource: "customers:c1", Result: "ok", Trace: "uc-pii-diff"}
			if err := audit.NewDiff().Masked("email", pii.MaskEmail("old@example.com"), pii.MaskEmail("new@example.com")).Apply(&ar); err != nil {
				t.Fatalf("masked diff failed: %v", err)
			}
			if err := mgr.Within(aCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
				return rec.Record(txCtx, ar)
			}); err != nil {
				t.Fatalf("Record masked diff: %v", err)
			}
			cnt := env.Observer.Count(t, env.Observer.Table("pangolin_audit", "records"),
				fmt.Sprintf("tenant_id = %s AND action = %s", env.Dialect.Placeholder(1), env.Dialect.Placeholder(2)),
				"t-alpha", "customer.updated",
			)
			if cnt != 1 {
				t.Fatalf("observer customer.updated count = %d, want 1", cnt)
			}
		})
	})
}
