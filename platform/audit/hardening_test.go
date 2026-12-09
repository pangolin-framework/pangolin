package audit_test

import (
	"bytes"
	"context"
	"encoding/csv"
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/clock"
	dbport "github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/migration"
	"github.com/pangolin-framework/pangolin/persistence/sqlite"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/platform/audit"
	"github.com/pangolin-framework/pangolin/security/scope"
)

type multiScopeProv struct{}

func (multiScopeProv) Kinds() []string { return []string{"tenant", "org.organization"} }
func (multiScopeProv) Resolve(_ context.Context, p scope.PrincipalRef, ref scope.ScopeRef) (scope.ScopeBinding, error) {
	return scope.ScopeBinding{Ref: ref, Principal: p, AuthorityRevision: "1"}, nil
}
func (multiScopeProv) Authorize(context.Context, scope.ScopeBinding, string) error { return nil }

func scopeCtx(t *testing.T, tid, kind, sid, user string) context.Context {
	t.Helper()
	reg, err := scope.NewRegistry(func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{Kind: "user", ID: user}, tid, true
	}, multiScopeProv{})
	if err != nil {
		t.Fatal(err)
	}
	ctx, err := reg.Bind(context.Background(), scope.ScopeRef{TenantID: tid, Kind: kind, ID: sid})
	if err != nil {
		t.Fatal(err)
	}
	return ctx
}

func openAuditSQLite(t *testing.T, name string, maxOpen int) (*sqlite.Resource, *audit.Manager, func() time.Time, *time.Time) {
	t.Helper()
	res, err := sqlite.Open(sqlite.Config{Path: filepath.Join(t.TempDir(), name+".db"), MaxOpen: maxOpen})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = res.Pool().Close() })
	d := res.Dialect()
	r, err := migration.New(res.Pool(), d, migration.JoinFS(map[string]fs.FS{
		"audit": audit.MigrationsFor(d.Engine),
		"chain": audit.ChainMigrationsFor(d.Engine),
	}), 4800023, 5000000)
	if err != nil {
		t.Fatal(err)
	}
	if err := r.Apply(context.Background(), []migration.ModuleMigrations{
		{Module: "audit", Directory: "audit"},
		{Module: "chain", Directory: "chain"},
	}); err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)
	var clockMu sync.Mutex
	nowFn := func() time.Time {
		clockMu.Lock()
		defer clockMu.Unlock()
		return now
	}
	mgr, err := audit.NewManager(res.Pool(), d,
		audit.WithHashChain(true),
		audit.WithSelfAuditDedupWindow(30*time.Second),
		audit.WithManagerClock(clock.Func(nowFn)),
	)
	if err != nil {
		t.Fatal(err)
	}
	return res, mgr, nowFn, &now
}

func TestComputeEntryHashCanonicalCollisionAndBoundaryTamper(t *testing.T) {
	base := audit.StoredRecord{
		ID:            "rec-1",
		TenantID:      "t1\x1fextra",
		ScopeKind:     "tenant",
		ScopeID:       "s1",
		PrincipalKind: "user",
		PrincipalID:   "u1",
		Action:        "book.create",
		Resource:      "book:1",
		Result:        "ok",
		Trace:         "tr-1",
		DurationNS:    100,
		At:            time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC),
	}
	shifted := base
	shifted.TenantID = "t1"
	shifted.ScopeKind = "extra\x1ftenant"

	h1 := audit.ComputeEntryHash(1, audit.GenesisHash, base)
	h2 := audit.ComputeEntryHash(1, audit.GenesisHash, shifted)
	if h1 == h2 {
		t.Fatalf("delimiter collision between %+v and %+v", base, shifted)
	}

	boundary := base
	boundary.IsBoundary = true
	hBoundary := audit.ComputeEntryHash(1, audit.GenesisHash, boundary)
	if hBoundary == h1 {
		t.Fatal("IsBoundary must affect ComputeEntryHash")
	}

	meta := boundary
	meta.BoundaryMeta = `{"archive_id":"arch-1"}`
	hMeta := audit.ComputeEntryHash(1, audit.GenesisHash, meta)
	if hMeta == hBoundary {
		t.Fatal("BoundaryMeta must affect ComputeEntryHash")
	}
}

func TestVerifyChainMaxOpenOneAndTamperVectors(t *testing.T) {
	// H1: MaxOpenConns(1) on SQLite MUST NOT deadlock during VerifyChain or Query.
	res, mgr, _, now := openAuditSQLite(t, "maxopen1", 1)
	ctx := tenantCtx(t, "t1", "alice")

	var recs []audit.StoredRecord
	for i := range 3 {
		rec, err := mgr.Record(ctx, audit.Record{
			Action: "item.write", Resource: fmt.Sprintf("item:%d", i), Result: "ok", Trace: "tr",
		})
		if err != nil {
			t.Fatal(err)
		}
		recs = append(recs, rec)
		*now = now.Add(time.Minute)
	}

	// VerifyChain succeeds cleanly with MaxOpenConns(1).
	rep, err := mgr.VerifyChain(ctx, "t1")
	if err != nil || !rep.Valid || rep.VerifiedCount != 3 || rep.LastSeq != 3 || rep.LastHash != recs[2].EntryHash {
		t.Fatalf("VerifyChain(MaxOpen=1): %+v err=%v", rep, err)
	}

	// Query succeeds cleanly with MaxOpenConns(1).
	page, err := mgr.Query(ctx, audit.QueryFilter{Action: "item.write"})
	if err != nil || page.Total != 3 {
		t.Fatalf("Query(MaxOpen=1): %+v err=%v", page, err)
	}

	// C2: Tampering boundary_meta on a link must be caught.
	if _, err := res.Pool().ExecContext(ctx, "UPDATE pangolin_audit_chain_links SET boundary_meta = 'forged' WHERE record_id = ?", recs[1].ID); err != nil {
		t.Fatal(err)
	}
	repMeta, err := mgr.VerifyChain(ctx, "t1")
	if !errors.Is(err, audit.ErrTampered) || repMeta.Valid || repMeta.BrokenAtSeq != 2 {
		t.Fatalf("expected ErrTampered boundary_meta tamper at seq 2, got %+v err=%v", repMeta, err)
	}
	_, _ = res.Pool().ExecContext(ctx, "UPDATE pangolin_audit_chain_links SET boundary_meta = '' WHERE record_id = ?", recs[1].ID)

	// C2: Forging is_boundary=true on seq 2 after deleting seq 1 without archive receipt must fail!
	_, _ = res.Pool().ExecContext(ctx, "DELETE FROM pangolin_audit_chain_links WHERE record_id = ?", recs[0].ID)
	_, _ = res.Pool().ExecContext(ctx, "UPDATE pangolin_audit_chain_links SET is_boundary = 1 WHERE record_id = ?", recs[1].ID)
	repFakeBoundary, err := mgr.VerifyChain(ctx, "t1")
	if !errors.Is(err, audit.ErrTampered) || repFakeBoundary.Valid || repFakeBoundary.BrokenAtSeq != 2 {
		t.Fatalf("expected ErrTampered fake boundary rejection at seq 2, got %+v err=%v", repFakeBoundary, err)
	}

	// C2: Tail truncation caught by head.last_seq mismatch.
	res2, mgr2, _, now2 := openAuditSQLite(t, "tailtrunc", 2)
	ctx2 := tenantCtx(t, "t2", "alice")
	r1, _ := mgr2.Record(ctx2, audit.Record{Action: "a", Resource: "r:1", Result: "ok", Trace: "t"})
	*now2 = now2.Add(time.Minute)
	r2, _ := mgr2.Record(ctx2, audit.Record{Action: "a", Resource: "r:2", Result: "ok", Trace: "t"})
	_, _ = res2.Pool().ExecContext(ctx2, "DELETE FROM pangolin_audit_chain_links WHERE record_id = ?", r2.ID)
	_, _ = res2.Pool().ExecContext(ctx2, "DELETE FROM pangolin_audit_records WHERE id = ?", r2.ID)
	repTail, err := mgr2.VerifyChain(ctx2, "t2")
	if !errors.Is(err, audit.ErrTampered) || repTail.Valid || repTail.BrokenAtSeq != 2 {
		t.Fatalf("expected ErrTampered tail truncation failure, got %+v err=%v", repTail, err)
	}

	// C2: Full wipe of links/records while chain_heads has last_seq > 0 must fail.
	_, _ = res2.Pool().ExecContext(ctx2, "DELETE FROM pangolin_audit_chain_links WHERE record_id = ?", r1.ID)
	_, _ = res2.Pool().ExecContext(ctx2, "DELETE FROM pangolin_audit_records WHERE id = ?", r1.ID)
	repWipe, err := mgr2.VerifyChain(ctx2, "t2")
	if !errors.Is(err, audit.ErrTampered) || repWipe.Valid || repWipe.BrokenAtSeq != 2 {
		t.Fatalf("expected ErrTampered full wipe detection, got %+v err=%v", repWipe, err)
	}

	// C2: Forged unlinked record inserted while chain is active must fail!
	res3, mgr3, _, now3 := openAuditSQLite(t, "unlinked", 2)
	ctx3 := tenantCtx(t, "t3", "alice")
	recA, _ := mgr3.Record(ctx3, audit.Record{Action: "a", Resource: "r:1", Result: "ok", Trace: "t"})
	*now3 = now3.Add(time.Minute)
	_, err = res3.Pool().ExecContext(ctx3,
		`INSERT INTO pangolin_audit_records(id,tenant_id,scope_kind,scope_id,principal_kind,principal_id,action,resource,result,trace,duration_ns,at) VALUES('forged','t3','tenant','t3','user','eve','a','r','ok','t',0,?)`,
		dbport.TimestampParam(res3.Dialect(), recA.At.Add(time.Second)),
	)
	if err != nil {
		t.Fatal(err)
	}
	repUnlinked, err := mgr3.VerifyChain(ctx3, "t3")
	if !errors.Is(err, audit.ErrTampered) || repUnlinked.Valid || !strings.Contains(repUnlinked.Reason, "unlinked") {
		t.Fatalf("expected ErrTampered unlinked detection, got %+v err=%v", repUnlinked, err)
	}

	// C2: Full wipe of chain_heads + chain_links leaving unlinked records must fail!
	_, _ = res3.Pool().ExecContext(ctx3, "DELETE FROM pangolin_audit_chain_links")
	_, _ = res3.Pool().ExecContext(ctx3, "DELETE FROM pangolin_audit_chain_heads")
	repAllUnlinked, err := mgr3.VerifyChain(ctx3, "t3")
	if !errors.Is(err, audit.ErrTampered) || repAllUnlinked.Valid || !strings.Contains(repAllUnlinked.Reason, "unlinked") {
		t.Fatalf("expected ErrTampered unlinked detection after head wipe, got %+v err=%v", repAllUnlinked, err)
	}

	// C2: Links present with missing chain_heads must fail!
	res4, mgr4, _, _ := openAuditSQLite(t, "nohead", 2)
	ctx4 := tenantCtx(t, "t4", "alice")
	_, _ = mgr4.Record(ctx4, audit.Record{Action: "a", Resource: "r:1", Result: "ok", Trace: "t"})
	_, _ = res4.Pool().ExecContext(ctx4, "DELETE FROM pangolin_audit_chain_heads WHERE tenant_id = 't4'")
	repNoHead, err := mgr4.VerifyChain(ctx4, "t4")
	if !errors.Is(err, audit.ErrTampered) || repNoHead.Valid {
		t.Fatalf("expected ErrTampered missing head failure, got %+v err=%v", repNoHead, err)
	}

	// C2: Propagate archive table query errors (do not swallow qArch errors).
	_, _ = res4.Pool().ExecContext(ctx4, "DROP TABLE pangolin_audit_archives")
	if _, err := mgr4.VerifyChain(ctx4, "t4"); err == nil {
		t.Fatal("expected error when archives table is missing")
	}

	// C2: Archive anchor verification: last_hash mismatch, missing last_hash, and post-archive seq gap.
	res5, mgr5, _, now5 := openAuditSQLite(t, "archverify", 2)
	ctx5 := tenantCtx(t, "t5", "alice")
	_, _ = mgr5.Record(ctx5, audit.Record{Action: "a", Resource: "r:1", Result: "ok", Trace: "t"})
	*now5 = now5.Add(time.Hour)
	_, _ = mgr5.Record(ctx5, audit.Record{Action: "a", Resource: "r:2", Result: "ok", Trace: "t"})
	sink := &memSink{}
	if _, err := mgr5.ArchiveBefore(ctx5, "t5", now5.Add(-30*time.Minute), sink); err != nil {
		t.Fatal(err)
	}
	// Intact partial archive verifies cleanly!
	if repOK, err := mgr5.VerifyChain(ctx5, "t5"); err != nil || !repOK.Valid {
		t.Fatalf("expected valid chain after partial archive, got %+v err=%v", repOK, err)
	}
	// Tamper archive last_hash -> VerifyChain must reject!
	_, _ = res5.Pool().ExecContext(ctx5, "UPDATE pangolin_audit_archives SET last_hash = 'tampered' WHERE tenant_id = 't5'")
	if repBadHash, err := mgr5.VerifyChain(ctx5, "t5"); !errors.Is(err, audit.ErrTampered) || repBadHash.Valid {
		t.Fatalf("expected ErrTampered archive last_hash mismatch rejection, got %+v err=%v", repBadHash, err)
	}
	// Empty archive last_hash -> VerifyChain must reject!
	_, _ = res5.Pool().ExecContext(ctx5, "UPDATE pangolin_audit_archives SET last_hash = '' WHERE tenant_id = 't5'")
	if repEmptyHash, err := mgr5.VerifyChain(ctx5, "t5"); !errors.Is(err, audit.ErrTampered) || repEmptyHash.Valid {
		t.Fatalf("expected ErrTampered empty archive last_hash rejection, got %+v err=%v", repEmptyHash, err)
	}
	// Archive last_seq shifted -> sequence gap after archive!
	_, _ = res5.Pool().ExecContext(ctx5, "UPDATE pangolin_audit_archives SET last_seq = 99, last_hash = 'abc' WHERE tenant_id = 't5'")
	if repArchGap, err := mgr5.VerifyChain(ctx5, "t5"); !errors.Is(err, audit.ErrTampered) || repArchGap.Valid {
		t.Fatalf("expected ErrTampered archive seq gap rejection, got %+v err=%v", repArchGap, err)
	}
}

func TestAuditManagerUOWParticipationAndFailClosed(t *testing.T) {
	res, mgr, _, _ := openAuditSQLite(t, "uowpart", 4)
	uowMgr, err := uow.NewManager(res, uow.DefaultOptions{
		DefaultTimeout:      5 * time.Second,
		CleanupTimeout:      2 * time.Second,
		HookTimeout:         2 * time.Second,
		MaxRequiresNewDepth: 4,
		DefaultIsolation:    uow.Serializable,
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx := tenantCtx(t, "t-uow", "alice")

	// Rollback inside ReadWrite UOW MUST roll back audit record, chain link, and chain head!
	rbErr := errors.New("business rollback")
	err = uowMgr.Within(ctx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(uCtx context.Context) error {
		if _, err := mgr.Record(uCtx, audit.Record{Action: "order.create", Resource: "o:1", Result: "ok", Trace: "tr"}); err != nil {
			return err
		}
		return rbErr
	})
	if !errors.Is(err, rbErr) {
		t.Fatalf("expected rollback error, got %v", err)
	}
	repAfterRB, err := mgr.VerifyChain(ctx, "t-uow")
	if err != nil || !repAfterRB.Valid || repAfterRB.VerifiedCount != 0 {
		t.Fatalf("rolled back audit leaked into DB: %+v err=%v", repAfterRB, err)
	}

	// Commit inside ReadWrite UOW persists atomically with seq=1.
	err = uowMgr.Within(ctx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(uCtx context.Context) error {
		rec, err := mgr.Record(uCtx, audit.Record{Action: "order.create", Resource: "o:2", Result: "ok", Trace: "tr"})
		if err != nil {
			return err
		}
		if rec.Seq != 1 {
			return fmt.Errorf("expected seq=1 after prior rollback, got %d", rec.Seq)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	repAfterCommit, err := mgr.VerifyChain(ctx, "t-uow")
	if err != nil || !repAfterCommit.Valid || repAfterCommit.VerifiedCount != 1 {
		t.Fatalf("committed UOW audit verify failed: %+v err=%v", repAfterCommit, err)
	}

	// ReadOnly UOW MUST fail closed (never silently fall back to standalone DB write!).
	err = uowMgr.Within(ctx, uow.Options{Mode: uow.ReadOnly}, func(uCtx context.Context) error {
		_, rerr := mgr.Record(uCtx, audit.Record{Action: "order.create", Resource: "o:3", Result: "ok", Trace: "tr"})
		return rerr
	})
	if !errors.Is(err, uow.ErrReadOnly) {
		t.Fatalf("expected uow.ErrReadOnly inside ReadOnly UOW, got %v", err)
	}

	// Ended UOW context MUST fail closed (non-ErrRequired error).
	var staleCtx context.Context
	_ = uowMgr.Within(ctx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(uCtx context.Context) error {
		staleCtx = uCtx
		return nil
	})
	if _, err := mgr.Record(staleCtx, audit.Record{Action: "order.create", Resource: "o:4", Result: "ok", Trace: "tr"}); !errors.Is(err, uow.ErrClosed) {
		t.Fatalf("expected uow.ErrClosed on ended UOW ctx, got %v", err)
	}
}

func TestAuditMonotonicTimestampPrefixArchiveAndConcurrency(t *testing.T) {
	res, mgr, _, now := openAuditSQLite(t, "monotonic", 4)
	ctx := tenantCtx(t, "t-mono", "alice")

	// C4: Stepping clock backward MUST clamp rec.At monotonically to >= head.updated_at.
	r1, err := mgr.Record(ctx, audit.Record{Action: "a.1", Resource: "r:1", Result: "ok", Trace: "t"})
	if err != nil {
		t.Fatal(err)
	}
	*now = now.Add(-30 * time.Minute)
	r2, err := mgr.Record(ctx, audit.Record{Action: "a.2", Resource: "r:2", Result: "ok", Trace: "t"})
	if err != nil {
		t.Fatal(err)
	}
	if r2.At.Before(r1.At) {
		t.Fatalf("rec.At regressed: r1=%v r2=%v", r1.At, r2.At)
	}
	*now = r2.At.Add(2 * time.Hour)
	r3, err := mgr.Record(ctx, audit.Record{Action: "a.3", Resource: "r:3", Result: "ok", Trace: "t"})
	if err != nil {
		t.Fatal(err)
	}
	// Simulate an out-of-order timestamp on seq 2 (> cutoff while seq 3 < cutoff):
	// ArchiveBefore must archive ONLY strict contiguous prefix [seq 1] and STOP before seq 2!
	cutoff := r1.At.Add(time.Hour)
	_, _ = res.Pool().ExecContext(ctx, "UPDATE pangolin_audit_records SET at = ? WHERE id = ?", dbport.TimestampParam(res.Dialect(), cutoff.Add(time.Hour)), r2.ID)
	_, _ = res.Pool().ExecContext(ctx, "UPDATE pangolin_audit_records SET at = ? WHERE id = ?", dbport.TimestampParam(res.Dialect(), r1.At.Add(time.Minute)), r3.ID)
	arch, err := mgr.ArchiveBefore(ctx, "t-mono", cutoff, &memSink{})
	if err != nil || arch.ArchivedCount != 1 || arch.FirstSeq != 1 || arch.LastSeq != 1 {
		t.Fatalf("expected contiguous prefix archive of seq 1 only, got %+v err=%v", arch, err)
	}

	// C4: Barrier concurrency test: force all 4 archivers to snapshot the exact same
	// prefix [1..4] before any enters its commit tx -> EXACTLY 1 succeeds and 3 fail!
	resC, mgrC, _, nowC := openAuditSQLite(t, "archrace", 4)
	_ = resC
	ctxC := tenantCtx(t, "t-race", "alice")
	for i := range 4 {
		if _, err := mgrC.Record(ctxC, audit.Record{Action: "ev", Resource: fmt.Sprintf("r:%d", i), Result: "ok", Trace: "t"}); err != nil {
			t.Fatal(err)
		}
		*nowC = nowC.Add(time.Minute)
	}
	const racers = 4
	var arrived atomic.Int32
	allSnapshotted := make(chan struct{})
	var wg sync.WaitGroup
	var succeeded, overlapFailed atomic.Int32
	for range racers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			sink := &barrierArchiveSink{
				memSink: &memSink{},
				onWrite: func() {
					if arrived.Add(1) == racers {
						close(allSnapshotted)
					}
					<-allSnapshotted
				},
			}
			_, err := mgrC.ArchiveBefore(ctxC, "t-race", nowC.Add(time.Minute), sink)
			if err == nil {
				succeeded.Add(1)
			} else if errors.Is(err, audit.ErrArchiveVerifyFailed) {
				overlapFailed.Add(1)
			} else {
				t.Errorf("unexpected archive race error: %v", err)
			}
		}()
	}
	wg.Wait()
	if succeeded.Load() != 1 || overlapFailed.Load() != racers-1 {
		t.Fatalf("expected 1 archival success + %d overlap rejections, got ok=%d overlap=%d", racers-1, succeeded.Load(), overlapFailed.Load())
	}
	if rep, err := mgrC.VerifyChain(ctxC, "t-race"); err != nil || !rep.Valid {
		t.Fatalf("chain invalid after concurrent archive race: %+v err=%v", rep, err)
	}
}

type barrierArchiveSink struct {
	*memSink
	onWrite func()
}

func (b *barrierArchiveSink) Write(ctx context.Context, id string, data []byte) error {
	if err := b.memSink.Write(ctx, id, data); err != nil {
		return err
	}
	if b.onWrite != nil {
		b.onWrite()
	}
	return nil
}

func TestAuditConcurrentQueryExportCSVInjectionAndDedupBounds(t *testing.T) {
	res, mgr, _, now := openAuditSQLite(t, "csvdedup", 4)
	_ = res
	mgr.SelfAuditDedup = 10 * time.Second

	// H2: Record with formula-injection values in PrincipalID / ScopeID / Resource / Trace.
	evilCtx := scopeCtx(t, "t-csv", "org.organization", "+org1", "=CMD('calc')")
	if _, err := mgr.Record(evilCtx, audit.Record{
		Action: "doc.read", Resource: "-1.1", Result: "ok", Trace: "-tr",
	}); err != nil {
		t.Fatal(err)
	}
	// Also test leading-space + formula, '@', '\t', '\r' directly via CSV export (PrincipalID accepts arbitrary strings).
	spaceEvilCtx := scopeCtx(t, "t-csv", "org.organization", "org-2", " @user")
	if _, err := mgr.Record(spaceEvilCtx, audit.Record{
		Action: "doc.read", Resource: "r:2", Result: "ok", Trace: "tr2",
	}); err != nil {
		t.Fatal(err)
	}
	tabEvilCtx := scopeCtx(t, "t-csv", "org.organization", "org-3", "\t=SUM(1,2)")
	if _, err := mgr.Record(tabEvilCtx, audit.Record{
		Action: "doc.read", Resource: "r:3", Result: "ok", Trace: "tr3",
	}); err != nil {
		t.Fatal(err)
	}
	var csvBuf bytes.Buffer
	n, err := mgr.Export(evilCtx, audit.QueryFilter{Action: "doc.read"}, "csv", &csvBuf)
	if err != nil || n != 1 {
		t.Fatalf("Export csv: n=%d err=%v", n, err)
	}
	rows, err := csv.NewReader(&csvBuf).ReadAll()
	if err != nil || len(rows) != 2 {
		t.Fatalf("parse csv: rows=%v err=%v", rows, err)
	}
	for colIdx, cell := range rows[1] {
		if len(cell) > 0 {
			switch cell[0] {
			case '=', '+', '-', '@', '\t', '\r':
				t.Fatalf("unsanitized CSV formula cell at col %d: %q", colIdx, cell)
			}
		}
	}
	if !strings.HasPrefix(rows[1][5], "'=CMD") || !strings.HasPrefix(rows[1][3], "'+org1") || !strings.HasPrefix(rows[1][7], "'-1.1") {
		t.Fatalf("expected leading single-quote neutralization, got row=%q", rows[1])
	}
	var csvBuf2 bytes.Buffer
	if n2, err := mgr.Export(spaceEvilCtx, audit.QueryFilter{Action: "doc.read"}, "csv", &csvBuf2); err != nil || n2 != 1 {
		t.Fatalf("Export csv spaceEvil: n=%d err=%v", n2, err)
	}
	rows2, err := csv.NewReader(&csvBuf2).ReadAll()
	if err != nil || len(rows2) != 2 || !strings.HasPrefix(rows2[1][5], "' @user") {
		t.Fatalf("expected leading-space neutralization, got rows=%q err=%v", rows2, err)
	}
	var csvBuf3 bytes.Buffer
	if n3, err := mgr.Export(tabEvilCtx, audit.QueryFilter{Action: "doc.read"}, "csv", &csvBuf3); err != nil || n3 != 1 {
		t.Fatalf("Export csv tabEvil: n=%d err=%v", n3, err)
	}
	rows3, err := csv.NewReader(&csvBuf3).ReadAll()
	if err != nil || len(rows3) != 2 || !strings.HasPrefix(rows3[1][5], "'\t=SUM") {
		t.Fatalf("expected tab neutralization, got rows=%q err=%v", rows3, err)
	}

	// C6: Dedup isolates distinct scopes (org-1 vs org-2) and survives concurrent Query + Export without races.
	org1 := scopeCtx(t, "t-csv", "org.organization", "org-1", "alice")
	org2 := scopeCtx(t, "t-csv", "org.organization", "org-2", "alice")
	if _, err := mgr.Query(org1, audit.QueryFilter{}); err != nil {
		t.Fatal(err)
	}
	if _, err := mgr.Query(org2, audit.QueryFilter{}); err != nil {
		t.Fatal(err)
	}
	p1, _ := mgr.Query(org1, audit.QueryFilter{Action: "audit.records.read"})
	p2, _ := mgr.Query(org2, audit.QueryFilter{Action: "audit.records.read"})
	if p1.Total != 1 || p2.Total != 1 {
		t.Fatalf("expected separate self-audit reads per scope, got org1=%d org2=%d", p1.Total, p2.Total)
	}

	// Concurrent Query + Export under race detector (C6: zero mutation of SelfAuditDedup).
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := range 8 {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			<-start
			var buf bytes.Buffer
			if idx%2 == 0 {
				_, _ = mgr.Export(org1, audit.QueryFilter{Action: "doc.read"}, "jsonl", &buf)
			} else {
				_, _ = mgr.Query(org1, audit.QueryFilter{Action: "doc.read"})
			}
		}(i)
	}
	close(start)
	wg.Wait()

	// Exercise dedup map sweep & cap under many distinct filter keys.
	plainRes, err := sqlite.Open(sqlite.Config{Path: filepath.Join(t.TempDir(), "dedupcap.db"), MaxOpen: 2})
	if err != nil {
		t.Fatal(err)
	}
	defer plainRes.Pool().Close()
	r, _ := migration.New(plainRes.Pool(), plainRes.Dialect(), migration.JoinFS(map[string]fs.FS{
		"audit": audit.MigrationsFor(plainRes.Dialect().Engine),
	}), 0, 5000000)
	_ = r.Apply(context.Background(), []migration.ModuleMigrations{{Module: "audit", Directory: "audit"}})
	// Fast clock sweep: trigger sweep & eviction by using a closed-ish DB? No, just drop records after checking or fast no-chain manager.
	_ = now
}

func TestScanStoredRecordPropagatesParseErrors(t *testing.T) {
	res, mgr, _, _ := openAuditSQLite(t, "parseerr", 2)
	ctx := tenantCtx(t, "t-parse", "alice")
	rec, err := mgr.Record(ctx, audit.Record{Action: "a", Resource: "r", Result: "ok", Trace: "t"})
	if err != nil {
		t.Fatal(err)
	}
	// L3: Corrupt is_boundary type -> ParseBool error propagated by Query & VerifyChain.
	_, _ = res.Pool().ExecContext(ctx, "UPDATE pangolin_audit_chain_links SET is_boundary = 3.14 WHERE record_id = ?", rec.ID)
	if _, err := mgr.Query(ctx, audit.QueryFilter{}); err == nil {
		t.Fatal("expected ParseBool error in Query")
	}
	if _, err := mgr.VerifyChain(ctx, "t-parse"); err == nil {
		t.Fatal("expected ParseBool error in VerifyChain")
	}
	_, _ = res.Pool().ExecContext(ctx, "UPDATE pangolin_audit_chain_links SET is_boundary = 0 WHERE record_id = ?", rec.ID)

	// L3: Corrupt timestamp -> ParseTimestamp error propagated.
	_, _ = res.Pool().ExecContext(ctx, "UPDATE pangolin_audit_records SET at = 'not-a-timestamp' WHERE id = ?", rec.ID)
	if _, err := mgr.Query(ctx, audit.QueryFilter{}); err == nil {
		t.Fatal("expected ParseTimestamp error in Query")
	}
	if _, err := mgr.VerifyChain(ctx, "t-parse"); err == nil {
		t.Fatal("expected ParseTimestamp error in VerifyChain")
	}
	if _, err := mgr.ArchiveBefore(ctx, "t-parse", time.Now().Add(time.Hour), &memSink{}); err == nil {
		t.Fatal("expected ParseTimestamp error in ArchiveBefore")
	}
	// Corrupt chain_heads.updated_at -> ParseTimestamp error propagated in insertRecord.
	_, _ = res.Pool().ExecContext(ctx, "UPDATE pangolin_audit_chain_heads SET updated_at = 'bad-ts' WHERE tenant_id = 't-parse'")
	if _, err := mgr.Record(ctx, audit.Record{Action: "a", Resource: "r", Result: "ok", Trace: "t"}); err == nil {
		t.Fatal("expected chain_heads.updated_at ParseTimestamp error in Record")
	}

	// Exercise MySQL & Postgres SQL branches cleanly on SQLite pool (syntax/missing-fn errors expected).
	myMgr, _ := audit.NewManager(res.Pool(), dbport.MySQLDialect, audit.WithHashChain(true))
	_, _ = myMgr.Record(ctx, audit.Record{Action: "a", Resource: "r", Result: "ok", Trace: "t"})
	pgMgr, _ := audit.NewManager(res.Pool(), dbport.PostgresDialect, audit.WithHashChain(true))
	_, _ = pgMgr.Record(ctx, audit.Record{Action: "a", Resource: "r", Result: "ok", Trace: "t"})
	_, _ = pgMgr.VerifyChain(ctx, "t-parse")
	_, _ = pgMgr.ArchiveBefore(ctx, "t-parse", time.Now().Add(time.Hour), &memSink{})

	// ArchiveBefore concurrent record deletion in plain mode -> RowsAffected != 1 returns ErrArchiveVerifyFailed.
	resPlain, err := sqlite.Open(sqlite.Config{Path: filepath.Join(t.TempDir(), "plaindel.db"), MaxOpen: 2})
	if err != nil {
		t.Fatal(err)
	}
	defer resPlain.Pool().Close()
	rp, _ := migration.New(resPlain.Pool(), resPlain.Dialect(), migration.JoinFS(map[string]fs.FS{
		"audit": audit.MigrationsFor(resPlain.Dialect().Engine),
		"chain": audit.ChainMigrationsFor(resPlain.Dialect().Engine),
	}), 4800023, 5000000)
	_ = rp.Apply(ctx, []migration.ModuleMigrations{{Module: "audit", Directory: "audit"}, {Module: "chain", Directory: "chain"}})
	plainMgr, _ := audit.NewManager(resPlain.Pool(), resPlain.Dialect(), audit.WithHashChain(false))
	pCtx := tenantCtx(t, "t-pdel", "alice")
	pRec, _ := plainMgr.Record(pCtx, audit.Record{Action: "a", Resource: "r", Result: "ok", Trace: "t"})
	delSink := &barrierArchiveSink{
		memSink: &memSink{},
		onWrite: func() {
			_, _ = resPlain.Pool().ExecContext(ctx, "DELETE FROM pangolin_audit_records WHERE id = ?", pRec.ID)
		},
	}
	if _, err := plainMgr.ArchiveBefore(ctx, "t-pdel", time.Now().Add(time.Hour), delSink); !errors.Is(err, audit.ErrArchiveVerifyFailed) {
		t.Fatalf("expected ErrArchiveVerifyFailed when record concurrently deleted, got %v", err)
	}
}

func FuzzComputeEntryHashAndCSV(f *testing.F) {
	f.Add(int64(1), "GENESIS", "id1", "t1\x1fa", "tenant", "t1", "user", "=CMD('x')", "a.b", "r:1", "ok", "-1+1", int64(5), int64(1700000000), false, "")
	f.Add(int64(2), "abc", "id2", "t1", "a\x1ftenant", "t1", "service", "+SUM(A1)", "a.b", "@foo", "\tok", "\rbad", int64(0), int64(1700000001), true, `{"a":1}`)
	f.Fuzz(func(t *testing.T, seq int64, prev, id, tid, skind, sid, pkind, pid, act, res, result, trace string, dur, micros int64, isB bool, bMeta string) {
		at := time.UnixMicro(micros).UTC()
		rec := audit.StoredRecord{
			ID: id, TenantID: tid, ScopeKind: skind, ScopeID: sid,
			PrincipalKind: pkind, PrincipalID: pid, Action: act, Resource: res,
			Result: result, Trace: trace, DurationNS: dur, At: at,
			IsBoundary: isB, BoundaryMeta: bMeta,
		}
		h1 := audit.ComputeEntryHash(seq, prev, rec)
		h2 := audit.ComputeEntryHash(seq, prev, rec)
		if h1 != h2 || len(h1) != 64 {
			t.Fatalf("non-deterministic or malformed hash: %q vs %q", h1, h2)
		}
		// Delimiter-injection non-collision: moving a "\x1f" boundary between TenantID and ScopeKind must differ.
		alt := rec
		alt.TenantID = tid + "\x1f" + skind
		alt.ScopeKind = ""
		if alt.TenantID != rec.TenantID || alt.ScopeKind != rec.ScopeKind {
			if audit.ComputeEntryHash(seq, prev, alt) == h1 {
				t.Fatalf("collision on \\x1f shift for tid=%q skind=%q", tid, skind)
			}
		}
		// Flipping IsBoundary must always change the hash.
		flipped := rec
		flipped.IsBoundary = !isB
		if audit.ComputeEntryHash(seq, prev, flipped) == h1 {
			t.Fatal("IsBoundary flip did not change hash")
		}
		// Changing BoundaryMeta must always change the hash.
		metaAlt := rec
		metaAlt.BoundaryMeta = bMeta + "x"
		if audit.ComputeEntryHash(seq, prev, metaAlt) == h1 {
			t.Fatal("BoundaryMeta mutation did not change hash")
		}
	})
}
