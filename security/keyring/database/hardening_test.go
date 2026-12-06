package database

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"io/fs"
	"strings"
	"testing"
	"time"

	dbport "github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/security/keyring"
)

func TestWrappedKeyAADV2CollisionPreventionAndLegacyCompat(t *testing.T) {
	ctx := context.Background()
	db := openTestSQLite(t, true)

	kek := make([]byte, 32)
	_, _ = rand.Read(kek)
	wrapper, err := keyring.StaticEncryptor("kek-v2", kek)
	if err != nil {
		t.Fatal(err)
	}
	store, err := NewStore(db, dbport.SQLiteDialect, wrapper)
	if err != nil {
		t.Fatal(err)
	}

	// 1. V2 AAD prevents delimiter collision between ("a:b", "c") and ("a", "b:c").
	aad1 := wrapAADV2("a:b", "c", keyring.AlgAES256GCM)
	aad2 := wrapAADV2("a", "b:c", keyring.AlgAES256GCM)
	if bytes.Equal(aad1, aad2) {
		t.Fatalf("v2 AAD collided: %q vs %q", aad1, aad2)
	}

	// 2. New writes use v2 AAD and cannot be transplanted to colliding (purpose, key_id).
	kNew, err := keyring.GenerateKey("a:b", keyring.AlgAES256GCM, time.Now().UTC())
	if err != nil {
		t.Fatal(err)
	}
	kNew.ID = "c"
	if _, _, err := store.PutIfNoActive(ctx, kNew); err != nil {
		t.Fatalf("PutIfNoActive: %v", err)
	}
	table := dbport.SQLiteDialect.Table("pangolin_security", "keyring_keys")
	var storedWrapped string
	if err := db.QueryRowContext(ctx, "SELECT material_data FROM "+table+" WHERE purpose='a:b' AND key_id='c'").Scan(&storedWrapped); err != nil {
		t.Fatal(err)
	}
	// Attempting to decode the same ciphertext under colliding ("a", "b:c") MUST fail!
	if _, err := store.decodeMaterial(ctx, "a", "b:c", keyring.AlgAES256GCM, true, storedWrapped); !errors.Is(err, keyring.ErrDecryptFailed) {
		t.Fatalf("colliding AAD transplant must fail with ErrDecryptFailed, got %v", err)
	}

	// 3. Legacy v0.5.0 wrapped row (encrypted with colon-delimited AAD) remains readable via fallback!
	legacyRaw := make([]byte, 32)
	_, _ = rand.Read(legacyRaw)
	legacyAAD := wrapAADLegacy("legacy.purpose", "k_legacy_1", keyring.AlgAES256GCM)
	legacySealed, err := wrapper.Encrypt(ctx, "keyring.wrap", legacyRaw, legacyAAD)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx,
		"INSERT INTO "+table+"(purpose, key_id, algorithm, state, active_purpose, wrapped, material_data, created_at) VALUES (?,?,?,?,?,?,?,?)",
		"legacy.purpose", "k_legacy_1", string(keyring.AlgAES256GCM), string(keyring.StateActive), "legacy.purpose",
		1, string(legacySealed), dbport.TimestampParam(dbport.SQLiteDialect, time.Now().UTC()),
	); err != nil {
		t.Fatalf("insert legacy wrapped row: %v", err)
	}
	gotLegacy, err := store.Get(ctx, "legacy.purpose", "k_legacy_1")
	if err != nil {
		t.Fatalf("Get legacy wrapped key: %v", err)
	}
	if !bytes.Equal(gotLegacy.Material.Bytes(), legacyRaw) {
		t.Fatalf("legacy wrapped key material mismatch")
	}
}

func TestRevokeUsesSelect1WithoutDecryptingMaterialAndMigrations4800024(t *testing.T) {
	ctx := context.Background()
	db := openTestSQLite(t, true)

	kek := make([]byte, 32)
	_, _ = rand.Read(kek)
	wrapper, _ := keyring.StaticEncryptor("kek-rev", kek)
	storeWithKEK, _ := NewStore(db, dbport.SQLiteDialect, wrapper)

	k, _ := keyring.GenerateKey("p.rev", keyring.AlgAES256GCM, time.Now().UTC())
	if _, _, err := storeWithKEK.PutIfNoActive(ctx, k); err != nil {
		t.Fatal(err)
	}
	// First revoke succeeds.
	if err := storeWithKEK.Revoke(ctx, "p.rev", k.ID); err != nil {
		t.Fatalf("first Revoke: %v", err)
	}

	// Simulate MySQL RowsAffected==0 on an already-revoked wrapped row WITHOUT a KEK wrapper:
	// Replace the table with a trigger/view or use a BEFORE UPDATE? Easier: add a table row where
	// UPDATE affects 0 rows on SQLite by using a no-op WHERE? No, in SQLite UPDATE sets affected=1
	// unless skipped by BEFORE UPDATE RAISE(IGNORE)!
	table := dbport.SQLiteDialect.Table("pangolin_security", "keyring_keys")
	if _, err := db.ExecContext(ctx, `
		CREATE TRIGGER skip_noop_revoke BEFORE UPDATE ON `+table+`
		WHEN OLD.state = 'revoked' AND NEW.state = 'revoked'
		BEGIN
			SELECT RAISE(IGNORE);
		END;
	`); err != nil {
		t.Fatalf("create sqlite noop trigger: %v", err)
	}
	// Now Revoke WITHOUT Wrapper MUST still succeed (using SELECT 1, not Get/Decrypt)!
	storeWithoutKEK, _ := NewStore(db, dbport.SQLiteDialect, nil)
	if err := storeWithoutKEK.Revoke(ctx, "p.rev", k.ID); err != nil {
		t.Fatalf("idempotent Revoke without KEK wrapper failed: %v", err)
	}

	// Verify 4800024 migrations exist across all 3 engines.
	myBytes, err := fs.ReadFile(MigrationsFor(dbport.EngineMySQL), "4800024_keyring_v051.sql")
	if err != nil || !strings.Contains(string(myBytes), "utf8mb4_bin") {
		t.Fatalf("MySQL 4800024 invalid: err=%v", err)
	}
	for _, eng := range []dbport.Engine{dbport.EnginePostgres, dbport.EngineSQLite} {
		if _, err := fs.ReadFile(MigrationsFor(eng), "4800024_keyring_v051.sql"); err != nil {
			t.Fatalf("%s 4800024 missing: %v", eng, err)
		}
	}
}
