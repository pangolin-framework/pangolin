// Package idempotency reserves command keys and their success result in one UOW.
package idempotency

import (
	"bytes"
	"context"
	"crypto/sha256"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/security/scope"
)

var ErrConflict = errors.New("IDEMPOTENCY_CONFLICT")
var ErrInProgress = errors.New("IDEMPOTENCY_IN_PROGRESS")
var ErrExpired = errors.New("IDEMPOTENCY_EXPIRED")

type Config struct {
	MaxKeyBytes, MaxBodyBytes int
	RetryWindow, Retention    time.Duration
	Protect, Unprotect        func([]byte) ([]byte, error)
	// Dialect selects SQL generation for PostgreSQL, MySQL, or SQLite.
	// A zero value defaults to database.PostgresDialect for backward compatibility.
	Dialect database.Dialect
	// Clock optionally supplies a deterministic UTC clock for retention expiry.
	Clock clock.Clock
}
type Store struct {
	config    Config
	authorize func(context.Context, string) error
}

const (
	maxTenantIDLen      = 128
	maxScopeKindLen     = 64
	maxScopeIDLen       = 128
	maxPrincipalKindLen = 32
	maxPrincipalIDLen   = 128
	maxOperationLen     = 128
	maxKeyLen           = 128
)

func New(c Config, authorize func(context.Context, string) error) (*Store, error) {
	if c.MaxKeyBytes <= 0 || c.MaxKeyBytes > maxKeyLen || c.MaxBodyBytes <= 0 || c.RetryWindow <= 0 || c.Retention < c.RetryWindow || c.Protect == nil || c.Unprotect == nil || authorize == nil {
		return nil, uow.ErrOptionsInvalid
	}
	c.Dialect = c.Dialect.Effective()
	c.Clock = clock.Effective(c.Clock)
	return &Store{c, authorize}, nil
}

func (s *Store) now() time.Time { return clock.Effective(s.config.Clock).Now().UTC() }

// CanonicalFingerprint hashes canonical JSON, including the caller's operation
// and current full owner in the DB unique key. Invalid JSON is rejected.
func CanonicalFingerprint(body []byte) ([]byte, error) {
	var value any
	d := json.NewDecoder(bytes.NewReader(body))
	d.UseNumber()
	if err := d.Decode(&value); err != nil {
		return nil, err
	}
	if !json.Valid(body) {
		return nil, uow.ErrOptionsInvalid
	}
	raw, err := json.Marshal(value)
	if err != nil {
		return nil, err
	}
	hash := sha256.Sum256(raw)
	return hash[:], nil
}
func (s *Store) identity(ctx context.Context, operation, key string) (scope.ScopeBinding, error) {
	b, ok := scope.Current(ctx)
	if !ok {
		return b, scope.ErrDenied
	}
	if operation == "" || key == "" || len(operation) > maxOperationLen || len(key) > s.config.MaxKeyBytes || len(key) > maxKeyLen {
		return b, uow.ErrOptionsInvalid
	}
	if len(b.Ref.TenantID) > maxTenantIDLen || len(b.Ref.Kind) > maxScopeKindLen || len(b.Ref.ID) > maxScopeIDLen ||
		len(b.Principal.Kind) > maxPrincipalKindLen || len(b.Principal.ID) > maxPrincipalIDLen {
		return b, uow.ErrOptionsInvalid
	}
	if err := s.authorize(ctx, operation); err != nil {
		return b, err
	}
	return b, nil
}

func sameIdentity(b scope.ScopeBinding, operation, key, tenantID, scopeKind, scopeID, principalKind, principalID, gotOp, gotKey string) bool {
	return tenantID == b.Ref.TenantID &&
		scopeKind == b.Ref.Kind &&
		scopeID == b.Ref.ID &&
		principalKind == b.Principal.Kind &&
		principalID == b.Principal.ID &&
		gotOp == operation &&
		gotKey == key
}

// Execute requires an existing write UOW. A pending key is never independently
// committed. work must return a safe replay result before the root completes.
func (s *Store) Execute(ctx context.Context, operation, key string, body []byte, work func(context.Context) ([]byte, error)) (resultValue []byte, replayed bool, returned error) {
	defer func() {
		if panicValue := recover(); panicValue != nil {
			_ = uow.Fail(ctx, errors.New("idempotency callback panicked"))
			panic(panicValue)
		}
		if returned != nil {
			returned = uow.Fail(ctx, returned)
		}
	}()
	if work == nil {
		return nil, false, uow.ErrOptionsInvalid
	}
	b, err := s.identity(ctx, operation, key)
	if err != nil {
		return nil, false, err
	}
	if len(body) > s.config.MaxBodyBytes {
		return nil, false, uow.ErrOptionsInvalid
	}
	hash, err := CanonicalFingerprint(body)
	if err != nil {
		return nil, false, err
	}
	if err := uow.Check(ctx, true); err != nil {
		return nil, false, err
	}
	ex, err := database.Current(ctx)
	if err != nil {
		return nil, false, err
	}
	d := s.config.Dialect.Effective()
	tbl := d.Table("pangolin_idempotency", "results")
	keyCol := d.Identifier("key")
	now := s.now()
	expiresAt := now.Add(s.config.Retention)

	keyArgs := []any{b.Ref.TenantID, b.Ref.Kind, b.Ref.ID, b.Principal.Kind, b.Principal.ID, operation, key}
	insertSQL := d.InsertIgnoreSQL(tbl, []string{
		"tenant_id", "scope_kind", "scope_id", "principal_kind", "principal_id",
		"operation", "key", "fingerprint", "expires_at", "created_at",
	})
	insertArgs := append(append([]any(nil), keyArgs...), hash, database.TimestampParam(d, expiresAt), database.TimestampParam(d, now))
	res, err := ex.Exec(ctx, insertSQL, insertArgs...)
	if err != nil {
		if ctx.Err() != nil {
			return nil, false, errors.Join(ErrInProgress, err)
		}
		return nil, false, err
	}
	if res.RowsAffected == 0 {
		var gotTenant, gotScopeKind, gotScopeID, gotPrincipalKind, gotPrincipalID, gotOp, gotKey string
		var storedHash, result []byte
		var rawExpires, rawCompleted any
		selectSQL := fmt.Sprintf(
			"SELECT tenant_id,scope_kind,scope_id,principal_kind,principal_id,operation,%s,fingerprint,result,expires_at,completed FROM %s WHERE tenant_id=%s AND scope_kind=%s AND scope_id=%s AND principal_kind=%s AND principal_id=%s AND operation=%s AND %s=%s",
			keyCol, tbl, d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4), d.Placeholder(5), d.Placeholder(6), keyCol, d.Placeholder(7),
		)
		err = ex.QueryRow(ctx, selectSQL, keyArgs...).Scan(&gotTenant, &gotScopeKind, &gotScopeID, &gotPrincipalKind, &gotPrincipalID, &gotOp, &gotKey, &storedHash, &result, &rawExpires, &rawCompleted)
		if err != nil {
			return nil, false, errors.Join(ErrInProgress, err)
		}
		if !sameIdentity(b, operation, key, gotTenant, gotScopeKind, gotScopeID, gotPrincipalKind, gotPrincipalID, gotOp, gotKey) {
			return nil, false, ErrConflict
		}
		expTime, parseErr := database.ParseTimestamp(rawExpires)
		if parseErr != nil {
			return nil, false, parseErr
		}
		done, boolErr := database.ParseBool(rawCompleted)
		if boolErr != nil {
			return nil, false, boolErr
		}
		if !expTime.After(now) {
			return nil, false, ErrExpired
		}
		if !equal(hash, storedHash) {
			return nil, false, ErrConflict
		}
		if !done {
			return nil, false, ErrInProgress
		}
		result, err = s.config.Unprotect(result)
		return result, true, err
	}
	result, err := work(ctx)
	if err != nil {
		return nil, false, err
	}
	if len(result) > s.config.MaxBodyBytes {
		return nil, false, uow.Fail(ctx, uow.ErrOptionsInvalid)
	}
	protected, err := s.config.Protect(result)
	if err != nil {
		return nil, false, err
	}
	updateSQL := fmt.Sprintf(
		"UPDATE %s SET result=%s,completed=%s WHERE tenant_id=%s AND scope_kind=%s AND scope_id=%s AND principal_kind=%s AND principal_id=%s AND operation=%s AND %s=%s",
		tbl, d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4), d.Placeholder(5), d.Placeholder(6), d.Placeholder(7), d.Placeholder(8), keyCol, d.Placeholder(9),
	)
	updateArgs := append([]any{protected, true}, keyArgs...)
	updRes, err := ex.Exec(ctx, updateSQL, updateArgs...)
	if err != nil {
		return nil, false, err
	}
	if updRes.RowsAffected != 1 {
		return nil, false, fmt.Errorf("idempotency completion updated %d rows, want 1", updRes.RowsAffected)
	}
	return result, false, nil
}
func equal(a, b []byte) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

type Result struct {
	State   string
	Payload []byte
}

// Query must run in a new authorized read UOW after Unknown. Missing is unknown,
// never proof of rollback. It cannot read another principal or owner's result.
func (s *Store) Query(ctx context.Context, operation, key string) (Result, error) {
	b, err := s.identity(ctx, operation, key)
	if err != nil {
		return Result{}, err
	}
	ex, err := database.Current(ctx)
	if err != nil {
		return Result{}, err
	}
	d := s.config.Dialect.Effective()
	tbl := d.Table("pangolin_idempotency", "results")
	keyCol := d.Identifier("key")
	selectSQL := fmt.Sprintf(
		"SELECT tenant_id,scope_kind,scope_id,principal_kind,principal_id,operation,%s,result,expires_at,completed FROM %s WHERE tenant_id=%s AND scope_kind=%s AND scope_id=%s AND principal_kind=%s AND principal_id=%s AND operation=%s AND %s=%s",
		keyCol, tbl, d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4), d.Placeholder(5), d.Placeholder(6), keyCol, d.Placeholder(7),
	)
	var gotTenant, gotScopeKind, gotScopeID, gotPrincipalKind, gotPrincipalID, gotOp, gotKey string
	var raw []byte
	var rawExpires, rawCompleted any
	err = ex.QueryRow(ctx, selectSQL, b.Ref.TenantID, b.Ref.Kind, b.Ref.ID, b.Principal.Kind, b.Principal.ID, operation, key).Scan(&gotTenant, &gotScopeKind, &gotScopeID, &gotPrincipalKind, &gotPrincipalID, &gotOp, &gotKey, &raw, &rawExpires, &rawCompleted)
	if errors.Is(err, database.ErrNoRows) {
		return Result{State: "unknown"}, nil
	}
	if err != nil {
		return Result{}, err
	}
	if !sameIdentity(b, operation, key, gotTenant, gotScopeKind, gotScopeID, gotPrincipalKind, gotPrincipalID, gotOp, gotKey) {
		return Result{State: "unknown"}, nil
	}
	expTime, err := database.ParseTimestamp(rawExpires)
	if err != nil {
		return Result{}, err
	}
	done, err := database.ParseBool(rawCompleted)
	if err != nil {
		return Result{}, err
	}
	if !expTime.After(s.now()) {
		return Result{State: "expired"}, nil
	}
	if !done {
		return Result{State: "in_progress"}, nil
	}
	raw, err = s.config.Unprotect(raw)
	return Result{State: "succeeded", Payload: raw}, err
}

//go:embed migrations/*.sql
var Migrations embed.FS

//go:embed migrations_mysql/*.sql
var migrationsMySQL embed.FS

//go:embed migrations_sqlite/*.sql
var migrationsSQLite embed.FS

// MigrationsFor returns the idempotency SQL migrations rooted directly at the
// SQL files for engine (PostgreSQL, MySQL, or SQLite).
func MigrationsFor(engine database.Engine) fs.FS {
	switch engine {
	case database.EngineMySQL:
		sub, _ := fs.Sub(migrationsMySQL, "migrations_mysql")
		return sub
	case database.EngineSQLite:
		sub, _ := fs.Sub(migrationsSQLite, "migrations_sqlite")
		return sub
	default:
		sub, _ := fs.Sub(Migrations, "migrations")
		return sub
	}
}
