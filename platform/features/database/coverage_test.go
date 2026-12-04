package database_test

import (
	"context"
	"errors"
	"io/fs"
	"path/filepath"
	"testing"
	"time"

	dbport "github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/sqlite"
	"github.com/pangolin-framework/pangolin/platform/features"
	featdb "github.com/pangolin-framework/pangolin/platform/features/database"
)

func TestSQLiteEditionsStoreCoverageEdges(t *testing.T) {
	for _, eng := range []dbport.Engine{dbport.EnginePostgres, dbport.EngineMySQL, dbport.EngineSQLite} {
		if entries, err := fs.ReadDir(featdb.MigrationsFor(eng), "."); err != nil || len(entries) != 1 {
			t.Fatalf("migrations for %s: %v %v", eng, entries, err)
		}
	}

	res, _ := sqlite.Open(sqlite.Config{Path: filepath.Join(t.TempDir(), "closed.db"), MaxOpen: 1})
	st, _ := featdb.NewStore(res.Pool(), res.Dialect())
	st.Clock = func() time.Time { return time.Date(2026, 12, 4, 0, 0, 0, 0, time.UTC) }
	ctx := context.Background()

	// Validation errors.
	if err := st.UpsertEdition(ctx, features.Edition{}); !errors.Is(err, features.ErrInvalid) {
		t.Fatal(err)
	}
	if _, _, err := st.GetEdition(ctx, ""); !errors.Is(err, features.ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := st.ListEditions(nil); !errors.Is(err, features.ErrInvalid) {
		t.Fatal(err)
	}
	if err := st.DeleteEdition(ctx, ""); !errors.Is(err, features.ErrInvalid) {
		t.Fatal(err)
	}
	if err := st.AssignTenantEdition(ctx, "", "e"); !errors.Is(err, features.ErrInvalid) {
		t.Fatal(err)
	}
	if _, _, err := st.GetTenantEdition(ctx, ""); !errors.Is(err, features.ErrInvalid) {
		t.Fatal(err)
	}
	if err := st.SetTenantOverride(ctx, "", "f", "v"); !errors.Is(err, features.ErrInvalid) {
		t.Fatal(err)
	}
	if err := st.DeleteTenantOverride(ctx, "", "f"); !errors.Is(err, features.ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := st.ListTenantOverrides(ctx, ""); !errors.Is(err, features.ErrInvalid) {
		t.Fatal(err)
	}

	// Closed DB errors.
	_ = res.Pool().Close()
	if err := st.UpsertEdition(ctx, features.Edition{ID: "1", Code: "c"}); err == nil {
		t.Fatal("expected closed DB error")
	}
	if _, _, err := st.GetEdition(ctx, "1"); err == nil {
		t.Fatal("expected closed DB error")
	}
	if _, err := st.ListEditions(ctx); err == nil {
		t.Fatal("expected closed DB error")
	}
	if err := st.DeleteEdition(ctx, "1"); err == nil {
		t.Fatal("expected closed DB error")
	}
	if err := st.AssignTenantEdition(ctx, "t1", "1"); err == nil {
		t.Fatal("expected closed DB error")
	}
	if _, _, err := st.GetTenantEdition(ctx, "t1"); err == nil {
		t.Fatal("expected closed DB error")
	}
	if err := st.SetTenantOverride(ctx, "t1", "f", "v"); err == nil {
		t.Fatal("expected closed DB error")
	}
	if err := st.DeleteTenantOverride(ctx, "t1", "f"); err == nil {
		t.Fatal("expected closed DB error")
	}
	if _, err := st.ListTenantOverrides(ctx, "t1"); err == nil {
		t.Fatal("expected closed DB error")
	}

	// Exercise MySQL dialect upsert SQL branches.
	res2, _ := sqlite.Open(sqlite.Config{Path: filepath.Join(t.TempDir(), "mysql_branch.db"), MaxOpen: 2})
	defer res2.Pool().Close()
	_, _ = res2.Pool().ExecContext(ctx, "CREATE TABLE pangolin_features_editions (id TEXT PRIMARY KEY, code TEXT, display_name TEXT, description TEXT, updated_at TEXT); INSERT INTO pangolin_features_editions VALUES ('e1','c','d','', '2026-12-04T00:00:00Z');")
	_, _ = res2.Pool().ExecContext(ctx, "CREATE TABLE pangolin_features_edition_features (edition_id TEXT, feature_name TEXT, feature_value TEXT);")
	mysqlSt, _ := featdb.NewStore(res2.Pool(), dbport.Dialect{Engine: dbport.EngineMySQL})
	_ = mysqlSt.UpsertEdition(ctx, features.Edition{ID: "e1", Code: "c", Features: map[string]string{"a": "b"}})
	_ = mysqlSt.AssignTenantEdition(ctx, "t1", "e1")
	_ = mysqlSt.SetTenantOverride(ctx, "t1", "a", "b")

	// Drop edition_features table to exercise loadEditionFeatures & DeleteEdition inner error paths.
	_, _ = res2.Pool().ExecContext(ctx, "DROP TABLE pangolin_features_edition_features;")
	sqliteSt2, _ := featdb.NewStore(res2.Pool(), res2.Dialect())
	if _, _, err := sqliteSt2.GetEdition(ctx, "e1"); err == nil {
		t.Fatal("expected loadEditionFeatures error on GetEdition")
	}
	if _, err := sqliteSt2.ListEditions(ctx); err == nil {
		t.Fatal("expected loadEditionFeatures error on ListEditions")
	}
	if err := sqliteSt2.DeleteEdition(ctx, "e1"); err == nil {
		t.Fatal("expected DeleteEdition error when tenant_editions/edition_features missing")
	}
}
