package database_test

import (
	"database/sql"
	"io/fs"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	fm "github.com/pangolin-framework/pangolin/modules/filemanagement"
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
	mods := []migration.ModuleMigrations{{Module: "fm", Directory: "fm"}}
	apply := func(src fs.FS) {
		t.Helper()
		runner, e := migration.New(db, dbport.SQLiteDialect, migration.JoinFS(map[string]fs.FS{"fm": src}), 0, 5000000)
		if e != nil {
			t.Fatal(e)
		}
		if e = runner.Apply(ctx, mods); e != nil {
			t.Fatal(e)
		}
		if e = runner.CheckModulesCompatibility(ctx, mods); e != nil {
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
		if _, err := db.ExecContext(ctx, `INSERT INTO pangolin_filemanagement_entries(id,tenant_id,scope_kind,scope_id,kind,parent_id,name,normalized_name,active_name_key,deleted_at,created_at,updated_at)
        VALUES (?,?,'tenant',?,'directory',?,?,?,?,?,?,?)`, item.id, item.tenant, item.tenant, item.parent, item.name, item.name, key, deletedAt, ts, ts); err != nil {
			t.Fatal(err)
		}
	}
	apply(source)
	apply(source)
	if _, err := db.ExecContext(ctx, "DELETE FROM pangolin_filemanagement_entries WHERE id='a'"); err != nil {
		t.Fatal(err)
	}
	var count, names int
	if err := db.QueryRowContext(ctx, "SELECT count(*),count(DISTINCT normalized_name) FROM pangolin_filemanagement_entries WHERE tenant_id='beta' AND parent_id IS NULL").Scan(&count, &names); err != nil || count != 6 || names != 6 {
		t.Fatalf("beta roots=%d distinct names=%d err=%v", count, names, err)
	}
	if err := db.QueryRowContext(ctx, "SELECT count(*) FROM pangolin_filemanagement_entries WHERE tenant_id='beta' AND ((id='d' AND parent_id='c') OR (id='b' AND name='docs') OR (id='e' AND parent_id IS NULL AND name='報告') OR (id='h' AND parent_id IS NULL AND active_name_key IS NULL AND deleted_at IS NOT NULL))").Scan(&count); err != nil || count != 4 {
		t.Fatal("unrelated metadata, UTF-8 root, trashed entry, or child tree lost", count, err)
	}
	var nameC, nameF, nameG string
	var parentC, parentF, parentG sql.NullString
	for id, pair := range map[string]struct {
		name   *string
		parent *sql.NullString
	}{
		"c": {&nameC, &parentC},
		"f": {&nameF, &parentF},
		"g": {&nameG, &parentG},
	} {
		if err := db.QueryRowContext(ctx, "SELECT name, parent_id FROM pangolin_filemanagement_entries WHERE id = ?", id).Scan(pair.name, pair.parent); err != nil {
			t.Fatal(err)
		}
		if pair.parent.Valid || !strings.HasPrefix(*pair.name, "recovered-") {
			t.Fatalf("entry %s: parent=%v name=%q, want root recovered-*", id, *pair.parent, *pair.name)
		}
	}
	if nameC == nameF || nameC == nameG || nameF == nameG {
		t.Fatalf("colliding recovered names were not distinct: c=%q f=%q g=%q", nameC, nameF, nameG)
	}
	// Duplicate active ready root inserts (UTF-8 and recovered) must be rejected by the DB unique index.
	for _, dupName := range []string{"報告", nameC} {
		_, err := db.ExecContext(ctx, `INSERT INTO pangolin_filemanagement_entries(id,tenant_id,scope_kind,scope_id,kind,parent_id,name,normalized_name,active_name_key,created_at,updated_at)
        VALUES (?,'beta','tenant','beta','directory',NULL,?,?,?,?,?)`, "dup-"+dupName, dupName, dupName, fm.ActiveNameKey("", dupName), ts, ts)
		if !dbport.IsUniqueViolation(err) {
			t.Fatalf("duplicate root %q insert err=%v, want unique violation", dupName, err)
		}
	}
	// Cross-scope child insert must be rejected by the scoped parent trigger.
	if _, err := db.ExecContext(ctx, `INSERT INTO pangolin_filemanagement_entries(id,tenant_id,scope_kind,scope_id,kind,parent_id,name,normalized_name,active_name_key,created_at,updated_at)
        VALUES ('a2','alpha','tenant','alpha','directory',NULL,'a2','a2','a2',?,?)`, ts, ts); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO pangolin_filemanagement_entries(id,tenant_id,scope_kind,scope_id,kind,parent_id,name,normalized_name,active_name_key,created_at,updated_at)
        VALUES ('x','beta','tenant','beta','directory','a2','cross','cross','cross',?,?)`, ts, ts); err == nil {
		t.Fatal("cross-scope parent insert succeeded, want trigger rejection")
	}
}
