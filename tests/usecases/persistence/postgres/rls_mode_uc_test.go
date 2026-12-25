package postgres_test

import (
	"bytes"
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/pangolin-framework/pangolin/internal/scaffold"
	"github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/migration"
	"github.com/pangolin-framework/pangolin/persistence/postgres"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/platform/audit"
	blobdb "github.com/pangolin-framework/pangolin/platform/blob/database"
	"github.com/pangolin-framework/pangolin/platform/sequence"
	policydb "github.com/pangolin-framework/pangolin/security/policy/database"
	"github.com/pangolin-framework/pangolin/security/scope"
	"github.com/pangolin-framework/pangolin/tests/usecases/internal/ucharness"
)

type setConfigTracer struct {
	count atomic.Int64
}

func (tr *setConfigTracer) TraceQueryStart(ctx context.Context, _ *pgx.Conn, data pgx.TraceQueryStartData) context.Context {
	if strings.Contains(strings.ToLower(data.SQL), "set_config") {
		tr.count.Add(1)
	}
	return ctx
}

func (tr *setConfigTracer) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}

func randomHexSuffix(t *testing.T) string {
	t.Helper()
	var buf [6]byte
	if _, err := rand.Read(buf[:]); err != nil {
		t.Fatalf("rand: %v", err)
	}
	return hex.EncodeToString(buf[:])
}

func dsnWithUserAndDB(t *testing.T, baseDSN, user, pass, dbName string) string {
	t.Helper()
	u, err := url.Parse(baseDSN)
	if err != nil {
		t.Fatalf("parse DSN: %v", err)
	}
	u.User = url.UserPassword(user, pass)
	u.Path = "/" + dbName
	return u.String()
}

func setupSingleOwnerPG(t *testing.T, env *ucharness.Env) (ownerDB *sql.DB, ownerPool *pgxpool.Pool, tracer *setConfigTracer, cleanup func()) {
	t.Helper()
	sfx := randomHexSuffix(t)
	roleName := "uc_rls_owner_" + sfx
	dbName := "uc_rls_apponly_" + sfx
	password := "owner-pw-" + sfx

	ctx := t.Context()
	if _, err := env.AdminDB.ExecContext(ctx, fmt.Sprintf(
		`CREATE ROLE %s LOGIN PASSWORD '%s' NOSUPERUSER NOCREATEROLE NOBYPASSRLS`,
		roleName, password,
	)); err != nil {
		t.Fatalf("create single owner role: %v", err)
	}
	if _, err := env.AdminDB.ExecContext(ctx, fmt.Sprintf(
		`CREATE DATABASE %s OWNER %s`, dbName, roleName,
	)); err != nil {
		_, _ = env.AdminDB.ExecContext(ctx, `DROP ROLE IF EXISTS `+roleName)
		t.Fatalf("create isolated db: %v", err)
	}

	ownerDSN := dsnWithUserAndDB(t, env.AdminDSN, roleName, password, dbName)
	tracer = &setConfigTracer{}
	poolCfg, err := pgxpool.ParseConfig(ownerDSN)
	if err != nil {
		t.Fatalf("pgxpool.ParseConfig: %v", err)
	}
	poolCfg.MaxConns = 8
	poolCfg.ConnConfig.Tracer = tracer
	ownerPool, err = pgxpool.NewWithConfig(ctx, poolCfg)
	if err != nil {
		t.Fatalf("pgxpool.NewWithConfig: %v", err)
	}
	ownerDB = stdlib.OpenDBFromPool(ownerPool)

	cleanup = func() {
		_ = ownerDB.Close()
		ownerPool.Close()
		_, _ = env.AdminDB.ExecContext(context.Background(),
			`SELECT pg_terminate_backend(pid) FROM pg_stat_activity WHERE datname = $1 AND pid <> pg_backend_pid()`, dbName)
		_, _ = env.AdminDB.ExecContext(context.Background(), `DROP DATABASE IF EXISTS `+dbName)
		_, _ = env.AdminDB.ExecContext(context.Background(), `DROP ROLE IF EXISTS `+roleName)
	}
	t.Cleanup(cleanup)
	return ownerDB, ownerPool, tracer, cleanup
}

func joinedFrameworkMigrations(sources []ucharness.MigrationSource) (fs.FS, []migration.ModuleMigrations) {
	fsMap := make(map[string]fs.FS, len(sources))
	mods := make([]migration.ModuleMigrations, 0, len(sources))
	for _, s := range sources {
		fsMap[s.Module] = s.FS
		mods = append(mods, migration.ModuleMigrations{
			Module:    s.Module,
			DependsOn: s.DependsOn,
			Directory: s.Module,
		})
	}
	return migration.JoinFS(fsMap), mods
}

type staticScopeProvider struct{}

func (staticScopeProvider) Kinds() []string { return []string{"tenant"} }
func (staticScopeProvider) Resolve(_ context.Context, p scope.PrincipalRef, ref scope.ScopeRef) (scope.ScopeBinding, error) {
	return scope.ScopeBinding{Ref: ref, Principal: p, AuthorityRevision: "v1"}, nil
}
func (staticScopeProvider) Authorize(context.Context, scope.ScopeBinding, string) error { return nil }

func bindTenantCtx(t *testing.T, tenantID, userID string) context.Context {
	t.Helper()
	sr, err := scope.NewRegistry(func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{Kind: "user", ID: userID}, tenantID, true
	}, staticScopeProvider{})
	if err != nil {
		t.Fatalf("NewRegistry: %v", err)
	}
	ctx, err := sr.Bind(t.Context(), scope.ScopeRef{TenantID: tenantID, Kind: "tenant", ID: tenantID})
	if err != nil {
		t.Fatalf("Bind: %v", err)
	}
	return ctx
}

func TestUC_PGRLS_01_SingleOwnerNoCreateRoleFullIsolation(t *testing.T) {
	ucharness.ForEngines(t, []database.Engine{ucharness.Postgres}, func(t *testing.T, env *ucharness.Env) {
		ownerDB, ownerPool, _, _ := setupSingleOwnerPG(t, env)

		// Confirm single role lacks SUPERUSER, CREATEROLE, and BYPASSRLS.
		t.Run("boundary-owner-role-lacks-superuser-createrole-bypassrls", func(t *testing.T) {
			var isSuper, canCreateRole, bypass bool
			if err := ownerPool.QueryRow(t.Context(), `SELECT rolsuper, rolcreaterole, rolbypassrls FROM pg_roles WHERE rolname = current_user`).Scan(&isSuper, &canCreateRole, &bypass); err != nil {
				t.Fatalf("inspect single owner role: %v", err)
			}
			if isSuper || canCreateRole || bypass {
				t.Fatalf("owner role must be unprivileged: super=%v createrole=%v bypass=%v", isSuper, canCreateRole, bypass)
			}
		})

		// Apply full framework migrations without pangolin_* roles via WithPostgresRLS(false).
		sources := ucharness.AllFrameworkMigrations(ucharness.Postgres)
		joined, mods := joinedFrameworkMigrations(sources)
		runner, err := migration.New(ownerDB, database.PostgresDialect.WithRLSMode(database.RLSAppOnly), joined, ucharness.MinMigrationVersion, ucharness.MaxMigrationVersion, migration.WithPostgresRLS(false))
		if err != nil {
			t.Fatalf("migration.New: %v", err)
		}
		if err := runner.Apply(t.Context(), mods); err != nil {
			t.Fatalf("Apply app_only across all modules: %v", err)
		}

		res := &postgres.Resource{Pool: ownerPool, Key: "uc-pgrls-01", RLSMode: postgres.RLSAppOnly}
		t.Run("boundary-validate-app-role-logs-app-only-posture", func(t *testing.T) {
			var logBuf bytes.Buffer
			if err := res.ValidateAppRole(t.Context(),
				postgres.WithLogger(slog.New(slog.NewTextHandler(&logBuf, nil))),
				postgres.WithForceRLSTables(postgres.TableRef{Schema: "pangolin", Table: "resource_scopes"}),
			); err != nil {
				t.Fatalf("ValidateAppRole app_only: %v", err)
			}
			if !strings.Contains(logBuf.String(), "postgres_rls_mode=app_only") {
				t.Fatalf("expected explicit app_only warning log, got %q", logBuf.String())
			}
		})

		t.Run("happy-single-owner-migrates-and-isolates-two-tenants", func(t *testing.T) {
			mgr, err := uow.NewManager(res, uow.DefaultOptions{
				DefaultTimeout:      5 * 1e9,
				CleanupTimeout:      2 * 1e9,
				HookTimeout:         2 * 1e9,
				MaxRequiresNewDepth: 4,
				DefaultIsolation:    uow.ReadCommitted,
			})
			if err != nil {
				t.Fatalf("NewManager: %v", err)
			}
			alphaCtx := bindTenantCtx(t, "t-alpha", "alice")
			betaCtx := bindTenantCtx(t, "t-beta", "bob")
			seqStore := sequence.NewStore(res.Dialect())

			if err := mgr.Within(alphaCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
				_, err := seqStore.Next(work, "order-no", "2026")
				return err
			}); err != nil {
				t.Fatalf("alpha write: %v", err)
			}
			if err := mgr.Within(betaCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
				_, err := seqStore.Next(work, "order-no", "2026")
				return err
			}); err != nil {
				t.Fatalf("beta write: %v", err)
			}

			// Each tenant sees only its own sequence value via app-layer isolation.
			var alphaVal, betaVal int64
			if err := mgr.Within(alphaCtx, uow.Options{Mode: uow.ReadOnly}, func(work context.Context) error {
				ex, err := postgres.Current(work, false)
				if err != nil {
					return err
				}
				return ex.QueryRow(work, `SELECT value FROM pangolin_sequence.sequences WHERE tenant_id=$1 AND name=$2 AND period=$3`, "t-alpha", "order-no", "2026").Scan(&alphaVal)
			}); err != nil || alphaVal != 1 {
				t.Fatalf("alpha value = %d, %v", alphaVal, err)
			}
			if err := mgr.Within(betaCtx, uow.Options{Mode: uow.ReadOnly}, func(work context.Context) error {
				ex, err := postgres.Current(work, false)
				if err != nil {
					return err
				}
				return ex.QueryRow(work, `SELECT value FROM pangolin_sequence.sequences WHERE tenant_id=$1 AND name=$2 AND period=$3`, "t-beta", "order-no", "2026").Scan(&betaVal)
			}); err != nil || betaVal != 1 {
				t.Fatalf("beta value = %d, %v", betaVal, err)
			}
		})
	})
}

func TestUC_PGRLS_02_LegacyCoexistenceAndZeroSetConfig(t *testing.T) {
	ucharness.ForEngines(t, []database.Engine{ucharness.Postgres}, func(t *testing.T, env *ucharness.Env) {
		ownerDB, ownerPool, tracer, _ := setupSingleOwnerPG(t, env)
		sources := []ucharness.MigrationSource{
			ucharness.TenancyMigration(ucharness.Postgres),
			ucharness.ScopeMigration(ucharness.Postgres),
			ucharness.SequenceMigration(ucharness.Postgres),
			ucharness.PolicyMigration(ucharness.Postgres),
			ucharness.BlobMigration(ucharness.Postgres),
			ucharness.AuditMigration(ucharness.Postgres),
			ucharness.AuditChainMigration(ucharness.Postgres),
		}
		joined, mods := joinedFrameworkMigrations(sources)
		runner, err := migration.New(ownerDB, database.PostgresDialect.WithRLSMode(database.RLSAppOnly), joined, ucharness.MinMigrationVersion, ucharness.MaxMigrationVersion, migration.WithPostgresRLS(false))
		if err != nil {
			t.Fatalf("migration.New: %v", err)
		}
		if err := runner.Apply(t.Context(), mods); err != nil {
			t.Fatalf("Apply app_only: %v", err)
		}

		res := &postgres.Resource{Pool: ownerPool, Key: "uc-pgrls-02", RLSMode: postgres.RLSAppOnly}
		mgr, err := uow.NewManager(res, uow.DefaultOptions{
			DefaultTimeout:      5 * 1e9,
			CleanupTimeout:      2 * 1e9,
			HookTimeout:         2 * 1e9,
			MaxRequiresNewDepth: 4,
			DefaultIsolation:    uow.ReadCommitted,
		})
		if err != nil {
			t.Fatalf("NewManager: %v", err)
		}
		alphaCtx := bindTenantCtx(t, "t-alpha", "alice")
		seqStore := sequence.NewStore(res.Dialect())

		if err := mgr.Within(alphaCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
			_, err := seqStore.Next(work, "legacy-seq", "2026")
			return err
		}); err != nil {
			t.Fatalf("seed legacy-seq: %v", err)
		}

		// Raw external connection without set_config reads row normally.
		t.Run("happy-legacy-raw-connection-reads-rows-without-set-config", func(t *testing.T) {
			var rawCount int
			if err := ownerDB.QueryRowContext(t.Context(), `SELECT COUNT(*) FROM pangolin_sequence.sequences WHERE name='legacy-seq'`).Scan(&rawCount); err != nil {
				t.Fatalf("raw legacy SELECT: %v", err)
			}
			if rawCount != 1 {
				t.Fatalf("expected legacy raw connection to read 1 row without set_config, got %d", rawCount)
			}
		})

		// Standalone policy/blob/audit reads must emit 0 set_config statements.
		t.Run("boundary-standalone-stores-emit-zero-set-config", func(t *testing.T) {
			policySt, err := policydb.NewStore(ownerDB, res.Dialect())
			if err != nil {
				t.Fatalf("policydb.NewStore: %v", err)
			}
			if _, err := policySt.ListRoles(alphaCtx, scope.ScopeRef{TenantID: "t-alpha", Kind: "tenant", ID: "t-alpha"}); err != nil {
				t.Fatalf("policySt.ListRoles: %v", err)
			}
			blobSt, err := blobdb.NewStore(ownerDB, res.Dialect())
			if err != nil {
				t.Fatalf("blobdb.NewStore: %v", err)
			}
			if _, found, err := blobSt.Get(alphaCtx, "missing", "docs", "t-alpha", "tenant", "t-alpha"); err != nil || found {
				t.Fatalf("blobSt.Get = (found=%v, err=%v), want (false, nil)", found, err)
			}
			auditMgr, err := audit.NewManager(ownerDB, res.Dialect(), audit.WithRLSMode(database.RLSAppOnly))
			if err != nil {
				t.Fatalf("audit.NewManager: %v", err)
			}
			if _, err := auditMgr.Query(alphaCtx, audit.QueryFilter{Limit: 5}); err != nil {
				t.Fatalf("auditMgr.Query: %v", err)
			}

			if n := tracer.count.Load(); n != 0 {
				t.Fatalf("expected strictly 0 set_config queries in app_only, got %d", n)
			}
		})

		t.Run("negative-unbound-context-rejected-in-app-only", func(t *testing.T) {
			err := mgr.Within(t.Context(), uow.Options{Mode: uow.ReadOnly}, func(work context.Context) error {
				_, err := database.CurrentOwner(work)
				return err
			})
			if err == nil {
				t.Fatal("expected unbound context to fail closed even in app_only mode")
			}
		})
	})
}

func TestUC_PGRLS_03_PostureMismatchFailClosedAndCapabilities(t *testing.T) {
	ucharness.ForEngines(t, []database.Engine{ucharness.Postgres}, func(t *testing.T, env *ucharness.Env) {
		ownerDB, ownerPool, _, _ := setupSingleOwnerPG(t, env)
		sources := []ucharness.MigrationSource{
			ucharness.TenancyMigration(ucharness.Postgres),
			ucharness.ScopeMigration(ucharness.Postgres),
		}
		joined, mods := joinedFrameworkMigrations(sources)
		appOnlyRunner, err := migration.New(ownerDB, database.PostgresDialect.WithRLSMode(database.RLSAppOnly), joined, ucharness.MinMigrationVersion, ucharness.MaxMigrationVersion, migration.WithPostgresRLS(false))
		if err != nil {
			t.Fatalf("migration.New app_only: %v", err)
		}
		if err := appOnlyRunner.Apply(t.Context(), mods); err != nil {
			t.Fatalf("Apply app_only: %v", err)
		}

		res := &postgres.Resource{Pool: ownerPool, Key: "uc-pgrls-03", RLSMode: postgres.RLSAppOnly}
		t.Run("happy-app-only-reports-rls-false-and-fails-admit", func(t *testing.T) {
			if res.Capabilities().RowLevelSecurity {
				t.Fatal("app_only must report RowLevelSecurity=false")
			}
			if err := database.Admit(res.Capabilities(), database.Requirements{RowLevelSecurity: true}); !errors.Is(err, database.ErrCapabilityRequired) {
				t.Fatalf("expected ErrCapabilityRequired, got %v", err)
			}
		})

		t.Run("negative-enforced-check-compatibility-rejects-app-only-db", func(t *testing.T) {
			enforcedRunner, err := migration.New(ownerDB, database.PostgresDialect, joined, ucharness.MinMigrationVersion, ucharness.MaxMigrationVersion, migration.WithRequiredModules(mods))
			if err != nil {
				t.Fatalf("migration.New enforced: %v", err)
			}
			err = enforcedRunner.CheckCompatibility(t.Context())
			if !errors.Is(err, migration.ErrIncompatible) || !strings.Contains(err.Error(), "reconcile-rls") {
				t.Fatalf("expected posture mismatch ErrIncompatible mentioning reconcile-rls, got %v", err)
			}
		})

		t.Run("negative-enforced-validate-app-role-rejects-owner-db", func(t *testing.T) {
			if err := postgres.ValidateAppRole(t.Context(), ownerPool, postgres.WithForceRLSTables(postgres.TableRef{Schema: "pangolin", Table: "resource_scopes"})); !errors.Is(err, postgres.ErrUnsafeRole) {
				t.Fatalf("expected enforced ValidateAppRole to reject app_only owner DB, got %v", err)
			}
		})
	})
}

func TestUC_PGRLS_04_ReconcileRLSBidirectionalUpgrade(t *testing.T) {
	ucharness.ForEngines(t, []database.Engine{ucharness.Postgres}, func(t *testing.T, env *ucharness.Env) {
		ownerDB, ownerPool, _, _ := setupSingleOwnerPG(t, env)
		sources := []ucharness.MigrationSource{
			ucharness.TenancyMigration(ucharness.Postgres),
			ucharness.ScopeMigration(ucharness.Postgres),
			ucharness.SequenceMigration(ucharness.Postgres),
		}
		joined, mods := joinedFrameworkMigrations(sources)
		appOnlyRunner, err := migration.New(ownerDB, database.PostgresDialect.WithRLSMode(database.RLSAppOnly), joined, ucharness.MinMigrationVersion, ucharness.MaxMigrationVersion, migration.WithPostgresRLS(false))
		if err != nil {
			t.Fatalf("migration.New app_only: %v", err)
		}
		if err := appOnlyRunner.Apply(t.Context(), mods); err != nil {
			t.Fatalf("Apply app_only: %v", err)
		}

		// Seed twin-tenant rows in app_only mode.
		resAppOnly := &postgres.Resource{Pool: ownerPool, Key: "uc-pgrls-04", RLSMode: postgres.RLSAppOnly}
		mgrAppOnly, err := uow.NewManager(resAppOnly, uow.DefaultOptions{
			DefaultTimeout:      5 * 1e9,
			CleanupTimeout:      2 * 1e9,
			HookTimeout:         2 * 1e9,
			MaxRequiresNewDepth: 4,
			DefaultIsolation:    uow.ReadCommitted,
		})
		if err != nil {
			t.Fatalf("NewManager: %v", err)
		}
		alphaCtx := bindTenantCtx(t, "t-alpha", "alice")
		betaCtx := bindTenantCtx(t, "t-beta", "bob")
		seqStore := sequence.NewStore(resAppOnly.Dialect())
		for _, tc := range []context.Context{alphaCtx, betaCtx} {
			if err := mgrAppOnly.Within(tc, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
				_, err := seqStore.Next(work, "rec-seq", "2026")
				return err
			}); err != nil {
				t.Fatalf("seed row: %v", err)
			}
		}

		// Upgrade to enforced using ReconcilePostgresRLS (as admin DB handle
		// after separated pangolin_app/pangolin_worker roles exist in the cluster).
		var dbName string
		if err := ownerDB.QueryRowContext(t.Context(), `SELECT current_database()`).Scan(&dbName); err != nil {
			t.Fatalf("current_database: %v", err)
		}
		adminTargetDSN := dsnWithUserAndDB(t, env.AdminDSN, "pangolin_migrator", "local-migrator-only", dbName)
		if u, err := url.Parse(env.AdminDSN); err == nil && u.User != nil {
			pw, _ := u.User.Password()
			adminTargetDSN = dsnWithUserAndDB(t, env.AdminDSN, u.User.Username(), pw, dbName)
		}
		adminTargetDB, err := sql.Open("pgx", adminTargetDSN)
		if err != nil {
			t.Fatalf("open adminTargetDB: %v", err)
		}
		defer adminTargetDB.Close()
		adminTargetDB.SetMaxOpenConns(4)

		t.Run("happy-reconcile-enforced-preserves-checksums-and-passes-compatibility", func(t *testing.T) {
			recRes, err := migration.ReconcilePostgresRLS(t.Context(), adminTargetDB, joined, mods, database.RLSEnforced)
			if err != nil {
				t.Fatalf("ReconcilePostgresRLS enforced: %v", err)
			}
			if recRes.Mode != database.RLSEnforced || recRes.ReconciledVersions == 0 {
				t.Fatalf("unexpected reconcile result: %+v", recRes)
			}

			// Verify CheckCompatibility passes and original SHA-256 checksums are untouched.
			enforcedRunner, err := migration.New(adminTargetDB, database.PostgresDialect, joined, ucharness.MinMigrationVersion, ucharness.MaxMigrationVersion, migration.WithRequiredModules(mods))
			if err != nil {
				t.Fatalf("migration.New enforced: %v", err)
			}
			if err := enforcedRunner.CheckCompatibility(t.Context()); err != nil {
				t.Fatalf("CheckCompatibility after reconcile enforced: %v", err)
			}
		})

		// Downgrade back to app_only and verify raw unscoped read recovers both rows.
		t.Run("boundary-reconcile-back-to-app-only-preserves-all-rows", func(t *testing.T) {
			if _, err := migration.ReconcilePostgresRLS(t.Context(), adminTargetDB, joined, mods, database.RLSAppOnly); err != nil {
				t.Fatalf("ReconcilePostgresRLS app_only: %v", err)
			}
			var totalRows int
			if err := ownerDB.QueryRowContext(t.Context(), `SELECT COUNT(*) FROM pangolin_sequence.sequences WHERE name='rec-seq'`).Scan(&totalRows); err != nil {
				t.Fatalf("raw count after downgrade: %v", err)
			}
			if totalRows != 2 {
				t.Fatalf("expected 2 preserved rows after bidirectional reconcile, got %d", totalRows)
			}
		})

		t.Run("negative-reconcile-invalid-mode-rejected", func(t *testing.T) {
			if _, err := migration.ReconcilePostgresRLS(t.Context(), adminTargetDB, joined, mods, database.RLSMode("magic")); err == nil {
				t.Fatal("expected invalid RLS mode to be rejected by ReconcilePostgresRLS")
			}
		})
	})
}

func TestUC_PGRLS_05_CLIScaffoldAppOnlyInterop(t *testing.T) {
	ucharness.ForEngines(t, []database.Engine{ucharness.Postgres}, func(t *testing.T, env *ucharness.Env) {
		sfx := randomHexSuffix(t)
		roleName := "uc_cli_owner_" + sfx
		dbName := "uc_cli_apponly_" + sfx
		password := "cli-owner-pw-" + sfx

		ctx := t.Context()
		if _, err := env.AdminDB.ExecContext(ctx, fmt.Sprintf(
			`CREATE ROLE %s LOGIN PASSWORD '%s' NOSUPERUSER NOCREATEROLE NOBYPASSRLS`,
			roleName, password,
		)); err != nil {
			t.Fatalf("create single owner role: %v", err)
		}
		if _, err := env.AdminDB.ExecContext(ctx, fmt.Sprintf(
			`CREATE DATABASE %s OWNER %s`, dbName, roleName,
		)); err != nil {
			_, _ = env.AdminDB.ExecContext(ctx, `DROP ROLE IF EXISTS `+roleName)
			t.Fatalf("create isolated db: %v", err)
		}
		t.Cleanup(func() {
			_, _ = env.AdminDB.ExecContext(context.Background(), fmt.Sprintf(`DROP DATABASE IF EXISTS %s WITH (FORCE)`, dbName))
			_, _ = env.AdminDB.ExecContext(context.Background(), `DROP ROLE IF EXISTS `+roleName)
		})

		t.Run("happy-scaffold-app-only-crud-passes-check-tests-and-migrate-seed", func(t *testing.T) {
			ctx := t.Context()
			root := t.TempDir()
			var out, errBuf bytes.Buffer
			rootCLI := scaffold.CLI{Dir: root, Out: &out, Err: &errBuf}
			if code := rootCLI.Run(ctx, []string{"new", "myapp", "--postgres-rls=app_only"}); code != 0 {
				t.Fatalf("pangolin new app_only failed (%d): %s %s", code, out.String(), errBuf.String())
			}
			appDir := filepath.Join(root, "myapp")
			appCLI := scaffold.CLI{Dir: appDir, Out: &out, Err: &errBuf}
			if code := appCLI.Run(ctx, []string{"module", "add", "orders", "--preset", "crud", "--depends", "persistence,authorization"}); code != 0 {
				t.Fatalf("pangolin module add --preset crud failed (%d): %s %s", code, out.String(), errBuf.String())
			}
			if code := appCLI.Run(ctx, []string{"check"}); code != 0 {
				t.Fatalf("pangolin check failed (%d): %s %s", code, out.String(), errBuf.String())
			}
			testCmd := exec.CommandContext(ctx, "go", "-C", appDir, "test", "-count=1", "./...")
			if testOut, err := testCmd.CombinedOutput(); err != nil {
				t.Fatalf("generated app go test ./... failed: %v\n%s", err, testOut)
			}

			ownerDSN := dsnWithUserAndDB(t, env.AdminDSN, roleName, password, dbName)
			migCmd := exec.CommandContext(ctx, "go", "-C", appDir, "run", "./cmd/migrate", "--seed")
			migCmd.Env = append(os.Environ(),
				"PANGOLIN_MIGRATION_DSN="+ownerDSN,
				"PANGOLIN_DSN="+ownerDSN,
				"PANGOLIN_AUTHORITY_DSN="+ownerDSN,
				"PANGOLIN_POSTGRES_RLS_MODE=app_only",
			)
			if migOut, err := migCmd.CombinedOutput(); err != nil {
				t.Fatalf("generated app cmd/migrate --seed failed in app_only mode: %v\n%s", err, migOut)
			}
		})

		t.Run("negative-scaffold-invalid-postgres-rls-rejected", func(t *testing.T) {
			var out, errBuf bytes.Buffer
			badCLI := scaffold.CLI{Dir: t.TempDir(), Out: &out, Err: &errBuf}
			if code := badCLI.Run(t.Context(), []string{"new", "badapp", "--postgres-rls=magic"}); code == 0 {
				t.Fatalf("expected invalid --postgres-rls=magic to exit non-zero, got 0 (%s %s)", out.String(), errBuf.String())
			}
		})

		t.Run("boundary-reconcile-rls-cli-rejects-invalid-mode", func(t *testing.T) {
			ownerDSN := dsnWithUserAndDB(t, env.AdminDSN, roleName, password, dbName)
			var out, errBuf bytes.Buffer
			recCLI := scaffold.CLI{Dir: t.TempDir(), Out: &out, Err: &errBuf}
			if code := recCLI.Run(t.Context(), []string{"migrate", "reconcile-rls", "--mode=invalid", "--dsn=" + ownerDSN}); code == 0 {
				t.Fatalf("expected reconcile-rls --mode=invalid to exit non-zero, got 0 (%s %s)", out.String(), errBuf.String())
			}
		})
	})
}
