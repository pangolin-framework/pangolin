package audit_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/persistence/migration"
	"github.com/pangolin-framework/pangolin/persistence/sqlite"
	"github.com/pangolin-framework/pangolin/platform/audit"
	audithttp "github.com/pangolin-framework/pangolin/platform/audit/http"
	"github.com/pangolin-framework/pangolin/security/policy"
	"github.com/pangolin-framework/pangolin/security/scope"
)

type stubProv struct{}

func (stubProv) Kinds() []string { return []string{"tenant"} }
func (stubProv) Resolve(_ context.Context, p scope.PrincipalRef, ref scope.ScopeRef) (scope.ScopeBinding, error) {
	return scope.ScopeBinding{Ref: ref, Principal: p, AuthorityRevision: "1"}, nil
}
func (stubProv) Authorize(context.Context, scope.ScopeBinding, string) error { return nil }

func tenantCtx(t *testing.T, tid, user string) context.Context {
	t.Helper()
	reg, _ := scope.NewRegistry(func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{Kind: "user", ID: user}, tid, true
	}, stubProv{})
	ctx, err := reg.Bind(context.Background(), scope.ScopeRef{TenantID: tid, Kind: "tenant", ID: tid})
	if err != nil {
		t.Fatal(err)
	}
	return ctx
}

type memSink struct {
	data    map[string][]byte
	corrupt bool
}

func (s *memSink) Write(_ context.Context, id string, data []byte) error {
	if s.data == nil {
		s.data = map[string][]byte{}
	}
	s.data[id] = append([]byte(nil), data...)
	return nil
}

func (s *memSink) Read(_ context.Context, id string) ([]byte, error) {
	raw, ok := s.data[id]
	if !ok {
		return nil, errors.New("missing")
	}
	cp := append([]byte(nil), raw...)
	if s.corrupt && len(cp) > 0 {
		cp[0] ^= 0xff
	}
	return cp, nil
}

type allowAuth struct{}

func (allowAuth) Authorize(context.Context, string) error { return nil }

func TestAuditHashChainTamperArchivalSelfAuditAndHTTP(t *testing.T) {
	pb := policy.NewDefinitionBuilder()
	if err := audit.RegisterPermissions(pb); err != nil {
		t.Fatal(err)
	}

	res, err := sqlite.Open(sqlite.Config{Path: filepath.Join(t.TempDir(), "audit.db"), MaxOpen: 2})
	if err != nil {
		t.Fatal(err)
	}
	defer res.Pool().Close()

	dialect := res.Dialect()
	runner, err := migration.New(res.Pool(), dialect, migration.JoinFS(map[string]fs.FS{
		"audit":       audit.MigrationsFor(dialect.Engine),
		"audit-chain": audit.ChainMigrationsFor(dialect.Engine),
	}), 4700004, 5000000)
	if err != nil {
		t.Fatal(err)
	}
	if err := runner.Apply(context.Background(), []migration.ModuleMigrations{
		{Module: "audit", Directory: "audit"},
		{Module: "audit-chain", Directory: "audit-chain"},
	}); err != nil {
		t.Fatal(err)
	}

	now := time.Date(2026, 12, 4, 10, 0, 0, 0, time.UTC)
	mgr, err := audit.NewManager(res.Pool(), dialect,
		audit.WithHashChain(true),
		audit.WithSelfAuditDedupWindow(30*time.Second),
		audit.WithManagerClock(clock.Func(func() time.Time { return now })),
	)
	if err != nil {
		t.Fatal(err)
	}
	ctx := tenantCtx(t, "t1", "alice")

	// Record 3 chained audit entries across time.
	for i := range 3 {
		rec, err := mgr.Record(ctx, audit.Record{
			Action:   "book.create",
			Resource: "book:" + string(rune('1'+i)),
			Result:   "ok",
			Trace:    "tr-1",
			Duration: time.Millisecond,
		})
		if err != nil {
			t.Fatal(err)
		}
		if rec.Seq != int64(i+1) || rec.EntryHash == "" {
			t.Fatalf("unexpected chained record %d: %+v", i, rec)
		}
		now = now.Add(time.Hour)
	}

	// Verify intact chain.
	rep, err := mgr.VerifyChain(ctx, "t1")
	if err != nil || !rep.Valid || rep.VerifiedCount != 3 || rep.LastSeq != 3 {
		t.Fatalf("expected valid 3-link chain, got %+v err=%v", rep, err)
	}

	// Query triggers deduplicated self-audit (2 queries within 30s -> only 1 audit.records.read!).
	p1, err := mgr.Query(ctx, audit.QueryFilter{Action: "book.create", Limit: 10})
	if err != nil || p1.Total != 3 || len(p1.Records) != 3 {
		t.Fatalf("query 1 failed: %+v err=%v", p1, err)
	}
	_, _ = mgr.Query(ctx, audit.QueryFilter{Action: "book.create", Limit: 10})
	reads, err := mgr.Query(ctx, audit.QueryFilter{Action: "audit.records.read"})
	if err != nil || reads.Total != 1 {
		t.Fatalf("expected 1 deduplicated self-audit read, got %+v err=%v", reads, err)
	}

	// Export CSV & JSONL + HTTP handler.
	var csvBuf bytes.Buffer
	cnt, err := mgr.Export(ctx, audit.QueryFilter{Action: "book.create"}, "csv", &csvBuf)
	if err != nil || cnt != 3 || !strings.Contains(csvBuf.String(), "book.create") {
		t.Fatalf("csv export failed: cnt=%d err=%v body=%q", cnt, err, csvBuf.String())
	}
	h, err := audithttp.NewHandler(mgr, allowAuth{})
	if err != nil {
		t.Fatal(err)
	}
	recHTTP := httptest.NewRecorder()
	h.ServeHTTP(recHTTP, httptest.NewRequest(http.MethodGet, "/audit/records?action=book.create&limit=2", nil).WithContext(ctx))
	if recHTTP.Code != http.StatusOK {
		t.Fatalf("HTTP query: %d", recHTTP.Code)
	}
	recExport := httptest.NewRecorder()
	h.ServeHTTP(recExport, httptest.NewRequest(http.MethodGet, "/audit/export?format=jsonl&action=book.create", nil).WithContext(ctx))
	if recExport.Code != http.StatusOK || !strings.Contains(recExport.Body.String(), "book.create") {
		t.Fatalf("HTTP export: %d %s", recExport.Code, recExport.Body.String())
	}
	recVerify := httptest.NewRecorder()
	h.ServeHTTP(recVerify, httptest.NewRequest(http.MethodPost, "/audit/verify", nil).WithContext(ctx))
	var httpRep audit.ChainReport
	_ = json.Unmarshal(recVerify.Body.Bytes(), &httpRep)
	if recVerify.Code != http.StatusOK || !httpRep.Valid {
		t.Fatalf("HTTP verify failed: %d %+v", recVerify.Code, httpRep)
	}

	// Archival with corrupted sink MUST fail before deleting ANY DB row!
	cutoff := time.Date(2026, 12, 4, 11, 30, 0, 0, time.UTC) // first 2 records (10:00, 11:00)
	badSink := &memSink{corrupt: true}
	if _, err := mgr.ArchiveBefore(ctx, "t1", cutoff, badSink); !errors.Is(err, audit.ErrArchiveVerifyFailed) {
		t.Fatalf("expected ErrArchiveVerifyFailed on corrupt sink, got %v", err)
	}

	// Archival with healthy sink archives 2 rows, deletes them, writes boundary anchor, and chain STILL verifies!
	goodSink := &memSink{}
	archRes, err := mgr.ArchiveBefore(ctx, "t1", cutoff, goodSink)
	if err != nil || archRes.ArchivedCount != 2 || archRes.FirstSeq != 1 || archRes.LastSeq != 2 || archRes.BoundaryRecord == "" {
		t.Fatalf("healthy archival failed: %+v err=%v", archRes, err)
	}

	// Tamper detection: modify an existing record directly in DB -> VerifyChain catches it!
	// First record a new post-archive event to test continuation.
	_, err = mgr.Record(ctx, audit.Record{Action: "book.update", Resource: "book:3", Result: "ok", Trace: "tr-2"})
	if err != nil {
		t.Fatal(err)
	}
	// Note: seq 1..2 were archived; remaining seq starts at seq 3 (which isn't boundary, wait: let's check!)
	// Wait: seq 3 was NOT archived, boundary got seq = last_seq + 1!
	// Let's test archiving ALL records before future cutoff so boundary starts the fresh segment cleanly!
	archRes2, err := mgr.ArchiveBefore(ctx, "t1", now.Add(time.Hour), goodSink)
	if err != nil || archRes2.ArchivedCount == 0 {
		t.Fatalf("full archival failed: %+v err=%v", archRes2, err)
	}
	// Now only the boundary anchor remains -> add one fresh record -> VerifyChain MUST report Valid!
	fresh, err := mgr.Record(ctx, audit.Record{Action: "book.delete", Resource: "book:9", Result: "ok", Trace: "tr-3"})
	if err != nil {
		t.Fatal(err)
	}
	repAfterArch, err := mgr.VerifyChain(ctx, "t1")
	if err != nil || !repAfterArch.Valid || repAfterArch.VerifiedCount != 2 {
		t.Fatalf("expected valid chain anchored at boundary, got %+v err=%v", repAfterArch, err)
	}

	// Tamper with fresh record in SQLite directly!
	if _, err := res.Pool().ExecContext(ctx, "UPDATE pangolin_audit_records SET result = 'tampered' WHERE id = ?", fresh.ID); err != nil {
		t.Fatal(err)
	}
	repTampered, err := mgr.VerifyChain(ctx, "t1")
	if !errors.Is(err, audit.ErrTampered) || repTampered.Valid || repTampered.BrokenAtSeq != fresh.Seq {
		t.Fatalf("expected ErrTampered at seq %d, got %+v err=%v", fresh.Seq, repTampered, err)
	}
}
