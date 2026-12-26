package database_test

import (
	"io/fs"
	"path/filepath"
	"testing"
	"testing/fstest"
	"time"

	fmdb "github.com/pangolin-framework/pangolin/modules/filemanagement/database"
	dbport "github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/migration"
	"github.com/pangolin-framework/pangolin/persistence/sqlite"
)

func TestRegressionFileUpgrade(t *testing.T) {
	ctx := t.Context()
	res, err := sqlite.Open(sqlite.Config{Path: filepath.Join(t.TempDir(), "fm.db"), MaxOpen: 4})
	if err != nil {
		t.Fatal(err)
	}
	db := res.Pool()
	defer db.Close()
	source := fmdb.MigrationsFor(dbport.EngineSQLite)
	apply := func(src fs.FS) {
		t.Helper()
		runner, e := migration.New(db, dbport.SQLiteDialect, migration.JoinFS(map[string]fs.FS{"fm": src}), 0, 5000000)
		if e != nil {
			t.Fatal(e)
		}
		if e = runner.Apply(ctx, []migration.ModuleMigrations{{Module: "fm", Directory: "fm"}}); e != nil {
			t.Fatal(e)
		}
	}
	const base = "4960008_filemanagement.sql"
	raw, err := fs.ReadFile(source, base)
	if err != nil {
		t.Fatal(err)
	}
	apply(fstest.MapFS{base: {Data: raw}})
	ts := dbport.TimestampParam(dbport.SQLiteDialect, time.Now().UTC())
	for _, item := range []struct {
		id, tenant, name string
		parent           any
	}{
		{"a", "alpha", "a", nil},
		{"b", "beta", "docs", nil},
		{"c", "beta", "docs", "a"},
		{"d", "beta", "child", "c"},
	} {
		if _, err := db.ExecContext(ctx, `INSERT INTO pangolin_filemanagement_entries(id,tenant_id,scope_kind,scope_id,kind,parent_id,name,normalized_name,active_name_key,created_at,updated_at)
        VALUES (?,?,'tenant',?,'directory',?,?,?,?,?,?)`, item.id, item.tenant, item.tenant, item.parent, item.name, item.name, item.id, ts, ts); err != nil {
			t.Fatal(err)
		}
	}
	apply(source)
	apply(source)
	if _, err := db.ExecContext(ctx, "DELETE FROM pangolin_filemanagement_entries WHERE id='a'"); err != nil {
		t.Fatal(err)
	}
	var count, names int
	if err := db.QueryRowContext(ctx, "SELECT count(*),count(DISTINCT normalized_name) FROM pangolin_filemanagement_entries WHERE tenant_id='beta' AND parent_id IS NULL").Scan(&count, &names); err != nil || count != 2 || names != 2 {
		t.Fatalf("beta roots=%d distinct names=%d err=%v", count, names, err)
	}
	if err := db.QueryRowContext(ctx, "SELECT count(*) FROM pangolin_filemanagement_entries WHERE tenant_id='beta' AND ((id='d' AND parent_id='c') OR (id='b' AND name='docs') OR id='c')").Scan(&count); err != nil || count != 3 {
		t.Fatal("unrelated metadata or child tree lost", count, err)
	}
}
