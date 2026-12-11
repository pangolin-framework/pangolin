package datafilter_test

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"testing"
	"testing/fstest"
	"time"

	"github.com/pangolin-framework/pangolin/domain"
	"github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/datafilter"
	"github.com/pangolin-framework/pangolin/persistence/migration"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/security/scope"
	"github.com/pangolin-framework/pangolin/tests/usecases/internal/ucharness"
)

type filteredItem struct {
	ID string
	domain.Versioned
	domain.SoftDeletable
}

var filteredMeta = database.MustEntityMeta[filteredItem](database.EntityConfig{
	Table:     "uc_df_items",
	OwnerMode: database.OwnerModeScopeAware,
})

func migrateFilterItems(t *testing.T, env *ucharness.Env) {
	t.Helper()
	var ddl string
	switch env.Engine {
	case ucharness.Postgres:
		ddl = `-- +goose Up
CREATE TABLE IF NOT EXISTS uc_df_items (
  tenant_id TEXT NOT NULL,
  scope_kind TEXT NOT NULL,
  scope_id TEXT NOT NULL,
  id TEXT NOT NULL,
  version BIGINT NOT NULL DEFAULT 1,
  deleted_at TIMESTAMPTZ NULL,
  deleted_by TEXT NULL,
  PRIMARY KEY (tenant_id, scope_kind, scope_id, id)
);
GRANT SELECT,INSERT,UPDATE,DELETE ON uc_df_items TO pangolin_app,pangolin_worker;
-- +goose Down
DROP TABLE IF EXISTS uc_df_items;`
	case ucharness.MySQL:
		ddl = `-- +goose Up
CREATE TABLE IF NOT EXISTS uc_df_items (
  tenant_id VARCHAR(128) NOT NULL,
  scope_kind VARCHAR(64) NOT NULL,
  scope_id VARCHAR(128) NOT NULL,
  id VARCHAR(128) NOT NULL,
  version BIGINT NOT NULL DEFAULT 1,
  deleted_at DATETIME(6) NULL,
  deleted_by VARCHAR(128) NULL,
  PRIMARY KEY (tenant_id, scope_kind, scope_id, id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;
-- +goose Down
DROP TABLE IF EXISTS uc_df_items;`
	default:
		ddl = `-- +goose Up
CREATE TABLE IF NOT EXISTS uc_df_items (
  tenant_id TEXT NOT NULL,
  scope_kind TEXT NOT NULL,
  scope_id TEXT NOT NULL,
  id TEXT NOT NULL,
  version INTEGER NOT NULL DEFAULT 1,
  deleted_at TEXT NULL,
  deleted_by TEXT NULL,
  PRIMARY KEY (tenant_id, scope_kind, scope_id, id)
);
-- +goose Down
DROP TABLE IF EXISTS uc_df_items;`
	}
	sources := map[string]fs.FS{
		"tenancy":     ucharness.TenancyMigration(env.Engine).FS,
		"scope":       ucharness.ScopeMigration(env.Engine).FS,
		"uc_df_items": fstest.MapFS{"4800099_uc_df_items.sql": {Data: []byte(ddl)}},
	}
	mods := []migration.ModuleMigrations{
		{Module: "tenancy", Directory: "tenancy"},
		{Module: "scope", DependsOn: []string{"tenancy"}, Directory: "scope"},
		{Module: "uc_df_items", DependsOn: []string{"scope"}, Directory: "uc_df_items"},
	}
	runner, err := migration.New(env.MigrationDB(), env.Dialect, migration.JoinFS(sources), 3000001, 4800099)
	if err != nil {
		t.Fatalf("migration.New: %v", err)
	}
	if err := runner.Apply(context.Background(), mods); err != nil {
		t.Fatalf("Apply: %v", err)
	}
}

func TestUC_DF_01_SoftDeleteFilterDefaultAndDisableScope(t *testing.T) {
	ucharness.ForEachEngine(t, func(t *testing.T, env *ucharness.Env) {
		migrateFilterItems(t, env)
		mgr := env.NewUOW()
		actors := ucharness.NewActors(t, env)
		alphaCtx := actors.AsUser(t, "t-alpha", "alice")
		betaCtx := actors.AsUser(t, "t-beta", "bob")

		// Seed one active row and one soft-deleted row in t-alpha, and one soft-deleted row in t-beta.
		seed := func(ctx context.Context, id string, softDelete bool) {
			if err := mgr.Within(ctx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
				exec, _ := database.Current(work)
				q, args, err := filteredMeta.BuildInsert(work, env.Dialect, []database.ColumnValue{
					{Column: "id", Value: id},
					{Column: "version", Value: int64(1)},
				})
				if err != nil {
					return err
				}
				if _, err := exec.Exec(work, q, args...); err != nil {
					return err
				}
				if softDelete {
					dq, dargs, err := filteredMeta.BuildSoftDelete(work, env.Dialect, time.Now().UTC(), "alice", 1, func(wb *database.WhereBuilder) {
						wb.Eq("id", id)
					})
					if err != nil {
						return err
					}
					_, err = exec.Exec(work, dq, dargs...)
					return err
				}
				return nil
			}); err != nil {
				t.Fatalf("seed(%s): %v", id, err)
			}
		}
		seed(alphaCtx, "active-1", false)
		seed(alphaCtx, "deleted-1", true)
		seed(betaCtx, "deleted-beta", true)

		countVisible := func(ctx context.Context) int64 {
			var c int64
			err := mgr.Within(ctx, uow.Options{Mode: uow.ReadOnly}, func(work context.Context) error {
				exec, _ := database.Current(work)
				q, args, err := filteredMeta.BuildCount(work, env.Dialect, nil)
				if err != nil {
					return err
				}
				return exec.QueryRow(work, q, args...).Scan(&c)
			})
			if err != nil {
				t.Fatalf("countVisible: %v", err)
			}
			return c
		}

		t.Run("happy-default-hides-deleted-disable-exposes-then-restores", func(t *testing.T) {
			if !datafilter.IsEnabled[domain.SoftDeleteEntity](alphaCtx) {
				t.Fatal("SoftDeleteEntity filter should default to enabled")
			}
			if got := countVisible(alphaCtx); got != 1 {
				t.Fatalf("default visible count = %d, want 1", got)
			}

			var insideCount int64
			if err := datafilter.Disable[domain.SoftDeleteEntity](alphaCtx, func(noFilterCtx context.Context) error {
				if datafilter.IsEnabled[domain.SoftDeleteEntity](noFilterCtx) {
					return errors.New("expected SoftDeleteEntity disabled inside callback")
				}
				insideCount = countVisible(noFilterCtx)
				return nil
			}); err != nil {
				t.Fatalf("Disable: %v", err)
			}
			if insideCount != 2 {
				t.Fatalf("inside Disable count = %d, want 2 (active + alpha deleted only, not beta)", insideCount)
			}

			// Restored after Disable callback returns.
			if !datafilter.IsEnabled[domain.SoftDeleteEntity](alphaCtx) {
				t.Fatal("SoftDeleteEntity filter should be restored after Disable")
			}
			if got := countVisible(alphaCtx); got != 1 {
				t.Fatalf("restored visible count = %d, want 1", got)
			}

			// Independent Observer confirms all 3 physical rows exist.
			if cnt := env.Observer.Count(t, "uc_df_items", ""); cnt != 3 {
				t.Fatalf("Observer total rows = %d, want 3", cnt)
			}
		})

		t.Run("negative-owner-isolation-still-enforced-when-softdelete-disabled", func(t *testing.T) {
			var betaInside int64
			_ = datafilter.Disable[domain.SoftDeleteEntity](betaCtx, func(noFilterCtx context.Context) error {
				betaInside = countVisible(noFilterCtx)
				return nil
			})
			if betaInside != 1 {
				t.Fatalf("beta inside Disable count = %d, want 1 (never leaks alpha rows)", betaInside)
			}
		})

		t.Run("boundary-panic-inside-Disable-preserves-enclosing-filter", func(t *testing.T) {
			func() {
				defer func() { _ = recover() }()
				_ = datafilter.Disable[domain.SoftDeleteEntity](alphaCtx, func(noFilterCtx context.Context) error {
					panic("boom")
				})
			}()
			if !datafilter.IsEnabled[domain.SoftDeleteEntity](alphaCtx) {
				t.Fatal("enclosing context filter mutated across panic")
			}
		})
	})
}

type customProtectedBoundary struct{}
type embeddingProtected struct {
	customProtectedBoundary
}

func TestUC_DF_02_ProtectedFilterCannotBeDisabled(t *testing.T) {
	if err := datafilter.RegisterProtected[customProtectedBoundary](); err != nil {
		t.Fatalf("RegisterProtected: %v", err)
	}

	t.Run("negative-protected-security-types-cannot-be-disabled", func(t *testing.T) {
		ctx := context.Background()
		for _, fn := range []struct {
			name string
			run  func() error
		}{
			{"scope.ScopeBinding", func() error {
				return datafilter.Disable[scope.ScopeBinding](ctx, func(context.Context) error { return nil })
			}},
			{"scope.ScopeRef", func() error {
				return datafilter.Disable[scope.ScopeRef](ctx, func(context.Context) error { return nil })
			}},
			{"database.Owner", func() error {
				return datafilter.Disable[database.Owner](ctx, func(context.Context) error { return nil })
			}},
			{"customProtectedBoundary", func() error {
				return datafilter.Disable[customProtectedBoundary](ctx, func(context.Context) error { return nil })
			}},
			{"embeddingProtected", func() error {
				return datafilter.Disable[embeddingProtected](ctx, func(context.Context) error { return nil })
			}},
		} {
			err := fn.run()
			if !errors.Is(err, datafilter.ErrProtectedFilter) {
				t.Fatalf("Disable[%s] err = %v, want ErrProtectedFilter", fn.name, err)
			}
		}

		if _, err := datafilter.WithDisabled[customProtectedBoundary](ctx); !errors.Is(err, datafilter.ErrProtectedFilter) {
			t.Fatalf("WithDisabled[customProtectedBoundary] err = %v, want ErrProtectedFilter", err)
		}
	})

	t.Run("happy-IsProtected-reports-true-for-registered-boundary", func(t *testing.T) {
		if !datafilter.IsProtected[customProtectedBoundary]() {
			t.Fatal("expected IsProtected[customProtectedBoundary] == true")
		}
		if !datafilter.IsProtected[embeddingProtected]() {
			t.Fatal("expected IsProtected[embeddingProtected] == true")
		}
		if datafilter.IsProtected[domain.SoftDeleteEntity]() {
			t.Fatal("SoftDeleteEntity should not be protected")
		}
	})

	t.Run("boundary-Enable-on-protected-filter-also-rejected", func(t *testing.T) {
		if err := datafilter.Enable[customProtectedBoundary](context.Background(), func(context.Context) error { return nil }); !errors.Is(err, datafilter.ErrProtectedFilter) {
			t.Fatalf("Enable[customProtectedBoundary] err = %v, want ErrProtectedFilter", err)
		}
		_ = fmt.Sprint("ok")
	})
}

func TestUC_DF_03_NestedEnableDisableAndConcurrentGoroutinesIsolated(t *testing.T) {
	type customFilter struct{}

	t.Run("happy-nested-disable-enable-restores-outer-frame", func(t *testing.T) {
		base := context.Background()
		if !datafilter.IsEnabled[customFilter](base) {
			t.Fatal("default filter should be enabled")
		}
		err := datafilter.Disable[customFilter](base, func(disCtx context.Context) error {
			if datafilter.IsEnabled[customFilter](disCtx) {
				return errors.New("expected disabled inside Disable")
			}
			return datafilter.Enable[customFilter](disCtx, func(enCtx context.Context) error {
				if !datafilter.IsEnabled[customFilter](enCtx) {
					return errors.New("expected enabled inside nested Enable")
				}
				if datafilter.IsEnabled[customFilter](disCtx) {
					return errors.New("outer Disable mutated by inner Enable")
				}
				return nil
			})
		})
		if err != nil {
			t.Fatalf("nested Disable/Enable: %v", err)
		}
		if !datafilter.IsEnabled[customFilter](base) {
			t.Fatal("base ctx mutated")
		}
	})

	t.Run("happy-parallel-goroutines-have-independent-filter-states", func(t *testing.T) {
		errs := ucharness.RunBarrier(16, func(idx int) error {
			base := context.Background()
			if idx%2 == 0 {
				return datafilter.Enable[customFilter](base, func(ctx context.Context) error {
					if !datafilter.IsEnabled[customFilter](ctx) {
						return errors.New("even expected enabled")
					}
					return nil
				})
			}
			return datafilter.Disable[customFilter](base, func(ctx context.Context) error {
				if datafilter.IsEnabled[customFilter](ctx) {
					return errors.New("odd expected disabled")
				}
				return nil
			})
		})
		if len(errs) > 0 {
			t.Fatalf("concurrent datafilter errs: %v", errs)
		}
	})

	t.Run("negative-non-struct-primitive-filter-type-rejected", func(t *testing.T) {
		if err := datafilter.Enable[string](context.Background(), func(context.Context) error { return nil }); !errors.Is(err, datafilter.ErrInvalidFilterType) {
			t.Fatalf("primitive filter err = %v, want ErrInvalidFilterType", err)
		}
	})
}

func TestUC_DF_04_InvalidFilterTypeRejected(t *testing.T) {
	type validFilter struct{}

	t.Run("negative-primitives-slices-maps-and-double-pointer-rejected", func(t *testing.T) {
		ctx := context.Background()
		if err := datafilter.Disable[int](ctx, func(context.Context) error { return nil }); !errors.Is(err, datafilter.ErrInvalidFilterType) {
			t.Fatalf("Disable[int] err = %v, want ErrInvalidFilterType", err)
		}
		if err := datafilter.Disable[[]string](ctx, func(context.Context) error { return nil }); !errors.Is(err, datafilter.ErrInvalidFilterType) {
			t.Fatalf("Disable[[]string] err = %v, want ErrInvalidFilterType", err)
		}
		if err := datafilter.Disable[map[string]any](ctx, func(context.Context) error { return nil }); !errors.Is(err, datafilter.ErrInvalidFilterType) {
			t.Fatalf("Disable[map] err = %v, want ErrInvalidFilterType", err)
		}
		if _, err := datafilter.WithDisabled[**validFilter](ctx); !errors.Is(err, datafilter.ErrInvalidFilterType) {
			t.Fatalf("WithDisabled[**validFilter] err = %v, want ErrInvalidFilterType", err)
		}
		if err := datafilter.RegisterProtected[int](); !errors.Is(err, datafilter.ErrInvalidFilterType) {
			t.Fatalf("RegisterProtected[int] err = %v, want ErrInvalidFilterType", err)
		}
	})

	t.Run("happy-single-pointer-normalizes-to-struct-filter", func(t *testing.T) {
		err := datafilter.Disable[*validFilter](context.Background(), func(ctx context.Context) error {
			if datafilter.IsEnabled[validFilter](ctx) {
				return errors.New("expected validFilter disabled via *validFilter")
			}
			if datafilter.IsEnabled[*validFilter](ctx) {
				return errors.New("expected *validFilter disabled")
			}
			return nil
		})
		if err != nil {
			t.Fatalf("Disable[*validFilter]: %v", err)
		}
	})

	t.Run("boundary-invalid-type-WithEnabled-and-WithDisabled-reject-without-panic", func(t *testing.T) {
		if _, err := datafilter.WithEnabled[int](context.Background()); !errors.Is(err, datafilter.ErrInvalidFilterType) {
			t.Fatalf("WithEnabled[int] err = %v, want ErrInvalidFilterType", err)
		}
		if _, err := datafilter.WithDisabled[int](context.Background()); !errors.Is(err, datafilter.ErrInvalidFilterType) {
			t.Fatalf("WithDisabled[int] err = %v, want ErrInvalidFilterType", err)
		}
		if datafilter.IsProtected[**validFilter]() {
			t.Fatal("IsProtected[**validFilter] should be false")
		}
	})
}
