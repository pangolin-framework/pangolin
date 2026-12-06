package database_test

import (
	"context"
	"errors"
	"io/fs"
	"path/filepath"
	"testing"
	"time"

	dbport "github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/migration"
	"github.com/pangolin-framework/pangolin/persistence/sqlite"
	"github.com/pangolin-framework/pangolin/persistence/tenantdb"
	tdbstore "github.com/pangolin-framework/pangolin/persistence/tenantdb/database"
)

func TestTenantDBStoreSQLite(t *testing.T) {
	for _, eng := range []dbport.Engine{dbport.EnginePostgres, dbport.EngineMySQL, dbport.EngineSQLite} {
		entries, err := fs.ReadDir(tdbstore.MigrationsFor(eng), ".")
		if err != nil || len(entries) != 2 {
			t.Fatalf("migrations %s: %v %v", eng, entries, err)
		}
	}
	mysqlV051, err := fs.ReadFile(tdbstore.MigrationsFor(dbport.EngineMySQL), "4800014_tenantdb_v051.sql")
	if err != nil || len(mysqlV051) == 0 {
		t.Fatalf("missing mysql v051 migration: %v", err)
	}
	if _, err := tdbstore.NewStore(nil, dbport.SQLiteDialect); !errors.Is(err, tenantdb.ErrInvalid) {
		t.Fatal(err)
	}
	res, err := sqlite.Open(sqlite.Config{Path: filepath.Join(t.TempDir(), "tdb.db"), MaxOpen: 2})
	if err != nil {
		t.Fatal(err)
	}
	defer res.Pool().Close()
	d := res.Dialect()
	mig, _ := migration.New(res.Pool(), d, migration.JoinFS(map[string]fs.FS{"tdb": tdbstore.MigrationsFor(d.Engine)}), 4800014, 5000000)
	if err := mig.Apply(context.Background(), []migration.ModuleMigrations{{Module: "tdb", Directory: "tdb"}}); err != nil {
		t.Fatal(err)
	}
	st, _ := tdbstore.NewStore(res.Pool(), d)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Microsecond)

	rec := tenantdb.Record{TenantID: "t1", Driver: dbport.EnginePostgres, EncryptedDSN: "pgk1:abc", State: tenantdb.StateActive, UpdatedAt: now}
	if err := st.Upsert(ctx, rec); err != nil {
		t.Fatal(err)
	}
	rec.State = tenantdb.StateDisabled
	if err := st.Upsert(ctx, rec); err != nil {
		t.Fatal(err)
	}
	if got, ok, err := st.Get(ctx, "t1"); err != nil || !ok || got.State != tenantdb.StateDisabled {
		t.Fatalf("Get: %+v %v %v", got, ok, err)
	}
	if _, ok, err := st.Get(ctx, "missing"); err != nil || ok {
		t.Fatal("expected missing")
	}
	if list, err := st.List(ctx); err != nil || len(list) != 1 {
		t.Fatalf("List: %+v %v", list, err)
	}
	if err := st.Delete(ctx, "t1"); err != nil {
		t.Fatal(err)
	}
	if err := st.Delete(ctx, "t1"); !errors.Is(err, tenantdb.ErrNotFound) {
		t.Fatalf("expected ErrNotFound, got %v", err)
	}

	_ = res.Pool().Close()
	_ = st.Upsert(ctx, rec)
	_, _, _ = st.Get(ctx, "t1")
	_, _ = st.List(ctx)
	_ = st.Delete(ctx, "t1")
}
