package database_test

import (
	"context"
	"database/sql"
	"errors"
	"io/fs"
	"strings"
	"testing"

	dbport "github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/security/scope"
	tenancydb "github.com/pangolin-framework/pangolin/tenancy/database"
	_ "modernc.org/sqlite"
)

func TestAuthorityCaseSensitiveVerificationInGo(t *testing.T) {
	ctx := context.Background()
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	table := dbport.SQLiteDialect.Table("pangolin_security", "tenant_memberships")
	if _, err := db.ExecContext(ctx, `
		CREATE TABLE `+table+` (
			tenant_id TEXT COLLATE NOCASE NOT NULL,
			principal_kind TEXT COLLATE NOCASE NOT NULL,
			principal_id TEXT COLLATE NOCASE NOT NULL,
			state TEXT COLLATE NOCASE NOT NULL,
			revision INTEGER NOT NULL
		);
		INSERT INTO `+table+` VALUES ('T1','user','Alice','active',5);
	`); err != nil {
		t.Fatalf("setup nocase table: %v", err)
	}
	auth := tenancydb.Authority{DB: db, Dialect: dbport.SQLiteDialect}

	// Exact match succeeds.
	if rev, err := auth.Check(ctx, scope.PrincipalRef{Kind: "user", ID: "Alice"}, "T1"); err != nil || rev != "5" {
		t.Fatalf("exact case match: rev=%q err=%v", rev, err)
	}
	// Mismatched tenant case, principal case, or state case MUST be denied!
	if _, err := auth.Check(ctx, scope.PrincipalRef{Kind: "user", ID: "alice"}, "T1"); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("wrong principal case must be denied, got %v", err)
	}
	if _, err := auth.Check(ctx, scope.PrincipalRef{Kind: "user", ID: "Alice"}, "t1"); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("wrong tenant case must be denied, got %v", err)
	}

	// When both T1/Alice and t1/alice exist, exact lowercase lookup finds revision 9!
	if _, err := db.ExecContext(ctx, `INSERT INTO `+table+` VALUES ('t1','user','alice','active',9)`); err != nil {
		t.Fatal(err)
	}
	if rev, err := auth.Check(ctx, scope.PrincipalRef{Kind: "user", ID: "alice"}, "t1"); err != nil || rev != "9" {
		t.Fatalf("exact lowercase match: rev=%q err=%v", rev, err)
	}
}

func TestMigration4800015MySQLOnly(t *testing.T) {
	myBytes, err := fs.ReadFile(tenancydb.MigrationsFor(dbport.EngineMySQL), "4800015_tenancy_v051.sql")
	if err != nil {
		t.Fatalf("MySQL 4800015 missing: %v", err)
	}
	text := string(myBytes)
	for _, want := range []string{"information_schema.KEY_COLUMN_USAGE", "pangolin_security_tenant_memberships", "utf8mb4_bin"} {
		if !strings.Contains(text, want) {
			t.Fatalf("MySQL 4800015 missing %q", want)
		}
	}
	for _, eng := range []dbport.Engine{dbport.EnginePostgres, dbport.EngineSQLite} {
		if _, err := fs.ReadFile(tenancydb.MigrationsFor(eng), "4800015_tenancy_v051.sql"); err == nil {
			t.Fatalf("%s must not include MySQL-only 4800015", eng)
		}
	}
}
