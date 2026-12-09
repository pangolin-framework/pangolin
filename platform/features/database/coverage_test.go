package database_test

import (
	"context"
	"errors"
	"io/fs"
	"path/filepath"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/clock"
	dbport "github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/sqlite"
	"github.com/pangolin-framework/pangolin/platform/features"
	featdb "github.com/pangolin-framework/pangolin/platform/features/database"
)

func TestSQLiteEditionsStoreCoverageEdges(t *testing.T) {
	for _, eng := range []dbport.Engine{dbport.EnginePostgres, dbport.EngineMySQL, dbport.EngineSQLite} {
		if entries, err := fs.ReadDir(featdb.MigrationsFor(eng), "."); err != nil || len(entries) != 2 {
			t.Fatalf("migrations for %s: %v %v", eng, entries, err)
		}
	}

	res, _ := sqlite.Open(sqlite.Config{Path: filepath.Join(t.TempDir(), "closed.db"), MaxOpen: 1})
	st, _ := featdb.NewStore(res.Pool(), res.Dialect())
	st.Clock = clock.NewFake(time.Date(2026, 12, 4, 0, 0, 0, 0, time.UTC))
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

	// Exercise MySQL dialect upsert SQL branches (both UPDATE existing and INSERT new, plus secondary unique `code` collision rejection).
	res2, _ := sqlite.Open(sqlite.Config{Path: filepath.Join(t.TempDir(), "mysql_branch.db"), MaxOpen: 2})
	defer res2.Pool().Close()
	_, _ = res2.Pool().ExecContext(ctx, "CREATE TABLE pangolin_features_editions (id TEXT PRIMARY KEY, code TEXT NOT NULL UNIQUE, display_name TEXT, description TEXT, updated_at TEXT); INSERT INTO pangolin_features_editions VALUES ('e1','c','d','', '2026-12-04T00:00:00Z');")
	_, _ = res2.Pool().ExecContext(ctx, "CREATE TABLE pangolin_features_edition_features (edition_id TEXT, feature_name TEXT, feature_value TEXT);")
	_, _ = res2.Pool().ExecContext(ctx, "CREATE TABLE pangolin_features_tenant_editions (tenant_id TEXT PRIMARY KEY, edition_id TEXT, assigned_at TEXT);")
	_, _ = res2.Pool().ExecContext(ctx, "CREATE TABLE pangolin_features_tenant_overrides (tenant_id TEXT, feature_name TEXT, feature_value TEXT, updated_at TEXT, PRIMARY KEY (tenant_id, feature_name));")
	mysqlSt, _ := featdb.NewStore(res2.Pool(), dbport.Dialect{Engine: dbport.EngineMySQL})
	// Update existing e1
	if err := mysqlSt.UpsertEdition(ctx, features.Edition{ID: " e1 ", Code: " c ", DisplayName: "Updated", Features: map[string]string{"a": "b"}}); err != nil {
		t.Fatalf("mysql update existing failed: %v", err)
	}
	// Insert brand new e2
	if err := mysqlSt.UpsertEdition(ctx, features.Edition{ID: "e2", Code: "c2", DisplayName: "Second", Features: map[string]string{"a": "x"}}); err != nil {
		t.Fatalf("mysql insert new failed: %v", err)
	}
	// Secondary unique `code` collision must fail with ErrInvalid and NOT corrupt e1!
	if err := mysqlSt.UpsertEdition(ctx, features.Edition{ID: "e3", Code: "c", DisplayName: "Hijack", Features: map[string]string{"a": "evil"}}); !errors.Is(err, features.ErrInvalid) {
		t.Fatalf("expected ErrInvalid on mysql code collision, got %v", err)
	}
	if ed1, ok, err := mysqlSt.GetEdition(ctx, "e1"); err != nil || !ok || ed1.DisplayName != "Updated" || ed1.Features["a"] != "b" {
		t.Fatalf("e1 was corrupted after code collision: %+v ok=%v err=%v", ed1, ok, err)
	}
	// Exercise MySQL AssignTenantEdition / SetTenantOverride branches (SQLite will reject ON DUPLICATE KEY syntax, which exercises the error path cleanly).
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
