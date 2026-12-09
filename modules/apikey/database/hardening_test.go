package database

import (
	"context"
	"errors"
	"io/fs"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/pangolin-framework/pangolin/modules/apikey"
	dbport "github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/migration"
	"github.com/pangolin-framework/pangolin/persistence/sqlite"
	"github.com/pangolin-framework/pangolin/security/scope"
)

func TestStoreRotateCASRevokeGuardNotifyClaimAndV050Upgrade(t *testing.T) {
	ctx := context.Background()
	res, err := sqlite.Open(sqlite.Config{Path: filepath.Join(t.TempDir(), "apikey_upgrade.db"), MaxOpen: 2})
	if err != nil {
		t.Fatal(err)
	}
	defer res.Pool().Close()

	dialect := res.Dialect()
	v050Bytes, err := fs.ReadFile(MigrationsFor(dbport.EngineSQLite), "4500001_apikey.sql")
	if err != nil {
		t.Fatal(err)
	}
	r1, err := migration.New(res.Pool(), dialect, migration.JoinFS(map[string]fs.FS{
		"apikey": fstest.MapFS{"4500001_apikey.sql": &fstest.MapFile{Data: v050Bytes}},
	}), 4500001, 4500001)
	if err != nil {
		t.Fatal(err)
	}
	if err := r1.Apply(ctx, []migration.ModuleMigrations{{Module: "apikey", Directory: "apikey"}}); err != nil {
		t.Fatalf("apply v0.5.0: %v", err)
	}

	now := time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)
	tsNow := dbport.TimestampParam(dialect, now)
	tsExp := dbport.TimestampParam(dialect, now.Add(2*time.Hour))
	if _, err := res.Pool().ExecContext(ctx,
		"INSERT INTO pangolin_security_api_keys(id, tenant_id, scope_kind, scope_id, name, prefix, secret_hash, creator_kind, creator_id, permissions_json, expires_at, created_at, updated_at) VALUES('ak_upg','t1','tenant','t1','upg','pgak_u',?,'user','alice','[\"books.read\"]',?,?,?)",
		apikey.HashSecret("orig-secret"), tsExp, tsNow, tsNow,
	); err != nil {
		t.Fatal(err)
	}

	// Upgrade v0.5.0 -> v0.5.1 (applies 4800029_apikey_v051.sql).
	r2, err := migration.New(res.Pool(), dialect, migration.JoinFS(map[string]fs.FS{
		"apikey": MigrationsFor(dbport.EngineSQLite),
	}), 4800029, 5000000)
	if err != nil {
		t.Fatal(err)
	}
	if err := r2.Apply(ctx, []migration.ModuleMigrations{{Module: "apikey", Directory: "apikey"}}); err != nil {
		t.Fatalf("apply v0.5.1: %v", err)
	}

	store, err := NewStore(res.Pool(), dialect)
	if err != nil {
		t.Fatal(err)
	}
	t1 := scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"}

	// Medium #22: Rotate CAS rejects stale expectedSecretHash with ErrConflict!
	if _, err := store.Rotate(ctx, t1, "ak_upg", "wrong-hash", "pgak_x", apikey.HashSecret("new1"), "", nil, now); !errors.Is(err, apikey.ErrConflict) {
		t.Fatalf("Rotate stale CAS = %v, want ErrConflict", err)
	}
	// Medium #22: Rotate expired key returns ErrExpired!
	if _, err := store.Rotate(ctx, t1, "ak_upg", apikey.HashSecret("orig-secret"), "pgak_x", apikey.HashSecret("new2"), "", nil, now.Add(3*time.Hour)); !errors.Is(err, apikey.ErrExpired) {
		t.Fatalf("Rotate expired = %v, want ErrExpired", err)
	}

	// Low #27: Atomic MarkExpiryNotified + ReleaseExpiryNotificationClaim.
	if err := store.MarkExpiryNotified(ctx, t1, "missing", now); !errors.Is(err, apikey.ErrNotFound) {
		t.Fatalf("MarkExpiryNotified missing = %v, want ErrNotFound", err)
	}
	if err := store.MarkExpiryNotified(ctx, t1, "ak_upg", now); err != nil {
		t.Fatalf("MarkExpiryNotified first = %v", err)
	}
	if err := store.MarkExpiryNotified(ctx, t1, "ak_upg", now.Add(time.Minute)); !errors.Is(err, apikey.ErrConflict) {
		t.Fatalf("MarkExpiryNotified duplicate = %v, want ErrConflict", err)
	}
	if err := store.ReleaseExpiryNotificationClaim(ctx, t1, "ak_upg", now); err != nil {
		t.Fatalf("ReleaseExpiryNotificationClaim = %v", err)
	}
	if err := store.MarkExpiryNotified(ctx, t1, "ak_upg", now.Add(2*time.Minute)); err != nil {
		t.Fatalf("MarkExpiryNotified after release = %v", err)
	}

	// Medium #22: Repeated Revoke preserves the ORIGINAL revoked_at timestamp!
	firstRev := now.Add(5 * time.Minute)
	secondRev := now.Add(10 * time.Minute)
	if err := store.Revoke(ctx, t1, "ak_upg", firstRev); err != nil {
		t.Fatal(err)
	}
	if err := store.Revoke(ctx, t1, "ak_upg", secondRev); err != nil {
		t.Fatal(err)
	}
	got, err := store.Get(ctx, t1, "ak_upg")
	if err != nil || got.RevokedAt == nil || !got.RevokedAt.Equal(firstRev) {
		t.Fatalf("second Revoke overwrote revoked_at: got=%v want=%v err=%v", got.RevokedAt, firstRev, err)
	}
	// AK-014: Upgraded pre-v0.8.0 row is explicitly backfilled to AuthorityModeIndependentService (never silently reinterpreted).
	if got.AuthorityMode != apikey.AuthorityModeIndependentService {
		t.Fatalf("upgraded legacy key AuthorityMode = %q, want %q", got.AuthorityMode, apikey.AuthorityModeIndependentService)
	}

	// Verify MySQL 4800029 converts table to utf8mb4_bin.
	mysqlSQL, err := fs.ReadFile(MigrationsFor(dbport.EngineMySQL), "4800029_apikey_v051.sql")
	if err != nil || !strings.Contains(string(mysqlSQL), "utf8mb4_bin") {
		t.Fatalf("MySQL 4800029 migration invalid: err=%v sql=%s", err, string(mysqlSQL))
	}
}
