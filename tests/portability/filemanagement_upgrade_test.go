//go:build integration

package portability_test

import (
	"context"
	"database/sql"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jackc/pgx/v5/stdlib"
	fm "github.com/pangolin-framework/pangolin/modules/filemanagement"
	fmdb "github.com/pangolin-framework/pangolin/modules/filemanagement/database"
	dbport "github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/migration"
	"github.com/pangolin-framework/pangolin/persistence/mysql"
	"github.com/pangolin-framework/pangolin/persistence/sqlite"
)

func ensureMySQLUpgradeParams(dsn string) string {
	dsn = ensureMySQLParseTime(dsn)
	if !strings.Contains(dsn, "multiStatements=") {
		if strings.Contains(dsn, "?") {
			dsn += "&multiStatements=true"
		} else {
			dsn += "?multiStatements=true"
		}
	}
	return dsn
}

func replaceMySQLUpgradeDB(dsn, dbName string) string {
	slash := strings.IndexByte(dsn, '/')
	if slash < 0 {
		return dsn
	}
	q := strings.IndexByte(dsn[slash:], '?')
	if q < 0 {
		return dsn[:slash+1] + dbName
	}
	return dsn[:slash+1] + dbName + dsn[slash+q:]
}

func runFileManagementDirtyUpgrade(t *testing.T, db *sql.DB, dialect dbport.Dialect) {
	t.Helper()
	ctx := t.Context()
	source := fmdb.MigrationsFor(dialect.Engine)
	mods := []migration.ModuleMigrations{{Module: "fm", Directory: "fm"}}
	apply := func(src fs.FS) {
		t.Helper()
		runner, err := migration.New(db, dialect, migration.JoinFS(map[string]fs.FS{"fm": src}), 0, 5000000)
		if err != nil {
			t.Fatalf("[%s] migration.New: %v", dialect.Engine, err)
		}
		if err := runner.Apply(ctx, mods); err != nil {
			t.Fatalf("[%s] migration.Apply: %v", dialect.Engine, err)
		}
		if err := runner.CheckModulesCompatibility(ctx, mods); err != nil {
			t.Fatalf("[%s] CheckModulesCompatibility: %v", dialect.Engine, err)
		}
	}

	const base = "4960008_filemanagement.sql"
	raw, err := fs.ReadFile(source, base)
	if err != nil {
		t.Fatalf("[%s] read %s: %v", dialect.Engine, base, err)
	}
	apply(fstest.MapFS{base: {Data: raw}})

	tbl := dialect.Table("pangolin_filemanagement", "entries")
	ts := dbport.TimestampParam(dialect, time.Now().UTC().Truncate(time.Microsecond))
	ins := fmt.Sprintf(
		"INSERT INTO %s (id, tenant_id, scope_kind, scope_id, kind, parent_id, name, normalized_name, active_name_key, deleted_at, created_at, updated_at) VALUES (%s)",
		tbl, dialect.Placeholders(1, 12),
	)
	for _, item := range []struct {
		id, tenant, name string
		parent           any
		trashed          bool
	}{
		{"a", "alpha", "a", nil, false},
		{"b", "beta", "docs", nil, false},
		{"c", "beta", "docs", "a", false},
		{"d", "beta", "child", "c", false},
		{"e", "beta", "報告", "a", false},
		{"f", "beta", "dup", "a", false},
		{"g", "beta", "dup", "a", false},
		{"h", "beta", "trashed", "a", true},
	} {
		var key, deletedAt any
		if !item.trashed {
			key = item.id
		} else {
			deletedAt = ts
		}
		if _, err := db.ExecContext(ctx, ins, item.id, item.tenant, "tenant", item.tenant, "directory", item.parent, item.name, item.name, key, deletedAt, ts, ts); err != nil {
			t.Fatalf("[%s] seed %s: %v", dialect.Engine, item.id, err)
		}
	}

	// Apply full bundle twice to confirm idempotency and compatibility.
	apply(source)
	apply(source)

	delAlpha := fmt.Sprintf("DELETE FROM %s WHERE id = %s", tbl, dialect.Placeholder(1))
	if _, err := db.ExecContext(ctx, delAlpha, "a"); err != nil {
		t.Fatalf("[%s] delete alpha parent after recovery: %v", dialect.Engine, err)
	}

	var count, names int
	qRoots := fmt.Sprintf(
		"SELECT COUNT(*), COUNT(DISTINCT normalized_name) FROM %s WHERE tenant_id = %s AND parent_id IS NULL",
		tbl, dialect.Placeholder(1),
	)
	if err := db.QueryRowContext(ctx, qRoots, "beta").Scan(&count, &names); err != nil || count != 6 || names != 6 {
		t.Fatalf("[%s] beta roots=%d distinct names=%d err=%v", dialect.Engine, count, names, err)
	}

	qKeep := fmt.Sprintf(
		"SELECT COUNT(*) FROM %s WHERE tenant_id = %s AND ((id = 'd' AND parent_id = 'c') OR (id = 'b' AND name = 'docs') OR (id = 'e' AND parent_id IS NULL AND name = %s) OR (id = 'h' AND parent_id IS NULL AND active_name_key IS NULL AND deleted_at IS NOT NULL))",
		tbl, dialect.Placeholder(1), dialect.Placeholder(2),
	)
	if err := db.QueryRowContext(ctx, qKeep, "beta", "報告").Scan(&count); err != nil || count != 4 {
		t.Fatalf("[%s] invariant rows=%d err=%v, want 4", dialect.Engine, count, err)
	}

	qRow := fmt.Sprintf("SELECT name, parent_id, active_name_key FROM %s WHERE id = %s", tbl, dialect.Placeholder(1))
	recovered := map[string]string{}
	for _, id := range []string{"c", "e", "f", "g"} {
		var name string
		var parent, activeKey sql.NullString
		if err := db.QueryRowContext(ctx, qRow, id).Scan(&name, &parent, &activeKey); err != nil {
			t.Fatalf("[%s] read %s: %v", dialect.Engine, id, err)
		}
		if parent.Valid {
			t.Fatalf("[%s] entry %s still has parent %q", dialect.Engine, id, parent.String)
		}
		if id != "e" && !strings.HasPrefix(name, "recovered-") {
			t.Fatalf("[%s] entry %s name=%q, want recovered-*", dialect.Engine, id, name)
		}
		if !activeKey.Valid {
			t.Fatalf("[%s] entry %s missing active_name_key", dialect.Engine, id)
		}
		if dialect.Engine != dbport.EngineSQLite {
			wantKey := fm.ActiveNameKey("", name)
			if activeKey.String != wantKey {
				t.Fatalf("[%s] entry %s (name=%q) active_name_key=%q, want canonical %q", dialect.Engine, id, name, activeKey.String, wantKey)
			}
		}
		recovered[id] = name
	}
	if recovered["c"] == recovered["f"] || recovered["c"] == recovered["g"] || recovered["f"] == recovered["g"] {
		t.Fatalf("[%s] colliding recovered names not distinct: %v", dialect.Engine, recovered)
	}

	// Duplicate active ready root inserts (UTF-8 and recovered) must fail with a DB unique violation.
	for idx, dupName := range []string{"報告", recovered["c"]} {
		dupID := fmt.Sprintf("dup-%d", idx)
		_, err := db.ExecContext(ctx, ins, dupID, "beta", "tenant", "beta", "directory", nil, dupName, dupName, fm.ActiveNameKey("", dupName), nil, ts, ts)
		if !dbport.IsUniqueViolation(err) {
			t.Fatalf("[%s] duplicate root %q insert err=%v, want unique violation", dialect.Engine, dupName, err)
		}
	}

	// Cross-scope parent link must be rejected by the DB constraint (FK on PG/MySQL, trigger on SQLite).
	if _, err := db.ExecContext(ctx, ins, "a2", "alpha", "tenant", "alpha", "directory", nil, "a2", "a2", "a2", nil, ts, ts); err != nil {
		t.Fatalf("[%s] seed a2: %v", dialect.Engine, err)
	}
	if _, err := db.ExecContext(ctx, ins, "x", "beta", "tenant", "beta", "directory", "a2", "cross", "cross", "cross", nil, ts, ts); err == nil {
		t.Fatalf("[%s] cross-scope parent insert succeeded, want rejection", dialect.Engine)
	}
}

func TestRealThreeDatabasesFileManagementDirtyUpgrade(t *testing.T) {
	withUpgradeDatabases(t, runFileManagementDirtyUpgrade)
}
func TestRealThreeDatabasesV012Upgrade(t *testing.T) {
	withUpgradeDatabases(t, runV012Upgrade)
}

func withUpgradeDatabases(t *testing.T, run func(*testing.T, *sql.DB, dbport.Dialect)) {
	t.Run("postgres", func(t *testing.T) {
		ctx := context.Background()
		adminDSN := os.Getenv("PANGOLIN_TEST_POSTGRES_DSN")
		if adminDSN == "" {
			adminDSN = os.Getenv("PANGOLIN_TEST_PG_DSN")
		}
		if adminDSN == "" {
			adminDSN = os.Getenv("PANGOLIN_M1_ADMIN_DSN")
		}
		if adminDSN == "" {
			adminDSN = "postgres://pangolin_bootstrap:local-bootstrap-only@127.0.0.1:15542/pangolin_m0?sslmode=disable"
		}
		bootstrapPool, err := pgxpool.New(ctx, adminDSN)
		if err != nil {
			t.Fatalf("pgxpool.New(admin): %v", err)
		}
		dbName := "upgrade_" + randomHex(8)
		if _, err := bootstrapPool.Exec(ctx, fmt.Sprintf(`CREATE DATABASE %q`, dbName)); err != nil {
			bootstrapPool.Close()
			t.Fatalf("CREATE DATABASE %s: %v", dbName, err)
		}
		t.Cleanup(func() {
			_, _ = bootstrapPool.Exec(context.Background(), fmt.Sprintf(`DROP DATABASE IF EXISTS %q WITH (FORCE)`, dbName))
			bootstrapPool.Close()
		})
		targetDSN, err := replacePGDatabase(adminDSN, dbName)
		if err != nil {
			t.Fatalf("replacePGDatabase: %v", err)
		}
		pool, err := pgxpool.New(ctx, targetDSN)
		if err != nil {
			t.Fatalf("pgxpool.New: %v", err)
		}
		defer pool.Close()
		db := stdlib.OpenDBFromPool(pool)
		defer db.Close()
		setupSQL := `
DO $$ BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname='pangolin_app') THEN
    CREATE ROLE pangolin_app NOLOGIN NOSUPERUSER NOBYPASSRLS;
  END IF;
  IF NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname='pangolin_worker') THEN
    CREATE ROLE pangolin_worker NOLOGIN NOSUPERUSER NOBYPASSRLS;
  END IF;
END $$;
CREATE SCHEMA IF NOT EXISTS pangolin;`
		if _, err := db.ExecContext(ctx, setupSQL); err != nil {
			t.Fatalf("postgres setup: %v", err)
		}
		run(t, db, dbport.PostgresDialect)
	})

	t.Run("mysql", func(t *testing.T) {
		ctx := context.Background()
		baseDSN := os.Getenv("PANGOLIN_TEST_MYSQL_DSN")
		if baseDSN == "" {
			baseDSN = os.Getenv("PANGOLIN_DATABASE_MYSQL_DSN")
		}
		if baseDSN == "" {
			baseDSN = "root:local-root-only@tcp(127.0.0.1:15543)/pangolin_db_contracts?parseTime=true&multiStatements=true"
		}
		baseDSN = ensureMySQLUpgradeParams(baseDSN)
		adminRes, err := mysql.Open(mysql.Config{DSN: baseDSN, MaxOpen: 4, Key: "mysql-fm-upgrade-admin"})
		if err != nil {
			t.Fatalf("mysql.Open(admin): %v", err)
		}
		dbName := "upgrade_" + randomHex(8)
		// Deliberately use utf8mb4_unicode_ci as the database default to verify
		// 4959999 avoids Illegal mix of collations against utf8mb4_bin columns.
		if _, err := adminRes.Pool().ExecContext(ctx, fmt.Sprintf("CREATE DATABASE `%s` CHARACTER SET utf8mb4 COLLATE utf8mb4_unicode_ci", dbName)); err != nil {
			_ = adminRes.Pool().Close()
			t.Fatalf("CREATE DATABASE %s: %v", dbName, err)
		}
		t.Cleanup(func() {
			_, _ = adminRes.Pool().ExecContext(context.Background(), fmt.Sprintf("DROP DATABASE IF EXISTS `%s`", dbName))
			_ = adminRes.Pool().Close()
		})
		targetDSN := replaceMySQLUpgradeDB(baseDSN, dbName)
		res, err := mysql.Open(mysql.Config{DSN: targetDSN, MaxOpen: 4, Key: "mysql-fm-upgrade"})
		if err != nil {
			t.Fatalf("mysql.Open: %v", err)
		}
		defer res.Pool().Close()
		run(t, res.Pool(), dbport.MySQLDialect)
	})

	t.Run("sqlite", func(t *testing.T) {
		dbPath := filepath.Join(t.TempDir(), "fm-upgrade.db")
		res, err := sqlite.Open(sqlite.Config{Path: dbPath + "?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)", MaxOpen: 4})
		if err != nil {
			t.Fatalf("sqlite.Open: %v", err)
		}
		defer res.Pool().Close()
		run(t, res.Pool(), dbport.SQLiteDialect)
	})
}
