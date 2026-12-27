package database_test

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
	"testing/fstest"
	"time"

	dbport "github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/migration"
	"github.com/pangolin-framework/pangolin/persistence/sqlite"
	jobsdb "github.com/pangolin-framework/pangolin/platform/jobs/database"
)

func TestRegressionCronUpgrade(t *testing.T) {
	for _, fixture := range []string{"from_4960012", "initial", "backfilled", "tampered"} {
		t.Run(fixture, func(t *testing.T) {
			ctx := t.Context()
			res, err := sqlite.Open(sqlite.Config{Path: filepath.Join(t.TempDir(), "cron.db"), MaxOpen: 4})
			if err != nil {
				t.Fatal(err)
			}
			db := res.Pool()
			defer db.Close()
			source := jobsdb.CronMigrationsFor(dbport.EngineSQLite)
			old := fstest.MapFS{}
			for _, name := range []string{"4700005_jobs_cron.sql", "4800021_jobs_cron_v051.sql", "4960012_jobs_cron_control.sql"} {
				raw, err := fs.ReadFile(source, name)
				if err != nil {
					t.Fatal(err)
				}
				old[name] = &fstest.MapFile{Data: raw}
			}
			if fixture != "from_4960012" {
				file := fixture
				if file == "tampered" {
					file = "initial"
				}
				data, err := os.ReadFile("testdata/" + file + ".txt")
				if err != nil {
					t.Fatal(err)
				}
				if fixture == "tampered" {
					data = append(data, []byte("-- unexpected change\n")...)
				}
				old["4960013_jobs_cron_owner_controls.sql"] = &fstest.MapFile{Data: data}
			}
			apply := func(src fs.FS) error {
				runner, e := migration.New(db, dbport.SQLiteDialect, migration.JoinFS(map[string]fs.FS{"cron": src}), 0, 5000000)
				if e != nil {
					return e
				}
				mods := []migration.ModuleMigrations{{Module: "cron", Directory: "cron"}}
				if e = runner.Apply(ctx, mods); e != nil {
					return e
				}
				return runner.CheckModulesCompatibility(ctx, mods)
			}
			if err := apply(old); err != nil {
				t.Fatal(err)
			}
			ts := dbport.TimestampParam(dbport.SQLiteDialect, time.Now().UTC())
			if _, err := db.ExecContext(ctx, "INSERT INTO pangolin_jobs_cron_controls(schedule_name,manual_trigger_at,updated_at) VALUES ('monthly',?,?)", ts, ts); err != nil {
				t.Fatal(err)
			}
			err = apply(source)
			if fixture == "backfilled" || fixture == "tampered" {
				if !errors.Is(err, migration.ErrIncompatible) {
					t.Fatalf("%s: expected ErrIncompatible checksum rejection, got %v", fixture, err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if err = apply(source); err != nil {
				t.Fatal(err)
			}
			store, err := jobsdb.NewCronStore(db, dbport.SQLiteDialect)
			if err != nil {
				t.Fatal(err)
			}
			rows, err := store.ListPendingManualTriggers(ctx, "monthly")
			if err != nil || len(rows) != 1 || !rows[0].IsGlobal {
				t.Fatalf("pending=%v err=%v", rows, err)
			}
		})
	}
}
