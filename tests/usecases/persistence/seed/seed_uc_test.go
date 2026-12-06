package seed_test

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"testing"
	"testing/fstest"

	"github.com/pangolin-framework/pangolin/domain"
	"github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/migration"
	"github.com/pangolin-framework/pangolin/persistence/seed"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/security/scope"
	"github.com/pangolin-framework/pangolin/tests/usecases/internal/ucharness"
)

type seedEntity struct {
	ID    string
	Title string
	domain.Versioned
	domain.SoftDeletable
}

var seedMeta = database.MustEntityMeta[seedEntity](database.EntityConfig{
	Table:     "uc_seed_items",
	OwnerMode: database.OwnerModeScopeAware,
})

type seedEntityStore struct {
	dialect database.Dialect
}

func (s seedEntityStore) ExistsByKey(ctx context.Context, key string) (bool, error) {
	exec, err := database.Current(ctx)
	if err != nil {
		return false, err
	}
	q, args, err := seedMeta.BuildCount(ctx, s.dialect, func(wb *database.WhereBuilder) {
		wb.Eq("id", key)
	})
	if err != nil {
		return false, err
	}
	var cnt int64
	if err := exec.QueryRow(ctx, q, args...).Scan(&cnt); err != nil {
		return false, err
	}
	return cnt > 0, nil
}

func (s seedEntityStore) Create(ctx context.Context, e seedEntity) error {
	exec, err := database.Current(ctx)
	if err != nil {
		return err
	}
	q, args, err := seedMeta.BuildInsert(ctx, s.dialect, []database.ColumnValue{
		{Column: "id", Value: e.ID},
		{Column: "title", Value: e.Title},
		{Column: "version", Value: e.CurrentVersion()},
	})
	if err != nil {
		return err
	}
	_, err = exec.Exec(ctx, q, args...)
	return err
}

func migrateSeedItems(t *testing.T, env *ucharness.Env) {
	t.Helper()
	var ddl string
	switch env.Engine {
	case ucharness.Postgres:
		ddl = `-- +goose Up
CREATE TABLE IF NOT EXISTS uc_seed_items (
  tenant_id TEXT NOT NULL,
  scope_kind TEXT NOT NULL,
  scope_id TEXT NOT NULL,
  id TEXT NOT NULL,
  title TEXT NOT NULL,
  version BIGINT NOT NULL DEFAULT 1,
  deleted_at TIMESTAMPTZ NULL,
  deleted_by TEXT NULL,
  PRIMARY KEY (tenant_id, scope_kind, scope_id, id)
);
-- +goose Down
DROP TABLE IF EXISTS uc_seed_items;`
	case ucharness.MySQL:
		ddl = `-- +goose Up
CREATE TABLE IF NOT EXISTS uc_seed_items (
  tenant_id VARCHAR(128) NOT NULL,
  scope_kind VARCHAR(64) NOT NULL,
  scope_id VARCHAR(128) NOT NULL,
  id VARCHAR(128) NOT NULL,
  title VARCHAR(255) NOT NULL,
  version BIGINT NOT NULL DEFAULT 1,
  deleted_at DATETIME(6) NULL,
  deleted_by VARCHAR(128) NULL,
  PRIMARY KEY (tenant_id, scope_kind, scope_id, id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;
-- +goose Down
DROP TABLE IF EXISTS uc_seed_items;`
	default:
		ddl = `-- +goose Up
CREATE TABLE IF NOT EXISTS uc_seed_items (
  tenant_id TEXT NOT NULL,
  scope_kind TEXT NOT NULL,
  scope_id TEXT NOT NULL,
  id TEXT NOT NULL,
  title TEXT NOT NULL,
  version INTEGER NOT NULL DEFAULT 1,
  deleted_at TEXT NULL,
  deleted_by TEXT NULL,
  PRIMARY KEY (tenant_id, scope_kind, scope_id, id)
);
-- +goose Down
DROP TABLE IF EXISTS uc_seed_items;`
	}
	sources := map[string]fs.FS{
		"tenancy":       ucharness.TenancyMigration(env.Engine).FS,
		"scope":         ucharness.ScopeMigration(env.Engine).FS,
		"uc_seed_items": fstest.MapFS{"4800099_uc_seed_items.sql": {Data: []byte(ddl)}},
	}
	mods := []migration.ModuleMigrations{
		{Module: "tenancy", Directory: "tenancy"},
		{Module: "scope", DependsOn: []string{"tenancy"}, Directory: "scope"},
		{Module: "uc_seed_items", DependsOn: []string{"scope"}, Directory: "uc_seed_items"},
	}
	runner, err := migration.New(env.DB, env.Dialect, migration.JoinFS(sources), 3000001, 4800099)
	if err != nil {
		t.Fatalf("migration.New: %v", err)
	}
	if err := runner.Apply(context.Background(), mods); err != nil {
		t.Fatalf("Apply: %v", err)
	}
}

func TestUC_SEED_01_EnsureEntitiesIdempotent(t *testing.T) {
	ucharness.ForEachEngine(t, func(t *testing.T, env *ucharness.Env) {
		migrateSeedItems(t, env)
		mgr := env.NewUOW()
		actors := ucharness.NewActors(t, env)
		store := seedEntityStore{dialect: env.Dialect}
		alphaCtx := actors.AsUser(t, "t-alpha", "alice")

		batch1 := []seedEntity{
			{ID: "Inv-1", Title: "Seed One", Versioned: domain.Versioned{Version: 1}},
			{ID: "inv-2", Title: "Seed Two", Versioned: domain.Versioned{Version: 1}},
		}

		t.Run("happy-inserts-missing-only-and-second-run-zero-changes", func(t *testing.T) {
			var res1 seed.EnsureResult
			if err := mgr.Within(alphaCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
				var err error
				res1, err = seed.EnsureEntities(work, store, batch1, func(e seedEntity) string { return e.ID })
				return err
			}); err != nil {
				t.Fatalf("first EnsureEntities: %v", err)
			}
			if res1.Created != 2 || res1.Skipped != 0 {
				t.Fatalf("res1 = %+v, want Created=2 Skipped=0", res1)
			}

			// Second run with same entities -> Created=0, Skipped=2.
			var res2 seed.EnsureResult
			if err := mgr.Within(alphaCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
				var err error
				res2, err = seed.EnsureEntities(work, store, batch1, func(e seedEntity) string { return e.ID })
				return err
			}); err != nil {
				t.Fatalf("second EnsureEntities: %v", err)
			}
			if res2.Created != 0 || res2.Skipped != 2 {
				t.Fatalf("res2 = %+v, want Created=0 Skipped=2", res2)
			}

			// Third run adding one new entity -> Created=1, Skipped=2.
			batch2 := append(batch1, seedEntity{ID: "inv-3", Title: "Seed Three", Versioned: domain.Versioned{Version: 1}})
			var res3 seed.EnsureResult
			if err := mgr.Within(alphaCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
				var err error
				res3, err = seed.EnsureEntities(work, store, batch2, func(e seedEntity) string { return e.ID })
				return err
			}); err != nil {
				t.Fatalf("third EnsureEntities: %v", err)
			}
			if res3.Created != 1 || res3.Skipped != 2 {
				t.Fatalf("res3 = %+v, want Created=1 Skipped=2", res3)
			}

			if cnt := env.Observer.Count(t, "uc_seed_items", "tenant_id='t-alpha'"); cnt != 3 {
				t.Fatalf("Observer count = %d, want 3", cnt)
			}
		})

		t.Run("negative-invalid-version-zero-rejected-with-zero-residue", func(t *testing.T) {
			bad := []seedEntity{
				{ID: "bad-zero-ver", Title: "Bad", Versioned: domain.Versioned{Version: 0}},
			}
			err := mgr.Within(alphaCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
				_, err := seed.EnsureEntities(work, store, bad, func(e seedEntity) string { return e.ID })
				return err
			})
			if !errors.Is(err, seed.ErrInvalidEntity) {
				t.Fatalf("EnsureEntities(version=0) err = %v, want ErrInvalidEntity", err)
			}
			if cnt := env.Observer.Count(t, "uc_seed_items", "id='bad-zero-ver'"); cnt != 0 {
				t.Fatalf("expected 0 rows for invalid entity, got %d", cnt)
			}
		})

		t.Run("boundary-empty-slice-is-noop", func(t *testing.T) {
			var res seed.EnsureResult
			if err := mgr.Within(alphaCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
				var err error
				res, err = seed.EnsureEntities(work, store, nil, func(e seedEntity) string { return e.ID })
				return err
			}); err != nil {
				t.Fatalf("empty EnsureEntities: %v", err)
			}
			if res != (seed.EnsureResult{}) {
				t.Fatalf("empty EnsureEntities = %+v, want zero", res)
			}
		})
	})
}

type actorScopeBinder struct {
	actors *ucharness.Actors
	userID string
}

func (b actorScopeBinder) Bind(ctx context.Context, ref scope.ScopeRef) (context.Context, error) {
	if ref.Kind == "host" {
		// HostTarget uses tenant/host or host kind; resolve via host user if registered.
		return b.actors.TryAsPrincipal(ctx, ref.TenantID, scope.PrincipalRef{ID: b.userID, Kind: "user"}, ref)
	}
	return b.actors.TryAsPrincipal(ctx, ref.TenantID, scope.PrincipalRef{ID: b.userID, Kind: "user"}, ref)
}

func TestUC_SEED_03_TenantTargetAndHostTargetIsolation(t *testing.T) {
	ucharness.ForEachEngine(t, func(t *testing.T, env *ucharness.Env) {
		migrateSeedItems(t, env)
		mgr := env.NewUOW()
		actors := ucharness.NewActors(t, env)
		store := seedEntityStore{dialect: env.Dialect}

		// Grant membership for seed runner user on t-alpha, t-beta, T-ALPHA, and host.
		seedUser := scope.PrincipalRef{ID: "seeder", Kind: "user"}
		actors.GrantTenant(t, "t-alpha", seedUser, 1)
		actors.GrantTenant(t, "t-beta", seedUser, 1)
		actors.GrantTenant(t, "T-ALPHA", seedUser, 1)
		actors.GrantTenant(t, "host", seedUser, 1)

		runner := seed.NewRunner(seed.Options{
			ModuleOrder: []string{"catalog"},
			Binder:      actorScopeBinder{actors: actors, userID: "seeder"},
			UOW:         mgr,
			Dialect:     env.Dialect,
			Clock:       ucharness.NewDefaultClock().Now,
		})

		if err := runner.Register(seed.Contributor{
			Name:   "default-items",
			Module: "catalog",
			Order:  1,
			Seed: func(sc seed.Context) error {
				_, err := seed.EnsureEntities(sc.Context(), store, []seedEntity{
					{ID: "Inv-1", Title: "Seeded for " + sc.Target().Name, Versioned: domain.Versioned{Version: 1}},
				}, func(e seedEntity) string { return e.ID })
				return err
			},
		}); err != nil {
			t.Fatalf("Register: %v", err)
		}

		t.Run("happy-tenant-and-host-targets-isolated", func(t *testing.T) {
			hostTarget := seed.Target{
				Name:  "host",
				Scope: scope.ScopeRef{TenantID: "host", Kind: "tenant", ID: "host"},
			}
			rep, err := runner.Run(
				context.Background(),
				seed.TenantTarget("t-alpha"),
				seed.TenantTarget("t-beta"),
				seed.TenantTarget("T-ALPHA"),
				hostTarget,
			)
			if err != nil {
				t.Fatalf("runner.Run: %v", err)
			}
			if len(rep.Steps) != 4 {
				t.Fatalf("len(Steps) = %d, want 4", len(rep.Steps))
			}

			p1 := env.Observer.Placeholder(1)
			for _, tid := range []string{"t-alpha", "t-beta", "T-ALPHA", "host"} {
				if cnt := env.Observer.Count(t, "uc_seed_items", fmt.Sprintf("tenant_id=%s AND id='Inv-1'", p1), tid); cnt != 1 {
					t.Fatalf("tenant %q count = %d, want 1", tid, cnt)
				}
			}
		})

		t.Run("negative-missing-binder-for-tenant-target-rejected", func(t *testing.T) {
			noBinderRunner := seed.NewRunner(seed.Options{
				ModuleOrder: []string{"catalog"},
				UOW:         mgr,
				Dialect:     env.Dialect,
			})
			_ = noBinderRunner.Register(seed.Contributor{
				Name:   "c",
				Module: "catalog",
				Seed:   func(seed.Context) error { return nil },
			})
			_, err := noBinderRunner.Run(context.Background(), seed.TenantTarget("t-alpha"))
			if !errors.Is(err, seed.ErrMissingScopeBinder) {
				t.Fatalf("missing binder err = %v, want ErrMissingScopeBinder", err)
			}
		})

		t.Run("boundary-repeat-run-is-idempotent", func(t *testing.T) {
			if _, err := runner.Run(context.Background(), seed.TenantTarget("t-alpha")); err != nil {
				t.Fatalf("repeat Run: %v", err)
			}
			if cnt := env.Observer.Count(t, "uc_seed_items", "tenant_id='t-alpha'"); cnt != 1 {
				t.Fatalf("repeat run changed count to %d", cnt)
			}
		})
	})
}
