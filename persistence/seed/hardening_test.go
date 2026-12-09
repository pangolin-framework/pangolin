package seed_test

import (
	"context"
	"errors"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/domain"
	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/datafilter"
	"github.com/pangolin-framework/pangolin/persistence/seed"
	"github.com/pangolin-framework/pangolin/persistence/sqlite"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/security/scope"
)

// conflictSafeCategoryRepo implements optional CreateIfNotExists using
// EntityMeta.BuildInsertIgnore so concurrent duplicates never raise a SQL error
// or poison an enclosing UOW.
type conflictSafeCategoryRepo struct {
	dialect      database.Dialect
	forceNotSeen bool // simulates TOCTOU race where ExistsByKey returns false
}

func (r *conflictSafeCategoryRepo) ExistsByKey(ctx context.Context, code string) (bool, error) {
	if r.forceNotSeen {
		return false, nil
	}
	return (&CategoryRepository{dialect: r.dialect}).ExistsByKey(ctx, code)
}

func (r *conflictSafeCategoryRepo) Create(ctx context.Context, c *Category) error {
	return (&CategoryRepository{dialect: r.dialect}).Create(ctx, c)
}

func (r *conflictSafeCategoryRepo) CreateIfNotExists(ctx context.Context, c *Category) (bool, error) {
	sqlStr, args, err := categoryMeta.BuildInsertIgnore(ctx, r.dialect, []database.ColumnValue{
		{Column: "code", Value: c.Code},
		{Column: "name", Value: c.Name},
		{Column: "version", Value: c.Version},
		{Column: "deleted_at", Value: c.DeletedAt},
	})
	if err != nil {
		return false, err
	}
	exec, err := database.Current(ctx)
	if err != nil {
		return false, err
	}
	res, err := exec.Exec(ctx, sqlStr, args...)
	if err != nil {
		return false, err
	}
	return res.RowsAffected > 0, nil
}

// racingPlainRepo simulates a TOCTOU race without CreateIfNotExists.
type racingPlainRepo struct {
	dialect database.Dialect
}

func (r *racingPlainRepo) ExistsByKey(context.Context, string) (bool, error) { return false, nil }
func (r *racingPlainRepo) Create(ctx context.Context, c *Category) error {
	return (&CategoryRepository{dialect: r.dialect}).Create(ctx, c)
}

func openSeedSQLite(t *testing.T, name string) (*sqlite.Resource, uow.UnitOfWorkManager, seed.ScopeBinder) {
	t.Helper()
	res, err := sqlite.Open(sqlite.Config{
		Path:    filepath.Join(t.TempDir(), name),
		MaxOpen: 4,
		Key:     "seed-" + name,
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
			deleted_by TEXT NOT NULL DEFAULT '',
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
		MaxRequiresNewDepth: 4,
		DefaultIsolation:    uow.Serializable,
	})
	if err != nil {
		t.Fatalf("uow.NewManager: %v", err)
	}
	binder := scopeBinderFunc(func(ctx context.Context, ref scope.ScopeRef) (context.Context, error) {
		r := scope.NewTenantResolver(func(context.Context) (scope.PrincipalRef, string, bool) {
			return scope.PrincipalRef{ID: "seeder", Kind: "service"}, ref.TenantID, true
		})
		return r.Bind(ctx, ref)
	})
	return res, mgr, binder
}

func TestEnsureEntitiesConcurrentUniqueViolationDoesNotPoisonUOW(t *testing.T) {
	res, mgr, binder := openSeedSQLite(t, "conflict.db")
	now := time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)

	// Pre-seed "dup" for tenant t-1.
	if _, err := res.Pool().Exec(`INSERT INTO categories(tenant_id,scope_kind,scope_id,code,name,version) VALUES('t-1','tenant','t-1','dup','Existing',1)`); err != nil {
		t.Fatalf("pre-seed: %v", err)
	}

	tCtx, err := binder.Bind(context.Background(), seed.TenantTarget("t-1").Scope)
	if err != nil {
		t.Fatalf("bind: %v", err)
	}

	// 1. Repository with CreateIfNotExists inside direct UOW: duplicate does NOT poison UOW!
	safeRepo := &conflictSafeCategoryRepo{dialect: res.Dialect(), forceNotSeen: true}
	var safeRes seed.EnsureResult
	err = mgr.Within(tCtx, uow.Options{Mode: uow.ReadWrite}, func(txCtx context.Context) error {
		var eErr error
		safeRes, eErr = seed.EnsureEntities(txCtx, safeRepo, []*Category{
			newCategory("dup", "Duplicate", "sys", now),
			newCategory("fresh-1", "Fresh 1", "sys", now),
		}, func(c *Category) string { return c.Code })
		return eErr
	})
	if err != nil {
		t.Fatalf("CreateIfNotExists inside UOW poisoned transaction: %v", err)
	}
	if safeRes.Skipped != 1 || safeRes.Created != 1 {
		t.Fatalf("unexpected safeRes: %+v", safeRes)
	}

	// 2. Legacy EntityStore (without CreateIfNotExists) inside seed.Runner with UOW:
	// RequiresNew isolates the unique violation so outer UOW stays unpoisoned!
	runner := seed.NewRunner(seed.Options{
		Binder:  binder,
		UOW:     mgr,
		Dialect: res.Dialect(),
		Clock:   clock.NewFake(now),
	})
	var runnerRes seed.EnsureResult
	if err := runner.Register(seed.Contributor{
		Name:   "race.categories",
		Module: "core",
		Seed: func(sctx seed.Context) error {
			var eErr error
			runnerRes, eErr = seed.EnsureEntities(sctx.Context(), &racingPlainRepo{dialect: sctx.Dialect()}, []*Category{
				newCategory("dup", "Duplicate", "sys", sctx.Now()),
				newCategory("fresh-2", "Fresh 2", "sys", sctx.Now()),
			}, func(c *Category) string { return c.Code })
			return eErr
		},
	}); err != nil {
		t.Fatalf("register: %v", err)
	}
	if _, err := runner.Run(context.Background(), seed.TenantTarget("t-1")); err != nil {
		t.Fatalf("Runner with legacy racing repo failed (UOW poisoned): %v", err)
	}
	if runnerRes.Skipped != 1 || runnerRes.Created != 1 {
		t.Fatalf("unexpected runnerRes: %+v", runnerRes)
	}

	// 3. Direct EnsureEntities inside caller's own UOW with legacy repo that poisons UOW:
	// MUST return an error rather than silently continuing on a rollback-only UOW.
	err = mgr.Within(tCtx, uow.Options{Mode: uow.ReadWrite}, func(txCtx context.Context) error {
		_, eErr := seed.EnsureEntities(txCtx, &racingPlainRepo{dialect: res.Dialect()}, []*Category{
			newCategory("dup", "Duplicate", "sys", now),
		}, func(c *Category) string { return c.Code })
		if eErr == nil {
			t.Fatalf("expected error when unique violation poisoned active UOW without isolation")
		}
		return eErr
	})
	if err == nil {
		t.Fatalf("expected poisoned UOW error")
	}

	// 4. Concurrency stress: multiple goroutines seeding the same tenant concurrently.
	var wg sync.WaitGroup
	errs := make(chan error, 8)
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			r := seed.NewRunner(seed.Options{
				Binder:  binder,
				UOW:     mgr,
				Dialect: res.Dialect(),
				Clock:   clock.NewFake(now),
			})
			_ = r.Register(seed.Contributor{
				Name:   "concurrent.cats",
				Module: "core",
				Seed: func(sctx seed.Context) error {
					_, err := seed.EnsureEntities(sctx.Context(), &conflictSafeCategoryRepo{dialect: sctx.Dialect()}, []*Category{
						newCategory("shared-a", "Shared A", "sys", sctx.Now()),
						newCategory("shared-b", "Shared B", "sys", sctx.Now()),
					}, func(c *Category) string { return c.Code })
					return err
				},
			})
			if _, err := r.Run(context.Background(), seed.TenantTarget("t-concurrent")); err != nil {
				errs <- err
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("concurrent seeding failed: %v", err)
	}
	var cnt int
	if err := res.Pool().QueryRow(`SELECT COUNT(*) FROM categories WHERE tenant_id = 't-concurrent'`).Scan(&cnt); err != nil || cnt != 2 {
		t.Fatalf("t-concurrent count = %d (err=%v), want 2", cnt, err)
	}
}

func TestWithRestoreSoftDeletedDisablesSoftDeleteFilter(t *testing.T) {
	res, mgr, binder := openSeedSQLite(t, "restore.db")
	now := time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)

	// Insert a soft-deleted row for t-1.
	if _, err := res.Pool().Exec(`INSERT INTO categories(tenant_id,scope_kind,scope_id,code,name,version,deleted_at,deleted_by) VALUES('t-1','tenant','t-1','archived','Archived',1,'2026-12-01T00:00:00Z','admin')`); err != nil {
		t.Fatalf("seed deleted row: %v", err)
	}

	tCtx, err := binder.Bind(context.Background(), seed.TenantTarget("t-1").Scope)
	if err != nil {
		t.Fatalf("bind: %v", err)
	}

	repo := &CategoryRepository{dialect: res.Dialect()}
	var ensureRes seed.EnsureResult
	err = mgr.Within(tCtx, uow.Options{Mode: uow.ReadWrite}, func(txCtx context.Context) error {
		var eErr error
		ensureRes, eErr = seed.EnsureEntities(txCtx, repo, []*Category{
			newCategory("archived", "Restored", "sys", now),
		}, func(c *Category) string { return c.Code },
			seed.WithRestoreSoftDeleted(func(allCtx context.Context, code string, c *Category) (bool, error) {
				if datafilter.IsEnabled[domain.SoftDeleteEntity](allCtx) {
					return false, errors.New("SoftDeleteEntity filter was still enabled inside restoreFn")
				}
				sqlStr, args, err := categoryMeta.BuildOptimisticUpdate(
					allCtx,
					res.Dialect(),
					[]database.ColumnValue{
						{Column: "deleted_at", Value: nil},
						{Column: "deleted_by", Value: ""},
						{Column: "name", Value: c.Name},
					},
					1,
					func(w *database.WhereBuilder) {
						w.Eq("code", code).IsNotNull("deleted_at")
					},
				)
				if err != nil {
					return false, err
				}
				exec, err := database.Current(allCtx)
				if err != nil {
					return false, err
				}
				updRes, err := exec.Exec(allCtx, sqlStr, args...)
				if err != nil {
					return false, err
				}
				return updRes.RowsAffected == 1, nil
			}),
		)
		return eErr
	})
	if err != nil {
		t.Fatalf("WithRestoreSoftDeleted failed: %v", err)
	}
	if ensureRes.Restored != 1 {
		t.Fatalf("expected Restored=1, got %+v", ensureRes)
	}
	var deletedAt *string
	var name string
	if err := res.Pool().QueryRow(`SELECT deleted_at, name FROM categories WHERE tenant_id='t-1' AND code='archived'`).Scan(&deletedAt, &name); err != nil {
		t.Fatalf("verify restored row: %v", err)
	}
	if deletedAt != nil || name != "Restored" {
		t.Fatalf("row not restored: deleted_at=%v name=%q", deletedAt, name)
	}
}

func TestValidateEntityValueTypeWithPointerReceiverMethods(t *testing.T) {
	store := &stubEntityStore[Category, string]{}
	keyOf := func(c Category) string { return c.Code }

	// Value-typed Category has pointer-receiver CurrentVersion() (via embedded Versioned)
	// and pointer-receiver Validate(). Zero version MUST fail closed!
	zeroVer := Category{Code: "ok", Name: "Ok"}
	if _, err := seed.EnsureEntities[Category, string](context.Background(), store, []Category{zeroVer}, keyOf); !errors.Is(err, seed.ErrInvalidEntity) || !errors.Is(err, domain.ErrInvalidVersion) {
		t.Fatalf("value-typed zero version bypassed validation: %v", err)
	}

	// Valid version but invalid domain state MUST fail Validate() on pointer copy!
	badDomain := Category{Code: "", Name: "MissingCode"}
	domain.StampNewVersion(&badDomain.Versioned)
	if _, err := seed.EnsureEntities[Category, string](context.Background(), store, []Category{badDomain}, keyOf); !errors.Is(err, seed.ErrInvalidEntity) {
		t.Fatalf("value-typed invalid domain entity bypassed Validate(): %v", err)
	}

	// Valid value-typed entity succeeds!
	validVal := Category{Code: "ok", Name: "Valid"}
	domain.StampNewVersion(&validVal.Versioned)
	res, err := seed.EnsureEntities[Category, string](context.Background(), store, []Category{validVal}, keyOf)
	if err != nil || res.Created != 1 {
		t.Fatalf("valid value-typed entity failed: res=%+v err=%v", res, err)
	}

	// Also verify nil interface value rejected and CreateIfNotExists error branch covered.
	if _, err := seed.EnsureEntities[any, string](context.Background(), &stubEntityStore[any, string]{}, []any{nil}, func(any) string { return "x" }); !errors.Is(err, seed.ErrInvalidEntity) {
		t.Fatalf("nil interface entity accepted: %v", err)
	}
}
