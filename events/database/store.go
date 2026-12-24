package database

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"database/sql/driver"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"time"

	"github.com/pangolin-framework/pangolin/events/distributed"
	"github.com/pangolin-framework/pangolin/events/inbox"
	"github.com/pangolin-framework/pangolin/events/outbox"
	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/observability"
	dbport "github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/security/scope"
)

// ErrCapacity signals bounded outbox/inbox queue admission saturation (HTTP 429).
var ErrCapacity error = capacityError{}

type capacityError struct{}

func (capacityError) Error() string   { return "EVENT_CAPACITY_EXCEEDED" }
func (capacityError) Code() string    { return "EVENT_CAPACITY_EXCEEDED" }
func (capacityError) HTTPStatus() int { return 429 }

//go:embed migrations_postgres/*.sql
var migrationsPostgres embed.FS

//go:embed migrations_mysql/*.sql
var migrationsMySQL embed.FS

//go:embed migrations_sqlite/*.sql
var migrationsSQLite embed.FS

// MigrationsFor returns the Outbox/Inbox SQL migrations rooted directly at the
// SQL files for engine (PostgreSQL, MySQL, or SQLite).
func MigrationsFor(engine dbport.Engine) fs.FS {
	switch engine {
	case dbport.EngineMySQL:
		sub, _ := fs.Sub(migrationsMySQL, "migrations_mysql")
		return sub
	case dbport.EngineSQLite:
		sub, _ := fs.Sub(migrationsSQLite, "migrations_sqlite")
		return sub
	default:
		sub, _ := fs.Sub(migrationsPostgres, "migrations_postgres")
		return sub
	}
}

// Capacity bounds total retained rows in outbox and inbox queues when positive.
type Capacity struct{ Outbox, Inbox int }

// Store implements both outbox.Store and inbox.Store across PostgreSQL, MySQL,
// and SQLite using *sql.DB for worker queue operations and database.Current(ctx)
// for transactional operations inside an active Unit of Work.
type Store struct {
	db       *sql.DB
	dialect  dbport.Dialect
	policy   outbox.Policy
	capacity Capacity
	clock    clock.Clock
	rlsMode  dbport.RLSMode
}

var _ outbox.Store = (*Store)(nil)
var _ inbox.Store = (*Store)(nil)

// StoreOption customizes events database Store construction.
type StoreOption func(*Store)

// WithRLSMode configures whether PostgreSQL inbox Retry executes set_config.
func WithRLSMode(mode dbport.RLSMode) StoreOption {
	return func(s *Store) {
		s.rlsMode = mode
	}
}

func (s *Store) effectiveRLSMode() dbport.RLSMode {
	if s.rlsMode != "" {
		return s.rlsMode.Effective()
	}
	return s.dialect.EffectiveRLSMode()
}

// WithClock injects a deterministic Clock for outbox/inbox timestamps, leases,
// and retry schedules.
func WithClock(c clock.Clock) StoreOption {
	return func(s *Store) {
		if c != nil {
			s.clock = c
		}
	}
}

func NewStore(db *sql.DB, dialect dbport.Dialect, policy outbox.Policy, opts ...StoreOption) (*Store, error) {
	if db == nil {
		return nil, outbox.ErrUnavailable
	}
	if err := policy.Validate(); err != nil {
		return nil, err
	}
	s := &Store{db: db, dialect: dialect.Effective(), policy: policy}
	for _, opt := range opts {
		if opt != nil {
			opt(s)
		}
	}
	s.clock = clock.Effective(s.clock)
	return s, nil
}

func NewBoundedStore(db *sql.DB, dialect dbport.Dialect, policy outbox.Policy, capacity Capacity, opts ...StoreOption) (*Store, error) {
	if capacity.Outbox <= 0 || capacity.Inbox <= 0 {
		return nil, ErrCapacity
	}
	s, err := NewStore(db, dialect, policy, opts...)
	if err != nil {
		return nil, err
	}
	s.capacity = capacity
	return s, nil
}

func (s *Store) now() time.Time { return clock.Effective(s.clock).Now().UTC() }

func (s *Store) outboxTable() string   { return s.dialect.Table("pangolin_events", "outbox") }
func (s *Store) inboxTable() string    { return s.dialect.Table("pangolin_events", "inbox") }
func (s *Store) countersTable() string { return s.dialect.Table("pangolin_events", "queue_counters") }

func (s *Store) lockClause() string {
	if s.dialect.Engine == dbport.EngineSQLite {
		return ""
	}
	return " FOR UPDATE SKIP LOCKED"
}

func (s *Store) Append(ctx context.Context, e distributed.Envelope, raw []byte) error {
	encoded, encodeErr := distributed.Encode(e)
	if encodeErr != nil || !bytes.Equal(encoded, raw) {
		return errors.Join(inbox.ErrContentConflict, encodeErr)
	}
	b, ok := scope.Current(ctx)
	if !ok || b.Ref != (scope.ScopeRef{TenantID: e.TenantID, Kind: e.ScopeKind, ID: e.ScopeID}) {
		return scope.ErrDenied
	}
	if err := uow.Check(ctx, true); err != nil {
		return err
	}
	ex, err := dbport.Current(ctx)
	if err != nil {
		return err
	}
	d := s.dialect
	tbl := s.outboxTable()
	counterTbl := s.countersTable()
	// Atomically reserve one outbox slot under the database row write lock inside
	// the active UOW transaction. Avoids both O(N) COUNT(*) scans and Read-Committed
	// check-then-act races across concurrent connections/processes, and stays
	// unaffected by per-tenant PostgreSQL FORCE RLS visibility.
	if s.capacity.Outbox > 0 {
		reserveSQL := fmt.Sprintf(
			"UPDATE %s SET used_count = used_count + 1 WHERE queue = %s AND used_count < %s",
			counterTbl, d.Placeholder(1), d.Placeholder(2),
		)
		res, err := ex.Exec(ctx, reserveSQL, "outbox", s.capacity.Outbox)
		if err != nil {
			return err
		}
		if res.RowsAffected != 1 {
			return ErrCapacity
		}
	} else {
		incSQL := fmt.Sprintf(
			"UPDATE %s SET used_count = used_count + 1 WHERE queue = %s",
			counterTbl, d.Placeholder(1),
		)
		if _, err := ex.Exec(ctx, incSQL, "outbox"); err != nil {
			return err
		}
	}
	now := dbport.TimestampParam(d, s.now())
	query := fmt.Sprintf(
		"INSERT INTO %s(event_id,tenant_id,scope_kind,scope_id,envelope,next_attempt_at,created_at) VALUES(%s)",
		tbl, d.Placeholders(1, 7),
	)
	_, err = ex.Exec(ctx, query, e.ID, e.TenantID, e.ScopeKind, e.ScopeID, raw, now, now)
	return err
}

type txExecutor interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
	Commit() error
	Rollback() error
}

type sqliteImmediateTx struct {
	conn   *sql.Conn
	ctx    context.Context
	closed bool
}

func (t *sqliteImmediateTx) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	return t.conn.ExecContext(ctx, query, args...)
}

func (t *sqliteImmediateTx) QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row {
	return t.conn.QueryRowContext(ctx, query, args...)
}

func (t *sqliteImmediateTx) Commit() error {
	if t.closed {
		return sql.ErrTxDone
	}
	t.closed = true
	_, err := t.conn.ExecContext(context.WithoutCancel(t.ctx), "COMMIT")
	if err != nil {
		if _, rbErr := t.conn.ExecContext(context.WithoutCancel(t.ctx), "ROLLBACK"); rbErr != nil {
			_ = t.conn.Raw(func(any) error { return driver.ErrBadConn })
		} else {
			_ = t.conn.Close()
		}
		return err
	}
	return t.conn.Close()
}

func (t *sqliteImmediateTx) Rollback() error {
	if t.closed {
		return nil
	}
	t.closed = true
	_, err := t.conn.ExecContext(context.WithoutCancel(t.ctx), "ROLLBACK")
	if err != nil {
		_ = t.conn.Raw(func(any) error { return driver.ErrBadConn })
		return err
	}
	return t.conn.Close()
}

// beginWriteTx opens a write transaction. On SQLite it issues BEGIN IMMEDIATE
// on a dedicated *sql.Conn so concurrent Claim/Persist/Retry/Purge/Append
// transactions wait cleanly under busy_timeout instead of hitting immediate
// SQLITE_BUSY on a DEFERRED->RESERVED lock upgrade.
func (s *Store) beginWriteTx(ctx context.Context) (txExecutor, error) {
	if s.dialect.Engine == dbport.EngineSQLite {
		conn, err := s.db.Conn(ctx)
		if err != nil {
			return nil, err
		}
		if _, err := conn.ExecContext(ctx, "BEGIN IMMEDIATE"); err != nil {
			_ = conn.Close()
			return nil, err
		}
		return &sqliteImmediateTx{conn: conn, ctx: ctx}, nil
	}
	//archguard:allow-raw-sql reason=infrastructure queue claim/persist/retry/purge transaction outside any business UOW
	return s.db.BeginTx(ctx, nil)
}

func rollbackSQL(tx txExecutor) {
	_ = tx.Rollback()
}

func (s *Store) Claim(ctx context.Context, worker string, p outbox.Policy) (*outbox.Claim, error) {
	if worker == "" || p.Validate() != nil || p != s.policy {
		return nil, outbox.ErrUnavailable
	}
	tx, err := s.beginWriteTx(ctx)
	if err != nil {
		return nil, err
	}
	defer rollbackSQL(tx)
	d := s.dialect
	tbl := s.outboxTable()
	now := s.now()
	nowParam := dbport.TimestampParam(d, now)

	deadSQL := fmt.Sprintf(
		"UPDATE %s SET state='dead',lease_token=NULL,locked_until=NULL,last_error='MAX_ATTEMPTS' WHERE attempts >= %s AND ((state='processing' AND locked_until <= %s) OR state='pending')",
		tbl, d.Placeholder(1), d.Placeholder(2),
	)
	deadRes, err := tx.ExecContext(ctx, deadSQL, p.MaxAttempts, nowParam)
	if err != nil {
		return nil, err
	}
	if n, _ := deadRes.RowsAffected(); n > 0 {
		slog.ErrorContext(ctx, "outbox exhausted delivery attempts", "dead_count", n)
	}

	selectSQL := fmt.Sprintf(
		"SELECT event_id,envelope,attempts FROM %s WHERE attempts < %s AND ((state='pending' AND next_attempt_at <= %s) OR (state='processing' AND locked_until <= %s)) ORDER BY created_at,event_id LIMIT 1%s",
		tbl, d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), s.lockClause(),
	)
	var eventID string
	var raw []byte
	var attempts int
	err = tx.QueryRowContext(ctx, selectSQL, p.MaxAttempts, nowParam, nowParam).Scan(&eventID, &raw, &attempts)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, tx.Commit()
	}
	if err != nil {
		return nil, err
	}

	token := rand.Text()
	lockedUntil := dbport.TimestampParam(d, now.Add(p.Lease))
	updateSQL := fmt.Sprintf(
		"UPDATE %s SET state='processing',lease_token=%s,locked_by=%s,locked_until=%s,attempts=attempts+1 WHERE event_id=%s AND attempts < %s AND ((state='pending' AND next_attempt_at <= %s) OR (state='processing' AND locked_until <= %s))",
		tbl, d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4), d.Placeholder(5), d.Placeholder(6), d.Placeholder(7),
	)
	res, err := tx.ExecContext(ctx, updateSQL, token, worker, lockedUntil, eventID, p.MaxAttempts, nowParam, nowParam)
	if err != nil {
		return nil, err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return nil, tx.Commit()
	}
	e, err := distributed.Decode(raw)
	if err != nil {
		return nil, err
	}
	if err = tx.Commit(); err != nil {
		return nil, err
	}
	return &outbox.Claim{Envelope: e, Token: token, Attempts: attempts + 1}, nil
}

func (s *Store) Complete(ctx context.Context, c outbox.Claim, success bool, delay time.Duration, code string) error {
	d := s.dialect
	tbl := s.outboxTable()
	now := s.now()
	state := "pending"
	var sentAt any
	if success {
		state = "sent"
		sentAt = dbport.TimestampParam(d, now)
	} else if c.Attempts >= s.policy.MaxAttempts {
		state = "dead"
	}
	nextAttempt := dbport.TimestampParam(d, now.Add(delay))
	updateSQL := fmt.Sprintf(
		"UPDATE %s SET state=%s,last_error=%s,next_attempt_at=%s,lease_token=NULL,locked_until=NULL,sent_at=%s WHERE event_id=%s AND lease_token=%s AND state='processing'",
		tbl, d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4), d.Placeholder(5), d.Placeholder(6),
	)
	res, err := s.db.ExecContext(ctx, updateSQL, state, code, nextAttempt, sentAt, c.Envelope.ID, c.Token)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return outbox.ErrLeaseLost
	}
	return nil
}

func (s *Store) Persist(ctx context.Context, group string, e distributed.Envelope, raw []byte, producer string) error {
	if group == "" || producer == "" || producer != e.Producer {
		return scope.ErrDenied
	}
	encoded, encodeErr := distributed.Encode(e)
	if encodeErr != nil || !bytes.Equal(encoded, raw) {
		return errors.Join(inbox.ErrContentConflict, encodeErr)
	}
	tx, err := s.beginWriteTx(ctx)
	if err != nil {
		return err
	}
	defer rollbackSQL(tx)
	d := s.dialect
	tbl := s.inboxTable()
	counterTbl := s.countersTable()
	hash := sha256.Sum256(raw)
	now := dbport.TimestampParam(d, s.now())
	// Insert first inside tx so idempotent duplicates (RowsAffected == 0) never
	// touch capacity counters and succeed even when the queue is saturated.
	// For newly inserted rows (RowsAffected == 1), atomically reserve one slot in
	// queue_counters; if saturated, return ErrCapacity so defer rolls back the insert.
	insertSQL := d.InsertIgnoreSQL(tbl, []string{
		"consumer_group", "event_id", "tenant_id", "scope_kind", "scope_id",
		"envelope", "fingerprint", "verified_producer", "next_attempt_at", "created_at",
	})
	res, err := tx.ExecContext(ctx, insertSQL, group, e.ID, e.TenantID, e.ScopeKind, e.ScopeID, raw, hash[:], producer, now, now)
	if err != nil {
		return err
	}
	inserted, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if inserted == 1 {
		if s.capacity.Inbox > 0 {
			reserveSQL := fmt.Sprintf(
				"UPDATE %s SET used_count = used_count + 1 WHERE queue = %s AND used_count < %s",
				counterTbl, d.Placeholder(1), d.Placeholder(2),
			)
			cRes, err := tx.ExecContext(ctx, reserveSQL, "inbox", s.capacity.Inbox)
			if err != nil {
				return err
			}
			if n, _ := cRes.RowsAffected(); n != 1 {
				return ErrCapacity
			}
		} else {
			incSQL := fmt.Sprintf(
				"UPDATE %s SET used_count = used_count + 1 WHERE queue = %s",
				counterTbl, d.Placeholder(1),
			)
			if _, err := tx.ExecContext(ctx, incSQL, "inbox"); err != nil {
				return err
			}
		}
	}
	var stored, storedHash []byte
	var trusted string
	selectSQL := fmt.Sprintf(
		"SELECT envelope,fingerprint,verified_producer FROM %s WHERE consumer_group=%s AND event_id=%s",
		tbl, d.Placeholder(1), d.Placeholder(2),
	)
	if err := tx.QueryRowContext(ctx, selectSQL, group, e.ID).Scan(&stored, &storedHash, &trusted); err != nil {
		return err
	}
	if !bytes.Equal(raw, stored) || !bytes.Equal(hash[:], storedHash) || producer != trusted {
		return inbox.ErrContentConflict
	}
	if inserted == 0 {
		observability.Record(ctx, "inbox_duplicate")
	}
	return tx.Commit()
}

func (s *Store) Candidate(ctx context.Context, group string) (*inbox.Candidate, error) {
	list, err := s.Candidates(ctx, group, 1)
	if err != nil || len(list) == 0 {
		return nil, err
	}
	c := list[0]
	return &c, nil
}

// Candidates returns up to limit due pending inbox candidates for group so
// concurrent inbox workers can skip locked rows without head-of-line blocking.
func (s *Store) Candidates(ctx context.Context, group string, limit int) ([]inbox.Candidate, error) {
	if limit <= 0 {
		limit = 1
	}
	d := s.dialect
	tbl := s.inboxTable()
	now := dbport.TimestampParam(d, s.now())
	selectSQL := fmt.Sprintf(
		"SELECT event_id,envelope,verified_producer,version,fingerprint FROM %s WHERE consumer_group=%s AND state='pending' AND next_attempt_at <= %s ORDER BY created_at,event_id LIMIT %s",
		tbl, d.Placeholder(1), d.Placeholder(2), d.Placeholder(3),
	)
	rows, err := s.db.QueryContext(ctx, selectSQL, group, now, limit)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []inbox.Candidate
	for rows.Next() {
		c := inbox.Candidate{Group: group}
		var raw []byte
		if err := rows.Scan(&c.ID, &raw, &c.Producer, &c.Version, &c.Fingerprint); err != nil {
			return nil, err
		}
		c.Envelope, err = distributed.Decode(raw)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

func (s *Store) Lock(ctx context.Context, c inbox.Candidate) (bool, error) {
	if err := uow.Check(ctx, true); err != nil {
		return false, err
	}
	if b, ok := scope.Current(ctx); ok {
		if b.Ref != (scope.ScopeRef{TenantID: c.Envelope.TenantID, Kind: c.Envelope.ScopeKind, ID: c.Envelope.ScopeID}) {
			return false, scope.ErrDenied
		}
	}
	ex, err := dbport.Current(ctx)
	if err != nil {
		return false, err
	}
	d := s.dialect
	tbl := s.inboxTable()
	e := c.Envelope
	now := dbport.TimestampParam(d, s.now())
	selectSQL := fmt.Sprintf(
		"SELECT envelope,fingerprint,verified_producer FROM %s WHERE consumer_group=%s AND event_id=%s AND tenant_id=%s AND scope_kind=%s AND scope_id=%s AND state='pending' AND version=%s AND next_attempt_at <= %s%s",
		tbl, d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4), d.Placeholder(5), d.Placeholder(6), d.Placeholder(7), s.lockClause(),
	)
	var raw, hash []byte
	var producer string
	err = ex.QueryRow(ctx, selectSQL, c.Group, c.ID, e.TenantID, e.ScopeKind, e.ScopeID, c.Version, now).Scan(&raw, &hash, &producer)
	if errors.Is(err, dbport.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	encoded, err := distributed.Encode(e)
	if err != nil {
		return false, err
	}
	actualHash := sha256.Sum256(raw)
	if !bytes.Equal(raw, encoded) || !bytes.Equal(hash, actualHash[:]) || !bytes.Equal(hash, c.Fingerprint) || producer != c.Producer {
		return false, inbox.ErrContentConflict
	}
	return true, nil
}

func (s *Store) Processed(ctx context.Context, c inbox.Candidate) error {
	if err := uow.Check(ctx, true); err != nil {
		return err
	}
	ex, err := dbport.Current(ctx)
	if err != nil {
		return err
	}
	b, ok := scope.Current(ctx)
	if !ok || b.Ref != (scope.ScopeRef{TenantID: c.Envelope.TenantID, Kind: c.Envelope.ScopeKind, ID: c.Envelope.ScopeID}) {
		return scope.ErrDenied
	}
	d := s.dialect
	tbl := s.inboxTable()
	now := dbport.TimestampParam(d, s.now())
	updateSQL := fmt.Sprintf(
		"UPDATE %s SET state='processed',processed_at=%s,version=version+1 WHERE consumer_group=%s AND event_id=%s AND version=%s AND state='pending' AND fingerprint=%s AND tenant_id=%s AND scope_kind=%s AND scope_id=%s",
		tbl, d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4), d.Placeholder(5), d.Placeholder(6), d.Placeholder(7), d.Placeholder(8),
	)
	res, err := ex.Exec(ctx, updateSQL, now, c.Group, c.ID, c.Version, c.Fingerprint, b.Ref.TenantID, b.Ref.Kind, b.Ref.ID)
	if err == nil && res.RowsAffected != 1 {
		return inbox.ErrContentConflict
	}
	return err
}

func (s *Store) Retry(ctx context.Context, c inbox.Candidate, maxAttempts int, delay time.Duration) error {
	if maxAttempts <= 0 || delay < 0 || c.Group == "" || c.ID == "" {
		return inbox.ErrUnavailable
	}
	tx, err := s.beginWriteTx(ctx)
	if err != nil {
		return err
	}
	defer rollbackSQL(tx)
	d := s.dialect
	e := c.Envelope
	if d.Engine == dbport.EnginePostgres && s.effectiveRLSMode() == dbport.RLSEnforced {
		if _, err = tx.ExecContext(ctx, `SELECT set_config('app.tenant_id',$1,true),set_config('app.scope_kind',$2,true),set_config('app.scope_id',$3,true)`, e.TenantID, e.ScopeKind, e.ScopeID); err != nil {
			return err
		}
	}
	tbl := s.inboxTable()
	nextAttempt := dbport.TimestampParam(d, s.now().Add(delay))
	updateSQL := fmt.Sprintf(
		// state must be assigned before attempts: MySQL evaluates SET assignments
		// left to right and later ones see already-updated columns.
		"UPDATE %s SET state=CASE WHEN attempts+1 >= %s THEN 'dead' ELSE 'pending' END,attempts=attempts+1,next_attempt_at=%s,version=version+1 WHERE consumer_group=%s AND event_id=%s AND state='pending' AND version=%s AND fingerprint=%s",
		tbl, d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4), d.Placeholder(5), d.Placeholder(6),
	)
	if _, err = tx.ExecContext(ctx, updateSQL, maxAttempts, nextAttempt, c.Group, c.ID, c.Version, c.Fingerprint); err != nil {
		return err
	}
	return tx.Commit()
}

// Purge deletes confirmed terminal outbox (sent/dead) and inbox (processed/dead)
// rows strictly older than the respective non-zero cutoffs and atomically
// restores queue_counters capacity within the same database transaction.
func (s *Store) Purge(ctx context.Context, outboxBefore, inboxBefore time.Time) (int64, error) {
	if s == nil || s.db == nil || ctx == nil {
		return 0, outbox.ErrUnavailable
	}
	tx, err := s.beginWriteTx(ctx)
	if err != nil {
		return 0, err
	}
	defer rollbackSQL(tx)

	d := s.dialect
	counterTbl := s.countersTable()
	lockSuffix := ""
	if d.Engine != dbport.EngineSQLite {
		lockSuffix = " FOR UPDATE"
	}
	var totalDeleted int64

	if !outboxBefore.IsZero() {
		// Lock queue_counters BEFORE deleting from outbox so Purge matches
		// Append's lock order (queue_counters -> outbox), preventing deadlocks.
		var curUsed int64
		lockCounterSQL := fmt.Sprintf("SELECT used_count FROM %s WHERE queue = %s%s", counterTbl, d.Placeholder(1), lockSuffix)
		if err := tx.QueryRowContext(ctx, lockCounterSQL, "outbox").Scan(&curUsed); err != nil {
			return 0, err
		}
		cutoff := dbport.TimestampParam(d, outboxBefore.UTC())
		delSQL := fmt.Sprintf(
			"DELETE FROM %s WHERE state IN ('sent','dead') AND ((sent_at IS NOT NULL AND sent_at < %s) OR (sent_at IS NULL AND created_at < %s))",
			s.outboxTable(), d.Placeholder(1), d.Placeholder(2),
		)
		res, err := tx.ExecContext(ctx, delSQL, cutoff, cutoff)
		if err != nil {
			return 0, err
		}
		deleted, err := res.RowsAffected()
		if err != nil {
			return 0, err
		}
		if deleted > 0 {
			decSQL := fmt.Sprintf(
				"UPDATE %s SET used_count = CASE WHEN used_count > %s THEN used_count - %s ELSE 0 END WHERE queue = %s",
				counterTbl, d.Placeholder(1), d.Placeholder(2), d.Placeholder(3),
			)
			if _, err := tx.ExecContext(ctx, decSQL, deleted, deleted, "outbox"); err != nil {
				return 0, err
			}
			totalDeleted += deleted
		}
	}

	if !inboxBefore.IsZero() {
		var curUsed int64
		lockCounterSQL := fmt.Sprintf("SELECT used_count FROM %s WHERE queue = %s%s", counterTbl, d.Placeholder(1), lockSuffix)
		if err := tx.QueryRowContext(ctx, lockCounterSQL, "inbox").Scan(&curUsed); err != nil {
			return 0, err
		}
		cutoff := dbport.TimestampParam(d, inboxBefore.UTC())
		delSQL := fmt.Sprintf(
			"DELETE FROM %s WHERE state IN ('processed','dead') AND ((processed_at IS NOT NULL AND processed_at < %s) OR (processed_at IS NULL AND created_at < %s))",
			s.inboxTable(), d.Placeholder(1), d.Placeholder(2),
		)
		res, err := tx.ExecContext(ctx, delSQL, cutoff, cutoff)
		if err != nil {
			return 0, err
		}
		deleted, err := res.RowsAffected()
		if err != nil {
			return 0, err
		}
		if deleted > 0 {
			decSQL := fmt.Sprintf(
				"UPDATE %s SET used_count = CASE WHEN used_count > %s THEN used_count - %s ELSE 0 END WHERE queue = %s",
				counterTbl, d.Placeholder(1), d.Placeholder(2), d.Placeholder(3),
			)
			if _, err := tx.ExecContext(ctx, decSQL, deleted, deleted, "inbox"); err != nil {
				return 0, err
			}
			totalDeleted += deleted
		}
	}

	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return totalDeleted, nil
}
