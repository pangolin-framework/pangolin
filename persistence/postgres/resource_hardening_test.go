package postgres

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/uow"
)

// fakePGServer speaks minimal PostgreSQL v3 simple-protocol wire messages over
// in-memory net.Pipe() connections (no OS sockets or external database needed).
type fakePGResult struct {
	cols     []string
	colOIDs  []uint32
	rows     [][]string
	tag      string
	pgErr    *pgconn.PgError
	closeNet bool
}

type fakePGServer struct {
	mu      sync.Mutex
	handler func(sql string) fakePGResult
	conns   []net.Conn
}

func newFakePGPool(t *testing.T, handler func(sql string) fakePGResult) (*pgxpool.Pool, *fakePGServer) {
	t.Helper()
	srv := &fakePGServer{handler: handler}
	cfg, err := pgxpool.ParseConfig("postgres://user:pass@127.0.0.1:5432/testdb?sslmode=disable")
	if err != nil {
		t.Fatalf("ParseConfig: %v", err)
	}
	cfg.ConnConfig.DefaultQueryExecMode = pgx.QueryExecModeSimpleProtocol
	cfg.ConnConfig.LookupFunc = func(context.Context, string) ([]string, error) {
		return []string{"127.0.0.1"}, nil
	}
	cfg.ConnConfig.DialFunc = func(ctx context.Context, _, _ string) (net.Conn, error) {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		client, server := net.Pipe()
		srv.mu.Lock()
		srv.conns = append(srv.conns, server)
		srv.mu.Unlock()
		go srv.serve(server)
		return client, nil
	}
	pool, err := pgxpool.NewWithConfig(context.Background(), cfg)
	if err != nil {
		t.Fatalf("pgxpool.NewWithConfig: %v", err)
	}
	t.Cleanup(func() {
		pool.Close()
		srv.mu.Lock()
		for _, c := range srv.conns {
			_ = c.Close()
		}
		srv.mu.Unlock()
	})
	return pool, srv
}

func (s *fakePGServer) serve(conn net.Conn) {
	defer func() { _ = conn.Close() }()
	// Read StartupMessage: 4-byte length including self.
	var lenBuf [4]byte
	if _, err := io.ReadFull(conn, lenBuf[:]); err != nil {
		return
	}
	msgLen := int(binary.BigEndian.Uint32(lenBuf[:]))
	if msgLen < 8 || msgLen > 1<<20 {
		return
	}
	payload := make([]byte, msgLen-4)
	if _, err := io.ReadFull(conn, payload); err != nil {
		return
	}
	// AuthenticationOk + ParameterStatus + ReadyForQuery('I')
	writePGMsg(conn, 'R', []byte{0, 0, 0, 0})
	writePGMsg(conn, 'S', []byte("standard_conforming_strings\x00on\x00"))
	writePGMsg(conn, 'S', []byte("client_encoding\x00UTF8\x00"))
	writePGMsg(conn, 'Z', []byte{'I'})

	txStatus := byte('I')
	for {
		var hdr [5]byte
		if _, err := io.ReadFull(conn, hdr[:]); err != nil {
			return
		}
		msgType := hdr[0]
		mLen := int(binary.BigEndian.Uint32(hdr[1:5]))
		if mLen < 4 || mLen > 1<<20 {
			return
		}
		body := make([]byte, mLen-4)
		if _, err := io.ReadFull(conn, body); err != nil {
			return
		}
		switch msgType {
		case 'X': // Terminate
			return
		case 'Q': // Simple Query
			sqlStr := strings.TrimRight(string(body), "\x00")
			s.mu.Lock()
			h := s.handler
			s.mu.Unlock()
			res := h(sqlStr)
			if res.closeNet {
				return
			}
			if res.pgErr != nil {
				writePGError(conn, res.pgErr)
				if txStatus == 'T' {
					txStatus = 'E'
				}
				writePGMsg(conn, 'Z', []byte{txStatus})
				continue
			}
			upper := strings.ToUpper(strings.TrimSpace(sqlStr))
			if strings.HasPrefix(upper, "BEGIN") {
				txStatus = 'T'
			} else if strings.HasPrefix(upper, "COMMIT") || strings.HasPrefix(upper, "ROLLBACK") {
				txStatus = 'I'
			}
			if len(res.cols) > 0 {
				writePGRowDesc(conn, res.cols, res.colOIDs)
				for _, row := range res.rows {
					writePGDataRow(conn, row)
				}
			}
			tag := res.tag
			if tag == "" {
				tag = "SELECT 0"
			}
			writePGMsg(conn, 'C', append([]byte(tag), 0))
			writePGMsg(conn, 'Z', []byte{txStatus})
		default:
			writePGMsg(conn, 'Z', []byte{txStatus})
		}
	}
}

func writePGMsg(w io.Writer, typ byte, body []byte) {
	buf := make([]byte, 5+len(body))
	buf[0] = typ
	binary.BigEndian.PutUint32(buf[1:5], uint32(4+len(body)))
	copy(buf[5:], body)
	_, _ = w.Write(buf)
}

func writePGError(w io.Writer, pe *pgconn.PgError) {
	var body []byte
	body = append(body, 'S')
	body = append(body, "ERROR"...)
	body = append(body, 0)
	body = append(body, 'C')
	body = append(body, pe.Code...)
	body = append(body, 0)
	body = append(body, 'M')
	body = append(body, pe.Message...)
	body = append(body, 0)
	body = append(body, 0)
	writePGMsg(w, 'E', body)
}

func writePGRowDesc(w io.Writer, cols []string, oids []uint32) {
	var body []byte
	var cnt [2]byte
	binary.BigEndian.PutUint16(cnt[:], uint16(len(cols)))
	body = append(body, cnt[:]...)
	for i, c := range cols {
		body = append(body, c...)
		body = append(body, 0)
		var meta [18]byte
		oid := uint32(25) // text
		if i < len(oids) && oids[i] != 0 {
			oid = oids[i]
		}
		binary.BigEndian.PutUint32(meta[6:10], oid)
		binary.BigEndian.PutUint16(meta[10:12], 0xffff)
		binary.BigEndian.PutUint32(meta[12:16], 0xffffffff)
		binary.BigEndian.PutUint16(meta[16:18], 0) // text format
		body = append(body, meta[:]...)
	}
	writePGMsg(w, 'T', body)
}

func writePGDataRow(w io.Writer, vals []string) {
	var body []byte
	var cnt [2]byte
	binary.BigEndian.PutUint16(cnt[:], uint16(len(vals)))
	body = append(body, cnt[:]...)
	for _, v := range vals {
		var l [4]byte
		binary.BigEndian.PutUint32(l[:], uint32(len(v)))
		body = append(body, l[:]...)
		body = append(body, v...)
	}
	writePGMsg(w, 'D', body)
}

func defaultPGHandler(sqlStr string) fakePGResult {
	upper := strings.ToUpper(strings.TrimSpace(sqlStr))
	switch {
	case strings.HasPrefix(upper, "BEGIN"):
		return fakePGResult{tag: "BEGIN"}
	case strings.HasPrefix(upper, "COMMIT"):
		return fakePGResult{tag: "COMMIT"}
	case strings.HasPrefix(upper, "ROLLBACK"):
		return fakePGResult{tag: "ROLLBACK"}
	case strings.Contains(sqlStr, "set_config"):
		return fakePGResult{tag: "SELECT 1"}
	case strings.HasPrefix(upper, "INSERT"):
		return fakePGResult{tag: "INSERT 0 1"}
	case strings.Contains(sqlStr, "SELECT id, title"):
		return fakePGResult{
			cols:    []string{"id", "title"},
			colOIDs: []uint32{25, 25},
			rows:    [][]string{{"b1", "Go Book"}, {"b2", "PG Book"}},
			tag:     "SELECT 2",
		}
	case strings.Contains(sqlStr, "SELECT empty"):
		return fakePGResult{cols: []string{"id"}, colOIDs: []uint32{25}, rows: nil, tag: "SELECT 0"}
	case strings.Contains(sqlStr, "SELECT one"):
		return fakePGResult{cols: []string{"v"}, colOIDs: []uint32{25}, rows: [][]string{{"hello"}}, tag: "SELECT 1"}
	default:
		return fakePGResult{tag: "OK"}
	}
}

func TestPostgresResourceLifecycleNeutralPortColumnsErrAndRowDrain(t *testing.T) {
	pool, _ := newFakePGPool(t, defaultPGHandler)
	res := &Resource{Pool: pool}
	if !strings.HasPrefix(res.DatabaseKey(), "postgres:") || !res.RequiresTransaction() {
		t.Fatalf("default DatabaseKey/RequiresTransaction wrong: %q %v", res.DatabaseKey(), res.RequiresTransaction())
	}
	res.Key = "pg-unit"
	if res.DatabaseKey() != "pg-unit" {
		t.Fatalf("explicit key wrong: %q", res.DatabaseKey())
	}

	mgr, err := uow.NewManager(res, uow.DefaultOptions{
		DefaultTimeout:      5 * time.Second,
		CleanupTimeout:      2 * time.Second,
		HookTimeout:         2 * time.Second,
		MaxRequiresNewDepth: 4,
		DefaultIsolation:    uow.ReadCommitted,
	})
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	ctx := trustedContext(t)

	// 1. Begin guards: missing scope, nil pool, non-transactional, wrong key, invalid isolation.
	if _, _, err := res.Begin(context.Background(), uow.EffectiveOptions{Transactional: true, DatabaseKey: res.DatabaseKey()}); !errors.Is(err, uow.ErrResourceMismatch) {
		t.Fatalf("missing scope accepted: %v", err)
	}
	if _, _, err := (&Resource{}).Begin(ctx, uow.EffectiveOptions{Transactional: true}); !errors.Is(err, uow.ErrResourceMismatch) {
		t.Fatalf("nil pool accepted: %v", err)
	}
	if _, _, err := res.Begin(ctx, uow.EffectiveOptions{Transactional: true, DatabaseKey: res.DatabaseKey(), Isolation: uow.Isolation(99)}); !errors.Is(err, uow.ErrOptionsInvalid) {
		t.Fatalf("unknown isolation accepted: %v", err)
	}

	// 2. All three isolation levels + ReadOnly & ReadWrite + neutral database.Current + Columns() (H-1).
	for _, iso := range []uow.Isolation{uow.ReadCommitted, uow.RepeatableRead, uow.Serializable} {
		err := mgr.Within(ctx, uow.Options{Mode: uow.ReadWrite, Isolation: iso}, func(txCtx context.Context) error {
			// Guarded pgx Executor + neutral database.Executor share the same UOW.
			ex, err := database.Current(txCtx)
			if err != nil {
				return err
			}
			execRes, err := ex.Exec(txCtx, "INSERT INTO books VALUES('b1')")
			if err != nil || execRes.RowsAffected != 1 {
				return fmt.Errorf("Exec: %+v %v", execRes, err)
			}

			// Query + Columns() (H-1) + Scan + Next + Close!
			rowsObj, err := ex.Query(txCtx, "SELECT id, title FROM books")
			if err != nil {
				return err
			}
			colProvider, ok := rowsObj.(interface{ Columns() ([]string, error) })
			if !ok {
				rowsObj.Close()
				return errors.New("postgres rows does not expose Columns() for persistence/bob")
			}
			cols, err := colProvider.Columns()
			if err != nil || len(cols) != 2 || cols[0] != "id" || cols[1] != "title" {
				rowsObj.Close()
				return fmt.Errorf("Columns() = %v err=%v", cols, err)
			}
			// Concurrent statement while cursor open fails with ErrBusy.
			if _, busyErr := ex.Query(txCtx, "SELECT one"); !errors.Is(busyErr, uow.ErrBusy) {
				rowsObj.Close()
				return fmt.Errorf("expected ErrBusy while cursor open, got %v", busyErr)
			}
			var gotIDs []string
			for rowsObj.Next() {
				var id, title string
				if err := rowsObj.Scan(&id, &title); err != nil {
					rowsObj.Close()
					return err
				}
				gotIDs = append(gotIDs, id)
			}
			if err := rowsObj.Err(); err != nil {
				return err
			}
			if len(gotIDs) != 2 || gotIDs[0] != "b1" || gotIDs[1] != "b2" {
				return fmt.Errorf("unexpected rows: %v", gotIDs)
			}

			// QueryWrite, QueryRow, QueryRowWrite, ErrNoRows mapping, Values(), Conn()==nil.
			wRows, err := ex.QueryWrite(txCtx, "SELECT id, title FROM books")
			if err != nil {
				return err
			}
			pgRows := wRows.(*rows)
			if pgRows.Conn() != nil {
				pgRows.Close()
				return errors.New("pgRows.Conn() leaked raw connection")
			}
			if pgRows.Next() {
				vals, err := pgRows.Values()
				if err != nil || len(vals) != 2 {
					pgRows.Close()
					return fmt.Errorf("Values(): %v %v", vals, err)
				}
			}
			pgRows.Close()

			var one string
			if err := ex.QueryRow(txCtx, "SELECT one").Scan(&one); err != nil || one != "hello" {
				return fmt.Errorf("QueryRow: %q %v", one, err)
			}
			if err := ex.QueryRowWrite(txCtx, "SELECT one").Scan(&one); err != nil || one != "hello" {
				return fmt.Errorf("QueryRowWrite: %q %v", one, err)
			}
			if err := ex.QueryRow(txCtx, "SELECT empty").Scan(&one); !errors.Is(err, database.ErrNoRows) || !errors.Is(err, pgx.ErrNoRows) {
				return fmt.Errorf("expected ErrNoRows, got %v", err)
			}
			return nil
		})
		// Remember busy check poisoned the UOW on purpose above -> expect ErrRollbackOnly.
		if !errors.Is(err, uow.ErrRollbackOnly) {
			t.Fatalf("isolation %d expected ErrRollbackOnly from busy probe, got %v", iso, err)
		}
	}

	// 3. Clean commit path on ReadWrite & ReadOnly.
	if err := mgr.Within(ctx, uow.Options{Mode: uow.ReadWrite}, func(txCtx context.Context) error {
		ex, err := database.Current(txCtx)
		if err != nil {
			return err
		}
		_, err = ex.Exec(txCtx, "INSERT INTO books VALUES('b2')")
		return err
	}); err != nil {
		t.Fatalf("clean ReadWrite commit: %v", err)
	}
	if err := mgr.Within(ctx, uow.Options{Mode: uow.ReadOnly}, func(txCtx context.Context) error {
		ex, err := database.Current(txCtx)
		if err != nil {
			return err
		}
		var one string
		return ex.QueryRow(txCtx, "SELECT one").Scan(&one)
	}); err != nil {
		t.Fatalf("clean ReadOnly commit: %v", err)
	}
}

func TestPostgresRowsCheckErrorAndRowDrainBeforeUnlock(t *testing.T) {
	pool, _ := newFakePGPool(t, defaultPGHandler)
	res := &Resource{Pool: pool, Key: "pg-guards"}
	mgr, err := uow.NewManager(res, uow.DefaultOptions{
		DefaultTimeout:      5 * time.Second,
		CleanupTimeout:      2 * time.Second,
		HookTimeout:         2 * time.Second,
		MaxRequiresNewDepth: 4,
		DefaultIsolation:    uow.ReadCommitted,
	})
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}

	// H-1 & H-4: Columns() fails closed when ctx canceled; Next() stores uow.Check error BEFORE Close() and Err() returns it!
	cancelCtx, cancel := context.WithCancel(trustedContext(t))
	err = mgr.Within(cancelCtx, uow.Options{Mode: uow.ReadOnly}, func(txCtx context.Context) error {
		ex, err := Current(txCtx, false)
		if err != nil {
			return err
		}
		r, err := ex.Query(txCtx, "SELECT id, title FROM books")
		if err != nil {
			return err
		}
		pgRows := r.(*rows)
		cancel()
		if _, err := pgRows.Columns(); !errors.Is(err, context.Canceled) {
			t.Fatalf("Columns() after cancel = %v, want context.Canceled", err)
		}
		if pgRows.Next() {
			t.Fatalf("Next() returned true after cancel")
		}
		if !errors.Is(pgRows.Err(), context.Canceled) {
			t.Fatalf("rows.Err() lost uow.Check error: %v", pgRows.Err())
		}
		return nil
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("Within after cancel = %v, want context.Canceled", err)
	}

	// H-5: row.Scan drains/closes r.Row BEFORE unlocking tx.mu when uow.Check fails!
	var lockedDuringDrain atomic.Bool
	var drained atomic.Bool
	cancelCtx2, cancel2 := context.WithCancel(trustedContext(t))
	err = mgr.Within(cancelCtx2, uow.Options{Mode: uow.ReadOnly}, func(txCtx context.Context) error {
		ex, err := Current(txCtx, false)
		if err != nil {
			return err
		}
		ex.tx.mu.Lock()
		r := &row{
			Row: drainProbeRow{onScan: func() error {
				drained.Store(true)
				if ex.tx.mu.TryLock() {
					ex.tx.mu.Unlock()
					lockedDuringDrain.Store(false)
				} else {
					lockedDuringDrain.Store(true)
				}
				return nil
			}},
			executor: ex,
		}
		cancel2()
		var out string
		scanErr := r.Scan(&out)
		if !errors.Is(scanErr, context.Canceled) {
			t.Fatalf("row.Scan = %v, want context.Canceled", scanErr)
		}
		// Second Scan returns uow.ErrClosed.
		if secondErr := r.Scan(&out); !errors.Is(secondErr, uow.ErrClosed) {
			t.Fatalf("second row.Scan = %v, want ErrClosed", secondErr)
		}
		// Mutex MUST be unlocked now!
		if !ex.tx.mu.TryLock() {
			t.Fatalf("tx.mu remained locked after row.Scan")
		}
		ex.tx.mu.Unlock()
		return scanErr
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("Within2 = %v, want context.Canceled", err)
	}
	if !drained.Load() || !lockedDuringDrain.Load() {
		t.Fatalf("row drain violated invariant: drained=%v lockedDuringDrain=%v", drained.Load(), lockedDuringDrain.Load())
	}

	// Also test H-5 with a REAL pgx connRow from fakePGPool: after canceled row.Scan, tx.Rollback succeeds cleanly!
	cancelCtx3, cancel3 := context.WithCancel(trustedContext(t))
	err = mgr.Within(cancelCtx3, uow.Options{Mode: uow.ReadOnly}, func(txCtx context.Context) error {
		ex, err := Current(txCtx, false)
		if err != nil {
			return err
		}
		r := ex.QueryRow(txCtx, "SELECT one")
		cancel3()
		var out string
		if scanErr := r.Scan(&out); !errors.Is(scanErr, context.Canceled) {
			t.Fatalf("real pgx row.Scan after cancel = %v", scanErr)
		}
		return context.Canceled
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("real pgx row drain Within = %v", err)
	}
}

type drainProbeRow struct{ onScan func() error }

func (d drainProbeRow) Scan(...any) error { return d.onScan() }

type errRowsStub struct {
	pgx.Rows
	errVal error
	closed bool
}

func (e *errRowsStub) Close()                                       { e.closed = true }
func (e *errRowsStub) Err() error                                   { return e.errVal }
func (e *errRowsStub) Next() bool                                   { return false }
func (e *errRowsStub) FieldDescriptions() []pgconn.FieldDescription { return nil }

func TestPostgresFailurePathsAndScopeInventory(t *testing.T) {
	// 1. Begin failure paths: BeginTx error, set_config error, query error, commit/rollback errors, busy rollback hijack.
	failMode := ""
	pool, _ := newFakePGPool(t, func(sqlStr string) fakePGResult {
		upper := strings.ToUpper(strings.TrimSpace(sqlStr))
		switch {
		case failMode == "begin" && strings.HasPrefix(upper, "BEGIN"):
			return fakePGResult{pgErr: &pgconn.PgError{Code: "53300", Message: "begin failed"}}
		case failMode == "set_config" && strings.Contains(sqlStr, "set_config"):
			return fakePGResult{pgErr: &pgconn.PgError{Code: "42501", Message: "set_config denied"}}
		case failMode == "commit" && strings.HasPrefix(upper, "COMMIT"):
			return fakePGResult{pgErr: &pgconn.PgError{Code: "40001", Message: "serialization failure"}}
		case failMode == "rollback_err" && strings.HasPrefix(upper, "ROLLBACK"):
			return fakePGResult{pgErr: &pgconn.PgError{Code: "57P01", Message: "rollback failed"}}
		case failMode == "query_err" && strings.Contains(sqlStr, "SELECT bad"):
			return fakePGResult{pgErr: &pgconn.PgError{Code: "42P01", Message: "no such table"}}
		default:
			return defaultPGHandler(sqlStr)
		}
	})
	res := &Resource{Pool: pool, Key: "pg-faults"}
	mgr, _ := uow.NewManager(res, uow.DefaultOptions{
		DefaultTimeout: 5 * time.Second, CleanupTimeout: 2 * time.Second, HookTimeout: 2 * time.Second, MaxRequiresNewDepth: 2,
	})
	ctx := trustedContext(t)

	failMode = "begin"
	if err := mgr.Within(ctx, uow.Options{Mode: uow.ReadWrite}, func(context.Context) error { return nil }); err == nil {
		t.Fatalf("expected BeginTx error")
	}
	failMode = "set_config"
	if err := mgr.Within(ctx, uow.Options{Mode: uow.ReadWrite}, func(context.Context) error { return nil }); err == nil {
		t.Fatalf("expected set_config error")
	}
	failMode = "commit"
	err := mgr.Within(ctx, uow.Options{Mode: uow.ReadWrite}, func(context.Context) error { return nil })
	var uowErr uow.Error
	if !errors.As(err, &uowErr) || uowErr.Outcome() != uow.RolledBack {
		t.Fatalf("PgError commit failure should classify RolledBack, got %v", err)
	}
	failMode = "rollback_err"
	if err := mgr.Within(ctx, uow.Options{Mode: uow.ReadWrite}, func(context.Context) error { return errors.New("biz") }); err == nil {
		t.Fatalf("expected rollback failure")
	}
	failMode = "query_err"
	if err := mgr.Within(ctx, uow.Options{Mode: uow.ReadWrite}, func(txCtx context.Context) error {
		ex, _ := Current(txCtx, true)
		if _, err := ex.Query(txCtx, "SELECT bad"); err == nil {
			t.Fatalf("expected query error")
		}
		if _, err := ex.Exec(txCtx, "INSERT INTO x VALUES(1)"); !errors.Is(err, uow.ErrRollbackOnly) {
			t.Fatal(err)
		}
		return nil
	}); !errors.Is(err, uow.ErrRollbackOnly) {
		t.Fatal(err)
	}
	if err := mgr.Within(ctx, uow.Options{Mode: uow.ReadWrite}, func(txCtx context.Context) error {
		ex, _ := Current(txCtx, true)
		// Scope mismatch on enter & errorRow.
		if _, err := ex.Exec(context.Background(), "INSERT INTO x VALUES(1)"); !errors.Is(err, uow.ErrScopeMismatch) {
			t.Fatalf("expected ErrScopeMismatch, got %v", err)
		}
		return nil
	}); !errors.Is(err, uow.ErrScopeMismatch) {
		t.Fatal(err)
	}
	if err := mgr.Within(ctx, uow.Options{Mode: uow.ReadWrite}, func(txCtx context.Context) error {
		ex, _ := Current(txCtx, true)
		if err := ex.QueryRow(context.Background(), "SELECT 1").Scan(new(int)); !errors.Is(err, uow.ErrScopeMismatch) {
			t.Fatalf("errorRow expected ErrScopeMismatch, got %v", err)
		}
		// rows.Close joins Rows.Err() with prior stored check error.
		ex.tx.mu.Lock()
		dr := &rows{Rows: &errRowsStub{errVal: errors.New("driver-err")}, executor: ex}
		prior := errors.New("prior-err")
		dr.appendErr(prior)
		dr.Close()
		if !errors.Is(dr.Err(), prior) || dr.Err().Error() == "" {
			t.Fatalf("rows.Close did not join errors: %v", dr.Err())
		}
		return errors.New("done")
	}); err == nil {
		t.Fatalf("expected query_err failure")
	}

	// Busy Prepare / Commit / Rollback (hijack path) + CommitFailureOutcome Unknown.
	failMode = ""
	if err := mgr.Within(ctx, uow.Options{Mode: uow.ReadWrite}, func(txCtx context.Context) error {
		tx, _ := executorVar.Current(txCtx)
		if tx.CommitFailureOutcome(errors.New("wire cut")) != uow.Unknown {
			t.Fatalf("wire cut must stay Unknown")
		}
		if tx.CommitFailureOutcome(pgx.ErrTxCommitRollback) != uow.RolledBack {
			t.Fatalf("ErrTxCommitRollback must classify RolledBack")
		}
		tx.mu.Lock()
		defer tx.mu.Unlock()
		if !errors.Is(tx.Prepare(txCtx), uow.ErrBusy) {
			t.Fatalf("busy Prepare expected ErrBusy")
		}
		if !errors.Is(tx.Commit(txCtx), uow.ErrBusy) {
			t.Fatalf("busy Commit expected ErrBusy")
		}
		if !errors.Is(tx.Rollback(txCtx), uow.ErrBusy) {
			t.Fatalf("busy Rollback expected ErrBusy")
		}
		return errors.New("cleanup")
	}); err == nil {
		t.Fatalf("expected error on busy hijack")
	}

	// 2. ScopeInventory.RequiredKinds unit tests (all branches).
	if _, err := (ScopeInventory{}).RequiredKinds(ctx); err == nil {
		t.Fatalf("nil pool accepted")
	}
	invMode := "ok"
	invPool, _ := newFakePGPool(t, func(sqlStr string) fakePGResult {
		switch {
		case strings.Contains(sqlStr, "row_security_active"):
			switch invMode {
			case "rls_err":
				return fakePGResult{pgErr: &pgconn.PgError{Code: "42P01", Message: "missing"}}
			case "rls_true":
				return fakePGResult{cols: []string{"row_security_active"}, colOIDs: []uint32{16}, rows: [][]string{{"t"}}, tag: "SELECT 1"}
			default:
				return fakePGResult{cols: []string{"row_security_active"}, colOIDs: []uint32{16}, rows: [][]string{{"f"}}, tag: "SELECT 1"}
			}
		case strings.Contains(sqlStr, "SELECT DISTINCT"):
			switch invMode {
			case "distinct_err":
				return fakePGResult{pgErr: &pgconn.PgError{Code: "42703", Message: "bad col"}}
			case "empty_kind":
				return fakePGResult{cols: []string{"scope_kind"}, colOIDs: []uint32{25}, rows: [][]string{{""}}, tag: "SELECT 1"}
			default:
				return fakePGResult{cols: []string{"scope_kind"}, colOIDs: []uint32{25}, rows: [][]string{{"tenant"}, {"org.organization"}, {"tenant"}}, tag: "SELECT 3"}
			}
		default:
			return defaultPGHandler(sqlStr)
		}
	})
	if _, err := (ScopeInventory{Pool: invPool, Tables: []OwnerTable{{Schema: ""}}}).RequiredKinds(ctx); err == nil {
		t.Fatalf("invalid table descriptor accepted")
	}
	inv := ScopeInventory{Pool: invPool, Tables: []OwnerTable{{Schema: "public", Table: "books", KindColumn: "scope_kind"}}}
	kinds, err := inv.RequiredKinds(ctx)
	if err != nil || len(kinds) != 2 || kinds[0] != "tenant" || kinds[1] != "org.organization" {
		t.Fatalf("RequiredKinds ok = %v err=%v", kinds, err)
	}
	for _, m := range []string{"rls_err", "rls_true", "distinct_err", "empty_kind"} {
		invMode = m
		if _, err := inv.RequiredKinds(ctx); err == nil {
			t.Fatalf("RequiredKinds(%s) unexpectedly succeeded", m)
		}
	}
}
