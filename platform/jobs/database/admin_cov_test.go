package database_test

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	dbport "github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/sqlite"
	"github.com/pangolin-framework/pangolin/platform/jobs"
	jobsdb "github.com/pangolin-framework/pangolin/platform/jobs/database"
	"github.com/pangolin-framework/pangolin/security/scope"
)

func TestJobsAdminErrorBranches(t *testing.T) {
	ctx := context.Background()
	db, _, st, aCtx := setupSQLiteJobs(t, "jobs_admin_err", 10)
	if _, err := st.ReplayDeadBatch(ctx, []string{"j1"}, "tr"); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("unbound ReplayDeadBatch = %v", err)
	}
	if _, err := st.ReplayDeadBatch(aCtx, []string{"j1"}, "tr"); err == nil {
		t.Fatal("outside UOW ReplayDeadBatch must fail")
	}
	_ = db.Close()
	res, err := sqlite.Open(sqlite.Config{Path: filepath.Join(t.TempDir(), "closed_cron.db"), MaxOpen: 1})
	if err != nil {
		t.Fatal(err)
	}
	cs, _ := jobsdb.NewCronStore(res.Pool(), dbport.SQLiteDialect)
	_ = res.Pool().Close()
	if _, _, err := cs.GetControl(ctx, "x"); err == nil {
		t.Fatal("expected error on closed DB")
	}
	if _, err := cs.ListCronControls(ctx); err == nil {
		t.Fatal("expected error on closed DB")
	}
	if err := cs.SetPaused(ctx, "x", true, "ops", time.Now().UTC()); err == nil {
		t.Fatal("expected error on closed DB")
	}
	_ = jobs.ErrInvalid
}
