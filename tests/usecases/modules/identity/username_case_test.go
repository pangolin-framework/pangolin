package identity_test

import (
	"database/sql"
	"errors"
	"testing"

	id "github.com/pangolin-framework/pangolin/modules/identity"
	db "github.com/pangolin-framework/pangolin/modules/identity/database"
	"github.com/pangolin-framework/pangolin/tests/usecases/internal/ucharness"
)

func TestUsernameCaseDeploymentRoles(t *testing.T) {
	ucharness.ForEachEngine(t, func(t *testing.T, env *ucharness.Env) {
		ctx := t.Context()
		ucharness.Migrate(t, env, ucharness.TenancyMigration(env.Engine), ucharness.IdentityMigration(env.Engine))
		o := db.UsernameCaseOptions{CaseSensitiveUsername: true, Uniqueness: id.UniquenessPerTenant}
		r, e := db.InspectUsernameCase(ctx, env.MigrationDB(), env.Dialect, o)
		if e != nil {
			t.Fatal(e)
		}
		if _, e = db.MigrateUsernameCase(ctx, env.MigrationDB(), env.Dialect, o, r.Source); e != nil {
			t.Fatal(e)
		}
		for _, pool := range []*sql.DB{env.AppDB, env.WorkerDB} {
			if _, e := db.NewStore(pool, env.Dialect); !errors.Is(e, id.ErrUsernamePolicyMismatch) {
				t.Fatal(e)
			}
			if _, e := db.NewStoreWithUsernameCase(ctx, pool, env.Dialect, true); e != nil {
				t.Fatal(e)
			}
			if env.Engine == ucharness.Postgres {
				if _, e := pool.ExecContext(ctx, "UPDATE pangolin_identity.username_policy SET case_sensitive=0"); e == nil {
					t.Fatal("runtime role was able to change the username policy")
				}
			}
		}
	})
}
