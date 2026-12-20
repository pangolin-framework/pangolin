// Package database implements a cross-database persistent webhook.Store across
// PostgreSQL (with FORCE RLS), MySQL 8.4, and SQLite (migrations 4700006 + 4800034).
package database

import (
	"context"
	"crypto/rand"
	"database/sql"
	"database/sql/driver"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"slices"
	"strings"
	"time"

	"github.com/pangolin-framework/pangolin/modules/webhook"
	dbport "github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/uow"
)

//go:embed migrations_postgres/*.sql
var migrationsPostgres embed.FS

//go:embed migrations_mysql/*.sql
var migrationsMySQL embed.FS

//go:embed migrations_sqlite/*.sql
var migrationsSQLite embed.FS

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

type Store struct {
	DB      *sql.DB
	Dialect dbport.Dialect
}

func NewStore(db *sql.DB, dialect dbport.Dialect) (*Store, error) {
	if db == nil {
		return nil, webhook.ErrInvalid
	}
	return &Store{DB: db, Dialect: dialect.Effective()}, nil
}

func (s *Store) subsTable() string {
	return s.Dialect.Effective().Table("pangolin_webhook", "subscriptions")
}
func (s *Store) delTable() string {
	return s.Dialect.Effective().Table("pangolin_webhook", "deliveries")
}

type sqlRunner interface {
	exec(ctx context.Context, query string, args ...any) (int64, error)
	query(ctx context.Context, query string, args ...any) (dbport.Rows, error)
	queryRow(ctx context.Context, query string, args ...any) dbport.Row
}

type uowRunner struct{ e dbport.Executor }

func (r uowRunner) exec(ctx context.Context, q string, args ...any) (int64, error) {
	res, err := r.e.Exec(ctx, q, args...)
	return res.RowsAffected, err
}
func (r uowRunner) query(ctx context.Context, q string, args ...any) (dbport.Rows, error) {
	return r.e.Query(ctx, q, args...)
}
func (r uowRunner) queryRow(ctx context.Context, q string, args ...any) dbport.Row {
	return r.e.QueryRow(ctx, q, args...)
}

type stdRows struct{ *sql.Rows }

func (r stdRows) Close() { _ = r.Rows.Close() }

type stdDB interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

type stdRunner struct{ db stdDB }

func (r stdRunner) exec(ctx context.Context, q string, args ...any) (int64, error) {
	res, err := r.db.ExecContext(ctx, q, args...)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}
func (r stdRunner) query(ctx context.Context, q string, args ...any) (dbport.Rows, error) {
	rows, err := r.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	return stdRows{rows}, nil
}
func (r stdRunner) queryRow(ctx context.Context, q string, args ...any) dbport.Row {
	return r.db.QueryRowContext(ctx, q, args...)
}

func (s *Store) runner(ctx context.Context) (sqlRunner, bool, error) {
	ex, err := dbport.Current(ctx)
	if err == nil && ex != nil {
		return uowRunner{e: ex}, true, nil
	}
	if err != nil && !errors.Is(err, uow.ErrRequired) {
		return nil, false, err
	}
	return stdRunner{db: s.DB}, false, nil
}

// withWriteTx runs fn inside an atomic database write transaction outside any
// active business UOW. On SQLite it opens BEGIN IMMEDIATE on a dedicated
// *sql.Conn so concurrent dispatchers wait cleanly under busy_timeout instead
// of aborting with SQLITE_BUSY on a DEFERRED read->write lock upgrade.
func (s *Store) withWriteTx(ctx context.Context, fn func(sqlRunner) error) error {
	if s.Dialect.Effective().Engine == dbport.EngineSQLite {
		conn, err := s.DB.Conn(ctx)
		if err != nil {
			return err
		}
		if _, err := conn.ExecContext(ctx, "BEGIN IMMEDIATE"); err != nil {
			_ = conn.Close()
			return err
		}
		committed := false
		defer func() {
			if committed {
				return
			}
			if _, rbErr := conn.ExecContext(context.WithoutCancel(ctx), "ROLLBACK"); rbErr != nil {
				_ = conn.Raw(func(any) error { return driver.ErrBadConn })
				return
			}
			_ = conn.Close()
		}()
		if err := fn(stdRunner{db: conn}); err != nil {
			return err
		}
		if _, err := conn.ExecContext(context.WithoutCancel(ctx), "COMMIT"); err != nil {
			return err
		}
		committed = true
		return conn.Close()
	}
	// Read committed avoids MySQL next-key locks on the due queue scan. Row
	// locks plus the conditional lease update still serialize each delivery.
	//archguard:allow-raw-sql reason=infrastructure-webhook-atomic-write-tx
	tx, err := s.DB.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if err := fn(stdRunner{db: tx}); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) CreateSubscription(ctx context.Context, sub webhook.Subscription) error {
	r, _, err := s.runner(ctx)
	if err != nil {
		return err
	}
	d := s.Dialect.Effective()
	evJSON, err := json.Marshal(sub.Events)
	if err != nil {
		return err
	}
	var secExp any
	if sub.SecondaryExpiresAt != nil {
		secExp = dbport.TimestampParam(d, sub.SecondaryExpiresAt.UTC())
	}
	q := fmt.Sprintf(
		"INSERT INTO %s (id, tenant_id, scope_kind, scope_id, target_url, events_json, primary_secret, secondary_secret, secondary_expires_at, active, disabled_reason, consecutive_failures, created_at, updated_at) VALUES (%s)",
		s.subsTable(), d.Placeholders(1, 14),
	)
	_, err = r.exec(ctx, q,
		sub.ID, sub.TenantID, sub.ScopeKind, sub.ScopeID, sub.TargetURL, string(evJSON),
		sub.PrimarySecret, sub.SecondarySecret, secExp, sub.Active, sub.DisabledReason,
		sub.ConsecutiveFailures, dbport.TimestampParam(d, sub.CreatedAt.UTC()), dbport.TimestampParam(d, sub.UpdatedAt.UTC()),
	)
	return err
}

func (s *Store) GetSubscription(ctx context.Context, tenantID, scopeKind, scopeID, id string) (webhook.Subscription, bool, error) {
	r, _, err := s.runner(ctx)
	if err != nil {
		return webhook.Subscription{}, false, err
	}
	d := s.Dialect.Effective()
	q := fmt.Sprintf(
		"SELECT id, tenant_id, scope_kind, scope_id, target_url, events_json, primary_secret, secondary_secret, secondary_expires_at, active, disabled_reason, consecutive_failures, created_at, updated_at "+
			"FROM %s WHERE tenant_id = %s AND scope_kind = %s AND scope_id = %s AND id = %s",
		s.subsTable(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4),
	)
	sub, err := scanSub(r.queryRow(ctx, q, tenantID, scopeKind, scopeID, id))
	if errors.Is(err, sql.ErrNoRows) {
		return webhook.Subscription{}, false, nil
	}
	if err != nil {
		return webhook.Subscription{}, false, err
	}
	return sub, true, nil
}

func (s *Store) ListSubscriptions(ctx context.Context, tenantID, scopeKind, scopeID string) ([]webhook.Subscription, error) {
	r, _, err := s.runner(ctx)
	if err != nil {
		return nil, err
	}
	d := s.Dialect.Effective()
	q := fmt.Sprintf(
		"SELECT id, tenant_id, scope_kind, scope_id, target_url, events_json, primary_secret, secondary_secret, secondary_expires_at, active, disabled_reason, consecutive_failures, created_at, updated_at "+
			"FROM %s WHERE tenant_id = %s AND scope_kind = %s AND scope_id = %s ORDER BY created_at DESC",
		s.subsTable(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3),
	)
	rows, err := r.query(ctx, q, tenantID, scopeKind, scopeID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []webhook.Subscription
	for rows.Next() {
		sub, err := scanSub(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, sub)
	}
	return out, rows.Err()
}

func (s *Store) UpdateSubscription(ctx context.Context, sub webhook.Subscription) error {
	r, _, err := s.runner(ctx)
	if err != nil {
		return err
	}
	d := s.Dialect.Effective()
	evJSON, err := json.Marshal(sub.Events)
	if err != nil {
		return err
	}
	var secExp any
	if sub.SecondaryExpiresAt != nil {
		secExp = dbport.TimestampParam(d, sub.SecondaryExpiresAt.UTC())
	}
	q := fmt.Sprintf(
		"UPDATE %s SET target_url = %s, events_json = %s, primary_secret = %s, secondary_secret = %s, secondary_expires_at = %s, active = %s, disabled_reason = %s, consecutive_failures = %s, updated_at = %s "+
			"WHERE tenant_id = %s AND scope_kind = %s AND scope_id = %s AND id = %s",
		s.subsTable(),
		d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4), d.Placeholder(5),
		d.Placeholder(6), d.Placeholder(7), d.Placeholder(8), d.Placeholder(9),
		d.Placeholder(10), d.Placeholder(11), d.Placeholder(12), d.Placeholder(13),
	)
	_, err = r.exec(ctx, q,
		sub.TargetURL, string(evJSON), sub.PrimarySecret, sub.SecondarySecret, secExp,
		sub.Active, sub.DisabledReason, sub.ConsecutiveFailures, dbport.TimestampParam(d, sub.UpdatedAt.UTC()),
		sub.TenantID, sub.ScopeKind, sub.ScopeID, sub.ID,
	)
	return err
}

func (s *Store) DeleteSubscription(ctx context.Context, tenantID, scopeKind, scopeID, id string) error {
	r, inUOW, err := s.runner(ctx)
	if err != nil {
		return err
	}
	d := s.Dialect.Effective()
	qDelDeliveries := fmt.Sprintf(
		"DELETE FROM %s WHERE tenant_id = %s AND scope_kind = %s AND scope_id = %s AND subscription_id = %s",
		s.delTable(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4),
	)
	qDelSub := fmt.Sprintf(
		"DELETE FROM %s WHERE tenant_id = %s AND scope_kind = %s AND scope_id = %s AND id = %s",
		s.subsTable(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4),
	)
	run := func(r sqlRunner) error {
		if _, err := r.exec(ctx, qDelDeliveries, tenantID, scopeKind, scopeID, id); err != nil {
			return err
		}
		_, err := r.exec(ctx, qDelSub, tenantID, scopeKind, scopeID, id)
		return err
	}
	if inUOW {
		return run(r)
	}
	return s.withWriteTx(ctx, run)
}

func (s *Store) FindActiveSubscriptions(ctx context.Context, tenantID, scopeKind, scopeID, eventName string) ([]webhook.Subscription, error) {
	all, err := s.ListSubscriptions(ctx, tenantID, scopeKind, scopeID)
	if err != nil {
		return nil, err
	}
	var out []webhook.Subscription
	for _, sub := range all {
		if sub.Active && slices.Contains(sub.Events, eventName) {
			out = append(out, sub)
		}
	}
	return out, nil
}

func (s *Store) EnqueueDelivery(ctx context.Context, del webhook.Delivery) error {
	r, _, err := s.runner(ctx)
	if err != nil {
		return err
	}
	d := s.Dialect.Effective()
	var comp any
	if del.CompletedAt != nil {
		comp = dbport.TimestampParam(d, del.CompletedAt.UTC())
	}
	q := fmt.Sprintf(
		"INSERT INTO %s (id, subscription_id, tenant_id, scope_kind, scope_id, event_name, payload_json, status, attempts, next_attempt_at, lease_token, lease_until, last_http_status, last_error, created_at, completed_at) VALUES (%s)",
		s.delTable(), d.Placeholders(1, 16),
	)
	_, err = r.exec(ctx, q,
		del.ID, del.SubscriptionID, del.TenantID, del.ScopeKind, del.ScopeID, del.EventName, string(del.Payload),
		string(del.Status), del.Attempts, dbport.TimestampParam(d, del.NextAttemptAt.UTC()),
		"", nil,
		del.LastHTTPStatus, del.LastError, dbport.TimestampParam(d, del.CreatedAt.UTC()), comp,
	)
	return err
}

func (s *Store) ListDueDeliveries(ctx context.Context, now time.Time, limit int) ([]webhook.Delivery, error) {
	r, _, err := s.runner(ctx)
	if err != nil {
		return nil, err
	}
	d := s.Dialect.Effective()
	nowParam := dbport.TimestampParam(d, now.UTC())
	q := fmt.Sprintf(
		"SELECT id, subscription_id, tenant_id, scope_kind, scope_id, event_name, payload_json, status, attempts, next_attempt_at, lease_token, lease_until, last_http_status, last_error, created_at, completed_at "+
			"FROM %s WHERE status = %s AND next_attempt_at <= %s AND (lease_until IS NULL OR lease_until <= %s) ORDER BY next_attempt_at ASC LIMIT %s",
		s.delTable(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4),
	)
	rows, err := r.query(ctx, q, string(webhook.DeliveryPending), nowParam, nowParam, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []webhook.Delivery
	for rows.Next() {
		del, err := scanDel(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, del)
	}
	return out, rows.Err()
}

// ClaimDueDeliveries atomically claims up to limit due pending deliveries with
// a unique lease_token and lease_until so concurrent workers never double-deliver.
func (s *Store) ClaimDueDeliveries(ctx context.Context, now, leaseUntil time.Time, limit int) ([]webhook.Delivery, error) {
	if limit <= 0 {
		limit = 50
	}
	d := s.Dialect.Effective()
	nowParam := dbport.TimestampParam(d, now.UTC())
	untilParam := dbport.TimestampParam(d, leaseUntil.UTC())
	token := "whl_" + rand.Text()

	runClaim := func(r sqlRunner) ([]webhook.Delivery, error) {
		lockClause := ""
		if d.Engine == dbport.EnginePostgres || d.Engine == dbport.EngineMySQL {
			lockClause = " FOR UPDATE SKIP LOCKED"
		}
		qCand := fmt.Sprintf(
			"SELECT id FROM %s WHERE status = %s AND next_attempt_at <= %s AND (lease_until IS NULL OR lease_until <= %s) ORDER BY next_attempt_at ASC LIMIT %s%s",
			s.delTable(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4), lockClause,
		)
		rows, err := r.query(ctx, qCand, string(webhook.DeliveryPending), nowParam, nowParam, limit)
		if err != nil {
			return nil, err
		}
		var ids []string
		for rows.Next() {
			var id string
			if err := rows.Scan(&id); err != nil {
				rows.Close()
				return nil, err
			}
			ids = append(ids, id)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return nil, err
		}
		if len(ids) == 0 {
			return nil, nil
		}
		qClaim := fmt.Sprintf(
			"UPDATE %s SET lease_token = %s, lease_until = %s WHERE id = %s AND status = %s AND (lease_until IS NULL OR lease_until <= %s)",
			s.delTable(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4), d.Placeholder(5),
		)
		claimed := 0
		for _, id := range ids {
			aff, err := r.exec(ctx, qClaim, token, untilParam, id, string(webhook.DeliveryPending), nowParam)
			if err != nil {
				return nil, err
			}
			if aff > 0 {
				claimed++
			}
		}
		if claimed == 0 {
			return nil, nil
		}
		qLoad := fmt.Sprintf(
			"SELECT id, subscription_id, tenant_id, scope_kind, scope_id, event_name, payload_json, status, attempts, next_attempt_at, lease_token, lease_until, last_http_status, last_error, created_at, completed_at "+
				"FROM %s WHERE lease_token = %s ORDER BY next_attempt_at ASC",
			s.delTable(), d.Placeholder(1),
		)
		lrows, err := r.query(ctx, qLoad, token)
		if err != nil {
			return nil, err
		}
		defer lrows.Close()
		var out []webhook.Delivery
		for lrows.Next() {
			del, err := scanDel(lrows)
			if err != nil {
				return nil, err
			}
			out = append(out, del)
		}
		return out, lrows.Err()
	}

	r, inUOW, err := s.runner(ctx)
	if err != nil {
		return nil, err
	}
	if inUOW {
		return runClaim(r)
	}
	var out []webhook.Delivery
	err = s.withWriteTx(ctx, func(txr sqlRunner) error {
		var claimErr error
		out, claimErr = runClaim(txr)
		return claimErr
	})
	return out, err
}

// FinalizeDelivery atomically verifies the active unexpired lease on a pending
// delivery, updates delivery state (clearing lease_token/lease_until), and
// applies subscription circuit-breaker updates (including promoting the
// delivery to DeliveryDead when the circuit breaker opens) within a single
// database transaction.
func (s *Store) FinalizeDelivery(ctx context.Context, params webhook.FinalizeDeliveryParams) (webhook.FinalizeDeliveryResult, error) {
	del := params.Delivery
	if ctx == nil || strings.TrimSpace(del.ID) == "" || strings.TrimSpace(del.LeaseToken) == "" || params.Now.IsZero() {
		return webhook.FinalizeDeliveryResult{}, webhook.ErrInvalid
	}
	switch params.Outcome {
	case webhook.FinalizeSuccess, webhook.FinalizeRetryOnly, webhook.FinalizeDeadNoBreak:
	case webhook.FinalizeFailure:
		if params.CircuitBreakerThreshold <= 0 {
			return webhook.FinalizeDeliveryResult{}, webhook.ErrInvalid
		}
	default:
		return webhook.FinalizeDeliveryResult{}, webhook.ErrInvalid
	}
	d := s.Dialect.Effective()
	nowTS := dbport.TimestampParam(d, params.Now.UTC())

	run := func(r sqlRunner) (webhook.FinalizeDeliveryResult, error) {
		var comp any
		if del.CompletedAt != nil {
			comp = dbport.TimestampParam(d, del.CompletedAt.UTC())
		}
		// Step 1: Strictly fence by pending status, lease_token, AND unexpired lease_until.
		qDel := fmt.Sprintf(
			"UPDATE %s SET status = %s, attempts = %s, next_attempt_at = %s, lease_token = '', lease_until = NULL, last_http_status = %s, last_error = %s, completed_at = %s "+
				"WHERE id = %s AND status = %s AND lease_token = %s AND lease_until IS NOT NULL AND lease_until > %s",
			s.delTable(),
			d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4), d.Placeholder(5), d.Placeholder(6),
			d.Placeholder(7), d.Placeholder(8), d.Placeholder(9), d.Placeholder(10),
		)
		aff, err := r.exec(ctx, qDel,
			string(del.Status), del.Attempts, dbport.TimestampParam(d, del.NextAttemptAt.UTC()),
			del.LastHTTPStatus, del.LastError, comp,
			del.ID, string(webhook.DeliveryPending), del.LeaseToken, nowTS,
		)
		if err != nil {
			return webhook.FinalizeDeliveryResult{}, err
		}
		if aff == 0 {
			return webhook.FinalizeDeliveryResult{}, webhook.ErrLeaseLost
		}
		res := webhook.FinalizeDeliveryResult{
			FinalStatus: del.Status,
			SubActive:   true,
		}

		// Step 2: Apply circuit breaker transition inside the SAME transaction.
		switch params.Outcome {
		case webhook.FinalizeSuccess:
			qSub := fmt.Sprintf(
				"UPDATE %s SET consecutive_failures = 0, updated_at = %s WHERE tenant_id = %s AND scope_kind = %s AND scope_id = %s AND id = %s AND consecutive_failures > 0",
				s.subsTable(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4), d.Placeholder(5),
			)
			if _, err := r.exec(ctx, qSub, nowTS, del.TenantID, del.ScopeKind, del.ScopeID, del.SubscriptionID); err != nil {
				return webhook.FinalizeDeliveryResult{}, err
			}
		case webhook.FinalizeFailure:
			qSel := fmt.Sprintf(
				"SELECT active, consecutive_failures FROM %s WHERE tenant_id = %s AND scope_kind = %s AND scope_id = %s AND id = %s",
				s.subsTable(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4),
			)
			if d.Engine == dbport.EnginePostgres || d.Engine == dbport.EngineMySQL {
				qSel += " FOR UPDATE"
			}
			var rawActive any
			var prevFailures int
			if err := r.queryRow(ctx, qSel, del.TenantID, del.ScopeKind, del.ScopeID, del.SubscriptionID).Scan(&rawActive, &prevFailures); err != nil {
				if errors.Is(err, sql.ErrNoRows) {
					res.SubActive = false
				} else {
					return webhook.FinalizeDeliveryResult{}, err
				}
			} else {
				wasActive, err := dbport.ParseBool(rawActive)
				if err != nil {
					return webhook.FinalizeDeliveryResult{}, err
				}
				// Order SET clauses (disabled_reason -> active -> consecutive_failures) so
				// MySQL left-to-right SET evaluation matches PostgreSQL and SQLite identically.
				qUpd := fmt.Sprintf(
					"UPDATE %s SET "+
						"disabled_reason = CASE WHEN active = %s AND consecutive_failures + 1 >= %s THEN 'circuit_breaker' ELSE disabled_reason END, "+
						"active = CASE WHEN consecutive_failures + 1 >= %s THEN %s ELSE active END, "+
						"consecutive_failures = consecutive_failures + 1, "+
						"updated_at = %s "+
						"WHERE tenant_id = %s AND scope_kind = %s AND scope_id = %s AND id = %s",
					s.subsTable(),
					d.Placeholder(1), d.Placeholder(2),
					d.Placeholder(3), d.Placeholder(4),
					d.Placeholder(5),
					d.Placeholder(6), d.Placeholder(7), d.Placeholder(8), d.Placeholder(9),
				)
				if _, err := r.exec(ctx, qUpd, true, params.CircuitBreakerThreshold, params.CircuitBreakerThreshold, false, nowTS, del.TenantID, del.ScopeKind, del.ScopeID, del.SubscriptionID); err != nil {
					return webhook.FinalizeDeliveryResult{}, err
				}
				var rawAfter any
				var afterFailures int
				if err := r.queryRow(ctx, qSel, del.TenantID, del.ScopeKind, del.ScopeID, del.SubscriptionID).Scan(&rawAfter, &afterFailures); err != nil {
					return webhook.FinalizeDeliveryResult{}, err
				}
				nowActive, err := dbport.ParseBool(rawAfter)
				if err != nil {
					return webhook.FinalizeDeliveryResult{}, err
				}
				res.SubActive = nowActive
				res.CircuitOpened = wasActive && !nowActive
			}
			if !res.SubActive && res.FinalStatus != webhook.DeliveryDead {
				qDead := fmt.Sprintf(
					"UPDATE %s SET status = %s, completed_at = %s WHERE id = %s",
					s.delTable(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3),
				)
				if _, err := r.exec(ctx, qDead, string(webhook.DeliveryDead), nowTS, del.ID); err != nil {
					return webhook.FinalizeDeliveryResult{}, err
				}
				res.FinalStatus = webhook.DeliveryDead
			}
		}
		return res, nil
	}

	r, inUOW, err := s.runner(ctx)
	if err != nil {
		return webhook.FinalizeDeliveryResult{}, err
	}
	if inUOW {
		if err := uow.Check(ctx, true); err != nil {
			return webhook.FinalizeDeliveryResult{}, err
		}
		res, runErr := run(r)
		if runErr != nil {
			if sc, ok := uow.Current(ctx); ok {
				if markErr := sc.SetRollbackOnly(runErr); markErr != nil {
					runErr = errors.Join(runErr, markErr)
				}
			}
		}
		return res, runErr
	}
	var out webhook.FinalizeDeliveryResult
	err = s.withWriteTx(ctx, func(txr sqlRunner) error {
		var runErr error
		out, runErr = run(txr)
		return runErr
	})
	return out, err
}

func (s *Store) ListSubscriptionDeliveries(ctx context.Context, tenantID, scopeKind, scopeID, subscriptionID string, limit int) ([]webhook.Delivery, error) {
	if limit <= 0 {
		limit = 50
	}
	r, _, err := s.runner(ctx)
	if err != nil {
		return nil, err
	}
	d := s.Dialect.Effective()
	q := fmt.Sprintf(
		"SELECT id, subscription_id, tenant_id, scope_kind, scope_id, event_name, payload_json, status, attempts, next_attempt_at, lease_token, lease_until, last_http_status, last_error, created_at, completed_at "+
			"FROM %s WHERE tenant_id = %s AND scope_kind = %s AND scope_id = %s AND subscription_id = %s ORDER BY created_at DESC LIMIT %s",
		s.delTable(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4), d.Placeholder(5),
	)
	rows, err := r.query(ctx, q, tenantID, scopeKind, scopeID, subscriptionID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []webhook.Delivery
	for rows.Next() {
		del, err := scanDel(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, del)
	}
	return out, rows.Err()
}

// RenewDeliveryLease extends lease_until for an actively leased pending delivery,
// returning webhook.ErrLeaseLost if the lease already expired or was taken over.
func (s *Store) RenewDeliveryLease(ctx context.Context, id, leaseToken string, now, leaseUntil time.Time) error {
	if strings.TrimSpace(id) == "" || strings.TrimSpace(leaseToken) == "" || !leaseUntil.After(now) {
		return webhook.ErrInvalid
	}
	r, inUOW, err := s.runner(ctx)
	if err != nil {
		return err
	}
	if inUOW {
		if err := uow.Check(ctx, true); err != nil {
			return err
		}
		return s.renewDeliveryLeaseWith(ctx, r, id, leaseToken, now, leaseUntil)
	}
	return s.withWriteTx(ctx, func(txRunner sqlRunner) error {
		return s.renewDeliveryLeaseWith(ctx, txRunner, id, leaseToken, now, leaseUntil)
	})
}

func (s *Store) renewDeliveryLeaseWith(ctx context.Context, r sqlRunner, id, leaseToken string, now, leaseUntil time.Time) error {
	d := s.Dialect.Effective()
	q := fmt.Sprintf(
		"UPDATE %s SET lease_until = %s WHERE id = %s AND status = %s AND lease_token = %s AND lease_until > %s",
		s.delTable(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4), d.Placeholder(5),
	)
	aff, err := r.exec(ctx, q,
		dbport.TimestampParam(d, leaseUntil.UTC()), id, string(webhook.DeliveryPending), leaseToken, dbport.TimestampParam(d, now.UTC()),
	)
	if err != nil {
		return err
	}
	if aff == 0 {
		// Under MySQL clientFoundRows=false, renewing with an identical lease_until
		// reports 0 affected rows even when the lease is actively held. Verify the
		// live row state and expiry with a locking current read (FOR UPDATE) before
		// declaring ErrLeaseLost.
		sel := fmt.Sprintf(
			"SELECT status, lease_token, lease_until FROM %s WHERE id = %s",
			s.delTable(), d.Placeholder(1),
		)
		if d.Engine != dbport.EngineSQLite {
			sel += " FOR UPDATE"
		}
		var (
			status      string
			curToken    string
			curUntilRaw any
		)
		if err := r.queryRow(ctx, sel, id).Scan(&status, &curToken, &curUntilRaw); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return webhook.ErrLeaseLost
			}
			return err
		}
		if webhook.DeliveryStatus(status) != webhook.DeliveryPending || curToken != leaseToken || curUntilRaw == nil {
			return webhook.ErrLeaseLost
		}
		curUntil, err := dbport.ParseTimestamp(curUntilRaw)
		if err != nil {
			return err
		}
		if !curUntil.After(now.UTC()) {
			return webhook.ErrLeaseLost
		}
	}
	return nil
}

func (s *Store) PruneDeliveries(ctx context.Context, completedBefore time.Time) (int64, error) {
	r, _, err := s.runner(ctx)
	if err != nil {
		return 0, err
	}
	d := s.Dialect.Effective()
	q := fmt.Sprintf(
		"DELETE FROM %s WHERE status IN (%s, %s) AND completed_at IS NOT NULL AND completed_at < %s",
		s.delTable(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3),
	)
	return r.exec(ctx, q, string(webhook.DeliverySucceeded), string(webhook.DeliveryDead), dbport.TimestampParam(d, completedBefore.UTC()))
}

func scanSub(r dbport.Row) (webhook.Subscription, error) {
	var sub webhook.Subscription
	var evJSON string
	var rawSecExp, rawActive, rawCreated, rawUpdated any
	if err := r.Scan(
		&sub.ID, &sub.TenantID, &sub.ScopeKind, &sub.ScopeID, &sub.TargetURL, &evJSON,
		&sub.PrimarySecret, &sub.SecondarySecret, &rawSecExp, &rawActive, &sub.DisabledReason,
		&sub.ConsecutiveFailures, &rawCreated, &rawUpdated,
	); err != nil {
		return webhook.Subscription{}, err
	}
	_ = json.Unmarshal([]byte(evJSON), &sub.Events)
	if b, err := dbport.ParseBool(rawActive); err == nil {
		sub.Active = b
	}
	if rawSecExp != nil {
		if t, err := dbport.ParseTimestamp(rawSecExp); err == nil {
			sub.SecondaryExpiresAt = &t
		}
	}
	if t, err := dbport.ParseTimestamp(rawCreated); err == nil {
		sub.CreatedAt = t
	}
	if t, err := dbport.ParseTimestamp(rawUpdated); err == nil {
		sub.UpdatedAt = t
	}
	return sub, nil
}

func scanDel(r dbport.Row) (webhook.Delivery, error) {
	var del webhook.Delivery
	var payloadStr, status string
	var rawNext, rawLeaseUntil, rawCreated, rawComp any
	if err := r.Scan(
		&del.ID, &del.SubscriptionID, &del.TenantID, &del.ScopeKind, &del.ScopeID, &del.EventName, &payloadStr,
		&status, &del.Attempts, &rawNext, &del.LeaseToken, &rawLeaseUntil, &del.LastHTTPStatus, &del.LastError,
		&rawCreated, &rawComp,
	); err != nil {
		return webhook.Delivery{}, err
	}
	del.Payload = json.RawMessage(payloadStr)
	del.Status = webhook.DeliveryStatus(status)
	if t, err := dbport.ParseTimestamp(rawNext); err == nil {
		del.NextAttemptAt = t
	}
	if rawLeaseUntil != nil {
		if t, err := dbport.ParseTimestamp(rawLeaseUntil); err == nil {
			del.LeaseUntil = &t
		}
	}
	if t, err := dbport.ParseTimestamp(rawCreated); err == nil {
		del.CreatedAt = t
	}
	if rawComp != nil {
		if t, err := dbport.ParseTimestamp(rawComp); err == nil {
			del.CompletedAt = &t
		}
	}
	return del, nil
}

var _ webhook.Store = (*Store)(nil)
