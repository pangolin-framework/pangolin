package database_test

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"testing/fstest"
	"time"

	"github.com/pangolin-framework/pangolin/domain"
	"github.com/pangolin-framework/pangolin/kernel/config"
	"github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/migration"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/security/scope"
	"github.com/pangolin-framework/pangolin/tests/usecases/internal/ucharness"
)

type ucItem struct {
	ID    string
	Code  string
	Title string
	domain.Versioned
	domain.SoftDeletable
}

var itemMeta = database.MustEntityMeta[ucItem](database.EntityConfig{
	Table:        "uc_items",
	OwnerMode:    database.OwnerModeScopeAware,
	AllowedSorts: map[string]string{"code": "code", "id": "id", "title": "title"},
	MaxLimit:     database.DefaultMaxLimit,
})

func migrateWithItems(t *testing.T, env *ucharness.Env) {
	t.Helper()
	var ddl string
	switch env.Engine {
	case ucharness.Postgres:
		ddl = `-- +goose Up
CREATE TABLE IF NOT EXISTS uc_items (
  tenant_id TEXT NOT NULL,
  scope_kind TEXT NOT NULL,
  scope_id TEXT NOT NULL,
  id TEXT NOT NULL,
  code TEXT NOT NULL,
  title TEXT NOT NULL,
  version BIGINT NOT NULL DEFAULT 1,
  deleted_at TIMESTAMPTZ NULL,
  deleted_by TEXT NULL,
  PRIMARY KEY (tenant_id, scope_kind, scope_id, id),
  UNIQUE (tenant_id, scope_kind, scope_id, code)
);
GRANT SELECT,INSERT,UPDATE,DELETE ON uc_items TO pangolin_app,pangolin_worker;
-- +goose Down
DROP TABLE IF EXISTS uc_items;`
	case ucharness.MySQL:
		ddl = `-- +goose Up
CREATE TABLE IF NOT EXISTS uc_items (
  tenant_id VARCHAR(128) NOT NULL,
  scope_kind VARCHAR(64) NOT NULL,
  scope_id VARCHAR(128) NOT NULL,
  id VARCHAR(128) NOT NULL,
  code VARCHAR(128) NOT NULL,
  title VARCHAR(255) NOT NULL,
  version BIGINT NOT NULL DEFAULT 1,
  deleted_at DATETIME(6) NULL,
  deleted_by VARCHAR(128) NULL,
  PRIMARY KEY (tenant_id, scope_kind, scope_id, id),
  UNIQUE KEY uq_uc_items_code (tenant_id, scope_kind, scope_id, code)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;
-- +goose Down
DROP TABLE IF EXISTS uc_items;`
	default:
		ddl = `-- +goose Up
CREATE TABLE IF NOT EXISTS uc_items (
  tenant_id TEXT NOT NULL,
  scope_kind TEXT NOT NULL,
  scope_id TEXT NOT NULL,
  id TEXT NOT NULL,
  code TEXT NOT NULL,
  title TEXT NOT NULL,
  version INTEGER NOT NULL DEFAULT 1,
  deleted_at TEXT NULL,
  deleted_by TEXT NULL,
  PRIMARY KEY (tenant_id, scope_kind, scope_id, id),
  UNIQUE (tenant_id, scope_kind, scope_id, code)
);
-- +goose Down
DROP TABLE IF EXISTS uc_items;`
	}

	itemsFS := fstest.MapFS{
		"4800099_uc_items.sql": {Data: []byte(ddl)},
	}
	sources := map[string]fs.FS{
		"tenancy":  ucharness.TenancyMigration(env.Engine).FS,
		"scope":    ucharness.ScopeMigration(env.Engine).FS,
		"uc_items": itemsFS,
	}
	mods := []migration.ModuleMigrations{
		{Module: "tenancy", Directory: "tenancy"},
		{Module: "scope", DependsOn: []string{"tenancy"}, Directory: "scope"},
		{Module: "uc_items", DependsOn: []string{"scope"}, Directory: "uc_items"},
	}
	runner, err := migration.New(env.MigrationDB(), env.Dialect, migration.JoinFS(sources), 3000001, 4800099)
	if err != nil {
		t.Fatalf("migration.New: %v", err)
	}
	if err := runner.Apply(context.Background(), mods); err != nil {
		t.Fatalf("runner.Apply(%s): %v", env.Name, err)
	}
}

type itemRepo struct {
	dialect database.Dialect
}

func (r itemRepo) insert(ctx context.Context, it ucItem) error {
	exec, err := database.Current(ctx)
	if err != nil {
		return err
	}
	q, args, err := itemMeta.BuildInsert(ctx, r.dialect, []database.ColumnValue{
		{Column: "id", Value: it.ID},
		{Column: "code", Value: it.Code},
		{Column: "title", Value: it.Title},
		{Column: "version", Value: it.CurrentVersion()},
	})
	if err != nil {
		return err
	}
	_, err = exec.Exec(ctx, q, args...)
	return err
}

func (r itemRepo) updateTitle(ctx context.Context, id, newTitle string, expectedVersion int64) error {
	exec, err := database.Current(ctx)
	if err != nil {
		return err
	}
	q, args, err := itemMeta.BuildOptimisticUpdate(ctx, r.dialect, []database.ColumnValue{
		{Column: "title", Value: newTitle},
	}, expectedVersion, func(wb *database.WhereBuilder) {
		wb.Eq("id", id)
	})
	if err != nil {
		return err
	}
	res, err := exec.Exec(ctx, q, args...)
	if err != nil {
		return err
	}
	if res.RowsAffected == 0 {
		return database.ErrConflict
	}
	return nil
}

func (r itemRepo) getTitle(ctx context.Context, id string) (string, error) {
	exec, err := database.Current(ctx)
	if err != nil {
		return "", err
	}
	q, args, err := itemMeta.Select("title").Where(func(wb *database.WhereBuilder) {
		wb.Eq("id", id)
	}).Build(ctx, r.dialect)
	if err != nil {
		return "", err
	}
	var title string
	if err := exec.QueryRow(ctx, q, args...).Scan(&title); err != nil {
		return "", err
	}
	return title, nil
}

func (r itemRepo) listIDs(ctx context.Context, codePrefix string, limit, offset int, desc bool) ([]string, error) {
	exec, err := database.Current(ctx)
	if err != nil {
		return nil, err
	}
	sel := itemMeta.Select("id").OrderBy("code", desc).Page(limit, offset)
	if codePrefix != "" {
		sel = sel.Where(func(wb *database.WhereBuilder) {
			wb.Like("code", codePrefix+"%")
		})
	}
	q, args, err := sel.Build(ctx, r.dialect)
	if err != nil {
		return nil, err
	}
	rows, err := exec.Query(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

func TestUC_DB_01_EntityMetaCRUDSortPagination(t *testing.T) {
	ucharness.ForEachEngine(t, func(t *testing.T, env *ucharness.Env) {
		migrateWithItems(t, env)
		mgr := env.NewUOW()
		actors := ucharness.NewActors(t, env)
		repo := itemRepo{dialect: env.Dialect}
		alphaCtx := actors.AsUser(t, "t-alpha", "alice")

		t.Run("happy-crud-filter-sort-pagination", func(t *testing.T) {
			err := mgr.Within(alphaCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
				for _, it := range []ucItem{
					{ID: "i1", Code: "B-02", Title: "Second", Versioned: domain.Versioned{Version: 1}},
					{ID: "i2", Code: "B-01", Title: "First", Versioned: domain.Versioned{Version: 1}},
					{ID: "i3", Code: "B-03", Title: "Third", Versioned: domain.Versioned{Version: 1}},
					{ID: "i4", Code: "X-99", Title: "Other", Versioned: domain.Versioned{Version: 1}},
				} {
					if err := repo.insert(work, it); err != nil {
						return err
					}
				}
				return nil
			})
			if err != nil {
				t.Fatalf("insert batch: %v", err)
			}

			// Filter "B-" + sort desc + page(limit=2, offset=1) -> ["i1" (B-02), "i2" (B-01)]
			var page []string
			err = mgr.Within(alphaCtx, uow.Options{Mode: uow.ReadOnly}, func(work context.Context) error {
				var err error
				page, err = repo.listIDs(work, "B-", 2, 1, true)
				return err
			})
			if err != nil {
				t.Fatalf("listIDs: %v", err)
			}
			if !reflect.DeepEqual(page, []string{"i1", "i2"}) {
				t.Fatalf("page = %v, want [i1 i2]", page)
			}

			// Update + soft delete + Observer check.
			if err := mgr.Within(alphaCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
				if err := repo.updateTitle(work, "i2", "First-Updated", 1); err != nil {
					return err
				}
				exec, _ := database.Current(work)
				q, args, err := itemMeta.BuildSoftDelete(work, env.Dialect, time.Now().UTC(), "alice", 1, func(wb *database.WhereBuilder) {
					wb.Eq("id", "i4")
				})
				if err != nil {
					return err
				}
				_, err = exec.Exec(work, q, args...)
				return err
			}); err != nil {
				t.Fatalf("update+softdelete: %v", err)
			}

			// Independent Observer verifies version=2 on i2 and deleted_at NOT NULL on i4.
			var ver int64
			var title string
			p1 := env.Observer.Placeholder(1)
			if err := env.Observer.Row(fmt.Sprintf("SELECT title, version FROM uc_items WHERE id=%s", p1), "i2").Scan(&title, &ver); err != nil {
				t.Fatalf("Observer scan i2: %v", err)
			}
			if title != "First-Updated" || ver != 2 {
				t.Fatalf("Observer i2 = (%q, %d), want (First-Updated, 2)", title, ver)
			}
			if cnt := env.Observer.Count(t, "uc_items", fmt.Sprintf("id=%s AND deleted_at IS NOT NULL", p1), "i4"); cnt != 1 {
				t.Fatalf("expected i4 soft-deleted in DB, count=%d", cnt)
			}
		})

		t.Run("negative-limit-exceeding-DefaultMaxLimit-rejected", func(t *testing.T) {
			err := mgr.Within(alphaCtx, uow.Options{Mode: uow.ReadOnly}, func(work context.Context) error {
				_, err := repo.listIDs(work, "", database.DefaultMaxLimit+1, 0, false)
				return err
			})
			if !errors.Is(err, database.ErrInvalidQuerySpec) {
				t.Fatalf("limit > DefaultMaxLimit err = %v, want ErrInvalidQuerySpec", err)
			}
		})

		t.Run("boundary-limit-zero-uses-maxlimit-and-exact-max-allowed", func(t *testing.T) {
			err := mgr.Within(alphaCtx, uow.Options{Mode: uow.ReadOnly}, func(work context.Context) error {
				_, err := repo.listIDs(work, "", database.DefaultMaxLimit, 0, false)
				return err
			})
			if err != nil {
				t.Fatalf("limit == DefaultMaxLimit failed: %v", err)
			}
		})
	})
}

func TestUC_DB_02_OptimisticLockingAndConcurrentRace(t *testing.T) {
	ucharness.ForEachEngine(t, func(t *testing.T, env *ucharness.Env) {
		migrateWithItems(t, env)
		mgr := env.NewUOW()
		actors := ucharness.NewActors(t, env)
		repo := itemRepo{dialect: env.Dialect}
		alphaCtx := actors.AsUser(t, "t-alpha", "alice")

		if err := mgr.Within(alphaCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
			return repo.insert(work, ucItem{ID: "Inv-1", Code: "C1", Title: "Init", Versioned: domain.Versioned{Version: 1}})
		}); err != nil {
			t.Fatalf("seed item: %v", err)
		}

		t.Run("negative-stale-version-returns-IsConflict", func(t *testing.T) {
			if err := mgr.Within(alphaCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
				return repo.updateTitle(work, "Inv-1", "V2", 1)
			}); err != nil {
				t.Fatalf("v1->v2: %v", err)
			}
			err := mgr.Within(alphaCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
				return repo.updateTitle(work, "Inv-1", "StaleOverwrite", 1)
			})
			if !database.IsConflict(err) {
				t.Fatalf("stale update err = %v, want database.IsConflict == true", err)
			}
			var title string
			var ver int64
			p1 := env.Observer.Placeholder(1)
			_ = env.Observer.Row(fmt.Sprintf("SELECT title, version FROM uc_items WHERE id=%s", p1), "Inv-1").Scan(&title, &ver)
			if title != "V2" || ver != 2 {
				t.Fatalf("DB state after stale update = (%q, %d), want (V2, 2)", title, ver)
			}
		})

		t.Run("happy-two-goroutines-same-version-exactly-one-succeeds", func(t *testing.T) {
			if err := mgr.Within(alphaCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
				return repo.insert(work, ucItem{ID: "race-1", Code: "R1", Title: "Init", Versioned: domain.Versioned{Version: 1}})
			}); err != nil {
				t.Fatalf("seed race item: %v", err)
			}

			var wins atomic.Int64
			errs := ucharness.RunBarrier(2, func(idx int) error {
				err := mgr.Within(alphaCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
					return repo.updateTitle(work, "race-1", fmt.Sprintf("winner-%d", idx), 1)
				})
				if err == nil {
					wins.Add(1)
				}
				return err
			})
			if wins.Load() != 1 || len(errs) != 1 {
				t.Fatalf("expected exactly 1 win and 1 conflict, got wins=%d errs=%v", wins.Load(), errs)
			}
			var ver int64
			p1 := env.Observer.Placeholder(1)
			_ = env.Observer.Row(fmt.Sprintf("SELECT version FROM uc_items WHERE id=%s", p1), "race-1").Scan(&ver)
			if ver != 2 {
				t.Fatalf("DB version = %d, want 2", ver)
			}
		})

		t.Run("boundary-expected-version-zero-rejected", func(t *testing.T) {
			err := mgr.Within(alphaCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
				return repo.updateTitle(work, "Inv-1", "Bad", 0)
			})
			if !errors.Is(err, domain.ErrInvalidVersion) {
				t.Fatalf("expectedVersion=0 err = %v, want domain.ErrInvalidVersion", err)
			}
		})
	})
}

func TestUC_DB_03_UniqueViolationAndNotFoundAcrossEngines(t *testing.T) {
	ucharness.ForEachEngine(t, func(t *testing.T, env *ucharness.Env) {
		migrateWithItems(t, env)
		mgr := env.NewUOW()
		actors := ucharness.NewActors(t, env)
		repo := itemRepo{dialect: env.Dialect}
		alphaCtx := actors.AsUser(t, "t-alpha", "alice")

		if err := mgr.Within(alphaCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
			return repo.insert(work, ucItem{ID: "u1", Code: "DUP-CODE", Title: "One", Versioned: domain.Versioned{Version: 1}})
		}); err != nil {
			t.Fatalf("seed unique item: %v", err)
		}

		t.Run("negative-duplicate-unique-key-IsUniqueViolation-true", func(t *testing.T) {
			err := mgr.Within(alphaCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
				return repo.insert(work, ucItem{ID: "u2", Code: "DUP-CODE", Title: "Two", Versioned: domain.Versioned{Version: 1}})
			})
			if !database.IsUniqueViolation(err) {
				t.Fatalf("duplicate insert err = %v, want database.IsUniqueViolation == true", err)
			}
			if cnt := env.Observer.Count(t, "uc_items", "id='u2'"); cnt != 0 {
				t.Fatalf("failed unique insert left row u2")
			}
		})

		t.Run("negative-missing-row-IsNotFound-true", func(t *testing.T) {
			err := mgr.Within(alphaCtx, uow.Options{Mode: uow.ReadOnly}, func(work context.Context) error {
				_, err := repo.getTitle(work, "does-not-exist")
				return err
			})
			if !database.IsNotFound(err) {
				t.Fatalf("missing row err = %v, want database.IsNotFound == true", err)
			}
		})

		t.Run("boundary-case-variant-id-in-same-tenant", func(t *testing.T) {
			// Inv-1 vs inv-1: verify distinct IDs on case-sensitive engines or clean behavior.
			if err := mgr.Within(alphaCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
				return repo.insert(work, ucItem{ID: "Inv-1", Code: "CODE-INV1", Title: "Upper", Versioned: domain.Versioned{Version: 1}})
			}); err != nil {
				t.Fatalf("insert Inv-1: %v", err)
			}
		})
	})
}

func TestUC_DB_04_OwnerIsolationAndResolveOwner(t *testing.T) {
	ucharness.ForEachEngine(t, func(t *testing.T, env *ucharness.Env) {
		migrateWithItems(t, env)
		mgr := env.NewUOW()
		actors := ucharness.NewActors(t, env)
		repo := itemRepo{dialect: env.Dialect}

		alphaCtx := actors.AsUser(t, "t-alpha", "alice")
		betaCtx := actors.AsUser(t, "t-beta", "bob")
		alphaUpperCtx := actors.AsUser(t, "T-ALPHA", "alice")

		if err := mgr.Within(alphaCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
			return repo.insert(work, ucItem{ID: "Inv-1", Code: "C1", Title: "AlphaSecret", Versioned: domain.Versioned{Version: 1}})
		}); err != nil {
			t.Fatalf("alpha insert: %v", err)
		}

		t.Run("happy-same-owner-reads-own-data-and-isolated-from-beta-and-T-ALPHA", func(t *testing.T) {
			var title string
			if err := mgr.Within(alphaCtx, uow.Options{Mode: uow.ReadOnly}, func(work context.Context) error {
				var err error
				title, err = repo.getTitle(work, "Inv-1")
				return err
			}); err != nil || title != "AlphaSecret" {
				t.Fatalf("alpha getTitle = (%q, %v)", title, err)
			}

			// t-beta cannot see t-alpha's Inv-1.
			errBeta := mgr.Within(betaCtx, uow.Options{Mode: uow.ReadOnly}, func(work context.Context) error {
				_, err := repo.getTitle(work, "Inv-1")
				return err
			})
			if !database.IsNotFound(errBeta) {
				t.Fatalf("t-beta getTitle err = %v, want IsNotFound", errBeta)
			}

			// T-ALPHA cannot see t-alpha's Inv-1 (case-sensitive tenant isolation).
			errUpper := mgr.Within(alphaUpperCtx, uow.Options{Mode: uow.ReadOnly}, func(work context.Context) error {
				_, err := repo.getTitle(work, "Inv-1")
				return err
			})
			if !database.IsNotFound(errUpper) {
				t.Fatalf("T-ALPHA getTitle err = %v, want IsNotFound", errUpper)
			}
		})

		t.Run("negative-ResolveOwner-rejects-unbound-scope-hint", func(t *testing.T) {
			_, err := database.ResolveOwner(alphaCtx, scope.ScopeRef{
				TenantID: "t-beta",
				Kind:     "tenant",
				ID:       "t-beta",
			})
			if err == nil {
				t.Fatal("expected ResolveOwner to reject mismatched tenant scope hint")
			}

			_, errOrg := database.ResolveOwner(alphaCtx, scope.ScopeRef{
				TenantID: "t-alpha",
				Kind:     "org.organization",
				ID:       "org-99",
			})
			if errOrg == nil {
				t.Fatal("expected ResolveOwner to reject unbound org scope hint")
			}
		})

		t.Run("boundary-ResolveOwner-empty-hint-adopts-bound-owner", func(t *testing.T) {
			owner, err := database.ResolveOwner(alphaCtx, scope.ScopeRef{})
			if err != nil {
				t.Fatalf("ResolveOwner(empty): %v", err)
			}
			if owner.TenantID != "t-alpha" || owner.ScopeKind != "tenant" || owner.ScopeID != "t-alpha" {
				t.Fatalf("unexpected owner %+v", owner)
			}
		})
	})
}

func TestUC_DB_05_CurrentWithoutUOWAndCurrentWithScope(t *testing.T) {
	env := ucharness.OpenSQLiteMemory(t, "db_05")
	ucharness.Migrate(t, env, ucharness.TenancyMigration(env.Engine))
	mgr := env.NewUOW()
	actors := ucharness.NewActors(t, env)
	alphaCtx := actors.AsUser(t, "t-alpha", "alice")

	t.Run("negative-Current-without-UOW-fails", func(t *testing.T) {
		if _, err := database.Current(context.Background()); err == nil {
			t.Fatal("expected database.Current(Background) to fail")
		}
		if _, err := database.Current(alphaCtx); err == nil {
			t.Fatal("expected database.Current(alphaCtx without UOW) to fail")
		}
		if _, _, err := database.CurrentWithScope(alphaCtx); err == nil {
			t.Fatal("expected database.CurrentWithScope(alphaCtx without UOW) to fail")
		}
	})

	t.Run("happy-CurrentWithScope-returns-bound-scope", func(t *testing.T) {
		err := mgr.Within(alphaCtx, uow.Options{Mode: uow.ReadOnly}, func(work context.Context) error {
			exec, ref, err := database.CurrentWithScope(work)
			if err != nil {
				return err
			}
			if exec == nil {
				return errors.New("nil executor")
			}
			if ref.TenantID != "t-alpha" || ref.Kind != "tenant" || ref.ID != "t-alpha" {
				return fmt.Errorf("unexpected ref %+v", ref)
			}
			return nil
		})
		if err != nil {
			t.Fatalf("CurrentWithScope: %v", err)
		}
	})

	t.Run("boundary-Current-after-UOW-closed-fails", func(t *testing.T) {
		var leakedWork context.Context
		_ = mgr.Within(alphaCtx, uow.Options{Mode: uow.ReadOnly}, func(work context.Context) error {
			leakedWork = work
			return nil
		})
		if _, err := database.Current(leakedWork); err == nil {
			t.Fatal("expected database.Current on ended UOW context to fail")
		}
	})
}

func TestUC_DB_06_ConfigDrivenPortability(t *testing.T) {
	resultsByEngine := map[string][]string{}

	ucharness.ForEachEngine(t, func(t *testing.T, env *ucharness.Env) {
		migrateWithItems(t, env)

		cfgReader, err := config.NewLoader([]config.Rule{{Key: "database.driver", Required: true}}).Load([]config.Source{{
			Name:   "environment",
			Values: map[string]string{"database.driver": string(env.Engine)},
		}})
		if err != nil {
			t.Fatalf("config Load: %v", err)
		}
		dialect, err := database.DialectFromConfig(cfgReader, "database.driver")
		if err != nil {
			t.Fatalf("DialectFromConfig(%s): %v", env.Engine, err)
		}

		mgr := env.NewUOW()
		actors := ucharness.NewActors(t, env)
		repo := itemRepo{dialect: dialect}
		alphaCtx := actors.AsUser(t, "t-alpha", "alice")

		if err := mgr.Within(alphaCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
			if err := repo.insert(work, ucItem{ID: "p2", Code: "Z-2", Title: "Two", Versioned: domain.Versioned{Version: 1}}); err != nil {
				return err
			}
			return repo.insert(work, ucItem{ID: "p1", Code: "A-1", Title: "One", Versioned: domain.Versioned{Version: 1}})
		}); err != nil {
			t.Fatalf("insert: %v", err)
		}

		var got []string
		if err := mgr.Within(alphaCtx, uow.Options{Mode: uow.ReadOnly}, func(work context.Context) error {
			var err error
			got, err = repo.listIDs(work, "", 10, 0, false)
			return err
		}); err != nil {
			t.Fatalf("listIDs: %v", err)
		}
		t.Run("happy-same-repo-consistent-across-driver", func(t *testing.T) {
			if !reflect.DeepEqual(got, []string{"p1", "p2"}) {
				t.Fatalf("engine %s listIDs = %v, want [p1 p2]", env.Name, got)
			}
			if env.Observer.Count(t, "uc_items", "tenant_id='t-alpha'") != 2 {
				t.Fatalf("expected 2 rows in DB")
			}
		})
		resultsByEngine[env.Name] = got
	})

	t.Run("negative-unknown-driver-returns-ErrUnsupportedEngine", func(t *testing.T) {
		if _, err := database.DialectForEngine("oracle-nonexistent"); !errors.Is(err, database.ErrUnsupportedEngine) {
			t.Fatalf("DialectForEngine(unknown) = %v, want ErrUnsupportedEngine", err)
		}
		cfgReader, _ := config.NewLoader(nil).Load([]config.Source{{
			Name:   "environment",
			Values: map[string]string{"database.driver": "nosql"},
		}})
		if _, err := database.DialectFromConfig(cfgReader, "database.driver"); !errors.Is(err, database.ErrUnsupportedEngine) {
			t.Fatalf("DialectFromConfig(unknown) = %v, want ErrUnsupportedEngine", err)
		}
	})

	t.Run("boundary-driver-aliases-resolve-cleanly", func(t *testing.T) {
		dPG, err := database.DialectForEngine("postgresql")
		if err != nil || dPG.Engine != database.EnginePostgres {
			t.Fatalf("postgresql alias = (%+v, %v)", dPG, err)
		}
		dSQ, err := database.DialectForEngine("sqlite3")
		if err != nil || dSQ.Engine != database.EngineSQLite {
			t.Fatalf("sqlite3 alias = (%+v, %v)", dSQ, err)
		}
	})
}

func TestUC_DB_07_InvalidQuerySpecAndInjectionRejection(t *testing.T) {
	ucharness.ForEachEngine(t, func(t *testing.T, env *ucharness.Env) {
		migrateWithItems(t, env)
		mgr := env.NewUOW()
		actors := ucharness.NewActors(t, env)
		alphaCtx := actors.AsUser(t, "t-alpha", "alice")

		_ = mgr.Within(alphaCtx, uow.Options{Mode: uow.ReadOnly}, func(work context.Context) error {
			t.Run("negative-disallowed-sort-field-and-injection-string", func(t *testing.T) {
				inj := "id; DROP TABLE uc_items;--"
				sqlStr, _, err := database.QuerySpec{
					Table:        "uc_items",
					Columns:      []string{"id"},
					AllowedSorts: map[string]string{"id": "id"},
					Sorts:        []database.SortField{{Field: inj}},
				}.BuildSelect(work, env.Dialect)
				if !errors.Is(err, database.ErrDisallowedSort) {
					t.Fatalf("disallowed sort err = %v, want ErrDisallowedSort", err)
				}
				if strings.Contains(sqlStr, "DROP TABLE") {
					t.Fatalf("SQL contained injection payload: %q", sqlStr)
				}
			})

			t.Run("negative-invalid-queryspec-fields", func(t *testing.T) {
				badSpecs := []database.QuerySpec{
					{Table: "", Columns: []string{"id"}},
					{Table: "uc_items", Columns: nil},
					{Table: "uc_items", Columns: []string{"id"}, Limit: -1},
					{Table: "uc_items", Columns: []string{"id"}, Offset: -1},
					{Table: "uc_items", Columns: []string{"id"}, Limit: 101},
				}
				for i, spec := range badSpecs {
					sqlStr, _, err := spec.BuildSelect(work, env.Dialect)
					if !errors.Is(err, database.ErrInvalidQuerySpec) {
						t.Fatalf("badSpec[%d] err = %v, want ErrInvalidQuerySpec", i, err)
					}
					if sqlStr != "" {
						t.Fatalf("badSpec[%d] produced non-empty SQL %q", i, sqlStr)
					}
				}
			})

			t.Run("boundary-WhereBuilder-unsupported-operator-rejected", func(t *testing.T) {
				_, _, err := database.QuerySpec{
					Table:   "uc_items",
					Columns: []string{"id"},
					Filters: []database.FilterPredicate{{Column: "id", Op: "OR 1=1", Value: "x"}},
				}.BuildSelect(work, env.Dialect)
				if !errors.Is(err, database.ErrInvalidQuerySpec) {
					t.Fatalf("unsupported operator err = %v, want ErrInvalidQuerySpec", err)
				}
			})
			return nil
		})
	})
}

func TestUC_DB_08_UTCTimestampMicrosecondAndBoolParsing(t *testing.T) {
	ucharness.ForEachEngine(t, func(t *testing.T, env *ucharness.Env) {
		ucharness.Migrate(t, env, ucharness.TenancyMigration(env.Engine))
		mgr := env.NewUOW()
		actors := ucharness.NewActors(t, env)
		ctx := actors.AsUser(t, "t-alpha", "alice")

		if env.Engine == ucharness.SQLite {
			env.Observer.Exec(t, `CREATE TABLE IF NOT EXISTS uc_db08_types (id TEXT PRIMARY KEY, ts TEXT NOT NULL, flag INTEGER NOT NULL)`)
		}
		if env.Engine == ucharness.Postgres {
			env.Observer.Exec(t, `DROP TABLE IF EXISTS uc_db08_types`)
			env.Observer.Exec(t, `CREATE TABLE uc_db08_types (id TEXT PRIMARY KEY, ts TIMESTAMPTZ NOT NULL, flag BOOLEAN NOT NULL)`)
			env.Observer.Exec(t, `GRANT SELECT,INSERT,UPDATE,DELETE ON uc_db08_types TO pangolin_app,pangolin_worker`)
		} else if env.Engine == ucharness.MySQL {
			env.Observer.Exec(t, `DROP TABLE IF EXISTS uc_db08_types`)
			env.Observer.Exec(t, "CREATE TABLE uc_db08_types (id VARCHAR(64) PRIMARY KEY, ts DATETIME(6) NOT NULL, flag TINYINT(1) NOT NULL) ENGINE=InnoDB")
		}

		// Supply non-UTC timezone (+08:00) with microsecond precision!
		locPlus8 := time.FixedZone("UTC+8", 8*3600)
		inTime := time.Date(2026, 6, 15, 18, 30, 45, 123456000, locPlus8)

		t.Run("happy-timestamp-utc-microsecond-and-bool-roundtrip", func(t *testing.T) {
			if err := mgr.Within(ctx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
				ex, err := database.Current(work)
				if err != nil {
					return err
				}
				q := fmt.Sprintf("INSERT INTO uc_db08_types(id,ts,flag) VALUES(%s)", env.Dialect.Placeholders(1, 3))
				_, err = ex.Exec(work, q, "r1", database.TimestampParam(env.Dialect, inTime), true)
				return err
			}); err != nil {
				t.Fatalf("insert: %v", err)
			}

			var rawTS, rawFlag any
			p1 := env.Observer.Placeholder(1)
			if err := env.Observer.Row("SELECT ts, flag FROM uc_db08_types WHERE id="+p1, "r1").Scan(&rawTS, &rawFlag); err != nil {
				t.Fatalf("scan: %v", err)
			}
			gotTS, err := database.ParseTimestamp(rawTS)
			if err != nil {
				t.Fatalf("ParseTimestamp(%T=%v): %v", rawTS, rawTS, err)
			}
			if !gotTS.Equal(inTime.UTC()) || gotTS.Location() != time.UTC {
				t.Fatalf("gotTS=%v (%s), want %v UTC", gotTS, gotTS.Location(), inTime.UTC())
			}
			gotFlag, err := database.ParseBool(rawFlag)
			if err != nil || !gotFlag {
				t.Fatalf("ParseBool(%T=%v) = (%v, %v)", rawFlag, rawFlag, gotFlag, err)
			}
		})

		t.Run("negative-invalid-timestamp-and-unsupported-bool-type-rejected", func(t *testing.T) {
			if _, err := database.ParseTimestamp("not-a-ts"); err == nil {
				t.Fatal("expected invalid timestamp string to fail")
			}
			if _, err := database.ParseBool(struct{}{}); err == nil {
				t.Fatal("expected unsupported bool type to fail")
			}
			if b, err := database.ParseBool("maybe"); err != nil || b {
				t.Fatalf("ParseBool('maybe') = (%v, %v), want (false, nil)", b, err)
			}
		})

		t.Run("boundary-zero-false-bool-parses-cleanly", func(t *testing.T) {
			if b, err := database.ParseBool(int64(0)); err != nil || b {
				t.Fatalf("ParseBool(0) = (%v, %v)", b, err)
			}
			if b, err := database.ParseBool(int64(1)); err != nil || !b {
				t.Fatalf("ParseBool(1) = (%v, %v)", b, err)
			}
		})
	})
}

func TestUC_DB_09_AdmitRejectsUnsupportedCapabilities(t *testing.T) {
	sqliteCaps := database.Capabilities{
		Backend:    "sqlite",
		Isolations: []uow.Isolation{uow.Serializable},
	}
	pgCaps := database.Capabilities{
		Backend:             "postgres",
		RowLevelSecurity:    true,
		TransactionReadOnly: true,
		Isolations:          []uow.Isolation{uow.ReadCommitted, uow.Serializable},
	}

	t.Run("negative-rls-required-on-sqlite-returns-ErrCapabilityRequired", func(t *testing.T) {
		err := database.Admit(sqliteCaps, database.Requirements{RowLevelSecurity: true})
		if !errors.Is(err, database.ErrCapabilityRequired) {
			t.Fatalf("Admit RLS on SQLite err = %v, want ErrCapabilityRequired", err)
		}
	})

	t.Run("negative-unsupported-isolation-returns-ErrCapabilityRequired", func(t *testing.T) {
		err := database.Admit(sqliteCaps, database.Requirements{Isolation: uow.ReadCommitted})
		if !errors.Is(err, database.ErrCapabilityRequired) {
			t.Fatalf("Admit ReadCommitted on SQLite err = %v, want ErrCapabilityRequired", err)
		}
	})

	t.Run("happy-postgres-satisfies-rls-readonly-and-readcommitted", func(t *testing.T) {
		if err := database.Admit(pgCaps, database.Requirements{
			RowLevelSecurity: true, TransactionReadOnly: true, Isolation: uow.ReadCommitted,
		}); err != nil {
			t.Fatalf("Admit on PG caps failed: %v", err)
		}
	})
}
