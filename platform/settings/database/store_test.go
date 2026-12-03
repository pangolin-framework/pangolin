package database_test

import (
	"context"
	"encoding/json"
	"io/fs"
	"path/filepath"
	"testing"
	"time"

	dbport "github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/migration"
	"github.com/pangolin-framework/pangolin/persistence/sqlite"
	"github.com/pangolin-framework/pangolin/platform/cache"
	"github.com/pangolin-framework/pangolin/platform/settings"
	settingsdb "github.com/pangolin-framework/pangolin/platform/settings/database"
	"github.com/pangolin-framework/pangolin/security/keyring"
	"github.com/pangolin-framework/pangolin/security/scope"
)

type allowAll struct{}

func (allowAll) Authorize(context.Context, string) error { return nil }

type tenantProv struct{}

func (tenantProv) Kinds() []string { return []string{"tenant"} }
func (tenantProv) Resolve(_ context.Context, p scope.PrincipalRef, ref scope.ScopeRef) (scope.ScopeBinding, error) {
	return scope.ScopeBinding{Ref: ref, Principal: p, AuthorityRevision: "1"}, nil
}
func (tenantProv) Authorize(context.Context, scope.ScopeBinding, string) error { return nil }

func TestSQLiteSettingsStore(t *testing.T) {
	ctx := context.Background()
	res, err := sqlite.Open(sqlite.Config{
		Path:    filepath.Join(t.TempDir(), "settings.db"),
		MaxOpen: 2,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer res.Pool().Close()

	dialect := res.Dialect()
	runner, err := migration.New(res.Pool(), dialect, migration.JoinFS(map[string]fs.FS{
		"settings": settingsdb.MigrationsFor(dialect.Engine),
	}), 4300002, 5000000)
	if err != nil {
		t.Fatal(err)
	}
	if err := runner.Apply(ctx, []migration.ModuleMigrations{{Module: "settings", Directory: "settings"}}); err != nil {
		t.Fatal(err)
	}

	var published []settings.Change
	store, err := settingsdb.NewStore(res.Pool(), dialect, settings.PublisherFunc(func(_ context.Context, ch settings.Change) error {
		published = append(published, ch)
		return nil
	}))
	if err != nil {
		t.Fatal(err)
	}
	krStore, err := keyring.NewMemoryStore()
	if err != nil {
		t.Fatal(err)
	}
	krMgr, err := keyring.NewManager(krStore, keyring.WithAutoInit(map[string]keyring.Algorithm{
		keyring.PurposeSettingsEncryption: keyring.AlgAES256GCM,
	}))
	if err != nil {
		t.Fatal(err)
	}
	enc, err := keyring.NewAESGCMEncryptor(krMgr, true)
	if err != nil {
		t.Fatal(err)
	}

	reg, err := scope.NewRegistry(func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{Kind: "user", ID: "alice"}, "t1", true
	}, tenantProv{})
	if err != nil {
		t.Fatal(err)
	}
	tCtx, err := reg.Bind(ctx, scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"})
	if err != nil {
		t.Fatal(err)
	}

	// Simulate two separate nodes sharing the same DB with separate caches.
	c1, _ := cache.NewMemory("app", "v", 32)
	c2, _ := cache.NewMemory("app", "v", 32)
	defs := []settings.Definition{
		{Key: "theme", Default: json.RawMessage(`"light"`), Inherit: true},
		{Key: "webhook.secret", Default: json.RawMessage(`""`), Inherit: true, Encrypted: true},
	}
	node1, err := settings.NewWithOptions(store, c1, nil, time.Hour, settings.WithEncryptor(enc, ""), settings.WithDefinitions(defs...))
	if err != nil {
		t.Fatal(err)
	}
	node2, err := settings.NewWithOptions(store, c2, nil, time.Hour, settings.WithEncryptor(enc, ""), settings.WithDefinitions(defs...))
	if err != nil {
		t.Fatal(err)
	}

	// Prime cache on node2.
	r0, err := node2.Resolve(tCtx, "theme")
	if err != nil || string(r0.Value) != `"light"` {
		t.Fatalf("initial Resolve = (%+v, %v)", r0, err)
	}

	// Node1 updates global and tenant values.
	if _, err := node1.UpdateLayer(tCtx, allowAll{}, settings.LayerGlobal, "theme", json.RawMessage(`"solar"`)); err != nil {
		t.Fatal(err)
	}
	if _, err := node1.Update(tCtx, allowAll{}, "theme", json.RawMessage(`"dark"`)); err != nil {
		t.Fatal(err)
	}
	if _, err := node1.Update(tCtx, allowAll{}, "webhook.secret", json.RawMessage(`"whsec_123"`)); err != nil {
		t.Fatal(err)
	}

	// Node2 immediately sees the new version without waiting for cache TTL.
	r1, err := node2.Resolve(tCtx, "theme")
	if err != nil || string(r1.Value) != `"dark"` {
		t.Fatalf("node2 Resolve after node1 update = (%+v, %v)", r1, err)
	}
	rSec, err := node2.Resolve(tCtx, "webhook.secret")
	if err != nil || string(rSec.Value) != `"whsec_123"` {
		t.Fatalf("node2 Resolve secret = (%+v, %v)", rSec, err)
	}

	// Delete tenant override on node1 -> node2 falls back to global "solar".
	if _, err := node1.Delete(tCtx, allowAll{}, "theme"); err != nil {
		t.Fatal(err)
	}
	r2, err := node2.Resolve(tCtx, "theme")
	if err != nil || string(r2.Value) != `"solar"` {
		t.Fatalf("node2 Resolve after delete = (%+v, %v)", r2, err)
	}
	if len(published) != 4 {
		t.Fatalf("expected 4 change notifications, got %d", len(published))
	}
}

func TestMigrationsForReturnsAllEngines(t *testing.T) {
	for _, eng := range []dbport.Engine{dbport.EnginePostgres, dbport.EngineMySQL, dbport.EngineSQLite} {
		entries, err := fs.ReadDir(settingsdb.MigrationsFor(eng), ".")
		if err != nil || len(entries) == 0 {
			t.Fatalf("MigrationsFor(%s) = (%v, %v)", eng, entries, err)
		}
	}
}
