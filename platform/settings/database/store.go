// Package database implements a driver-neutral persistent settings.Provider
// across PostgreSQL, MySQL, and SQLite with atomic cross-node version tracking
// and optional change-notification publishing.
package database

import (
	"context"
	"database/sql"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"strings"
	"sync"
	"time"

	kcache "github.com/pangolin-framework/pangolin/kernel/cache"
	"github.com/pangolin-framework/pangolin/kernel/clock"
	dbport "github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/platform/settings"
	"github.com/pangolin-framework/pangolin/security/scope"
)

//go:embed migrations_postgres/*.sql
var migrationsPostgres embed.FS

//go:embed migrations_mysql/*.sql
var migrationsMySQL embed.FS

//go:embed migrations_sqlite/*.sql
var migrationsSQLite embed.FS

// MigrationsFor returns the settings SQL migrations rooted at the SQL files
// for engine (PostgreSQL, MySQL, or SQLite).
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

// Store persists scoped and global setting values in PostgreSQL, MySQL, or
// SQLite with an atomic monotonic global version for cross-node cache validity.
// Composition owns closing DB. When called inside an active persistence/uow
// scope, operations participate in the active UOW transaction via
// database.Current(ctx) and defer change-notification publishing until commit.
type Store struct {
	DB        *sql.DB
	Dialect   dbport.Dialect
	Publisher settings.Publisher
	Clock     clock.Clock
	// Cache optionally invalidates HostKey("settings", "ver", "global") after
	// committed writes so distributed caches stay synchronized across nodes.
	Cache kcache.Store
}

func (s *Store) invalidateCache(ctx context.Context) error {
	if kcache.IsNilStore(s.Cache) || kcache.BackendOf(s.Cache) == "nop" {
		return nil
	}
	vk, err := kcache.HostKey("settings", "ver", "global")
	if err != nil {
		return err
	}
	return uow.CacheInvalidateAfterCommit(ctx, s.Cache, vk)
}

// NewStore validates db and constructs a persistent settings Store.
func NewStore(db *sql.DB, dialect dbport.Dialect, publisher settings.Publisher) (*Store, error) {
	if db == nil {
		return nil, fmt.Errorf("%w: nil *sql.DB", settings.ErrInvalid)
	}
	return &Store{
		DB:        db,
		Dialect:   dialect.Effective(),
		Publisher: publisher,
	}, nil
}

type sqlRows interface {
	Next() bool
	Scan(dest ...any) error
	Close()
	Err() error
}

type stdRows struct{ *sql.Rows }

func (r stdRows) Close() { _ = r.Rows.Close() }

type sqlDBLike interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

type queryExec interface {
	exec(ctx context.Context, query string, args ...any) (int64, error)
	query(ctx context.Context, query string, args ...any) (sqlRows, error)
	queryRow(ctx context.Context, query string, args ...any) dbport.Row
}

type uowExec struct{ ex dbport.Executor }

func (e uowExec) exec(ctx context.Context, query string, args ...any) (int64, error) {
	res, err := e.ex.Exec(ctx, query, args...)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected, nil
}

func (e uowExec) query(ctx context.Context, query string, args ...any) (sqlRows, error) {
	return e.ex.Query(ctx, query, args...)
}

func (e uowExec) queryRow(ctx context.Context, query string, args ...any) dbport.Row {
	return e.ex.QueryRow(ctx, query, args...)
}

type stdExec struct{ db sqlDBLike }

func (e stdExec) exec(ctx context.Context, query string, args ...any) (int64, error) {
	res, err := e.db.ExecContext(ctx, query, args...)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

func (e stdExec) query(ctx context.Context, query string, args ...any) (sqlRows, error) {
	rows, err := e.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	return stdRows{Rows: rows}, nil
}

func (e stdExec) queryRow(ctx context.Context, query string, args ...any) dbport.Row {
	return e.db.QueryRowContext(ctx, query, args...)
}

func (s *Store) resolveExec(ctx context.Context) (queryExec, bool, error) {
	ex, err := dbport.Current(ctx)
	if err == nil {
		if cerr := ctx.Err(); cerr != nil {
			return nil, false, cerr
		}
		return uowExec{ex: ex}, true, nil
	}
	if !errors.Is(err, uow.ErrRequired) {
		return nil, false, err
	}
	if cerr := ctx.Err(); cerr != nil {
		return nil, false, cerr
	}
	return stdExec{db: s.DB}, false, nil
}

func (s *Store) now() time.Time {
	return clock.Effective(s.Clock).Now().UTC()
}

func (s *Store) metaTable() string {
	return s.Dialect.Effective().Table("pangolin_settings", "meta")
}

func (s *Store) entriesTable() string {
	return s.Dialect.Effective().Table("pangolin_settings", "entries")
}

func validateLayer(l settings.Layer) error {
	if l.Ref != (scope.ScopeRef{}) && scope.Validate(l.Ref) != nil {
		return settings.ErrInvalid
	}
	if l.User != (scope.PrincipalRef{}) && (l.User.ID == "" || l.Ref == (scope.ScopeRef{}) || l.User.Kind != "user" && l.User.Kind != "service") {
		return settings.ErrInvalid
	}
	return nil
}

// Read implements settings.Provider returning ordered candidate values for layers.
func (s *Store) Read(ctx context.Context, layers []settings.Layer, key string) (settings.Snapshot, error) {
	ds, err := s.ReadDetailed(ctx, layers, key)
	if err != nil {
		return settings.Snapshot{}, err
	}
	snap := settings.Snapshot{Version: ds.Version, Revision: ds.Revision}
	for _, l := range layers {
		if v, ok := ds.ByLayer[l]; ok {
			snap.Values = append(snap.Values, append(json.RawMessage(nil), v...))
		}
	}
	return snap, nil
}

// ReadDetailed implements settings.DetailedProvider across all three SQL engines.
func (s *Store) ReadDetailed(ctx context.Context, layers []settings.Layer, key string) (settings.DetailedSnapshot, error) {
	if s == nil || s.DB == nil || ctx == nil || key == "" {
		return settings.DetailedSnapshot{}, settings.ErrInvalid
	}
	exec, _, err := s.resolveExec(ctx)
	if err != nil {
		return settings.DetailedSnapshot{}, err
	}
	return s.readDetailedWith(ctx, exec, layers, key)
}

func (s *Store) readDetailedWith(ctx context.Context, exec queryExec, layers []settings.Layer, key string) (settings.DetailedSnapshot, error) {
	d := s.Dialect.Effective()

	var version uint64
	if err := exec.queryRow(ctx, "SELECT version FROM "+s.metaTable()+" WHERE id = 1").Scan(&version); err != nil {
		return settings.DetailedSnapshot{}, err
	}
	ds := settings.DetailedSnapshot{
		Version: version,
		ByLayer: make(map[settings.Layer]json.RawMessage, len(layers)),
	}
	if len(layers) == 0 {
		return ds, nil
	}

	wanted := make(map[settings.Layer]bool, len(layers))
	uniqueLayers := make([]settings.Layer, 0, len(layers))
	for _, l := range layers {
		if !wanted[l] {
			wanted[l] = true
			uniqueLayers = append(uniqueLayers, l)
		}
	}

	var where strings.Builder
	args := make([]any, 0, 1+len(uniqueLayers)*5)
	args = append(args, key)
	where.WriteString("setting_key = ")
	where.WriteString(d.Placeholder(1))
	where.WriteString(" AND (")
	paramIdx := 2
	for i, l := range uniqueLayers {
		if i > 0 {
			where.WriteString(" OR ")
		}
		fmt.Fprintf(&where, "(tenant_id = %s AND scope_kind = %s AND scope_id = %s AND user_kind = %s AND user_id = %s)",
			d.Placeholder(paramIdx), d.Placeholder(paramIdx+1), d.Placeholder(paramIdx+2), d.Placeholder(paramIdx+3), d.Placeholder(paramIdx+4))
		paramIdx += 5
		args = append(args, l.Ref.TenantID, l.Ref.Kind, l.Ref.ID, l.User.Kind, l.User.ID)
	}
	where.WriteString(")")

	query := fmt.Sprintf(
		"SELECT tenant_id, scope_kind, scope_id, user_kind, user_id, value_json FROM %s WHERE %s",
		s.entriesTable(), where.String(),
	)
	rows, err := exec.query(ctx, query, args...)
	if err != nil {
		return settings.DetailedSnapshot{}, err
	}
	defer rows.Close()

	for rows.Next() {
		var tid, sk, sid, uk, uid, raw string
		if err := rows.Scan(&tid, &sk, &sid, &uk, &uid, &raw); err != nil {
			return settings.DetailedSnapshot{}, err
		}
		l := settings.Layer{
			Ref:  scope.ScopeRef{TenantID: tid, Kind: sk, ID: sid},
			User: scope.PrincipalRef{Kind: uk, ID: uid},
		}
		if wanted[l] {
			ds.ByLayer[l] = json.RawMessage(raw)
		}
	}
	if err := rows.Err(); err != nil {
		return settings.DetailedSnapshot{}, err
	}
	return ds, nil
}

// Put atomically stores (layer, key, value) and increments the global settings
// version, then publishes a Change notification if Publisher is configured.
func (s *Store) Put(ctx context.Context, l settings.Layer, key string, value json.RawMessage) (uint64, error) {
	if s == nil || s.DB == nil || ctx == nil || key == "" || !json.Valid(value) || validateLayer(l) != nil {
		return 0, settings.ErrInvalid
	}
	exec, inUOW, err := s.resolveExec(ctx)
	if err != nil {
		return 0, err
	}
	if inUOW {
		if err := uow.Check(ctx, true); err != nil {
			return 0, err
		}
		version, err := s.putWith(ctx, exec, l, key, value)
		if err != nil {
			return 0, err
		}
		if e := s.deferPublishInUOW(ctx, settings.Change{Layer: l, Key: key, Version: version}); e != nil {
			return 0, uow.Fail(ctx, e)
		}
		_ = s.invalidateCache(ctx)
		return version, nil
	}
	//archguard:allow-raw-sql reason=infrastructure settings store atomic write and version bump outside business UOW
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback() }()
	version, err := s.putWith(ctx, stdExec{db: tx}, l, key, value)
	if err != nil {
		return 0, err
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	_ = s.invalidateCache(ctx)
	if s.Publisher != nil {
		if err := s.Publisher.Publish(ctx, settings.Change{Layer: l, Key: key, Version: version}); err != nil {
			return version, fmt.Errorf("setting stored at version %d; invalidation failed: %w", version, err)
		}
	}
	return version, nil
}

func (s *Store) putWith(ctx context.Context, exec queryExec, l settings.Layer, key string, value json.RawMessage) (uint64, error) {
	d := s.Dialect.Effective()
	if _, err := exec.exec(ctx, "UPDATE "+s.metaTable()+" SET version = version + 1 WHERE id = 1"); err != nil {
		return 0, err
	}
	var version uint64
	if err := exec.queryRow(ctx, "SELECT version FROM "+s.metaTable()+" WHERE id = 1").Scan(&version); err != nil {
		return 0, err
	}

	ts := dbport.TimestampParam(d, s.now())
	var upsertSQL string
	switch d.Engine {
	case dbport.EngineMySQL:
		upsertSQL = fmt.Sprintf(
			"INSERT INTO %s(tenant_id, scope_kind, scope_id, user_kind, user_id, setting_key, value_json, version, updated_at) VALUES(%s) "+
				"ON DUPLICATE KEY UPDATE value_json = VALUES(value_json), version = VALUES(version), updated_at = VALUES(updated_at)",
			s.entriesTable(), d.Placeholders(1, 9),
		)
	default:
		upsertSQL = fmt.Sprintf(
			"INSERT INTO %s(tenant_id, scope_kind, scope_id, user_kind, user_id, setting_key, value_json, version, updated_at) VALUES(%s) "+
				"ON CONFLICT (tenant_id, scope_kind, scope_id, user_kind, user_id, setting_key) DO UPDATE SET value_json = EXCLUDED.value_json, version = EXCLUDED.version, updated_at = EXCLUDED.updated_at",
			s.entriesTable(), d.Placeholders(1, 9),
		)
	}
	if _, err := exec.exec(ctx, upsertSQL,
		l.Ref.TenantID, l.Ref.Kind, l.Ref.ID, l.User.Kind, l.User.ID, key,
		string(value), version, ts,
	); err != nil {
		return 0, err
	}
	return version, nil
}

// Delete removes the stored setting entry for (l, key) and bumps the monotonic
// settings version so other nodes immediately observe the fallback layer.
func (s *Store) Delete(ctx context.Context, l settings.Layer, key string) (uint64, error) {
	if s == nil || s.DB == nil || ctx == nil || key == "" || validateLayer(l) != nil {
		return 0, settings.ErrInvalid
	}
	exec, inUOW, err := s.resolveExec(ctx)
	if err != nil {
		return 0, err
	}
	if inUOW {
		if err := uow.Check(ctx, true); err != nil {
			return 0, err
		}
		version, err := s.deleteWith(ctx, exec, l, key)
		if err != nil {
			return 0, err
		}
		if e := s.deferPublishInUOW(ctx, settings.Change{Layer: l, Key: key, Version: version}); e != nil {
			return 0, uow.Fail(ctx, e)
		}
		_ = s.invalidateCache(ctx)
		return version, nil
	}
	//archguard:allow-raw-sql reason=infrastructure settings store atomic delete and version bump outside business UOW
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback() }()
	version, err := s.deleteWith(ctx, stdExec{db: tx}, l, key)
	if err != nil {
		return 0, err
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	_ = s.invalidateCache(ctx)
	if s.Publisher != nil {
		if err := s.Publisher.Publish(ctx, settings.Change{Layer: l, Key: key, Version: version}); err != nil {
			return version, fmt.Errorf("setting deleted at version %d; invalidation failed: %w", version, err)
		}
	}
	return version, nil
}

func (s *Store) deleteWith(ctx context.Context, exec queryExec, l settings.Layer, key string) (uint64, error) {
	d := s.Dialect.Effective()
	// Acquire meta(id=1) row lock FIRST, matching Put lock order to eliminate AB-BA deadlocks.
	if _, err := exec.exec(ctx, "UPDATE "+s.metaTable()+" SET version = version + 1 WHERE id = 1"); err != nil {
		return 0, err
	}
	var version uint64
	if err := exec.queryRow(ctx, "SELECT version FROM "+s.metaTable()+" WHERE id = 1").Scan(&version); err != nil {
		return 0, err
	}
	delSQL := fmt.Sprintf(
		"DELETE FROM %s WHERE tenant_id = %s AND scope_kind = %s AND scope_id = %s AND user_kind = %s AND user_id = %s AND setting_key = %s",
		s.entriesTable(),
		d.Placeholder(1), d.Placeholder(2), d.Placeholder(3),
		d.Placeholder(4), d.Placeholder(5), d.Placeholder(6),
	)
	if _, err := exec.exec(ctx, delSQL, l.Ref.TenantID, l.Ref.Kind, l.Ref.ID, l.User.Kind, l.User.ID, key); err != nil {
		return 0, err
	}
	return version, nil
}

func (s *Store) deferPublishInUOW(ctx context.Context, ch settings.Change) error {
	if s.Publisher == nil {
		return nil
	}
	if sc, ok := uow.Current(ctx); ok {
		return sc.OnCompleted(func(hctx context.Context, c uow.Completion) error {
			if c.Outcome == uow.Committed {
				return s.Publisher.Publish(hctx, ch)
			}
			return nil
		})
	}
	return uow.ErrClosed
}

// RunAtomic implements settings.AtomicProvider. It opens a single database
// transaction (or participates in the active writable UOW), acquires the
// cross-process serialization lock on pangolin_settings_meta(id=1) BEFORE any
// reads (ensuring cross-node serialized visibility on PostgreSQL, MySQL 8.4,
// and SQLite), executes fn with a transactional WritableProvider, and defers
// Change notifications until after commit.
func (s *Store) RunAtomic(ctx context.Context, fn func(tx settings.WritableProvider) error) (result error) {
	if s == nil || s.DB == nil || ctx == nil || fn == nil {
		return settings.ErrInvalid
	}
	exec, inUOW, err := s.resolveExec(ctx)
	if err != nil {
		return err
	}
	if inUOW {
		if err := uow.Check(ctx, true); err != nil {
			return err
		}
		txp := &txProvider{store: s, exec: exec}
		completed := false
		var runErr error
		defer func() {
			txp.close()
			if !completed {
				if sc, ok := uow.Current(ctx); ok {
					cause := runErr
					if cause == nil {
						cause = errors.New("settings RunAtomic aborted")
					}
					if markErr := sc.SetRollbackOnly(cause); markErr != nil {
						result = errors.Join(result, markErr)
					}
				}
			}
		}()
		if _, err := exec.exec(ctx, "UPDATE "+s.metaTable()+" SET version = version + 1 WHERE id = 1"); err != nil {
			runErr = err
			return err
		}
		if err := fn(txp); err != nil {
			runErr = err
			return err
		}
		changes := txp.takeChangesAndClose()
		for _, ch := range changes {
			if runErr = s.deferPublishInUOW(ctx, ch); runErr != nil {
				return runErr
			}
		}
		if len(changes) > 0 {
			_ = s.invalidateCache(ctx)
		}
		completed = true
		return nil
	}
	//archguard:allow-raw-sql reason=infrastructure settings store cross-node atomic multi-key transaction outside business UOW
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	txExec := stdExec{db: tx}
	// Lock meta(id=1) FIRST before any SELECT so concurrent processes serialize
	// cleanly across PostgreSQL, MySQL 8.4 Repeatable Read, and SQLite.
	if _, err := txExec.exec(ctx, "UPDATE "+s.metaTable()+" SET version = version + 1 WHERE id = 1"); err != nil {
		return err
	}
	txp := &txProvider{store: s, exec: txExec}
	defer txp.close()
	if err := fn(txp); err != nil {
		return err
	}
	changes := txp.takeChangesAndClose()
	if err := tx.Commit(); err != nil {
		return err
	}
	if len(changes) > 0 {
		_ = s.invalidateCache(ctx)
	}
	if s.Publisher != nil {
		var pubErrs []error
		for _, ch := range changes {
			if err := s.Publisher.Publish(ctx, ch); err != nil {
				pubErrs = append(pubErrs, fmt.Errorf("setting stored at version %d; invalidation failed: %w", ch.Version, err))
			}
		}
		if len(pubErrs) > 0 {
			return errors.Join(pubErrs...)
		}
	}
	return nil
}

type txProvider struct {
	mu      sync.Mutex
	closed  bool
	store   *Store
	exec    queryExec
	changes []settings.Change
}

func (p *txProvider) close() {
	p.mu.Lock()
	p.closed = true
	p.exec = nil
	p.changes = nil
	p.mu.Unlock()
}

func (p *txProvider) takeChangesAndClose() []settings.Change {
	p.mu.Lock()
	defer p.mu.Unlock()
	ch := p.changes
	p.closed = true
	p.exec = nil
	p.changes = nil
	return ch
}

func (p *txProvider) Read(ctx context.Context, layers []settings.Layer, key string) (settings.Snapshot, error) {
	ds, err := p.ReadDetailed(ctx, layers, key)
	if err != nil {
		return settings.Snapshot{}, err
	}
	snap := settings.Snapshot{Version: ds.Version, Revision: ds.Revision}
	for _, l := range layers {
		if v, ok := ds.ByLayer[l]; ok {
			snap.Values = append(snap.Values, append(json.RawMessage(nil), v...))
		}
	}
	return snap, nil
}

func (p *txProvider) ReadDetailed(ctx context.Context, layers []settings.Layer, key string) (settings.DetailedSnapshot, error) {
	if ctx == nil || key == "" {
		return settings.DetailedSnapshot{}, settings.ErrInvalid
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return settings.DetailedSnapshot{}, settings.ErrTxClosed
	}
	return p.store.readDetailedWith(ctx, p.exec, layers, key)
}

func (p *txProvider) Put(ctx context.Context, l settings.Layer, key string, value json.RawMessage) (uint64, error) {
	if ctx == nil || key == "" || !json.Valid(value) || validateLayer(l) != nil {
		return 0, settings.ErrInvalid
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return 0, settings.ErrTxClosed
	}
	version, err := p.store.putWith(ctx, p.exec, l, key, value)
	if err != nil {
		return 0, err
	}
	p.changes = append(p.changes, settings.Change{Layer: l, Key: key, Version: version})
	return version, nil
}

func (p *txProvider) Delete(ctx context.Context, l settings.Layer, key string) (uint64, error) {
	if ctx == nil || key == "" || validateLayer(l) != nil {
		return 0, settings.ErrInvalid
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return 0, settings.ErrTxClosed
	}
	version, err := p.store.deleteWith(ctx, p.exec, l, key)
	if err != nil {
		return 0, err
	}
	p.changes = append(p.changes, settings.Change{Layer: l, Key: key, Version: version})
	return version, nil
}

var (
	_ settings.DetailedProvider = (*Store)(nil)
	_ settings.DeleteProvider   = (*Store)(nil)
	_ settings.AtomicProvider   = (*Store)(nil)
)
