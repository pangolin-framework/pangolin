// Package database implements a cross-database persistent webhook.Store across
// PostgreSQL (with FORCE RLS), MySQL 8.4, and SQLite (migration 4700006_webhook.sql).
package database

import (
	"context"
	"database/sql"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"slices"
	"time"

	"github.com/pangolin-framework/pangolin/modules/webhook"
	dbport "github.com/pangolin-framework/pangolin/persistence/database"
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

func (s *Store) CreateSubscription(ctx context.Context, sub webhook.Subscription) error {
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
	_, err = s.DB.ExecContext(ctx, q,
		sub.ID, sub.TenantID, sub.ScopeKind, sub.ScopeID, sub.TargetURL, string(evJSON),
		sub.PrimarySecret, sub.SecondarySecret, secExp, sub.Active, sub.DisabledReason,
		sub.ConsecutiveFailures, dbport.TimestampParam(d, sub.CreatedAt.UTC()), dbport.TimestampParam(d, sub.UpdatedAt.UTC()),
	)
	return err
}

func (s *Store) GetSubscription(ctx context.Context, tenantID, id string) (webhook.Subscription, bool, error) {
	d := s.Dialect.Effective()
	q := fmt.Sprintf(
		"SELECT id, tenant_id, scope_kind, scope_id, target_url, events_json, primary_secret, secondary_secret, secondary_expires_at, active, disabled_reason, consecutive_failures, created_at, updated_at "+
			"FROM %s WHERE tenant_id = %s AND id = %s",
		s.subsTable(), d.Placeholder(1), d.Placeholder(2),
	)
	sub, err := scanSub(s.DB.QueryRowContext(ctx, q, tenantID, id))
	if errors.Is(err, sql.ErrNoRows) {
		return webhook.Subscription{}, false, nil
	}
	if err != nil {
		return webhook.Subscription{}, false, err
	}
	return sub, true, nil
}

func (s *Store) ListSubscriptions(ctx context.Context, tenantID string) ([]webhook.Subscription, error) {
	d := s.Dialect.Effective()
	q := fmt.Sprintf(
		"SELECT id, tenant_id, scope_kind, scope_id, target_url, events_json, primary_secret, secondary_secret, secondary_expires_at, active, disabled_reason, consecutive_failures, created_at, updated_at "+
			"FROM %s WHERE tenant_id = %s ORDER BY created_at DESC",
		s.subsTable(), d.Placeholder(1),
	)
	rows, err := s.DB.QueryContext(ctx, q, tenantID)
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
			"WHERE tenant_id = %s AND id = %s",
		s.subsTable(),
		d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4), d.Placeholder(5),
		d.Placeholder(6), d.Placeholder(7), d.Placeholder(8), d.Placeholder(9),
		d.Placeholder(10), d.Placeholder(11),
	)
	_, err = s.DB.ExecContext(ctx, q,
		sub.TargetURL, string(evJSON), sub.PrimarySecret, sub.SecondarySecret, secExp,
		sub.Active, sub.DisabledReason, sub.ConsecutiveFailures, dbport.TimestampParam(d, sub.UpdatedAt.UTC()),
		sub.TenantID, sub.ID,
	)
	return err
}

func (s *Store) DeleteSubscription(ctx context.Context, tenantID, id string) error {
	d := s.Dialect.Effective()
	q := fmt.Sprintf("DELETE FROM %s WHERE tenant_id = %s AND id = %s", s.subsTable(), d.Placeholder(1), d.Placeholder(2))
	_, err := s.DB.ExecContext(ctx, q, tenantID, id)
	return err
}

func (s *Store) FindActiveSubscriptions(ctx context.Context, tenantID, eventName string) ([]webhook.Subscription, error) {
	all, err := s.ListSubscriptions(ctx, tenantID)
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
	d := s.Dialect.Effective()
	var comp any
	if del.CompletedAt != nil {
		comp = dbport.TimestampParam(d, del.CompletedAt.UTC())
	}
	q := fmt.Sprintf(
		"INSERT INTO %s (id, subscription_id, tenant_id, event_name, payload_json, status, attempts, next_attempt_at, last_http_status, last_error, created_at, completed_at) VALUES (%s)",
		s.delTable(), d.Placeholders(1, 12),
	)
	_, err := s.DB.ExecContext(ctx, q,
		del.ID, del.SubscriptionID, del.TenantID, del.EventName, string(del.Payload),
		string(del.Status), del.Attempts, dbport.TimestampParam(d, del.NextAttemptAt.UTC()),
		del.LastHTTPStatus, del.LastError, dbport.TimestampParam(d, del.CreatedAt.UTC()), comp,
	)
	return err
}

func (s *Store) ListDueDeliveries(ctx context.Context, now time.Time, limit int) ([]webhook.Delivery, error) {
	d := s.Dialect.Effective()
	q := fmt.Sprintf(
		"SELECT id, subscription_id, tenant_id, event_name, payload_json, status, attempts, next_attempt_at, last_http_status, last_error, created_at, completed_at "+
			"FROM %s WHERE status = %s AND next_attempt_at <= %s ORDER BY next_attempt_at ASC LIMIT %s",
		s.delTable(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3),
	)
	rows, err := s.DB.QueryContext(ctx, q, string(webhook.DeliveryPending), dbport.TimestampParam(d, now.UTC()), limit)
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

func (s *Store) ListSubscriptionDeliveries(ctx context.Context, tenantID, subscriptionID string, limit int) ([]webhook.Delivery, error) {
	if limit <= 0 {
		limit = 50
	}
	d := s.Dialect.Effective()
	q := fmt.Sprintf(
		"SELECT id, subscription_id, tenant_id, event_name, payload_json, status, attempts, next_attempt_at, last_http_status, last_error, created_at, completed_at "+
			"FROM %s WHERE tenant_id = %s AND subscription_id = %s ORDER BY created_at DESC LIMIT %s",
		s.delTable(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3),
	)
	rows, err := s.DB.QueryContext(ctx, q, tenantID, subscriptionID, limit)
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

func (s *Store) UpdateDelivery(ctx context.Context, del webhook.Delivery) error {
	d := s.Dialect.Effective()
	var comp any
	if del.CompletedAt != nil {
		comp = dbport.TimestampParam(d, del.CompletedAt.UTC())
	}
	q := fmt.Sprintf(
		"UPDATE %s SET status = %s, attempts = %s, next_attempt_at = %s, last_http_status = %s, last_error = %s, completed_at = %s WHERE id = %s",
		s.delTable(),
		d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4), d.Placeholder(5), d.Placeholder(6), d.Placeholder(7),
	)
	_, err := s.DB.ExecContext(ctx, q,
		string(del.Status), del.Attempts, dbport.TimestampParam(d, del.NextAttemptAt.UTC()),
		del.LastHTTPStatus, del.LastError, comp, del.ID,
	)
	return err
}

func (s *Store) PruneDeliveries(ctx context.Context, completedBefore time.Time) (int64, error) {
	d := s.Dialect.Effective()
	q := fmt.Sprintf(
		"DELETE FROM %s WHERE status IN (%s, %s) AND completed_at IS NOT NULL AND completed_at < %s",
		s.delTable(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3),
	)
	res, err := s.DB.ExecContext(ctx, q, string(webhook.DeliverySucceeded), string(webhook.DeliveryDead), dbport.TimestampParam(d, completedBefore.UTC()))
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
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
	var rawNext, rawCreated, rawComp any
	if err := r.Scan(
		&del.ID, &del.SubscriptionID, &del.TenantID, &del.EventName, &payloadStr,
		&status, &del.Attempts, &rawNext, &del.LastHTTPStatus, &del.LastError,
		&rawCreated, &rawComp,
	); err != nil {
		return webhook.Delivery{}, err
	}
	del.Payload = json.RawMessage(payloadStr)
	del.Status = webhook.DeliveryStatus(status)
	if t, err := dbport.ParseTimestamp(rawNext); err == nil {
		del.NextAttemptAt = t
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
