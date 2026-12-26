package database_test

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"path/filepath"
	"testing"
	"time"

	dbport "github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/migration"
	"github.com/pangolin-framework/pangolin/persistence/sqlite"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/platform/jobs"
	jobsdb "github.com/pangolin-framework/pangolin/platform/jobs/database"
	"github.com/pangolin-framework/pangolin/security/scope"
)

func TestCronControlAndReplayDeadBatch(t *testing.T) {
	ctx := context.Background()
	res, err := sqlite.Open(sqlite.Config{Path: filepath.Join(t.TempDir(), "cron_admin.db"), MaxOpen: 2})
	if err != nil {
		t.Fatal(err)
	}
	defer res.Pool().Close()
	r, _ := migration.New(res.Pool(), dbport.SQLiteDialect, migration.JoinFS(map[string]fs.FS{
		"cron": jobsdb.CronMigrationsFor(dbport.EngineSQLite),
	}), 4700005, 5000000)
	if err := r.Apply(ctx, []migration.ModuleMigrations{{Module: "cron", Directory: "cron"}}); err != nil {
		t.Fatal(err)
	}
	cs, _ := jobsdb.NewCronStore(res.Pool(), dbport.SQLiteDialect)
	now := time.Date(2026, 12, 25, 2, 0, 0, 0, time.UTC)

	if err := cs.SetPaused(ctx, "", true, "ops", now); !errors.Is(err, jobs.ErrInvalid) {
		t.Fatal(err)
	}
	if err := cs.TriggerNow(ctx, "", "ops", now); !errors.Is(err, jobs.ErrInvalid) {
		t.Fatal(err)
	}
	if _, found, err := cs.GetControl(ctx, "missing"); err != nil || found {
		t.Fatalf("missing GetControl = (%v, %v)", found, err)
	}
	if err := cs.SetPaused(ctx, "nightly", true, "ops", now); err != nil {
		t.Fatal(err)
	}
	cc, found, err := cs.GetControl(ctx, "nightly")
	if err != nil || !found || !cc.Paused || cc.UpdatedBy != "ops" {
		t.Fatalf("GetControl = (%+v, %v, %v)", cc, found, err)
	}
	if err := cs.TriggerNow(ctx, "nightly", "ops2", now.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	list, err := cs.ListCronControls(ctx)
	if err != nil || len(list) != 1 || list[0].ManualTriggerAt == nil {
		t.Fatalf("ListCronControls = (%+v, %v)", list, err)
	}
	ctrl, found, err := cs.GetCronControl(ctx, "nightly")
	if err != nil || !found || !ctrl.Paused || ctrl.ManualTriggerAt == nil {
		t.Fatalf("GetCronControl = (%+v, %v, %v)", ctrl, found, err)
	}
	if fresh, err := cs.RecordManualDispatch(ctx, "nightly", "t1", now.Add(time.Minute), "manual:nightly:t1:1"); err != nil || !fresh {
		t.Fatalf("RecordManualDispatch first = (%v, %v)", fresh, err)
	}
	if fresh, err := cs.RecordManualDispatch(ctx, "nightly", "t1", now.Add(time.Minute), "manual:nightly:t1:1"); err != nil || fresh {
		t.Fatalf("RecordManualDispatch dup = (%v, %v)", fresh, err)
	}
	if consumed, err := cs.ConsumeManualTrigger(ctx, "nightly", now.Add(time.Minute)); err != nil || !consumed {
		t.Fatalf("ConsumeManualTrigger first = (%v, %v)", consumed, err)
	}
	if consumed, err := cs.ConsumeManualTrigger(ctx, "nightly", now.Add(time.Minute)); err != nil || consumed {
		t.Fatalf("ConsumeManualTrigger second = (%v, %v)", consumed, err)
	}
	// Exercise MySQL dialect upsert branch.
	myCS, _ := jobsdb.NewCronStore(res.Pool(), dbport.MySQLDialect)
	_ = myCS.SetPaused(ctx, "nightly", false, "ops", now)
	_ = myCS.TriggerNow(ctx, "nightly", "ops", now)

	// Test ReplayDeadBatch on Store.
	db, mgr, st, aCtx := setupSQLiteJobs(t, "jobs_replay_batch", 10)
	b, _ := scope.Current(aCtx)
	live := jobs.Job{
		ID: "dead-live", Type: "emails.send", Version: 1, Owner: b.Ref, Actor: b.Principal,
		Payload: json.RawMessage(`{}`), DueAt: time.Now().UTC().Add(-time.Minute), Deadline: time.Now().UTC().Add(time.Hour),
	}
	expired := live
	expired.ID = "dead-exp"
	expired.Deadline = time.Now().UTC().Add(10 * time.Millisecond)
	if err := mgr.Within(aCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(uCtx context.Context) error {
		if err := st.Enqueue(uCtx, live); err != nil {
			return err
		}
		return st.Enqueue(uCtx, expired)
	}); err != nil {
		t.Fatal(err)
	}
	_, _ = db.ExecContext(ctx, `UPDATE pangolin_jobs_jobs SET state='dead', deadline='2020-01-01T00:00:00Z' WHERE id='dead-exp'`)
	_, _ = db.ExecContext(ctx, `UPDATE pangolin_jobs_jobs SET state='dead', deadline='2099-01-01T00:00:00Z' WHERE id='dead-live'`)

	if _, err := st.ReplayDeadBatch(aCtx, nil, "tr"); !errors.Is(err, jobs.ErrInvalid) {
		t.Fatal(err)
	}
	var replayed int64
	if err := mgr.Within(aCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(uCtx context.Context) error {
		var rErr error
		replayed, rErr = st.ReplayDeadBatch(uCtx, []string{"dead-live", "dead-exp"}, "tr-batch")
		return rErr
	}); err != nil || replayed != 1 {
		t.Fatalf("ReplayDeadBatch = (%d, %v), want 1 (expired excluded)", replayed, err)
	}
	var auditCnt int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM pangolin_audit_records WHERE action='jobs.replay_batch'`).Scan(&auditCnt); err != nil || auditCnt != 1 {
		t.Fatalf("auditCnt = (%d, %v)", auditCnt, err)
	}
}

func TestCronOwnerControlsAndManualTriggerQueue(t *testing.T) {
	ctx := t.Context()
	res, err := sqlite.Open(sqlite.Config{Path: filepath.Join(t.TempDir(), "cron_owner.db"), MaxOpen: 2})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if cerr := res.Pool().Close(); cerr != nil {
			t.Errorf("db.Close: %v", cerr)
		}
	})
	r, err := migration.New(res.Pool(), dbport.SQLiteDialect, migration.JoinFS(map[string]fs.FS{
		"cron": jobsdb.CronMigrationsFor(dbport.EngineSQLite),
	}), 4700005, 5000000)
	if err != nil {
		t.Fatal(err)
	}
	if err := r.Apply(ctx, []migration.ModuleMigrations{{Module: "cron", Directory: "cron"}}); err != nil {
		t.Fatal(err)
	}
	cs, err := jobsdb.NewCronStore(res.Pool(), dbport.SQLiteDialect)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 26, 3, 0, 0, 0, time.UTC)
	t1 := scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"}
	t2 := scope.ScopeRef{TenantID: "t2", Kind: "tenant", ID: "t2"}

	// Validation errors.
	if err := cs.SetOwnerPaused(ctx, "", t1, true, "ops", now); !errors.Is(err, jobs.ErrInvalid) {
		t.Fatalf("empty sched SetOwnerPaused = %v", err)
	}
	if err := cs.SetOwnerPaused(ctx, "s", scope.ScopeRef{}, true, "ops", now); !errors.Is(err, jobs.ErrInvalid) {
		t.Fatalf("invalid owner SetOwnerPaused = %v", err)
	}
	if err := cs.TriggerOwnerNow(ctx, "", t1, "ops", now); !errors.Is(err, jobs.ErrInvalid) {
		t.Fatalf("empty sched TriggerOwnerNow = %v", err)
	}
	if _, err := cs.IsOwnerPaused(ctx, "", t1); !errors.Is(err, jobs.ErrInvalid) {
		t.Fatalf("empty sched IsOwnerPaused = %v", err)
	}
	if _, err := cs.ListOwnerCronControls(ctx, scope.ScopeRef{}); !errors.Is(err, jobs.ErrInvalid) {
		t.Fatalf("invalid owner ListOwnerCronControls = %v", err)
	}
	if _, err := cs.ListPendingManualTriggers(ctx, ""); !errors.Is(err, jobs.ErrInvalid) {
		t.Fatalf("empty sched ListPendingManualTriggers = %v", err)
	}
	if _, err := cs.ConsumeManualTriggerByID(ctx, "", now); !errors.Is(err, jobs.ErrInvalid) {
		t.Fatalf("empty id ConsumeManualTriggerByID = %v", err)
	}

	// Owner-scoped pause isolation.
	if paused, err := cs.IsOwnerPaused(ctx, "monthly", t1); err != nil || paused {
		t.Fatalf("unset IsOwnerPaused = (%v, %v)", paused, err)
	}
	if err := cs.SetOwnerPaused(ctx, "monthly", t1, true, "ops1", now); err != nil {
		t.Fatal(err)
	}
	if paused, err := cs.IsOwnerPaused(ctx, "monthly", t1); err != nil || !paused {
		t.Fatalf("t1 IsOwnerPaused = (%v, %v), want true", paused, err)
	}
	if paused, err := cs.IsOwnerPaused(ctx, "monthly", t2); err != nil || paused {
		t.Fatalf("t2 IsOwnerPaused = (%v, %v), want false", paused, err)
	}

	// TriggerOwnerNow queues two distinct requests without unpausing t1.
	if err := cs.TriggerOwnerNow(ctx, "monthly", t1, "ops1", now); err != nil {
		t.Fatal(err)
	}
	if err := cs.TriggerOwnerNow(ctx, "monthly", t1, "ops1", now.Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	if paused, err := cs.IsOwnerPaused(ctx, "monthly", t1); err != nil || !paused {
		t.Fatalf("TriggerOwnerNow must preserve t1 paused state: (%v, %v)", paused, err)
	}
	t1Ctrls, err := cs.ListOwnerCronControls(ctx, t1)
	if err != nil || len(t1Ctrls) != 1 || !t1Ctrls[0].Paused || t1Ctrls[0].ManualTriggerAt == nil {
		t.Fatalf("t1 ListOwnerCronControls = (%+v, %v)", t1Ctrls, err)
	}
	t2Ctrls, err := cs.ListOwnerCronControls(ctx, t2)
	if err != nil || len(t2Ctrls) != 0 {
		t.Fatalf("t2 ListOwnerCronControls = (%+v, %v), want empty", t2Ctrls, err)
	}
	pending, err := cs.ListPendingManualTriggers(ctx, "monthly")
	if err != nil || len(pending) != 2 || pending[0].IsGlobal || pending[0].Owner != t1 || pending[1].Owner != t1 {
		t.Fatalf("ListPendingManualTriggers = (%+v, %v)", pending, err)
	}
	// Consume first trigger; idempotent second consume returns false.
	if ok, err := cs.ConsumeManualTriggerByID(ctx, pending[0].ID, now.Add(2*time.Second)); err != nil || !ok {
		t.Fatalf("ConsumeManualTriggerByID first = (%v, %v)", ok, err)
	}
	if ok, err := cs.ConsumeManualTriggerByID(ctx, pending[0].ID, now.Add(2*time.Second)); err != nil || ok {
		t.Fatalf("ConsumeManualTriggerByID dup = (%v, %v)", ok, err)
	}
	if ok, err := cs.ConsumeManualTriggerByID(ctx, pending[1].ID, now.Add(2*time.Second)); err != nil || !ok {
		t.Fatalf("ConsumeManualTriggerByID second = (%v, %v)", ok, err)
	}

	// Global TriggerNow queues global trigger and ConsumeManualTriggerByID clears manual_trigger_at when last global consumed.
	if err := cs.TriggerNow(ctx, "global-job", "host", now); err != nil {
		t.Fatal(err)
	}
	if err := cs.TriggerNow(ctx, "global-job", "host", now.Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	gp, err := cs.ListPendingManualTriggers(ctx, "global-job")
	if err != nil || len(gp) != 2 || !gp[0].IsGlobal || !gp[1].IsGlobal {
		t.Fatalf("global ListPendingManualTriggers = (%+v, %v)", gp, err)
	}
	if ok, err := cs.ConsumeManualTriggerByID(ctx, gp[0].ID, now.Add(2*time.Second)); err != nil || !ok {
		t.Fatalf("consume global 1 = (%v, %v)", ok, err)
	}
	ccMid, found, err := cs.GetControl(ctx, "global-job")
	if err != nil || !found || ccMid.ManualTriggerAt == nil {
		t.Fatalf("manual_trigger_at must remain while 1 global trigger pending: (%+v, %v, %v)", ccMid, found, err)
	}
	if ok, err := cs.ConsumeManualTriggerByID(ctx, gp[1].ID, now.Add(2*time.Second)); err != nil || !ok {
		t.Fatalf("consume global 2 = (%v, %v)", ok, err)
	}
	ccDone, found, err := cs.GetControl(ctx, "global-job")
	if err != nil || !found || ccDone.ManualTriggerAt != nil {
		t.Fatalf("manual_trigger_at must clear when all global triggers consumed: (%+v, %v, %v)", ccDone, found, err)
	}

	// Out-of-order consumption: global trigger #2 (T+1s) consumed BEFORE #1 (T)
	// must still clear cron_controls.manual_trigger_at once rem == 0.
	if err := cs.TriggerNow(ctx, "ooo-job", "host", now); err != nil {
		t.Fatal(err)
	}
	if err := cs.TriggerNow(ctx, "ooo-job", "host", now.Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	ooo, err := cs.ListPendingManualTriggers(ctx, "ooo-job")
	if err != nil || len(ooo) != 2 {
		t.Fatalf("ooo ListPendingManualTriggers = (%+v, %v)", ooo, err)
	}
	if ok, err := cs.ConsumeManualTriggerByID(ctx, ooo[1].ID, now.Add(2*time.Second)); err != nil || !ok {
		t.Fatalf("consume ooo newer = (%v, %v)", ok, err)
	}
	if ok, err := cs.ConsumeManualTriggerByID(ctx, ooo[0].ID, now.Add(3*time.Second)); err != nil || !ok {
		t.Fatalf("consume ooo older = (%v, %v)", ok, err)
	}
	ccOOO, found, err := cs.GetControl(ctx, "ooo-job")
	if err != nil || !found || ccOOO.ManualTriggerAt != nil {
		t.Fatalf("manual_trigger_at left stale after out-of-order consume: (%+v, %v, %v)", ccOOO, found, err)
	}

	// Exercise MySQL SQL formatting branches for SetOwnerPaused & TriggerOwnerNow (errors ignored because SQLite rejects MySQL syntax).
	myCS, err := jobsdb.NewCronStore(res.Pool(), dbport.MySQLDialect)
	if err != nil {
		t.Fatal(err)
	}
	if err := myCS.SetOwnerPaused(ctx, "monthly", t1, false, "ops", now); err == nil {
		t.Fatal("expected SQLite to reject MySQL ON DUPLICATE KEY syntax in SetOwnerPaused")
	}
	if err := myCS.TriggerOwnerNow(ctx, "monthly", t1, "ops", now); err == nil {
		t.Fatal("expected SQLite to reject MySQL ON DUPLICATE KEY syntax in TriggerOwnerNow")
	}

	// Corrupt row values exercise ParseBool/ParseTimestamp error paths cleanly.
	if _, err := res.Pool().ExecContext(ctx, `UPDATE pangolin_jobs_cron_owner_controls SET paused = 3.14 WHERE schedule_name = 'monthly'`); err != nil {
		t.Fatal(err)
	}
	if _, err := cs.IsOwnerPaused(ctx, "monthly", t1); err == nil {
		t.Fatal("expected ParseBool error on IsOwnerPaused")
	}
	if _, err := res.Pool().ExecContext(ctx, `INSERT INTO pangolin_jobs_cron_manual_triggers (id, schedule_name, is_global, tenant_id, scope_kind, scope_id, requested_by, requested_at, consumed_at) VALUES ('bad-bool','bad-trig',3.14,'t1','tenant','t1','ops','2026-12-26T00:00:00Z',NULL)`); err != nil {
		t.Fatal(err)
	}
	if _, err := cs.ListPendingManualTriggers(ctx, "bad-trig"); err == nil {
		t.Fatal("expected ParseBool error on ListPendingManualTriggers")
	}
	if _, err := res.Pool().ExecContext(ctx, `UPDATE pangolin_jobs_cron_manual_triggers SET is_global = 1, requested_at = 'bad-ts' WHERE id = 'bad-bool'`); err != nil {
		t.Fatal(err)
	}
	if _, err := cs.ListPendingManualTriggers(ctx, "bad-trig"); err == nil {
		t.Fatal("expected ParseTimestamp error on ListPendingManualTriggers")
	}
	if _, err := cs.ConsumeManualTriggerByID(ctx, "bad-bool", now); err == nil {
		t.Fatal("expected ParseTimestamp error on ConsumeManualTriggerByID")
	}

	// Missing tables / closed DB exercise query & exec error branches.
	if _, err := res.Pool().ExecContext(ctx, `DROP TABLE pangolin_jobs_cron_manual_triggers`); err != nil {
		t.Fatal(err)
	}
	if err := cs.TriggerNow(ctx, "dropped", "ops", now); err == nil {
		t.Fatal("expected TriggerNow insert error when manual_triggers dropped")
	}
	if err := cs.TriggerOwnerNow(ctx, "dropped", t1, "ops", now); err == nil {
		t.Fatal("expected TriggerOwnerNow insert error when manual_triggers dropped")
	}
	if _, err := cs.ListOwnerCronControls(ctx, t1); err == nil {
		t.Fatal("expected ListOwnerCronControls error when manual_triggers dropped")
	}
	if _, err := cs.ListPendingManualTriggers(ctx, "monthly"); err == nil {
		t.Fatal("expected ListPendingManualTriggers error when manual_triggers dropped")
	}
	if _, err := cs.ConsumeManualTriggerByID(ctx, "id", now); err == nil {
		t.Fatal("expected ConsumeManualTriggerByID error when manual_triggers dropped")
	}
	if _, err := cs.ConsumeManualTrigger(ctx, "monthly", now); err == nil {
		t.Fatal("expected ConsumeManualTrigger error when manual_triggers dropped")
	}
	if err := res.Pool().Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := cs.IsOwnerPaused(ctx, "monthly", t1); err == nil {
		t.Fatal("expected IsOwnerPaused error on closed DB")
	}
}
