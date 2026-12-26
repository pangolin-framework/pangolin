package objectmetadata_test

import (
	"context"
	"errors"
	"io/fs"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/modules/objectmetadata"
	omdb "github.com/pangolin-framework/pangolin/modules/objectmetadata/database"
	dbport "github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/migration"
	"github.com/pangolin-framework/pangolin/persistence/sqlite"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/security/scope"
)

func TestObjectMetadataLifecycleBatchLookupAndExistsSQL(t *testing.T) {
	ctx := context.Background()
	res, err := sqlite.Open(sqlite.Config{Path: filepath.Join(t.TempDir(), "om.db"), MaxOpen: 4})
	if err != nil {
		t.Fatal(err)
	}
	db := res.Pool()
	t.Cleanup(func() { _ = db.Close() })

	runner, err := migration.New(db, dbport.SQLiteDialect, migration.JoinFS(map[string]fs.FS{
		"om": omdb.MigrationsFor(dbport.EngineSQLite),
	}), 4960004, 5000000)
	if err != nil {
		t.Fatal(err)
	}
	if err := runner.Apply(ctx, []migration.ModuleMigrations{{Module: "om", Directory: "om"}}); err != nil {
		t.Fatal(err)
	}
	reg := objectmetadata.NewRegistry()
	if err := reg.Register(objectmetadata.NamespaceDefinition{
		Namespace:        "erp.sync",
		AppliesTo:        []string{"order"},
		MaxKeysPerObject: 3,
		Keys: map[string]objectmetadata.KeyDefinition{
			"external_id": {Kind: objectmetadata.KindString, MaxLength: 64},
			"retry_count": {Kind: objectmetadata.KindInt},
			"enabled":     {Kind: objectmetadata.KindBool},
			"state":       {Kind: objectmetadata.KindEnum, Enum: []string{"pending", "done"}},
			"synced_at":   {Kind: objectmetadata.KindRFC3339},
		},
	}); err != nil {
		t.Fatal(err)
	}
	if err := reg.Seal(); err != nil {
		t.Fatal(err)
	}

	clk := clock.NewFake(time.Date(2026, 12, 25, 0, 0, 0, 0, time.UTC))
	store, err := omdb.NewStore(db, dbport.SQLiteDialect, reg, clk)
	if err != nil {
		t.Fatal(err)
	}
	mgr, _ := uow.NewManager(res, uow.DefaultOptions{
		DefaultTimeout:      5 * time.Second,
		CleanupTimeout:      2 * time.Second,
		HookTimeout:         2 * time.Second,
		MaxRequiresNewDepth: 2,
		DefaultIsolation:    uow.Serializable,
	})
	idFn := func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{Kind: "user", ID: "alice"}, "t-alpha", true
	}
	sReg, _ := scope.NewRegistry(idFn, scope.TenantScopeProvider{Identity: idFn})
	alphaCtx, _ := sReg.Bind(ctx, scope.ScopeRef{TenantID: "t-alpha", Kind: "tenant", ID: "t-alpha"})

	err = mgr.Within(alphaCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
		if err := store.SetBatch(txCtx, "order", "ord-1", "erp.sync", map[string]string{
			"external_id": "ERP-99",
			"retry_count": "2",
			"enabled":     "true",
		}); err != nil {
			return err
		}
		if err := store.Set(txCtx, "order", "ord-2", "erp.sync", "external_id", "ERP-100"); err != nil {
			return err
		}
		return nil
	})
	if err != nil {
		t.Fatalf("SetBatch: %v", err)
	}

	// Undeclared key fails closed.
	err = mgr.Within(alphaCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
		return store.Set(txCtx, "order", "ord-1", "erp.sync", "bogus", "x")
	})
	if !errors.Is(err, objectmetadata.ErrUnregistered) {
		t.Fatalf("undeclared key = %v, want ErrUnregistered", err)
	}

	// MaxKeysPerObject enforced.
	err = mgr.Within(alphaCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
		return store.Set(txCtx, "order", "ord-1", "erp.sync", "state", "pending")
	})
	if !errors.Is(err, objectmetadata.ErrLimitExceed) {
		t.Fatalf("max keys = %v, want ErrLimitExceed", err)
	}

	// BatchLookup returns both objects in a single query.
	batch, err := store.BatchLookup(alphaCtx, "order", []string{"ord-1", "ord-2"}, "erp.sync")
	if err != nil || len(batch["ord-1"]) != 3 || len(batch["ord-2"]) != 1 {
		t.Fatalf("BatchLookup = (%v, %v)", batch, err)
	}
	// ListByNamespace & GetUsage.
	listed, err := store.ListByNamespace(alphaCtx, "order", "erp.sync", 10, 0)
	if err != nil || len(listed) != 4 {
		t.Fatalf("ListByNamespace = (%d, %v)", len(listed), err)
	}
	stats, err := store.GetUsage(alphaCtx, "order")
	if err != nil || len(stats) == 0 {
		t.Fatalf("GetUsage = (%v, %v)", stats, err)
	}
	// PurgeOrphans removes ord-2 when only ord-1 remains.
	err = mgr.Within(alphaCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
		deleted, pErr := store.PurgeOrphans(txCtx, "order", []string{"ord-1"})
		if pErr != nil || deleted != 1 {
			t.Fatalf("PurgeOrphans = (%d, %v), want (1, nil)", deleted, pErr)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	// ExistsSubquery syntax sanity and adversarial input rejections.
	owner := scope.ScopeRef{TenantID: "t-alpha", Kind: "tenant", ID: "t-alpha"}
	sqlClause, args, err := objectmetadata.ExistsSubquery(dbport.PostgresDialect, owner, "order", "o.id", "erp.sync", "external_id", "ERP-99", 2)
	if err != nil || !strings.Contains(sqlClause, "EXISTS") || !strings.Contains(sqlClause, "$2") || len(args) != 7 {
		t.Fatalf("ExistsSubquery PG = (%q, %v, %v)", sqlClause, args, err)
	}
	myClause, myArgs, err := objectmetadata.ExistsSubquery(dbport.MySQLDialect, owner, "order", "o.id", "erp.sync", "external_id", "ERP-99", 1)
	if err != nil || !strings.Contains(myClause, "?") || len(myArgs) != 7 {
		t.Fatalf("ExistsSubquery MySQL = (%q, %v, %v)", myClause, myArgs, err)
	}
	for _, tc := range []struct {
		name  string
		owner scope.ScopeRef
		expr  string
		ns    string
		val   string
		idx   int
	}{
		{"sqli-expr", owner, "o.id OR 1=1; --", "erp.sync", "v", 1},
		{"empty-expr", owner, "", "erp.sync", "v", 1},
		{"bad-owner", scope.ScopeRef{}, "o.id", "erp.sync", "v", 1},
		{"bad-ns", owner, "o.id", "BAD.NS", "v", 1},
		{"bad-idx", owner, "o.id", "erp.sync", "v", 0},
		{"oversized-val", owner, "o.id", "erp.sync", strings.Repeat("x", objectmetadata.MaxValueLength+1), 1},
	} {
		if _, _, err := objectmetadata.ExistsSubquery(dbport.SQLiteDialect, tc.owner, "order", tc.expr, tc.ns, "external_id", tc.val, tc.idx); !errors.Is(err, objectmetadata.ErrInvalid) && !errors.Is(err, scope.ErrInvalid) {
			t.Fatalf("ExistsSubquery(%s) = %v, want invalid", tc.name, err)
		}
	}
	// Real SQLite query execution using ExistsSubquery.
	if _, err := db.ExecContext(ctx, `CREATE TABLE test_orders (id TEXT PRIMARY KEY)`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO test_orders (id) VALUES ('ord-1'), ('ord-2')`); err != nil {
		t.Fatal(err)
	}
	sqClause, sqArgs, err := objectmetadata.ExistsSubquery(dbport.SQLiteDialect, owner, "order", "o.id", "erp.sync", "external_id", "ERP-99", 1)
	if err != nil {
		t.Fatal(err)
	}
	var matchedID string
	if err := db.QueryRowContext(ctx, "SELECT o.id FROM test_orders o WHERE "+sqClause, sqArgs...).Scan(&matchedID); err != nil || matchedID != "ord-1" {
		t.Fatalf("SQLite ExistsSubquery query = (%q, %v), want ord-1", matchedID, err)
	}
	for _, eng := range []dbport.Engine{dbport.EnginePostgres, dbport.EngineMySQL, dbport.EngineSQLite} {
		entries, err := fs.ReadDir(omdb.MigrationsFor(eng), ".")
		if err != nil || len(entries) != 1 {
			t.Fatalf("MigrationsFor(%s) = (%v, %v)", eng, entries, err)
		}
	}
}
