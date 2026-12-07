package audit_test

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"path/filepath"
	"testing"
	"time"

	dbport "github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/migration"
	"github.com/pangolin-framework/pangolin/persistence/sqlite"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/platform/audit"
	"github.com/pangolin-framework/pangolin/security/scope"
)

type failingWriter struct{}

func (failingWriter) Write([]byte) (int, error) { return 0, errors.New("write boom") }

type failingSink struct {
	writeErr error
	readErr  error
	readData []byte
}

func (f failingSink) Write(context.Context, string, []byte) error { return f.writeErr }
func (f failingSink) Read(context.Context, string) ([]byte, error) {
	if f.readErr != nil {
		return nil, f.readErr
	}
	return f.readData, nil
}

func TestAuditChainAndPlainCoverageEdges(t *testing.T) {
	if err := audit.RegisterPermissions(nil); !errors.Is(err, audit.ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := audit.NewManager(nil, dbport.Dialect{Engine: dbport.EngineSQLite}); !errors.Is(err, audit.ErrInvalid) {
		t.Fatal(err)
	}
	rec := audit.NewRecorder(dbport.Dialect{Engine: dbport.EngineSQLite})
	if rec.Dialect.Engine != dbport.EngineSQLite {
		t.Fatal("NewRecorder dialect")
	}
	for _, eng := range []dbport.Engine{dbport.EnginePostgres, dbport.EngineMySQL, dbport.EngineSQLite} {
		if entries, err := fs.ReadDir(audit.ChainMigrationsFor(eng), "."); err != nil || len(entries) != 3 {
			t.Fatalf("ChainMigrationsFor(%s): %v %v", eng, entries, err)
		}
		wantBase := 1
		if eng == dbport.EngineMySQL {
			wantBase = 2
		}
		if entries, err := fs.ReadDir(audit.MigrationsFor(eng), "."); err != nil || len(entries) != wantBase {
			t.Fatalf("MigrationsFor(%s): %v %v", eng, entries, err)
		}
	}

	// Open SQLite DB with both base & chain migrations.
	res, _ := sqlite.Open(sqlite.Config{Path: filepath.Join(t.TempDir(), "acov.db"), MaxOpen: 2})
	defer res.Pool().Close()
	d := res.Dialect()
	r, _ := migration.New(res.Pool(), d, migration.JoinFS(map[string]fs.FS{
		"audit": audit.MigrationsFor(d.Engine),
		"chain": audit.ChainMigrationsFor(d.Engine),
	}), 4700004, 5000000)
	ctx := context.Background()
	_ = r.Apply(ctx, []migration.ModuleMigrations{{Module: "audit", Directory: "audit"}, {Module: "chain", Directory: "chain"}})

	// 1. Non-chained Manager (HashChainEnabled == false) exercises plain Query/Export/Archive paths.
	plainMgr, _ := audit.NewManager(res.Pool(), d, audit.WithHashChain(false), audit.WithSelfAuditDedupWindow(0))
	tCtx := tenantCtx(t, "t-plain", "bob")
	if _, err := plainMgr.Record(ctx, audit.Record{Action: "a", Resource: "r", Result: "ok", Trace: "t"}); !errors.Is(err, scope.ErrDenied) {
		t.Fatal(err)
	}
	if _, err := plainMgr.Record(tCtx, audit.Record{}); !errors.Is(err, audit.ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := plainMgr.Record(tCtx, audit.Record{Action: "act.1", Resource: "res.1", Result: "ok", Trace: "tr"}); err != nil {
		t.Fatal(err)
	}
	from := time.Now().UTC().Add(-time.Hour)
	to := time.Now().UTC().Add(time.Hour)
	page, err := plainMgr.Query(tCtx, audit.QueryFilter{
		Action: "act.1", Resource: "res.1", Result: "ok", PrincipalID: "bob",
		From: &from, To: &to, Limit: 999,
	})
	if err != nil || page.Limit != 500 || len(page.Records) != 1 {
		t.Fatalf("plain Query: %+v %v", page, err)
	}
	var jbuf bytes.Buffer
	if n, err := plainMgr.Export(tCtx, audit.QueryFilter{}, "jsonl", &jbuf); err != nil || n == 0 {
		t.Fatalf("plain Export jsonl: %d %v", n, err)
	}
	if _, err := plainMgr.Export(tCtx, audit.QueryFilter{}, "bad", &jbuf); !errors.Is(err, audit.ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := plainMgr.Export(ctx, audit.QueryFilter{}, "jsonl", &jbuf); !errors.Is(err, scope.ErrDenied) {
		t.Fatal(err)
	}
	if _, err := plainMgr.Query(nil, audit.QueryFilter{}); !errors.Is(err, audit.ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := plainMgr.Query(ctx, audit.QueryFilter{}); !errors.Is(err, scope.ErrDenied) {
		t.Fatal(err)
	}

	// Plain archival (empty batch + real batch + write error + read error).
	if res0, err := plainMgr.ArchiveBefore(ctx, "t-plain", time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC), &memSink{}); err != nil || res0.ArchivedCount != 0 {
		t.Fatalf("empty archive: %+v %v", res0, err)
	}
	if _, err := plainMgr.ArchiveBefore(ctx, "", to, &memSink{}); !errors.Is(err, audit.ErrInvalid) {
		t.Fatal(err)
	}
	boom := errors.New("sink boom")
	if _, err := plainMgr.ArchiveBefore(ctx, "t-plain", to, failingSink{writeErr: boom}); !errors.Is(err, boom) {
		t.Fatal(err)
	}
	if _, err := plainMgr.ArchiveBefore(ctx, "t-plain", to, failingSink{readErr: boom}); !errors.Is(err, audit.ErrArchiveVerifyFailed) {
		t.Fatal(err)
	}
	if arch, err := plainMgr.ArchiveBefore(ctx, "t-plain", to, &memSink{}); err != nil || arch.ArchivedCount == 0 {
		t.Fatalf("plain archive: %+v %v", arch, err)
	}

	// 2. Chained Manager VerifyChain failure modes: sequence gap & prev_hash mismatch!
	chainMgr, _ := audit.NewManager(res.Pool(), d, audit.WithHashChain(true))
	cCtx := tenantCtx(t, "t-gap", "alice")
	r1, _ := chainMgr.Record(cCtx, audit.Record{Action: "a1", Resource: "r1", Result: "ok", Trace: "t1"})
	r2, _ := chainMgr.Record(cCtx, audit.Record{Action: "a2", Resource: "r2", Result: "ok", Trace: "t2"})
	_, _ = r1, r2
	// Corrupt prev_hash on seq 2.
	_, _ = res.Pool().ExecContext(ctx, "UPDATE pangolin_audit_chain_links SET prev_hash = 'bad' WHERE tenant_id = 't-gap' AND seq = 2")
	repPrev, err := chainMgr.VerifyChain(ctx, "t-gap")
	if !errors.Is(err, audit.ErrTampered) || repPrev.Valid || repPrev.BrokenAtSeq != 2 {
		t.Fatalf("expected ErrTampered prev_hash mismatch at seq 2, got %+v %v", repPrev, err)
	}
	// Delete seq 1 -> sequence gap at seq 2.
	_, _ = res.Pool().ExecContext(ctx, "DELETE FROM pangolin_audit_chain_links WHERE tenant_id = 't-gap' AND seq = 1")
	repGap, err := chainMgr.VerifyChain(ctx, "t-gap")
	if !errors.Is(err, audit.ErrTampered) || repGap.Valid || repGap.BrokenAtSeq != 2 {
		t.Fatalf("expected ErrTampered seq gap at seq 2, got %+v %v", repGap, err)
	}
	if _, err := chainMgr.VerifyChain(ctx, ""); !errors.Is(err, audit.ErrInvalid) {
		t.Fatal(err)
	}

	// Closed DB errors across Record, Query, VerifyChain, ArchiveBefore + Postgres/MySQL boolFalseLiteral branches.
	pgMgr, _ := audit.NewManager(res.Pool(), dbport.Dialect{Engine: dbport.EnginePostgres}, audit.WithHashChain(true))
	_, _ = pgMgr.Query(cCtx, audit.QueryFilter{})
	myMgr, _ := audit.NewManager(res.Pool(), dbport.Dialect{Engine: dbport.EngineMySQL}, audit.WithHashChain(true))
	_, _ = myMgr.Query(cCtx, audit.QueryFilter{})

	// Export write failure paths (csv & jsonl).
	if _, err := plainMgr.Export(tCtx, audit.QueryFilter{}, "jsonl", failingWriter{}); err == nil {
		t.Fatal("expected jsonl write error")
	}
	if _, err := chainMgr.Export(cCtx, audit.QueryFilter{}, "csv", failingWriter{}); err == nil {
		t.Fatal("expected csv write error")
	}

	// Recorder.Record direct paths: invalid, unbound, no DB executor, and inside UOW tx.
	if err := rec.Record(ctx, audit.Record{}); !errors.Is(err, audit.ErrInvalid) {
		t.Fatal(err)
	}
	if err := rec.Record(ctx, audit.Record{Action: "a", Resource: "r", Result: "ok", Trace: "t"}); !errors.Is(err, scope.ErrDenied) {
		t.Fatal(err)
	}
	if err := rec.Record(cCtx, audit.Record{Action: "a", Resource: "r", Result: "ok", Trace: "t"}); err == nil {
		t.Fatal("expected missing DB executor error")
	}
	mgrUOW, err := uow.NewManager(res, uow.DefaultOptions{
		DefaultTimeout:      5 * time.Second,
		CleanupTimeout:      2 * time.Second,
		HookTimeout:         2 * time.Second,
		MaxRequiresNewDepth: 4,
		DefaultIsolation:    uow.Serializable,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := mgrUOW.Within(cCtx, uow.Options{Mode: uow.ReadWrite}, func(uCtx context.Context) error {
		return rec.Record(uCtx, audit.Record{Action: "uow.act", Resource: "res", Result: "ok", Trace: "tr"})
	}); err != nil {
		t.Fatalf("Recorder.Record in UOW: %v", err)
	}

	// SecurityLog validation & identity fallback.
	if _, err := audit.NewSecurityLog(nil); !errors.Is(err, audit.ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := audit.NewSecurityLog(&bytes.Buffer{}, nil); !errors.Is(err, audit.ErrInvalid) {
		t.Fatal(err)
	}
	var secBuf bytes.Buffer
	secLog, err := audit.NewSecurityLog(&secBuf, func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{Kind: "user", ID: "u-sec"}, "t-sec", true
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := secLog.Write(nil, audit.Record{Action: "a", Resource: "r", Result: "ok", Trace: "t"}); !errors.Is(err, audit.ErrInvalid) {
		t.Fatal(err)
	}
	if err := secLog.Write(ctx, audit.Record{Action: "login.deny", Resource: "auth", Result: "denied", Trace: "t1"}); err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(secBuf.Bytes(), []byte(`"u-sec"`)) {
		t.Fatalf("expected fallback principal in security log: %s", secBuf.String())
	}

	_ = res.Pool().Close()
	if _, err := chainMgr.Record(cCtx, audit.Record{Action: "a", Resource: "r", Result: "ok", Trace: "t"}); err == nil {
		t.Fatal("expected error")
	}
	if _, err := chainMgr.Query(cCtx, audit.QueryFilter{}); err == nil {
		t.Fatal("expected error")
	}
	if _, err := chainMgr.VerifyChain(ctx, "t-gap"); err == nil {
		t.Fatal("expected error")
	}
	if _, err := chainMgr.ArchiveBefore(ctx, "t-gap", to, &memSink{}); err == nil {
		t.Fatal("expected error")
	}
}
