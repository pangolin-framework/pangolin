package database_test

import (
	"context"
	"errors"
	"io/fs"
	"path/filepath"
	"testing"

	dbport "github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/migration"
	"github.com/pangolin-framework/pangolin/persistence/sqlite"
	"github.com/pangolin-framework/pangolin/platform/features"
	featdb "github.com/pangolin-framework/pangolin/platform/features/database"
)

func TestSQLiteEditionsStore(t *testing.T) {
	if _, err := featdb.NewStore(nil, dbport.Dialect{Engine: dbport.EngineSQLite}); !errors.Is(err, features.ErrInvalid) {
		t.Fatalf("expected ErrInvalid for nil db, got %v", err)
	}
	res, err := sqlite.Open(sqlite.Config{
		Path:    filepath.Join(t.TempDir(), "editions.db"),
		MaxOpen: 2,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer res.Pool().Close()

	dialect := res.Dialect()
	runner, err := migration.New(res.Pool(), dialect, migration.JoinFS(map[string]fs.FS{
		"features": featdb.MigrationsFor(dialect.Engine),
	}), 4700002, 5000000)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if err := runner.Apply(ctx, []migration.ModuleMigrations{{Module: "features", Directory: "features"}}); err != nil {
		t.Fatal(err)
	}

	store, err := featdb.NewStore(res.Pool(), dialect)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.UpsertEdition(ctx, features.Edition{
		ID: "ed-pro", Code: "pro", DisplayName: "Pro", Description: "Pro tier",
		Features: map[string]string{"storage.max_mb": "500", "storage.export": "true"},
	}); err != nil {
		t.Fatal(err)
	}
	ed, found, err := store.GetEdition(ctx, "ed-pro")
	if err != nil || !found || ed.Features["storage.max_mb"] != "500" {
		t.Fatalf("GetEdition failed: %+v found=%v err=%v", ed, found, err)
	}
	list, err := store.ListEditions(ctx)
	if err != nil || len(list) != 1 {
		t.Fatalf("ListEditions failed: %+v err=%v", list, err)
	}

	if err := store.AssignTenantEdition(ctx, "t1", "missing"); !errors.Is(err, features.ErrNotFound) {
		t.Fatalf("expected ErrNotFound, got %v", err)
	}
	if err := store.AssignTenantEdition(ctx, "t1", "ed-pro"); err != nil {
		t.Fatal(err)
	}
	edID, has, err := store.GetTenantEdition(ctx, "t1")
	if err != nil || !has || edID != "ed-pro" {
		t.Fatalf("GetTenantEdition: %q %v %v", edID, has, err)
	}
	if err := store.SetTenantOverride(ctx, "t1", "storage.max_mb", "1000"); err != nil {
		t.Fatal(err)
	}
	ov, err := store.ListTenantOverrides(ctx, "t1")
	if err != nil || ov["storage.max_mb"] != "1000" {
		t.Fatalf("ListTenantOverrides: %+v err=%v", ov, err)
	}
	if err := store.DeleteTenantOverride(ctx, "t1", "storage.max_mb"); err != nil {
		t.Fatal(err)
	}
	if err := store.DeleteEdition(ctx, "ed-pro"); err != nil {
		t.Fatal(err)
	}
	if _, found, _ := store.GetEdition(ctx, "ed-pro"); found {
		t.Fatal("edition should be deleted")
	}
}

func TestSQLiteEditionsCodeCollisionTrimmingAndConcurrency(t *testing.T) {
	res, err := sqlite.Open(sqlite.Config{
		Path:    filepath.Join(t.TempDir(), "editions_conc.db"),
		MaxOpen: 4,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer res.Pool().Close()

	dialect := res.Dialect()
	runner, err := migration.New(res.Pool(), dialect, migration.JoinFS(map[string]fs.FS{
		"features": featdb.MigrationsFor(dialect.Engine),
	}), 4700002, 5000000)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if err := runner.Apply(ctx, []migration.ModuleMigrations{{Module: "features", Directory: "features"}}); err != nil {
		t.Fatal(err)
	}
	store, err := featdb.NewStore(res.Pool(), dialect)
	if err != nil {
		t.Fatal(err)
	}

	// Trimmed IDs work identically across write/read/assign/override/delete.
	if err := store.UpsertEdition(ctx, features.Edition{
		ID: "  ed-1  ", Code: "  starter  ", DisplayName: "Starter",
		Features: map[string]string{"f1": "v1", "f2": "v2"},
	}); err != nil {
		t.Fatal(err)
	}
	if err := store.UpsertEdition(ctx, features.Edition{
		ID: "ed-2", Code: "starter", DisplayName: "Collision",
	}); !errors.Is(err, features.ErrInvalid) {
		t.Fatalf("expected ErrInvalid on duplicate code, got %v", err)
	}
	ed, found, err := store.GetEdition(ctx, "ed-1")
	if err != nil || !found || ed.ID != "ed-1" || ed.Code != "starter" || len(ed.Features) != 2 {
		t.Fatalf("unexpected GetEdition: %+v found=%v err=%v", ed, found, err)
	}
	if err := store.AssignTenantEdition(ctx, " t1 ", " ed-1 "); err != nil {
		t.Fatal(err)
	}
	if gotID, ok, err := store.GetTenantEdition(ctx, "t1"); err != nil || !ok || gotID != "ed-1" {
		t.Fatalf("trimmed GetTenantEdition: %q %v %v", gotID, ok, err)
	}

	// Barrier concurrency: concurrent UpsertEdition + GetEdition + ListEditions never observe torn feature sets.
	start := make(chan struct{})
	errCh := make(chan error, 8)
	for i := 0; i < 4; i++ {
		go func(idx int) {
			<-start
			for j := 0; j < 10; j++ {
				if idx%2 == 0 {
					_ = store.UpsertEdition(ctx, features.Edition{
						ID: "ed-1", Code: "starter", DisplayName: "Starter",
						Features: map[string]string{"f1": "v1", "f2": "v2"},
					})
				} else {
					e, ok, err := store.GetEdition(ctx, "ed-1")
					if err != nil {
						errCh <- err
						return
					}
					if ok && len(e.Features) != 2 {
						errCh <- errors.New("torn edition features snapshot")
						return
					}
					list, err := store.ListEditions(ctx)
					if err != nil {
						errCh <- err
						return
					}
					for _, item := range list {
						if item.ID == "ed-1" && len(item.Features) != 2 {
							errCh <- errors.New("torn list editions features snapshot")
							return
						}
					}
				}
			}
			errCh <- nil
		}(i)
	}
	close(start)
	for i := 0; i < 4; i++ {
		if err := <-errCh; err != nil {
			t.Fatal(err)
		}
	}
}
