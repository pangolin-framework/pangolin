package ent

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"testing"
	"time"

	es "entgo.io/ent/dialect/sql"
	"entgo.io/ent/dialect/sql/sqlgraph"
	"entgo.io/ent/schema/field"
	"github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/migration"
	"github.com/pangolin-framework/pangolin/persistence/sqlite"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/platform/audit"
	"github.com/pangolin-framework/pangolin/platform/settings"
	settingsdb "github.com/pangolin-framework/pangolin/platform/settings/database"
	"github.com/pangolin-framework/pangolin/security/scope"
)

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func TestUC_ENT_01_UsesCurrentTransaction(t *testing.T) {
	t.Run("happy-mixed-commit-and-rollback", exerciseSQLite)
	t.Run("negative-outside-uow", func(t *testing.T) {
		d, err := NewDriver(database.SQLiteDialect)
		must(t, err)
		if err := d.Query(t.Context(), "SELECT 1", nil, &es.Rows{}); !errors.Is(err, uow.ErrRequired) {
			t.Fatal(err)
		}
		if _, err = NewDriver(database.Dialect{}); !errors.Is(err, uow.ErrOptionsInvalid) {
			t.Fatal(err)
		}
	})
	t.Run("boundary-write-intent", func(t *testing.T) {
		for _, q := range []string{"WITH c AS (SELECT 1) SELECT * FROM c", "SELECT * FROM t FOR UPDATE",
			"SELECT * FROM t FOR NO KEY UPDATE",
			"SELECT * FROM t WHERE (id=1)FOR UPDATE",
			"SELECT * FROM t FOR KEY SHARE",
			"SELECT * FROM t FOR\nUPDATE",
			"SELECT * FROM t LOCK IN SHARE MODE",
			"SELECT * FROM t FOR\tSHARE", "SELECT 1; DELETE FROM t", "SELECT /*lock*/ 1", "UPDATE t SET v = 1 RETURNING id"} {
			if readQuery(q) {
				t.Errorf("read intent for %q", q)
			}
		}
	})
}

func exerciseSQLite(t *testing.T) {
	r, e := sqlite.Open(sqlite.Config{Path: filepath.Join(t.TempDir(), "ent.db")})
	must(t, e)
	defer r.Pool().Close()
	exercise(t, r, r.Pool(), "INTEGER PRIMARY KEY")
}

func exercise(t *testing.T, r database.Resource, pool *sql.DB, idDDL string) {
	ctx := t.Context()
	d := r.Dialect()
	runner, e := migration.New(pool, d, migration.JoinFS(map[string]fs.FS{"audit": audit.MigrationsFor(d.Engine), "settings": settingsdb.MigrationsFor(d.Engine)}), 3000002, 5000000)
	must(t, e)
	must(t, runner.Apply(ctx, []migration.ModuleMigrations{{Module: "audit", Directory: "audit"}, {Module: "settings", Directory: "settings", DependsOn: []string{"audit"}}}))
	_, e = pool.Exec("CREATE TABLE ent_probe (id " + idDDL + ", label VARCHAR(50) NOT NULL)")
	must(t, e)
	set, e := settingsdb.NewStore(pool, d, nil)
	must(t, e)
	rec := audit.NewRecorder(d)
	mgr, e := uow.NewManager(r, uow.DefaultOptions{DefaultTimeout: 5 * time.Second, CleanupTimeout: time.Second, HookTimeout: time.Second, MaxRequiresNewDepth: 2, DefaultIsolation: uow.Serializable})
	must(t, e)
	resolver := scope.NewTenantResolver(func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{Kind: "user", ID: "owner"}, "t", true
	})
	ref := scope.ScopeRef{TenantID: "t", Kind: "tenant", ID: "t"}
	b, e := resolver.Bind(ctx, ref)
	must(t, e)
	drv, e := NewDriver(d)
	must(t, e)
	defer drv.Close()
	if _, e = drv.Tx(b); !errors.Is(e, uow.ErrRequired) {
		t.Fatal(e)
	}
	if e = drv.Query(b, "SELECT 1", nil, &es.Rows{}); !errors.Is(e, uow.ErrRequired) {
		t.Fatal(e)
	}
	if e = drv.Exec(b, "DELETE FROM ent_probe", nil, nil); !errors.Is(e, uow.ErrRequired) {
		t.Fatal(e)
	}
	rw := uow.Options{Mode: uow.ReadWrite}
	for _, bad := range []func(context.Context) error{
		func(c context.Context) error { return drv.Query(c, "SELECT 1", nil, nil) },
		func(c context.Context) error { return drv.Exec(c, "DELETE FROM ent_probe", "bad", nil) },
	} {
		if err := mgr.Within(b, rw, bad); !errors.Is(err, ErrArguments) {
			t.Fatal(err)
		}
	}
	e = mgr.Within(b, rw, func(c context.Context) error {
		tx, err := drv.Tx(c)
		if err != nil {
			return err
		}
		var res sql.Result
		if err = tx.Exec(c, "DELETE FROM ent_probe", nil, &res); err != nil {
			return err
		}
		if n, err := res.RowsAffected(); err != nil || n != 0 {
			t.Fatal(n, err)
		}
		if _, err = res.LastInsertId(); err != nil {
			return err
		}
		var scan es.Rows
		if err = tx.Query(c, "SELECT label FROM ent_probe", nil, &scan); err != nil {
			return err
		}
		_, err = scan.ColumnTypes()
		if d.Engine == database.EnginePostgres && !errors.Is(err, ErrMetadata) || d.Engine != database.EnginePostgres && err != nil {
			t.Fatal(err)
		}
		if scan.NextResultSet() {
			t.Fatal("unexpected result set")
		}
		if err = scan.Close(); err != nil {
			return err
		}
		if err = tx.Commit(); err != nil {
			return err
		}
		if !errors.Is(tx.Rollback(), sql.ErrTxDone) || !errors.Is(tx.Exec(c, "DELETE FROM ent_probe", nil, nil), sql.ErrTxDone) || !errors.Is(tx.Query(c, "SELECT 1", nil, &scan), sql.ErrTxDone) {
			t.Fatal("transaction reused")
		}
		return nil
	})
	must(t, e)
	e = mgr.Within(b, rw, func(c context.Context) error {
		tx, err := drv.Tx(c)
		if err != nil {
			return err
		}
		return tx.Exec(b, "DELETE FROM ent_probe", nil, nil)
	})
	if !errors.Is(e, uow.ErrScopeMismatch) {
		t.Fatal(e)
	}
	sentinel := errors.New("undo")
	for _, undo := range []bool{true, false} {
		e = mgr.Within(b, rw, func(c context.Context) error {
			spec := sqlgraph.NewCreateSpec("ent_probe", &sqlgraph.FieldSpec{Column: "id", Type: field.TypeInt64})
			spec.SetField("label", field.TypeString, "ent")
			if err := sqlgraph.CreateNode(c, drv, spec); err != nil {
				return err
			}
			x, err := database.Current(c)
			if err != nil {
				return err
			}
			var id int64
			if err = x.QueryRow(c, "SELECT id FROM ent_probe").Scan(&id); err != nil {
				return err
			}
			if id == 0 || fmt.Sprint(id) != fmt.Sprint(spec.ID.Value) {
				return fmt.Errorf("ID %v != %v", spec.ID.Value, id)
			}
			if _, err = x.Exec(c, "INSERT INTO ent_probe(label) VALUES ('direct')"); err != nil {
				return err
			}
			tx, err := drv.Tx(c)
			if err != nil {
				return err
			}
			var rows es.Rows
			if err = tx.Query(c, "SELECT label AS name FROM ent_probe ORDER BY id", []any{}, &rows); err != nil {
				return err
			}
			names, err := rows.Columns()
			if err != nil || len(names) != 1 || names[0] != "name" {
				return fmt.Errorf("columns: %v %v", names, err)
			}
			var labels []string
			if err = es.ScanSlice(&rows, &labels); err != nil {
				return err
			}
			if err = rows.Close(); err != nil {
				return err
			}
			if len(labels) != 2 || labels[1] != "direct" {
				return fmt.Errorf("values: %v", labels)
			}
			if err = tx.Commit(); err != nil {
				return err
			}
			if _, err = set.Put(c, settings.Layer{Ref: ref}, "test.flag", []byte("true")); err != nil {
				return err
			}
			if err = rec.Record(c, audit.Record{Action: "test", Resource: "probe", Result: "ok", Trace: "sample"}); err != nil {
				return err
			}
			if undo {
				return sentinel
			}
			return nil
		})
		if undo && !errors.Is(e, sentinel) || !undo && e != nil {
			t.Fatal(e)
		}
		for table, count := range map[string]int{"ent_probe": 2, d.Table("pangolin_settings", "entries"): 1, d.Table("pangolin_audit", "records"): 1} {
			if undo {
				count = 0
			}
			var n int
			must(t, pool.QueryRow("SELECT COUNT(*) FROM "+table).Scan(&n))
			if n != count {
				t.Fatalf("%s count %d, want %d", table, n, count)
			}
		}
	}
	e = mgr.Within(b, rw, func(c context.Context) error {
		tx, err := drv.Tx(c)
		if err != nil {
			return err
		}
		if err = tx.Exec(c, "DELETE FROM ent_probe", nil, nil); err != nil {
			return err
		}
		if err = tx.Rollback(); err != nil {
			return err
		}
		if !errors.Is(tx.Commit(), sql.ErrTxDone) {
			t.Fatal("double commit")
		}
		return nil
	})
	if !errors.Is(e, uow.ErrRollbackOnly) {
		t.Fatalf("lost rollback: %v", e)
	}
	must(t, mgr.Within(b, uow.Options{Mode: uow.ReadOnly}, func(c context.Context) error {
		alias := `"into"`
		if d.Engine == database.EngineMySQL {
			alias = "`into`"
		}
		var rows es.Rows
		if err := drv.Query(c, "SELECT label AS "+alias+" FROM ent_probe", nil, &rows); err != nil {
			return err
		}
		defer rows.Close()
		cols, err := rows.Columns()
		if err != nil || len(cols) != 1 || cols[0] != "into" {
			t.Fatalf("quoted projection: %v %v", cols, err)
		}
		return rows.Err()
	}))
	e = mgr.Within(b, uow.Options{Mode: uow.ReadOnly}, func(c context.Context) error {
		return drv.Query(c, "INSERT INTO ent_probe(label) VALUES ('no') RETURNING id", nil, &es.Rows{})
	})
	if !errors.Is(e, uow.ErrReadOnly) {
		t.Fatal(e)
	}
	var n int
	must(t, pool.QueryRow("SELECT COUNT(*) FROM ent_probe").Scan(&n))
	if n != 2 {
		t.Fatal(n)
	}
	stressDriver(t, b, mgr, drv, pool, d.Engine)
}

func TestReviewEntQuotedIdentifiers(t *testing.T) {
	for _, q := range []string{`SELECT "into" FROM "logs"`, `SELECT "x"."for update" FROM "x"`, "SELECT `into` FROM logs", `SELECT 'not; a lock' AS sample`} {
		if !readQuery(q) {
			t.Errorf("misclassified ordinary projection %s", q)
		}
	}
	for _, q := range []string{`SELECT "for update" FROM "logs" FOR SHARE`, `SELECT 'it''s' FROM t FOR UPDATE`, `SELECT "into" FROM t; DELETE FROM t`, `SELECT 'unterminated`, `SELECT 1 /*! FOR UPDATE */`, `SELECT $$'$$ FOR UPDATE`, `SELECT 'a\'b'`, "SELECT `broken"} {
		if readQuery(q) {
			t.Errorf("untrusted read classification %s", q)
		}
	}
}
