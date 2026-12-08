// Package database implements a driver-neutral persistent keyring.Store across
// PostgreSQL, MySQL, and SQLite with atomic idempotent auto-initialization and
// optional key-encryption-key (KEK) wrapping.
package database

import (
	"context"
	"database/sql"
	"embed"
	"encoding/base64"
	"errors"
	"fmt"
	"io/fs"
	"strings"
	"time"

	dbport "github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/security/keyring"
)

//go:embed migrations_postgres/*.sql
var migrationsPostgres embed.FS

//go:embed migrations_mysql/*.sql
var migrationsMySQL embed.FS

//go:embed migrations_sqlite/*.sql
var migrationsSQLite embed.FS

// MigrationsFor returns the keyring SQL migrations rooted directly at the SQL
// files for engine (PostgreSQL, MySQL, or SQLite).
func MigrationsFor(engine dbport.Engine) fs.FS {
	switch engine {
	case dbport.EngineMySQL:
		sub, _ := fs.Sub(migrationsMySQL, "migrations_mysql")
		return sub
	case dbport.EngineSQLite:
		sub, _ := fs.Sub(migrationsSQLite, "migrations_sqlite")
		return sub
	default:
		sub, _ := fs.Sub(migrationsPostgres, "migrations_postgres")
		return sub
	}
}

// Store persists versioned keyring entries in PostgreSQL, MySQL, or SQLite.
// Composition owns closing the injected *sql.DB. When Wrapper is configured,
// raw key material is envelope-encrypted before writing and decrypted on read.
// When called inside an active persistence/uow scope, operations participate in
// the active UOW transaction via database.Current(ctx).
type Store struct {
	DB      *sql.DB
	Dialect dbport.Dialect
	// Wrapper is an optional master KEK EnvelopeEncryptor. When nil, key
	// material is stored base64-encoded for zero-config single-binary / SQLite
	// self-hosted deployments. Rows stored with Wrapper require Wrapper on read.
	Wrapper keyring.EnvelopeEncryptor
}

// NewStore validates db and constructs a persistent keyring Store.
func NewStore(db *sql.DB, dialect dbport.Dialect, wrapper keyring.EnvelopeEncryptor) (*Store, error) {
	if db == nil {
		return nil, fmt.Errorf("%w: nil *sql.DB", keyring.ErrInvalid)
	}
	return &Store{
		DB:      db,
		Dialect: dialect.Effective(),
		Wrapper: wrapper,
	}, nil
}

type sqlRows interface {
	Next() bool
	Scan(dest ...any) error
	Close()
	Err() error
}

type stdRows struct{ *sql.Rows }

func (r stdRows) Close() { _ = r.Rows.Close() }

type sqlDBLike interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

type queryExec interface {
	exec(ctx context.Context, query string, args ...any) (int64, error)
	query(ctx context.Context, query string, args ...any) (sqlRows, error)
	queryRow(ctx context.Context, query string, args ...any) dbport.Row
}

type uowExec struct{ ex dbport.Executor }

func (e uowExec) exec(ctx context.Context, query string, args ...any) (int64, error) {
	res, err := e.ex.Exec(ctx, query, args...)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected, nil
}

func (e uowExec) query(ctx context.Context, query string, args ...any) (sqlRows, error) {
	return e.ex.Query(ctx, query, args...)
}

func (e uowExec) queryRow(ctx context.Context, query string, args ...any) dbport.Row {
	return e.ex.QueryRow(ctx, query, args...)
}

type stdExec struct{ db sqlDBLike }

func (e stdExec) exec(ctx context.Context, query string, args ...any) (int64, error) {
	res, err := e.db.ExecContext(ctx, query, args...)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

func (e stdExec) query(ctx context.Context, query string, args ...any) (sqlRows, error) {
	rows, err := e.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	return stdRows{Rows: rows}, nil
}

func (e stdExec) queryRow(ctx context.Context, query string, args ...any) dbport.Row {
	return e.db.QueryRowContext(ctx, query, args...)
}

func (s *Store) resolveExec(ctx context.Context) (queryExec, bool, error) {
	ex, err := dbport.Current(ctx)
	if err == nil {
		if cerr := ctx.Err(); cerr != nil {
			return nil, false, cerr
		}
		return uowExec{ex: ex}, true, nil
	}
	if !errors.Is(err, uow.ErrRequired) {
		return nil, false, err
	}
	if cerr := ctx.Err(); cerr != nil {
		return nil, false, cerr
	}
	return stdExec{db: s.DB}, false, nil
}

func (s *Store) table() string {
	return s.Dialect.Effective().Table("pangolin_security", "keyring_keys")
}

func wrapAADV2(purpose, keyID string, alg keyring.Algorithm) []byte {
	a := string(alg)
	return []byte(fmt.Sprintf("v2|%d:%s|%d:%s|%d:%s", len(purpose), purpose, len(keyID), keyID, len(a), a))
}

func wrapAADLegacy(purpose, keyID string, alg keyring.Algorithm) []byte {
	return []byte(purpose + ":" + keyID + ":" + string(alg))
}

func (s *Store) encodeMaterial(ctx context.Context, k keyring.Key) (wrapped bool, encoded string, err error) {
	raw := k.Material.Bytes()
	if len(raw) == 0 {
		return false, "", fmt.Errorf("%w: empty material", keyring.ErrInvalid)
	}
	defer clear(raw)
	if s.Wrapper == nil {
		return false, base64.RawStdEncoding.EncodeToString(raw), nil
	}
	aad := wrapAADV2(k.Purpose, k.ID, k.Algorithm)
	sealed, err := s.Wrapper.Encrypt(ctx, "keyring.wrap", raw, aad)
	if err != nil {
		return false, "", err
	}
	return true, string(sealed), nil
}

func (s *Store) decodeMaterial(ctx context.Context, purpose, keyID string, alg keyring.Algorithm, wrapped bool, encoded string) (keyring.SecretBytes, error) {
	if wrapped {
		if s.Wrapper == nil {
			return keyring.SecretBytes{}, fmt.Errorf("%w: key %q is wrapped but no Wrapper is configured", keyring.ErrDecryptFailed, keyID)
		}
		plain, err := s.Wrapper.Decrypt(ctx, "keyring.wrap", []byte(encoded), wrapAADV2(purpose, keyID, alg))
		if err != nil && errors.Is(err, keyring.ErrDecryptFailed) {
			if legacyPlain, legacyErr := s.Wrapper.Decrypt(ctx, "keyring.wrap", []byte(encoded), wrapAADLegacy(purpose, keyID, alg)); legacyErr == nil {
				plain, err = legacyPlain, nil
			}
		}
		if err != nil {
			return keyring.SecretBytes{}, err
		}
		secret := keyring.NewSecretBytes(plain)
		clear(plain)
		return secret, nil
	}
	raw, err := base64.RawStdEncoding.DecodeString(strings.TrimSpace(encoded))
	if err != nil || len(raw) == 0 {
		clear(raw)
		return keyring.SecretBytes{}, fmt.Errorf("%w: corrupted stored key material", keyring.ErrDecryptFailed)
	}
	secret := keyring.NewSecretBytes(raw)
	clear(raw)
	return secret, nil
}

func (s *Store) scanKey(ctx context.Context, scanner interface{ Scan(...any) error }) (keyring.Key, error) {
	var (
		purpose      string
		keyID        string
		alg          string
		state        string
		wrappedRaw   any
		materialData string
		createdRaw   any
		expiresRaw   any
	)
	if err := scanner.Scan(&purpose, &keyID, &alg, &state, &wrappedRaw, &materialData, &createdRaw, &expiresRaw); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return keyring.Key{}, keyring.ErrKeyNotFound
		}
		return keyring.Key{}, err
	}
	wrapped, err := dbport.ParseBool(wrappedRaw)
	if err != nil {
		return keyring.Key{}, err
	}
	createdAt, err := dbport.ParseTimestamp(createdRaw)
	if err != nil {
		return keyring.Key{}, err
	}
	var expiresAt *time.Time
	if expiresRaw != nil {
		t, err := dbport.ParseTimestamp(expiresRaw)
		if err != nil {
			return keyring.Key{}, err
		}
		expiresAt = &t
	}
	material, err := s.decodeMaterial(ctx, purpose, keyID, keyring.Algorithm(alg), wrapped, materialData)
	if err != nil {
		return keyring.Key{}, err
	}
	return keyring.Key{
		ID:        keyID,
		Purpose:   purpose,
		Algorithm: keyring.Algorithm(alg),
		State:     keyring.State(state),
		CreatedAt: createdAt,
		ExpiresAt: expiresAt,
		Material:  material,
	}, nil
}

// Active returns the single active key for purpose or keyring.ErrKeyNotFound.
func (s *Store) Active(ctx context.Context, purpose string) (keyring.Key, error) {
	if s == nil || s.DB == nil || ctx == nil {
		return keyring.Key{}, keyring.ErrInvalid
	}
	exec, _, err := s.resolveExec(ctx)
	if err != nil {
		return keyring.Key{}, err
	}
	d := s.Dialect.Effective()
	query := fmt.Sprintf(
		"SELECT purpose, key_id, algorithm, state, wrapped, material_data, created_at, expires_at FROM %s WHERE active_purpose = %s",
		s.table(), d.Placeholder(1),
	)
	return s.scanKey(ctx, exec.queryRow(ctx, query, purpose))
}

// Get retrieves one key by (purpose, keyID).
func (s *Store) Get(ctx context.Context, purpose, keyID string) (keyring.Key, error) {
	if s == nil || s.DB == nil || ctx == nil {
		return keyring.Key{}, keyring.ErrInvalid
	}
	exec, _, err := s.resolveExec(ctx)
	if err != nil {
		return keyring.Key{}, err
	}
	d := s.Dialect.Effective()
	query := fmt.Sprintf(
		"SELECT purpose, key_id, algorithm, state, wrapped, material_data, created_at, expires_at FROM %s WHERE purpose = %s AND key_id = %s",
		s.table(), d.Placeholder(1), d.Placeholder(2),
	)
	return s.scanKey(ctx, exec.queryRow(ctx, query, purpose, keyID))
}

// List returns safe metadata for all keys under purpose ordered newest first.
func (s *Store) List(ctx context.Context, purpose string) ([]keyring.KeyMetadata, error) {
	if s == nil || s.DB == nil || ctx == nil {
		return nil, keyring.ErrInvalid
	}
	exec, _, err := s.resolveExec(ctx)
	if err != nil {
		return nil, err
	}
	d := s.Dialect.Effective()
	query := fmt.Sprintf(
		"SELECT purpose, key_id, algorithm, state, created_at, expires_at FROM %s WHERE purpose = %s ORDER BY created_at DESC, key_id ASC",
		s.table(), d.Placeholder(1),
	)
	rows, err := exec.query(ctx, query, purpose)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []keyring.KeyMetadata
	for rows.Next() {
		var (
			p, kid, alg, state string
			createdRaw         any
			expiresRaw         any
		)
		if err := rows.Scan(&p, &kid, &alg, &state, &createdRaw, &expiresRaw); err != nil {
			return nil, err
		}
		createdAt, err := dbport.ParseTimestamp(createdRaw)
		if err != nil {
			return nil, err
		}
		var expiresAt *time.Time
		if expiresRaw != nil {
			t, err := dbport.ParseTimestamp(expiresRaw)
			if err != nil {
				return nil, err
			}
			expiresAt = &t
		}
		out = append(out, keyring.KeyMetadata{
			ID:        kid,
			Purpose:   p,
			Algorithm: keyring.Algorithm(alg),
			State:     keyring.State(state),
			CreatedAt: createdAt,
			ExpiresAt: expiresAt,
		})
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

// PutIfNoActive atomically inserts key as active if and only if no active key
// exists for key.Purpose. Concurrent callers across multiple instances converge
// on the single winning row via the UNIQUE(active_purpose) constraint.
func (s *Store) PutIfNoActive(ctx context.Context, key keyring.Key) (keyring.Key, bool, error) {
	if s == nil || s.DB == nil || ctx == nil {
		return keyring.Key{}, false, keyring.ErrInvalid
	}
	exec, _, err := s.resolveExec(ctx)
	if err != nil {
		return keyring.Key{}, false, err
	}
	if err := keyring.ValidateKey(key); err != nil {
		return keyring.Key{}, false, err
	}
	if key.State != keyring.StateActive {
		return keyring.Key{}, false, fmt.Errorf("%w: PutIfNoActive requires active key", keyring.ErrInvalid)
	}
	wrapped, materialData, err := s.encodeMaterial(ctx, key)
	if err != nil {
		return keyring.Key{}, false, err
	}
	d := s.Dialect.Effective()
	cols := []string{"purpose", "key_id", "algorithm", "state", "active_purpose", "wrapped", "material_data", "created_at", "expires_at"}
	query := d.InsertIgnoreSQL(s.table(), cols)
	var expParam any
	if key.ExpiresAt != nil {
		expParam = dbport.TimestampParam(d, *key.ExpiresAt)
	}
	affected, err := exec.exec(ctx, query,
		key.Purpose,
		key.ID,
		string(key.Algorithm),
		string(keyring.StateActive),
		key.Purpose,
		boolParam(d, wrapped),
		materialData,
		dbport.TimestampParam(d, key.CreatedAt),
		expParam,
	)
	if err != nil {
		if dbport.IsUniqueViolation(err) {
			existing, readErr := s.Active(ctx, key.Purpose)
			if readErr != nil {
				return keyring.Key{}, false, readErr
			}
			return existing, false, nil
		}
		return keyring.Key{}, false, err
	}
	if affected == 1 {
		return key.Clone(), true, nil
	}
	existing, err := s.Active(ctx, key.Purpose)
	if err != nil {
		return keyring.Key{}, false, err
	}
	return existing, false, nil
}

// Rotate atomically demotes any existing active key for next.Purpose to
// retiring and inserts next as the new active key inside one transaction.
func (s *Store) Rotate(ctx context.Context, next keyring.Key) error {
	if s == nil || s.DB == nil || ctx == nil {
		return keyring.ErrInvalid
	}
	exec, inUOW, err := s.resolveExec(ctx)
	if err != nil {
		return err
	}
	if err := keyring.ValidateKey(next); err != nil {
		return err
	}
	if next.State != keyring.StateActive {
		return fmt.Errorf("%w: Rotate requires active next key", keyring.ErrInvalid)
	}
	wrapped, materialData, err := s.encodeMaterial(ctx, next)
	if err != nil {
		return err
	}
	if inUOW {
		if err := uow.Check(ctx, true); err != nil {
			return err
		}
		return s.rotateWith(ctx, exec, next, wrapped, materialData)
	}
	//archguard:allow-raw-sql reason=infrastructure keyring rotation transaction outside any business UOW
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if err := s.rotateWith(ctx, stdExec{db: tx}, next, wrapped, materialData); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) rotateWith(ctx context.Context, exec queryExec, next keyring.Key, wrapped bool, materialData string) error {
	d := s.Dialect.Effective()
	demoteSQL := fmt.Sprintf(
		"UPDATE %s SET state = %s, active_purpose = NULL WHERE active_purpose = %s",
		s.table(), d.Placeholder(1), d.Placeholder(2),
	)
	if _, err := exec.exec(ctx, demoteSQL, string(keyring.StateRetiring), next.Purpose); err != nil {
		return err
	}
	insertSQL := fmt.Sprintf(
		"INSERT INTO %s(purpose, key_id, algorithm, state, active_purpose, wrapped, material_data, created_at, expires_at) VALUES(%s)",
		s.table(), d.Placeholders(1, 9),
	)
	var expParam any
	if next.ExpiresAt != nil {
		expParam = dbport.TimestampParam(d, *next.ExpiresAt)
	}
	_, err := exec.exec(ctx, insertSQL,
		next.Purpose,
		next.ID,
		string(next.Algorithm),
		string(keyring.StateActive),
		next.Purpose,
		boolParam(d, wrapped),
		materialData,
		dbport.TimestampParam(d, next.CreatedAt),
		expParam,
	)
	return err
}

// Revoke transitions (purpose, keyID) to StateRevoked and clears active_purpose.
func (s *Store) Revoke(ctx context.Context, purpose, keyID string) error {
	if s == nil || s.DB == nil || ctx == nil {
		return keyring.ErrInvalid
	}
	exec, _, err := s.resolveExec(ctx)
	if err != nil {
		return err
	}
	d := s.Dialect.Effective()
	query := fmt.Sprintf(
		"UPDATE %s SET state = %s, active_purpose = NULL WHERE purpose = %s AND key_id = %s",
		s.table(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3),
	)
	affected, err := exec.exec(ctx, query, string(keyring.StateRevoked), purpose, keyID)
	if err != nil {
		return err
	}
	if affected == 0 {
		// Check whether the row exists (MySQL reports 0 rows affected if already revoked)
		// without fetching or decrypting key material.
		existsSQL := fmt.Sprintf(
			"SELECT 1 FROM %s WHERE purpose = %s AND key_id = %s",
			s.table(), d.Placeholder(1), d.Placeholder(2),
		)
		var one int
		if err := exec.queryRow(ctx, existsSQL, purpose, keyID).Scan(&one); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return keyring.ErrKeyNotFound
			}
			return err
		}
	}
	return nil
}

func boolParam(d dbport.Dialect, b bool) any {
	if d.Effective().Engine == dbport.EnginePostgres {
		return b
	}
	if b {
		return 1
	}
	return 0
}

var _ keyring.Store = (*Store)(nil)
