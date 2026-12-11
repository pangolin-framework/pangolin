package policy_test

import (
	"context"
	"fmt"
	"io/fs"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/security/policy"
	policydb "github.com/pangolin-framework/pangolin/security/policy/database"
	"github.com/pangolin-framework/pangolin/security/scope"
	"github.com/pangolin-framework/pangolin/tests/usecases/internal/ucharness"
)

func TestUC_POL_09_OriginSetHasStableLockEvenWhenEmpty(t *testing.T) {
	for _, tc := range []struct {
		name          string
		first, second []string
	}{
		{"happy-replace-first-set", []string{"r1"}, []string{"r2"}},
		{"negative-first-empty-set-still-serializes", nil, []string{"r2"}},
		{"boundary-clear-last-set", []string{"r1"}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ucharness.ForEachEngine(t, func(t *testing.T, env *ucharness.Env) {
				ucharness.Migrate(t, env, ucharness.TenancyMigration(env.Engine), ucharness.PolicyMigration(env.Engine))
				store, err := policydb.NewStore(env.MigrationDB(), env.Dialect)
				if err != nil {
					t.Fatal(err)
				}
				owner := scope.ScopeRef{TenantID: "t-alpha", Kind: "tenant", ID: "t-alpha"}
				principal := scope.PrincipalRef{Kind: "user", ID: "alice"}
				for _, id := range []string{"r1", "r2"} {
					if _, err := store.CreateRole(t.Context(), policy.Role{Scope: owner, ID: id, Name: id}); err != nil {
						t.Fatal(err)
					}
				}
				actors := ucharness.NewActors(t, env)
				ctx := actors.AsUser(t, "t-alpha", "alice")
				mgr := env.NewUOW()
				held := make(chan struct{})
				release := make(chan struct{})
				firstDone := make(chan error, 1)
				secondDone := make(chan error, 1)
				go func() {
					firstDone <- mgr.Within(ctx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
						if err := store.SyncOriginRoles(work, owner, principal, "oidc:p:g1", tc.first); err != nil {
							return err
						}
						close(held)
						select {
						case <-release:
							return nil
						case <-work.Done():
							return work.Err()
						}
					})
				}()
				select {
				case <-held:
				case err := <-firstDone:
					t.Fatalf("first writer: %v", err)
				case <-time.After(5 * time.Second):
					t.Fatal("first writer stuck")
				}
				go func() {
					secondDone <- mgr.Within(ctx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
						return store.SyncOriginRoles(work, owner, principal, "oidc:p:g1", tc.second)
					})
				}()
				select {
				case err := <-secondDone:
					close(release)
					<-firstDone
					t.Fatalf("second set escaped first transaction lock: %v", err)
				case <-time.After(50 * time.Millisecond):
				}
				close(release)
				if err := <-firstDone; err != nil {
					t.Fatal(err)
				}
				if err := <-secondDone; err != nil {
					t.Fatal(err)
				}
				table := env.Observer.Table("pangolin_security", "role_assignments")
				if count := env.Observer.Count(t, table, "origin='oidc:p:g1'"); count != int64(len(tc.second)) {
					t.Fatalf("nonlinearizable set count=%d want=%d", count, len(tc.second))
				}
				if len(tc.second) > 0 {
					var role string
					if err := env.Observer.Row("SELECT role_id FROM " + table + " WHERE origin='oidc:p:g1'").Scan(&role); err != nil || role != tc.second[0] {
						t.Fatalf("last writer set=%s err=%v", role, err)
					}
				}
			})
		})
	}
}

func TestUC_POL_10_LegacyOriginsRequireExplicitReconciliation(t *testing.T) {
	ucharness.ForEachEngine(t, func(t *testing.T, env *ucharness.Env) {
		oldFS := fstest.MapFS{}
		current := policydb.MigrationsFor(env.Engine)
		files, err := fs.ReadDir(current, ".")
		if err != nil {
			t.Fatal(err)
		}
		for _, file := range files {
			if file.Name() < "4920005" {
				raw, err := fs.ReadFile(current, file.Name())
				if err != nil {
					t.Fatal(err)
				}
				oldFS[file.Name()] = &fstest.MapFile{Data: raw}
			}
		}
		ucharness.Migrate(t, env, ucharness.TenancyMigration(env.Engine), ucharness.MigrationSource{Module: "policy", DependsOn: []string{"tenancy"}, FS: oldFS})
		store, err := policydb.NewStore(env.MigrationDB(), env.Dialect)
		if err != nil {
			t.Fatal(err)
		}
		owner := scope.ScopeRef{TenantID: "t-alpha", Kind: "tenant", ID: "t-alpha"}
		if _, err := store.CreateRole(t.Context(), policy.Role{Scope: owner, ID: "r", Name: "Role"}); err != nil {
			t.Fatal(err)
		}
		table := env.Observer.Table("pangolin_security", "role_assignments")
		env.Observer.Exec(t, fmt.Sprintf("INSERT INTO %s(tenant_id,scope_kind,scope_id,principal_kind,principal_id,role_id,assigned_at) VALUES(%s)", table, env.Dialect.Placeholders(1, 7)), "t-alpha", "tenant", "t-alpha", "user", "alice", "r", database.TimestampParam(env.Dialect, time.Now().UTC()))
		t.Run("negative-unclassified-upgrade-blocked-without-changing-grants", func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
			defer cancel()
			if err := ucharness.ApplyMigrations(ctx, env, ucharness.TenancyMigration(env.Engine), ucharness.PolicyMigration(env.Engine)); err == nil {
				t.Fatal("ambiguous legacy grant silently became manual")
			}
			if env.Observer.Count(t, table, "") != 1 {
				t.Fatal("failed upgrade changed historical grant")
			}
		})
		t.Run("happy-explicit-dual-origin-classification-preserved", func(t *testing.T) {
			decisions := env.Observer.Table("pangolin_security", "legacy_role_origins")
			// A failed transactional migration may roll back its reconciliation table.
			raw, err := fs.ReadFile(current, "4920005_policy_role_assignment_origin.sql")
			if err != nil {
				t.Fatal(err)
			}
			for _, statement := range strings.Split(string(raw), ";") {
				if strings.Contains(statement, "CREATE TABLE IF NOT EXISTS") && strings.Contains(statement, "legacy_role_origins") {
					start := strings.Index(statement, "CREATE TABLE")
					env.Observer.Exec(t, statement[start:])
					break
				}
			}
			for _, origin := range []string{"manual", "oidc:g1:sha256:148de9c5a7a44d19e56cd9ae1a554bf6:s:36d4816c60daf2d6803fe74fd7d8605f"} {
				env.Observer.Exec(t, fmt.Sprintf("INSERT INTO %s(tenant_id,scope_kind,scope_id,principal_kind,principal_id,role_id,origin) VALUES(%s)", decisions, env.Dialect.Placeholders(1, 7)), "t-alpha", "tenant", "t-alpha", "user", "alice", "r", origin)
			}
			ucharness.Migrate(t, env, ucharness.TenancyMigration(env.Engine), ucharness.PolicyMigration(env.Engine))
			if env.Observer.Count(t, table, "") != 2 {
				t.Fatal("dual provenance lost")
			}
			if err := store.SyncOriginRoles(t.Context(), owner, scope.PrincipalRef{Kind: "user", ID: "alice"}, "oidc:g1:sha256:148de9c5a7a44d19e56cd9ae1a554bf6:s:36d4816c60daf2d6803fe74fd7d8605f", nil); err != nil {
				t.Fatal(err)
			}
			if env.Observer.Count(t, table, "origin='manual'") != 1 || env.Observer.Count(t, table, "origin='oidc:g1:sha256:148de9c5a7a44d19e56cd9ae1a554bf6:s:36d4816c60daf2d6803fe74fd7d8605f'") != 0 {
				t.Fatal("revoking IdP origin changed manual provenance")
			}
		})
		t.Run("boundary-repeated-upgrade-keeps-exact-ledger", func(t *testing.T) {
			ucharness.Migrate(t, env, ucharness.TenancyMigration(env.Engine), ucharness.PolicyMigration(env.Engine))
			ucharness.AssertMigrationLedger(t, env, ucharness.TenancyMigration(env.Engine), ucharness.PolicyMigration(env.Engine))
		})
	})
}
