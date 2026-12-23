package ent

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	es "entgo.io/ent/dialect/sql"
	"entgo.io/ent/dialect/sql/sqlgraph"
	"entgo.io/ent/schema/field"
	"github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/uow"
)

func stressDriver(t *testing.T, b context.Context, m uow.UnitOfWorkManager, d *Driver, pool *sql.DB, engine database.Engine) {
	t.Helper()
	rw := uow.Options{Mode: uow.ReadWrite}
	for _, lock := range []string{"FOR NO KEY UPDATE", "FOR KEY SHARE", "LOCK IN SHARE MODE", "FOR\nUPDATE"} {
		err := m.Within(b, uow.Options{Mode: uow.ReadOnly}, func(c context.Context) error {
			return d.Query(c, "SELECT id FROM ent_probe "+lock, nil, &es.Rows{})
		})
		if !errors.Is(err, uow.ErrReadOnly) {
			t.Fatalf("%q escaped readonly guard: %v", lock, err)
		}
	}
	ctx, stop := context.WithTimeout(b, 45*time.Second)
	defer stop()
	const n = 64
	undo := errors.New("intentional rollback")
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := range n {
		wg.Go(func() {
			<-start
			e := m.Within(ctx, rw, func(c context.Context) error {
				tx, err := d.Tx(c)
				if err != nil {
					return err
				}
				spec := sqlgraph.NewCreateSpec("ent_probe", &sqlgraph.FieldSpec{Column: "id", Type: field.TypeInt64})
				spec.SetField("label", field.TypeString, fmt.Sprintf("batch-%d", i))
				if err = sqlgraph.CreateNode(c, d, spec); err != nil {
					return err
				}
				if err = tx.Commit(); err != nil {
					return err
				}
				if i%2 == 0 {
					return undo
				}
				return nil
			})
			if i%2 == 0 && !errors.Is(e, undo) || i%2 != 0 && e != nil {
				t.Errorf("writer %d: %v / %v", i, e, errors.Unwrap(e))
			}
		})
	}
	close(start)
	wg.Wait()
	rows, err := pool.QueryContext(ctx, "SELECT label FROM ent_probe WHERE label LIKE 'batch-%'")
	must(t, err)
	seen := map[string]int{}
	for rows.Next() {
		var label string
		must(t, rows.Scan(&label))
		seen[label]++
	}
	must(t, rows.Err())
	must(t, rows.Close())
	for i := range n {
		if seen[fmt.Sprintf("batch-%d", i)] != i%2 {
			t.Fatalf("incorrect outcome %d", i)
		}
	}
	// A cursor held by one goroutine excludes a second command.
	err = m.Within(ctx, rw, func(c context.Context) error {
		var r es.Rows
		if e := d.Query(c, "SELECT label FROM ent_probe", nil, &r); e != nil {
			return e
		}
		defer r.Close()
		result := make(chan error, 1)
		go func() { result <- d.Exec(c, "DELETE FROM ent_probe", nil, nil) }()
		if e := <-result; !errors.Is(e, uow.ErrBusy) {
			return fmt.Errorf("parallel SQL: %v", e)
		}
		return nil
	})
	if !errors.Is(err, uow.ErrBusy) && !errors.Is(err, uow.ErrRollbackOnly) {
		t.Fatalf("lost busy failure: %v", err)
	}
	// Scan conversion errors must poison this transaction even if swallowed.
	err = m.Within(ctx, rw, func(c context.Context) error {
		if e := d.Exec(c, "INSERT INTO ent_probe(label) VALUES ('scan-failure')", nil, nil); e != nil {
			return e
		}
		var r es.Rows
		if e := d.Query(c, "SELECT label FROM ent_probe WHERE label='scan-failure'", nil, &r); e != nil {
			return e
		}
		defer r.Close()
		var bad int
		if !r.Next() || r.Scan(&bad) == nil {
			t.Fatal("expected conversion failure")
		}
		return nil
	})
	if err == nil {
		t.Fatal("swallowed conversion failure committed")
	}
	if !errors.Is(err, uow.ErrRollbackOnly) {
		t.Fatalf("scan error did not mark rollback-only: %v", err)
	}
	// Drop the server connection after an uncommitted insert. SQLite uses
	// cancellation of the live transaction because it has no backend process.
	err = m.Within(ctx, rw, func(c context.Context) error {
		if e := d.Exec(c, "INSERT INTO ent_probe(label) VALUES ('disconnected')", nil, nil); e != nil {
			return e
		}
		x, e := database.Current(c)
		if e != nil {
			return e
		}
		switch engine {
		case database.EnginePostgres:
			var pid int32
			if e = x.QueryRow(c, "SELECT pg_backend_pid()").Scan(&pid); e != nil {
				t.Fatal(e)
			}
			var killed bool
			if e = pool.QueryRowContext(ctx, "SELECT pg_terminate_backend($1, 3000)", pid).Scan(&killed); e != nil || !killed {
				t.Fatal("terminate", e)
			}
		case database.EngineMySQL:
			var pid int64
			if e = x.QueryRow(c, "SELECT CONNECTION_ID()").Scan(&pid); e != nil {
				t.Fatal(e)
			}
			if _, e = pool.ExecContext(ctx, fmt.Sprintf("KILL CONNECTION %d", pid)); e != nil {
				t.Fatal(e)
			}
		default:
			cancelled, cancel := context.WithCancel(c)
			cancel()
			c = cancelled
		}
		return d.Exec(c, "DELETE FROM ent_probe", nil, nil)
	})
	if err == nil {
		t.Fatal("disconnect accepted")
	}
	must(t, m.Within(ctx, rw, func(c context.Context) error {
		return d.Exec(c, "INSERT INTO ent_probe(label) VALUES ('recovered')", nil, nil)
	}))
	var count, bad, recovered int
	must(t, pool.QueryRowContext(ctx, "SELECT COUNT(*),SUM(CASE WHEN label IN ('scan-failure','disconnected') THEN 1 ELSE 0 END),SUM(CASE WHEN label='recovered' THEN 1 ELSE 0 END) FROM ent_probe").Scan(&count, &bad, &recovered))
	if count != 2+n/2+1 || bad != 0 || recovered != 1 {
		t.Fatal(count, bad, recovered)
	}
}
