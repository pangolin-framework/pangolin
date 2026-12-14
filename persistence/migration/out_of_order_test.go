package migration_test

import (
	"context"
	"database/sql"
	"errors"
	"io/fs"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/migration"
	_ "modernc.org/sqlite"
)

func openSQLiteFile(t *testing.T, name string) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", filepath.Join(t.TempDir(), name)+"?_pragma=busy_timeout(5000)")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func sqliteTableExists(t *testing.T, db *sql.DB, name string) bool {
	t.Helper()
	var n int
	if err := db.QueryRow("SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name=?", name).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n > 0
}

// TestOutOfOrderUpgradeAndRequiredSetCompatibility reproduces a deployed
// database that already holds a product migration (500) above a framework
// release, then upgrades the framework with a lower version (200).
func TestOutOfOrderUpgradeAndRequiredSetCompatibility(t *testing.T) {
	ctx := context.Background()
	db := openSQLiteFile(t, "upgrade.db")

	fwV1 := fstest.MapFS{"100_fw_base.sql": {Data: []byte("-- +goose Up\nCREATE TABLE fw_base (id TEXT PRIMARY KEY);\n")}}
	prod := fstest.MapFS{"500_prod.sql": {Data: []byte("-- +goose Up\nCREATE TABLE prod_items (id TEXT PRIMARY KEY);\n")}}
	modules := []migration.ModuleMigrations{
		{Module: "fw", Directory: "fw"},
		{Module: "prod", DependsOn: []string{"fw"}, Directory: "prod"},
	}
	v1, err := migration.New(db, database.SQLiteDialect, migration.JoinFS(map[string]fs.FS{"fw": fwV1, "prod": prod}), 100, 1000)
	if err != nil {
		t.Fatal(err)
	}
	if err := v1.Apply(ctx, modules); err != nil {
		t.Fatalf("initial apply: %v", err)
	}

	fwV2 := fstest.MapFS{
		"100_fw_base.sql":  fwV1["100_fw_base.sql"],
		"200_fw_added.sql": {Data: []byte("-- +goose Up\nCREATE TABLE fw_added (id TEXT PRIMARY KEY);\n")},
	}
	v2Source := migration.JoinFS(map[string]fs.FS{"fw": fwV2, "prod": prod})

	// Strict ordering rejects the lower framework version before any DDL.
	strict, err := migration.New(db, database.SQLiteDialect, v2Source, 100, 1000, migration.WithAllowOutOfOrder(false))
	if err != nil {
		t.Fatal(err)
	}
	if err := strict.Apply(ctx, modules); err == nil {
		t.Fatal("strict runner applied an out-of-order migration")
	}
	if sqliteTableExists(t, db, "fw_added") {
		t.Fatal("strict runner executed out-of-order DDL")
	}

	// The highest applied version alone (500) looks compatible: the old
	// false positive. The required-set check reports the gap.
	rangeOnly, err := migration.New(db, database.SQLiteDialect, v2Source, 100, 1000)
	if err != nil {
		t.Fatal(err)
	}
	if err := rangeOnly.CheckCompatibility(ctx); err != nil {
		t.Fatalf("range-only check: %v", err)
	}
	if err := rangeOnly.CheckModulesCompatibility(ctx, modules); !errors.Is(err, migration.ErrIncompatible) || !strings.Contains(err.Error(), "200") {
		t.Fatalf("CheckModulesCompatibility before upgrade = %v, want ErrIncompatible naming 200", err)
	}
	withRequired, err := migration.New(db, database.SQLiteDialect, v2Source, 100, 1000, migration.WithRequiredModules(modules))
	if err != nil {
		t.Fatal(err)
	}
	if err := withRequired.CheckCompatibility(ctx); !errors.Is(err, migration.ErrIncompatible) {
		t.Fatalf("CheckCompatibility with required modules before upgrade = %v", err)
	}

	// Default runner applies the missing migration, then is idempotent.
	if err := rangeOnly.Apply(ctx, modules); err != nil {
		t.Fatalf("out-of-order apply: %v", err)
	}
	if !sqliteTableExists(t, db, "fw_added") {
		t.Fatal("out-of-order migration not applied")
	}
	if err := rangeOnly.Apply(ctx, modules); err != nil {
		t.Fatalf("idempotent re-apply: %v", err)
	}
	var recorded int
	if err := db.QueryRow("SELECT COUNT(*) FROM pangolin_migration_checksums WHERE version_id = 200").Scan(&recorded); err != nil || recorded != 1 {
		t.Fatalf("checksum for 200 recorded=%d err=%v", recorded, err)
	}
	if err := withRequired.CheckCompatibility(ctx); err != nil {
		t.Fatalf("CheckCompatibility with required modules after upgrade: %v", err)
	}

	// A tampered, already applied out-of-order migration is detected.
	tampered := migration.JoinFS(map[string]fs.FS{"fw": fstest.MapFS{
		"100_fw_base.sql":  fwV1["100_fw_base.sql"],
		"200_fw_added.sql": {Data: []byte("-- +goose Up\nCREATE TABLE fw_added_evil (id TEXT PRIMARY KEY);\n")},
	}, "prod": prod})
	tamperedRunner, err := migration.New(db, database.SQLiteDialect, tampered, 100, 1000)
	if err != nil {
		t.Fatal(err)
	}
	if err := tamperedRunner.CheckModulesCompatibility(ctx, modules); !errors.Is(err, migration.ErrIncompatible) {
		t.Fatalf("tampered CheckModulesCompatibility = %v", err)
	}
	if err := tamperedRunner.Apply(ctx, modules); !errors.Is(err, migration.ErrIncompatible) {
		t.Fatalf("tampered Apply = %v", err)
	}
	if err := rangeOnly.CheckModulesCompatibility(nil, modules); !errors.Is(err, migration.ErrIncompatible) {
		t.Fatalf("nil ctx = %v", err)
	}
	if err := rangeOnly.CheckModulesCompatibility(ctx, []migration.ModuleMigrations{{Module: "missing", Directory: "missing"}}); !errors.Is(err, migration.ErrIncompatible) {
		t.Fatalf("invalid module plan = %v", err)
	}
}

func TestCheckModulesCompatibilityIsReadOnlyOnEmptyDatabase(t *testing.T) {
	ctx := context.Background()
	db := openSQLiteFile(t, "empty.db")
	src := migration.JoinFS(map[string]fs.FS{"fw": fstest.MapFS{"1_a.sql": {Data: []byte("-- +goose Up\nSELECT 1;\n")}}})
	r, err := migration.New(db, database.SQLiteDialect, src, 1, 1)
	if err != nil {
		t.Fatal(err)
	}
	if err := r.CheckModulesCompatibility(ctx, []migration.ModuleMigrations{{Module: "fw", Directory: "fw"}}); !errors.Is(err, migration.ErrIncompatible) {
		t.Fatalf("empty database = %v", err)
	}
	if sqliteTableExists(t, db, "pangolin_goose_db_version") || sqliteTableExists(t, db, "pangolin_migration_checksums") {
		t.Fatal("compatibility check created tables")
	}
}

func TestSeparateVersionTablesCoexist(t *testing.T) {
	ctx := context.Background()
	db := openSQLiteFile(t, "separate.db")
	fw := migration.JoinFS(map[string]fs.FS{"fw": fstest.MapFS{"100_fw.sql": {Data: []byte("-- +goose Up\nCREATE TABLE fw_t (id TEXT);\n")}}})
	app := migration.JoinFS(map[string]fs.FS{"app": fstest.MapFS{"1_app.sql": {Data: []byte("-- +goose Up\nCREATE TABLE app_t (id TEXT);\n")}}})
	fwRunner, err := migration.New(db, database.SQLiteDialect, fw, 100, 100)
	if err != nil {
		t.Fatal(err)
	}
	appRunner, err := migration.New(db, database.SQLiteDialect, app, 1, 1, migration.WithTableNames("app_goose_db_version", "app_migration_checksums"))
	if err != nil {
		t.Fatal(err)
	}
	if err := fwRunner.Apply(ctx, []migration.ModuleMigrations{{Module: "fw", Directory: "fw"}}); err != nil {
		t.Fatal(err)
	}
	if err := appRunner.Apply(ctx, []migration.ModuleMigrations{{Module: "app", Directory: "app"}}); err != nil {
		t.Fatal(err)
	}
	if err := fwRunner.CheckCompatibility(ctx); err != nil {
		t.Fatalf("framework compatibility: %v", err)
	}
	if err := appRunner.CheckCompatibility(ctx); err != nil {
		t.Fatalf("application compatibility: %v", err)
	}
	var n int
	if err := db.QueryRow("SELECT COUNT(*) FROM app_goose_db_version WHERE version_id = 100").Scan(&n); err != nil || n != 0 {
		t.Fatalf("framework version leaked into application table: n=%d err=%v", n, err)
	}
}

func TestRunnerOptionValidation(t *testing.T) {
	db := openSQLiteFile(t, "opts.db")
	src := migration.JoinFS(map[string]fs.FS{"fw": fstest.MapFS{"1_a.sql": {Data: []byte("-- +goose Up\nSELECT 1;\n")}}})
	for name, tc := range map[string]struct {
		dialect database.Dialect
		opt     migration.Option
	}{
		"nil-option":         {database.SQLiteDialect, nil},
		"injection":          {database.PostgresDialect, migration.WithTableNames("pangolin.v; DROP TABLE x", "pangolin.c")},
		"same-names":         {database.SQLiteDialect, migration.WithTableNames("v", "V")},
		"schema-on-sqlite":   {database.SQLiteDialect, migration.WithTableNames("s.v", "c")},
		"schema-on-mysql":    {database.MySQLDialect, migration.WithTableNames("v", "s.c")},
		"three-parts":        {database.PostgresDialect, migration.WithTableNames("a.b.c", "c")},
		"empty":              {database.SQLiteDialect, migration.WithTableNames("", "c")},
		"leading-digit":      {database.SQLiteDialect, migration.WithTableNames("1v", "c")},
		"too-long":           {database.SQLiteDialect, migration.WithTableNames(strings.Repeat("v", 64), "c")},
		"bad-required-plan":  {database.SQLiteDialect, migration.WithRequiredModules([]migration.ModuleMigrations{{Module: "x", Directory: "missing"}})},
		"empty-required-set": {database.SQLiteDialect, migration.WithRequiredModules([]migration.ModuleMigrations{})},
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := migration.New(db, tc.dialect, src, 1, 1, tc.opt); err == nil {
				t.Fatalf("option %s accepted", name)
			}
		})
	}
	if _, err := migration.NewPostgres(db, src, 1, 1, migration.WithTableNames("app.v", "app.c"), migration.WithLockKey(42)); err != nil {
		t.Fatalf("valid PostgreSQL schema-qualified names rejected: %v", err)
	}
	if _, err := migration.NewPostgres(db, src, 1, 1, migration.WithTableNames("bad name", "c")); !errors.Is(err, migration.ErrInvalidOption) {
		t.Fatalf("NewPostgres invalid option = %v", err)
	}
}
