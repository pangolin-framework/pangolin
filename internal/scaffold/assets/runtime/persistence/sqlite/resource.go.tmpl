// Package sqlite provides the real SQLite adapter on the neutral database
// Port. It uses modernc.org/sqlite (pure Go, CGo-free) and the shared guarded
// database/sql session. SQLite has no engine row-level security and no
// engine-enforced read-only transactions usable per operation; capabilities
// report that truthfully.
package sqlite

import (
	"context"
	"database/sql"
	"fmt"
	"github.com/pangolin-framework/pangolin/internal/savepoint"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/pangolin-framework/pangolin/kernel/ambient"
	"github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	_ "modernc.org/sqlite"
)

// Capabilities is the truthful SQLite contract: no row-level security and
// no transaction-scoped read-only enforcement (the query_only PRAGMA is
// connection-scoped and would poison pooled connections). SQLite always
// runs serializable internally; the neutral Port admits only the default
// level so an explicit request is never silently downgraded.
func Capabilities() database.Capabilities {
	return database.Capabilities{
		Backend:             "sqlite",
		RowLevelSecurity:    false,
		TransactionReadOnly: false,
		Isolations:          []uow.Isolation{uow.IsolationDefault, uow.Serializable},
	}
}

// Config declares the SQLite database and pool bounds. Path is a plain file
// path or a driver DSN including parameters. MaxOpen bounds the pool; a
// memory database still needs a bounded pool large enough for any RequiresNew
// nesting, because every concurrent transaction holds its own connection.
// Memory selects a shared-cache in-memory database named after Path.
type Config struct {
	Path    string
	MaxOpen int
	// Key overrides the resource identity.
	Key string
	// Memory selects an in-memory database; Path is used as its name.
	Memory bool
}

const defaultFileMaxOpen = 4

// A nested root may switch resources and then re-enter an ancestor.
type writerLease struct {
	resource *Resource
	parent   *writerLease
	released atomic.Bool
}

var activeWriteResourceVar = ambient.New[*writerLease]()

// Resource is a real SQLite database resource on the neutral Port.
type Resource struct {
	resource *database.SQLResource
	writeSem chan struct{}
}

func pragmaMatches(pragma, target string) bool {
	lower := strings.ToLower(strings.TrimSpace(pragma))
	if strings.HasPrefix(lower, target) {
		rest := lower[len(target):]
		return rest == "" || rest[0] == '(' || rest[0] == '=' || rest[0] == ' ' || rest[0] == '\t'
	}
	if dot := strings.IndexByte(lower, '.'); dot >= 0 {
		rest := strings.TrimSpace(lower[dot+1:])
		if strings.HasPrefix(rest, target) {
			tail := rest[len(target):]
			return tail == "" || tail[0] == '(' || tail[0] == '=' || tail[0] == ' ' || tail[0] == '\t'
		}
	}
	return false
}

// withDefaultPragmas parses DSN query parameters strictly via url.ParseQuery,
// strips any caller foreign_keys overrides (_fk, _foreign_keys, or _pragma),
// checks only query params (never filesystem path substrings) for busy_timeout
// and journal_mode, and enforces _foreign_keys=1 on every pooled connection.
func withDefaultPragmas(dsn string, memory bool) (string, error) {
	base, rawQuery, hasQuery := strings.Cut(dsn, "?")
	q := url.Values{}
	if hasQuery {
		parsed, err := url.ParseQuery(rawQuery)
		if err != nil {
			return "", fmt.Errorf("%w: invalid sqlite dsn query: %v", uow.ErrOptionsInvalid, err)
		}
		q = parsed
	}
	for k := range q {
		lk := strings.ToLower(k)
		if lk == "_fk" || lk == "_foreign_keys" {
			delete(q, k)
		}
	}
	var hasBusyTimeout, hasJournalMode bool
	if q.Has("_busy_timeout") || q.Has("_timeout") {
		hasBusyTimeout = true
	}
	if q.Has("_journal_mode") || q.Has("_journal") {
		hasJournalMode = true
	}
	if pragmas, ok := q["_pragma"]; ok {
		kept := make([]string, 0, len(pragmas))
		for _, p := range pragmas {
			if strings.Contains(strings.ToLower(p), "foreign_keys") {
				continue
			}
			if pragmaMatches(p, "busy_timeout") {
				hasBusyTimeout = true
			}
			if pragmaMatches(p, "journal_mode") {
				hasJournalMode = true
			}
			kept = append(kept, p)
		}
		if len(kept) == 0 {
			q.Del("_pragma")
		} else {
			q["_pragma"] = kept
		}
	}
	if !hasBusyTimeout {
		q.Set("_busy_timeout", "5000")
	}
	if !memory && !hasJournalMode {
		q.Set("_journal_mode", "WAL")
	}
	q.Set("_foreign_keys", "1")
	return base + "?" + q.Encode(), nil
}

// Open validates the configuration and opens the real pool.
func Open(c Config) (*Resource, error) {
	if c.Path == "" {
		return nil, uow.ErrOptionsInvalid
	}
	dsn := c.Path
	if c.Memory {
		dsn = "file:" + url.PathEscape(c.Path) + "?mode=memory&cache=shared"
	}
	var err error
	dsn, err = withDefaultPragmas(dsn, c.Memory)
	if err != nil {
		return nil, err
	}
	opened, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	if c.MaxOpen > 0 {
		opened.SetMaxOpenConns(c.MaxOpen)
	} else if !c.Memory {
		opened.SetMaxOpenConns(defaultFileMaxOpen)
	}
	inner, err := database.NewSQLResource(opened, database.SQLConfig{
		Backend:       "sqlite",
		Key:           c.Key,
		Capabilities:  Capabilities(),
		Dialect:       database.SQLiteDialect,
		Isolation:     isolation,
		ReadOnly:      readOnly,
		CommitOutcome: commitOutcome,
	})
	if err != nil {
		_ = opened.Close()
		return nil, err
	}
	var writeSem chan struct{}
	if !c.Memory {
		writeSem = make(chan struct{}, 1)
	}
	return &Resource{resource: inner, writeSem: writeSem}, nil
}

type writeLockTx struct {
	inner uow.Transaction
	sem   chan struct{}
	lease *writerLease
	once  sync.Once
}

func (t *writeLockTx) release() {
	t.once.Do(func() {
		if t.lease != nil {
			t.lease.released.Store(true)
		}
		<-t.sem
	})
}

func (t *writeLockTx) Prepare(ctx context.Context) error {
	if p, ok := t.inner.(interface{ Prepare(context.Context) error }); ok {
		return p.Prepare(ctx)
	}
	return nil
}

func (t *writeLockTx) Commit(ctx context.Context) error {
	err := t.inner.Commit(ctx)
	t.release()
	return err
}

func (t *writeLockTx) Rollback(ctx context.Context) error {
	err := t.inner.Rollback(ctx)
	t.release()
	return err
}

func (t *writeLockTx) Release(ctx context.Context) error {
	var err error
	if rel, ok := t.inner.(interface{ Release(context.Context) error }); ok {
		err = rel.Release(ctx)
	}
	t.release()
	return err
}

func (t *writeLockTx) CommitFailureOutcome(err error) uow.Outcome {
	if c, ok := t.inner.(interface{ CommitFailureOutcome(error) uow.Outcome }); ok {
		return c.CommitFailureOutcome(err)
	}
	return uow.Unknown
}

func (r *Resource) Begin(ctx context.Context, o uow.EffectiveOptions) (context.Context, uow.Transaction, error) {
	if o.Transactional && o.Mode == uow.ReadWrite {
		ctx = savepoint.With(ctx, savepoint.Control{
			Execute: func(c context.Context, q string) error {
				x, e := database.Current(c)
				if e != nil {
					return e
				}
				_, e = x.Exec(c, q)
				return e
			},
			Duplicate: func(e error) bool {
				x, ok := e.(interface{ Code() int })
				return ok && (x.Code() == 1555 || x.Code() == 2067)
			},
		})
	}

	if r.writeSem == nil || o.Mode != uow.ReadWrite {
		return r.resource.Begin(ctx, o)
	}
	active, _ := activeWriteResourceVar.Current(ctx)
	for a := active; a != nil; a = a.parent {
		if a.resource == r && !a.released.Load() {
			// The SQL adapter distinguishes an actual write from a
			// reserved writer that has not executed a mutation yet.
			return r.resource.Begin(ctx, o)
		}
	}
	select {
	case r.writeSem <- struct{}{}:
	case <-ctx.Done():
		return nil, nil, ctx.Err()
	}
	nextCtx, tx, err := r.resource.Begin(ctx, o)
	if err != nil {
		<-r.writeSem
		return nil, nil, err
	}
	lease := &writerLease{resource: r, parent: active}
	return activeWriteResourceVar.With(nextCtx, lease), &writeLockTx{inner: tx, sem: r.writeSem, lease: lease}, nil
}

func (r *Resource) DatabaseKey() string                 { return r.resource.DatabaseKey() }
func (r *Resource) RequiresTransaction() bool           { return r.resource.RequiresTransaction() }
func (r *Resource) Capabilities() database.Capabilities { return r.resource.Capabilities() }
func (r *Resource) Dialect() database.Dialect           { return r.resource.Dialect() }

// Pool exposes the underlying *sql.DB for infrastructure operations that the
// neutral Port does not model (schema setup, backups). Business code uses
// the guarded executor.
func (r *Resource) Pool() *sql.DB { return r.resource.Pool() }

// Wrap adapts an already-opened *sql.DB, for example one assembled by
// another composition step. The caller remains responsible for closing it.
func Wrap(db *sql.DB, key string) (*Resource, error) {
	inner, err := database.NewSQLResource(db, database.SQLConfig{
		Backend:       "sqlite",
		Key:           key,
		Capabilities:  Capabilities(),
		Dialect:       database.SQLiteDialect,
		Isolation:     isolation,
		ReadOnly:      readOnly,
		CommitOutcome: commitOutcome,
	})
	if err != nil {
		return nil, err
	}
	return &Resource{resource: inner}, nil
}

// isolation maps a requested level to the driver level. SQLite serializes
// internally, but the neutral Port never claims a specific level the
// caller requested; only the default level and the manager's configured
// default (Serializable for this adapter, matching SQLite's own engine
// behavior) are admitted. An explicit different request fails closed.
func isolation(level uow.Isolation) (sql.IsolationLevel, error) {
	switch level {
	case uow.IsolationDefault, uow.Serializable:
		return sql.LevelDefault, nil
	default:
		return sql.LevelDefault, fmt.Errorf("%w: %d", database.ErrIsolationUnsupported, level)
	}
}

// readOnly never requests engine read-only transactions. SQLite cannot
// enforce them per transaction without poisoning pooled connections with
// the connection-scoped query_only PRAGMA.
func readOnly(uow.AccessMode) bool { return false }

// commitOutcome classifies a failed SQLite COMMIT conservatively. The pinned
// modernc.org/sqlite v1.62.0 returns no driver error that proves whether a
// failed COMMIT reached the database file: the commit may have been applied
// before the failure was reported, so without proof the outcome stays
// Unknown. (The transaction is still cleaned up by database/sql once its
// context ends, but cleanup is not proof of the commit outcome.)
func commitOutcome(error) uow.Outcome { return uow.Unknown }

var _ database.Resource = (*Resource)(nil)
