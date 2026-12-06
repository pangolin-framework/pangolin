package journeys_test

import (
	"context"
	"encoding/json"
	"sync/atomic"
	"testing"
	"testing/fstest"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/vfs"

	"github.com/pangolin-framework/pangolin/modules/workflow"
	wfdb "github.com/pangolin-framework/pangolin/modules/workflow/database"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/platform/cache"
	"github.com/pangolin-framework/pangolin/platform/i18n"
	"github.com/pangolin-framework/pangolin/platform/jobs"
	jobsdb "github.com/pangolin-framework/pangolin/platform/jobs/database"
	"github.com/pangolin-framework/pangolin/platform/lock"
	"github.com/pangolin-framework/pangolin/platform/settings"
	settingsdb "github.com/pangolin-framework/pangolin/platform/settings/database"
	"github.com/pangolin-framework/pangolin/security/scope"
	"github.com/pangolin-framework/pangolin/tests/usecases/internal/ucharness"
)

type jrn9AllowAll struct{}

func (jrn9AllowAll) Authorize(context.Context, string) error { return nil }

func TestUC_JRN_09_ApprovalWorkflowI18nReminderCronAndSettings(t *testing.T) {
	env := ucharness.OpenSQLiteMemory(t, "jrn_09")
	clk := ucharness.NewClock(time.Date(2026, 6, 15, 8, 59, 0, 0, time.UTC))
	ucharness.Migrate(t, env,
		ucharness.TenancyMigration(env.Engine),
		ucharness.ScopeMigration(env.Engine),
		ucharness.SettingsMigration(env.Engine),
		ucharness.I18nMigration(env.Engine),
		ucharness.JobsMigration(env.Engine),
		ucharness.JobsCronMigration(env.Engine),
		ucharness.WorkflowMigration(env.Engine),
	)

	mgr := env.NewUOW()
	actors := ucharness.NewActors(t, env)
	actors.EnsureScope(t, scope.ScopeRef{TenantID: "t-alpha", Kind: "tenant", ID: "t-alpha"})
	svcRef := scope.PrincipalRef{ID: "wf-svc", Kind: "service"}
	actors.GrantTenant(t, "t-alpha", svcRef, 1)
	alphaCtx := actors.AsUser(t, "t-alpha", "alice")

	// 1. Settings + i18n with tenant locale zh-Hant & timezone Asia/Taipei (+8).
	setStore, _ := settingsdb.NewStore(env.DB, env.Dialect, nil)
	memCache, _ := cache.NewMemory("jrn09", "1.0.0", 64)
	setSvc, _ := settings.NewWithOptions(setStore, memCache, nil, time.Minute, settings.WithDefinitions(
		settings.Definition{Key: "approval.reminder_text", Default: json.RawMessage(`"Pending approval"`)},
	))
	_, _ = setSvc.UpdateLayer(alphaCtx, jrn9AllowAll{}, settings.LayerTenant, "approval.reminder_text", json.RawMessage(`"請審核單據"`))

	vfsB := vfs.NewBuilder()
	_ = vfsB.Mount("locales/approval", fstest.MapFS{
		"en.json":      {Data: []byte(`{"reminder":"Approval required for {{.id}} at {{.hour}}"}`)},
		"zh-Hant.json": {Data: []byte(`{"reminder":"請於 {{.hour}} 點審核 {{.id}}"}`)},
	})
	i18nMgr, err := i18n.NewManager(vfsB.Build(), "en", []string{"en", "zh-Hant"}, []i18n.Resource{
		{Name: "approval", VirtualPath: "locales/approval", DefaultLocale: "en"},
	})
	if err != nil {
		t.Fatalf("i18n.NewManager: %v", err)
	}
	tzTaipei, _ := i18n.ParseLocation("Asia/Taipei")
	localizedAlphaCtx := i18n.WithLocale(i18n.WithTimezone(alphaCtx, tzTaipei), "zh-Hant")

	// 2. Workflow waiting for approval.decision.
	wfStore, _ := wfdb.NewStore(env.DB, env.Dialect)
	wfEng, _ := workflow.NewEngine(wfStore, workflow.WithClock(clk.Now), workflow.WithUOWManager(mgr), workflow.WithLocker(lock.NewMemory(lock.WithClock(clk.Now))))
	_ = wfEng.Register(workflow.NewDefinition("approval").
		WaitForEvent("wait_mgr", "approval.decision", func(sc *workflow.StepContext) string {
			var d struct{ DocID string }
			_ = sc.DecodeData(&d)
			return d.DocID
		}).
		Next("wait_mgr", "finalize").
		Step("finalize", func(context.Context, *workflow.StepContext) error { return nil }))

	// 3. CronScheduler + Jobs reminder.
	var reminderMsg string
	var jobsProcessed atomic.Int64
	jobPol := jobs.Policy{
		Lease: 5 * time.Second, ExecutionTimeout: 2 * time.Second, CleanupTimeout: time.Second,
		PollInterval: 10 * time.Millisecond, RetryInitial: 10 * time.Millisecond, RetryMax: 50 * time.Millisecond,
		Retention: time.Hour, MaxAttempts: 2, Concurrency: 1, BatchSize: 8, MaxPending: 100,
	}
	jobReg, _ := jobs.NewRegistry(4096, jobs.Definition{
		Type: "approval.remind", Version: 1, Validate: func(json.RawMessage) error { return nil },
		Handle: func(ctx context.Context, j jobs.Job) error {
			jobsProcessed.Add(1)
			localTime := j.DueAt.In(tzTaipei)
			locCtx := i18n.WithLocale(ctx, "zh-Hant")
			reminderMsg = i18nMgr.T(locCtx, "approval", "reminder", map[string]any{"id": "DOC-9", "hour": localTime.Format("15")})
			return nil
		},
	})
	jobStore, _ := jobsdb.NewStore(env.DB, env.Dialect, jobReg, jobPol, func(context.Context, string) error { return nil })
	cronStore, _ := jobsdb.NewCronStore(env.DB, env.Dialect)
	sched, _ := jobs.NewCronScheduler(lock.NewMemory(lock.WithClock(clk.Now)), cronStore, func(_ context.Context, j jobs.Job) error {
		// Schedule with wall-clock DueAt/Deadline so jobsdb.Store.Claim picks it up immediately.
		j.DueAt = time.Now().UTC()
		j.Deadline = time.Now().UTC().Add(time.Minute)
		return mgr.Within(alphaCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
			return jobStore.Enqueue(work, j)
		})
	}, jobs.WithCronClock(clk.Now))
	_ = sched.Register(jobs.ScheduledJob{
		Name: "hourly-reminder", CronExpr: "0 * * * *", JobType: "approval.remind", SchemaVersion: 1,
		FixedOwner: scope.ScopeRef{TenantID: "t-alpha", Kind: "tenant", ID: "t-alpha"},
		Actor:      scope.PrincipalRef{ID: "alice", Kind: "user"},
		Misfire:    jobs.MisfireFireOnce,
	})

	t.Run("happy-wait-workflow-cron-localized-reminder-and-approval-completion", func(t *testing.T) {
		inst, _ := wfEng.Start(localizedAlphaCtx, "approval", map[string]string{"DocID": "DOC-9"})
		inst, _ = wfEng.StepOnce(localizedAlphaCtx, "t-alpha", inst.ID)
		if inst.Status != workflow.StatusWaiting {
			t.Fatalf("expected waiting workflow, got %+v", inst)
		}

		// Advance 1 minute to 09:00 UTC (17:00 Asia/Taipei) -> cron ticks and enqueues reminder!
		clk.Advance(time.Minute)
		if rep, err := sched.Tick(context.Background()); err != nil || rep.Dispatched != 1 {
			t.Fatalf("cron Tick = (%+v, %v)", rep, err)
		}
		jw, _ := jobs.NewWorker(jobStore, jobReg, jobPol, "jrn9-w", func(_ context.Context, j jobs.Job) (context.Context, error) {
			return actors.TryAsPrincipal(context.Background(), j.Owner.TenantID, svcRef, j.Owner)
		}, func(context.Context, jobs.Job) error { return nil }, nil)
		if ok, err := jw.Process(context.Background()); err != nil || !ok || jobsProcessed.Load() != 1 {
			t.Fatalf("jobWorker = (%v, %v) processed=%d", ok, err, jobsProcessed.Load())
		}
		if reminderMsg == "" || reminderMsg == "reminder" {
			t.Fatalf("expected localized zh-Hant reminder, got %q", reminderMsg)
		}

		// Decision event arrives -> workflow completes!
		if woken, err := wfEng.PublishEvent(localizedAlphaCtx, "approval.decision", "DOC-9", map[string]string{"ok": "yes"}); err != nil || woken != 1 {
			t.Fatalf("PublishEvent = (%d, %v)", woken, err)
		}
		inst, err = wfEng.StepOnce(localizedAlphaCtx, "t-alpha", inst.ID)
		if err == nil && inst.Status == workflow.StatusRunning {
			inst, err = wfEng.StepOnce(localizedAlphaCtx, "t-alpha", inst.ID)
		}
		if err != nil || inst.Status != workflow.StatusCompleted {
			t.Fatalf("final workflow = (%+v, %v)", inst, err)
		}

		// Observer DB inventory!
		if env.Observer.Count(t, "pangolin_workflow_instances", "id='"+inst.ID+"' AND status='completed'") != 1 {
			t.Fatal("Observer expected completed workflow")
		}
		if env.Observer.Count(t, "pangolin_jobs_jobs", "tenant_id='t-alpha' AND state='succeeded'") != 1 {
			t.Fatal("Observer expected succeeded reminder job")
		}
		if env.Observer.Count(t, "pangolin_settings_entries", "setting_key='approval.reminder_text'") != 1 {
			t.Fatal("Observer expected persisted tenant setting")
		}
	})

	t.Run("negative-other-tenant-cannot-approve-alpha-workflow", func(t *testing.T) {
		actors.EnsureScope(t, scope.ScopeRef{TenantID: "t-beta", Kind: "tenant", ID: "t-beta"})
		betaCtx := actors.AsUser(t, "t-beta", "bob")
		inst2, _ := wfEng.Start(localizedAlphaCtx, "approval", map[string]string{"DocID": "DOC-10"})
		_, _ = wfEng.StepOnce(localizedAlphaCtx, "t-alpha", inst2.ID)
		if woken, _ := wfEng.PublishEvent(betaCtx, "approval.decision", "DOC-10", nil); woken != 0 {
			t.Fatalf("beta woke alpha approval workflow: %d", woken)
		}
	})

	t.Run("boundary-invalid-iana-timezone-rejected", func(t *testing.T) {
		if _, err := i18n.ParseLocation("Mars/Olympus_Mons"); err == nil {
			t.Fatal("expected invalid IANA timezone to fail")
		}
	})
}
