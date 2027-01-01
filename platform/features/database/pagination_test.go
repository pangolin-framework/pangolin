package database_test

import (
	"context"
	"errors"
	"io/fs"
	"path/filepath"
	"testing"

	"github.com/pangolin-framework/pangolin/persistence/migration"
	"github.com/pangolin-framework/pangolin/persistence/sqlite"
	"github.com/pangolin-framework/pangolin/platform/features"
	featdb "github.com/pangolin-framework/pangolin/platform/features/database"
)

func TestSQLiteEditionsStoreListEditionsPage(t *testing.T) {
	ctx := context.Background()
	res, err := sqlite.Open(sqlite.Config{Path: filepath.Join(t.TempDir(), "edpg.db"), MaxOpen: 2})
	if err != nil {
		t.Fatal(err)
	}
	defer res.Pool().Close()
	d := res.Dialect()
	runner, err := migration.New(res.Pool(), d, migration.JoinFS(map[string]fs.FS{
		"features": featdb.MigrationsFor(d.Engine),
	}), 4700002, 5000000)
	if err != nil {
		t.Fatal(err)
	}
	if err := runner.Apply(ctx, []migration.ModuleMigrations{{Module: "features", Directory: "features"}}); err != nil {
		t.Fatal(err)
	}
	store, err := featdb.NewStore(res.Pool(), d)
	if err != nil {
		t.Fatal(err)
	}

	// Empty page & invalid queries.
	if got, tot, err := store.ListEditionsPage(ctx, features.EditionPageQuery{Limit: 10}); err != nil || tot != 0 || len(got) != 0 {
		t.Fatalf("empty page: %+v tot=%d err=%v", got, tot, err)
	}
	for _, q := range []features.EditionPageQuery{
		{Limit: 0},
		{Limit: 1, Offset: -1},
	} {
		if _, _, err := store.ListEditionsPage(ctx, q); !errors.Is(err, features.ErrInvalid) {
			t.Fatalf("invalid query %+v: got %v", q, err)
		}
	}

	for _, ed := range []features.Edition{
		{ID: "ed-1", Code: "alpha", DisplayName: "Alpha", Features: map[string]string{"max": "10", "export": "false"}},
		{ID: "ed-2", Code: "beta", DisplayName: "Beta", Features: map[string]string{"max": "50"}},
		{ID: "ed-3", Code: "gamma", DisplayName: "Gamma", Features: map[string]string{"max": "500", "export": "true"}},
	} {
		if err := store.UpsertEdition(ctx, ed); err != nil {
			t.Fatal(err)
		}
	}

	p1, tot, err := store.ListEditionsPage(ctx, features.EditionPageQuery{Limit: 2})
	if err != nil || tot != 3 || len(p1) != 2 || p1[0].ID != "ed-1" || p1[0].Features["max"] != "10" || p1[1].Features["max"] != "50" {
		t.Fatalf("p1: %+v tot=%d err=%v", p1, tot, err)
	}
	p2, tot, err := store.ListEditionsPage(ctx, features.EditionPageQuery{
		Limit: 2, After: &features.EditionCursor{Code: p1[1].Code, ID: p1[1].ID},
	})
	if err != nil || tot != 3 || len(p2) != 1 || p2[0].ID != "ed-3" || p2[0].Features["export"] != "true" {
		t.Fatalf("p2: %+v tot=%d err=%v", p2, tot, err)
	}
	pOff, tot, err := store.ListEditionsPage(ctx, features.EditionPageQuery{Limit: 2, Offset: 1})
	if err != nil || tot != 3 || len(pOff) != 2 || pOff[0].ID != "ed-2" || pOff[1].ID != "ed-3" {
		t.Fatalf("pOff: %+v tot=%d err=%v", pOff, tot, err)
	}
	// Error paths: cancelled context, missing edition_features table, and missing editions table.
	cancelCtx, cancel := context.WithCancel(ctx)
	cancel()
	if _, _, err := store.ListEditionsPage(cancelCtx, features.EditionPageQuery{Limit: 2}); err == nil {
		t.Fatal("expected error for cancelled context")
	}
	if _, err := res.Pool().ExecContext(ctx, "DROP TABLE "+d.Table("pangolin_features", "edition_features")); err != nil {
		t.Fatal(err)
	}
	if _, _, err := store.ListEditionsPage(ctx, features.EditionPageQuery{Limit: 2}); err == nil {
		t.Fatal("expected error when edition_features table is missing")
	}
	if _, err := res.Pool().ExecContext(ctx, "DROP TABLE "+d.Table("pangolin_features", "editions")); err != nil {
		t.Fatal(err)
	}
	if _, _, err := store.ListEditionsPage(ctx, features.EditionPageQuery{Limit: 2}); err == nil {
		t.Fatal("expected error when editions table is missing")
	}
	// Trigger rows.Scan error paths cleanly via nullable test tables.
	resScan, err := sqlite.Open(sqlite.Config{Path: filepath.Join(t.TempDir(), "edscan.db"), MaxOpen: 1})
	if err != nil {
		t.Fatal(err)
	}
	defer resScan.Pool().Close()
	_, _ = resScan.Pool().ExecContext(ctx, "CREATE TABLE pangolin_features_editions (id TEXT, code TEXT, display_name TEXT, description TEXT, updated_at TEXT); INSERT INTO pangolin_features_editions VALUES ('e1','c1','n1','','2027-01-01T00:00:00Z');")
	_, _ = resScan.Pool().ExecContext(ctx, "CREATE TABLE pangolin_features_edition_features (edition_id TEXT, feature_name TEXT, feature_value TEXT); INSERT INTO pangolin_features_edition_features VALUES ('e1', NULL, 'v');")
	scanSt, _ := featdb.NewStore(resScan.Pool(), resScan.Dialect())
	if _, _, err := scanSt.ListEditionsPage(ctx, features.EditionPageQuery{Limit: 2}); err == nil {
		t.Fatal("expected scan error for NULL feature_name")
	}
	_, _ = resScan.Pool().ExecContext(ctx, "DELETE FROM pangolin_features_editions; INSERT INTO pangolin_features_editions VALUES (NULL,'c1','n1','','2027-01-01T00:00:00Z');")
	if _, _, err := scanSt.ListEditionsPage(ctx, features.EditionPageQuery{Limit: 2}); err == nil {
		t.Fatal("expected scan error for NULL edition id")
	}
}
