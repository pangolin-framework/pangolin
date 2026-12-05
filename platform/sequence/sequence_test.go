package sequence_test

import (
	"context"
	"errors"
	"io/fs"
	"net/http"
	"path/filepath"
	"testing"
	"time"

	dbport "github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/migration"
	"github.com/pangolin-framework/pangolin/persistence/sqlite"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/platform/i18n"
	"github.com/pangolin-framework/pangolin/platform/sequence"
	"github.com/pangolin-framework/pangolin/security/scope"
)

func scopedCtx(t *testing.T, tenantID string) context.Context {
	t.Helper()
	resolver := scope.NewTenantResolver(func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{Kind: "user", ID: "u1"}, tenantID, true
	})
	ctx, err := resolver.Bind(context.Background(), scope.ScopeRef{TenantID: tenantID, Kind: "tenant", ID: tenantID})
	if err != nil {
		t.Fatal(err)
	}
	return ctx
}

func openSQLiteSeq(t *testing.T) (*sequence.Store, uow.UnitOfWorkManager, func()) {
	t.Helper()
	res, err := sqlite.Open(sqlite.Config{Path: filepath.Join(t.TempDir(), "seq.db"), MaxOpen: 2})
	if err != nil {
		t.Fatal(err)
	}
	d := res.Dialect()
	mig, err := migration.New(res.Pool(), d, migration.JoinFS(map[string]fs.FS{"seq": sequence.MigrationsFor(d.Engine)}), 4800002, 5000000)
	if err != nil {
		res.Pool().Close()
		t.Fatal(err)
	}
	if err := mig.Apply(context.Background(), []migration.ModuleMigrations{{Module: "seq", Directory: "seq"}}); err != nil {
		res.Pool().Close()
		t.Fatal(err)
	}
	mgr, err := uow.NewManager(res, uow.DefaultOptions{
		DefaultTimeout:      5 * time.Second,
		CleanupTimeout:      2 * time.Second,
		HookTimeout:         2 * time.Second,
		MaxRequiresNewDepth: 4,
		DefaultIsolation:    uow.Serializable,
	})
	if err != nil {
		res.Pool().Close()
		t.Fatal(err)
	}
	return sequence.NewStore(d), mgr, func() { _ = res.Pool().Close() }
}

func TestStoreAtomicRollbackAndBatch(t *testing.T) {
	for _, eng := range []dbport.Engine{dbport.EnginePostgres, dbport.EngineMySQL, dbport.EngineSQLite} {
		entries, err := fs.ReadDir(sequence.MigrationsFor(eng), ".")
		if err != nil || len(entries) != 1 {
			t.Fatalf("migrations for %s: %v %v", eng, entries, err)
		}
	}
	if (sequence.BatchRange{Start: 5, End: 4}).Count() != 0 {
		t.Fatal("expected 0 count for empty range")
	}
	if sequence.ErrOverflow.HTTPStatus() != http.StatusConflict || sequence.ErrOverflow.Code() != "SEQUENCE_OVERFLOW" {
		t.Fatal("unexpected ErrOverflow metadata")
	}

	store, mgr, cleanup := openSQLiteSeq(t)
	defer cleanup()

	ctxT1 := scopedCtx(t, "t1")
	ctxT2 := scopedCtx(t, "t2")

	// Boundary checks: nil ctx, invalid name/count, outside UOW, ReadOnly UOW.
	if _, err := store.Next(nil, "a", ""); !errors.Is(err, sequence.ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := store.NextBatch(ctxT1, "bad name!", "", 1); !errors.Is(err, sequence.ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := store.NextBatch(ctxT1, "ok", "", 0); !errors.Is(err, sequence.ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := store.Next(ctxT1, "ok", ""); !errors.Is(err, sequence.ErrBoundary) {
		t.Fatal(err)
	}
	if _, err := store.NextBatchHost(nil, "ok", "", 1); !errors.Is(err, sequence.ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := store.NextBatchHost(ctxT1, "bad name", "", 1); !errors.Is(err, sequence.ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := store.NextBatchHost(ctxT1, "ok", "", 1); !errors.Is(err, sequence.ErrBoundary) {
		t.Fatal(err)
	}

	// Commit 1, 2, then NextBatch(5) -> [3, 7].
	if err := mgr.Within(ctxT1, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(uctx context.Context) error {
		v1, err := store.Next(uctx, "order", "2026")
		if err != nil || v1 != 1 {
			t.Fatalf("v1=%d err=%v", v1, err)
		}
		v2, err := store.Next(uctx, "order", "2026")
		if err != nil || v2 != 2 {
			t.Fatalf("v2=%d err=%v", v2, err)
		}
		br, err := store.NextBatch(uctx, "order", "2026", 5)
		if err != nil || br.Start != 3 || br.End != 7 || br.Count() != 5 {
			t.Fatalf("batch=%+v err=%v", br, err)
		}
		// Host sequence is independent of tenant sequence.
		hbr, err := store.NextBatchHost(uctx, "order", "2026", 2)
		if err != nil || hbr.Start != 1 || hbr.End != 2 {
			t.Fatalf("host batch=%+v err=%v", hbr, err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	// Rolled-back UOW must reclaim allocated numbers (gap-free!).
	_ = mgr.Within(ctxT1, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(uctx context.Context) error {
		v, err := store.Next(uctx, "order", "2026")
		if err != nil || v != 8 {
			t.Fatalf("expected 8 in rolled-back tx, got %d %v", v, err)
		}
		return errors.New("rollback")
	})

	// Next committed tx gets 8 again, and tenant t2 starts at 1!
	if err := mgr.Within(ctxT1, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(uctx context.Context) error {
		v, err := store.Next(uctx, "order", "2026")
		if err != nil || v != 8 {
			t.Fatalf("expected reclaimed 8, got %d %v", v, err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := mgr.Within(ctxT2, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(uctx context.Context) error {
		v, err := store.Next(uctx, "order", "2026")
		if err != nil || v != 1 {
			t.Fatalf("expected 1 for tenant t2, got %d %v", v, err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestCodeGeneratorValidationTimezoneAndOverflow(t *testing.T) {
	if _, err := sequence.NewCodeGenerator(nil); !errors.Is(err, sequence.ErrInvalid) {
		t.Fatal(err)
	}
	store, mgr, cleanup := openSQLiteSeq(t)
	defer cleanup()

	// 2026-12-31 20:00 UTC is 2027-01-01 04:00 Asia/Taipei!
	utcTime := time.Date(2026, 12, 31, 20, 0, 0, 0, time.UTC)
	taipei, _ := i18n.ParseLocation("Asia/Taipei")

	gen, err := sequence.NewCodeGenerator(store,
		sequence.WithClock(func() time.Time { return utcTime }),
	)
	if err != nil {
		t.Fatal(err)
	}

	// Invalid definitions.
	badTemplates := []struct{ name, tmpl string }{
		{"", "M-{seq}"},
		{"bad name", "M-{seq}"},
		{"empty", ""},
		{"no_seq", "M-{yyyy}"},
		{"two_seq", "{seq}-{seq}"},
		{"unclosed", "M-{yyyy"},
		{"unmatched", "M-yyyy}"},
		{"unmatched2", "M-a}b-{seq}"},
		{"bad_tok", "M-{foo}-{seq}"},
		{"bad_width0", "M-{seq:0}"},
		{"bad_width19", "M-{seq:19}"},
		{"mm_no_year", "M-{MM}-{seq:4}"},
		{"mmdd_no_year", "M-{MM}{dd}-{seq:4}"},
		{"dd_no_mm", "M-{yyyy}{dd}-{seq:4}"},
	}
	for _, tc := range badTemplates {
		if err := gen.Define(tc.name, tc.tmpl); !errors.Is(err, sequence.ErrInvalid) {
			t.Fatalf("Define(%q, %q) expected ErrInvalid, got %v", tc.name, tc.tmpl, err)
		}
	}

	// Valid rules: yearly, monthly, daily, plain, and reject-overflow.
	if err := gen.Define("member", "M-{yyyy}-{seq:4}"); err != nil {
		t.Fatal(err)
	}
	if err := gen.Define("member", "M-{yyyy}-{seq:4}"); !errors.Is(err, sequence.ErrInvalid) {
		t.Fatal("expected duplicate rule error")
	}
	if err := gen.Define("inv", "INV-{yy}{MM}-{seq:2}", sequence.WithOverflow(sequence.OverflowWiden)); err != nil {
		t.Fatal(err)
	}
	if err := gen.Define("daily", "D-{yyyy}{MM}{dd}-{seq}"); err != nil {
		t.Fatal(err)
	}
	if err := gen.Define("strict", "S-{seq:1}", sequence.WithOverflow(sequence.OverflowReject)); err != nil {
		t.Fatal(err)
	}

	ctxT1 := i18n.WithTimezone(scopedCtx(t, "t1"), taipei)
	if _, err := gen.Next(ctxT1, "missing"); !errors.Is(err, sequence.ErrNotFound) {
		t.Fatalf("expected ErrNotFound, got %v", err)
	}
	if _, err := gen.NextBatch(ctxT1, "member", 0); !errors.Is(err, sequence.ErrInvalid) {
		t.Fatalf("expected ErrInvalid, got %v", err)
	}

	if err := mgr.Within(ctxT1, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(uctx context.Context) error {
		c1, err := gen.Next(uctx, "member")
		if err != nil || c1 != "M-2027-0001" { // Taipei timezone rolled into 2027!
			t.Fatalf("c1=%q err=%v", c1, err)
		}
		daily, err := gen.Next(uctx, "daily")
		if err != nil || daily != "D-20270101-1" {
			t.Fatalf("daily=%q err=%v", daily, err)
		}
		// Widen overflow: reserve 99, then next becomes 100 (3 digits).
		if _, err := gen.NextBatch(uctx, "inv", 99); err != nil {
			t.Fatal(err)
		}
		c100, err := gen.Next(uctx, "inv")
		if err != nil || c100 != "INV-2701-100" {
			t.Fatalf("expected widened INV-2701-100, got %q %v", c100, err)
		}
		// Strict reject overflow: 1..9 ok.
		batch9, err := gen.NextBatch(uctx, "strict", 9)
		if err != nil || len(batch9) != 9 || batch9[8] != "S-9" {
			t.Fatalf("batch9=%v err=%v", batch9, err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	// 10th strict code must fail with ErrOverflow and roll back cleanly.
	err = mgr.Within(ctxT1, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(uctx context.Context) error {
		_, err := gen.Next(uctx, "strict")
		return err
	})
	if !errors.Is(err, sequence.ErrOverflow) {
		t.Fatalf("expected ErrOverflow, got %v", err)
	}

	// Custom TimezoneResolver option.
	genUTC, _ := sequence.NewCodeGenerator(store,
		sequence.WithClock(func() time.Time { return utcTime }),
		sequence.WithTimezoneResolver(func(context.Context) *time.Location { return time.UTC }),
	)
	_ = genUTC.Define("utc_rule", "U-{yyyy}-{seq:2}")
	if err := mgr.Within(ctxT1, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(uctx context.Context) error {
		c, err := genUTC.Next(uctx, "utc_rule")
		if err != nil || c != "U-2026-01" {
			t.Fatalf("expected U-2026-01, got %q %v", c, err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

type fakeRow struct {
	val int64
	err error
}

func (r fakeRow) Scan(dest ...any) error {
	if r.err != nil {
		return r.err
	}
	*(dest[0].(*int64)) = r.val
	return nil
}

type fakeExec struct {
	key     string
	val     int64
	queries []string
}

func (e *fakeExec) DatabaseKey() string { return e.key }
func (e *fakeExec) Exec(_ context.Context, q string, args ...any) (dbport.ExecResult, error) {
	e.queries = append(e.queries, q)
	if len(args) > 0 {
		if delta, ok := args[0].(int64); ok {
			e.val += delta
		}
	}
	return dbport.ExecResult{RowsAffected: 1}, nil
}
func (e *fakeExec) QueryRowWrite(_ context.Context, q string, args ...any) dbport.Row {
	e.queries = append(e.queries, q)
	if len(args) >= 4 {
		if delta, ok := args[3].(int64); ok {
			e.val += delta
		}
	}
	return fakeRow{val: e.val}
}
func (e *fakeExec) QueryWrite(context.Context, string, ...any) (dbport.Rows, error) { return nil, nil }
func (e *fakeExec) Query(context.Context, string, ...any) (dbport.Rows, error)      { return nil, nil }
func (e *fakeExec) QueryRow(_ context.Context, q string, _ ...any) dbport.Row {
	e.queries = append(e.queries, q)
	return fakeRow{val: e.val}
}

type fakeBinder struct{ exec *fakeExec }

func (b fakeBinder) DatabaseKey() string                            { return b.exec.key }
func (b fakeBinder) Bind(context.Context) (dbport.Executor, error)  { return b.exec, nil }

type fakeRes struct {
	exec *fakeExec
}

type fakeTx struct{}

func (fakeTx) Commit(context.Context) error   { return nil }
func (fakeTx) Rollback(context.Context) error { return nil }

func (r fakeRes) DatabaseKey() string       { return r.exec.key }
func (r fakeRes) RequiresTransaction() bool { return false }
func (r fakeRes) Begin(ctx context.Context, _ uow.EffectiveOptions) (context.Context, uow.Transaction, error) {
	return dbport.WithExecutor(ctx, fakeBinder{exec: r.exec}), fakeTx{}, nil
}

type fakeTZStore struct{ tz string }

func (f fakeTZStore) Version(context.Context) (int64, error)                                   { return 1, nil }
func (f fakeTZStore) ListOverrides(context.Context, string) ([]i18n.Override, error)           { return nil, nil }
func (f fakeTZStore) SetOverride(context.Context, i18n.Override) error                         { return nil }
func (f fakeTZStore) DeleteOverride(context.Context, string, string, string, string) error     { return nil }
func (f fakeTZStore) GetTenantTimezone(context.Context, string) (string, bool, error)          { return f.tz, true, nil }
func (f fakeTZStore) SetTenantTimezone(context.Context, string, string) error                  { return nil }

func TestStorePostgresAndMySQLDialectSQLAndI18nTimezone(t *testing.T) {
	for _, d := range []dbport.Dialect{dbport.PostgresDialect, dbport.MySQLDialect} {
		exec := &fakeExec{key: "k-" + string(d.Engine)}
		mgr, _ := uow.NewManager(fakeRes{exec: exec}, uow.DefaultOptions{
			DefaultTimeout:      time.Second,
			CleanupTimeout:      time.Second,
			HookTimeout:         time.Second,
			MaxRequiresNewDepth: 2,
		})
		st := sequence.NewStore(d)
		ctx := scopedCtx(t, "t1")
		if err := mgr.Within(ctx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(uctx context.Context) error {
			br, err := st.NextBatch(uctx, "ord", "2026", 3)
			if err != nil || br.Start != 1 || br.End != 3 {
				t.Fatalf("%s batch=%+v err=%v", d.Engine, br, err)
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		if len(exec.queries) == 0 {
			t.Fatalf("expected SQL executed for %s", d.Engine)
		}
	}

	// Verify WithI18nManager resolves tenant timezone automatically.
	i18nMgr, err := i18n.NewManager(nil, "en", []string{"en"}, nil, i18n.WithOverrideStore(fakeTZStore{tz: "Asia/Taipei"}))
	if err != nil {
		t.Fatal(err)
	}
	exec := &fakeExec{key: "k-i18n"}
	mgr, _ := uow.NewManager(fakeRes{exec: exec}, uow.DefaultOptions{
		DefaultTimeout:      time.Second,
		CleanupTimeout:      time.Second,
		HookTimeout:         time.Second,
		MaxRequiresNewDepth: 2,
	})
	st := sequence.NewStore(dbport.PostgresDialect)
	gen, err := sequence.NewCodeGenerator(st,
		sequence.WithClock(func() time.Time { return time.Date(2026, 12, 31, 20, 0, 0, 0, time.UTC) }),
		sequence.WithI18nManager(i18nMgr),
	)
	if err != nil {
		t.Fatal(err)
	}
	_ = gen.Define("tz", "TZ-{yyyy}-{seq:2}")
	if err := mgr.Within(scopedCtx(t, "t1"), uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(uctx context.Context) error {
		code, err := gen.Next(uctx, "tz")
		if err != nil || code != "TZ-2027-01" {
			t.Fatalf("expected TZ-2027-01, got %q %v", code, err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	// Verify ReadOnly UOW fails closed on NextBatch/NextBatchHost, plus nil receiver guards.
	_ = mgr.Within(scopedCtx(t, "t1"), uow.Options{Mode: uow.ReadOnly}, func(uctx context.Context) error {
		if _, err := st.NextBatch(uctx, "ord", "", 1); !errors.Is(err, sequence.ErrBoundary) {
			t.Fatalf("expected ErrBoundary in ReadOnly, got %v", err)
		}
		if _, err := st.NextBatchHost(uctx, "ord", "", 1); !errors.Is(err, sequence.ErrBoundary) {
			t.Fatalf("expected ErrBoundary in ReadOnly host, got %v", err)
		}
		return nil
	})
	var nilGen *sequence.CodeGenerator
	if err := nilGen.Define("a", "{seq}"); !errors.Is(err, sequence.ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := nilGen.NextBatch(context.Background(), "a", 1); !errors.Is(err, sequence.ErrInvalid) {
		t.Fatal(err)
	}
	if err := gen.Define("plain", "P-{seq}"); err != nil {
		t.Fatal(err)
	}
	_ = mgr.Within(scopedCtx(t, "t1"), uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(uctx context.Context) error {
		if code, err := gen.Next(uctx, "plain"); err != nil || code != "P-2" {
			t.Fatalf("plain=%q err=%v", code, err)
		}
		return nil
	})
	if _, err := gen.Next(scopedCtx(t, "t1"), "plain"); !errors.Is(err, sequence.ErrBoundary) {
		t.Fatalf("expected ErrBoundary, got %v", err)
	}
	if _, err := gen.NextBatch(scopedCtx(t, "t1"), "tz", 1); !errors.Is(err, sequence.ErrBoundary) {
		t.Fatalf("expected ErrBoundary, got %v", err)
	}
	if sequence.ErrBoundary.Error() != "SEQUENCE_UOW_REQUIRED" {
		t.Fatal("unexpected error text")
	}
}
