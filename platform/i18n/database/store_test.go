package database_test

import (
	"context"
	"errors"
	"io/fs"
	"path/filepath"
	"testing"
	"time"

	kcache "github.com/pangolin-framework/pangolin/kernel/cache"
	"github.com/pangolin-framework/pangolin/kernel/clock"
	dbport "github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/migration"
	"github.com/pangolin-framework/pangolin/persistence/sqlite"
	"github.com/pangolin-framework/pangolin/platform/i18n"
	i18ndb "github.com/pangolin-framework/pangolin/platform/i18n/database"
)

func openSQLiteI18n(t *testing.T) *i18ndb.Store {
	t.Helper()
	res, err := sqlite.Open(sqlite.Config{
		Path:    filepath.Join(t.TempDir(), "i18n.db"),
		MaxOpen: 2,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = res.Pool().Close() })

	dialect := res.Dialect()
	runner, err := migration.New(res.Pool(), dialect, migration.JoinFS(map[string]fs.FS{
		"i18n": i18ndb.MigrationsFor(dialect.Engine),
	}), 4700001, 5000000)
	if err != nil {
		t.Fatal(err)
	}
	if err := runner.Apply(context.Background(), []migration.ModuleMigrations{{Module: "i18n", Directory: "i18n"}}); err != nil {
		t.Fatal(err)
	}
	store, err := i18ndb.NewStore(res.Pool(), dialect)
	if err != nil {
		t.Fatal(err)
	}
	return store
}

func TestSQLiteI18nStoreLifecycle(t *testing.T) {
	if _, err := i18ndb.NewStore(nil, dbport.Dialect{Engine: dbport.EngineSQLite}); !errors.Is(err, i18n.ErrInvalid) {
		t.Fatalf("expected ErrInvalid for nil db, got %v", err)
	}
	store := openSQLiteI18n(t)
	ctx := context.Background()

	v0, err := store.Version(ctx)
	if err != nil || v0 != 0 {
		t.Fatalf("initial version: %d %v", v0, err)
	}

	if err := store.SetOverride(ctx, i18n.Override{
		TenantID: "", Resource: "orders", Locale: "zh_Hant", Key: "title", Value: "系統訂單",
	}); err != nil {
		t.Fatal(err)
	}
	if err := store.SetOverride(ctx, i18n.Override{
		TenantID: "t1", Resource: "orders", Locale: "zh-Hant", Key: "title", Value: "租戶訂單",
	}); err != nil {
		t.Fatal(err)
	}
	// Upsert updates existing row and increments version.
	if err := store.SetOverride(ctx, i18n.Override{
		TenantID: "t1", Resource: "orders", Locale: "zh-Hant", Key: "title", Value: "租戶訂單 v2",
	}); err != nil {
		t.Fatal(err)
	}
	v3, _ := store.Version(ctx)
	if v3 != 3 {
		t.Fatalf("expected version 3, got %d", v3)
	}

	listT1, err := store.ListOverrides(ctx, "t1")
	if err != nil || len(listT1) != 1 || listT1[0].Value != "租戶訂單 v2" {
		t.Fatalf("unexpected t1 overrides: %+v err=%v", listT1, err)
	}
	if err := store.DeleteOverride(ctx, "t1", "orders", "zh-Hant", "title"); err != nil {
		t.Fatal(err)
	}
	listT1, _ = store.ListOverrides(ctx, "t1")
	if len(listT1) != 0 {
		t.Fatalf("expected empty overrides after delete, got %+v", listT1)
	}

	// Tenant timezones.
	if _, found, err := store.GetTenantTimezone(ctx, "t1"); err != nil || found {
		t.Fatalf("expected unset tz, got found=%v err=%v", found, err)
	}
	if err := store.SetTenantTimezone(ctx, "t1", "Invalid/Zone"); !errors.Is(err, i18n.ErrInvalid) {
		t.Fatalf("expected ErrInvalid for invalid tz, got %v", err)
	}
	if err := store.SetTenantTimezone(ctx, "t1", "Asia/Tokyo"); err != nil {
		t.Fatal(err)
	}
	tz, found, err := store.GetTenantTimezone(ctx, "t1")
	if err != nil || !found || tz != "Asia/Tokyo" {
		t.Fatalf("expected Asia/Tokyo, got %q found=%v err=%v", tz, found, err)
	}
	// Update existing timezone.
	if err := store.SetTenantTimezone(ctx, "t1", "Asia/Taipei"); err != nil {
		t.Fatal(err)
	}
	tz, _, _ = store.GetTenantTimezone(ctx, "t1")
	if tz != "Asia/Taipei" {
		t.Fatalf("expected updated Asia/Taipei, got %q", tz)
	}

	// Verify MigrationsFor returns all 3 engines (4700001 + 4800031).
	for _, eng := range []dbport.Engine{dbport.EnginePostgres, dbport.EngineMySQL, dbport.EngineSQLite} {
		entries, err := fs.ReadDir(i18ndb.MigrationsFor(eng), ".")
		if err != nil || len(entries) != 2 {
			t.Fatalf("engine %s migrations missing: %v %v", eng, entries, err)
		}
	}

	// Barrier concurrency: interleaved SetOverride + DeleteOverride + SetTenantTimezone without deadlocks.
	start := make(chan struct{})
	errCh := make(chan error, 6)
	for i := 0; i < 6; i++ {
		go func(id int) {
			<-start
			for j := 0; j < 10; j++ {
				switch id % 3 {
				case 0:
					if err := store.SetOverride(ctx, i18n.Override{TenantID: "t-conc", Resource: "orders", Locale: "en", Key: "k", Value: "v"}); err != nil {
						errCh <- err
						return
					}
				case 1:
					if err := store.DeleteOverride(ctx, "t-conc", "orders", "en", "k"); err != nil {
						errCh <- err
						return
					}
				default:
					if err := store.SetTenantTimezone(ctx, "t-conc", "UTC"); err != nil {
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
}

func TestSQLiteI18nStoreCacheInvalidation(t *testing.T) {
	store := openSQLiteI18n(t)
	ctx := t.Context()
	mem, err := kcache.NewMemory(32, clock.NewSentinelFake())
	if err != nil {
		t.Fatal(err)
	}
	store.Cache = mem

	verKey, _ := kcache.HostKey("i18n", "verepoch", "global")
	tzKey, _ := kcache.NewKey("i18n", "t1", "tzver", "iana")

	// SetOverride evicts global version key.
	_ = mem.Set(ctx, verKey, []byte("v1"), time.Minute)
	if err := store.SetOverride(ctx, i18n.Override{TenantID: "t1", Resource: "orders", Locale: "en", Key: "title", Value: "Orders"}); err != nil {
		t.Fatal(err)
	}
	if _, hit, _ := mem.Get(ctx, verKey); hit {
		t.Fatal("SetOverride must invalidate i18n global version key")
	}

	// DeleteOverride evicts global version key.
	_ = mem.Set(ctx, verKey, []byte("v2"), time.Minute)
	if err := store.DeleteOverride(ctx, "t1", "orders", "en", "title"); err != nil {
		t.Fatal(err)
	}
	if _, hit, _ := mem.Get(ctx, verKey); hit {
		t.Fatal("DeleteOverride must invalidate i18n global version key")
	}

	// SetTenantTimezone evicts both global version key and tenant tz key.
	_ = mem.Set(ctx, verKey, []byte("v3"), time.Minute)
	_ = mem.Set(ctx, tzKey, []byte("UTC"), time.Minute)
	if err := store.SetTenantTimezone(ctx, "t1", "Asia/Tokyo"); err != nil {
		t.Fatal(err)
	}
	if _, hit, _ := mem.Get(ctx, verKey); hit {
		t.Fatal("SetTenantTimezone must invalidate global version key")
	}
	if _, hit, _ := mem.Get(ctx, tzKey); hit {
		t.Fatal("SetTenantTimezone must invalidate tenant tz key")
	}
}
