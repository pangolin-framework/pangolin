// Package readsnapshot propagates an active read-only *sql.Tx through
// context.Context so nested scope authority checks sharing the same *sql.DB
// and tenant reuse one connection and observe a single repeatable-read
// snapshot instead of acquiring a second pool connection and deadlocking.
package readsnapshot

import (
	"context"
	"database/sql"
	"sync/atomic"

	"github.com/pangolin-framework/pangolin/kernel/ambient"
)

type entry struct {
	db       *sql.DB
	tenantID string
	tx       *sql.Tx
	active   *atomic.Bool
	prev     *entry
}

var snapshotVar = ambient.New[*entry]()

// Slot returns the ambient slot carrying active read-only authority snapshots
// so lifecycle boundaries such as uow.Detach and identity.Impersonate can
// clear it automatically via uow.AttachSlot.
func Slot() ambient.Slot {
	return snapshotVar
}

// With attaches tx for (db, tenantID) to a derived context and returns a
// cancel-safe end function that marks the entry inactive once the owning
// transaction finishes. Existing outer entries remain reachable for nested
// multi-DB lookups.
func With(ctx context.Context, db *sql.DB, tenantID string, tx *sql.Tx) (context.Context, func()) {
	if ctx == nil {
		ctx = context.Background()
	}
	if db == nil || tx == nil || tenantID == "" {
		return ctx, func() {}
	}
	active := &atomic.Bool{}
	active.Store(true)
	prev, _ := snapshotVar.Current(ctx)
	e := &entry{
		db:       db,
		tenantID: tenantID,
		tx:       tx,
		active:   active,
		prev:     prev,
	}
	return snapshotVar.With(ctx, e), func() {
		active.Store(false)
	}
}

// Lookup returns the innermost active *sql.Tx attached for (db, tenantID).
// Entries belonging to a different *sql.DB, a different tenant, or a finished
// transaction are skipped.
func Lookup(ctx context.Context, db *sql.DB, tenantID string) (*sql.Tx, bool) {
	if ctx == nil || db == nil || tenantID == "" {
		return nil, false
	}
	cur, ok := snapshotVar.Current(ctx)
	if !ok {
		return nil, false
	}
	for e := cur; e != nil; e = e.prev {
		if e.db == db && e.tenantID == tenantID && e.active.Load() {
			return e.tx, true
		}
	}
	return nil, false
}
