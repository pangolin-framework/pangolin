package sqlite_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/platform/sequence"
	"github.com/pangolin-framework/pangolin/tests/usecases/internal/ucharness"
)

func TestUC_SQ_01_Concurrent8WritersNoSQLiteBusy(t *testing.T) {
	ucharness.ForEngines(t, []database.Engine{ucharness.SQLite}, func(t *testing.T, env *ucharness.Env) {
		ucharness.Migrate(t, env,
			ucharness.TenancyMigration(env.Engine),
			ucharness.SequenceMigration(env.Engine),
		)
		mgr := env.NewUOW()
		actors := ucharness.NewActors(t, env)
		ctx := actors.AsUser(t, "t-alpha", "alice")
		seqStore := sequence.NewStore(env.Dialect)
		tbl := env.Observer.Table("pangolin_sequence", "sequences")

		t.Run("happy-8-concurrent-writers-succeed-without-sqlite-busy", func(t *testing.T) {
			var successes atomic.Int64
			errs := ucharness.RunBarrier(8, func(idx int) error {
				err := mgr.Within(ctx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
					_, err := seqStore.Next(work, fmt.Sprintf("sq-writer-%d", idx), "2026")
					return err
				})
				if err == nil {
					successes.Add(1)
				}
				return err
			})
			for _, err := range errs {
				if strings.Contains(err.Error(), "SQLITE_BUSY") || strings.Contains(err.Error(), "database is locked") {
					t.Fatalf("unexpected SQLITE_BUSY error: %v", err)
				}
			}
			if len(errs) > 0 || successes.Load() != 8 {
				t.Fatalf("successes=%d errs=%v, want 8/nil", successes.Load(), errs)
			}
			if cnt := env.Observer.Count(t, tbl, "tenant_id='t-alpha'"); cnt != 8 {
				t.Fatalf("Observer count = %d, want 8", cnt)
			}
		})

		t.Run("negative-concurrent-rollbacks-leave-zero-residue", func(t *testing.T) {
			errs := ucharness.RunBarrier(8, func(idx int) error {
				err := mgr.Within(ctx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
					if _, err := seqStore.Next(work, fmt.Sprintf("sq-rb-%d", idx), "2026"); err != nil {
						return err
					}
					return fmt.Errorf("rollback-%d", idx)
				})
				if err == nil {
					return fmt.Errorf("expected rollback error")
				}
				return nil
			})
			if len(errs) > 0 {
				t.Fatalf("unexpected barrier errors: %v", errs)
			}
			if cnt := env.Observer.Count(t, tbl, "name LIKE 'sq-rb-%'"); cnt != 0 {
				t.Fatalf("rolled-back writers left %d rows", cnt)
			}
		})

		t.Run("boundary-concurrent-readers-and-writers-no-busy", func(t *testing.T) {
			errs := ucharness.RunBarrier(8, func(idx int) error {
				if idx%2 == 0 {
					return mgr.Within(ctx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
						_, err := seqStore.Next(work, fmt.Sprintf("sq-rw-%d", idx), "2026")
						return err
					})
				}
				return mgr.Within(ctx, uow.Options{Mode: uow.ReadOnly}, func(work context.Context) error {
					exec, err := database.Current(work)
					if err != nil {
						return err
					}
					var c int64
					return exec.QueryRow(work, fmt.Sprintf("SELECT COUNT(*) FROM %s", tbl)).Scan(&c)
				})
			})
			if len(errs) > 0 {
				t.Fatalf("concurrent readers+writers errors: %v", errs)
			}
		})
	})
}

func TestUC_SQ_02_ForeignKeysEnforced(t *testing.T) {
	ucharness.ForEngines(t, []database.Engine{ucharness.SQLite}, func(t *testing.T, env *ucharness.Env) {
		ucharness.Migrate(t, env, ucharness.TenancyMigration(env.Engine))
		mgr := env.NewUOW()
		actors := ucharness.NewActors(t, env)
		ctx := actors.AsUser(t, "t-alpha", "alice")

		env.Observer.Exec(t, `CREATE TABLE uc_sq02_parent (id TEXT PRIMARY KEY)`)
		env.Observer.Exec(t, `CREATE TABLE uc_sq02_child (id TEXT PRIMARY KEY, parent_id TEXT NOT NULL REFERENCES uc_sq02_parent(id))`)
		env.Observer.Exec(t, `INSERT INTO uc_sq02_parent(id) VALUES ('p1')`)

		t.Run("happy-valid-fk-reference-commits", func(t *testing.T) {
			err := mgr.Within(ctx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
				ex, _ := database.Current(work)
				_, err := ex.Exec(work, `INSERT INTO uc_sq02_child(id, parent_id) VALUES ('c1', 'p1')`)
				return err
			})
			if err != nil || env.Observer.Count(t, "uc_sq02_child", "id='c1'") != 1 {
				t.Fatalf("valid FK err=%v", err)
			}
		})

		t.Run("negative-dangling-fk-reference-rejected-with-zero-residue", func(t *testing.T) {
			err := mgr.Within(ctx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
				ex, _ := database.Current(work)
				_, err := ex.Exec(work, `INSERT INTO uc_sq02_child(id, parent_id) VALUES ('c-bad', 'no-such-parent')`)
				return err
			})
			if err == nil || env.Observer.Count(t, "uc_sq02_child", "id='c-bad'") != 0 {
				t.Fatalf("expected FK violation, got err=%v", err)
			}
		})

		t.Run("boundary-deleting-referenced-parent-rejected", func(t *testing.T) {
			err := mgr.Within(ctx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
				ex, _ := database.Current(work)
				_, err := ex.Exec(work, `DELETE FROM uc_sq02_parent WHERE id='p1'`)
				return err
			})
			if err == nil || env.Observer.Count(t, "uc_sq02_parent", "id='p1'") != 1 {
				t.Fatalf("expected parent delete with child FK to fail, err=%v", err)
			}
			_ = errors.New("")
		})
	})
}
