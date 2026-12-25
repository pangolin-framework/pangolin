// Package scopecatalog provides transaction-participating helpers for the
// neutral pangolin.resource_scopes catalog across PostgreSQL, MySQL, and SQLite.
package scopecatalog

import (
	"context"
	"database/sql"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"testing/fstest"

	dbport "github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/security/scope"
)

const (
	StateActive    = "active"
	StateSuspended = "suspended"
	StateArchived  = "archived"
	StateOwnerless = "ownerless"
)

var (
	// ErrInvalid indicates invalid catalog arguments or state values.
	ErrInvalid = errors.New("SCOPE_CATALOG_INVALID")
	// ErrNotFound indicates the requested ScopeRef is missing from resource_scopes.
	ErrNotFound = errors.New("SCOPE_CATALOG_NOT_FOUND")
	// ErrConflict indicates a duplicate ScopeRef registration attempt.
	ErrConflict = errors.New("SCOPE_CATALOG_CONFLICT")
)

// Record represents one row in pangolin.resource_scopes.
type Record struct {
	Ref     scope.ScopeRef
	State   string
	Version int64
}

//go:embed migrations_postgres/*.sql
var migrationsPostgres embed.FS

// MigrationsFor returns the additive v0.11.0 catalog RLS migration for engine.
// MySQL and SQLite do not use PostgreSQL role policies, so an empty FS is returned.
func MigrationsFor(engine dbport.Engine) fs.FS {
	if engine == dbport.EnginePostgres || engine == "" {
		sub, _ := fs.Sub(migrationsPostgres, "migrations_postgres")
		return sub
	}
	return fstest.MapFS{}
}

func validState(state string) bool {
	switch state {
	case StateActive, StateSuspended, StateArchived, StateOwnerless:
		return true
	default:
		return false
	}
}

func table(d dbport.Dialect) string {
	return d.Effective().Table("pangolin", "resource_scopes")
}

func checkTenantMatch(ctx context.Context, ref scope.ScopeRef) error {
	if err := scope.Validate(ref); err != nil {
		return err
	}
	if b, ok := scope.Current(ctx); ok && b.Ref.TenantID != ref.TenantID {
		return scope.ErrDenied
	}
	return nil
}

// Register inserts ref into resource_scopes as active (version = 1) using the
// active writable Unit of Work executor.
func Register(ctx context.Context, d dbport.Dialect, ref scope.ScopeRef) error {
	return RegisterWithState(ctx, d, ref, StateActive)
}

// RegisterWithState inserts ref with an explicit initial lifecycle state
// inside the active writable Unit of Work.
func RegisterWithState(ctx context.Context, d dbport.Dialect, ref scope.ScopeRef, state string) error {
	if ctx == nil || !validState(state) {
		return ErrInvalid
	}
	if err := checkTenantMatch(ctx, ref); err != nil {
		return err
	}
	if err := uow.Check(ctx, true); err != nil {
		return err
	}
	ex, err := dbport.Current(ctx)
	if err != nil {
		return err
	}
	de := d.Effective()
	q := fmt.Sprintf(
		"INSERT INTO %s (tenant_id, scope_kind, scope_id, state, version) VALUES (%s)",
		table(de), de.Placeholders(1, 5),
	)
	_, err = ex.Exec(ctx, q, ref.TenantID, ref.Kind, ref.ID, state, int64(1))
	if dbport.IsUniqueViolation(err) {
		return ErrConflict
	}
	return err
}

// Ensure inserts ref as active if missing without resetting an existing row's
// state or version. Must run inside a writable Unit of Work.
func Ensure(ctx context.Context, d dbport.Dialect, ref scope.ScopeRef) error {
	if ctx == nil {
		return ErrInvalid
	}
	if err := checkTenantMatch(ctx, ref); err != nil {
		return err
	}
	if err := uow.Check(ctx, true); err != nil {
		return err
	}
	ex, err := dbport.Current(ctx)
	if err != nil {
		return err
	}
	de := d.Effective()
	q := de.InsertIgnoreSQL(table(de), []string{"tenant_id", "scope_kind", "scope_id", "state", "version"})
	_, err = ex.Exec(ctx, q, ref.TenantID, ref.Kind, ref.ID, StateActive, int64(1))
	return err
}

// SetState updates ref's lifecycle state and atomically increments version
// inside the active writable Unit of Work, returning the new version.
func SetState(ctx context.Context, d dbport.Dialect, ref scope.ScopeRef, state string) (int64, error) {
	if ctx == nil || !validState(state) {
		return 0, ErrInvalid
	}
	if err := checkTenantMatch(ctx, ref); err != nil {
		return 0, err
	}
	if err := uow.Check(ctx, true); err != nil {
		return 0, err
	}
	ex, err := dbport.Current(ctx)
	if err != nil {
		return 0, err
	}
	de := d.Effective()
	tbl := table(de)
	upd := fmt.Sprintf(
		"UPDATE %s SET state = %s, version = version + 1 WHERE tenant_id = %s AND scope_kind = %s AND scope_id = %s",
		tbl, de.Placeholder(1), de.Placeholder(2), de.Placeholder(3), de.Placeholder(4),
	)
	res, err := ex.Exec(ctx, upd, state, ref.TenantID, ref.Kind, ref.ID)
	if err != nil {
		return 0, err
	}
	if res.RowsAffected == 0 {
		return 0, ErrNotFound
	}
	return readVersion(ctx, ex, de, ref)
}

// BumpVersion atomically increments ref's version in resource_scopes inside the
// active writable Unit of Work and returns the updated version.
func BumpVersion(ctx context.Context, d dbport.Dialect, ref scope.ScopeRef) (int64, error) {
	if ctx == nil {
		return 0, ErrInvalid
	}
	if err := checkTenantMatch(ctx, ref); err != nil {
		return 0, err
	}
	if err := uow.Check(ctx, true); err != nil {
		return 0, err
	}
	ex, err := dbport.Current(ctx)
	if err != nil {
		return 0, err
	}
	de := d.Effective()
	tbl := table(de)
	upd := fmt.Sprintf(
		"UPDATE %s SET version = version + 1 WHERE tenant_id = %s AND scope_kind = %s AND scope_id = %s",
		tbl, de.Placeholder(1), de.Placeholder(2), de.Placeholder(3),
	)
	res, err := ex.Exec(ctx, upd, ref.TenantID, ref.Kind, ref.ID)
	if err != nil {
		return 0, err
	}
	if res.RowsAffected == 0 {
		return 0, ErrNotFound
	}
	return readVersion(ctx, ex, de, ref)
}

func readVersion(ctx context.Context, ex dbport.Executor, de dbport.Dialect, ref scope.ScopeRef) (int64, error) {
	q := fmt.Sprintf(
		"SELECT version FROM %s WHERE tenant_id = %s AND scope_kind = %s AND scope_id = %s",
		table(de), de.Placeholder(1), de.Placeholder(2), de.Placeholder(3),
	)
	var version int64
	if err := ex.QueryRow(ctx, q, ref.TenantID, ref.Kind, ref.ID).Scan(&version); err != nil {
		if errors.Is(err, dbport.ErrNoRows) || errors.Is(err, sql.ErrNoRows) {
			return 0, ErrNotFound
		}
		return 0, err
	}
	return version, nil
}

// GetStateVersion reads ref's lifecycle state and version from the active Unit
// of Work executor.
func GetStateVersion(ctx context.Context, d dbport.Dialect, ref scope.ScopeRef) (Record, error) {
	if ctx == nil {
		return Record{}, ErrInvalid
	}
	if err := checkTenantMatch(ctx, ref); err != nil {
		return Record{}, err
	}
	ex, err := dbport.Current(ctx)
	if err != nil {
		return Record{}, err
	}
	return getStateVersionFromRow(ctx, ex, d.Effective(), ref)
}

// GetStateVersionWithDB prefers the active Unit of Work executor (avoiding
// SQLite single-writer deadlocks) and falls back to db when called outside a UOW.
func GetStateVersionWithDB(ctx context.Context, db *sql.DB, d dbport.Dialect, ref scope.ScopeRef) (Record, error) {
	if ctx == nil {
		return Record{}, ErrInvalid
	}
	if err := checkTenantMatch(ctx, ref); err != nil {
		return Record{}, err
	}
	if ex, err := dbport.Current(ctx); err == nil {
		return getStateVersionFromRow(ctx, ex, d.Effective(), ref)
	} else if !errors.Is(err, uow.ErrRequired) {
		return Record{}, err
	}
	if db == nil {
		return Record{}, ErrInvalid
	}
	de := d.Effective()
	q := fmt.Sprintf(
		"SELECT state, version FROM %s WHERE tenant_id = %s AND scope_kind = %s AND scope_id = %s",
		table(de), de.Placeholder(1), de.Placeholder(2), de.Placeholder(3),
	)
	var rec Record
	rec.Ref = ref
	if err := db.QueryRowContext(ctx, q, ref.TenantID, ref.Kind, ref.ID).Scan(&rec.State, &rec.Version); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return Record{}, ErrNotFound
		}
		return Record{}, err
	}
	return rec, nil
}

func getStateVersionFromRow(ctx context.Context, ex dbport.Executor, de dbport.Dialect, ref scope.ScopeRef) (Record, error) {
	q := fmt.Sprintf(
		"SELECT state, version FROM %s WHERE tenant_id = %s AND scope_kind = %s AND scope_id = %s",
		table(de), de.Placeholder(1), de.Placeholder(2), de.Placeholder(3),
	)
	var rec Record
	rec.Ref = ref
	if err := ex.QueryRow(ctx, q, ref.TenantID, ref.Kind, ref.ID).Scan(&rec.State, &rec.Version); err != nil {
		if errors.Is(err, dbport.ErrNoRows) || errors.Is(err, sql.ErrNoRows) {
			return Record{}, ErrNotFound
		}
		return Record{}, err
	}
	return rec, nil
}

// ListKinds returns distinct scope kinds currently stored in resource_scopes.
// Used by scope.Inventory checks before dropping a ScopeProvider.
func ListKinds(ctx context.Context, db *sql.DB, d dbport.Dialect) ([]string, error) {
	if ctx == nil || db == nil {
		return nil, ErrInvalid
	}
	de := d.Effective()
	q := fmt.Sprintf("SELECT DISTINCT scope_kind FROM %s ORDER BY scope_kind", table(de))
	rows, err := db.QueryContext(ctx, q)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var kinds []string
	for rows.Next() {
		var k string
		if err := rows.Scan(&k); err != nil {
			return nil, err
		}
		kinds = append(kinds, k)
	}
	return kinds, rows.Err()
}
