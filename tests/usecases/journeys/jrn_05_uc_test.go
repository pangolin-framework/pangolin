package journeys_test

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"testing"

	"github.com/pangolin-framework/pangolin/kernel/config"
	"github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/seed"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/security/scope"
	"github.com/pangolin-framework/pangolin/tests/usecases/internal/ucharness"
)

type bookEntity struct {
	ID       string
	TenantID string
	Title    string
	Author   string
	Price    int64
	Deleted  bool
}

func (b bookEntity) Validate() error {
	if b.ID == "" || b.Title == "" || b.Price <= 0 {
		return errors.New("invalid book")
	}
	return nil
}

type portableBookStore struct {
	dialect database.Dialect
}

func (s portableBookStore) createSchema(t *testing.T, env *ucharness.Env) {
	t.Helper()
	var sqlStmt string
	switch env.Engine {
	case ucharness.Postgres:
		sqlStmt = `CREATE TABLE IF NOT EXISTS uc_jrn05_books (
			id TEXT NOT NULL,
			tenant_id TEXT NOT NULL,
			title TEXT NOT NULL,
			author TEXT NOT NULL,
			price BIGINT NOT NULL,
			deleted BOOLEAN NOT NULL DEFAULT FALSE,
			PRIMARY KEY (tenant_id, id)
		)`
	case ucharness.MySQL:
		sqlStmt = "CREATE TABLE IF NOT EXISTS `uc_jrn05_books` (" +
			"`id` VARCHAR(128) NOT NULL, " +
			"`tenant_id` VARCHAR(128) NOT NULL, " +
			"`title` VARCHAR(255) NOT NULL, " +
			"`author` VARCHAR(255) NOT NULL, " +
			"`price` BIGINT NOT NULL, " +
			"`deleted` TINYINT(1) NOT NULL DEFAULT 0, " +
			"PRIMARY KEY (`tenant_id`, `id`)" +
			") ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin"
	default:
		sqlStmt = `CREATE TABLE IF NOT EXISTS uc_jrn05_books (
			id TEXT NOT NULL,
			tenant_id TEXT NOT NULL,
			title TEXT NOT NULL,
			author TEXT NOT NULL,
			price INTEGER NOT NULL,
			deleted INTEGER NOT NULL DEFAULT 0,
			PRIMARY KEY (tenant_id, id)
		)`
	}
	env.Observer.Exec(t, sqlStmt)
	if env.Engine == ucharness.Postgres {
		env.Observer.Exec(t, "GRANT SELECT,INSERT,UPDATE,DELETE ON uc_jrn05_books TO pangolin_app")
	}
}

func (s portableBookStore) ExistsByKey(ctx context.Context, key string) (bool, error) {
	b, ok := scope.Current(ctx)
	if !ok {
		return false, scope.ErrDenied
	}
	ex, err := database.Current(ctx)
	if err != nil {
		return false, err
	}
	var cnt int64
	q := fmt.Sprintf("SELECT COUNT(*) FROM uc_jrn05_books WHERE tenant_id=%s AND id=%s", s.dialect.Placeholder(1), s.dialect.Placeholder(2))
	if err := ex.QueryRow(ctx, q, b.Ref.TenantID, key).Scan(&cnt); err != nil {
		return false, err
	}
	return cnt > 0, nil
}

func (s portableBookStore) Create(ctx context.Context, e bookEntity) error {
	b, ok := scope.Current(ctx)
	if !ok {
		return scope.ErrDenied
	}
	if err := uow.Check(ctx, true); err != nil {
		return err
	}
	ex, err := database.Current(ctx)
	if err != nil {
		return err
	}
	q := fmt.Sprintf(
		"INSERT INTO uc_jrn05_books(id,tenant_id,title,author,price,deleted) VALUES(%s)",
		s.dialect.Placeholders(1, 6),
	)
	_, err = ex.Exec(ctx, q, e.ID, b.Ref.TenantID, e.Title, e.Author, e.Price, e.Deleted)
	return err
}

func (s portableBookStore) list(ctx context.Context, sortField string, desc bool) ([]bookEntity, error) {
	if _, ok := scope.Current(ctx); !ok {
		return nil, scope.ErrDenied
	}
	ex, err := database.Current(ctx)
	if err != nil {
		return nil, err
	}
	meta, err := database.NewEntityMeta[bookEntity](database.EntityConfig{
		Table:     "uc_jrn05_books",
		OwnerMode: database.OwnerModeTenantOnly,
		AllowedSorts: map[string]string{
			"title": "title",
			"price": "price",
			"id":    "id",
		},
	})
	if err != nil {
		return nil, err
	}
	sel := meta.Select("id", "tenant_id", "title", "author", "price", "deleted").
		Where(func(wb *database.WhereBuilder) {
			wb.Eq("deleted", false)
		})
	q, args, err := sel.OrderBy(sortField, desc).Build(ctx, s.dialect)
	if err != nil {
		return nil, err
	}
	rows, err := ex.Query(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []bookEntity
	for rows.Next() {
		var r bookEntity
		var rawDel any
		if err := rows.Scan(&r.ID, &r.TenantID, &r.Title, &r.Author, &r.Price, &rawDel); err != nil {
			return nil, err
		}
		del, err := database.ParseBool(rawDel)
		if err != nil {
			return nil, err
		}
		r.Deleted = del
		out = append(out, r)
	}
	return out, rows.Err()
}

func TestUC_JRN_05_ConfigDrivenCrossDatabasePortability(t *testing.T) {
	resultsByEngine := map[string][]bookEntity{}

	ucharness.ForEachEngine(t, func(t *testing.T, env *ucharness.Env) {
		// Resolve dialect ONLY via startup configuration ("database.driver"), zero dialect-specific app code!
		cfg, err := config.NewLoader(nil).Load([]config.Source{{
			Name:   "file",
			Values: map[string]string{"database.driver": string(env.Engine)},
		}})
		if err != nil {
			t.Fatalf("config.Build: %v", err)
		}
		dialect, err := database.DialectFromConfig(cfg, "database.driver")
		if err != nil {
			t.Fatalf("DialectFromConfig(%s): %v", env.Engine, err)
		}

		ucharness.Migrate(t, env, ucharness.TenancyMigration(env.Engine))
		store := portableBookStore{dialect: dialect}
		store.createSchema(t, env)
		mgr := env.NewUOW()
		actors := ucharness.NewActors(t, env)
		alphaCtx := actors.AsUser(t, "t-alpha", "alice")
		betaCtx := actors.AsUser(t, "t-beta", "bob")

		t.Run("happy-config-driven-seed-write-and-ordered-read-identical", func(t *testing.T) {
			err := mgr.Within(alphaCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
				_, err := seed.EnsureEntities(work, store, []bookEntity{
					{ID: "Book-B", TenantID: "t-alpha", Title: "Domain Patterns", Author: "Bob", Price: 300},
					{ID: "Book-A", TenantID: "t-alpha", Title: "Clean Arch", Author: "Alice", Price: 200},
					{ID: "Book-Del", TenantID: "t-alpha", Title: "Archived", Author: "Old", Price: 100, Deleted: true},
				}, func(b bookEntity) string { return b.ID })
				return err
			})
			if err != nil {
				t.Fatalf("seed.EnsureEntities: %v", err)
			}

			// Idempotent re-seed does not fail or duplicate.
			err = mgr.Within(alphaCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
				res, err := seed.EnsureEntities(work, store, []bookEntity{
					{ID: "Book-A", TenantID: "t-alpha", Title: "Clean Arch", Author: "Alice", Price: 200},
				}, func(b bookEntity) string { return b.ID })
				if err != nil || res.Created != 0 {
					return fmt.Errorf("re-seed = (%+v, %v)", res, err)
				}
				return nil
			})
			if err != nil {
				t.Fatalf("re-seed: %v", err)
			}

			var got []bookEntity
			if err := mgr.Within(alphaCtx, uow.Options{Mode: uow.ReadOnly}, func(work context.Context) error {
				var err error
				got, err = store.list(work, "price", true)
				return err
			}); err != nil {
				t.Fatalf("list: %v", err)
			}
			want := []bookEntity{
				{ID: "Book-B", TenantID: "t-alpha", Title: "Domain Patterns", Author: "Bob", Price: 300, Deleted: false},
				{ID: "Book-A", TenantID: "t-alpha", Title: "Clean Arch", Author: "Alice", Price: 200, Deleted: false},
			}
			if !reflect.DeepEqual(got, want) {
				t.Fatalf("got=%+v, want=%+v", got, want)
			}
			resultsByEngine[env.Name] = got

			// Observer verifies exact DB row count!
			if env.Observer.Count(t, "uc_jrn05_books", "tenant_id='t-alpha'") != 3 {
				t.Fatal("Observer expected 3 total rows (2 active + 1 soft-deleted)")
			}
		})

		t.Run("negative-disallowed-sort-column-and-cross-tenant-isolated", func(t *testing.T) {
			err := mgr.Within(alphaCtx, uow.Options{Mode: uow.ReadOnly}, func(work context.Context) error {
				_, err := store.list(work, "tenant_id; DROP TABLE uc_jrn05_books", false)
				return err
			})
			if !errors.Is(err, database.ErrDisallowedSort) {
				t.Fatalf("disallowed sort err = %v, want ErrDisallowedSort", err)
			}
			var betaGot []bookEntity
			_ = mgr.Within(betaCtx, uow.Options{Mode: uow.ReadOnly}, func(work context.Context) error {
				var err error
				betaGot, err = store.list(work, "id", false)
				return err
			})
			if len(betaGot) != 0 {
				t.Fatalf("t-beta leaked t-alpha books: %+v", betaGot)
			}
		})

		t.Run("boundary-invalid-driver-config-rejected", func(t *testing.T) {
			badCfg, _ := config.NewLoader(nil).Load([]config.Source{{
				Name:   "file",
				Values: map[string]string{"database.driver": "oracle"},
			}})
			if _, err := database.DialectFromConfig(badCfg, "database.driver"); err == nil {
				t.Fatal("expected unsupported driver to fail")
			}
		})
	})

	// Cross-engine column-by-column parity assertion across all executed engines!
	var baseline []bookEntity
	for name, res := range resultsByEngine {
		if baseline == nil {
			baseline = res
			continue
		}
		if !reflect.DeepEqual(baseline, res) {
			t.Fatalf("cross-engine parity mismatch on %s: got %+v, want %+v", name, res, baseline)
		}
	}
}
