package sqlite_test

import (
	"context"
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
