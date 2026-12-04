package database

import (
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"io/fs"
	"path/filepath"
	"testing"
	"time"

	dbport "github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/migration"
	"github.com/pangolin-framework/pangolin/security/keyring"
	_ "modernc.org/sqlite"
)

type failingEncryptor struct {
	encErr error
	decErr error
}

func (f failingEncryptor) Encrypt(context.Context, string, []byte, []byte) ([]byte, error) {
	if f.encErr != nil {
		return nil, f.encErr
	}
	return []byte("pgk1:wrapped"), nil
}

func (f failingEncryptor) Decrypt(context.Context, string, []byte, []byte) ([]byte, error) {
	if f.decErr != nil {
		return nil, f.decErr
	}
	return []byte("plain"), nil
}

type stubScanner struct {
	vals []any
	err  error
}

func (s stubScanner) Scan(dest ...any) error {
	if s.err != nil {
		return s.err
	}
	for i := range dest {
		switch d := dest[i].(type) {
		case *string:
			*d = s.vals[i].(string)
		case *any:
			*d = s.vals[i]
		}
	}
	return nil
}

func openTestSQLite(t *testing.T, migrate bool) *sql.DB {
	t.Helper()
	dsn := filepath.Join(t.TempDir(), "keyring_cov.db") + "?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		t.Fatalf("sql.Open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if migrate {
		sources := migration.JoinFS(map[string]fs.FS{
			"keyring": MigrationsFor(dbport.EngineSQLite),
		})
		runner, err := migration.New(db, dbport.SQLiteDialect, sources, 0, 9999999)
		if err != nil {
			t.Fatalf("migration.New: %v", err)
		}
		if err := runner.Apply(context.Background(), []migration.ModuleMigrations{{Module: "keyring", Directory: "keyring"}}); err != nil {
			t.Fatalf("Apply: %v", err)
		}
	}
	return db
}

func TestStoreValidationGuardsAndInternalHelpers(t *testing.T) {
	ctx := context.Background()
	canceled, cancel := context.WithCancel(ctx)
	cancel()

	if _, err := NewStore(nil, dbport.SQLiteDialect, nil); !errors.Is(err, keyring.ErrInvalid) {
		t.Fatalf("expected ErrInvalid for nil DB, got %v", err)
	}

	// boolParam across Postgres and non-Postgres dialects.
	if v := boolParam(dbport.PostgresDialect, true); v != true {
		t.Fatalf("Postgres boolParam(true) = %#v", v)
	}
	if v := boolParam(dbport.PostgresDialect, false); v != false {
		t.Fatalf("Postgres boolParam(false) = %#v", v)
	}
	if v := boolParam(dbport.SQLiteDialect, true); v != 1 {
		t.Fatalf("SQLite boolParam(true) = %#v", v)
	}
	if v := boolParam(dbport.SQLiteDialect, false); v != 0 {
		t.Fatalf("SQLite boolParam(false) = %#v", v)
	}

	db := openTestSQLite(t, true)
	store, err := NewStore(db, dbport.SQLiteDialect, nil)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}

	// Nil store / nil ctx / canceled ctx across all methods.
	var nilStore *Store
	validKey, _ := keyring.GenerateKey("p.test", keyring.AlgAES256GCM, time.Now().UTC())
	for name, call := range map[string]func() error{
		"nilStore.Active":        func() error { _, err := nilStore.Active(ctx, "p"); return err },
		"nilCtx.Active":          func() error { _, err := store.Active(nil, "p"); return err },
		"nilStore.Get":           func() error { _, err := nilStore.Get(ctx, "p", "k"); return err },
		"nilCtx.Get":             func() error { _, err := store.Get(nil, "p", "k"); return err },
		"nilStore.List":          func() error { _, err := nilStore.List(ctx, "p"); return err },
		"nilCtx.List":            func() error { _, err := store.List(nil, "p"); return err },
		"nilStore.PutIfNoActive": func() error { _, _, err := nilStore.PutIfNoActive(ctx, validKey); return err },
		"nilCtx.PutIfNoActive":   func() error { _, _, err := store.PutIfNoActive(nil, validKey); return err },
		"nilStore.Rotate":        func() error { return nilStore.Rotate(ctx, validKey) },
		"nilCtx.Rotate":          func() error { return store.Rotate(nil, validKey) },
		"nilStore.Revoke":        func() error { return nilStore.Revoke(ctx, "p", "k") },
		"nilCtx.Revoke":          func() error { return store.Revoke(nil, "p", "k") },
	} {
		if err := call(); !errors.Is(err, keyring.ErrInvalid) {
			t.Fatalf("%s: expected ErrInvalid, got %v", name, err)
		}
	}

	for name, call := range map[string]func() error{
		"canceled.Active":        func() error { _, err := store.Active(canceled, "p"); return err },
		"canceled.Get":           func() error { _, err := store.Get(canceled, "p", "k"); return err },
		"canceled.List":          func() error { _, err := store.List(canceled, "p"); return err },
		"canceled.PutIfNoActive": func() error { _, _, err := store.PutIfNoActive(canceled, validKey); return err },
		"canceled.Rotate":        func() error { return store.Rotate(canceled, validKey) },
		"canceled.Revoke":        func() error { return store.Revoke(canceled, "p", "k") },
	} {
		if err := call(); !errors.Is(err, context.Canceled) {
			t.Fatalf("%s: expected context.Canceled, got %v", name, err)
		}
	}

	// encodeMaterial empty material and wrapper Encrypt failure.
	if _, _, err := store.encodeMaterial(ctx, keyring.Key{}); !errors.Is(err, keyring.ErrInvalid) {
		t.Fatalf("encodeMaterial empty: %v", err)
	}
	encBoom := errors.New("kms encrypt down")
	decBoom := errors.New("kms decrypt down")
	failStore, _ := NewStore(db, dbport.SQLiteDialect, failingEncryptor{encErr: encBoom, decErr: decBoom})
	if _, _, err := failStore.PutIfNoActive(ctx, validKey); !errors.Is(err, encBoom) {
		t.Fatalf("PutIfNoActive encrypt failure: %v", err)
	}
	if err := failStore.Rotate(ctx, validKey); !errors.Is(err, encBoom) {
		t.Fatalf("Rotate encrypt failure: %v", err)
	}

	// decodeMaterial wrapper Decrypt failure & corrupted base64.
	if _, err := failStore.decodeMaterial(ctx, "p", "k1", keyring.AlgAES256GCM, true, "pgk1:x"); !errors.Is(err, decBoom) {
		t.Fatalf("decodeMaterial wrapper decrypt failure: %v", err)
	}
	if _, err := store.decodeMaterial(ctx, "p", "k1", keyring.AlgAES256GCM, false, "!!!bad!!!"); !errors.Is(err, keyring.ErrDecryptFailed) {
		t.Fatalf("decodeMaterial corrupted base64: %v", err)
	}

	// scanKey error paths: generic scan error, bad bool, bad created_at, bad expires_at.
	scanErr := errors.New("scan boom")
	if _, err := store.scanKey(ctx, stubScanner{err: scanErr}); !errors.Is(err, scanErr) {
		t.Fatalf("scanKey generic err: %v", err)
	}
	if _, err := store.scanKey(ctx, stubScanner{vals: []any{"p", "k1", "AES-256-GCM", "active", struct{}{}, "abc", "2026-01-01T00:00:00Z", nil}}); err == nil {
		t.Fatalf("scanKey bad bool expected error")
	}
	if _, err := store.scanKey(ctx, stubScanner{vals: []any{"p", "k1", "AES-256-GCM", "active", int64(0), "abc", "not-a-ts", nil}}); err == nil {
		t.Fatalf("scanKey bad created_at expected error")
	}
	if _, err := store.scanKey(ctx, stubScanner{vals: []any{"p", "k1", "AES-256-GCM", "active", int64(0), "abc", "2026-01-01T00:00:00Z", "not-a-ts"}}); err == nil {
		t.Fatalf("scanKey bad expires_at expected error")
	}
}

func TestStoreSQLiteErrorAndLifecycleEdgeCases(t *testing.T) {
	ctx := context.Background()
	db := openTestSQLite(t, true)

	kek := make([]byte, 32)
	_, _ = rand.Read(kek)
	wrapper, _ := keyring.StaticEncryptor("kek-1", kek)
	store, err := NewStore(db, dbport.SQLiteDialect, wrapper)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}

	// Invalid key & non-active key rejections on PutIfNoActive & Rotate.
	if _, _, err := store.PutIfNoActive(ctx, keyring.Key{}); !errors.Is(err, keyring.ErrInvalid) {
		t.Fatalf("PutIfNoActive invalid key: %v", err)
	}
	retiringKey, _ := keyring.GenerateKey("p.edge", keyring.AlgAES256GCM, time.Now().UTC())
	retiringKey.State = keyring.StateRetiring
	if _, _, err := store.PutIfNoActive(ctx, retiringKey); !errors.Is(err, keyring.ErrInvalid) {
		t.Fatalf("PutIfNoActive retiring key: %v", err)
	}
	if err := store.Rotate(ctx, keyring.Key{}); !errors.Is(err, keyring.ErrInvalid) {
		t.Fatalf("Rotate invalid key: %v", err)
	}
	if err := store.Rotate(ctx, retiringKey); !errors.Is(err, keyring.ErrInvalid) {
		t.Fatalf("Rotate retiring key: %v", err)
	}

	// PutIfNoActive insert then second call returns existing with created=false.
	exp := time.Now().UTC().Add(48 * time.Hour).Truncate(time.Microsecond)
	k1, _ := keyring.GenerateKey("p.edge", keyring.AlgAES256GCM, time.Now().UTC())
	k1.ExpiresAt = &exp
	got1, created, err := store.PutIfNoActive(ctx, k1)
	if err != nil || !created || got1.ID != k1.ID {
		t.Fatalf("PutIfNoActive first: created=%v err=%v", created, err)
	}
	k2, _ := keyring.GenerateKey("p.edge", keyring.AlgAES256GCM, time.Now().UTC())
	got2, created, err := store.PutIfNoActive(ctx, k2)
	if err != nil || created || got2.ID != k1.ID {
		t.Fatalf("PutIfNoActive conflict: id=%q created=%v err=%v", got2.ID, created, err)
	}

	// Rotate with ExpiresAt succeeds; rotating with duplicate ID fails inside tx.
	k2.ExpiresAt = &exp
	if err := store.Rotate(ctx, k2); err != nil {
		t.Fatalf("Rotate with ExpiresAt: %v", err)
	}
	if err := store.Rotate(ctx, k2); err == nil {
		t.Fatalf("expected error rotating with duplicate key ID")
	}

	// List parses expires_at properly.
	meta, err := store.List(ctx, "p.edge")
	if err != nil || len(meta) != 2 || meta[0].ExpiresAt == nil {
		t.Fatalf("List with ExpiresAt: %+v err=%v", meta, err)
	}

	// Revoke nonexistent key fails with ErrKeyNotFound.
	if err := store.Revoke(ctx, "p.edge", "does-not-exist"); !errors.Is(err, keyring.ErrKeyNotFound) {
		t.Fatalf("Revoke missing: expected ErrKeyNotFound, got %v", err)
	}
	// Get nonexistent key returns ErrKeyNotFound.
	if _, err := store.Get(ctx, "p.edge", "does-not-exist"); !errors.Is(err, keyring.ErrKeyNotFound) {
		t.Fatalf("Get missing: expected ErrKeyNotFound, got %v", err)
	}

	// Corrupt created_at / expires_at in DB to exercise List ParseTimestamp errors.
	table := dbport.SQLiteDialect.Table("pangolin_security", "keyring_keys")
	if _, err := db.ExecContext(ctx, "UPDATE "+table+" SET expires_at = 'bad-ts' WHERE key_id = ?", k2.ID); err != nil {
		t.Fatalf("corrupt expires_at: %v", err)
	}
	if _, err := store.List(ctx, "p.edge"); err == nil {
		t.Fatalf("expected List error on corrupt expires_at")
	}
	if _, err := db.ExecContext(ctx, "UPDATE "+table+" SET created_at = 'bad-ts' WHERE key_id = ?", k2.ID); err != nil {
		t.Fatalf("corrupt created_at: %v", err)
	}
	if _, err := store.List(ctx, "p.edge"); err == nil {
		t.Fatalf("expected List error on corrupt created_at")
	}

	// Unmigrated DB exercises SQL exec/query error branches (including Rotate demoteSQL).
	emptyDB := openTestSQLite(t, false)
	emptyStore, _ := NewStore(emptyDB, dbport.SQLiteDialect, nil)
	k3, _ := keyring.GenerateKey("p.err", keyring.AlgAES256GCM, time.Now().UTC())
	if _, err := emptyStore.List(ctx, "p.err"); err == nil {
		t.Fatalf("expected List error on missing table")
	}
	if _, _, err := emptyStore.PutIfNoActive(ctx, k3); err == nil {
		t.Fatalf("expected PutIfNoActive error on missing table")
	}
	if err := emptyStore.Rotate(ctx, k3); err == nil {
		t.Fatalf("expected Rotate error on missing table")
	}
	if err := emptyStore.Revoke(ctx, "p.err", "k3"); err == nil {
		t.Fatalf("expected Revoke error on missing table")
	}

	// Closed DB exercises BeginTx failure.
	_ = emptyDB.Close()
	if err := emptyStore.Rotate(ctx, k3); err == nil {
		t.Fatalf("expected Rotate BeginTx error on closed DB")
	}
}
