package database_test

import (
	"bytes"
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"io/fs"
	"path/filepath"
	"sync"
	"testing"
	"time"

	dbport "github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/migration"
	"github.com/pangolin-framework/pangolin/security/keyring"
	keyringdb "github.com/pangolin-framework/pangolin/security/keyring/database"
	_ "modernc.org/sqlite"
)

func openMigratedSQLiteKeyring(t *testing.T) *sql.DB {
	t.Helper()
	dsn := filepath.Join(t.TempDir(), "keyring.db") + "?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		t.Fatalf("sql.Open sqlite: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	sources := migration.JoinFS(map[string]fs.FS{
		"keyring": keyringdb.MigrationsFor(dbport.EngineSQLite),
	})
	runner, err := migration.New(db, dbport.SQLiteDialect, sources, 0, 9999999)
	if err != nil {
		t.Fatalf("migration.New: %v", err)
	}
	if err := runner.Apply(context.Background(), []migration.ModuleMigrations{{Module: "keyring", Directory: "keyring"}}); err != nil {
		t.Fatalf("Apply keyring migrations: %v", err)
	}
	return db
}

func TestMigrationsForAllEngines(t *testing.T) {
	for _, engine := range []dbport.Engine{
		dbport.EnginePostgres,
		dbport.EngineMySQL,
		dbport.EngineSQLite,
		dbport.Engine("default"),
	} {
		entries, err := fs.ReadDir(keyringdb.MigrationsFor(engine), ".")
		if err != nil || len(entries) == 0 {
			t.Fatalf("MigrationsFor(%q): entries=%d err=%v", engine, len(entries), err)
		}
	}
}

func TestSQLiteZeroConfigAutoInitRotationRevocation(t *testing.T) {
	ctx := context.Background()
	db := openMigratedSQLiteKeyring(t)

	store, err := keyringdb.NewStore(db, dbport.SQLiteDialect, nil)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	mgr, err := keyring.NewManager(store, keyring.WithAutoInit(map[string]keyring.Algorithm{
		keyring.PurposeJWTSigning:         keyring.AlgEd25519,
		keyring.PurposeSettingsEncryption: keyring.AlgAES256GCM,
	}))
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}

	// Concurrent zero-config auto-initialization converges on one persisted key.
	const workers = 8
	ids := make([]string, workers)
	var wg sync.WaitGroup
	wg.Add(workers)
	for i := 0; i < workers; i++ {
		go func(idx int) {
			defer wg.Done()
			k, err := mgr.Active(ctx, keyring.PurposeJWTSigning)
			if err != nil {
				t.Errorf("worker %d Active: %v", idx, err)
				return
			}
			ids[idx] = k.ID
		}(i)
	}
	wg.Wait()
	for i := 1; i < workers; i++ {
		if ids[i] == "" || ids[i] != ids[0] {
			t.Fatalf("concurrent DB auto-init diverged: %v", ids)
		}
	}
	firstID := ids[0]

	// Simulated restart: a fresh Manager backed by the same DB reads the identical key.
	restartedStore, _ := keyringdb.NewStore(db, dbport.SQLiteDialect, nil)
	restartedMgr, _ := keyring.NewManager(restartedStore)
	reloaded, err := restartedMgr.Active(ctx, keyring.PurposeJWTSigning)
	if err != nil || reloaded.ID != firstID {
		t.Fatalf("reloaded active key mismatch: got=%q want=%q err=%v", reloaded.ID, firstID, err)
	}

	// Rotate persists new active key and demotes prior active to retiring.
	rotated, err := restartedMgr.Rotate(ctx, keyring.PurposeJWTSigning, keyring.AlgEd25519)
	if err != nil {
		t.Fatalf("Rotate: %v", err)
	}
	if rotated.ID == firstID {
		t.Fatalf("rotated key reused ID")
	}
	oldKey, err := restartedMgr.Get(ctx, keyring.PurposeJWTSigning, firstID)
	if err != nil || oldKey.State != keyring.StateRetiring {
		t.Fatalf("expected retiring key, got state=%q err=%v", oldKey.State, err)
	}

	// Revoke marks old key unusable.
	if err := restartedMgr.Revoke(ctx, keyring.PurposeJWTSigning, firstID); err != nil {
		t.Fatalf("Revoke: %v", err)
	}
	if _, err := restartedMgr.Get(ctx, keyring.PurposeJWTSigning, firstID); !errors.Is(err, keyring.ErrKeyRevoked) {
		t.Fatalf("expected ErrKeyRevoked, got %v", err)
	}

	// List returns metadata only.
	meta, err := restartedMgr.List(ctx, keyring.PurposeJWTSigning)
	if err != nil || len(meta) != 2 {
		t.Fatalf("List: len=%d err=%v", len(meta), err)
	}
}

func TestWrappedKeyMaterialAtRest(t *testing.T) {
	ctx := context.Background()
	db := openMigratedSQLiteKeyring(t)

	kek := make([]byte, 32)
	_, _ = rand.Read(kek)
	wrapper, err := keyring.StaticEncryptor("kek-v1", kek)
	if err != nil {
		t.Fatalf("StaticEncryptor: %v", err)
	}

	store, err := keyringdb.NewStore(db, dbport.SQLiteDialect, wrapper)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	mgr, _ := keyring.NewManager(store)
	exp := time.Now().UTC().Add(24 * time.Hour).Truncate(time.Microsecond)
	generated, err := keyring.GenerateKey(keyring.PurposeSettingsEncryption, keyring.AlgAES256GCM, time.Now().UTC())
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}
	generated.ExpiresAt = &exp
	stored, created, err := store.PutIfNoActive(ctx, generated)
	if err != nil || !created {
		t.Fatalf("PutIfNoActive: created=%v err=%v", created, err)
	}

	// Verify DB row actually holds encrypted envelope, not plaintext base64.
	var wrappedInt int
	var materialData string
	table := dbport.SQLiteDialect.Table("pangolin_security", "keyring_keys")
	if err := db.QueryRowContext(ctx, "SELECT wrapped, material_data FROM "+table+" WHERE key_id = ?", stored.ID).Scan(&wrappedInt, &materialData); err != nil {
		t.Fatalf("inspect DB row: %v", err)
	}
	if wrappedInt != 1 || !bytes.HasPrefix([]byte(materialData), []byte("pgk1:")) {
		t.Fatalf("expected wrapped pgk1 envelope in DB, got wrapped=%d data=%q", wrappedInt, materialData)
	}

	// Reading with the same KEK succeeds and preserves exact key material + expiry.
	loaded, err := mgr.Active(ctx, keyring.PurposeSettingsEncryption)
	if err != nil {
		t.Fatalf("Active wrapped: %v", err)
	}
	if !loaded.Material.Equal(generated.Material) {
		t.Fatalf("unwrapped key material mismatch")
	}
	if loaded.ExpiresAt == nil || !loaded.ExpiresAt.Equal(exp) {
		t.Fatalf("expires_at mismatch: got=%v want=%v", loaded.ExpiresAt, exp)
	}

	// Reading without Wrapper fails closed with ErrDecryptFailed.
	unwrappedStore, _ := keyringdb.NewStore(db, dbport.SQLiteDialect, nil)
	if _, err := unwrappedStore.Active(ctx, keyring.PurposeSettingsEncryption); !errors.Is(err, keyring.ErrDecryptFailed) {
		t.Fatalf("expected ErrDecryptFailed without KEK wrapper, got %v", err)
	}
}
