package audit

import (
	"bytes"
	"context"
	"database/sql"
	"database/sql/driver"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"strings"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/security/scope"
)

func TestMigrationsForEngines(t *testing.T) {
	for _, engine := range []database.Engine{
		database.EnginePostgres,
		database.EngineMySQL,
		database.EngineSQLite,
		database.Engine("unknown"),
	} {
		fsys := MigrationsFor(engine)
		entries, err := fs.ReadDir(fsys, ".")
		if err != nil || len(entries) == 0 {
			t.Fatalf("MigrationsFor(%q): entries=%d err=%v", engine, len(entries), err)
		}
	}
}

func TestSecurityLogSurvivesCanceledOperation(t *testing.T) {
	var b bytes.Buffer
	l, _ := NewSecurityLog(&b)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	r := Record{Action: "books.create", Resource: "book:1", Result: "denied", Trace: "op-1"}
	if err := l.Write(ctx, r); err != nil || !strings.Contains(b.String(), "denied") {
		t.Fatal(err, b.String())
	}
	r.Action = "Bearer secret"
	if !errors.Is(l.Write(ctx, r), ErrInvalid) {
		t.Fatal("raw data accepted")
	}
	if _, err := NewSecurityLog(nil); err == nil {
		t.Fatal("nil writer")
	}
	if err := l.Write(nil, Record{}); err == nil {
		t.Fatal("nil context")
	}
	if err := (Recorder{}).Record(context.Background(), Record{}); err == nil {
		t.Fatal("invalid record")
	}

	// SetClock on nil receiver is a safe no-op; on non-nil SecurityLog stamps deterministic Entry.At.
	var nilLog *SecurityLog
	nilLog.SetClock(clock.NewSentinelFake())
	fake := clock.NewSentinelFake()
	var clkBuf bytes.Buffer
	clkLog, err := NewSecurityLog(&clkBuf)
	if err != nil {
		t.Fatal(err)
	}
	clkLog.SetClock(fake)
	if err := clkLog.Write(context.Background(), Record{Action: "books.read", Resource: "book:1", Result: "allowed", Trace: "op-clk"}); err != nil {
		t.Fatal(err)
	}
	var entry Entry
	if err := json.Unmarshal(clkBuf.Bytes(), &entry); err != nil {
		t.Fatal(err)
	}
	if !entry.At.Equal(clock.SentinelTime) {
		t.Fatalf("SecurityLog.SetClock Entry.At = %v, want %v", entry.At, clock.SentinelTime)
	}
	rec := NewRecorder(database.SQLiteDialect)
	rec.Clock = fake
	if !rec.now().Equal(clock.SentinelTime) {
		t.Fatalf("Recorder.Clock now = %v, want %v", rec.now(), clock.SentinelTime)
	}
}

func TestSanitizeCSVCellBoolLiteralAndDedupEviction(t *testing.T) {
	for _, tc := range []struct {
		in, want string
	}{
		{"", ""},
		{"safe", "safe"},
		{"=1+1", "'=1+1"},
		{"+1+1", "'+1+1"},
		{"-1+1", "'-1+1"},
		{"@SUM", "'@SUM"},
		{"\t=1", "'\t=1"},
		{"\r=1", "'\r=1"},
		{"  =CMD()", "'  =CMD()"},
		{"  normal", "  normal"},
	} {
		if got := sanitizeCSVCell(tc.in); got != tc.want {
			t.Fatalf("sanitizeCSVCell(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
	if boolFalseLiteral(database.PostgresDialect) != "false" || boolFalseLiteral(database.SQLiteDialect) != "0" {
		t.Fatal("unexpected boolFalseLiteral")
	}

	// Verify dedupSeen nil-init, expired sweep, and maxSelfAuditDedupEntries cap eviction.
	now := time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)
	fakeDB := sql.OpenDB(errConnector{err: errors.New("offline")})
	defer fakeDB.Close()
	m := &Manager{
		DB:             fakeDB,
		Dialect:        database.SQLiteDialect,
		SelfAuditDedup: time.Minute,
		Clock:          clock.NewFake(now),
	}
	b := scope.ScopeBinding{
		Ref:       scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"},
		Principal: scope.PrincipalRef{Kind: "user", ID: "u1"},
	}
	// Nil map initialization.
	m.selfAuditRead(context.Background(), b, "audit.records.read", "init")
	if len(m.dedupSeen) != 1 {
		t.Fatalf("expected 1 dedup entry, got %d", len(m.dedupSeen))
	}
	// Trigger expired entry sweep when >= maxSelfAuditDedupEntries/2.
	for i := 0; i < maxSelfAuditDedupEntries/2; i++ {
		m.dedupSeen[fmt.Sprintf("exp-%d", i)] = now.Add(-time.Second)
	}
	m.selfAuditRead(context.Background(), b, "audit.records.read", "after-sweep")
	if len(m.dedupSeen) != 2 {
		t.Fatalf("expected expired entries swept leaving 2 live entries, got %d", len(m.dedupSeen))
	}
	// Trigger maxSelfAuditDedupEntries cap eviction when all entries are live.
	for i := 0; i < maxSelfAuditDedupEntries; i++ {
		m.dedupSeen[fmt.Sprintf("live-%d", i)] = now.Add(time.Duration(i+1) * time.Second)
	}
	m.selfAuditRead(context.Background(), b, "audit.records.read", "evict-oldest")
	if len(m.dedupSeen) > maxSelfAuditDedupEntries {
		t.Fatalf("dedupSeen exceeded cap %d: got %d", maxSelfAuditDedupEntries, len(m.dedupSeen))
	}
}

type errConnector struct{ err error }

func (c errConnector) Connect(context.Context) (driver.Conn, error) { return nil, c.err }
func (c errConnector) Driver() driver.Driver                        { return nil }

type stubRow struct {
	vals []any
	err  error
}

func (r stubRow) Scan(dest ...any) error {
	if r.err != nil {
		return r.err
	}
	for i := range dest {
		switch d := dest[i].(type) {
		case *int64:
			*d = r.vals[i].(int64)
		case *string:
			*d = r.vals[i].(string)
		case *any:
			*d = r.vals[i]
		}
	}
	return nil
}

type stubChainRunner struct {
	execCalls    int
	execFailOn   int
	execQueries  []string
	rowResults   []stubRow
	rowCallIndex int
}

func (r *stubChainRunner) exec(_ context.Context, query string, _ ...any) (int64, error) {
	r.execCalls++
	r.execQueries = append(r.execQueries, query)
	if r.execFailOn > 0 && r.execCalls == r.execFailOn {
		return 0, errors.New("exec boom")
	}
	return 1, nil
}

func (r *stubChainRunner) queryRow(_ context.Context, _ string, _ ...any) database.Row {
	idx := r.rowCallIndex
	r.rowCallIndex++
	if idx < len(r.rowResults) {
		return r.rowResults[idx]
	}
	return stubRow{err: sql.ErrNoRows}
}

func TestInsertRecordDialectsViaRunner(t *testing.T) {
	now := time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)

	// 1. PostgreSQL genesis path: first SELECT FOR UPDATE returns sql.ErrNoRows -> INSERT ON CONFLICT DO NOTHING -> re-SELECT succeeds!
	pgRunner := &stubChainRunner{
		rowResults: []stubRow{
			{err: sql.ErrNoRows},
			{vals: []any{int64(0), GenesisHash, now}},
		},
	}
	pgMgr := &Manager{Dialect: database.PostgresDialect, HashChainEnabled: true, Clock: clock.NewFake(now)}
	rec := StoredRecord{ID: "r1", TenantID: "t1", ScopeKind: "tenant", ScopeID: "t1", PrincipalKind: "user", PrincipalID: "u1", Action: "a", Resource: "r", Result: "ok", Trace: "t"}
	if err := pgMgr.insertRecord(context.Background(), pgRunner, &rec, false, ""); err != nil {
		t.Fatalf("pg genesis insertRecord: %v", err)
	}
	if rec.Seq != 1 || rec.PrevHash != GenesisHash || rec.EntryHash == "" {
		t.Fatalf("unexpected pg rec: %+v", rec)
	}
	if len(pgRunner.execQueries) != 4 || !strings.Contains(pgRunner.execQueries[0], "ON CONFLICT DO NOTHING") {
		t.Fatalf("unexpected pg exec queries: %v", pgRunner.execQueries)
	}

	// 2. MySQL X-lock path: INSERT ... ON DUPLICATE KEY UPDATE -> SELECT FOR UPDATE -> insert record -> insert link -> update head.
	myRunner := &stubChainRunner{
		rowResults: []stubRow{
			{vals: []any{int64(3), "prev-hash", now.Add(time.Minute)}},
		},
	}
	myMgr := &Manager{Dialect: database.MySQLDialect, HashChainEnabled: true, Clock: clock.NewFake(now)}
	recMy := rec
	if err := myMgr.insertRecord(context.Background(), myRunner, &recMy, true, `{"k":"v"}`); err != nil {
		t.Fatalf("mysql insertRecord: %v", err)
	}
	if recMy.Seq != 4 || recMy.PrevHash != "prev-hash" || !recMy.At.Equal(now.Add(time.Minute)) {
		t.Fatalf("unexpected mysql rec (should clamp monotonic At): %+v", recMy)
	}
	if !strings.Contains(myRunner.execQueries[0], "ON DUPLICATE KEY UPDATE") {
		t.Fatalf("expected MySQL ON DUPLICATE KEY UPDATE, got %q", myRunner.execQueries[0])
	}

	// 3. Error propagation across PG/MySQL/SQLite insertRecord failures.
	for _, failStep := range []int{1, 2, 3, 4} {
		rFail := &stubChainRunner{
			execFailOn: failStep,
			rowResults: []stubRow{{vals: []any{int64(0), GenesisHash, now}}},
		}
		if err := myMgr.insertRecord(context.Background(), rFail, &recMy, false, ""); err == nil {
			t.Fatalf("expected error at mysql exec step %d", failStep)
		}
	}
	// PG genesis insert error & PG select non-ErrNoRows error.
	pgInitFail := &stubChainRunner{execFailOn: 1, rowResults: []stubRow{{err: sql.ErrNoRows}}}
	if err := pgMgr.insertRecord(context.Background(), pgInitFail, &rec, false, ""); err == nil {
		t.Fatal("expected pg init error")
	}
	pgSelFail := &stubChainRunner{rowResults: []stubRow{{err: errors.New("lock timeout")}}}
	if err := pgMgr.insertRecord(context.Background(), pgSelFail, &rec, false, ""); err == nil {
		t.Fatal("expected pg select error")
	}
	mySelFail := &stubChainRunner{rowResults: []stubRow{{err: errors.New("mysql select fail")}}}
	if err := myMgr.insertRecord(context.Background(), mySelFail, &recMy, false, ""); err == nil {
		t.Fatal("expected mysql select error")
	}
	sqMgr := &Manager{Dialect: database.SQLiteDialect, HashChainEnabled: true, Clock: clock.NewFake(now)}
	sqSelFail := &stubChainRunner{rowResults: []stubRow{{err: errors.New("sqlite select fail")}}}
	if err := sqMgr.insertRecord(context.Background(), sqSelFail, &rec, false, ""); err == nil {
		t.Fatal("expected sqlite select error")
	}
}
