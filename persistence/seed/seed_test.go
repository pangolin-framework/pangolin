package seed_test

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/domain"
	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/kernel/config"
	"github.com/pangolin-framework/pangolin/kernel/module"
	"github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/seed"
	"github.com/pangolin-framework/pangolin/persistence/sqlite"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/security/scope"
)

// Category is a strongly-typed domain entity embedding Audited, SoftDeletable, and Versioned.
type Category struct {
	Code string
	Name string
	domain.Audited
	domain.SoftDeletable
	domain.Versioned
}

func (c *Category) Validate() error {
	if strings.TrimSpace(c.Code) == "" || strings.TrimSpace(c.Name) == "" {
		return errors.New("category code and name are required")
	}
	return nil
}

func newCategory(code, name, actor string, now time.Time) *Category {
	c := &Category{Code: code, Name: name}
	domain.StampNewVersion(&c.Versioned)
	_ = domain.StampCreated(&c.Audited, now, actor)
	return c
}

// categoryMeta is declared once and automatically binds SoftDeleteEntity & VersionedEntity.
var categoryMeta = database.MustEntityMeta[*Category](database.EntityConfig{
	Table:        "categories",
	AllowedSorts: map[string]string{"code": "code"},
})

// CategoryRepository is 100% dialect-neutral: zero code changes when switching
// between PostgreSQL, MySQL, and SQLite via configuration.
type CategoryRepository struct {
	dialect database.Dialect
}

func (r *CategoryRepository) ExistsByKey(ctx context.Context, code string) (bool, error) {
	sqlStr, args, err := categoryMeta.BuildCount(ctx, r.dialect, func(w *database.WhereBuilder) {
		w.Eq("code", code)
	})
	if err != nil {
		return false, err
	}
	exec, err := database.Current(ctx)
	if err != nil {
		return false, err
	}
	var count int
	if err := exec.QueryRow(ctx, sqlStr, args...).Scan(&count); err != nil {
		return false, err
	}
	return count > 0, nil
}

func (r *CategoryRepository) Create(ctx context.Context, c *Category) error {
	sqlStr, args, err := categoryMeta.BuildInsert(ctx, r.dialect, []database.ColumnValue{
		{Column: "code", Value: c.Code},
		{Column: "name", Value: c.Name},
		{Column: "version", Value: c.Version},
		{Column: "deleted_at", Value: c.DeletedAt},
	})
	if err != nil {
		return err
	}
	exec, err := database.Current(ctx)
	if err != nil {
		return err
	}
	_, err = exec.Exec(ctx, sqlStr, args...)
	return err
}

func TestEntityFirstSeedDAGOrderSoftDeleteAndIdempotency(t *testing.T) {
	reg := module.NewRegistry()
	if err := reg.Register(module.Module{Name: "bookstore", Version: "0.2.0", DependsOn: []module.Dependency{{Name: "core", VersionConstraint: "=0.2.0"}}}); err != nil {
		t.Fatalf("register bookstore: %v", err)
	}
	if err := reg.Register(module.Module{Name: "core", Version: "0.2.0"}); err != nil {
		t.Fatalf("register core: %v", err)
	}
	plan, err := reg.Plan()
	if err != nil {
		t.Fatalf("Plan: %v", err)
	}

	res, err := sqlite.Open(sqlite.Config{
		Path:    filepath.Join(t.TempDir(), "seed_entity.db"),
		MaxOpen: 2,
		Key:     "seed-sqlite",
	})
	if err != nil {
		t.Fatalf("sqlite.Open: %v", err)
	}
	t.Cleanup(func() { _ = res.Pool().Close() })

	_, err = res.Pool().Exec(`
		CREATE TABLE categories (
			tenant_id TEXT NOT NULL,
			scope_kind TEXT NOT NULL,
			scope_id TEXT NOT NULL,
			code TEXT NOT NULL,
			name TEXT NOT NULL,
			version INTEGER NOT NULL,
			deleted_at TEXT,
			PRIMARY KEY (tenant_id, scope_kind, scope_id, code)
		);
	`)
	if err != nil {
		t.Fatalf("create table: %v", err)
	}

	mgr, err := uow.NewManager(res, uow.DefaultOptions{
		DefaultTimeout:      5 * time.Second,
		CleanupTimeout:      2 * time.Second,
		HookTimeout:         2 * time.Second,
		MaxRequiresNewDepth: 2,
		DefaultIsolation:    uow.Serializable,
	})
	if err != nil {
		t.Fatalf("uow.NewManager: %v", err)
	}

	multiTenantBinder := scopeBinderFunc(func(ctx context.Context, ref scope.ScopeRef) (context.Context, error) {
		r := scope.NewTenantResolver(func(context.Context) (scope.PrincipalRef, string, bool) {
			return scope.PrincipalRef{ID: "system-seeder", Kind: "service"}, ref.TenantID, true
		})
		return r.Bind(ctx, ref)
	})

	repo := &CategoryRepository{dialect: res.Dialect()}
	fixedNow := time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)

	var orderLog []string
	runner := seed.NewRunner(seed.Options{
		Plan:    &plan,
		Binder:  multiTenantBinder,
		UOW:     mgr,
		Dialect: res.Dialect(),
		Clock:   clock.NewFake(fixedNow),
	})

	// Register bookstore BEFORE core to verify DAG order wins.
	if err := runner.Register(seed.Contributor{
		Name:   "bookstore.categories",
		Module: "bookstore",
		Seed: func(sctx seed.Context) error {
			orderLog = append(orderLog, sctx.Target().Name+":bookstore")
			items := []*Category{
				newCategory("tech", "Technology", "system", sctx.Now()),
			}
			_, err := seed.EnsureEntities(sctx.Context(), repo, items, func(c *Category) string { return c.Code })
			return err
		},
	}); err != nil {
		t.Fatalf("register bookstore: %v", err)
	}
	if err := runner.Register(seed.Contributor{
		Name:   "core.categories",
		Module: "core",
		Seed: func(sctx seed.Context) error {
			orderLog = append(orderLog, sctx.Target().Name+":core")
			items := []*Category{
				newCategory("general", "General", "system", sctx.Now()),
			}
			_, err := seed.EnsureEntities(sctx.Context(), repo, items, func(c *Category) string { return c.Code })
			return err
		},
	}); err != nil {
		t.Fatalf("register core: %v", err)
	}

	targets := []seed.Target{seed.TenantTarget("t-1"), seed.TenantTarget("t-2")}
	if _, err := runner.Run(context.Background(), targets...); err != nil {
		t.Fatalf("first Run: %v", err)
	}
	wantOrder := []string{"t-1:core", "t-1:bookstore", "t-2:core", "t-2:bookstore"}
	for i, w := range wantOrder {
		if orderLog[i] != w {
			t.Fatalf("order[%d] = %s, want %s (full: %v)", i, orderLog[i], w, orderLog)
		}
	}

	// Simulate an admin soft-deleting "general" in t-1.
	if _, err := res.Pool().Exec(`UPDATE categories SET deleted_at = '2026-11-29T13:00:00Z' WHERE tenant_id = 't-1' AND code = 'general'`); err != nil {
		t.Fatalf("soft-delete row: %v", err)
	}

	// Re-running seed must NOT resurrect soft-deleted "general" or fail with UNIQUE constraint error.
	if _, err := runner.Run(context.Background(), targets...); err != nil {
		t.Fatalf("idempotent re-run after soft-delete failed: %v", err)
	}
	var deletedAt *string
	if err := res.Pool().QueryRow(`SELECT deleted_at FROM categories WHERE tenant_id = 't-1' AND code = 'general'`).Scan(&deletedAt); err != nil {
		t.Fatalf("query soft-deleted row: %v", err)
	}
	if deletedAt == nil || *deletedAt == "" {
		t.Fatalf("re-running seed must not resurrect an intentionally soft-deleted entity")
	}
}

// TestConfigDrivenDatabasePortabilityZeroCodeChange proves that the exact same
// Entity + Repository + Seeder code switches cleanly across PostgreSQL, MySQL,
// and SQLite purely through configuration without changing a single line of code.
func TestConfigDrivenDatabasePortabilityZeroCodeChange(t *testing.T) {
	resolver := scope.NewTenantResolver(func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{ID: "system-seeder", Kind: "service"}, "tenant-a", true
	})
	ctx, err := resolver.Bind(context.Background(), scope.ScopeRef{TenantID: "tenant-a", Kind: "tenant", ID: "tenant-a"})
	if err != nil {
		t.Fatalf("bind scope: %v", err)
	}

	now := time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)
	items := []*Category{newCategory("general", "General", "system", now)}

	for _, tc := range []struct {
		driver       string
		wantCountSQL string
		wantInsSQL   string
	}{
		{
			driver:       "postgres",
			wantCountSQL: `SELECT COUNT(*) FROM "categories" WHERE "tenant_id" = $1 AND "scope_kind" = $2 AND "scope_id" = $3 AND "code" = $4`,
			wantInsSQL:   `INSERT INTO "categories" ("tenant_id", "scope_kind", "scope_id", "code", "name", "version", "deleted_at") VALUES ($1, $2, $3, $4, $5, $6, $7)`,
		},
		{
			driver:       "mysql",
			wantCountSQL: "SELECT COUNT(*) FROM `categories` WHERE `tenant_id` = ? AND `scope_kind` = ? AND `scope_id` = ? AND `code` = ?",
			wantInsSQL:   "INSERT INTO `categories` (`tenant_id`, `scope_kind`, `scope_id`, `code`, `name`, `version`, `deleted_at`) VALUES (?, ?, ?, ?, ?, ?, ?)",
		},
		{
			driver:       "sqlite",
			wantCountSQL: "SELECT COUNT(*) FROM `categories` WHERE `tenant_id` = ? AND `scope_kind` = ? AND `scope_id` = ? AND `code` = ?",
			wantInsSQL:   "INSERT INTO `categories` (`tenant_id`, `scope_kind`, `scope_id`, `code`, `name`, `version`, `deleted_at`) VALUES (?, ?, ?, ?, ?, ?, ?)",
		},
	} {
		t.Run("config-driver-"+tc.driver, func(t *testing.T) {
			// Only configuration changes; repository and seeder code stay identical.
			cfgReader, err := config.NewLoader(nil).Load([]config.Source{
				{Name: "file", Values: map[string]string{"database.driver": tc.driver}},
			})
			if err != nil {
				t.Fatalf("load config: %v", err)
			}
			dialect, err := database.DialectFromConfig(cfgReader, "database.driver")
			if err != nil {
				t.Fatalf("DialectFromConfig: %v", err)
			}

			recStore := &recordingEntityStore{dialect: dialect}
			res, err := seed.EnsureEntities(ctx, recStore, items, func(c *Category) string { return c.Code })
			if err != nil {
				t.Fatalf("EnsureEntities: %v", err)
			}
			if res.Created != 1 || res.Skipped != 0 {
				t.Fatalf("unexpected EnsureResult: %+v", res)
			}
			if recStore.lastCountSQL != tc.wantCountSQL {
				t.Fatalf("count SQL mismatch for %s:\ngot:  %s\nwant: %s", tc.driver, recStore.lastCountSQL, tc.wantCountSQL)
			}
			if recStore.lastInsertSQL != tc.wantInsSQL {
				t.Fatalf("insert SQL mismatch for %s:\ngot:  %s\nwant: %s", tc.driver, recStore.lastInsertSQL, tc.wantInsSQL)
			}
		})
	}
}

func TestEnsureEntitiesRejectsZeroVersionAndInvalidDomainEntity(t *testing.T) {
	store := &recordingEntityStore{dialect: database.PostgresDialect}
	// Version == 0 must be rejected before storage is touched.
	zeroVer := &Category{Code: "bad", Name: "Bad"}
	if _, err := seed.EnsureEntities(context.Background(), store, []*Category{zeroVer}, func(c *Category) string { return c.Code }); !errors.Is(err, seed.ErrInvalidEntity) || !errors.Is(err, domain.ErrInvalidVersion) {
		t.Fatalf("expected ErrInvalidEntity wrapping ErrInvalidVersion, got %v", err)
	}
	// Missing required domain field must fail Validate().
	invalidDomain := &Category{Code: "", Name: "NoCode"}
	domain.StampNewVersion(&invalidDomain.Versioned)
	if _, err := seed.EnsureEntities(context.Background(), store, []*Category{invalidDomain}, func(c *Category) string { return c.Code }); !errors.Is(err, seed.ErrInvalidEntity) {
		t.Fatalf("expected ErrInvalidEntity for invalid domain entity, got %v", err)
	}
}

type recordingEntityStore struct {
	dialect       database.Dialect
	lastCountSQL  string
	lastInsertSQL string
}

func (s *recordingEntityStore) ExistsByKey(ctx context.Context, code string) (bool, error) {
	sqlStr, _, err := categoryMeta.BuildCount(ctx, s.dialect, func(w *database.WhereBuilder) {
		w.Eq("code", code)
	})
	if err != nil {
		return false, err
	}
	s.lastCountSQL = sqlStr
	return false, nil
}

func (s *recordingEntityStore) Create(ctx context.Context, c *Category) error {
	sqlStr, _, err := categoryMeta.BuildInsert(ctx, s.dialect, []database.ColumnValue{
		{Column: "code", Value: c.Code},
		{Column: "name", Value: c.Name},
		{Column: "version", Value: c.Version},
		{Column: "deleted_at", Value: c.DeletedAt},
	})
	if err != nil {
		return err
	}
	s.lastInsertSQL = sqlStr
	return nil
}

type scopeBinderFunc func(context.Context, scope.ScopeRef) (context.Context, error)

func (f scopeBinderFunc) Bind(ctx context.Context, ref scope.ScopeRef) (context.Context, error) {
	return f(ctx, ref)
}

type stubEntityStore[T any, K comparable] struct {
	exists    bool
	existsErr error
	createErr error
}

func (s *stubEntityStore[T, K]) ExistsByKey(context.Context, K) (bool, error) {
	return s.exists, s.existsErr
}
func (s *stubEntityStore[T, K]) Create(context.Context, T) error { return s.createErr }

type simpleSeedItem struct{ ID string }

func TestSeedRunnerAndEnsureEntitiesEdgeCases(t *testing.T) {
	// ModuleOrder + FilterModule + Register validation + Ordered sorting.
	r := seed.NewRunner(seed.Options{
		ModuleOrder:  []string{"modA", "modB"},
		Dialect:      database.SQLiteDialect,
		FilterModule: "modA",
	})
	if err := r.Register(seed.Contributor{}); !errors.Is(err, seed.ErrInvalidContributor) {
		t.Fatalf("empty contributor: %v", err)
	}
	if err := r.Register(seed.Contributor{Name: "x", Module: "unknown", Seed: func(seed.Context) error { return nil }}); !errors.Is(err, seed.ErrInvalidContributor) {
		t.Fatalf("unknown module: %v", err)
	}
	okSeed := func(sc seed.Context) error {
		_ = sc.Dialect()
		_ = sc.Services()
		if sc.Now().IsZero() {
			return errors.New("zero now")
		}
		return nil
	}
	if err := r.Register(seed.Contributor{Name: "b", Module: "modA", Order: 2, Seed: okSeed}); err != nil {
		t.Fatalf("register b: %v", err)
	}
	if err := r.Register(seed.Contributor{Name: "b", Module: "modA", Seed: okSeed}); !errors.Is(err, seed.ErrDuplicateContributor) {
		t.Fatalf("duplicate contributor: %v", err)
	}
	if err := r.Register(seed.Contributor{Name: "a", Module: "modA", Order: 1, Seed: okSeed}); err != nil {
		t.Fatalf("register a: %v", err)
	}
	if err := r.Register(seed.Contributor{Name: "c", Module: "modB", Order: 1, Seed: okSeed}); err != nil {
		t.Fatalf("register c: %v", err)
	}
	ordered := r.Ordered()
	if len(ordered) != 2 || ordered[0].Name != "a" || ordered[1].Name != "b" {
		t.Fatalf("unexpected Filtered Ordered: %+v", ordered)
	}

	// Run guards: nil ctx, default host target, cancelled ctx, missing binder, bind error, seed error, DryRun.
	if _, err := r.Run(nil); err == nil {
		t.Fatalf("nil ctx should fail")
	}
	rep, err := r.Run(context.Background())
	if err != nil || len(rep.Steps) != 2 || rep.Steps[0].Target != "host" {
		t.Fatalf("host target Run: rep=%+v err=%v", rep, err)
	}
	cancelCtx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := r.Run(cancelCtx); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled ctx: %v", err)
	}
	if _, err := r.Run(context.Background(), seed.Target{Scope: scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"}}); !errors.Is(err, seed.ErrMissingScopeBinder) {
		t.Fatalf("missing binder: %v", err)
	}
	bindBoom := errors.New("bind-boom")
	rBindErr := seed.NewRunner(seed.Options{
		Binder: scopeBinderFunc(func(context.Context, scope.ScopeRef) (context.Context, error) { return nil, bindBoom }),
	})
	_ = rBindErr.Register(seed.Contributor{Name: "s", Module: "m", Seed: okSeed})
	if _, err := rBindErr.Run(context.Background(), seed.TenantTarget("t1")); !errors.Is(err, bindBoom) {
		t.Fatalf("bind error: %v", err)
	}
	seedBoom := errors.New("seed-boom")
	rSeedErr := seed.NewRunner(seed.Options{})
	_ = rSeedErr.Register(seed.Contributor{Name: "s", Module: "m", Seed: func(seed.Context) error { return seedBoom }})
	if _, err := rSeedErr.Run(context.Background()); !errors.Is(err, seedBoom) {
		t.Fatalf("seed error: %v", err)
	}
	rDry := seed.NewRunner(seed.Options{DryRun: true})
	_ = rDry.Register(seed.Contributor{Name: "s", Module: "m", Seed: func(seed.Context) error { return seedBoom }})
	dryRep, err := rDry.Run(context.Background(), seed.TenantTarget("t1"))
	if err != nil || len(dryRep.Steps) != 1 || !dryRep.Steps[0].DryRun {
		t.Fatalf("DryRun: rep=%+v err=%v", dryRep, err)
	}

	// EnsureEntities edge cases: nil store, nil keyOf, nil pointer, non-soft-deletable, ExistsByKey err,
	// WithRestoreSoftDeleted (restored / error / false), Create unique-violation skip, Create real error.
	ctx := context.Background()
	validCat := newCategory("c1", "Cat 1", "sys", time.Now().UTC())
	keyOf := func(c *Category) string { return c.Code }

	if _, err := seed.EnsureEntities[*Category, string](ctx, nil, []*Category{validCat}, keyOf); !errors.Is(err, seed.ErrInvalidEntity) {
		t.Fatalf("nil store: %v", err)
	}
	if _, err := seed.EnsureEntities[*Category, string](ctx, &stubEntityStore[*Category, string]{}, []*Category{validCat}, nil); !errors.Is(err, seed.ErrInvalidEntity) {
		t.Fatalf("nil keyOf: %v", err)
	}
	if _, err := seed.EnsureEntities[*Category, string](ctx, &stubEntityStore[*Category, string]{}, []*Category{nil}, keyOf); !errors.Is(err, seed.ErrInvalidEntity) {
		t.Fatalf("nil entity pointer: %v", err)
	}

	// Non-soft-deletable entity path.
	plainRes, err := seed.EnsureEntities[simpleSeedItem, string](ctx, &stubEntityStore[simpleSeedItem, string]{exists: false}, []simpleSeedItem{{ID: "1"}}, func(x simpleSeedItem) string { return x.ID })
	if err != nil || plainRes.Created != 1 {
		t.Fatalf("plain EnsureEntities: %+v err=%v", plainRes, err)
	}
	// ExistsByKey error.
	if _, err := seed.EnsureEntities[*Category, string](ctx, &stubEntityStore[*Category, string]{existsErr: errors.New("db-down")}, []*Category{validCat}, keyOf); err == nil {
		t.Fatalf("expected ExistsByKey error")
	}
	// WithRestoreSoftDeleted: restored=true, restored=false, error.
	restoredRes, err := seed.EnsureEntities[*Category, string](ctx, &stubEntityStore[*Category, string]{exists: true}, []*Category{validCat}, keyOf,
		seed.WithRestoreSoftDeleted(func(context.Context, string, *Category) (bool, error) { return true, nil }),
	)
	if err != nil || restoredRes.Restored != 1 {
		t.Fatalf("WithRestoreSoftDeleted true: %+v err=%v", restoredRes, err)
	}
	notRestoredRes, err := seed.EnsureEntities[*Category, string](ctx, &stubEntityStore[*Category, string]{exists: true}, []*Category{validCat}, keyOf,
		seed.WithRestoreSoftDeleted(func(context.Context, string, *Category) (bool, error) { return false, nil }),
	)
	if err != nil || notRestoredRes.Skipped != 1 {
		t.Fatalf("WithRestoreSoftDeleted false: %+v err=%v", notRestoredRes, err)
	}
	if _, err := seed.EnsureEntities[*Category, string](ctx, &stubEntityStore[*Category, string]{exists: true}, []*Category{validCat}, keyOf,
		seed.WithRestoreSoftDeleted(func(context.Context, string, *Category) (bool, error) { return false, errors.New("restore-fail") }),
	); err == nil {
		t.Fatalf("expected restore error")
	}
	// Concurrent unique violation treated as idempotent skip; other Create error returned.
	uniqRes, err := seed.EnsureEntities[*Category, string](ctx, &stubEntityStore[*Category, string]{createErr: database.ErrUniqueViolation}, []*Category{validCat}, keyOf)
	if err != nil || uniqRes.Skipped != 1 {
		t.Fatalf("unique violation skip: %+v err=%v", uniqRes, err)
	}
	if _, err := seed.EnsureEntities[*Category, string](ctx, &stubEntityStore[*Category, string]{createErr: errors.New("io-err")}, []*Category{validCat}, keyOf); err == nil {
		t.Fatalf("expected non-unique Create error")
	}
}
