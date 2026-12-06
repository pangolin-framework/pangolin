package database

import (
	"context"
	"io/fs"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/pangolin-framework/pangolin/modules/deviceauth"
	dbport "github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/migration"
	"github.com/pangolin-framework/pangolin/persistence/sqlite"
)

func TestSQLiteUpgradeV050ToV051ConfirmCodeHashAndNoncePruning(t *testing.T) {
	ctx := context.Background()
	res, err := sqlite.Open(sqlite.Config{Path: filepath.Join(t.TempDir(), "dev_upgrade.db"), MaxOpen: 2})
	if err != nil {
		t.Fatal(err)
	}
	defer res.Pool().Close()

	dialect := res.Dialect()
	v050Bytes, err := fs.ReadFile(MigrationsFor(dbport.EngineSQLite), "4600001_deviceauth.sql")
	if err != nil {
		t.Fatal(err)
	}
	r1, err := migration.New(res.Pool(), dialect, migration.JoinFS(map[string]fs.FS{
		"deviceauth": fstest.MapFS{"4600001_deviceauth.sql": &fstest.MapFile{Data: v050Bytes}},
	}), 4600001, 4600001)
	if err != nil {
		t.Fatal(err)
	}
	if err := r1.Apply(ctx, []migration.ModuleMigrations{{Module: "deviceauth", Directory: "deviceauth"}}); err != nil {
		t.Fatalf("apply v0.5.0: %v", err)
	}

	now := time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)
	tsNow := dbport.TimestampParam(dialect, now)
	tsExp := dbport.TimestampParam(dialect, now.Add(time.Hour))
	tsPast := dbport.TimestampParam(dialect, now.Add(-time.Minute))
	_, fp := genPub(t)
	if _, err := res.Pool().ExecContext(ctx,
		"INSERT INTO pangolin_deviceauth_registrations(id, tenant_id, device_name, public_key_b64, fingerprint, confirm_code, approval_url, status, device_id, expires_at, created_at) VALUES('dreg_legacy','t1','legacy-cli','AAAA',?,'ABCD-2345','https://auth.local/approve','pending','',?,?)",
		fp, tsExp, tsNow,
	); err != nil {
		t.Fatal(err)
	}
	if _, err := res.Pool().ExecContext(ctx,
		"INSERT INTO pangolin_deviceauth_devices(id, tenant_id, scope_kind, scope_id, owner_kind, owner_id, name, public_key_b64, fingerprint, revoked, created_at, updated_at) VALUES('dev_u1','t1','tenant','t1','user','alice','d','AAAA',?,0,?,?)",
		fp, tsNow, tsNow,
	); err != nil {
		t.Fatal(err)
	}
	if _, err := res.Pool().ExecContext(ctx,
		"INSERT INTO pangolin_deviceauth_request_nonces(device_id, nonce, expires_at) VALUES('dev_u1','old-nonce',?),('dev_u1','live-nonce',?)",
		tsPast, tsExp,
	); err != nil {
		t.Fatal(err)
	}

	// Upgrade v0.5.0 -> v0.5.1 (applies 4800030_deviceauth_v051.sql).
	r2, err := migration.New(res.Pool(), dialect, migration.JoinFS(map[string]fs.FS{
		"deviceauth": MigrationsFor(dbport.EngineSQLite),
	}), 4800030, 5000000)
	if err != nil {
		t.Fatal(err)
	}
	if err := r2.Apply(ctx, []migration.ModuleMigrations{{Module: "deviceauth", Directory: "deviceauth"}}); err != nil {
		t.Fatalf("apply v0.5.1: %v", err)
	}

	store, err := NewStore(res.Pool(), dialect)
	if err != nil {
		t.Fatal(err)
	}

	// Legacy row returns empty ConfirmCode (never leaks plaintext) AND hashed ConfirmCodeHash!
	gotLegacy, err := store.GetRegistration(ctx, "dreg_legacy")
	if err != nil || gotLegacy.ConfirmCode != "" || gotLegacy.ConfirmCodeHash != deviceauth.HashConfirmCode("ABCD-2345") {
		t.Fatalf("legacy upgraded registration = (%+v, %v)", gotLegacy, err)
	}

	// RecordFailedConfirmAttempt with default <= 0 maxAttempts falls back to 5 and auto-rejects on 5th failure!
	for i := 0; i < 4; i++ {
		if err := store.RecordFailedConfirmAttempt(ctx, "dreg_legacy", 0); err != nil {
			t.Fatal(err)
		}
	}
	mid, _ := store.GetRegistration(ctx, "dreg_legacy")
	if mid.Status != "pending" || mid.FailedAttempts != 4 {
		t.Fatalf("after 4 failures = (%q, %d), want (pending, 4)", mid.Status, mid.FailedAttempts)
	}
	if err := store.RecordFailedConfirmAttempt(ctx, "dreg_legacy", 5); err != nil {
		t.Fatal(err)
	}
	locked, _ := store.GetRegistration(ctx, "dreg_legacy")
	if locked.Status != "rejected" || locked.FailedAttempts != 5 {
		t.Fatalf("after 5 failures = (%q, %d), want (rejected, 5)", locked.Status, locked.FailedAttempts)
	}

	// PruneExpiredNonces deletes ONLY expired nonce and preserves live nonce!
	pruned, err := store.PruneExpiredNonces(ctx, now)
	if err != nil || pruned != 1 {
		t.Fatalf("PruneExpiredNonces = (%d, %v), want (1, nil)", pruned, err)
	}
	// Verify MySQL 4800030 drops both child FKs before CONVERT TO utf8mb4_bin and re-adds both FKs.
	mysqlSQL, err := fs.ReadFile(MigrationsFor(dbport.EngineMySQL), "4800030_deviceauth_v051.sql")
	if err != nil {
		t.Fatal(err)
	}
	sqlStr := string(mysqlSQL)
	if !strings.Contains(sqlStr, "DROP FOREIGN KEY `fk_deviceauth_ch_dev`") ||
		!strings.Contains(sqlStr, "DROP FOREIGN KEY `fk_deviceauth_nonce_dev`") ||
		!strings.Contains(sqlStr, "utf8mb4_bin") ||
		!strings.Contains(sqlStr, "ADD CONSTRAINT `fk_deviceauth_ch_dev`") ||
		!strings.Contains(sqlStr, "ADD CONSTRAINT `fk_deviceauth_nonce_dev`") {
		t.Fatalf("MySQL 4800030 migration missing FK drop/convert/re-add: %s", sqlStr)
	}

	// Closed DB errors on RecordFailedConfirmAttempt and PruneExpiredNonces.
	_ = res.Pool().Close()
	if err := store.RecordFailedConfirmAttempt(ctx, "dreg_legacy", 5); err == nil {
		t.Fatal("RecordFailedConfirmAttempt closed DB succeeded")
	}
	if _, err := store.PruneExpiredNonces(ctx, now); err == nil {
		t.Fatal("PruneExpiredNonces closed DB succeeded")
	}
}
