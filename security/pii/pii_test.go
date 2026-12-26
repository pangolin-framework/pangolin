package pii_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/migration"
	"github.com/pangolin-framework/pangolin/persistence/sqlite"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/platform/audit"
	"github.com/pangolin-framework/pangolin/security/keyring"
	"github.com/pangolin-framework/pangolin/security/pii"
	"github.com/pangolin-framework/pangolin/security/policy"
	"github.com/pangolin-framework/pangolin/security/scope"
	tenancydb "github.com/pangolin-framework/pangolin/tenancy/database"
)

type allowAllAuth struct{ err error }

func (a allowAllAuth) Authorize(context.Context, string) error { return a.err }

func setupKeyRing(t *testing.T, clk clock.Clock) *keyring.Manager {
	t.Helper()
	mem, err := keyring.NewMemoryStore()
	if err != nil {
		t.Fatalf("NewMemoryStore: %v", err)
	}
	mgr, err := keyring.NewManager(mem, keyring.WithClock(clk))
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	ctx := context.Background()
	if _, err := mgr.EnsureActive(ctx, pii.PurposeEncryption, keyring.AlgAES256GCM); err != nil {
		t.Fatalf("gen enc key: %v", err)
	}
	if _, err := mgr.EnsureActive(ctx, pii.PurposeBlindIndex, keyring.AlgHS256); err != nil {
		t.Fatalf("gen bidx key: %v", err)
	}
	return mgr
}

func TestCodecEncryptDecryptRotateAndBlindIndex(t *testing.T) {
	ctx := context.Background()
	clk := clock.NewFake(time.Date(2026, 12, 25, 0, 0, 0, 0, time.UTC))
	kr := setupKeyRing(t, clk)
	codec, err := pii.NewCodec(kr)
	if err != nil {
		t.Fatalf("NewCodec: %v", err)
	}

	ct, err := codec.Encrypt(ctx, "t-alpha", "customers", "phone", "0912-345-678")
	if err != nil {
		t.Fatalf("Encrypt: %v", err)
	}
	if strings.Contains(ct, "0912") {
		t.Fatal("ciphertext leaked plaintext")
	}

	// Copy-paste across tenant, table, or column MUST fail decryption.
	for _, tc := range []struct{ tenant, table, col string }{
		{"t-beta", "customers", "phone"},
		{"t-alpha", "orders", "phone"},
		{"t-alpha", "customers", "email"},
	} {
		if _, err := codec.Decrypt(ctx, tc.tenant, tc.table, tc.col, ct); !errors.Is(err, pii.ErrDecryptFailed) {
			t.Fatalf("expected ErrDecryptFailed for (%s,%s,%s), got %v", tc.tenant, tc.table, tc.col, err)
		}
	}

	plain, err := codec.Decrypt(ctx, "t-alpha", "customers", "phone", ct)
	if err != nil || plain != "0912-345-678" {
		t.Fatalf("Decrypt = (%q, %v)", plain, err)
	}

	// Rotate encryption key -> old ciphertext still decrypts and NeedsReencrypt==true.
	if _, err := kr.Rotate(ctx, pii.PurposeEncryption, keyring.AlgAES256GCM); err != nil {
		t.Fatalf("Rotate: %v", err)
	}
	need, err := codec.NeedsReencrypt(ctx, ct)
	if err != nil || !need {
		t.Fatalf("NeedsReencrypt = (%v, %v), want true", need, err)
	}
	ct2, err := codec.Reencrypt(ctx, "t-alpha", "customers", "phone", ct)
	if err != nil {
		t.Fatalf("Reencrypt: %v", err)
	}
	need, err = codec.NeedsReencrypt(ctx, ct2)
	if err != nil || need {
		t.Fatalf("NeedsReencrypt after reencrypt = (%v, %v), want false", need, err)
	}

	// Blind index is deterministic per tenant/column and normalizes formatting.
	b1, err := codec.BlindIndex(ctx, "t-alpha", "phone", "0912-345-678", pii.NormalizeDigits, 0)
	if err != nil || len(b1) != 64 {
		t.Fatalf("BlindIndex = (%q, %v)", b1, err)
	}
	b2, err := codec.BlindIndex(ctx, "t-alpha", "phone", "(0912) 345 678", pii.NormalizeDigits, 0)
	if err != nil || b1 != b2 {
		t.Fatalf("normalized blind index mismatch: %q vs %q (%v)", b1, b2, err)
	}
	bOther, err := codec.BlindIndex(ctx, "t-beta", "phone", "0912345678", pii.NormalizeDigits, 0)
	if err != nil || b1 == bOther {
		t.Fatal("blind index collided across tenants")
	}
	if _, err := codec.BlindIndex(ctx, "t-alpha", "phone", "0912", nil, 15); !errors.Is(err, pii.ErrInvalid) {
		t.Fatalf("odd/short hexLen = %v, want ErrInvalid", err)
	}

	// Redaction helpers.
	enc := pii.NewEncrypted(ct2, pii.MaskPhone("0912-345-678"))
	if got := fmt.Sprint(enc); got != "0912-***-678" {
		t.Fatalf("String = %q", got)
	}
	js, _ := json.Marshal(enc)
	if string(js) != `"0912-***-678"` {
		t.Fatalf("JSON = %s", js)
	}
	if got := enc.LogValue().String(); got != "0912-***-678" {
		t.Fatalf("LogValue = %q", got)
	}
	if pii.MaskEmail("alice@example.com") != "a***@example.com" {
		t.Fatalf("MaskEmail = %q", pii.MaskEmail("alice@example.com"))
	}
	if pii.MaskKeepLast("A123456789", 3) != "*******789" {
		t.Fatalf("MaskKeepLast = %q", pii.MaskKeepLast("A123456789", 3))
	}
	if v, err := enc.Value(); err != nil || v != ct2 {
		t.Fatalf("Value = (%v, %v)", v, err)
	}
	var scanned pii.Encrypted
	if err := scanned.Scan([]byte(ct2)); err != nil || scanned.Ciphertext() != ct2 {
		t.Fatalf("Scan = %v, %q", err, scanned.Ciphertext())
	}
}

func TestUnmaskRequiresPermissionAndWritesAuditAtomically(t *testing.T) {
	ctx := context.Background()
	clk := clock.NewFake(time.Date(2026, 12, 25, 0, 0, 0, 0, time.UTC))
	kr := setupKeyRing(t, clk)
	codec, _ := pii.NewCodec(kr)
	ct, _ := codec.Encrypt(ctx, "t-alpha", "customers", "email", "alice@example.com")

	res, err := sqlite.Open(sqlite.Config{Path: filepath.Join(t.TempDir(), "pii.db"), MaxOpen: 4})
	if err != nil {
		t.Fatalf("sqlite.Open: %v", err)
	}
	db := res.Pool()
	t.Cleanup(func() { _ = db.Close() })

	sources := migration.JoinFS(map[string]fs.FS{
		"tenant":      tenancydb.MigrationsFor(database.EngineSQLite),
		"audit":       audit.MigrationsFor(database.EngineSQLite),
		"audit_chain": audit.ChainMigrationsFor(database.EngineSQLite),
	})
	mods := []migration.ModuleMigrations{
		{Module: "tenant", Directory: "tenant"},
		{Module: "audit", DependsOn: []string{"tenant"}, Directory: "audit"},
		{Module: "audit_chain", DependsOn: []string{"audit"}, Directory: "audit_chain"},
	}
	runner, err := migration.New(db, database.SQLiteDialect, sources, 4900002, 5000000)
	if err != nil {
		t.Fatalf("migration.New: %v", err)
	}
	if err := runner.Apply(ctx, mods); err != nil {
		t.Fatalf("migration.Apply: %v", err)
	}

	mgr, err := uow.NewManager(res, uow.DefaultOptions{
		DefaultTimeout:      5 * time.Second,
		CleanupTimeout:      2 * time.Second,
		HookTimeout:         2 * time.Second,
		MaxRequiresNewDepth: 2,
		DefaultIsolation:    uow.Serializable,
	})
	if err != nil {
		t.Fatalf("uow.NewManager: %v", err)
	}
	idFn := func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{Kind: "user", ID: "alice"}, "t-alpha", true
	}
	reg, _ := scope.NewRegistry(idFn, scope.TenantScopeProvider{Identity: idFn})
	boundCtx, _ := reg.Bind(ctx, scope.ScopeRef{TenantID: "t-alpha", Kind: "tenant", ID: "t-alpha"})
	rec := audit.Recorder{Dialect: database.SQLiteDialect, Clock: clk}

	req := pii.UnmaskRequest{
		Permission: "customers.pii.unmask",
		Resource:   "customer:c1",
		Field:      "email",
		Table:      "customers",
		Column:     "email",
		Ciphertext: ct,
		Trace:      "tr-1",
	}

	// Outside writable UOW -> fail-closed with ErrAuditRequired.
	if _, err := pii.Unmask(boundCtx, codec, allowAllAuth{}, rec, req); !errors.Is(err, pii.ErrAuditRequired) {
		t.Fatalf("outside UOW Unmask = %v, want ErrAuditRequired", err)
	}

	// Permission denied -> fail-closed and zero audit rows.
	err = mgr.Within(boundCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
		_, uErr := pii.Unmask(txCtx, codec, allowAllAuth{err: scope.ErrDenied}, rec, req)
		return uErr
	})
	if !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("denied Unmask = %v, want ErrDenied", err)
	}

	// Authorized inside writable UOW -> decrypts and persists audit row atomically.
	var gotPlain string
	err = mgr.Within(boundCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
		var uErr error
		gotPlain, uErr = pii.Unmask(txCtx, codec, allowAllAuth{}, rec, req)
		return uErr
	})
	if err != nil || gotPlain != "alice@example.com" {
		t.Fatalf("authorized Unmask = (%q, %v)", gotPlain, err)
	}
	var auditCount int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM pangolin_audit_records WHERE action='pii.unmask' AND resource='customer:c1'`).Scan(&auditCount); err != nil {
		t.Fatalf("count audit: %v", err)
	}
	if auditCount != 1 {
		t.Fatalf("audit count = %d, want 1", auditCount)
	}
	var _ policy.Authorizer = allowAllAuth{}
}
