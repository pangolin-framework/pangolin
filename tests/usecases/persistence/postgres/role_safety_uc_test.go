package postgres_test

import (
	"crypto/rand"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/postgres"
	"github.com/pangolin-framework/pangolin/tests/usecases/internal/ucharness"
)

func TestUC_PG_05_ApplicationRejectsGlobalWorkerPolicyRoles(t *testing.T) {
	ucharness.ForEngines(t, []database.Engine{ucharness.Postgres}, func(t *testing.T, env *ucharness.Env) {
		ucharness.Migrate(t, env, ucharness.TenancyMigration(env.Engine), ucharness.ScopeMigration(env.Engine), ucharness.BlobMigration(env.Engine))
		t.Run("happy-application-login-passes-force-rls-check", func(t *testing.T) {
			if err := postgres.ValidateAppRole(t.Context(), env.AppPool, postgres.WithForceRLSTables(postgres.TableRef{Schema: "pangolin_blob", Table: "objects"})); err != nil {
				t.Fatal(err)
			}
		})
		t.Run("negative-worker-is-unsafe-without-bypassrls-attribute", func(t *testing.T) {
			var super, bypass bool
			if err := env.WorkerDB.QueryRowContext(t.Context(), "SELECT rolsuper,rolbypassrls FROM pg_roles WHERE rolname=current_user").Scan(&super, &bypass); err != nil {
				t.Fatal(err)
			}
			if super || bypass {
				t.Fatal("fixture worker unexpectedly privileged")
			}
			if err := postgres.ValidateAppRole(t.Context(), env.Pool); !errors.Is(err, postgres.ErrUnsafeRole) || !strings.Contains(err.Error(), "global RLS policy") {
				t.Fatalf("global policy worker accepted: %v", err)
			}
		})
		t.Run("boundary-noinherit-worker-membership-still-rejected", func(t *testing.T) {
			role := "uc_member_" + strings.ToLower(rand.Text())
			password := rand.Text()
			if _, err := env.MigrationDB().ExecContext(t.Context(), fmt.Sprintf("CREATE ROLE %s LOGIN PASSWORD '%s' NOINHERIT NOSUPERUSER NOBYPASSRLS", role, password)); err != nil {
				t.Fatal(err)
			}
			defer func() {
				if _, err := env.MigrationDB().ExecContext(t.Context(), "DROP ROLE "+role); err != nil {
					t.Error(err)
				}
			}()
			if _, err := env.MigrationDB().ExecContext(t.Context(), "GRANT pangolin_worker TO "+role); err != nil {
				t.Fatal(err)
			}
			config := env.AppPool.Config()
			config.ConnConfig.User = role
			config.ConnConfig.Password = password
			pool, err := pgxpool.NewWithConfig(t.Context(), config)
			if err != nil {
				t.Fatal(err)
			}
			defer pool.Close()
			if err := postgres.ValidateAppRole(t.Context(), pool); !errors.Is(err, postgres.ErrUnsafeRole) {
				t.Fatalf("NOINHERIT member accepted: %v", err)
			}
		})
	})
}
