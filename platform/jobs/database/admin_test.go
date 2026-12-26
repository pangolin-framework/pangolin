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
