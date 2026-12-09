// Package database implements dialect-neutral persistence for state machine
// transition history across PostgreSQL (with FORCE RLS), MySQL 8.4, and SQLite
// (migration 4800001_statemachine_history.sql).
package database

import (
	"context"
	"crypto/rand"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"strings"
	"time"

	"github.com/pangolin-framework/pangolin/events/local"
	"github.com/pangolin-framework/pangolin/kernel/clock"
	dbport "github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/platform/statemachine"
	"github.com/pangolin-framework/pangolin/security/scope"
)

//go:embed migrations_postgres/*.sql
var migrationsPostgres embed.FS

//go:embed migrations_mysql/*.sql
var migrationsMySQL embed.FS

//go:embed migrations_sqlite/*.sql
var migrationsSQLite embed.FS

// MigrationsFor returns the state machine history SQL migrations for engine.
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

// ErrInvalid indicates an invalid history entry or query filter.
var ErrInvalid = errors.New("STATEMACHINE_HISTORY_INVALID")

// HistoryEntry is one persisted state machine transition record.
type HistoryEntry struct {
	ID          string    `json:"id"`
	TenantID    string    `json:"tenant_id"`
	ScopeKind   string    `json:"scope_kind"`
	ScopeID     string    `json:"scope_id"`
	MachineName string    `json:"machine_name"`
	EntityType  string    `json:"entity_type"`
	EntityID    string    `json:"entity_id"`
	FromState   string    `json:"from_state"`
	ToState     string    `json:"to_state"`
	Trigger     string    `json:"trigger"`
	ActorKind   string    `json:"actor_kind"`
	ActorID     string    `json:"actor_id"`
	Reason      string    `json:"reason,omitempty"`
	At          time.Time `json:"at"`
}

// HistoryFilter configures paginated history queries within the active scope.
type HistoryFilter struct {
	MachineName string
	EntityType  string
	EntityID    string
	Limit       int
	Offset      int
}

// HistoryPage holds one paginated slice of transition history entries.
type HistoryPage struct {
	Items []HistoryEntry `json:"items"`
	Total int64          `json:"total"`
}

// HistoryStore persists and queries state machine transition history through
// the active UOW database.Executor so history commits/rolls back atomically
// with business state mutations.
type HistoryStore struct {
	Dialect dbport.Dialect
	Clock   clock.Clock
}

// NewHistoryStore creates a dialect-neutral HistoryStore.
func NewHistoryStore(dialect dbport.Dialect) *HistoryStore {
	return &HistoryStore{Dialect: dialect.Effective()}
}

func (s *HistoryStore) table() string {
	return s.Dialect.Effective().Table("pangolin_statemachine", "history")
}

// Record inserts one transition history entry using the caller's active writable
// UOW executor.
func (s *HistoryStore) Record(ctx context.Context, entry HistoryEntry) (HistoryEntry, error) {
	if s == nil || ctx == nil {
		return HistoryEntry{}, ErrInvalid
	}
	if err := uow.Check(ctx, true); err != nil {
		return HistoryEntry{}, err
	}
	binding, ok := scope.Current(ctx)
	if !ok {
		return HistoryEntry{}, scope.ErrDenied
	}
	exec, err := dbport.Current(ctx)
	if err != nil {
		return HistoryEntry{}, err
	}

	if strings.TrimSpace(entry.ID) == "" {
		entry.ID = "smh_" + rand.Text()
	}
	entry.TenantID = binding.Ref.TenantID
	entry.ScopeKind = binding.Ref.Kind
	entry.ScopeID = binding.Ref.ID
	if entry.ActorKind == "" {
		entry.ActorKind = binding.Principal.Kind
	}
	if entry.ActorID == "" {
		entry.ActorID = binding.Principal.ID
	}
	if entry.At.IsZero() {
		entry.At = clock.Effective(s.Clock).Now().UTC()
	} else {
		entry.At = entry.At.UTC()
	}
	if strings.TrimSpace(entry.MachineName) == "" || strings.TrimSpace(entry.EntityType) == "" ||
		strings.TrimSpace(entry.EntityID) == "" || strings.TrimSpace(entry.FromState) == "" ||
		strings.TrimSpace(entry.ToState) == "" || strings.TrimSpace(entry.Trigger) == "" {
		return HistoryEntry{}, fmt.Errorf("%w: missing required transition fields", ErrInvalid)
	}

	d := s.Dialect.Effective()
	q := fmt.Sprintf(
		"INSERT INTO %s (id, tenant_id, scope_kind, scope_id, machine_name, entity_type, entity_id, from_state, to_state, %s, actor_kind, actor_id, reason, at) VALUES (%s)",
		s.table(), d.Identifier("trigger"), d.Placeholders(1, 14),
	)
	_, err = exec.Exec(ctx, q,
		entry.ID, entry.TenantID, entry.ScopeKind, entry.ScopeID,
		entry.MachineName, entry.EntityType, entry.EntityID,
		entry.FromState, entry.ToState, entry.Trigger,
		entry.ActorKind, entry.ActorID, entry.Reason,
		dbport.TimestampParam(d, entry.At),
	)
	if err != nil {
		return HistoryEntry{}, err
	}
	return entry, nil
}

// List returns paginated transition history strictly scoped to the active owner.
func (s *HistoryStore) List(ctx context.Context, filter HistoryFilter) (HistoryPage, error) {
	if s == nil || ctx == nil {
		return HistoryPage{}, ErrInvalid
	}
	binding, ok := scope.Current(ctx)
	if !ok {
		return HistoryPage{}, scope.ErrDenied
	}
	exec, err := dbport.Current(ctx)
	if err != nil {
		return HistoryPage{}, err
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

	d := s.Dialect.Effective()
	where := []string{
		fmt.Sprintf("tenant_id = %s", d.Placeholder(1)),
		fmt.Sprintf("scope_kind = %s", d.Placeholder(2)),
		fmt.Sprintf("scope_id = %s", d.Placeholder(3)),
	}
	args := []any{binding.Ref.TenantID, binding.Ref.Kind, binding.Ref.ID}
	idx := 4
	if strings.TrimSpace(filter.MachineName) != "" {
		where = append(where, fmt.Sprintf("machine_name = %s", d.Placeholder(idx)))
		args = append(args, strings.TrimSpace(filter.MachineName))
		idx++
	}
	if strings.TrimSpace(filter.EntityType) != "" {
		where = append(where, fmt.Sprintf("entity_type = %s", d.Placeholder(idx)))
		args = append(args, strings.TrimSpace(filter.EntityType))
		idx++
	}
	if strings.TrimSpace(filter.EntityID) != "" {
		where = append(where, fmt.Sprintf("entity_id = %s", d.Placeholder(idx)))
		args = append(args, strings.TrimSpace(filter.EntityID))
		idx++
	}
	whereClause := strings.Join(where, " AND ")

	var total int64
	countSQL := fmt.Sprintf("SELECT COUNT(*) FROM %s WHERE %s", s.table(), whereClause)
	if err := exec.QueryRow(ctx, countSQL, args...).Scan(&total); err != nil {
		return HistoryPage{}, err
	}

	listArgs := append(append([]any(nil), args...), limit, offset)
	listSQL := fmt.Sprintf(
		"SELECT id, tenant_id, scope_kind, scope_id, machine_name, entity_type, entity_id, from_state, to_state, %s, actor_kind, actor_id, reason, at "+
			"FROM %s WHERE %s ORDER BY at DESC, id DESC LIMIT %s OFFSET %s",
		d.Identifier("trigger"), s.table(), whereClause, d.Placeholder(idx), d.Placeholder(idx+1),
	)
	rows, err := exec.Query(ctx, listSQL, listArgs...)
	if err != nil {
		return HistoryPage{}, err
	}
	defer rows.Close()

	items := make([]HistoryEntry, 0)
	for rows.Next() {
		var e HistoryEntry
		var rawAt any
		if err := rows.Scan(
			&e.ID, &e.TenantID, &e.ScopeKind, &e.ScopeID,
			&e.MachineName, &e.EntityType, &e.EntityID,
			&e.FromState, &e.ToState, &e.Trigger,
			&e.ActorKind, &e.ActorID, &e.Reason, &rawAt,
		); err != nil {
			return HistoryPage{}, err
		}
		at, err := dbport.ParseTimestamp(rawAt)
		if err != nil {
			return HistoryPage{}, err
		}
		e.At = at
		items = append(items, e)
	}
	if err := rows.Err(); err != nil {
		return HistoryPage{}, err
	}
	return HistoryPage{Items: items, Total: total}, nil
}

// HistoryRecorder bridges a HistoryStore into either Runner's WithOnTransition
// hook or an events/local.Handler for StateChangedEvent[E, S, T].
type HistoryRecorder[E any, S comparable, T comparable] struct {
	Store *HistoryStore
}

// NewHistoryRecorder returns a typed recorder backed by store.
func NewHistoryRecorder[E any, S comparable, T comparable](store *HistoryStore) *HistoryRecorder[E, S, T] {
	return &HistoryRecorder[E, S, T]{Store: store}
}

// OnTransition satisfies statemachine.WithOnTransition.
func (r *HistoryRecorder[E, S, T]) OnTransition(ctx context.Context, tr statemachine.Transition[E, S, T]) error {
	if r == nil || r.Store == nil {
		return ErrInvalid
	}
	if !tr.Changed {
		return nil
	}
	_, err := r.Store.Record(ctx, HistoryEntry{
		MachineName: tr.Machine,
		EntityType:  tr.EntityType,
		EntityID:    tr.EntityID,
		FromState:   fmt.Sprintf("%v", tr.From),
		ToState:     fmt.Sprintf("%v", tr.To),
		Trigger:     fmt.Sprintf("%v", tr.Trigger),
		ActorKind:   tr.Actor.Kind,
		ActorID:     tr.Actor.ID,
		Reason:      tr.Reason,
		At:          tr.At,
	})
	return err
}

// LocalHandler returns an events/local.Handler that records StateChangedEvent
// transitions inside the draining UOW transaction.
func (r *HistoryRecorder[E, S, T]) LocalHandler(priority int) local.Handler {
	return local.Handler{
		Event:    statemachine.StateChangedEvent[E, S, T]{},
		Priority: priority,
		Handle: func(ctx context.Context, ev any) error {
			sce, ok := ev.(statemachine.StateChangedEvent[E, S, T])
			if !ok {
				return ErrInvalid
			}
			return r.OnTransition(ctx, sce.Transition)
		},
	}
}
