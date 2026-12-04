// Package database implements the driver-neutral durable Jobs queue across
// PostgreSQL, MySQL, and SQLite using *sql.DB, database.Current(ctx), and UOW.
package database

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"time"

	dbport "github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/platform/audit"
	"github.com/pangolin-framework/pangolin/platform/jobs"
	"github.com/pangolin-framework/pangolin/security/scope"
)

//go:embed migrations_postgres/*.sql
var migrationsPostgres embed.FS

//go:embed migrations_mysql/*.sql
var migrationsMySQL embed.FS

//go:embed migrations_sqlite/*.sql
var migrationsSQLite embed.FS

// MigrationsFor returns the Jobs SQL migrations rooted directly at the SQL
// files for engine (PostgreSQL, MySQL, or SQLite).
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

// Store implements jobs.Store plus transactional Enqueue, Cancel, Replay,
// Purge, and Stats across PostgreSQL, MySQL, and SQLite.
type Store struct {
	db        *sql.DB
	dialect   dbport.Dialect
	registry  *jobs.Registry
	policy    jobs.Policy
	authorize func(context.Context, string) error
}

var _ jobs.Store = (*Store)(nil)

func NewStore(db *sql.DB, dialect dbport.Dialect, registry *jobs.Registry, policy jobs.Policy, authorize func(context.Context, string) error) (*Store, error) {
	if db == nil || registry == nil || authorize == nil {
		return nil, jobs.ErrInvalid
	}
	if err := policy.Validate(); err != nil {
		return nil, err
	}
	return &Store{db: db, dialect: dialect.Effective(), registry: registry, policy: policy, authorize: authorize}, nil
}

func (s *Store) table() string         { return s.dialect.Table("pangolin_jobs", "jobs") }
func (s *Store) countersTable() string { return s.dialect.Table("pangolin_jobs", "queue_counters") }

func (s *Store) lockClause() string {
	if s.dialect.Engine == dbport.EngineSQLite {
		return ""
	}
	return " FOR UPDATE SKIP LOCKED"
}

// Enqueue derives ownership and attribution from a trusted binding and participates
// in its business UOW.
func (s *Store) Enqueue(ctx context.Context, j jobs.Job) (returned error) {
	defer func() {
		if returned != nil {
			uow.Fail(ctx, returned)
		}
	}()
	b, ok := scope.Current(ctx)
	if !ok || b.Ref != j.Owner || b.Principal != j.Actor {
		return scope.ErrDenied
	}
	if err := s.authorize(ctx, "jobs.enqueue"); err != nil {
		return err
	}
	if err := s.registry.Validate(j); err != nil {
		return err
	}
	if err := uow.Check(ctx, true); err != nil {
		return err
	}
	ex, err := dbport.Current(ctx)
	if err != nil {
		return err
	}
	d := s.dialect
	tbl := s.table()
	counterTbl := s.countersTable()
	// Atomically reserve one job slot under the database row write lock inside
	// the active UOW transaction. Avoids both O(N) COUNT(*) scans and
	// Read-Committed check-then-act races across concurrent connections/processes,
	// and stays unaffected by per-tenant PostgreSQL FORCE RLS visibility.
	if s.policy.MaxPending > 0 {
		reserveSQL := fmt.Sprintf(
			"UPDATE %s SET used_count = used_count + 1 WHERE queue = %s AND used_count < %s",
			counterTbl, d.Placeholder(1), d.Placeholder(2),
		)
		res, err := ex.Exec(ctx, reserveSQL, "jobs", s.policy.MaxPending)
		if err != nil {
			return err
		}
		if res.RowsAffected != 1 {
			return jobs.ErrCapacity
		}
	} else {
		incSQL := fmt.Sprintf(
			"UPDATE %s SET used_count = used_count + 1 WHERE queue = %s",
			counterTbl, d.Placeholder(1),
		)
		if _, err := ex.Exec(ctx, incSQL, "jobs"); err != nil {
			return err
		}
	}
	raw, err := json.Marshal(j)
	if err != nil {
		return err
	}
	hash := sha256.Sum256(raw)
	now := dbport.TimestampParam(d, time.Now().UTC())
	query := fmt.Sprintf(
		"INSERT INTO %s(id,tenant_id,scope_kind,scope_id,document,fingerprint,due_at,deadline,created_at) VALUES(%s)",
		tbl, d.Placeholders(1, 9),
	)
	_, err = ex.Exec(ctx, query, j.ID, b.Ref.TenantID, b.Ref.Kind, b.Ref.ID, raw, hash[:], dbport.TimestampParam(d, j.DueAt), dbport.TimestampParam(d, j.Deadline), now)
	return err
}

func rollbackSQL(tx *sql.Tx) {
	_ = tx.Rollback()
}

func (s *Store) Claim(ctx context.Context, name string) (*jobs.Claim, error) {
	if name == "" {
		return nil, jobs.ErrInvalid
	}
	//archguard:allow-raw-sql reason=infrastructure queue claim/read-snapshot transaction outside any business UOW
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer rollbackSQL(tx)
	d := s.dialect
	tbl := s.table()
	now := time.Now().UTC()
	nowParam := dbport.TimestampParam(d, now)

	selectSQL := fmt.Sprintf(
		"SELECT id,tenant_id,scope_kind,scope_id,document,fingerprint,attempts,deadline,cancel_requested FROM %s WHERE state IN('pending','processing') AND ((state='pending' AND due_at <= %s) OR (state='processing' AND locked_until <= %s)) ORDER BY due_at,id LIMIT 1%s",
		tbl, d.Placeholder(1), d.Placeholder(2), s.lockClause(),
	)
	var id string
	var ref scope.ScopeRef
	var raw, hash []byte
	var attempts int
	var rawDeadline, rawCancel any
	err = tx.QueryRowContext(ctx, selectSQL, nowParam, nowParam).Scan(&id, &ref.TenantID, &ref.Kind, &ref.ID, &raw, &hash, &attempts, &rawDeadline, &rawCancel)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, tx.Commit()
	}
	if err != nil {
		return nil, err
	}
	deadline, err := dbport.ParseTimestamp(rawDeadline)
	if err != nil {
		return nil, err
	}
	cancelRequested, err := dbport.ParseBool(rawCancel)
	if err != nil {
		return nil, err
	}

	token := rand.Text()
	nextState := "processing"
	var leaseToken any = token
	var lockedUntil any = dbport.TimestampParam(d, now.Add(s.policy.Lease))
	var finishedAt any
	nextAttempts := attempts + 1
	if cancelRequested {
		nextState = "cancelled"
		leaseToken = nil
		lockedUntil = nil
		finishedAt = nowParam
		nextAttempts = attempts
	} else if !deadline.After(now) || attempts >= s.policy.MaxAttempts {
		nextState = "dead"
		leaseToken = nil
		lockedUntil = nil
		finishedAt = nowParam
		nextAttempts = attempts
	}

	updateSQL := fmt.Sprintf(
		"UPDATE %s SET state=%s,lease_token=%s,locked_by=%s,locked_until=%s,finished_at=%s,attempts=%s WHERE id=%s AND state IN('pending','processing') AND ((state='pending' AND due_at <= %s) OR (state='processing' AND locked_until <= %s))",
		tbl, d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4), d.Placeholder(5), d.Placeholder(6), d.Placeholder(7), d.Placeholder(8), d.Placeholder(9),
	)
	res, err := tx.ExecContext(ctx, updateSQL, nextState, leaseToken, name, lockedUntil, finishedAt, nextAttempts, id, nowParam, nowParam)
	if err != nil {
		return nil, err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return nil, tx.Commit()
	}
	if nextState != "processing" {
		return nil, tx.Commit()
	}

	c := &jobs.Claim{Token: token, Attempts: nextAttempts}
	actual := sha256.Sum256(raw)
	if err = json.Unmarshal(raw, &c.Job); err != nil || string(actual[:]) != string(hash) || c.Job.Owner != ref || c.Job.ID != id {
		quarantineSQL := fmt.Sprintf(
			"UPDATE %s SET state='dead',last_error='JOB_DOCUMENT_INVALID',finished_at=%s,lease_token=NULL,locked_until=NULL WHERE lease_token=%s",
			tbl, d.Placeholder(1), d.Placeholder(2),
		)
		if _, qerr := tx.ExecContext(ctx, quarantineSQL, nowParam, token); qerr != nil {
			return nil, qerr
		}
		return nil, errors.Join(jobs.ErrInvalid, tx.Commit())
	}
	if err = tx.Commit(); err != nil {
		return nil, err
	}
	return c, nil
}

func (s *Store) Finish(ctx context.Context, c jobs.Claim, success bool, delay time.Duration, code string) error {
	d := s.dialect
	tbl := s.table()
	now := time.Now().UTC()
	nowParam := dbport.TimestampParam(d, now)
	state := "pending"
	if success {
		state = "succeeded"
	} else if c.Attempts >= s.policy.MaxAttempts || !c.Job.Deadline.After(now) {
		state = "dead"
	}
	if code != "" {
		code = "JOB_EXECUTION_FAILED"
	}

	//archguard:allow-raw-sql reason=infrastructure queue claim/read-snapshot transaction outside any business UOW
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer rollbackSQL(tx)

	var rawCancel any
	checkSQL := fmt.Sprintf(
		"SELECT cancel_requested FROM %s WHERE id=%s AND lease_token=%s AND state='processing' AND locked_until > %s",
		tbl, d.Placeholder(1), d.Placeholder(2), d.Placeholder(3),
	)
	err = tx.QueryRowContext(ctx, checkSQL, c.Job.ID, c.Token, nowParam).Scan(&rawCancel)
	if errors.Is(err, sql.ErrNoRows) {
		return jobs.ErrLeaseLost
	}
	if err != nil {
		return err
	}
	cancelRequested, err := dbport.ParseBool(rawCancel)
	if err != nil {
		return err
	}
	finalState := state
	if cancelRequested {
		finalState = "cancelled"
	}
	var finishedAt any
	if finalState == "cancelled" || finalState == "succeeded" || finalState == "dead" {
		finishedAt = nowParam
	}
	dueAt := dbport.TimestampParam(d, now.Add(delay))
	updateSQL := fmt.Sprintf(
		"UPDATE %s SET state=%s,due_at=%s,last_error=%s,lease_token=NULL,locked_until=NULL,finished_at=%s WHERE id=%s AND lease_token=%s AND state='processing' AND locked_until > %s",
		tbl, d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4), d.Placeholder(5), d.Placeholder(6), d.Placeholder(7),
	)
	res, err := tx.ExecContext(ctx, updateSQL, finalState, dueAt, code, finishedAt, c.Job.ID, c.Token, nowParam)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return jobs.ErrLeaseLost
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	if finalState == "cancelled" {
		return jobs.ErrCancelled
	}
	return nil
}

func (s *Store) Cancelled(ctx context.Context, c jobs.Claim) (bool, error) {
	d := s.dialect
	tbl := s.table()
	nowParam := dbport.TimestampParam(d, time.Now().UTC())
	query := fmt.Sprintf(
		"SELECT cancel_requested FROM %s WHERE id=%s AND lease_token=%s AND state='processing' AND locked_until > %s",
		tbl, d.Placeholder(1), d.Placeholder(2), d.Placeholder(3),
	)
	var rawCancel any
	err := s.db.QueryRowContext(ctx, query, c.Job.ID, c.Token, nowParam).Scan(&rawCancel)
	if errors.Is(err, sql.ErrNoRows) {
		return true, jobs.ErrLeaseLost
	}
	if err != nil {
		return false, err
	}
	return dbport.ParseBool(rawCancel)
}

func (s *Store) Release(ctx context.Context, c jobs.Claim) error {
	d := s.dialect
	tbl := s.table()
	now := time.Now().UTC()
	nowParam := dbport.TimestampParam(d, now)
	updateSQL := fmt.Sprintf(
		"UPDATE %s SET state=CASE WHEN cancel_requested=%s THEN 'cancelled' WHEN attempts >= %s OR deadline <= %s THEN 'dead' ELSE 'pending' END,due_at=%s,lease_token=NULL,locked_until=NULL,finished_at=CASE WHEN cancel_requested=%s OR attempts >= %s OR deadline <= %s THEN %s ELSE NULL END WHERE id=%s AND lease_token=%s AND state='processing' AND locked_until > %s",
		tbl, d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4), d.Placeholder(5), d.Placeholder(6), d.Placeholder(7), d.Placeholder(8), d.Placeholder(9), d.Placeholder(10), d.Placeholder(11),
	)
	res, err := s.db.ExecContext(ctx, updateSQL, true, s.policy.MaxAttempts, nowParam, nowParam, true, s.policy.MaxAttempts, nowParam, nowParam, c.Job.ID, c.Token, nowParam)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return jobs.ErrLeaseLost
	}
	return nil
}

// Cancel and Replay run inside a currently authorized owner UOW, with required
// audit in that same transaction. A replay never changes document or Job ID.
func (s *Store) Cancel(ctx context.Context, id, trace string) error {
	return s.manage(ctx, id, trace, false)
}
func (s *Store) Replay(ctx context.Context, id, trace string) error {
	return s.manage(ctx, id, trace, true)
}

func (s *Store) manage(ctx context.Context, id, trace string, replay bool) (returned error) {
	defer func() {
		if returned != nil {
			uow.Fail(ctx, returned)
		}
	}()
	action := "jobs.cancel"
	if replay {
		action = "jobs.replay"
	}
	if err := s.authorize(ctx, action); err != nil {
		return err
	}
	b, ok := scope.Current(ctx)
	if !ok {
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
	tbl := s.table()
	nowParam := dbport.TimestampParam(d, time.Now().UTC())
	var res dbport.ExecResult
	if replay {
		query := fmt.Sprintf(
			"UPDATE %s SET state='pending',cancel_requested=%s,attempts=0,due_at=%s,finished_at=NULL,last_error=NULL WHERE id=%s AND tenant_id=%s AND scope_kind=%s AND scope_id=%s AND state='dead' AND deadline > %s",
			tbl, d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4), d.Placeholder(5), d.Placeholder(6), d.Placeholder(7),
		)
		res, err = ex.Exec(ctx, query, false, nowParam, id, b.Ref.TenantID, b.Ref.Kind, b.Ref.ID, nowParam)
	} else {
		query := fmt.Sprintf(
			// finished_at must be assigned before state: MySQL evaluates SET
			// assignments left to right and later ones see updated columns.
			"UPDATE %s SET finished_at=CASE WHEN state='pending' THEN %s ELSE finished_at END,state=CASE WHEN state='pending' THEN 'cancelled' ELSE state END,cancel_requested=%s WHERE id=%s AND tenant_id=%s AND scope_kind=%s AND scope_id=%s AND state IN('pending','processing')",
			tbl, d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4), d.Placeholder(5), d.Placeholder(6),
		)
		res, err = ex.Exec(ctx, query, nowParam, true, id, b.Ref.TenantID, b.Ref.Kind, b.Ref.ID)
	}
	if err != nil {
		return err
	}
	if res.RowsAffected != 1 {
		return jobs.ErrInvalid
	}
	return audit.NewRecorder(d).Record(ctx, audit.Record{Action: action, Resource: id, Result: "accepted", Trace: trace})
}

// Purge removes terminal records only after the configured safe replay window
// and atomically releases their reserved capacity slots in the same transaction.
func (s *Store) Purge(ctx context.Context) (int64, error) {
	//archguard:allow-raw-sql reason=infrastructure queue purge and counter decrement transaction outside any business UOW
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer rollbackSQL(tx)
	d := s.dialect
	tbl := s.table()
	cutoff := dbport.TimestampParam(d, time.Now().UTC().Add(-s.policy.Retention))
	query := fmt.Sprintf("DELETE FROM %s WHERE state IN('succeeded','cancelled') AND finished_at < %s", tbl, d.Placeholder(1))
	res, err := tx.ExecContext(ctx, query, cutoff)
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
			s.countersTable(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3),
		)
		if _, err := tx.ExecContext(ctx, decSQL, deleted, deleted, "jobs"); err != nil {
			return 0, err
		}
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return deleted, nil
}

type Stats struct {
	Pending, Processing, Dead int64
	Oldest                    time.Duration
}

func (s *Store) Stats(ctx context.Context) (Stats, error) {
	var st Stats
	tbl := s.table()
	query := fmt.Sprintf(
		"SELECT COALESCE(SUM(CASE WHEN state='pending' THEN 1 ELSE 0 END),0),COALESCE(SUM(CASE WHEN state='processing' THEN 1 ELSE 0 END),0),COALESCE(SUM(CASE WHEN state='dead' THEN 1 ELSE 0 END),0),MIN(CASE WHEN state IN('pending','processing') THEN created_at ELSE NULL END) FROM %s",
		tbl,
	)
	var oldest any
	if err := s.db.QueryRowContext(ctx, query).Scan(&st.Pending, &st.Processing, &st.Dead, &oldest); err != nil {
		return st, err
	}
	if oldest != nil {
		if ts, err := dbport.ParseTimestamp(oldest); err == nil {
			if age := time.Since(ts); age > 0 {
				st.Oldest = age
			}
		}
	}
	return st, nil
}
