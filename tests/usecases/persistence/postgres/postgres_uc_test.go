package postgres_test

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/postgres"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/platform/sequence"
	"github.com/pangolin-framework/pangolin/tests/usecases/internal/ucharness"
)

func TestUC_PG_01_RLSEnforcedWithoutTenantWhereClause(t *testing.T) {
	ucharness.ForEngines(t, []database.Engine{ucharness.Postgres}, func(t *testing.T, env *ucharness.Env) {
		ucharness.Migrate(t, env,
			ucharness.TenancyMigration(env.Engine),
			ucharness.SequenceMigration(env.Engine),
		)

		// Verify pangolin_app role does NOT have BYPASSRLS or SUPERUSER.
		var bypass, super bool
		if err := env.Observer.Row("SELECT rolbypassrls, rolsuper FROM pg_roles WHERE rolname='pangolin_app'").Scan(&bypass, &super); err != nil {
			t.Fatalf("query pg_roles: %v", err)
		}
		if bypass || super {
			t.Fatalf("pangolin_app must not have BYPASSRLS (%v) or SUPERUSER (%v)", bypass, super)
		}

		// Grant pangolin_app to the connected user or SET LOCAL ROLE inside UOW?
		// Note: superuser can SET LOCAL ROLE pangolin_app inside tx; use a dedicated app role pool if configured or SET LOCAL ROLE.
		mgr := env.NewUOW()
		actors := ucharness.NewActors(t, env)
		alphaCtx := actors.AsUser(t, "t-alpha", "alice")
		betaCtx := actors.AsUser(t, "t-beta", "bob")
		seqStore := sequence.NewStore(env.Dialect)

		if err := mgr.Within(alphaCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
			_, err := seqStore.Next(work, "rls-seq", "2026")
			return err
		}); err != nil {
			t.Fatalf("alpha seed: %v", err)
		}
		if err := mgr.Within(betaCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
			_, err := seqStore.Next(work, "rls-seq", "2026")
			return err
		}); err != nil {
			t.Fatalf("beta seed: %v", err)
		}

		t.Run("happy-select-without-tenant-where-returns-only-current-tenant-under-app-role", func(t *testing.T) {
			var got []string
			err := mgr.Within(alphaCtx, uow.Options{Mode: uow.ReadOnly}, func(work context.Context) error {
				ex, err := postgres.Current(work, false)
				if err != nil {
					return err
				}
				if _, err := ex.Exec(work, "SET LOCAL ROLE pangolin_app"); err != nil {
					return err
				}
				// Deliberately omit WHERE tenant_id=... to prove PostgreSQL FORCE RLS filters rows!
				rows, err := ex.Query(work, "SELECT tenant_id FROM pangolin_sequence.sequences WHERE name='rls-seq'")
				if err != nil {
					return err
				}
				defer rows.Close()
				for rows.Next() {
					var tid string
					if err := rows.Scan(&tid); err != nil {
						return err
					}
					got = append(got, tid)
				}
				return rows.Err()
			})
			if err != nil {
				t.Fatalf("RLS query: %v", err)
			}
			if len(got) != 1 || got[0] != "t-alpha" {
				t.Fatalf("RLS leaked tenants: got %v, want [t-alpha]", got)
			}
		})

		t.Run("negative-app-role-cannot-insert-foreign-tenant-row", func(t *testing.T) {
			err := mgr.Within(alphaCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
				ex, _ := postgres.Current(work, true)
				if _, err := ex.Exec(work, "SET LOCAL ROLE pangolin_app"); err != nil {
					return err
				}
				_, err := ex.Exec(work, "INSERT INTO pangolin_sequence.sequences (tenant_id, name, period, value) VALUES ('t-beta', 'forged', '2026', 1)")
				return err
			})
			if err == nil {
				t.Fatal("expected RLS WITH CHECK to reject foreign tenant insert under pangolin_app")
			}
			if env.Observer.Count(t, "pangolin_sequence.sequences", "name='forged'") != 0 {
				t.Fatal("failed RLS insert left residue")
			}
		})

		t.Run("boundary-app-role-without-tenant-setting-sees-zero-rows", func(t *testing.T) {
			var cnt int64
			err := mgr.Within(alphaCtx, uow.Options{Mode: uow.ReadOnly}, func(work context.Context) error {
				ex, _ := postgres.Current(work, false)
				if _, err := ex.Exec(work, "SET LOCAL ROLE pangolin_app"); err != nil {
					return err
				}
				if _, err := ex.Exec(work, "SELECT set_config('app.tenant_id', '', true)"); err != nil {
					return err
				}
				return ex.QueryRow(work, "SELECT COUNT(*) FROM pangolin_sequence.sequences").Scan(&cnt)
			})
			if err != nil {
				t.Fatalf("empty setting RLS query: %v", err)
			}
			if cnt != 0 {
				t.Fatalf("expected 0 rows when app.tenant_id is empty, got %d", cnt)
			}
		})
	})
}

func TestUC_PG_02_CrossTenantCompositeFKRejected(t *testing.T) {
	ucharness.ForEngines(t, []database.Engine{ucharness.Postgres}, func(t *testing.T, env *ucharness.Env) {
		ucharness.Migrate(t, env,
			ucharness.TenancyMigration(env.Engine),
			ucharness.ScopeMigration(env.Engine),
			ucharness.OrganizationMigration(env.Engine),
		)

		mgr := env.NewUOW()
		actors := ucharness.NewActors(t, env)
		alphaCtx := actors.AsUser(t, "t-alpha", "alice")

		// Insert enterprise in t-alpha.
		if err := mgr.Within(alphaCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
			ex, err := postgres.Current(work, true)
			if err != nil {
				return err
			}
			_, err = ex.Exec(work, "INSERT INTO pangolin_organization.enterprises (tenant_id, id, slug, state, version) VALUES ('t-alpha', 'ent-1', 'ent-alpha', 'active', 1)")
			return err
		}); err != nil {
			t.Fatalf("seed enterprise: %v", err)
		}

		t.Run("negative-cross-tenant-fk-rejected-zero-residue", func(t *testing.T) {
			betaCtx := actors.AsUser(t, "t-beta", "bob")
			err := mgr.Within(betaCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
				ex, err := postgres.Current(work, true)
				if err != nil {
					return err
				}
				// t-beta org tries to reference t-alpha's ent-1 via composite FK (tenant_id, enterprise_id).
				_, err = ex.Exec(work, "INSERT INTO pangolin_organization.organizations (tenant_id, id, enterprise_id, slug, state, version) VALUES ('t-beta', 'org-bad', 'ent-1', 'bad', 'active', 1)")
				return err
			})
			if err == nil {
				t.Fatal("expected composite FK violation for cross-tenant enterprise reference")
			}
			if env.Observer.Count(t, "pangolin_organization.organizations", "id='org-bad'") != 0 {
				t.Fatal("failed FK insert left residue")
			}
		})

		t.Run("happy-same-tenant-fk-succeeds", func(t *testing.T) {
			err := mgr.Within(alphaCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
				ex, err := postgres.Current(work, true)
				if err != nil {
					return err
				}
				_, err = ex.Exec(work, "INSERT INTO pangolin_organization.organizations (tenant_id, id, enterprise_id, slug, state, version) VALUES ('t-alpha', 'org-ok', 'ent-1', 'ok', 'active', 1)")
				return err
			})
			if err != nil {
				t.Fatalf("same-tenant FK insert failed: %v", err)
			}
			if env.Observer.Count(t, "pangolin_organization.organizations", "id='org-ok'") != 1 {
				t.Fatal("expected org-ok persisted")
			}
		})

		t.Run("boundary-standalone-org-null-enterprise-allowed", func(t *testing.T) {
			err := mgr.Within(alphaCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
				ex, _ := postgres.Current(work, true)
				_, err := ex.Exec(work, "INSERT INTO pangolin_organization.organizations (tenant_id, id, enterprise_id, slug, state, version) VALUES ('t-alpha', 'org-solo', NULL, 'solo', 'active', 1)")
				return err
			})
			if err != nil {
				t.Fatalf("standalone org with NULL enterprise_id failed: %v", err)
			}
		})
	})
}

func TestUC_PG_03_PoolReuseDoesNotLeakTransactionLocalSetting(t *testing.T) {
	ucharness.ForEngines(t, []database.Engine{ucharness.Postgres}, func(t *testing.T, env *ucharness.Env) {
		ucharness.Migrate(t, env, ucharness.TenancyMigration(env.Engine))
		mgr := env.NewUOW(uow.DefaultOptions{
			DefaultTimeout:      5 * time.Second,
			CleanupTimeout:      2 * time.Second,
			HookTimeout:         time.Second,
			MaxRequiresNewDepth: 4,
			DefaultIsolation:    uow.ReadCommitted,
		})
		actors := ucharness.NewActors(t, env)
		alphaCtx := actors.AsUser(t, "t-alpha", "alice")
		betaCtx := actors.AsUser(t, "t-beta", "bob")

		t.Run("happy-sequential-tenants-never-see-prior-app-tenant-id", func(t *testing.T) {
			for i := 0; i < 5; i++ {
				var seenA, seenB string
				_ = mgr.Within(alphaCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
					ex, _ := postgres.Current(work, true)
					return ex.QueryRow(work, "SELECT COALESCE(current_setting('app.tenant_id', true), '')").Scan(&seenA)
				})
				_ = mgr.Within(betaCtx, uow.Options{Mode: uow.ReadOnly}, func(work context.Context) error {
					ex, _ := postgres.Current(work, false)
					return ex.QueryRow(work, "SELECT COALESCE(current_setting('app.tenant_id', true), '')").Scan(&seenB)
				})
				if seenA != "t-alpha" || seenB != "t-beta" {
					t.Fatalf("iteration %d: seenA=%q seenB=%q", i, seenA, seenB)
				}
			}

			// Direct pool query outside transaction has no leftover app.tenant_id.
			var leftover string
			if err := env.Observer.Row("SELECT COALESCE(current_setting('app.tenant_id', true), '')").Scan(&leftover); err != nil {
				t.Fatalf("pool scan: %v", err)
			}
			if leftover != "" {
				t.Fatalf("pool connection leaked app.tenant_id = %q", leftover)
			}
			_ = fmt.Sprint("ok")
		})

		t.Run("negative-aborted-tx-does-not-leak-tenant-setting", func(t *testing.T) {
			_ = mgr.Within(alphaCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
				return fmt.Errorf("abort-tx")
			})
			var leftover string
			if err := env.Observer.Row("SELECT COALESCE(current_setting('app.tenant_id', true), '')").Scan(&leftover); err != nil {
				t.Fatalf("pool scan after abort: %v", err)
			}
			if leftover != "" {
				t.Fatalf("aborted tx leaked app.tenant_id = %q", leftover)
			}
		})

		t.Run("boundary-case-variant-tenant-ids-never-collide-on-reuse", func(t *testing.T) {
			upperCtx := actors.AsUser(t, "T-ALPHA", "alice")
			var seenUpper string
			if err := mgr.Within(upperCtx, uow.Options{Mode: uow.ReadOnly}, func(work context.Context) error {
				ex, _ := postgres.Current(work, false)
				return ex.QueryRow(work, "SELECT COALESCE(current_setting('app.tenant_id', true), '')").Scan(&seenUpper)
			}); err != nil {
				t.Fatalf("upperCtx query: %v", err)
			}
			if seenUpper != "T-ALPHA" {
				t.Fatalf("seenUpper = %q, want T-ALPHA", seenUpper)
			}
		})
	})
}

func TestUC_PG_04_MapErrorUniqueSerializationDeadlock(t *testing.T) {
	ucharness.ForEngines(t, []database.Engine{ucharness.Postgres}, func(t *testing.T, env *ucharness.Env) {
		_ = env
		t.Run("happy-maps-unique-23505-to-ErrConflict", func(t *testing.T) {
			pgErr := &pgconn.PgError{Code: "23505", Message: "duplicate key"}
			if mapped := postgres.MapError(pgErr); !errors.Is(mapped, database.ErrConflict) {
				t.Fatalf("23505 mapped = %v, want ErrConflict", mapped)
			}
		})

		t.Run("happy-maps-serialization-40001-and-deadlock-40P01-preserving-cause", func(t *testing.T) {
			serErr := &pgconn.PgError{Code: "40001", Message: "serialization failure"}
			dlErr := &pgconn.PgError{Code: "40P01", Message: "deadlock detected"}
			mSer := postgres.MapError(serErr)
			mDL := postgres.MapError(dlErr)
			if mSer == nil || !errors.Is(mSer, serErr) {
				t.Fatalf("40001 mapped=%v", mSer)
			}
			if mDL == nil || !errors.Is(mDL, dlErr) {
				t.Fatalf("40P01 mapped=%v", mDL)
			}
		})

		t.Run("boundary-nil-and-unknown-error-pass-through-unchanged", func(t *testing.T) {
			if postgres.MapError(nil) != nil {
				t.Fatal("MapError(nil) != nil")
			}
			raw := errors.New("other")
			if postgres.MapError(raw) != raw {
				t.Fatal("unknown error modified")
			}
		})
	})
}
