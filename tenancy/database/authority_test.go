package database_test

import (
	"context"
	"database/sql"
	"errors"
	"io/fs"
	"testing"

	"github.com/pangolin-framework/pangolin/internal/readsnapshot"
	dbport "github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/migration"
	"github.com/pangolin-framework/pangolin/security/scope"
	tenancydb "github.com/pangolin-framework/pangolin/tenancy/database"
	_ "modernc.org/sqlite"
)

func TestMigrationsForEngines(t *testing.T) {
	for _, engine := range []dbport.Engine{
		dbport.EnginePostgres,
		dbport.EngineMySQL,
		dbport.EngineSQLite,
		dbport.Engine("default"),
	} {
		fsys := tenancydb.MigrationsFor(engine)
		entries, err := fs.ReadDir(fsys, ".")
		if err != nil || len(entries) == 0 {
			t.Fatalf("MigrationsFor(%q): entries=%d err=%v", engine, len(entries), err)
		}
	}
}

func TestAuthorityCheckPaths(t *testing.T) {
	ctx := context.Background()
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatalf("sql.Open: %v", err)
	}
	defer db.Close()

	sources := migration.JoinFS(map[string]fs.FS{
		"tenancy": tenancydb.MigrationsFor(dbport.EngineSQLite),
	})
	runner, err := migration.New(db, dbport.SQLiteDialect, sources, 0, 9999999)
	if err != nil {
		t.Fatalf("migration.New: %v", err)
	}
	if err := runner.Apply(ctx, []migration.ModuleMigrations{{Module: "tenancy", Directory: "tenancy"}}); err != nil {
		t.Fatalf("Apply tenancy migrations: %v", err)
	}

	auth := tenancydb.Authority{DB: db, Dialect: dbport.SQLiteDialect}
	user := scope.PrincipalRef{Kind: "user", ID: "u-1"}

	// Input guards fail closed with ErrDenied.
	if _, err := auth.Check(nil, user, "t1"); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("expected ErrDenied for nil ctx, got %v", err)
	}
	if _, err := (tenancydb.Authority{}).Check(ctx, user, "t1"); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("expected ErrDenied for nil DB, got %v", err)
	}
	if _, err := auth.Check(ctx, scope.PrincipalRef{Kind: "bot", ID: "u-1"}, "t1"); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("expected ErrDenied for invalid principal kind, got %v", err)
	}

	// Missing membership -> ErrDenied.
	if _, err := auth.Check(ctx, user, "t1"); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("expected ErrDenied for missing row, got %v", err)
	}

	// Active membership -> returns revision string.
	table := dbport.SQLiteDialect.Table("pangolin_security", "tenant_memberships")
	if _, err := db.ExecContext(ctx,
		`INSERT INTO `+table+` (tenant_id, principal_kind, principal_id, state, revision) VALUES ('t1','user','u-1','active',7)`,
	); err != nil {
		t.Fatalf("insert active: %v", err)
	}
	rev, err := auth.Check(ctx, user, "t1")
	if err != nil || rev != "7" {
		t.Fatalf("expected rev=7, got rev=%q err=%v", rev, err)
	}

	// Reuses active read-only snapshot from context on a single-connection pool.
	db.SetMaxOpenConns(1)
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("BeginTx: %v", err)
	}
	snapCtx, endSnap := readsnapshot.With(ctx, db, "t1", tx)
	rev, err = auth.Check(snapCtx, user, "t1")
	endSnap()
	_ = tx.Rollback()
	if err != nil || rev != "7" {
		t.Fatalf("expected rev=7 via readsnapshot, got rev=%q err=%v", rev, err)
	}

	// Non-positive revision (simulated on a table lacking CHECK) -> ErrAuthorityUnavailable.
	badRevDB, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatalf("sql.Open badRevDB: %v", err)
	}
	defer badRevDB.Close()
	if _, err := badRevDB.ExecContext(ctx,
		`CREATE TABLE `+table+` (tenant_id TEXT, principal_kind TEXT, principal_id TEXT, state TEXT, revision INTEGER);`+
			`INSERT INTO `+table+` VALUES ('t1','service','s-bad','active',0);`,
	); err != nil {
		t.Fatalf("seed bad revision: %v", err)
	}
	badAuth := tenancydb.Authority{DB: badRevDB, Dialect: dbport.SQLiteDialect}
	if _, err := badAuth.Check(ctx, scope.PrincipalRef{Kind: "service", ID: "s-bad"}, "t1"); !errors.Is(err, scope.ErrAuthorityUnavailable) {
		t.Fatalf("expected ErrAuthorityUnavailable for revision<=0, got %v", err)
	}

	// Closed DB -> ErrAuthorityUnavailable.
	_ = db.Close()
	if _, err := auth.Check(ctx, user, "t1"); !errors.Is(err, scope.ErrAuthorityUnavailable) {
		t.Fatalf("expected ErrAuthorityUnavailable on closed DB, got %v", err)
	}
}
