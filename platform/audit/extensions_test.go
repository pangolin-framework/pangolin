package audit_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/csv"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"math"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/domain"
	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/persistence/migration"
	"github.com/pangolin-framework/pangolin/persistence/sqlite"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/platform/audit"
)

func openV060AuditSQLite(t *testing.T, name string, opts ...audit.ManagerOption) (*sqlite.Resource, *audit.Manager) {
	t.Helper()
	res, err := sqlite.Open(sqlite.Config{Path: filepath.Join(t.TempDir(), name+".db"), MaxOpen: 2})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = res.Pool().Close() })
	d := res.Dialect()
	r, err := migration.New(res.Pool(), d, migration.JoinFS(map[string]fs.FS{
		"audit": audit.MigrationsFor(d.Engine),
		"chain": audit.ChainMigrationsFor(d.Engine),
	}), 4900002, 5000000)
	if err != nil {
		t.Fatal(err)
	}
	if err := r.Apply(context.Background(), []migration.ModuleMigrations{
		{Module: "audit", Directory: "audit"},
		{Module: "chain", Directory: "chain"},
	}); err != nil {
		t.Fatal(err)
	}
	mgr, err := audit.NewManager(res.Pool(), d, opts...)
	if err != nil {
		t.Fatal(err)
	}
	return res, mgr
}

// TestAuditExtraPropertiesSensitiveKeyGuardAndTamper exercises:
//   - domain.ExtraProperties + domain.ExtensionManager defaults & schema validation
//   - WithEnricher + WithIndexedProperties + WithWriteHook (commit & atomic rollback)
//   - Fail-closed Sensitive-Key Guard (nested keys, Bearer values, custom sensitive keys)
//   - WithExtraRedactor mode
//   - Tampering extra_properties in DB detected by VerifyChain (ErrTampered)
//   - CSV export with WithCSVExtraColumns sanitized against formula injection
func TestAuditExtraPropertiesSensitiveKeyGuardAndTamper(t *testing.T) {
	now := time.Date(2026, 12, 7, 10, 0, 0, 0, time.UTC)
	extMgr := domain.NewExtensionManager()
	if err := extMgr.Register(audit.ExtensionEntityType, domain.PropertyDefinition{
		Name:    "source",
		Type:    domain.PropString,
		Enum:    []string{"claim", "manual", "api"},
		Default: "api",
	}); err != nil {
		t.Fatal(err)
	}
	if err := extMgr.Register(audit.ExtensionEntityType, domain.PropertyDefinition{
		Name: "credential_id",
		Type: domain.PropString,
	}); err != nil {
		t.Fatal(err)
	}

	var hookFail bool
	var sidecarCount int
	res, mgr := openV060AuditSQLite(t, "ext_guard",
		audit.WithHashChain(true),
		audit.WithManagerClock(clock.Func(func() time.Time { return now })),
		audit.WithExtensionManager(extMgr),
		audit.WithIndexedProperties("credential_id", "source", "role"),
		audit.WithSensitiveKeys("tax_id"),
		audit.WithCSVExtraColumns("credential_id", "role", "source"),
		audit.WithEnricher(func(ctx context.Context, r *audit.Record) error {
			if !r.Extra.Has("enriched") {
				r.Extra.Set("enriched", true)
			}
			return nil
		}),
		audit.WithWriteHook(func(ctx context.Context, exec audit.WriteExecutor, rec audit.StoredRecord) error {
			if hookFail {
				return errors.New("sidecar failure")
			}
			sidecarCount++
			return nil
		}),
	)

	ctx := tenantCtx(t, "t1", "alice")

	// 1. Valid record with credential_id (explicitly allowed!) + nested detail + ExtensionManager default ("source":"api").
	rec1, err := mgr.Record(ctx, audit.Record{
		Action: "role.changed", Resource: "user:bob", Result: "ok", Trace: "tr-1",
		Extra: domain.NewExtraProperties(map[string]any{
			"credential_id": "pk_01",
			"role":          "=ADMIN",
			"actor_id":      "alice",
			"source":        "claim",
			"nested":        map[string]any{"reason": "onboarding", "attempt": 1},
		}),
	})
	if err != nil {
		t.Fatalf("Record valid Extra: %v", err)
	}
	if s, ok := rec1.Extra.GetString("credential_id"); !ok || s != "pk_01" {
		t.Fatalf("missing credential_id in Extra: %+v", rec1.Extra.Map())
	}
	if b, ok := rec1.Extra.GetBool("enriched"); !ok || !b {
		t.Fatalf("enricher did not run: %+v", rec1.Extra.Map())
	}
	if sidecarCount != 1 {
		t.Fatalf("sidecarCount = %d, want 1", sidecarCount)
	}

	// 2. WriteHook error atomically rolls back audit record, chain link, and record_attributes!
	hookFail = true
	if _, err := mgr.Record(ctx, audit.Record{
		Action: "role.changed", Resource: "user:carol", Result: "ok", Trace: "tr-rb",
		Extra: domain.NewExtraProperties(map[string]any{"credential_id": "pk_rb"}),
	}); err == nil {
		t.Fatal("expected WriteHook error")
	}
	hookFail = false
	var attrCount int
	if err := res.Pool().QueryRowContext(ctx, "SELECT COUNT(*) FROM pangolin_audit_record_attributes WHERE attr_value = 'pk_rb'").Scan(&attrCount); err != nil || attrCount != 0 {
		t.Fatalf("rolled-back record leaked attributes: count=%d err=%v", attrCount, err)
	}

	// 3. ExtensionManager validation rejects invalid enum value.
	if _, err := mgr.Record(ctx, audit.Record{
		Action: "role.changed", Resource: "user:x", Result: "ok", Trace: "tr-bad-enum",
		Extra: domain.NewExtraProperties(map[string]any{"source": "bogus"}),
	}); !errors.Is(err, audit.ErrInvalid) {
		t.Fatalf("invalid enum err = %v, want ErrInvalid", err)
	}

	// 4. Sensitive-key guard fails closed on top-level, nested, custom, and Bearer values.
	for _, badExtra := range []map[string]any{
		{"password": "pw"},
		{"access_token": "tok"},
		{"nested": map[string]any{"private_key": "pem"}},
		{"nested": []any{map[string]any{"api_key": "k"}}},
		{"tax_id": "123"},
		{"note": "Bearer eyJabc"},
	} {
		if _, err := mgr.Record(ctx, audit.Record{
			Action: "sec.test", Resource: "r:1", Result: "ok", Trace: "tr-sec",
			Extra: domain.NewExtraProperties(badExtra),
		}); !errors.Is(err, audit.ErrSensitiveExtraKey) {
			t.Fatalf("badExtra %v err = %v, want ErrSensitiveExtraKey", badExtra, err)
		}
	}

	// 5. SecurityLog and Recorder also enforce sensitive-key guard on Extra!
	var secBuf bytes.Buffer
	secLog, _ := audit.NewSecurityLog(&secBuf)
	if err := secLog.Write(ctx, audit.Record{
		Action: "sec.deny", Resource: "r:1", Result: "denied", Trace: "tr-s",
		Extra: domain.NewExtraProperties(map[string]any{"secret": "nope"}),
	}); !errors.Is(err, audit.ErrSensitiveExtraKey) {
		t.Fatalf("SecurityLog sensitive Extra err = %v", err)
	}
	if err := secLog.Write(ctx, audit.Record{
		Action: "sec.deny", Resource: "r:1", Result: "denied", Trace: "tr-s2",
		Extra: domain.NewExtraProperties(map[string]any{"credential_id": "pk_01"}),
	}); err != nil || !strings.Contains(secBuf.String(), "pk_01") {
		t.Fatalf("SecurityLog valid Extra: err=%v out=%s", err, secBuf.String())
	}

	// 6. Recorder inside writable UOW writes Extra cleanly (and rejects sensitive Extra!).
	uowMgr, err := uow.NewManager(res, uow.DefaultOptions{
		DefaultTimeout:      time.Second,
		CleanupTimeout:      time.Second,
		HookTimeout:         time.Second,
		MaxRequiresNewDepth: 2,
		DefaultIsolation:    uow.Serializable,
	})
	if err != nil {
		t.Fatal(err)
	}
	rec := audit.NewRecorder(res.Dialect())
	if err := uowMgr.Within(ctx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
		if err := rec.Record(work, audit.Record{
			Action: "uow.bad", Resource: "r:uow", Result: "ok", Trace: "tr-uow",
			Extra: domain.NewExtraProperties(map[string]any{"password": "pw"}),
		}); !errors.Is(err, audit.ErrSensitiveExtraKey) {
			return fmt.Errorf("expected ErrSensitiveExtraKey, got %v", err)
		}
		return rec.Record(work, audit.Record{
			Action: "uow.extra", Resource: "r:uow", Result: "ok", Trace: "tr-uow",
			Extra: domain.NewExtraProperties(map[string]any{"credential_id": "pk_uow"}),
		})
	}); err != nil {
		t.Fatalf("Recorder.Record with Extra: %v", err)
	}
	// Manager.Record also participates in an active UOW with Extra + indexed attributes + WriteHook.
	if err := uowMgr.Within(ctx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
		_, err := mgr.Record(work, audit.Record{
			Action: "uow.mgr", Resource: "r:mgr", Result: "ok", Trace: "tr-mgr",
			Extra: domain.NewExtraProperties(map[string]any{"credential_id": "pk_mgr"}),
		})
		return err
	}); err != nil {
		t.Fatalf("Manager.Record in UOW: %v", err)
	}

	// 7. CSV export includes extra columns AND neutralizes "=ADMIN" formula injection!
	var csvBuf bytes.Buffer
	n, _, err := mgr.ExportWithCursor(ctx, audit.QueryFilter{Action: "role.changed"}, "csv", &csvBuf)
	if err != nil || n != 1 {
		t.Fatalf("ExportWithCursor csv = (%d, %v)", n, err)
	}
	rows, err := csv.NewReader(&csvBuf).ReadAll()
	if err != nil || len(rows) != 2 || rows[0][14] != "credential_id" || rows[1][15] != "'=ADMIN" {
		t.Fatalf("unexpected CSV with extra columns: rows=%v err=%v", rows, err)
	}

	// 8. VerifyChain detects extra_properties DB tampering!
	// Delete the unchained Recorder row first so VerifyChain checks chained row tampering cleanly.
	_, _ = res.Pool().ExecContext(ctx, "DELETE FROM pangolin_audit_records WHERE action = 'uow.extra'")
	repOK, err := mgr.VerifyChain(ctx, "t1")
	if err != nil || !repOK.Valid {
		t.Fatalf("VerifyChain before tamper = (%+v, %v)", repOK, err)
	}
	_, _ = res.Pool().ExecContext(ctx, `UPDATE pangolin_audit_records SET extra_properties = '{"role":"superadmin"}' WHERE id = ?`, rec1.ID)
	repBad, err := mgr.VerifyChain(ctx, "t1")
	if !errors.Is(err, audit.ErrTampered) || repBad.Valid || repBad.BrokenAtSeq != 1 {
		t.Fatalf("VerifyChain after extra_properties tamper = (%+v, %v), want ErrTampered at seq 1", repBad, err)
	}

	// 9. ExtraRedactor & MaxExtraBytes & MaxDepth checks.
	_, redMgr := openV060AuditSQLite(t, "ext_redact",
		audit.WithHashChain(true),
		audit.WithMaxExtraBytes(64),
		audit.WithExtraRedactor(func(key string, val any) (any, bool) {
			if key == "drop_secret" {
				return nil, false
			}
			return "[REDACTED]", true
		}),
	)
	redRec, err := redMgr.Record(ctx, audit.Record{
		Action: "redact.test", Resource: "r:1", Result: "ok", Trace: "tr-r",
		Extra: domain.NewExtraProperties(map[string]any{
			"password":    "hunter2",
			"drop_secret": "gone",
			"note":        "Bearer tok",
			"safe":        "ok",
		}),
	})
	if err != nil {
		t.Fatalf("Record with redactor: %v", err)
	}
	if v, _ := redRec.Extra.GetString("password"); v != "[REDACTED]" || redRec.Extra.Has("drop_secret") {
		t.Fatalf("unexpected redacted Extra: %+v", redRec.Extra.Map())
	}
	if _, err := redMgr.Record(ctx, audit.Record{
		Action: "big.test", Resource: "r:1", Result: "ok", Trace: "tr-big",
		Extra: domain.NewExtraProperties(map[string]any{"blob": strings.Repeat("a", 128)}),
	}); !errors.Is(err, audit.ErrExtraTooLarge) {
		t.Fatalf("oversized Extra err = %v, want ErrExtraTooLarge", err)
	}
	deep := map[string]any{"leaf": "x"}
	for i := 0; i < 10; i++ {
		deep = map[string]any{"n": deep}
	}
	if _, err := redMgr.Record(ctx, audit.Record{
		Action: "deep.test", Resource: "r:1", Result: "ok", Trace: "tr-deep",
		Extra: domain.NewExtraProperties(deep),
	}); !errors.Is(err, audit.ErrExtraTooLarge) {
		t.Fatalf("over-nested Extra err = %v, want ErrExtraTooLarge", err)
	}
}

// TestAuditPluggableHasherLegacyChainCursorAndArchiveOrphans verifies:
//   - Custom 7-field legacy hash-chain algorithm (id, occurredAt, principalID, credentialID, eventType, detail, prevHash) + WithGenesisHash("")
//   - WithLegacyVerifyHashers mixed transition verification
//   - Multi-action Actions[], Attributes map[string]string indexed lookup, and seq keyset Cursor (DESC & ASC)
//   - ArchiveBefore deletes record_attributes atomically with zero orphans
func TestAuditPluggableHasherLegacyChainCursorAndArchiveOrphans(t *testing.T) {
	now := time.Date(2026, 12, 7, 11, 0, 0, 0, time.UTC)
	legacy7FieldHasher := func(_ int64, prevHash string, rec audit.StoredRecord) string {
		credID, _ := rec.Extra.GetString("credential_id")
		detailBytes, _ := rec.Extra.MarshalJSON()
		h := sha256.New()
		fmt.Fprintf(h, "%s|%s|%s|%s|%s|%s|%s",
			rec.ID,
			rec.At.UTC().Format(time.RFC3339Nano),
			rec.PrincipalID,
			credID,
			rec.Action,
			string(detailBytes),
			prevHash,
		)
		return hex.EncodeToString(h.Sum(nil))
	}

	res, mgr := openV060AuditSQLite(t, "legacy_hasher",
		audit.WithHashChain(true),
		audit.WithManagerClock(clock.Func(func() time.Time { return now })),
		audit.WithIndexedProperties("credential_id", "source"),
		audit.WithGenesisHash(""),
		audit.WithEntryHasher(legacy7FieldHasher),
	)
	ctx := tenantCtx(t, "t-qalum", "admin-1")

	actions := []string{"role.grant", "device.approve", "role.revoke", "device.revoke", "role.grant"}
	for i, act := range actions {
		now = now.Add(time.Minute)
		src := "claim"
		if i%2 == 1 {
			src = "manual"
		}
		_, err := mgr.Record(ctx, audit.Record{
			Action: act, Resource: fmt.Sprintf("res:%d", i), Result: "ok", Trace: fmt.Sprintf("t-%d", i),
			Extra: domain.NewExtraProperties(map[string]any{
				"credential_id": fmt.Sprintf("pk_%d", i%2),
				"source":        src,
				"role":          "admin",
			}),
		})
		if err != nil {
			t.Fatalf("Record #%d: %v", i, err)
		}
	}

	// VerifyChain passes on custom 7-field hash chain with empty genesis "".
	rep, err := mgr.VerifyChain(ctx, "t-qalum")
	if err != nil || !rep.Valid || rep.VerifiedCount != 5 {
		t.Fatalf("VerifyChain custom 7-field = (%+v, %v)", rep, err)
	}

	// Transition manager using default primary hasher + WithLegacyVerifyHashers verifies historical rows!
	transMgr, err := audit.NewManager(res.Pool(), res.Dialect(),
		audit.WithHashChain(true),
		audit.WithGenesisHash(""),
		audit.WithLegacyVerifyHashers(legacy7FieldHasher),
	)
	if err != nil {
		t.Fatal(err)
	}
	repTrans, err := transMgr.VerifyChain(ctx, "t-qalum")
	if err != nil || !repTrans.Valid || repTrans.VerifiedCount != 5 {
		t.Fatalf("VerifyChain with legacy fallback = (%+v, %v)", repTrans, err)
	}

	// Multi-action filter + indexed attribute filter!
	filtered, err := mgr.Query(ctx, audit.QueryFilter{
		Actions:    []string{"role.grant", "role.revoke"},
		Attributes: map[string]string{"credential_id": "pk_0", "source": "claim"},
		Limit:      10,
	})
	if err != nil || filtered.Total != 3 || len(filtered.Records) != 3 {
		t.Fatalf("multi-action + attribute filter = (total=%d len=%d err=%v)", filtered.Total, len(filtered.Records), err)
	}

	// Keyset cursor pagination DESC over domain actions (seq 5 -> 4, cursor=4 -> 3, 2, cursor=2 -> 1, nextCursor="").
	domainActions := []string{"role.grant", "device.approve", "role.revoke", "device.revoke"}
	p1, err := mgr.Query(ctx, audit.QueryFilter{Actions: domainActions, Limit: 2, Order: audit.OrderDesc})
	if err != nil || len(p1.Records) != 2 || p1.Records[0].Seq != 5 || p1.Records[1].Seq != 4 || p1.NextCursor != "4" {
		t.Fatalf("DESC page 1 = (%+v, %v)", p1, err)
	}
	p2, err := mgr.Query(ctx, audit.QueryFilter{Actions: domainActions, Limit: 2, Order: audit.OrderDesc, Cursor: p1.NextCursor})
	if err != nil || len(p2.Records) != 2 || p2.Records[0].Seq != 3 || p2.Records[1].Seq != 2 || p2.NextCursor != "2" {
		t.Fatalf("DESC page 2 = (%+v, %v)", p2, err)
	}
	p3, err := mgr.Query(ctx, audit.QueryFilter{Actions: domainActions, Limit: 2, Order: audit.OrderDesc, Cursor: p2.NextCursor})
	if err != nil || len(p3.Records) != 1 || p3.Records[0].Seq != 1 || p3.NextCursor != "" {
		t.Fatalf("DESC page 3 = (%+v, %v)", p3, err)
	}

	// Keyset cursor export ASC (1, 2 -> cursor=2 -> 3, 4 -> cursor=4 -> 5).
	var expBuf bytes.Buffer
	n1, cur1, err := mgr.ExportWithCursor(ctx, audit.QueryFilter{Actions: domainActions, Limit: 2, Order: audit.OrderAsc}, "jsonl", &expBuf)
	if err != nil || n1 != 2 || cur1 != "2" {
		t.Fatalf("ASC export 1 = (n=%d cur=%q err=%v)", n1, cur1, err)
	}
	var expBuf2 bytes.Buffer
	n2, cur2, err := mgr.ExportWithCursor(ctx, audit.QueryFilter{Actions: domainActions, Limit: 2, Order: audit.OrderAsc, Cursor: cur1}, "jsonl", &expBuf2)
	if err != nil || n2 != 2 || cur2 != "4" {
		t.Fatalf("ASC export 2 = (n=%d cur=%q err=%v)", n2, cur2, err)
	}
	// Verify JSONL preserved extra_properties!
	firstLine := strings.Split(strings.TrimSpace(expBuf.String()), "\n")[0]
	var decoded audit.StoredRecord
	if err := json.Unmarshal([]byte(firstLine), &decoded); err != nil || !decoded.Extra.Has("credential_id") {
		t.Fatalf("JSONL missing extra_properties: %s (%v)", firstLine, err)
	}

	// Invalid filter guards (bad order, bad cursor, cursor+offset, invalid attribute key).
	for _, bad := range []audit.QueryFilter{
		{Order: "sideways"},
		{Cursor: "not-int"},
		{Cursor: "0"},
		{Cursor: "2", Offset: 1},
		{Attributes: map[string]string{"": "v"}},
	} {
		if _, err := mgr.Query(ctx, bad); !errors.Is(err, audit.ErrInvalid) {
			t.Fatalf("Query(%+v) = %v, want ErrInvalid", bad, err)
		}
	}

	// ArchiveBefore removes archived records AND cleans record_attributes with zero orphans!
	cutoff := time.Date(2026, 12, 7, 11, 3, 30, 0, time.UTC) // archives seq 1, 2, 3
	sink := &memSink{}
	archRes, err := mgr.ArchiveBefore(ctx, "t-qalum", cutoff, sink)
	if err != nil || archRes.ArchivedCount != 3 {
		t.Fatalf("ArchiveBefore = (%+v, %v)", archRes, err)
	}
	var orphanAttrs int
	if err := res.Pool().QueryRowContext(ctx,
		"SELECT COUNT(*) FROM pangolin_audit_record_attributes a LEFT JOIN pangolin_audit_records r ON r.id = a.record_id WHERE r.id IS NULL",
	).Scan(&orphanAttrs); err != nil || orphanAttrs != 0 {
		t.Fatalf("orphan record_attributes after archive = %d (err=%v)", orphanAttrs, err)
	}
	repAfterArch, err := mgr.VerifyChain(ctx, "t-qalum")
	if err != nil || !repAfterArch.Valid {
		t.Fatalf("VerifyChain after archive = (%+v, %v)", repAfterArch, err)
	}
}

func TestAuditConcurrentExtraIndexedAttributesAndCursor(t *testing.T) {
	_, mgr := openV060AuditSQLite(t, "conc_extra",
		audit.WithHashChain(true),
		audit.WithIndexedProperties("worker_id"),
	)
	ctx := tenantCtx(t, "t-conc", "alice")
	const workers = 8
	var wg sync.WaitGroup
	start := make(chan struct{})
	errCh := make(chan error, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			<-start
			_, err := mgr.Record(ctx, audit.Record{
				Action: "conc.op", Resource: fmt.Sprintf("r:%d", id), Result: "ok", Trace: fmt.Sprintf("tr-%d", id),
				Extra: domain.NewExtraProperties(map[string]any{"worker_id": fmt.Sprintf("w-%d", id)}),
			})
			if err != nil {
				errCh <- err
			}
		}(i)
	}
	close(start)
	wg.Wait()
	close(errCh)
	for err := range errCh {
		t.Fatalf("concurrent Record error: %v", err)
	}
	rep, err := mgr.VerifyChain(ctx, "t-conc")
	if err != nil || !rep.Valid || rep.VerifiedCount != workers {
		t.Fatalf("VerifyChain = (%+v, %v)", rep, err)
	}
	page, err := mgr.Query(ctx, audit.QueryFilter{Attributes: map[string]string{"worker_id": "w-3"}})
	if err != nil || page.Total != 1 || len(page.Records) != 1 {
		t.Fatalf("indexed attribute query = (%+v, %v)", page, err)
	}
}

func TestAuditV060CoverageEdges(t *testing.T) {
	ctx := tenantCtx(t, "t-cov", "alice")
	now := time.Date(2026, 12, 7, 16, 0, 0, 0, time.UTC)

	// 1. Plain (non-chained) manager with Extra, Enricher, WriteHook (executing SQL!), IndexedProperties, CSVExtraColumns, OrderAsc.
	var enrichErr error
	res, mgr := openV060AuditSQLite(t, "cov_plain",
		audit.WithHashChain(false),
		audit.WithManagerClock(clock.Func(func() time.Time { return now })),
		audit.WithIndexedProperties("flag", "num_i", "num_i64", "num_u64", "num_f", "obj_skip"),
		audit.WithCSVExtraColumns("flag", "num_i", "missing_col", "obj_skip"),
		audit.WithEnricher(func(ctx context.Context, r *audit.Record) error {
			if enrichErr != nil {
				return enrichErr
			}
			_ = r.GetExtraProperties()
			return nil
		}),
		audit.WithWriteHook(func(ctx context.Context, exec audit.WriteExecutor, rec audit.StoredRecord) error {
			_ = rec.GetExtraProperties()
			_, err := exec.Exec(ctx, "CREATE TABLE IF NOT EXISTS sidecar_audit_notes (id TEXT PRIMARY KEY)")
			if err != nil {
				return err
			}
			_, err = exec.Exec(ctx, "INSERT INTO sidecar_audit_notes(id) VALUES (?)", rec.ID)
			return err
		}),
	)

	// Enricher error fails closed.
	enrichErr = errors.New("enrich boom")
	if _, err := mgr.Record(ctx, audit.Record{Action: "a", Resource: "r", Result: "ok", Trace: "t"}); err == nil {
		t.Fatal("expected enricher error")
	}
	enrichErr = nil

	// Non-finite floats in Extra rejected.
	if _, err := mgr.Record(ctx, audit.Record{
		Action: "a", Resource: "r", Result: "ok", Trace: "t",
		Extra: domain.NewExtraProperties(map[string]any{"x": math.Inf(1)}),
	}); !errors.Is(err, audit.ErrInvalid) {
		t.Fatalf("Inf float64 err = %v, want ErrInvalid", err)
	}
	if _, err := mgr.Record(ctx, audit.Record{
		Action: "a", Resource: "r", Result: "ok", Trace: "t",
		Extra: domain.NewExtraProperties(map[string]any{"x": float32(math.Inf(1))}),
	}); !errors.Is(err, audit.ErrInvalid) {
		t.Fatalf("Inf float32 err = %v, want ErrInvalid", err)
	}

	// Scalar types (bool, int, int64, uint64, float64) + nested map in Extra + WriteHook SQL insert!
	rec, err := mgr.Record(ctx, audit.Record{
		Action: "cov.act", Resource: "r:1", Result: "ok", Trace: "tr",
		Extra: domain.NewExtraProperties(map[string]any{
			"flag":     true,
			"num_i":    int(7),
			"num_i64":  int64(42),
			"num_u64":  uint64(99),
			"num_f":    float64(3.5),
			"obj_skip": map[string]any{"k": "v"},
		}),
	})
	if err != nil {
		t.Fatalf("plain Record with diverse Extra: %v", err)
	}
	var sidecarRows int
	if err := res.Pool().QueryRowContext(ctx, "SELECT COUNT(*) FROM sidecar_audit_notes WHERE id = ?", rec.ID).Scan(&sidecarRows); err != nil || sidecarRows != 1 {
		t.Fatalf("WriteHook sidecar row count = %d err=%v", sidecarRows, err)
	}

	// Plain OrderAsc query + CSV export of missing/nested columns + cursor rejected on plain manager.
	pageAsc, err := mgr.Query(ctx, audit.QueryFilter{Order: audit.OrderAsc, Attributes: map[string]string{"flag": "true", "num_i": "7"}})
	if err != nil || len(pageAsc.Records) != 1 {
		t.Fatalf("plain OrderAsc query = (%+v, %v)", pageAsc, err)
	}
	if _, err := mgr.Query(ctx, audit.QueryFilter{Cursor: "1"}); !errors.Is(err, audit.ErrInvalid) {
		t.Fatalf("cursor on plain manager = %v, want ErrInvalid", err)
	}
	var csvBuf bytes.Buffer
	if _, _, err := mgr.ExportWithCursor(ctx, audit.QueryFilter{}, "csv", &csvBuf); err != nil || !strings.Contains(csvBuf.String(), "missing_col") {
		t.Fatalf("CSV extra export = (%v, %s)", err, csvBuf.String())
	}

	// Redactor returning Bearer value fails closed; redactor dropping Bearer value succeeds.
	_, redMgr := openV060AuditSQLite(t, "cov_red",
		audit.WithHashChain(false),
		audit.WithExtraRedactor(func(key string, val any) (any, bool) {
			if key == "bad_secret" {
				return "Bearer still-bad", true
			}
			return nil, false
		}),
	)
	if _, err := redMgr.Record(ctx, audit.Record{
		Action: "a", Resource: "r", Result: "ok", Trace: "t",
		Extra: domain.NewExtraProperties(map[string]any{"bad_secret": "x"}),
	}); !errors.Is(err, audit.ErrSensitiveExtraKey) {
		t.Fatalf("redactor returning Bearer err = %v", err)
	}
	redDrop, err := redMgr.Record(ctx, audit.Record{
		Action: "a", Resource: "r", Result: "ok", Trace: "t",
		Extra: domain.NewExtraProperties(map[string]any{"note": "Bearer drop-me", "secret": "drop-me"}),
	})
	if err != nil || len(redDrop.Extra.Keys()) != 0 {
		t.Fatalf("redactor drop all = (%+v, %v)", redDrop.Extra.Map(), err)
	}

	// Corrupted extra_properties JSON in DB propagates scan error cleanly.
	_, _ = res.Pool().ExecContext(ctx, "UPDATE pangolin_audit_records SET extra_properties = '{bad-json' WHERE id = ?", rec.ID)
	if _, err := mgr.Query(ctx, audit.QueryFilter{}); err == nil {
		t.Fatal("expected parse extra_properties error on corrupt JSON")
	}
}
