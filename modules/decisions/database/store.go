// Package database implements dialect-neutral persistence for
// modules/decisions DecisionLogRecords across PostgreSQL (FORCE RLS),
// MySQL 8.4 (utf8mb4_bin), and SQLite (4970001).
package database

import (
	"context"
	"database/sql"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"

	"github.com/pangolin-framework/pangolin/modules/decisions"
	dbport "github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/security/scope"
)

//go:embed migrations_postgres/*.sql
var migrationsPostgres embed.FS

//go:embed migrations_mysql/*.sql
var migrationsMySQL embed.FS

//go:embed migrations_sqlite/*.sql
var migrationsSQLite embed.FS

// MigrationsFor returns the decisions SQL migrations for engine.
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

// Store persists DecisionLogRecords across PostgreSQL, MySQL, and SQLite.
type Store struct {
	DB      *sql.DB
	Dialect dbport.Dialect
}

var _ decisions.LogStore = (*Store)(nil)

// NewStore validates db and returns a decisions log Store.
func NewStore(db *sql.DB, dialect dbport.Dialect) (*Store, error) {
	if db == nil {
		return nil, decisions.ErrInvalid
	}
	return &Store{DB: db, Dialect: dialect.Effective()}, nil
}

func (s *Store) table() string {
	return s.Dialect.Effective().Table("pangolin_decisions", "decision_logs")
}

func (s *Store) readExec(ctx context.Context) (func(string, ...any) dbport.Row, func(string, ...any) (dbport.Rows, error), error) {
	if ex, err := dbport.Current(ctx); err == nil {
		return func(q string, args ...any) dbport.Row { return ex.QueryRow(ctx, q, args...) },
			func(q string, args ...any) (dbport.Rows, error) { return ex.Query(ctx, q, args...) }, nil
	} else if !errors.Is(err, uow.ErrRequired) {
		return nil, nil, err
	}
	return func(q string, args ...any) dbport.Row { return s.DB.QueryRowContext(ctx, q, args...) },
		func(q string, args ...any) (dbport.Rows, error) {
			rows, err := s.DB.QueryContext(ctx, q, args...)
			if err != nil {
				return nil, err
			}
			return stdRows{rows}, nil
		}, nil
}

type stdRows struct{ *sql.Rows }

func (r stdRows) Close() { _ = r.Rows.Close() }

func optJSON(raw json.RawMessage) any {
	if len(raw) == 0 {
		return nil
	}
	return string(raw)
}

// InsertLog writes one redacted DecisionLogRecord inside an active writable UOW.
func (s *Store) InsertLog(ctx context.Context, rec decisions.DecisionLogRecord) error {
	if rec.DecisionID == "" || rec.DecisionName == "" {
		return decisions.ErrInvalid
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
	d := s.Dialect.Effective()
	var conf any
	if rec.Confidence != nil {
		conf = *rec.Confidence
	}
	q := fmt.Sprintf(
		"INSERT INTO %s (tenant_id, scope_kind, scope_id, decision_id, parent_decision_id, decision_name, provider, model_version, resolution_source, determined, confidence, undetermined_code, undetermined_message, input_redacted, output_redacted, duration_ms, created_at) VALUES (%s)",
		s.table(), d.Placeholders(1, 17),
	)
	_, err = ex.Exec(ctx, q,
		b.Ref.TenantID, b.Ref.Kind, b.Ref.ID,
		rec.DecisionID, rec.ParentDecisionID, rec.DecisionName,
		rec.Provider, rec.ModelVersion, string(rec.ResolutionSource),
		rec.Determined, conf, string(rec.UndeterminedCode), rec.UndeterminedMsg,
		optJSON(rec.InputRedacted), optJSON(rec.OutputRedacted),
		rec.DurationMS, dbport.TimestampParam(d, rec.CreatedAt.UTC()),
	)
	if dbport.IsUniqueViolation(err) {
		return decisions.ErrConflict
	}
	return err
}

// GetLog fetches one redacted decision log strictly inside the caller's scope.
func (s *Store) GetLog(ctx context.Context, decisionID string) (decisions.DecisionLogRecord, bool, error) {
	b, ok := scope.Current(ctx)
	if !ok {
		return decisions.DecisionLogRecord{}, false, scope.ErrDenied
	}
	qr, _, err := s.readExec(ctx)
	if err != nil {
		return decisions.DecisionLogRecord{}, false, err
	}
	d := s.Dialect.Effective()
	q := fmt.Sprintf(
		"SELECT tenant_id, scope_kind, scope_id, decision_id, parent_decision_id, decision_name, provider, model_version, resolution_source, determined, confidence, undetermined_code, undetermined_message, input_redacted, output_redacted, duration_ms, created_at FROM %s WHERE tenant_id = %s AND scope_kind = %s AND scope_id = %s AND decision_id = %s",
		s.table(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4),
	)
	rec, err := scanLog(qr(q, b.Ref.TenantID, b.Ref.Kind, b.Ref.ID, decisionID))
	if errors.Is(err, dbport.ErrNoRows) || errors.Is(err, sql.ErrNoRows) {
		return decisions.DecisionLogRecord{}, false, nil
	}
	if err != nil {
		return decisions.DecisionLogRecord{}, false, err
	}
	return rec, true, nil
}

// ListLogs lists redacted decision logs inside the caller's scope ordered newest first.
func (s *Store) ListLogs(ctx context.Context, filter decisions.LogFilter) ([]decisions.DecisionLogRecord, error) {
	b, ok := scope.Current(ctx)
	if !ok {
		return nil, scope.ErrDenied
	}
	limit := filter.Limit
	if limit <= 0 {
		limit = 50
	}
	if limit > 500 {
		limit = 500
	}
	offset := filter.Offset
	if offset < 0 {
		offset = 0
	}
	_, qfn, err := s.readExec(ctx)
	if err != nil {
		return nil, err
	}
	d := s.Dialect.Effective()
	wb := dbport.NewWhereBuilder(d, "")
	wb.Eq("tenant_id", b.Ref.TenantID).Eq("scope_kind", b.Ref.Kind).Eq("scope_id", b.Ref.ID)
	if filter.DecisionName != "" {
		wb.Eq("decision_name", filter.DecisionName)
	}
	if filter.DeterminedOnly != nil {
		wb.Eq("determined", *filter.DeterminedOnly)
	}
	whereSQL, args, err := wb.Build()
	if err != nil {
		return nil, err
	}
	args = append(args, limit, offset)
	q := fmt.Sprintf(
		"SELECT tenant_id, scope_kind, scope_id, decision_id, parent_decision_id, decision_name, provider, model_version, resolution_source, determined, confidence, undetermined_code, undetermined_message, input_redacted, output_redacted, duration_ms, created_at FROM %s WHERE %s ORDER BY created_at DESC, decision_id DESC LIMIT %s OFFSET %s",
		s.table(), whereSQL, d.Placeholder(len(args)-1), d.Placeholder(len(args)),
	)
	rows, err := qfn(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []decisions.DecisionLogRecord
	for rows.Next() {
		rec, err := scanLog(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, rec)
	}
	return out, rows.Err()
}

func scanLog(r interface{ Scan(...any) error }) (decisions.DecisionLogRecord, error) {
	var (
		rec           decisions.DecisionLogRecord
		src, code     string
		conf          sql.NullFloat64
		inRed, outRed sql.NullString
		rawAt         any
	)
	if err := r.Scan(
		&rec.TenantID, &rec.ScopeKind, &rec.ScopeID,
		&rec.DecisionID, &rec.ParentDecisionID, &rec.DecisionName,
		&rec.Provider, &rec.ModelVersion, &src,
		&rec.Determined, &conf, &code, &rec.UndeterminedMsg,
		&inRed, &outRed, &rec.DurationMS, &rawAt,
	); err != nil {
		return decisions.DecisionLogRecord{}, err
	}
	rec.ResolutionSource = decisions.ResolutionSource(src)
	rec.UndeterminedCode = decisions.UndeterminedCode(code)
	if conf.Valid {
		v := conf.Float64
		rec.Confidence = &v
	}
	if inRed.Valid && inRed.String != "" {
		rec.InputRedacted = json.RawMessage(inRed.String)
	}
	if outRed.Valid && outRed.String != "" {
		rec.OutputRedacted = json.RawMessage(outRed.String)
	}
	at, err := dbport.ParseTimestamp(rawAt)
	if err != nil {
		return decisions.DecisionLogRecord{}, err
	}
	rec.CreatedAt = at
	return rec, nil
}
