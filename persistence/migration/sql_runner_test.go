package migration_test

import (
	"context"
	"database/sql"
	"errors"
	"io/fs"
	"testing"
	"testing/fstest"

	"github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/migration"
	_ "modernc.org/sqlite"
)

func TestScopeMigrationsForAllEngines(t *testing.T) {
	for _, engine := range []database.Engine{
		database.EnginePostgres,
		database.EngineMySQL,
		database.EngineSQLite,
		database.Engine("default"),
	} {
		fsys := migration.ScopeMigrationsFor(engine)
		entries, err := fs.ReadDir(fsys, ".")
		if err != nil || len(entries) == 0 {
			t.Fatalf("ScopeMigrationsFor(%q): entries=%d err=%v", engine, len(entries), err)
		}
	}
}

func TestSQLRunnerLifecycleAndGuards(t *testing.T) {
	ctx := context.Background()
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatalf("sql.Open: %v", err)
	}
	defer db.Close()

	baseFS := fstest.MapFS{
		"000001_init.sql": {Data: []byte("-- +goose Up\nCREATE TABLE demo_items (id TEXT PRIMARY KEY);\n")},
	}
	modFS := fstest.MapFS{
		"000002_extra.sql": {Data: []byte("-- +goose Up\nCREATE TABLE demo_extra (id TEXT PRIMARY KEY);\n")},
	}

	sources := migration.JoinFS(map[string]fs.FS{
		"base":  baseFS,
		"extra": modFS,
	})
	mods := []migration.ModuleMigrations{
		{Module: "base", Directory: "base"},
		{Module: "extra", DependsOn: []string{"base"}, Directory: "extra"},
	}

	// Constructor guards.
	if _, err := migration.New(nil, database.SQLiteDialect, sources, 1, 2); err == nil {
		t.Fatalf("expected error for nil db")
	}
	if _, err := migration.New(db, database.SQLiteDialect, nil, 1, 2); err == nil {
		t.Fatalf("expected error for nil source")
	}
	if _, err := migration.New(db, database.SQLiteDialect, sources, 2, 1); err == nil {
		t.Fatalf("expected error for max < min")
	}
	badDialect := database.SQLiteDialect
	badDialect.Engine = database.Engine("oracle")
	if _, err := migration.New(db, badDialect, sources, 1, 2); !errors.Is(err, database.ErrUnsupportedEngine) {
		t.Fatalf("expected ErrUnsupportedEngine, got %v", err)
	}

	// CheckCompatibility before Apply -> ErrIncompatible (table missing).
	r, err := migration.New(db, database.SQLiteDialect, sources, 1, 2)
	if err != nil {
		t.Fatalf("migration.New: %v", err)
	}
	if err := r.CheckCompatibility(nil); !errors.Is(err, migration.ErrIncompatible) {
		t.Fatalf("expected ErrIncompatible for nil ctx, got %v", err)
	}
	if err := r.CheckCompatibility(ctx); !errors.Is(err, migration.ErrIncompatible) {
		t.Fatalf("expected ErrIncompatible before Apply, got %v", err)
	}
	if err := r.Apply(nil, mods); err == nil {
		t.Fatalf("expected error for nil ctx in Apply")
	}

	// Apply base + module migration on SQLite.
	if err := r.Apply(ctx, mods); err != nil {
		t.Fatalf("Apply: %v", err)
	}
	if err := r.CheckCompatibility(ctx); err != nil {
		t.Fatalf("CheckCompatibility after Apply: %v", err)
	}

	// Tampered applied migration content must be rejected by Apply (checksum mismatch).
	tamperedFS := migration.JoinFS(map[string]fs.FS{
		"base": fstest.MapFS{
			"000001_init.sql": {Data: []byte("-- +goose Up\nCREATE TABLE demo_items_tampered (id TEXT PRIMARY KEY);\n")},
		},
		"extra": modFS,
	})
	tamperedRunner, err := migration.New(db, database.SQLiteDialect, tamperedFS, 1, 2)
	if err != nil {
		t.Fatalf("New tamperedRunner: %v", err)
	}
	if err := tamperedRunner.Apply(ctx, mods); !errors.Is(err, migration.ErrIncompatible) {
		t.Fatalf("expected ErrIncompatible on tampered applied migration, got %v", err)
	}
	// Idempotent re-apply of original unmodified content still succeeds.
	if err := r.Apply(ctx, mods); err != nil {
		t.Fatalf("re-Apply original after failed tamper: %v", err)
	}

	// Version out of bounds -> ErrIncompatible.
	tooHigh, err := migration.New(db, database.SQLiteDialect, sources, 5, 10)
	if err != nil {
		t.Fatalf("New tooHigh: %v", err)
	}
	if err := tooHigh.CheckCompatibility(ctx); !errors.Is(err, migration.ErrIncompatible) {
		t.Fatalf("expected ErrIncompatible for version below minimum, got %v", err)
	}

	// Postgres / MySQL MaxOpenConnections==1 pool guard & MySQLLocker nil guards.
	singleDB, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatalf("sql.Open single: %v", err)
	}
	defer singleDB.Close()
	singleDB.SetMaxOpenConns(1)

	pgR, err := migration.New(singleDB, database.PostgresDialect, sources, 1, 2)
	if err != nil {
		t.Fatalf("New pg: %v", err)
	}
	if err := pgR.Apply(ctx, mods); err == nil {
		t.Fatalf("expected pool size error on PG Apply with MaxOpen=1")
	}
	myR, err := migration.New(singleDB, database.MySQLDialect, sources, 1, 2)
	if err != nil {
		t.Fatalf("New mysql: %v", err)
	}
	if err := myR.Apply(ctx, mods); err == nil {
		t.Fatalf("expected pool size error on MySQL Apply with MaxOpen=1")
	}
	if err := pgR.CheckCompatibility(ctx); !errors.Is(err, migration.ErrIncompatible) {
		t.Fatalf("expected ErrIncompatible on PG CheckCompatibility against sqlite, got %v", err)
	}
	if err := myR.CheckCompatibility(ctx); !errors.Is(err, migration.ErrIncompatible) {
		t.Fatalf("expected ErrIncompatible on MySQL CheckCompatibility against sqlite, got %v", err)
	}

	if _, err := (migration.MySQLLocker{}).Acquire(ctx, migration.LockKey); err == nil {
		t.Fatalf("expected error for nil DB in MySQLLocker.Acquire")
	}
	if _, err := (migration.MySQLLocker{DB: singleDB}).Acquire(nil, migration.LockKey); err == nil {
		t.Fatalf("expected error for nil ctx in MySQLLocker.Acquire")
	}
	if _, err := (migration.MySQLLocker{DB: singleDB}).Acquire(ctx, migration.LockKey); err == nil {
		t.Fatalf("expected error running MySQL GET_LOCK on sqlite")
	}
}
