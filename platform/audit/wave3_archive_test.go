package audit_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io/fs"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/persistence/migration"
	"github.com/pangolin-framework/pangolin/persistence/sqlite"
	"github.com/pangolin-framework/pangolin/platform/audit"
)

func openWave3AuditManager(t *testing.T, hashChain bool, opts ...audit.ManagerOption) (*audit.Manager, *sql.DB, *time.Time) {
	t.Helper()
	res, err := sqlite.Open(sqlite.Config{Path: filepath.Join(t.TempDir(), "audit_w3.db"), MaxOpen: 1})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = res.Pool().Close() })

	d := res.Dialect()
	runner, err := migration.New(res.Pool(), d, migration.JoinFS(map[string]fs.FS{
		"audit":       audit.MigrationsFor(d.Engine),
		"audit-chain": audit.ChainMigrationsFor(d.Engine),
	}), 4900002, 5000000)
	if err != nil {
		t.Fatal(err)
	}
	if err := runner.Apply(context.Background(), []migration.ModuleMigrations{
		{Module: "audit", Directory: "audit"},
		{Module: "audit-chain", Directory: "audit-chain"},
	}); err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	mgr, err := audit.NewManager(res.Pool(), d, opts...)
	if err != nil {
		t.Fatal(err)
	}
	mgr.HashChainEnabled = hashChain
	mgr.SelfAuditDedup = time.Minute
	mgr.Clock = clock.Func(func() time.Time { return now })
	return mgr, res.Pool(), &now
}

func TestAuditPreviewArchiveBeforeAndVerifyChainArchivedFields(t *testing.T) {
	mgr, _, now := openWave3AuditManager(t, true)
	ctx := tenantCtx(t, "t1", "alice")
	sink := &memSink{}

	// Validation errors.
	if _, err := mgr.PreviewArchiveBefore(context.Background(), "", *now); !errors.Is(err, audit.ErrInvalid) {
		t.Fatalf("PreviewArchiveBefore empty tenant = %v, want ErrInvalid", err)
	}
	if _, err := (&audit.Manager{}).PreviewArchiveBefore(context.Background(), "t1", *now); !errors.Is(err, audit.ErrInvalid) {
		t.Fatalf("PreviewArchiveBefore nil DB = %v, want ErrInvalid", err)
	}

	// Write 5 events across 5 days.
	for i := 0; i < 5; i++ {
		if _, err := mgr.Record(ctx, audit.Record{Action: "doc.edit", Resource: "doc-" + string(rune('a'+i)), Result: "ok", Trace: "tr-w3"}); err != nil {
			t.Fatal(err)
		}
		*now = now.Add(24 * time.Hour)
	}

	// Before any archive: ArchivedThroughSeq == 0, ArchivedArchiveID == "".
	rep0, err := mgr.VerifyChain(ctx, "t1")
	if err != nil || !rep0.Valid || rep0.ArchivedThroughSeq != 0 || rep0.ArchivedArchiveID != "" || rep0.VerifiedCount != 5 {
		t.Fatalf("VerifyChain before archive = (%+v, %v)", rep0, err)
	}
	// VerifyArchiveChain with no archives yet & live starting at seq=1 succeeds and links to live!
	archRep0, err := mgr.VerifyArchiveChain(ctx, "t1", sink, nil)
	if err != nil || !archRep0.Valid || archRep0.ArchiveCount != 0 || !archRep0.LinkedToLive || archRep0.LiveFirstSeq != 1 {
		t.Fatalf("VerifyArchiveChain empty archives = (%+v, %v)", archRep0, err)
	}

	// Cutoff after 2nd record (day 2 12:00) -> preview MUST return 2 and NOT mutate DB!
	cutoff1 := time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)
	prev1, err := mgr.PreviewArchiveBefore(ctx, "t1", cutoff1)
	if err != nil || prev1 != 2 {
		t.Fatalf("PreviewArchiveBefore(cutoff1) = (%d, %v), want 2", prev1, err)
	}
	// Verify dry-run didn't delete anything.
	repCheck, err := mgr.VerifyChain(ctx, "t1")
	if err != nil || repCheck.VerifiedCount != 5 {
		t.Fatalf("PreviewArchiveBefore mutated records: (%+v, %v)", repCheck, err)
	}

	// Archive batch 1 (seqs 1..2; creates boundary at seq 6).
	res1, err := mgr.ArchiveBefore(ctx, "t1", cutoff1, sink)
	if err != nil || res1.ArchivedCount != 2 || res1.FirstSeq != 1 || res1.LastSeq != 2 {
		t.Fatalf("ArchiveBefore(1) = (%+v, %v)", res1, err)
	}
	rep1, err := mgr.VerifyChain(ctx, "t1")
	if err != nil || !rep1.Valid || rep1.ArchivedThroughSeq != 2 || rep1.ArchivedArchiveID != res1.ArchiveID || rep1.FirstSeq != 3 {
		t.Fatalf("VerifyChain after archive 1 = (%+v, %v)", rep1, err)
	}

	// Archive batch 2 (cutoff day 4 12:00 -> seqs 3..4; creates boundary at seq 7).
	cutoff2 := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)
	prev2, err := mgr.PreviewArchiveBefore(ctx, "t1", cutoff2)
	if err != nil || prev2 != 2 {
		t.Fatalf("PreviewArchiveBefore(cutoff2) = (%d, %v), want 2", prev2, err)
	}
	res2, err := mgr.ArchiveBefore(ctx, "t1", cutoff2, sink)
	if err != nil || res2.ArchivedCount != 2 || res2.FirstSeq != 3 || res2.LastSeq != 4 {
		t.Fatalf("ArchiveBefore(2) = (%+v, %v)", res2, err)
	}
	rep2, err := mgr.VerifyChain(ctx, "t1")
	if err != nil || !rep2.Valid || rep2.ArchivedThroughSeq != 4 || rep2.ArchivedArchiveID != res2.ArchiveID || rep2.FirstSeq != 5 {
		t.Fatalf("VerifyChain after archive 2 = (%+v, %v)", rep2, err)
	}

	// End-to-end VerifyArchiveChain (auto-discovered from DB receipts) verifies both archives + live seam!
	archRep, err := mgr.VerifyArchiveChain(ctx, "t1", sink, nil)
	if err != nil || !archRep.Valid || archRep.ArchiveCount != 2 || archRep.VerifiedCount != 4 || archRep.FirstSeq != 1 || archRep.LastSeq != 4 || !archRep.LinkedToLive || archRep.LiveFirstSeq != 5 {
		t.Fatalf("VerifyArchiveChain(auto) = (%+v, %v)", archRep, err)
	}

	// Purely offline VerifyArchiveChain (DB == nil, explicit archiveIDs) works without DB!
	offlineMgr := &audit.Manager{}
	offRep, err := offlineMgr.VerifyArchiveChain(context.Background(), "t1", sink, []string{res1.ArchiveID, res2.ArchiveID})
	if err != nil || !offRep.Valid || offRep.ArchiveCount != 2 || offRep.VerifiedCount != 4 || offRep.LinkedToLive {
		t.Fatalf("VerifyArchiveChain(offline) = (%+v, %v)", offRep, err)
	}

	// Non-hash-chain PreviewArchiveBefore uses COUNT(*) without deleting.
	plainMgr, _, plainNow := openWave3AuditManager(t, false)
	for i := 0; i < 3; i++ {
		if _, err := plainMgr.Record(ctx, audit.Record{Action: "plain.op", Resource: "r", Result: "ok", Trace: "tr-plain"}); err != nil {
			t.Fatal(err)
		}
		*plainNow = plainNow.Add(24 * time.Hour)
	}
	plainCnt, err := plainMgr.PreviewArchiveBefore(ctx, "t1", time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC))
	if err != nil || plainCnt != 2 {
		t.Fatalf("PreviewArchiveBefore(no-chain) = (%d, %v), want 2", plainCnt, err)
	}
}

func TestAuditVerifyArchiveChainTamperAndErrorPaths(t *testing.T) {
	mgr, db, now := openWave3AuditManager(t, true)
	ctx := tenantCtx(t, "t1", "alice")
	sink := &memSink{}

	// Validation errors.
	if _, err := mgr.VerifyArchiveChain(ctx, "", sink, nil); !errors.Is(err, audit.ErrInvalid) {
		t.Fatalf("empty tenant = %v, want ErrInvalid", err)
	}
	if _, err := mgr.VerifyArchiveChain(ctx, "t1", nil, nil); !errors.Is(err, audit.ErrInvalid) {
		t.Fatalf("nil sink = %v, want ErrInvalid", err)
	}
	if _, err := (&audit.Manager{}).VerifyArchiveChain(ctx, "t1", sink, nil); !errors.Is(err, audit.ErrInvalid) {
		t.Fatalf("nil DB + empty archiveIDs = %v, want ErrInvalid", err)
	}
	if _, err := (&audit.Manager{}).VerifyArchiveChain(ctx, "t1", sink, []string{"  "}); !errors.Is(err, audit.ErrInvalid) {
		t.Fatalf("blank archiveID = %v, want ErrInvalid", err)
	}

	// Create 4 events & archive into 2 bundles (1..2 and 3..3), leaving seq 4+ live.
	for i := 0; i < 4; i++ {
		if _, err := mgr.Record(ctx, audit.Record{Action: "a", Resource: "r", Result: "ok", Trace: "tr-t"}); err != nil {
			t.Fatal(err)
		}
		*now = now.Add(24 * time.Hour)
	}
	res1, err := mgr.ArchiveBefore(ctx, "t1", time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC), sink)
	if err != nil {
		t.Fatal(err)
	}
	res2, err := mgr.ArchiveBefore(ctx, "t1", time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC), sink)
	if err != nil {
		t.Fatal(err)
	}

	// 1. Live seam mismatch when passing only first archive (live starts at 4, archive 1 ends at 2).
	if rep, err := mgr.VerifyArchiveChain(ctx, "t1", sink, []string{res1.ArchiveID}); !errors.Is(err, audit.ErrTampered) || rep.Valid {
		t.Fatalf("partial archive seam mismatch = (%+v, %v), want ErrTampered", rep, err)
	}

	// 2. Sink read failure returns ErrArchiveVerifyFailed.
	if rep, err := mgr.VerifyArchiveChain(ctx, "t1", sink, []string{"nonexistent"}); !errors.Is(err, audit.ErrArchiveVerifyFailed) || rep.BrokenArchiveID != "nonexistent" {
		t.Fatalf("missing archive = (%+v, %v), want ErrArchiveVerifyFailed", rep, err)
	}

	// Helper to clone sink for isolated tamper tests.
	cloneSink := func() *memSink {
		cp := &memSink{data: make(map[string][]byte, len(sink.data))}
		for k, v := range sink.data {
			cp.data[k] = append([]byte(nil), v...)
		}
		return cp
	}

	// 3. SHA-256 mismatch against DB receipt -> ErrTampered.
	sDigest := cloneSink()
	sDigest.data[res1.ArchiveID] = append(sDigest.data[res1.ArchiveID], ' ')
	if rep, err := mgr.VerifyArchiveChain(ctx, "t1", sDigest, nil); !errors.Is(err, audit.ErrTampered) || !strings.Contains(rep.Reason, "sha256") {
		t.Fatalf("sha256 tamper = (%+v, %v), want ErrTampered", rep, err)
	}

	// Offline manager (no DB receipt SHA check) tests JSONL row-level integrity checks:
	off := &audit.Manager{}

	// 4. Malformed JSONL.
	sBadJSON := cloneSink()
	sBadJSON.data[res1.ArchiveID] = []byte("{not-json\n")
	if rep, err := off.VerifyArchiveChain(ctx, "t1", sBadJSON, []string{res1.ArchiveID}); !errors.Is(err, audit.ErrTampered) || !strings.Contains(rep.Reason, "malformed") {
		t.Fatalf("malformed jsonl = (%+v, %v)", rep, err)
	}

	// 5. Empty archive bundle.
	sEmpty := cloneSink()
	sEmpty.data[res1.ArchiveID] = []byte("")
	if rep, err := off.VerifyArchiveChain(ctx, "t1", sEmpty, []string{res1.ArchiveID}); !errors.Is(err, audit.ErrTampered) || !strings.Contains(rep.Reason, "empty") {
		t.Fatalf("empty archive = (%+v, %v)", rep, err)
	}

	// Parse archive 1 rows for targeted field tampering.
	rawLines := bytes.Split(bytes.TrimSpace(sink.data[res1.ArchiveID]), []byte("\n"))
	var rec0, rec1 audit.StoredRecord
	_ = json.Unmarshal(rawLines[0], &rec0)
	_ = json.Unmarshal(rawLines[1], &rec1)
	encodeRows := func(recs ...audit.StoredRecord) []byte {
		var b bytes.Buffer
		e := json.NewEncoder(&b)
		for _, r := range recs {
			_ = e.Encode(r)
		}
		return b.Bytes()
	}

	// 6. Tenant ID mismatch.
	badTenant := rec0
	badTenant.TenantID = "t2"
	sTenant := &memSink{data: map[string][]byte{"a": encodeRows(badTenant)}}
	if rep, err := off.VerifyArchiveChain(ctx, "t1", sTenant, []string{"a"}); !errors.Is(err, audit.ErrTampered) || !strings.Contains(rep.Reason, "tenant_id") {
		t.Fatalf("tenant mismatch = (%+v, %v)", rep, err)
	}

	// 7. Sequence gap (starting at archive 2 without archive 1).
	if rep, err := off.VerifyArchiveChain(ctx, "t1", sink, []string{res2.ArchiveID}); !errors.Is(err, audit.ErrTampered) || !strings.Contains(rep.Reason, "sequence gap") {
		t.Fatalf("seq gap = (%+v, %v)", rep, err)
	}

	// 8. prev_hash mismatch.
	badPrev := rec0
	badPrev.PrevHash = "WRONG_GENESIS"
	sPrev := &memSink{data: map[string][]byte{"a": encodeRows(badPrev)}}
	if rep, err := off.VerifyArchiveChain(ctx, "t1", sPrev, []string{"a"}); !errors.Is(err, audit.ErrTampered) || !strings.Contains(rep.Reason, "prev_hash") {
		t.Fatalf("prev_hash mismatch = (%+v, %v)", rep, err)
	}

	// 9. entry_hash tamper (modified Action).
	badBody := rec1
	badBody.Action = "forged.action"
	sBody := &memSink{data: map[string][]byte{"a": encodeRows(rec0, badBody)}}
	if rep, err := off.VerifyArchiveChain(ctx, "t1", sBody, []string{"a"}); !errors.Is(err, audit.ErrTampered) || !strings.Contains(rep.Reason, "entry_hash") {
		t.Fatalf("entry_hash tamper = (%+v, %v)", rep, err)
	}

	// 10. Receipt bounds mismatch (valid JSONL & matching sha256, but receipt record_count altered in DB).
	sum1 := sha256.Sum256(sink.data[res1.ArchiveID])
	_ = hex.EncodeToString(sum1[:])
	if _, err := db.ExecContext(ctx, "UPDATE pangolin_audit_archives SET record_count = 999 WHERE id = ?", res1.ArchiveID); err != nil {
		t.Fatal(err)
	}
	if rep, err := mgr.VerifyArchiveChain(ctx, "t1", sink, nil); !errors.Is(err, audit.ErrTampered) || !strings.Contains(rep.Reason, "bounds mismatch") {
		t.Fatalf("receipt bounds mismatch = (%+v, %v)", rep, err)
	}

	// 11. Deleted archive receipts while live links start > 1 -> ErrTampered!
	if _, err := db.ExecContext(ctx, "DELETE FROM pangolin_audit_archives WHERE tenant_id = ?", "t1"); err != nil {
		t.Fatal(err)
	}
	if rep, err := mgr.VerifyArchiveChain(ctx, "t1", sink, nil); !errors.Is(err, audit.ErrTampered) || !strings.Contains(rep.Reason, "without preceding archive") {
		t.Fatalf("missing archive receipts with live seq > 1 = (%+v, %v)", rep, err)
	}
}
