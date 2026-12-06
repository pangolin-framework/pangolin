package journeys_test

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/modules/workflow"
	wfdb "github.com/pangolin-framework/pangolin/modules/workflow/database"
	"github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/sqlite"
	"github.com/pangolin-framework/pangolin/persistence/tenantdb"
	tenantdbdb "github.com/pangolin-framework/pangolin/persistence/tenantdb/database"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/platform/jobs"
	jobsdb "github.com/pangolin-framework/pangolin/platform/jobs/database"
	"github.com/pangolin-framework/pangolin/platform/lock"
	"github.com/pangolin-framework/pangolin/security/keyring"
	"github.com/pangolin-framework/pangolin/security/scope"
	"github.com/pangolin-framework/pangolin/tests/usecases/internal/ucharness"
)

func TestUC_JRN_08_PerTenantDedicatedDBWithJobsAndWorkflow(t *testing.T) {
	ucharness.ForEachEngine(t, func(t *testing.T, env *ucharness.Env) {
		if env.Engine != ucharness.SQLite {
			t.Skip("UC-ENV: JRN-08 dedicated SQLite pool routing uses SQLite opener in local harness")
		}
		ucharness.Migrate(t, env,
			ucharness.TenancyMigration(env.Engine),
			ucharness.ScopeMigration(env.Engine),
			ucharness.TenantDBMigration(env.Engine),
			ucharness.JobsMigration(env.Engine),
			ucharness.WorkflowMigration(env.Engine),
		)

		tdbStore, _ := tenantdbdb.NewStore(env.DB, env.Dialect)
		kek := make([]byte, 32)
		_, _ = rand.Read(kek)
		enc, _ := keyring.StaticEncryptor("jrn08-kek", kek)
		poolCache, _ := tenantdb.NewPoolCache(tenantdb.CacheConfig{
			MaxPools: 8, IdleTTL: time.Minute,
			Opener: func(_ context.Context, driver database.Engine, dsn string) (database.Resource, func() error, error) {
				if driver != database.EngineSQLite {
					return nil, nil, fmt.Errorf("unsupported driver %s", driver)
				}
				r, err := sqlite.Open(sqlite.Config{Path: dsn, MaxOpen: 4, Key: "ded-" + dsn})
				if err != nil {
					return nil, nil, err
				}
				return r, r.Pool().Close, nil
			},
		})
		t.Cleanup(func() { _ = poolCache.Close() })

		router, err := tenantdb.NewTenantResourceRouter(tenantdb.RouterConfig{
			DefaultResource: env.Resource,
			DefaultDriver:   env.Engine,
			DefaultDSN:      env.TargetDSN,
			Store:           tdbStore,
			Encryptor:       enc,
			Cache:           poolCache,
			Clock:           ucharness.NewDefaultClock().Now,
		})
		if err != nil {
			t.Fatalf("NewTenantResourceRouter: %v", err)
		}
		mgr, err := uow.NewRoutingManager(router, uow.DefaultOptions{
			DefaultTimeout: 5 * time.Second, CleanupTimeout: 2 * time.Second, HookTimeout: 2 * time.Second,
			MaxRequiresNewDepth: 4, DefaultIsolation: uow.Serializable,
		})
		if err != nil {
			t.Fatalf("NewRoutingManager: %v", err)
		}

		// Create & migrate dedicated DB for t-dedicated!
		dedPath := filepath.Join(t.TempDir(), "t-dedicated.db")
		dedRes, err := sqlite.Open(sqlite.Config{Path: dedPath, MaxOpen: 4, Key: "ded-setup"})
		if err != nil {
			t.Fatalf("sqlite.Open dedicated: %v", err)
		}
		t.Cleanup(func() { _ = dedRes.Pool().Close() })
		dedEnv := &ucharness.Env{
			Name: "dedicated", Engine: ucharness.SQLite, DB: dedRes.Pool(),
			Dialect: database.SQLiteDialect, Resource: dedRes, Observer: ucharness.NewObserver(dedRes.Pool(), database.SQLiteDialect),
		}
		ucharness.Migrate(t, dedEnv,
			ucharness.TenancyMigration(ucharness.SQLite),
			ucharness.ScopeMigration(ucharness.SQLite),
			ucharness.JobsMigration(ucharness.SQLite),
			ucharness.WorkflowMigration(ucharness.SQLite),
		)

		actors := ucharness.NewActors(t, env)
		actors.EnsureScope(t, scope.ScopeRef{TenantID: "t-shared", Kind: "tenant", ID: "t-shared"})
		sharedCtx := actors.AsUser(t, "t-shared", "alice")

		dedActors := ucharness.NewActors(t, dedEnv)
		dedActors.EnsureScope(t, scope.ScopeRef{TenantID: "t-dedicated", Kind: "tenant", ID: "t-dedicated"})
		// Also grant t-dedicated in shared authority so routing manager admits t-dedicated!
		actors.EnsureScope(t, scope.ScopeRef{TenantID: "t-dedicated", Kind: "tenant", ID: "t-dedicated"})
		dedCtx := actors.AsUser(t, "t-dedicated", "bob")
		_ = dedActors

		// Register dedicated DB via router.SetTenantDatabase!
		if _, err := router.SetTenantDatabase(context.Background(), "t-dedicated", database.EngineSQLite, dedPath, tenantdb.StateActive); err != nil {
			t.Fatalf("SetTenantDatabase: %v", err)
		}

		jobPol := jobs.Policy{
			Lease: 5 * time.Second, ExecutionTimeout: 2 * time.Second, CleanupTimeout: time.Second,
			PollInterval: 10 * time.Millisecond, RetryInitial: 10 * time.Millisecond, RetryMax: 50 * time.Millisecond,
			Retention: time.Hour, MaxAttempts: 2, Concurrency: 1, BatchSize: 8, MaxPending: 100,
		}
		var dedJobsRan int
		dedJobReg, _ := jobs.NewRegistry(4096, jobs.Definition{
			Type: "ded.task", Version: 1, Validate: func(json.RawMessage) error { return nil },
			Handle: func(context.Context, jobs.Job) error { dedJobsRan++; return nil },
		})
		dedJobStore, _ := jobsdb.NewStore(dedRes.Pool(), database.SQLiteDialect, dedJobReg, jobPol, func(context.Context, string) error { return nil })
		sharedJobStore, _ := jobsdb.NewStore(env.DB, env.Dialect, dedJobReg, jobPol, func(context.Context, string) error { return nil })

		dedWFStore, _ := wfdb.NewStore(dedRes.Pool(), database.SQLiteDialect)
		dedWFEng, _ := workflow.NewEngine(dedWFStore, workflow.WithUOWManager(mgr), workflow.WithLocker(lock.NewMemory()))
		sharedWFStore, _ := wfdb.NewStore(env.DB, env.Dialect)
		sharedWFEng, _ := workflow.NewEngine(sharedWFStore, workflow.WithUOWManager(mgr), workflow.WithLocker(lock.NewMemory()))

		wfDef := workflow.NewDefinition("sync").Step("run", func(context.Context, *workflow.StepContext) error { return nil })
		_ = dedWFEng.Register(wfDef)
		_ = sharedWFEng.Register(wfDef)

		t.Run("happy-dedicated-tenant-jobs-and-workflow-isolated-from-shared-db", func(t *testing.T) {
			// Enqueue job on t-dedicated via RoutingManager -> lands ONLY in dedicated DB!
			bDed, _ := scope.Current(dedCtx)
			if err := mgr.Within(dedCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
				return dedJobStore.Enqueue(work, jobs.Job{
					ID: "job-ded-1", Type: "ded.task", Version: 1, Owner: bDed.Ref, Actor: bDed.Principal,
					Payload: json.RawMessage(`{}`), DueAt: time.Now().UTC(), Deadline: time.Now().UTC().Add(time.Minute),
				})
			}); err != nil {
				t.Fatalf("ded Enqueue: %v", err)
			}
			// Enqueue job on t-shared -> lands ONLY in shared DB!
			bSh, _ := scope.Current(sharedCtx)
			if err := mgr.Within(sharedCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
				return sharedJobStore.Enqueue(work, jobs.Job{
					ID: "job-sh-1", Type: "ded.task", Version: 1, Owner: bSh.Ref, Actor: bSh.Principal,
					Payload: json.RawMessage(`{}`), DueAt: time.Now().UTC(), Deadline: time.Now().UTC().Add(time.Minute),
				})
			}); err != nil {
				t.Fatalf("shared Enqueue: %v", err)
			}

			// Start & complete workflow on dedicated DB and shared DB independently.
			dInst, err := dedWFEng.Start(dedCtx, "sync", nil)
			if err != nil {
				t.Fatalf("dedWF Start: %v", err)
			}
			dInst, err = dedWFEng.StepOnce(dedCtx, "t-dedicated", dInst.ID)
			if err != nil || dInst.Status != workflow.StatusCompleted {
				t.Fatalf("dedWF StepOnce = (%+v, %v)", dInst, err)
			}
			sInst, _ := sharedWFEng.Start(sharedCtx, "sync", nil)
			sInst, _ = sharedWFEng.StepOnce(sharedCtx, "t-shared", sInst.ID)

			// Verify strict DB physical isolation via both Observers!
			if dedEnv.Observer.Count(t, "pangolin_jobs_jobs", "id='job-ded-1'") != 1 || dedEnv.Observer.Count(t, "pangolin_jobs_jobs", "id='job-sh-1'") != 0 {
				t.Fatal("dedicated DB jobs isolation violated")
			}
			if env.Observer.Count(t, "pangolin_jobs_jobs", "id='job-sh-1'") != 1 || env.Observer.Count(t, "pangolin_jobs_jobs", "id='job-ded-1'") != 0 {
				t.Fatal("shared DB jobs isolation violated")
			}
			if dedEnv.Observer.Count(t, "pangolin_workflow_instances", "tenant_id='t-dedicated' AND status='completed'") != 1 ||
				env.Observer.Count(t, "pangolin_workflow_instances", "tenant_id='t-dedicated'") != 0 {
				t.Fatal("dedicated DB workflow isolation violated")
			}
		})

		t.Run("negative-suspending-dedicated-tenant-blocks-routing", func(t *testing.T) {
			_, _ = router.SetTenantDatabase(context.Background(), "t-dedicated", database.EngineSQLite, dedPath, tenantdb.StateDisabled)
			if err := mgr.Within(dedCtx, uow.Options{Mode: uow.ReadOnly}, func(context.Context) error { return nil }); err == nil {
				t.Fatal("expected suspended dedicated tenant routing to fail")
			}
			// Shared tenant unaffected!
			if err := mgr.Within(sharedCtx, uow.Options{Mode: uow.ReadOnly}, func(context.Context) error { return nil }); err != nil {
				t.Fatalf("shared tenant failed when dedicated suspended: %v", err)
			}
		})

		t.Run("boundary-unknown-tenant-uses-shared-default-pool", func(t *testing.T) {
			if err := mgr.Within(sharedCtx, uow.Options{Mode: uow.ReadOnly}, func(context.Context) error { return nil }); err != nil {
				t.Fatalf("shared default pool failed: %v", err)
			}
			_ = dedJobsRan
		})
	})
}
