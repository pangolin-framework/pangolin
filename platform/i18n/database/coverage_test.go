package database_test

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/clock"
	dbport "github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/sqlite"
	"github.com/pangolin-framework/pangolin/platform/i18n"
	i18ndb "github.com/pangolin-framework/pangolin/platform/i18n/database"
)

func TestSQLiteI18nStoreCoverageEdges(t *testing.T) {
	store := openSQLiteI18n(t)
	store.Clock = clock.NewFake(time.Date(2026, 12, 4, 10, 0, 0, 0, time.UTC))
	ctx := context.Background()

	// Validation errors.
	if _, err := store.Version(nil); !errors.Is(err, i18n.ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := store.ListOverrides(nil, ""); !errors.Is(err, i18n.ErrInvalid) {
		t.Fatal(err)
	}
	if err := store.SetOverride(ctx, i18n.Override{}); !errors.Is(err, i18n.ErrInvalid) {
		t.Fatal(err)
	}
	if err := store.DeleteOverride(ctx, "", "", "en", "k"); !errors.Is(err, i18n.ErrInvalid) {
		t.Fatal(err)
	}
	if _, _, err := store.GetTenantTimezone(ctx, ""); !errors.Is(err, i18n.ErrInvalid) {
		t.Fatal(err)
	}
	if err := store.SetTenantTimezone(ctx, "", "UTC"); !errors.Is(err, i18n.ErrInvalid) {
		t.Fatal(err)
	}

	// Closed DB exercises all DB error return paths.
	res, err := sqlite.Open(sqlite.Config{Path: filepath.Join(t.TempDir(), "closed.db"), MaxOpen: 1})
	if err != nil {
		t.Fatal(err)
	}
	closedStore, _ := i18ndb.NewStore(res.Pool(), res.Dialect())
	_ = res.Pool().Close()

	if _, err := closedStore.Version(ctx); err == nil {
		t.Fatal("expected error on closed DB Version")
	}
	if _, err := closedStore.ListOverrides(ctx, "t1"); err == nil {
		t.Fatal("expected error on closed DB ListOverrides")
	}
	if err := closedStore.SetOverride(ctx, i18n.Override{Resource: "r", Locale: "en", Key: "k", Value: "v"}); err == nil {
		t.Fatal("expected error on closed DB SetOverride")
	}
	if err := closedStore.DeleteOverride(ctx, "t1", "r", "en", "k"); err == nil {
		t.Fatal("expected error on closed DB DeleteOverride")
	}
	if _, _, err := closedStore.GetTenantTimezone(ctx, "t1"); err == nil {
		t.Fatal("expected error on closed DB GetTenantTimezone")
	}
	if err := closedStore.SetTenantTimezone(ctx, "t1", "UTC"); err == nil {
		t.Fatal("expected error on closed DB SetTenantTimezone")
	}

	// Exercise MySQL dialect upsert SQL branches against a lightweight SQLite pool (syntax fails cleanly after building SQL).
	res2, _ := sqlite.Open(sqlite.Config{Path: filepath.Join(t.TempDir(), "mysql_branch.db"), MaxOpen: 2})
	defer res2.Pool().Close()
	_, _ = res2.Pool().ExecContext(ctx, "CREATE TABLE pangolin_i18n_meta (id INTEGER PRIMARY KEY, version INTEGER); INSERT INTO pangolin_i18n_meta VALUES (1, 0);")
	mysqlStore, _ := i18ndb.NewStore(res2.Pool(), dbport.Dialect{Engine: dbport.EngineMySQL})
	_ = mysqlStore.SetOverride(ctx, i18n.Override{Resource: "r", Locale: "en", Key: "k", Value: "v"})
	_ = mysqlStore.SetTenantTimezone(ctx, "t1", "UTC")
}
