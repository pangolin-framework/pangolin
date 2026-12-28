// Package database implements cross-database persistence for
// modules/decisions/stateful across PostgreSQL (FORCE RLS), MySQL 8.4, and
// SQLite (4970003).
package database

import (
	"context"
	"database/sql"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"time"

	"github.com/pangolin-framework/pangolin/domain"
	"github.com/pangolin-framework/pangolin/modules/decisions"
	"github.com/pangolin-framework/pangolin/modules/decisions/stateful"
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

var _ stateful.Store = (*Store)(nil)

func NewStore(db *sql.DB, dialect dbport.Dialect) (*Store, error) {
	if db == nil {
		return nil, stateful.ErrInvalid
	}
	return &Store{DB: db, Dialect: dialect.Effective()}, nil
}

func (s *Store) subjTable() string {
	return s.Dialect.Effective().Table("pangolin_decisions_stateful", "subject_states")
}

func (s *Store) grpTable() string {
	return s.Dialect.Effective().Table("pangolin_decisions_stateful", "group_states")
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

func optTS(d dbport.Dialect, t *time.Time) any {
	if t == nil {
		return nil
	}
	return dbport.TimestampParam(d, t.UTC())
}

func parseOptTS(raw any) (*time.Time, error) {
	if raw == nil {
		return nil, nil
	}
	t, err := dbport.ParseTimestamp(raw)
	if err != nil {
		return nil, err
	}
	return &t, nil
}

const subjCols = "tenant_id, scope_kind, scope_id, rule_id, subject_key, group_key, state, pending_since, clear_since, active_since, last_observed_at, last_event_time, window_hits_json, due_at, transition_seq, last_decision_id, last_undetermined_code, last_evaluated_at, version"

func (s *Store) GetSubjectState(ctx context.Context, ruleID, subjectKey string) (stateful.SubjectState, bool, error) {
	b, ok := scope.Current(ctx)
	if !ok {
		return stateful.SubjectState{}, false, scope.ErrDenied
	}
	qr, _, err := s.readExec(ctx)
	if err != nil {
		return stateful.SubjectState{}, false, err
	}
	d := s.Dialect.Effective()
	q := fmt.Sprintf(
		"SELECT %s FROM %s WHERE tenant_id = %s AND scope_kind = %s AND scope_id = %s AND rule_id = %s AND subject_key = %s",
		subjCols, s.subjTable(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4), d.Placeholder(5),
	)
	return scanSubject(qr(q, b.Ref.TenantID, b.Ref.Kind, b.Ref.ID, ruleID, subjectKey))
}

func (s *Store) UpsertSubjectState(ctx context.Context, st stateful.SubjectState, expectedVersion int64) error {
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
	hits := st.WindowHits
	if hits == nil {
		hits = []time.Time{}
	}
	hitsJSON, _ := json.Marshal(hits)
	if expectedVersion == 0 {
		q := fmt.Sprintf(
			"INSERT INTO %s (%s) VALUES (%s)",
			s.subjTable(), subjCols, d.Placeholders(1, 19),
		)
		_, err = ex.Exec(ctx, q,
			b.Ref.TenantID, b.Ref.Kind, b.Ref.ID,
			st.RuleID, st.SubjectKey, st.GroupKey, string(st.State),
			optTS(d, st.PendingSince), optTS(d, st.ClearSince), optTS(d, st.ActiveSince),
			optTS(d, st.LastObservedAt), optTS(d, st.LastEventTime), string(hitsJSON), optTS(d, st.DueAt),
			st.TransitionSeq, st.LastDecisionID, string(st.LastUndeterminedCode), optTS(d, st.LastEvaluatedAt),
			domain.InitialVersion,
		)
		if dbport.IsUniqueViolation(err) {
			return stateful.ErrConflict
		}
		return err
	}
	q := fmt.Sprintf(
		"UPDATE %s SET group_key=%s, state=%s, pending_since=%s, clear_since=%s, active_since=%s, last_observed_at=%s, last_event_time=%s, window_hits_json=%s, due_at=%s, transition_seq=%s, last_decision_id=%s, last_undetermined_code=%s, last_evaluated_at=%s, version=version+1 "+
			"WHERE tenant_id=%s AND scope_kind=%s AND scope_id=%s AND rule_id=%s AND subject_key=%s AND version=%s",
		s.subjTable(),
		d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4), d.Placeholder(5),
		d.Placeholder(6), d.Placeholder(7), d.Placeholder(8), d.Placeholder(9), d.Placeholder(10),
		d.Placeholder(11), d.Placeholder(12), d.Placeholder(13),
		d.Placeholder(14), d.Placeholder(15), d.Placeholder(16), d.Placeholder(17), d.Placeholder(18), d.Placeholder(19),
	)
	res, err := ex.Exec(ctx, q,
		st.GroupKey, string(st.State),
		optTS(d, st.PendingSince), optTS(d, st.ClearSince), optTS(d, st.ActiveSince),
		optTS(d, st.LastObservedAt), optTS(d, st.LastEventTime), string(hitsJSON), optTS(d, st.DueAt),
		st.TransitionSeq, st.LastDecisionID, string(st.LastUndeterminedCode), optTS(d, st.LastEvaluatedAt),
		b.Ref.TenantID, b.Ref.Kind, b.Ref.ID, st.RuleID, st.SubjectKey, expectedVersion,
	)
	if err != nil {
		return err
	}
	if res.RowsAffected == 0 {
		return stateful.ErrConflict
	}
	return nil
}

// CountActiveSubjects performs a direct SELECT COUNT(*) recomputation inside
// the active scope and rule/group partition (never relying on +=1 / -=1 deltas).
func (s *Store) CountActiveSubjects(ctx context.Context, ruleID, groupKey string) (int64, error) {
	b, ok := scope.Current(ctx)
	if !ok {
		return 0, scope.ErrDenied
	}
	qr, _, err := s.readExec(ctx)
	if err != nil {
		return 0, err
	}
	d := s.Dialect.Effective()
	q := fmt.Sprintf(
		"SELECT COUNT(*) FROM %s WHERE tenant_id = %s AND scope_kind = %s AND scope_id = %s AND rule_id = %s AND group_key = %s AND state = %s",
		s.subjTable(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4), d.Placeholder(5), d.Placeholder(6),
	)
	var count int64
	if err := qr(q, b.Ref.TenantID, b.Ref.Kind, b.Ref.ID, ruleID, groupKey, string(stateful.StateActive)).Scan(&count); err != nil {
		return 0, err
	}
	return count, nil
}

func (s *Store) ListDueSubjects(ctx context.Context, now time.Time, limit int) ([]stateful.SubjectState, error) {
	b, ok := scope.Current(ctx)
	if !ok {
		return nil, scope.ErrDenied
	}
	if limit <= 0 {
		limit = 100
	}
	_, qfn, err := s.readExec(ctx)
	if err != nil {
		return nil, err
	}
	d := s.Dialect.Effective()
	q := fmt.Sprintf(
		"SELECT %s FROM %s WHERE tenant_id = %s AND scope_kind = %s AND scope_id = %s AND due_at IS NOT NULL AND due_at <= %s ORDER BY due_at ASC LIMIT %s",
		subjCols, s.subjTable(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4), d.Placeholder(5),
	)
	rows, err := qfn(q, b.Ref.TenantID, b.Ref.Kind, b.Ref.ID, dbport.TimestampParam(d, now.UTC()), limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []stateful.SubjectState
	for rows.Next() {
		st, ok, err := scanSubject(rows)
		if err != nil {
			return nil, err
		}
		if ok {
			out = append(out, st)
		}
	}
	return out, rows.Err()
}

const grpCols = "tenant_id, scope_kind, scope_id, rule_id, group_key, state, clear_since, active_count, due_at, transition_seq, last_evaluated_at, version"

func (s *Store) GetGroupState(ctx context.Context, ruleID, groupKey string) (stateful.GroupState, bool, error) {
	b, ok := scope.Current(ctx)
	if !ok {
		return stateful.GroupState{}, false, scope.ErrDenied
	}
	qr, _, err := s.readExec(ctx)
	if err != nil {
		return stateful.GroupState{}, false, err
	}
	d := s.Dialect.Effective()
	q := fmt.Sprintf(
		"SELECT %s FROM %s WHERE tenant_id = %s AND scope_kind = %s AND scope_id = %s AND rule_id = %s AND group_key = %s",
		grpCols, s.grpTable(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4), d.Placeholder(5),
	)
	var (
		gs                        stateful.GroupState
		stateRaw                  string
		clearRaw, dueRaw, evalRaw any
	)
	if err := qr(q, b.Ref.TenantID, b.Ref.Kind, b.Ref.ID, ruleID, groupKey).Scan(
		&gs.TenantID, &gs.ScopeKind, &gs.ScopeID, &gs.RuleID, &gs.GroupKey, &stateRaw,
		&clearRaw, &gs.ActiveCount, &dueRaw, &gs.TransitionSeq, &evalRaw, &gs.Version,
	); err != nil {
		if errors.Is(err, dbport.ErrNoRows) || errors.Is(err, sql.ErrNoRows) {
			return stateful.GroupState{}, false, nil
		}
		return stateful.GroupState{}, false, err
	}
	gs.State = stateful.State(stateRaw)
	if gs.ClearSince, err = parseOptTS(clearRaw); err != nil {
		return stateful.GroupState{}, false, err
	}
	if gs.DueAt, err = parseOptTS(dueRaw); err != nil {
		return stateful.GroupState{}, false, err
	}
	if gs.LastEvaluatedAt, err = parseOptTS(evalRaw); err != nil {
		return stateful.GroupState{}, false, err
	}
	return gs, true, nil
}

func (s *Store) UpsertGroupState(ctx context.Context, gs stateful.GroupState, expectedVersion int64) error {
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
	if expectedVersion == 0 {
		q := fmt.Sprintf("INSERT INTO %s (%s) VALUES (%s)", s.grpTable(), grpCols, d.Placeholders(1, 12))
		_, err = ex.Exec(ctx, q,
			b.Ref.TenantID, b.Ref.Kind, b.Ref.ID, gs.RuleID, gs.GroupKey, string(gs.State),
			optTS(d, gs.ClearSince), gs.ActiveCount, optTS(d, gs.DueAt), gs.TransitionSeq, optTS(d, gs.LastEvaluatedAt),
			domain.InitialVersion,
		)
		if dbport.IsUniqueViolation(err) {
			return stateful.ErrConflict
		}
		return err
	}
	q := fmt.Sprintf(
		"UPDATE %s SET state=%s, clear_since=%s, active_count=%s, due_at=%s, transition_seq=%s, last_evaluated_at=%s, version=version+1 "+
			"WHERE tenant_id=%s AND scope_kind=%s AND scope_id=%s AND rule_id=%s AND group_key=%s AND version=%s",
		s.grpTable(),
		d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4), d.Placeholder(5), d.Placeholder(6),
		d.Placeholder(7), d.Placeholder(8), d.Placeholder(9), d.Placeholder(10), d.Placeholder(11), d.Placeholder(12),
	)
	res, err := ex.Exec(ctx, q,
		string(gs.State), optTS(d, gs.ClearSince), gs.ActiveCount, optTS(d, gs.DueAt), gs.TransitionSeq, optTS(d, gs.LastEvaluatedAt),
		b.Ref.TenantID, b.Ref.Kind, b.Ref.ID, gs.RuleID, gs.GroupKey, expectedVersion,
	)
	if err != nil {
		return err
	}
	if res.RowsAffected == 0 {
		return stateful.ErrConflict
	}
	return nil
}

func scanSubject(r interface{ Scan(...any) error }) (stateful.SubjectState, bool, error) {
	var (
		st                                                          stateful.SubjectState
		stateRaw, undRaw, hitsRaw                                   string
		pendRaw, clearRaw, actRaw, obsRaw, evRaw, dueRaw, lastEvRaw any
	)
	if err := r.Scan(
		&st.TenantID, &st.ScopeKind, &st.ScopeID,
		&st.RuleID, &st.SubjectKey, &st.GroupKey, &stateRaw,
		&pendRaw, &clearRaw, &actRaw, &obsRaw, &evRaw, &hitsRaw, &dueRaw,
		&st.TransitionSeq, &st.LastDecisionID, &undRaw, &lastEvRaw, &st.Version,
	); err != nil {
		if errors.Is(err, dbport.ErrNoRows) || errors.Is(err, sql.ErrNoRows) {
			return stateful.SubjectState{}, false, nil
		}
		return stateful.SubjectState{}, false, err
	}
	st.State = stateful.State(stateRaw)
	st.LastUndeterminedCode = decisions.UndeterminedCode(undRaw)
	if hitsRaw != "" {
		if err := json.Unmarshal([]byte(hitsRaw), &st.WindowHits); err != nil {
			return stateful.SubjectState{}, false, err
		}
	}
	var err error
	if st.PendingSince, err = parseOptTS(pendRaw); err != nil {
		return stateful.SubjectState{}, false, err
	}
	if st.ClearSince, err = parseOptTS(clearRaw); err != nil {
		return stateful.SubjectState{}, false, err
	}
	if st.ActiveSince, err = parseOptTS(actRaw); err != nil {
		return stateful.SubjectState{}, false, err
	}
	if st.LastObservedAt, err = parseOptTS(obsRaw); err != nil {
		return stateful.SubjectState{}, false, err
	}
	if st.LastEventTime, err = parseOptTS(evRaw); err != nil {
		return stateful.SubjectState{}, false, err
	}
	if st.DueAt, err = parseOptTS(dueRaw); err != nil {
		return stateful.SubjectState{}, false, err
	}
	if st.LastEvaluatedAt, err = parseOptTS(lastEvRaw); err != nil {
		return stateful.SubjectState{}, false, err
	}
	return st, true, nil
}
