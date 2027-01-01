package database

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"io"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/persistence/uow"
)

func TestBuildOptimisticUpdateRejectsOwnerAndVersionColumns(t *testing.T) {
	ctx := trustedContext(t, "t-1")

	scopeSpec := QuerySpec{Table: "books", OwnerMode: OwnerModeScopeAware}
	for _, badCol := range []string{
		"tenant_id", "TENANT_ID", " Tenant_ID ",
		"scope_kind", "SCOPE_KIND", " scope_kind ",
		"scope_id", "SCOPE_ID", "\tscope_id\n",
		"version", "VERSION", " Version ",
	} {
		if _, _, err := scopeSpec.BuildOptimisticUpdate(ctx, PostgresDialect, []ColumnValue{{Column: badCol, Value: "evil"}}, "", 1); !errors.Is(err, ErrInvalidQuerySpec) {
			t.Fatalf("ScopeAware BuildOptimisticUpdate accepted forbidden column %q: err=%v", badCol, err)
		}
	}
	if _, _, err := scopeSpec.BuildOptimisticUpdate(ctx, PostgresDialect, []ColumnValue{{Column: "REV", Value: 99}}, "rev", 1); !errors.Is(err, ErrInvalidQuerySpec) {
		t.Fatalf("BuildOptimisticUpdate accepted custom versionCol case-insensitive override: %v", err)
	}
	if _, _, err := scopeSpec.BuildOptimisticUpdate(ctx, PostgresDialect, []ColumnValue{{Column: "title", Value: "ok"}}, "tenant_id", 1); !errors.Is(err, ErrInvalidQuerySpec) {
		t.Fatalf("BuildOptimisticUpdate accepted owner column as versionCol: %v", err)
	}

	tenantSpec := QuerySpec{Table: "tenant_books", OwnerMode: OwnerModeTenantOnly}
	for _, badCol := range []string{"tenant_id", " TENANT_ID ", "version", "VERSION"} {
		if _, _, err := tenantSpec.BuildOptimisticUpdate(ctx, MySQLDialect, []ColumnValue{{Column: badCol, Value: "evil"}}, "", 1); !errors.Is(err, ErrInvalidQuerySpec) {
			t.Fatalf("TenantOnly BuildOptimisticUpdate accepted forbidden column %q: err=%v", badCol, err)
		}
	}
	// Non-owner column (including scope_id in a TenantOnly table) is permitted.
	if _, _, err := tenantSpec.BuildOptimisticUpdate(ctx, MySQLDialect, []ColumnValue{{Column: "scope_id", Value: "ok"}}, "", 1); err != nil {
		t.Fatalf("TenantOnly BuildOptimisticUpdate rejected non-owner column: %v", err)
	}
}

func TestEntityMetaBuildInsertRejectsOwnerColumnsAndSoftDeleteUsesTimestampParam(t *testing.T) {
	ctx := trustedContext(t, "t-1")

	scopeMeta := MustEntityMeta[*testBookEntity](EntityConfig{
		Table:     "books",
		OwnerMode: OwnerModeScopeAware,
	})
	for _, badCol := range []string{"tenant_id", "TENANT_ID", " scope_kind ", "SCOPE_ID"} {
		if _, _, err := scopeMeta.BuildInsert(ctx, PostgresDialect, []ColumnValue{{Column: "id", Value: "1"}, {Column: badCol, Value: "other"}}); !errors.Is(err, ErrInvalidQuerySpec) {
			t.Fatalf("BuildInsert accepted owner column %q: %v", badCol, err)
		}
		if _, _, err := scopeMeta.BuildInsertIgnore(ctx, SQLiteDialect, []ColumnValue{{Column: "id", Value: "1"}, {Column: badCol, Value: "other"}}); !errors.Is(err, ErrInvalidQuerySpec) {
			t.Fatalf("BuildInsertIgnore accepted owner column %q: %v", badCol, err)
		}
	}

	tenantMeta := MustEntityMeta[plainEntity](EntityConfig{
		Table:     "tenant_items",
		OwnerMode: OwnerModeTenantOnly,
	})
	if _, _, err := tenantMeta.BuildInsert(ctx, MySQLDialect, []ColumnValue{{Column: " TENANT_ID ", Value: "other"}}); !errors.Is(err, ErrInvalidQuerySpec) {
		t.Fatalf("TenantOnly BuildInsert accepted tenant_id: %v", err)
	}

	// BuildSoftDelete must use TimestampParam(d, deletedAt): ISO-8601 UTC string for SQLite, UTC time.Time for PG/MySQL.
	loc := time.FixedZone("UTC+8", 8*3600)
	ts := time.Date(2026, 12, 5, 18, 30, 45, 123456000, loc)
	_, sqliteArgs, err := scopeMeta.BuildSoftDelete(ctx, SQLiteDialect, ts, "admin", 1, func(w *WhereBuilder) { w.Eq("id", "b1") })
	if err != nil {
		t.Fatalf("SQLite BuildSoftDelete: %v", err)
	}
	gotStr, ok := sqliteArgs[0].(string)
	if !ok {
		t.Fatalf("SQLite BuildSoftDelete arg[0] type = %T, want formatted UTC string", sqliteArgs[0])
	}
	if gotStr != "2026-12-05T10:30:45.123456000Z" {
		t.Fatalf("SQLite BuildSoftDelete timestamp = %q, want 2026-12-05T10:30:45.123456000Z", gotStr)
	}

	_, pgArgs, err := scopeMeta.BuildSoftDelete(ctx, PostgresDialect, ts, "admin", 1, func(w *WhereBuilder) { w.Eq("id", "b1") })
	if err != nil {
		t.Fatalf("PG BuildSoftDelete: %v", err)
	}
	gotTime, ok := pgArgs[0].(time.Time)
	if !ok || gotTime.Location() != time.UTC || !gotTime.Equal(ts) {
		t.Fatalf("PG BuildSoftDelete arg[0] = %#v, want UTC time.Time", pgArgs[0])
	}
}

// hardeningDriver exercises sql.go cursor close errors, LastInsertId unsupported
// drivers, singleRow drain-before-unlock on uow.Check failure, and pooled Release.
type hardeningConfig struct {
	lastInsertErr error
	rowsCloseErr  error
	rowsNextErr   error
	onRowsClose   func()
}

var (
	hardeningMu   sync.Mutex
	hardeningCfgs = map[string]*hardeningConfig{}
)

type hardeningDriver struct{}

func (hardeningDriver) Open(name string) (driver.Conn, error) {
	hardeningMu.Lock()
	cfg := hardeningCfgs[name]
	hardeningMu.Unlock()
	if cfg == nil {
		cfg = &hardeningConfig{}
	}
	return &hardeningConn{cfg: cfg}, nil
}

type hardeningConn struct{ cfg *hardeningConfig }

func (c *hardeningConn) Prepare(string) (driver.Stmt, error) { return &hardeningStmt{cfg: c.cfg}, nil }
func (c *hardeningConn) Close() error                        { return nil }
func (c *hardeningConn) Begin() (driver.Tx, error)           { return hardeningTx{}, nil }

type hardeningTx struct{}

func (hardeningTx) Commit() error   { return nil }
func (hardeningTx) Rollback() error { return nil }

type hardeningStmt struct{ cfg *hardeningConfig }

func (s *hardeningStmt) Close() error  { return nil }
func (s *hardeningStmt) NumInput() int { return -1 }
func (s *hardeningStmt) Exec([]driver.Value) (driver.Result, error) {
	return hardeningResult{lastInsertErr: s.cfg.lastInsertErr}, nil
}
func (s *hardeningStmt) Query([]driver.Value) (driver.Rows, error) {
	return &hardeningRows{cfg: s.cfg}, nil
}

type hardeningResult struct{ lastInsertErr error }

func (r hardeningResult) LastInsertId() (int64, error) {
	if r.lastInsertErr != nil {
		return 0, r.lastInsertErr
	}
	return 7, nil
}
func (r hardeningResult) RowsAffected() (int64, error) { return 1, nil }

type hardeningRows struct {
	cfg    *hardeningConfig
	yields int
	closed bool
}

func (r *hardeningRows) Columns() []string { return []string{"v"} }
func (r *hardeningRows) Close() error {
	if !r.closed {
		r.closed = true
		if r.cfg.onRowsClose != nil {
			r.cfg.onRowsClose()
		}
	}
	return r.cfg.rowsCloseErr
}
func (r *hardeningRows) Next(dest []driver.Value) error {
	if r.yields == 0 {
		r.yields++
		dest[0] = int64(1)
		return nil
	}
	if r.cfg.rowsNextErr != nil {
		return r.cfg.rowsNextErr
	}
	return io.EOF
}

func init() { sql.Register("database-hardening", hardeningDriver{}) }

func newHardeningResource(t *testing.T, name string, cfg *hardeningConfig) *SQLResource {
	t.Helper()
	hardeningMu.Lock()
	hardeningCfgs[name] = cfg
	hardeningMu.Unlock()
	db, err := sql.Open("database-hardening", name)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	db.SetMaxOpenConns(2)
	r, err := NewSQLResource(db, SQLConfig{
		Backend:       "hardening",
		Key:           name,
		Capabilities:  Capabilities{Backend: "hardening"},
		Dialect:       QuestionDialect,
		Isolation:     func(uow.Isolation) (sql.IsolationLevel, error) { return sql.LevelDefault, nil },
		ReadOnly:      func(uow.AccessMode) bool { return false },
		CommitOutcome: func(error) uow.Outcome { return uow.Unknown },
	})
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestViewExecLastInsertIdBestEffort(t *testing.T) {
	r := newHardeningResource(t, "last-insert-unsupported", &hardeningConfig{
		lastInsertErr: errors.New("LastInsertId is not supported by this driver"),
	})
	m, _ := uow.NewManager(r, faultDefaults())
	ctx := trustedContext(t, "tenant-a")

	err := m.Within(ctx, uow.Options{Mode: uow.ReadWrite}, func(c context.Context) error {
		ex, err := Current(c)
		if err != nil {
			return err
		}
		res, err := ex.Exec(c, "INSERT INTO t VALUES (1)")
		if err != nil {
			return err
		}
		if res.RowsAffected != 1 || res.LastInsertID != 0 {
			t.Fatalf("unexpected ExecResult: %+v", res)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("Exec failed when LastInsertId was unsupported: %v", err)
	}
}

func TestCursorNextCheckErrorAndCloseErrorPreserved(t *testing.T) {
	closeSentinel := errors.New("driver-rows-close-failed")
	r := newHardeningResource(t, "cursor-close-err", &hardeningConfig{
		rowsCloseErr: closeSentinel,
	})
	m, _ := uow.NewManager(r, faultDefaults())
	ctx := trustedContext(t, "tenant-a")

	// 1. Driver rows.Close() error is stored in c.Err() and poisons UOW.
	var captured Rows
	err := m.Within(ctx, uow.Options{Mode: uow.ReadWrite}, func(c context.Context) error {
		ex, err := Current(c)
		if err != nil {
			return err
		}
		rows, err := ex.Query(c, "SELECT 1")
		if err != nil {
			return err
		}
		captured = rows
		if !rows.Next() {
			t.Fatalf("expected first row")
		}
		var v int64
		if err := rows.Scan(&v); err != nil {
			return err
		}
		rows.Close()
		if !errors.Is(rows.Err(), closeSentinel) {
			t.Fatalf("rows.Err() = %v, want closeSentinel", rows.Err())
		}
		return nil
	})
	if !errors.Is(err, uow.ErrRollbackOnly) {
		t.Fatalf("cursor close error did not poison UOW: %v", err)
	}
	_ = captured

	// 2. When uow.Check fails inside Next() (canceled work ctx), Next() stores the check error AND joins closeErr
	// without racing database/sql's background awaitDone goroutine on stmtCtx.
	var rowsAfterCancel Rows
	err = m.Within(ctx, uow.Options{Mode: uow.ReadWrite}, func(c context.Context) error {
		ex, err := Current(c)
		if err != nil {
			return err
		}
		rows, err := ex.Query(c, "SELECT 1")
		if err != nil {
			return err
		}
		rowsAfterCancel = rows
		canceledWork, cancelWork := context.WithCancel(c)
		cancelWork()
		cur := rows.(*cursor)
		origWork := cur.binding.work
		cur.binding.work = canceledWork
		ok := rows.Next()
		cur.binding.work = origWork
		if ok {
			t.Fatalf("Next() returned true after context canceled")
		}
		if !errors.Is(rows.Err(), context.Canceled) {
			t.Fatalf("rows.Err() missing context.Canceled: %v", rows.Err())
		}
		if !errors.Is(rows.Err(), closeSentinel) {
			t.Fatalf("rows.Err() missing closeSentinel: %v", rows.Err())
		}
		return nil
	})
	if !errors.Is(err, uow.ErrRollbackOnly) {
		t.Fatalf("expected uow.ErrRollbackOnly from Within after cursor close error, got %v", err)
	}
	_ = rowsAfterCancel
}

func TestSingleRowScanDrainsBeforeUnlockOnCheckFailure(t *testing.T) {
	var sess *session
	var lockedDuringClose atomic.Bool
	var closedCount atomic.Int32

	r := newHardeningResource(t, "row-drain-before-unlock", &hardeningConfig{
		onRowsClose: func() {
			closedCount.Add(1)
			if sess != nil {
				// If TryLock fails, sess.mu is STILL held when driver rows close!
				if sess.mu.TryLock() {
					sess.mu.Unlock()
					lockedDuringClose.Store(false)
				} else {
					lockedDuringClose.Store(true)
				}
			}
		},
	})
	m, _ := uow.NewManager(r, faultDefaults())
	cancelCtx, cancel := context.WithCancel(trustedContext(t, "tenant-a"))

	err := m.Within(cancelCtx, uow.Options{Mode: uow.ReadWrite}, func(c context.Context) error {
		b, _ := executorVar.Current(c)
		sess = b.(*session)
		ex, err := Current(c)
		if err != nil {
			return err
		}
		row := ex.QueryRow(c, "SELECT 1")
		cancel()
		var v int64
		scanErr := row.Scan(&v)
		if !errors.Is(scanErr, context.Canceled) {
			t.Fatalf("row.Scan after cancel = %v, want context.Canceled", scanErr)
		}
		if v != 0 {
			t.Fatalf("caller dest was mutated on canceled Scan: %d", v)
		}
		return scanErr
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("Within = %v, want context.Canceled", err)
	}
	if closedCount.Load() != 1 {
		t.Fatalf("driver rows close count = %d, want 1", closedCount.Load())
	}
	if !lockedDuringClose.Load() {
		t.Fatalf("session.mu was unlocked BEFORE underlying *sql.Row was drained/closed")
	}
	requireIdlePool(t, r)
}

func TestSessionPooledReleaseCleansBusyCursorAndReturnsBusyWhenStuck(t *testing.T) {
	var closed atomic.Bool
	r := newHardeningResource(t, "pooled-release", &hardeningConfig{
		onRowsClose: func() { closed.Store(true) },
	})
	m, _ := uow.NewManager(r, faultDefaults())
	ctx := trustedContext(t, "tenant-a")

	// 1. Pooled non-transactional UOW with abandoned unread cursor: Release cleans it up!
	err := m.Within(ctx, uow.Options{Mode: uow.ReadOnly, Transaction: uow.NonTransactional}, func(c context.Context) error {
		ex, err := Current(c)
		if err != nil {
			return err
		}
		_, err = ex.Query(c, "SELECT 1")
		return err
	})
	if !errors.Is(err, uow.ErrBusy) {
		t.Fatalf("abandoned pooled cursor expected ErrBusy, got %v", err)
	}
	if !closed.Load() {
		t.Fatalf("pooled Release did not close abandoned cursor")
	}
	requireIdlePoolSoon(t, r)

	// 2. Pooled session with mutex held outside cleanup: Release returns ErrBusy when still locked.
	stuck := &session{resource: r, pooled: true}
	stuck.mu.Lock()
	defer stuck.mu.Unlock()
	if err := stuck.Release(nil); !errors.Is(err, uow.ErrBusy) {
		t.Fatalf("stuck pooled session Release(nil) = %v, want ErrBusy", err)
	}
}

func FuzzQuerySpecBuildAndIdentifiers(f *testing.F) {
	f.Add("books", "b", "title", "id", "tenant_id", "version", int64(1), 10, 0, uint8(0))
	f.Add(`my"table`, `a"b`, "status", "title", "SCOPE_ID", "rev", int64(5), 100, 20, uint8(1))
	f.Add("items`1", "i`1", "name", "bad; DROP TABLE x", "scope_kind", "VERSION", int64(0), -1, -5, uint8(2))
	f.Add(" ", "", " ", "created", "  TENANT_ID  ", "", int64(-3), 101, 5, uint8(3))

	ctx := func() context.Context {
		// Trusted context built once via NewTenantResolver.
		res := newTestScopeContext("fuzz-tenant")
		return res
	}()
	dialects := []Dialect{PostgresDialect, MySQLDialect, SQLiteDialect}

	f.Fuzz(func(t *testing.T, table, alias, col, sortField, updCol, verCol string, expectedVer int64, limit, offset int, modeSelector uint8) {
		d := dialects[int(modeSelector)%len(dialects)]
		mode := OwnerModeScopeAware
		if (modeSelector & 1) == 1 {
			mode = OwnerModeTenantOnly
		}

		// Identifier quoting MUST never panic and MUST escape embedded delimiter quotes.
		quoted := d.Identifier(table)
		if d.Engine == EnginePostgres {
			if !strings.HasPrefix(quoted, `"`) || !strings.HasSuffix(quoted, `"`) {
				t.Fatalf("PG identifier not double-quoted: %q", quoted)
			}
		} else {
			if !strings.HasPrefix(quoted, "`") || !strings.HasSuffix(quoted, "`") {
				t.Fatalf("MySQL/SQLite identifier not backtick-quoted: %q", quoted)
			}
		}

		// BuildSelect invariants.
		spec := QuerySpec{
			Table:            table,
			Alias:            alias,
			Columns:          []string{col},
			OwnerMode:        mode,
			SoftDeleteColumn: "deleted_at",
			AllowedSorts:     map[string]string{"id": "id", "title": "title"},
			Sorts:            []SortField{{Field: sortField}},
			Limit:            limit,
			Offset:           offset,
			Lock:             RowLock((modeSelector >> 2) % 8),
		}
		selSQL, _, selErr := spec.BuildSelect(ctx, d)
		switch {
		case !spec.Lock.Valid():
			if selErr == nil {
				t.Fatalf("invalid row lock %d accepted: %s", spec.Lock, selSQL)
			}
		case d.Engine == EngineSQLite && spec.Lock > RowLockShare:
			if selErr == nil {
				t.Fatalf("sqlite accepted wait option %d: %s", spec.Lock, selSQL)
			}
		case selErr == nil && spec.Lock != RowLockNone:
			clause, _ := d.RowLockClause(spec.Lock)
			if !strings.HasSuffix(selSQL, clause) {
				t.Fatalf("locked select missing trailing %q: %s", clause, selSQL)
			}
			if d.Engine == EngineSQLite && (strings.HasSuffix(selSQL, " FOR UPDATE") || strings.HasSuffix(selSQL, " FOR SHARE")) {
				t.Fatalf("sqlite rendered a row-lock clause: %s", selSQL)
			}
		}
		if selErr == nil {
			if !strings.Contains(selSQL, "tenant_id") {
				t.Fatalf("valid BuildSelect missing tenant_id predicate: %s", selSQL)
			}
			if mode == OwnerModeScopeAware && (!strings.Contains(selSQL, "scope_kind") || !strings.Contains(selSQL, "scope_id")) {
				t.Fatalf("ScopeAware BuildSelect missing scope predicates: %s", selSQL)
			}
			if _, allowed := spec.AllowedSorts[sortField]; !allowed {
				t.Fatalf("disallowed sort field %q accepted: %s", sortField, selSQL)
			}
			if offset > DefaultMaxOffset {
				t.Fatalf("offset %d exceeding DefaultMaxOffset %d accepted: %s", offset, DefaultMaxOffset, selSQL)
			}
		}

		// KeysetAfter invariants: mismatched sort/disallowed field/non-zero offset MUST fail closed.
		ksSpec := spec
		ksSpec.KeysetAfter = []KeysetBound{{Field: sortField, Desc: true, Value: "k"}}
		if _, _, ksErr := ksSpec.BuildSelect(ctx, d); ksErr == nil {
			if offset > 0 {
				t.Fatalf("keyset + offset=%d accepted", offset)
			}
			if _, allowed := ksSpec.AllowedSorts[sortField]; !allowed {
				t.Fatalf("disallowed keyset field %q accepted", sortField)
			}
		}

		// BuildOptimisticUpdate invariants: owner columns and version column MUST fail closed.
		_, _, updErr := spec.BuildOptimisticUpdate(ctx, d, []ColumnValue{{Column: updCol, Value: "v"}}, verCol, expectedVer)
		trimmedUpd := strings.TrimSpace(updCol)
		effVer := strings.TrimSpace(verCol)
		if effVer == "" {
			effVer = "version"
		}
		if expectedVer <= 0 && updErr == nil {
			t.Fatalf("expectedVer=%d accepted", expectedVer)
		}
		if (isProtectedOwnerColumn(trimmedUpd, mode) || strings.EqualFold(trimmedUpd, effVer)) && updErr == nil {
			t.Fatalf("forbidden update column %q (ver=%q, mode=%d) accepted", updCol, effVer, mode)
		}

		// EntityMeta.BuildInsert invariants: owner columns MUST fail closed.
		if strings.TrimSpace(table) != "" {
			meta, err := NewEntityMeta[plainEntity](EntityConfig{Table: table, OwnerMode: mode})
			if err != nil {
				t.Fatalf("NewEntityMeta(%q): %v", table, err)
			}
			_, _, insErr := meta.BuildInsert(ctx, d, []ColumnValue{{Column: updCol, Value: "v"}})
			if isProtectedOwnerColumn(trimmedUpd, mode) && !errors.Is(insErr, ErrInvalidQuerySpec) {
				t.Fatalf("BuildInsert accepted owner column %q (mode=%d): err=%v", updCol, mode, insErr)
			}
		}
	})
}

func newTestScopeContext(tenant string) context.Context {
	// Helper that avoids requiring *testing.T inside Fuzz setup.
	var t testing.T
	return trustedContext(&t, tenant)
}
