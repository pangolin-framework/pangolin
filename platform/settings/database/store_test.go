package database_test

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"path/filepath"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/clock"
	dbport "github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/migration"
	"github.com/pangolin-framework/pangolin/persistence/sqlite"
	"github.com/pangolin-framework/pangolin/persistence/uow"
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

func openMigratedSQLiteStore(t *testing.T, pub settings.Publisher) (*settingsdb.Store, func()) {
	t.Helper()
	ctx := context.Background()
	res, err := sqlite.Open(sqlite.Config{
		Path:    filepath.Join(t.TempDir(), "settings.db"),
		MaxOpen: 2,
	})
	if err != nil {
		t.Fatal(err)
	}
	dialect := res.Dialect()
	runner, err := migration.New(res.Pool(), dialect, migration.JoinFS(map[string]fs.FS{
		"settings": settingsdb.MigrationsFor(dialect.Engine),
	}), 4300003, 5000000)
	if err != nil {
		res.Pool().Close()
		t.Fatal(err)
	}
	if err := runner.Apply(ctx, []migration.ModuleMigrations{{Module: "settings", Directory: "settings"}}); err != nil {
		res.Pool().Close()
		t.Fatal(err)
	}
	store, err := settingsdb.NewStore(res.Pool(), dialect, pub)
	if err != nil {
		res.Pool().Close()
		t.Fatal(err)
	}
	return store, func() { _ = res.Pool().Close() }
}

func TestStoreCRUDAndErrorPaths(t *testing.T) {
	// NewStore nil DB.
	if _, err := settingsdb.NewStore(nil, dbport.Dialect{}, nil); !errors.Is(err, settings.ErrInvalid) {
		t.Fatalf("NewStore(nil) = %v, want ErrInvalid", err)
	}

	pubErr := errors.New("publish boom")
	var failPublish bool
	store, cleanup := openMigratedSQLiteStore(t, settings.PublisherFunc(func(context.Context, settings.Change) error {
		if failPublish {
			return pubErr
		}
		return nil
	}))
	defer cleanup()

	fixedNow := time.Date(2026, 5, 1, 12, 0, 0, 0, time.UTC)
	store.Clock = clock.NewFake(fixedNow)

	ctx := context.Background()
	globalLayer := settings.Layer{}
	tenantLayer := settings.Layer{Ref: scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"}}
	userLayer := settings.Layer{
		Ref:  scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"},
		User: scope.PrincipalRef{Kind: "user", ID: "u1"},
	}
	otherTenant := settings.Layer{Ref: scope.ScopeRef{TenantID: "t2", Kind: "tenant", ID: "t2"}}

	// Put insert + Put in-place update (affected > 0).
	v1, err := store.Put(ctx, globalLayer, "k1", json.RawMessage(`"g1"`))
	if err != nil || v1 == 0 {
		t.Fatalf("Put global insert = (%d, %v)", v1, err)
	}
	v2, err := store.Put(ctx, globalLayer, "k1", json.RawMessage(`"g2"`))
	if err != nil || v2 <= v1 {
		t.Fatalf("Put global update = (%d, %v)", v2, err)
	}
	if _, err := store.Put(ctx, tenantLayer, "k1", json.RawMessage(`"t1v"`)); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Put(ctx, userLayer, "k1", json.RawMessage(`"u1v"`)); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Put(ctx, otherTenant, "k1", json.RawMessage(`"t2v"`)); err != nil {
		t.Fatal(err)
	}

	// Read directly (including layer order and filtering out non-requested otherTenant).
	snap, err := store.Read(ctx, []settings.Layer{userLayer, tenantLayer, globalLayer}, "k1")
	if err != nil {
		t.Fatalf("Read = %v", err)
	}
	if len(snap.Values) != 3 || string(snap.Values[0]) != `"u1v"` || string(snap.Values[1]) != `"t1v"` || string(snap.Values[2]) != `"g2"` {
		t.Fatalf("unexpected Read snapshot: %+v", snap)
	}

	// ReadDetailed with empty layers returns version and empty ByLayer.
	dsEmpty, err := store.ReadDetailed(ctx, nil, "k1")
	if err != nil || dsEmpty.Version == 0 || len(dsEmpty.ByLayer) != 0 {
		t.Fatalf("ReadDetailed empty layers = (%+v, %v)", dsEmpty, err)
	}

	// Publisher error on Put and Delete still returns persisted version + error.
	failPublish = true
	if v, err := store.Put(ctx, tenantLayer, "k1", json.RawMessage(`"t1v2"`)); v == 0 || !errors.Is(err, pubErr) {
		t.Fatalf("Put publish err = (%d, %v)", v, err)
	}
	if v, err := store.Delete(ctx, tenantLayer, "k1"); v == 0 || !errors.Is(err, pubErr) {
		t.Fatalf("Delete publish err = (%d, %v)", v, err)
	}
	failPublish = false

	// Validation errors on Read / ReadDetailed / Put / Delete.
	var nilStore *settingsdb.Store
	if _, err := nilStore.Read(ctx, []settings.Layer{globalLayer}, "k1"); !errors.Is(err, settings.ErrInvalid) {
		t.Fatalf("nilStore.Read = %v", err)
	}
	if _, err := store.ReadDetailed(nil, []settings.Layer{globalLayer}, "k1"); !errors.Is(err, settings.ErrInvalid) {
		t.Fatalf("ReadDetailed nil ctx = %v", err)
	}
	if _, err := store.ReadDetailed(ctx, []settings.Layer{globalLayer}, ""); !errors.Is(err, settings.ErrInvalid) {
		t.Fatalf("ReadDetailed empty key = %v", err)
	}
	badRefLayer := settings.Layer{Ref: scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: ""}}
	badUserLayer := settings.Layer{Ref: tenantLayer.Ref, User: scope.PrincipalRef{Kind: "alien", ID: "u1"}}
	badUserNoRef := settings.Layer{User: scope.PrincipalRef{Kind: "user", ID: "u1"}}
	for _, bl := range []settings.Layer{badRefLayer, badUserLayer, badUserNoRef} {
		if _, err := store.Put(ctx, bl, "k1", json.RawMessage(`1`)); !errors.Is(err, settings.ErrInvalid) {
			t.Fatalf("Put bad layer %+v = %v", bl, err)
		}
		if _, err := store.Delete(ctx, bl, "k1"); !errors.Is(err, settings.ErrInvalid) {
			t.Fatalf("Delete bad layer %+v = %v", bl, err)
		}
	}
	if _, err := store.Put(ctx, globalLayer, "k1", json.RawMessage(`{invalid`)); !errors.Is(err, settings.ErrInvalid) {
		t.Fatalf("Put invalid json = %v", err)
	}

	// Canceled context on ReadDetailed / Put / Delete.
	canceledCtx, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := store.ReadDetailed(canceledCtx, []settings.Layer{globalLayer}, "k1"); !errors.Is(err, context.Canceled) {
		t.Fatalf("ReadDetailed canceled = %v", err)
	}
	if _, err := store.Put(canceledCtx, globalLayer, "k1", json.RawMessage(`1`)); !errors.Is(err, context.Canceled) {
		t.Fatalf("Put canceled = %v", err)
	}
	if _, err := store.Delete(canceledCtx, globalLayer, "k1"); !errors.Is(err, context.Canceled) {
		t.Fatalf("Delete canceled = %v", err)
	}

	// DB error paths: dropped entries table, missing meta row, dropped meta table, closed DB.
	s2, cleanup2 := openMigratedSQLiteStore(t, nil)
	defer cleanup2()
	if _, err := s2.DB.ExecContext(ctx, "DROP TABLE pangolin_settings_entries"); err != nil {
		t.Fatal(err)
	}
	if _, err := s2.ReadDetailed(ctx, []settings.Layer{globalLayer}, "k1"); err == nil {
		t.Fatal("expected ReadDetailed error after dropping entries table")
	}
	if _, err := s2.Put(ctx, globalLayer, "k1", json.RawMessage(`1`)); err == nil {
		t.Fatal("expected Put error after dropping entries table")
	}
	if _, err := s2.Delete(ctx, globalLayer, "k1"); err == nil {
		t.Fatal("expected Delete error after dropping entries table")
	}

	s3, cleanup3 := openMigratedSQLiteStore(t, nil)
	defer cleanup3()
	if _, err := s3.DB.ExecContext(ctx, "DELETE FROM pangolin_settings_meta"); err != nil {
		t.Fatal(err)
	}
	if _, err := s3.ReadDetailed(ctx, []settings.Layer{globalLayer}, "k1"); err == nil {
		t.Fatal("expected ReadDetailed error with missing meta row")
	}
	if _, err := s3.Put(ctx, globalLayer, "k1", json.RawMessage(`1`)); err == nil {
		t.Fatal("expected Put error with missing meta row")
	}
	if _, err := s3.Delete(ctx, globalLayer, "k1"); err == nil {
		t.Fatal("expected Delete error with missing meta row")
	}

	s4, cleanup4 := openMigratedSQLiteStore(t, nil)
	defer cleanup4()
	if _, err := s4.DB.ExecContext(ctx, "DROP TABLE pangolin_settings_meta"); err != nil {
		t.Fatal(err)
	}
	if _, err := s4.Put(ctx, globalLayer, "k1", json.RawMessage(`1`)); err == nil {
		t.Fatal("expected Put error after dropping meta table")
	}
	if _, err := s4.Delete(ctx, globalLayer, "k1"); err == nil {
		t.Fatal("expected Delete error after dropping meta table")
	}

	// Closed DB triggers BeginTx error.
	s5, _ := openMigratedSQLiteStore(t, nil)
	_ = s5.DB.Close()
	if _, err := s5.Put(ctx, globalLayer, "k1", json.RawMessage(`1`)); err == nil {
		t.Fatal("expected Put error on closed DB")
	}
	if _, err := s5.Delete(ctx, globalLayer, "k1"); err == nil {
		t.Fatal("expected Delete error on closed DB")
	}
}

func TestSettingsStoreConcurrencyAndMySQLDialect(t *testing.T) {
	ctx := context.Background()
	res, err := sqlite.Open(sqlite.Config{
		Path:    filepath.Join(t.TempDir(), "settings_conc.db"),
		MaxOpen: 4,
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
	store, err := settingsdb.NewStore(res.Pool(), dialect, nil)
	if err != nil {
		t.Fatal(err)
	}

	// Seed 20 distinct tenants and verify SQL filtering returns ONLY the requested layers (including duplicate layers deduplicated).
	for i := 0; i < 20; i++ {
		tid := "tenant-" + string(rune('a'+i))
		l := settings.Layer{Ref: scope.ScopeRef{TenantID: tid, Kind: "tenant", ID: tid}}
		if _, err := store.Put(ctx, l, "shared.key", json.RawMessage(`"`+tid+`"`)); err != nil {
			t.Fatal(err)
		}
	}
	wantA := settings.Layer{Ref: scope.ScopeRef{TenantID: "tenant-a", Kind: "tenant", ID: "tenant-a"}}
	wantB := settings.Layer{Ref: scope.ScopeRef{TenantID: "tenant-b", Kind: "tenant", ID: "tenant-b"}}
	ds, err := store.ReadDetailed(ctx, []settings.Layer{wantA, wantA, wantB}, "shared.key")
	if err != nil || len(ds.ByLayer) != 2 || string(ds.ByLayer[wantA]) != `"tenant-a"` || string(ds.ByLayer[wantB]) != `"tenant-b"` {
		t.Fatalf("filtered ReadDetailed = (%+v, %v)", ds, err)
	}

	// Barrier concurrency: interleaved Put + Delete + ReadDetailed with consistent meta-first lock ordering.
	start := make(chan struct{})
	errCh := make(chan error, 6)
	for i := 0; i < 6; i++ {
		go func(id int) {
			<-start
			l := settings.Layer{Ref: scope.ScopeRef{TenantID: "t-race", Kind: "tenant", ID: "t-race"}}
			for j := 0; j < 10; j++ {
				switch id % 3 {
				case 0:
					if _, err := store.Put(ctx, l, "race.key", json.RawMessage(`"v"`)); err != nil {
						errCh <- err
						return
					}
				case 1:
					if _, err := store.Delete(ctx, l, "race.key"); err != nil {
						errCh <- err
						return
					}
				default:
					if _, err := store.ReadDetailed(ctx, []settings.Layer{l, {}}, "race.key"); err != nil {
						errCh <- err
						return
					}
				}
			}
			errCh <- nil
		}(i)
	}
	close(start)
	for i := 0; i < 6; i++ {
		if err := <-errCh; err != nil {
			t.Fatal(err)
		}
	}

	// Exercise MySQL dialect branch on Put.
	mysqlSt, _ := settingsdb.NewStore(res.Pool(), dbport.Dialect{Engine: dbport.EngineMySQL}, nil)
	_, _ = mysqlSt.Put(ctx, settings.Layer{}, "mysql.key", json.RawMessage(`1`))
}

func TestSettingsStoreRunAtomicStandaloneUOWAndErrors(t *testing.T) {
	ctx := context.Background()
	var published []settings.Change
	var pubErr error
	pub := settings.PublisherFunc(func(_ context.Context, ch settings.Change) error {
		published = append(published, ch)
		return pubErr
	})
	store, cleanup := openMigratedSQLiteStore(t, pub)
	defer cleanup()

	// Validation & canceled context.
	var nilStore *settingsdb.Store
	if err := nilStore.RunAtomic(ctx, func(settings.WritableProvider) error { return nil }); !errors.Is(err, settings.ErrInvalid) {
		t.Fatalf("nilStore.RunAtomic = %v", err)
	}
	if err := store.RunAtomic(nil, func(settings.WritableProvider) error { return nil }); !errors.Is(err, settings.ErrInvalid) {
		t.Fatalf("RunAtomic(nil ctx) = %v", err)
	}
	if err := store.RunAtomic(ctx, nil); !errors.Is(err, settings.ErrInvalid) {
		t.Fatalf("RunAtomic(nil fn) = %v", err)
	}
	cctx, cancel := context.WithCancel(ctx)
	cancel()
	if err := store.RunAtomic(cctx, func(settings.WritableProvider) error { return nil }); !errors.Is(err, context.Canceled) {
		t.Fatalf("RunAtomic(canceled) = %v", err)
	}

	// Standalone atomic commit with Read/ReadDetailed/Put/Delete and invalid tx arg guards.
	l := settings.Layer{}
	if err := store.RunAtomic(ctx, func(tx settings.WritableProvider) error {
		if _, err := tx.Put(ctx, l, "a", json.RawMessage(`"1"`)); err != nil {
			return err
		}
		if _, err := tx.Put(ctx, l, "b", json.RawMessage(`"2"`)); err != nil {
			return err
		}
		snap, err := tx.Read(ctx, []settings.Layer{l}, "a")
		if err != nil || string(snap.Values[0]) != `"1"` {
			t.Fatalf("tx.Read = (%+v, %v)", snap, err)
		}
		if _, err := tx.Delete(ctx, l, "b"); err != nil {
			return err
		}
		if _, err := tx.Read(nil, []settings.Layer{l}, "a"); !errors.Is(err, settings.ErrInvalid) {
			t.Fatalf("tx.Read(nil) = %v", err)
		}
		if _, err := tx.ReadDetailed(ctx, []settings.Layer{l}, ""); !errors.Is(err, settings.ErrInvalid) {
			t.Fatalf("tx.ReadDetailed(empty) = %v", err)
		}
		if _, err := tx.Put(ctx, l, "", json.RawMessage(`1`)); !errors.Is(err, settings.ErrInvalid) {
			t.Fatalf("tx.Put(empty) = %v", err)
		}
		if _, err := tx.Delete(ctx, l, ""); !errors.Is(err, settings.ErrInvalid) {
			t.Fatalf("tx.Delete(empty) = %v", err)
		}
		return nil
	}); err != nil {
		t.Fatalf("standalone RunAtomic commit: %v", err)
	}
	if len(published) != 3 {
		t.Fatalf("expected 3 published changes, got %d", len(published))
	}

	// Standalone rollback on error.
	published = nil
	boom := errors.New("abort")
	if err := store.RunAtomic(ctx, func(tx settings.WritableProvider) error {
		if _, err := tx.Put(ctx, l, "a", json.RawMessage(`"mutated"`)); err != nil {
			return err
		}
		return boom
	}); !errors.Is(err, boom) {
		t.Fatalf("standalone RunAtomic rollback = %v", err)
	}
	if len(published) != 0 {
		t.Fatalf("rolled back tx published %d", len(published))
	}
	ds, _ := store.ReadDetailed(ctx, []settings.Layer{l}, "a")
	if string(ds.ByLayer[l]) != `"1"` {
		t.Fatalf("rollback did not preserve a: %s", string(ds.ByLayer[l]))
	}

	// Round 1 P1 #2: txProvider.Read must return dense slice (no nil holes), deep-copied bytes, and Revision.
	missingLayer := settings.Layer{Ref: scope.ScopeRef{TenantID: "t-missing", Kind: "tenant", ID: "t-missing"}}
	if err := store.RunAtomic(ctx, func(tx settings.WritableProvider) error {
		snap, err := tx.Read(ctx, []settings.Layer{missingLayer, l}, "a")
		if err != nil {
			return err
		}
		if len(snap.Values) != 1 || string(snap.Values[0]) != `"1"` {
			t.Fatalf("txProvider.Read expected dense slice [`\"1\"`], got %+v", snap.Values)
		}
		snap.Values[0][0] = 'X'
		dsCheck, err := tx.ReadDetailed(ctx, []settings.Layer{l}, "a")
		if err != nil || string(dsCheck.ByLayer[l]) != `"1"` {
			t.Fatalf("txProvider.Read leaked buffer: %+v %v", dsCheck, err)
		}
		if snap.Revision != dsCheck.Revision {
			t.Fatalf("txProvider.Read missed Revision: snap=%q ds=%q", snap.Revision, dsCheck.Revision)
		}
		return nil
	}); err != nil {
		t.Fatalf("txProvider.Read dense/copy/revision check failed: %v", err)
	}

	// Round 1 P3: Publish failure on standalone commit still publishes remaining changes and joins errors.
	published = nil
	pubErr = errors.New("pub down")
	if err := store.RunAtomic(ctx, func(tx settings.WritableProvider) error {
		if _, err := tx.Put(ctx, l, "c", json.RawMessage(`"3"`)); err != nil {
			return err
		}
		_, err := tx.Put(ctx, l, "d", json.RawMessage(`"4"`))
		return err
	}); !errors.Is(err, pubErr) {
		t.Fatalf("expected pubErr, got %v", err)
	}
	if len(published) != 2 {
		t.Fatalf("expected Publish called for both changes despite 1st error, got %d", len(published))
	}
	pubErr = nil

	// UOW integration: ReadOnly rejected, ReadWrite commits & defers publish, ReadWrite rollback reverts.
	res, err := sqlite.Open(sqlite.Config{Path: filepath.Join(t.TempDir(), "uow_atomic.db"), MaxOpen: 1})
	if err != nil {
		t.Fatal(err)
	}
	defer res.Pool().Close()
	d := res.Dialect()
	r, _ := migration.New(res.Pool(), d, migration.JoinFS(map[string]fs.FS{"settings": settingsdb.MigrationsFor(d.Engine)}), 4300001, 5000000)
	if err := r.Apply(ctx, []migration.ModuleMigrations{{Module: "settings", Directory: "settings"}}); err != nil {
		t.Fatal(err)
	}
	published = nil
	uowStore, _ := settingsdb.NewStore(res.Pool(), d, pub)
	mgr, _ := uow.NewManager(res, uow.DefaultOptions{
		DefaultTimeout: 5 * time.Second, CleanupTimeout: 2 * time.Second, HookTimeout: 2 * time.Second,
		MaxRequiresNewDepth: 4, DefaultIsolation: uow.Serializable,
	})
	resolver := scope.NewTenantResolver(func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{Kind: "user", ID: "u1"}, "t1", true
	})
	uCtx, _ := resolver.Bind(ctx, scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"})

	if err := mgr.Within(uCtx, uow.Options{Mode: uow.ReadOnly}, func(txCtx context.Context) error {
		return uowStore.RunAtomic(txCtx, func(tx settings.WritableProvider) error { return nil })
	}); !errors.Is(err, uow.ErrReadOnly) {
		t.Fatalf("ReadOnly UOW RunAtomic = %v, want ErrReadOnly", err)
	}
	if err := mgr.Within(uCtx, uow.Options{Mode: uow.ReadWrite}, func(txCtx context.Context) error {
		return uowStore.RunAtomic(txCtx, func(tx settings.WritableProvider) error {
			_, err := tx.Put(txCtx, l, "uow.k", json.RawMessage(`"ok"`))
			return err
		})
	}); err != nil {
		t.Fatalf("ReadWrite UOW RunAtomic: %v", err)
	}
	if len(published) != 1 {
		t.Fatalf("expected 1 deferred publish after UOW commit, got %d", len(published))
	}
	published = nil
	if err := mgr.Within(uCtx, uow.Options{Mode: uow.ReadWrite}, func(txCtx context.Context) error {
		return uowStore.RunAtomic(txCtx, func(tx settings.WritableProvider) error {
			_, _ = tx.Put(txCtx, l, "uow.k", json.RawMessage(`"rolled"`))
			return boom
		})
	}); !errors.Is(err, boom) {
		t.Fatalf("ReadWrite UOW rollback = %v", err)
	}
	if len(published) != 0 {
		t.Fatalf("expected 0 publishes on UOW rollback, got %d", len(published))
	}

	// DB error branches (dropped entries / closed DB).
	sBad, cleanupBad := openMigratedSQLiteStore(t, nil)
	defer cleanupBad()
	_, _ = sBad.DB.ExecContext(ctx, "DROP TABLE pangolin_settings_entries")
	if err := sBad.RunAtomic(ctx, func(tx settings.WritableProvider) error {
		if _, err := tx.Put(ctx, l, "x", json.RawMessage(`1`)); err == nil {
			t.Fatal("expected tx.Put error")
		}
		if _, err := tx.Delete(ctx, l, "x"); err == nil {
			t.Fatal("expected tx.Delete error")
		}
		return errors.New("fail")
	}); err == nil {
		t.Fatal("expected RunAtomic error")
	}
	_, _ = sBad.DB.ExecContext(ctx, "DROP TABLE pangolin_settings_meta")
	if err := sBad.RunAtomic(ctx, func(settings.WritableProvider) error { return nil }); err == nil {
		t.Fatal("expected RunAtomic meta error")
	}
	_ = sBad.DB.Close()
	if err := sBad.RunAtomic(ctx, func(settings.WritableProvider) error { return nil }); err == nil {
		t.Fatal("expected RunAtomic closed DB error")
	}
}
