package oidc_test

import (
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/pangolin-framework/pangolin/kernel/clock"
	modid "github.com/pangolin-framework/pangolin/modules/identity"
	identitydb "github.com/pangolin-framework/pangolin/modules/identity/database"
	"github.com/pangolin-framework/pangolin/modules/identity/oidc"
	"github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/migration"
	"github.com/pangolin-framework/pangolin/persistence/mysql"
	"github.com/pangolin-framework/pangolin/persistence/postgres"
	"github.com/pangolin-framework/pangolin/persistence/sqlite"
	"github.com/pangolin-framework/pangolin/security/keyring"
	"github.com/pangolin-framework/pangolin/security/policy"
	policydb "github.com/pangolin-framework/pangolin/security/policy/database"
	"github.com/pangolin-framework/pangolin/security/scope"
)

func oidcDatabase(t *testing.T, engine database.Engine) (*sql.DB, database.Dialect) {
	t.Helper()
	_, db, dialect := oidcResource(t, engine)
	return db, dialect
}

// oidcResource creates a disposable database and returns it both as a UOW
// Resource and as the *sql.DB handle used by standalone stores. Every
// non-SQLite database is created by this test, has a random name, and is
// dropped only after its owned connections close. There is no shared-DB fallback.
func oidcResource(t *testing.T, engine database.Engine) (database.Resource, *sql.DB, database.Dialect) {
	t.Helper()
	if engine == database.EngineSQLite {
		resource, err := sqlite.Open(sqlite.Config{Path: filepath.Join(t.TempDir(), "oidc.db"), MaxOpen: 4})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = resource.Pool().Close() })
		return resource, resource.Pool(), resource.Dialect()
	}
	dsn := os.Getenv("PANGOLIN_TEST_POSTGRES_DSN")
	driver := "pgx"
	dialect := database.PostgresDialect
	if dsn == "" {
		dsn = os.Getenv("PANGOLIN_M1_ADMIN_DSN")
	}
	if engine == database.EngineMySQL {
		dsn = os.Getenv("PANGOLIN_TEST_MYSQL_DSN")
		driver = "mysql"
		dialect = database.MySQLDialect
	}
	if dsn == "" {
		if os.Getenv("PANGOLIN_UC_REQUIRE_ALL_ENGINES") == "1" {
			t.Fatal("UC-BLOCKED: required disposable database admin DSN missing")
		}
		t.Skip("UC-ENV: real database admin DSN missing")
	}
	admin, err := sql.Open(driver, dsn)
	if err != nil {
		t.Fatal(err)
	}
	name := "uc_oidc_" + strings.ToLower(rand.Text())
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	quoted := dialect.Identifier(name)
	if _, err := admin.ExecContext(ctx, "CREATE DATABASE "+quoted); err != nil {
		_ = admin.Close()
		t.Fatalf("disposable database creation failed: %v", err)
	}
	t.Cleanup(func() {
		cleanup, stop := context.WithTimeout(context.Background(), 10*time.Second)
		defer stop()
		query := "DROP DATABASE " + quoted
		if engine == database.EnginePostgres {
			query += " WITH (FORCE)"
		}
		if _, err := admin.ExecContext(cleanup, query); err != nil {
			t.Error(err)
		}
		_ = admin.Close()
	})
	var (
		db       *sql.DB
		resource database.Resource
	)
	if engine == database.EnginePostgres {
		parsed, err := url.Parse(dsn)
		if err != nil {
			t.Fatal(err)
		}
		parsed.Path = "/" + name
		pool, err := pgxpool.New(context.Background(), parsed.String())
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(pool.Close)
		db = stdlib.OpenDBFromPool(pool)
		resource = &postgres.Resource{Pool: pool, Key: "uc-oidc-" + name}
	} else {
		slash := strings.LastIndex(dsn, "/")
		if slash < 0 {
			t.Fatal("invalid MySQL fixture DSN")
		}
		query := ""
		if i := strings.Index(dsn[slash:], "?"); i >= 0 {
			query = dsn[slash+i:]
		}
		mysqlResource, err := mysql.Open(mysql.Config{DSN: dsn[:slash+1] + name + query, MaxOpen: 8, Key: "uc-oidc-" + name})
		if err != nil {
			t.Fatal(err)
		}
		db, resource = mysqlResource.Pool(), mysqlResource
	}
	t.Cleanup(func() { _ = db.Close() })
	return resource, db, dialect
}

func TestUC_OIDC_04_RealDatabaseTrustCASAndSubjectRoleLineage(t *testing.T) {
	for _, engine := range []database.Engine{database.EngineSQLite, database.EnginePostgres, database.EngineMySQL} {
		t.Run(string(engine), func(t *testing.T) {
			db, dialect := oidcDatabase(t, engine)
			ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
			defer cancel()
			runner, err := migration.New(db, dialect, migration.JoinFS(map[string]fs.FS{"identity": identitydb.MigrationsFor(engine), "oidc": oidc.MigrationsFor(engine), "policy": policydb.MigrationsFor(engine)}), 4000000, 5000000)
			if err != nil {
				t.Fatal(err)
			}
			if err := runner.Apply(ctx, []migration.ModuleMigrations{{Module: "identity", Directory: "identity"}, {Module: "oidc", Directory: "oidc"}, {Module: "policy", Directory: "policy"}}); err != nil {
				t.Fatal(err)
			}
			store, err := oidc.NewDBStore(db, dialect)
			if err != nil {
				t.Fatal(err)
			}
			roles, err := policydb.NewStore(db, dialect)
			if err != nil {
				t.Fatal(err)
			}
			identities, err := identitydb.NewStore(db, dialect)
			if err != nil {
				t.Fatal(err)
			}
			keys, err := keyring.NewMemoryStore()
			if err != nil {
				t.Fatal(err)
			}
			keyManager, err := keyring.NewManager(keys, keyring.WithAutoInit(map[string]keyring.Algorithm{keyring.PurposeJWTSigning: keyring.AlgEd25519, keyring.PurposeOIDCSecret: keyring.AlgAES256GCM}))
			if err != nil {
				t.Fatal(err)
			}
			encryptor, err := keyring.NewAESGCMEncryptor(keyManager, true)
			if err != nil {
				t.Fatal(err)
			}
			identityService, err := modid.NewService(modid.Config{Store: identities, KeyRing: keyManager, Issuer: "https://app.example.test", Audience: "api"})
			if err != nil {
				t.Fatal(err)
			}
			service, err := oidc.NewService(oidc.Config{Store: store, Identity: identityService, Encryptor: encryptor, RoleStore: roles})
			if err != nil {
				t.Fatal(err)
			}
			provider := oidc.ProviderConfig{TenantID: "t1", ID: "p", Name: "Provider", IssuerURL: "https://issuer.example", ClientID: "client", Generation: 1, Revision: 1, Incarnation: "incarnation-1", CreatedAt: clock.SentinelTime, UpdatedAt: clock.SentinelTime, Enabled: true}
			if err := store.CompareAndSwapProvider(ctx, provider, 0); err != nil {
				t.Fatal(err)
			}
			t.Run("negative-concurrent-stale-generation-never-overwrites", func(t *testing.T) {
				provider.Generation, provider.Revision = 2, 2
				provider.IssuerURL = "https://new.example"
				if err := store.CompareAndSwapProvider(ctx, provider, 1); err != nil {
					t.Fatal(err)
				}
				stale := provider
				stale.IssuerURL = "https://stale.example"
				if err := store.CompareAndSwapProvider(ctx, stale, 1); !errors.Is(err, oidc.ErrConflict) {
					t.Fatalf("stale trust save=%v", err)
				}
				got, err := store.GetProvider(ctx, "t1", "p")
				if err != nil || got.Generation != 2 || got.IssuerURL != provider.IssuerURL {
					t.Fatalf("trust regressed: %+v %v", got, err)
				}
			})
			owner := scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"}
			principal := scope.PrincipalRef{Kind: "user", ID: "account"}
			if _, err := roles.CreateRole(ctx, policy.Role{Scope: owner, ID: "editor", Name: "Editor"}); err != nil {
				t.Fatal(err)
			}
			for _, subject := range []string{"subject-a", "subject-b"} {
				if err := store.CreateLink(ctx, oidc.ExternalLink{TenantID: "t1", ProviderID: "p", ProviderGeneration: 2, IssuerURL: provider.IssuerURL, ExternalSubject: subject, AccountID: "account", SyncedRoles: []string{"editor"}, LinkedAt: clock.SentinelTime}); err != nil {
					t.Fatal(err)
				}
				persisted, err := store.GetLink(ctx, "t1", "p", 2, subject)
				if err != nil {
					t.Fatal(err)
				}
				if err := roles.SyncOriginRoles(ctx, owner, principal, persisted.RoleOrigin(), []string{"editor"}); err != nil {
					t.Fatal(err)
				}
			}
			t.Run("happy-unbind-one-subject-preserves-sibling-and-manual", func(t *testing.T) {
				if err := roles.AssignRole(ctx, policy.RoleAssignment{Scope: owner, Principal: principal, RoleID: "editor"}); err != nil {
					t.Fatal(err)
				}
				if err := service.UnbindAccountLinkForGeneration(ctx, "t1", "account", "p", 2, "subject-a"); err != nil {
					t.Fatal(err)
				}
				assignments, err := roles.ListRoleAssignments(ctx, owner)
				if err != nil || len(assignments) != 2 {
					t.Fatalf("source lineage=%+v %v", assignments, err)
				}
			})
			t.Run("boundary-delete-refuses-live-links-and-last-unbind-revokes-only-idp", func(t *testing.T) {
				if err := service.DeleteProvider(ctx, "t1", "p"); !errors.Is(err, oidc.ErrConflict) {
					t.Fatalf("bound provider deleted: %v", err)
				}
				if err := service.UnbindAccountLinkForGeneration(ctx, "t1", "account", "p", 2, "subject-b"); err != nil {
					t.Fatal(err)
				}
				assignments, err := roles.ListRoleAssignments(ctx, owner)
				if err != nil || len(assignments) != 1 || assignments[0].Origin != policy.OriginManual {
					t.Fatalf("manual/source isolation=%+v %v", assignments, err)
				}
				if err := service.DeleteProvider(ctx, "t1", "p"); err != nil {
					t.Fatal(err)
				}
				if _, err := store.GetProvider(ctx, "t1", "p"); !errors.Is(err, oidc.ErrProviderNotFound) {
					t.Fatalf("provider deletion=%v", err)
				}
			})
		})
	}
}
