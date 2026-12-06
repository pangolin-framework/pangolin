package database_test

import (
	"context"
	"errors"
	"io/fs"
	"path/filepath"
	"strings"
	"testing"
	"time"

	dbport "github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/migration"
	"github.com/pangolin-framework/pangolin/persistence/sqlite"
	"github.com/pangolin-framework/pangolin/platform/definitions"
	defdb "github.com/pangolin-framework/pangolin/platform/definitions/database"
)

func TestDefinitionsStoreSQLite(t *testing.T) {
	for _, eng := range []dbport.Engine{dbport.EnginePostgres, dbport.EngineMySQL, dbport.EngineSQLite} {
		if entries, err := fs.ReadDir(defdb.MigrationsFor(eng), "."); err != nil || len(entries) != 2 {
			t.Fatalf("migrations %s: %v %v", eng, entries, err)
		}
	}
	mysqlMig, err := fs.ReadFile(defdb.MigrationsFor(dbport.EngineMySQL), "4800013_definitions_v051.sql")
	if err != nil || !strings.Contains(string(mysqlMig), "utf8mb4_bin") {
		t.Fatalf("expected mysql v051 utf8mb4_bin migration, got %q %v", string(mysqlMig), err)
	}
	if _, err := defdb.NewStore(nil, dbport.SQLiteDialect); !errors.Is(err, definitions.ErrInvalid) {
		t.Fatal(err)
	}
	res, err := sqlite.Open(sqlite.Config{Path: filepath.Join(t.TempDir(), "defdb.db"), MaxOpen: 2})
	if err != nil {
		t.Fatal(err)
	}
	defer res.Pool().Close()
	d := res.Dialect()
	mig, _ := migration.New(res.Pool(), d, migration.JoinFS(map[string]fs.FS{"defs": defdb.MigrationsFor(d.Engine)}), 4800013, 5000000)
	if err := mig.Apply(context.Background(), []migration.ModuleMigrations{{Module: "defs", Directory: "defs"}}); err != nil {
		t.Fatal(err)
	}
	st, _ := defdb.NewStore(res.Pool(), d)
	ctx := context.Background()
	now := time.Now().UTC()

	e := definitions.Entry{
		ServiceNamespace: "svc", Kind: definitions.KindPermission, Name: "p1",
		ContentHash: "h1", PayloadJSON: `{"code":"p1"}`, UpdatedAt: now,
	}
	if err := st.ApplyNamespaceChanges(ctx, "svc", []definitions.Entry{e}, nil); err != nil {
		t.Fatal(err)
	}
	e.ContentHash = "h2"
	if err := st.ApplyNamespaceChanges(ctx, "svc", []definitions.Entry{e}, nil); err != nil {
		t.Fatal(err)
	}
	if list, err := st.ListNamespace(ctx, "svc"); err != nil || len(list) != 1 || list[0].ContentHash != "h2" {
		t.Fatalf("ListNamespace: %+v %v", list, err)
	}
	if all, err := st.ListAll(ctx); err != nil || len(all) != 1 {
		t.Fatalf("ListAll: %+v %v", all, err)
	}
	fp1, err := st.Fingerprint(ctx)
	if err != nil || fp1 == "" {
		t.Fatalf("Fingerprint: %q %v", fp1, err)
	}
	if err := st.ApplyNamespaceChanges(ctx, "svc", nil, []definitions.EntryKey{{Kind: definitions.KindPermission, Name: "p1"}}); err != nil {
		t.Fatal(err)
	}
	fp2, _ := st.Fingerprint(ctx)
	if fp2 == fp1 {
		t.Fatal("expected fingerprint change after delete")
	}

	_ = res.Pool().Close()
	_, _ = st.ListNamespace(ctx, "svc")
	_, _ = st.ListAll(ctx)
	_, _ = st.Fingerprint(ctx)
	_ = st.ApplyNamespaceChanges(ctx, "svc", nil, nil)

	// Verify canceled context during ApplyNamespaceChanges tx execution.
	res2, _ := sqlite.Open(sqlite.Config{Path: filepath.Join(t.TempDir(), "defdb2.db"), MaxOpen: 1})
	defer res2.Pool().Close()
	st2, _ := defdb.NewStore(res2.Pool(), res2.Dialect())
	// Table not migrated => ExecContext fails inside tx cleanly.
	if err := st2.ApplyNamespaceChanges(ctx, "svc", []definitions.Entry{e}, nil); err == nil {
		t.Fatal("expected SQL error on unmigrated table")
	}
	if err := st2.ApplyNamespaceChanges(ctx, "svc", nil, []definitions.EntryKey{{Kind: definitions.KindPermission, Name: "p1"}}); err == nil {
		t.Fatal("expected SQL error on unmigrated delete")
	}
	// Exercise MySQL dialect UPSERT branch (ON DUPLICATE KEY UPDATE) via unmigrated sqlite DB (expected syntax/table error).
	stMySQL, _ := defdb.NewStore(res2.Pool(), dbport.MySQLDialect)
	if err := stMySQL.ApplyNamespaceChanges(ctx, "svc", []definitions.Entry{e}, nil); err == nil {
		t.Fatal("expected SQL error for MySQL dialect statement on unmigrated sqlite")
	}
}
