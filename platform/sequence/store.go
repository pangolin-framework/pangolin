// Package sequence provides a dialect-neutral, zero-retry atomic SQL sequence
// counter (PostgreSQL, MySQL 8.4, SQLite; migration 4800002_sequence.sql) and
// a declarative static CodeGenerator for formatted business codes.
package sequence

import (
	"context"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"math"
	"net/http"
	"regexp"
	"strings"

	dbport "github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/security/scope"
)

//go:embed migrations_postgres/*.sql
var migrationsPostgres embed.FS

//go:embed migrations_mysql/*.sql
var migrationsMySQL embed.FS

//go:embed migrations_sqlite/*.sql
var migrationsSQLite embed.FS

// MigrationsFor returns the sequence SQL migrations for engine.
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

var (
	// ErrInvalid indicates invalid sequence name, count, or template configuration.
	ErrInvalid = seqErr{code: "SEQUENCE_INVALID", status: http.StatusBadRequest}
	// ErrBoundary indicates Next/NextBatch was called outside a writable transactional UOW.
	ErrBoundary = seqErr{code: "SEQUENCE_UOW_REQUIRED", status: http.StatusInternalServerError}
	// ErrOverflow indicates a formatted code or counter exceeded its configured maximum.
	ErrOverflow = seqErr{code: "SEQUENCE_OVERFLOW", status: http.StatusConflict}
	// ErrNotFound indicates a requested sequence rule name is not registered.
	ErrNotFound = seqErr{code: "SEQUENCE_NOT_FOUND", status: http.StatusNotFound}
)

type seqErr struct {
	code   string
	status int
}

func (e seqErr) Error() string   { return e.code }
func (e seqErr) Code() string    { return e.code }
func (e seqErr) HTTPStatus() int { return e.status }

var validSequenceName = regexp.MustCompile(`^[A-Za-z0-9:_-]{1,128}$`)

// BatchRange is an inclusive 1-based range [Start, End] reserved atomically
// inside the caller's transactional UOW.
type BatchRange struct {
	Start int64
	End   int64
}

// Count returns the number of allocated values in the batch.
func (r BatchRange) Count() int64 {
	if r.End < r.Start {
		return 0
	}
	return r.End - r.Start + 1
}

// Counter allocates atomic, gap-free sequence numbers within the caller's UOW.
type Counter interface {
	Next(ctx context.Context, name, period string) (int64, error)
	NextBatch(ctx context.Context, name, period string, count int64) (BatchRange, error)
}

// Store implements Counter using native single-statement atomic SQL on
// PostgreSQL and SQLite, and row-locked transactional upsert on MySQL 8.4.
// Counter increments participate directly in the caller's UOW transaction so a
// rolled-back business transaction reclaims the allocated number(s).
type Store struct {
	Dialect dbport.Dialect
}

// NewStore creates a dialect-neutral sequence Store.
func NewStore(dialect dbport.Dialect) *Store {
	return &Store{Dialect: dialect.Effective()}
}

func (s *Store) table() string {
	return s.Dialect.Effective().Table("pangolin_sequence", "sequences")
}

// Next atomically increments (tenant, name, period) by 1 within the active
// writable transactional UOW and returns the new 1-based value.
func (s *Store) Next(ctx context.Context, name, period string) (int64, error) {
	r, err := s.NextBatch(ctx, name, period, 1)
	if err != nil {
		return 0, err
	}
	return r.End, nil
}

// NextBatch atomically reserves count consecutive 1-based numbers for
// (tenant, name, period) inside the active writable transactional UOW.
func (s *Store) NextBatch(ctx context.Context, name, period string, count int64) (BatchRange, error) {
	if s == nil || ctx == nil {
		return BatchRange{}, fmt.Errorf("%w: nil store or context", ErrInvalid)
	}
	name = strings.TrimSpace(name)
	period = strings.TrimSpace(period)
	if !validSequenceName.MatchString(name) || len(period) > 64 || count <= 0 {
		return BatchRange{}, fmt.Errorf("%w: invalid sequence name/period/count", ErrInvalid)
	}
	if err := uow.Check(ctx, true); err != nil {
		return BatchRange{}, fmt.Errorf("%w: %v", ErrBoundary, err)
	}
	activeUOW, ok := uow.Current(ctx)
	if !ok || !activeUOW.Options().Transactional {
		return BatchRange{}, fmt.Errorf("%w: transactional writable UOW required", ErrBoundary)
	}
	binding, ok := scope.Current(ctx)
	if !ok {
		return BatchRange{}, scope.ErrDenied
	}
	tenantID := binding.Ref.TenantID
	if binding.Ref.Kind == "host" {
		tenantID = ""
	}
	return s.nextBatchInTenant(ctx, tenantID, name, period, count)
}

// NextBatchHost atomically reserves count numbers in the Host layer (tenant_id = "")
// within the caller's writable transactional UOW. Requires an active host scope.
func (s *Store) NextBatchHost(ctx context.Context, name, period string, count int64) (BatchRange, error) {
	if s == nil || ctx == nil {
		return BatchRange{}, fmt.Errorf("%w: nil store or context", ErrInvalid)
	}
	name = strings.TrimSpace(name)
	period = strings.TrimSpace(period)
	if !validSequenceName.MatchString(name) || len(period) > 64 || count <= 0 {
		return BatchRange{}, fmt.Errorf("%w: invalid sequence name/period/count", ErrInvalid)
	}
	if err := uow.Check(ctx, true); err != nil {
		return BatchRange{}, fmt.Errorf("%w: %v", ErrBoundary, err)
	}
	activeUOW, ok := uow.Current(ctx)
	if !ok || !activeUOW.Options().Transactional {
		return BatchRange{}, fmt.Errorf("%w: transactional writable UOW required", ErrBoundary)
	}
	b, ok := scope.Current(ctx)
	if !ok || b.Ref.Kind != "host" {
		return BatchRange{}, scope.ErrDenied
	}
	return s.nextBatchInTenant(ctx, "", name, period, count)
}

func (s *Store) nextBatchInTenant(ctx context.Context, tenantID, name, period string, count int64) (BatchRange, error) {
	exec, err := dbport.Current(ctx)
	if err != nil {
		return BatchRange{}, err
	}
	d := s.Dialect.Effective()
	tbl := s.table()
	maxBefore := math.MaxInt64 - count
	var endVal int64

	switch d.Engine {
	case dbport.EngineMySQL:
		upsertSQL := fmt.Sprintf(
			"INSERT INTO %s (tenant_id, name, period, value) VALUES (?, ?, ?, CAST(LAST_INSERT_ID(?) AS SIGNED)) "+
				"ON DUPLICATE KEY UPDATE value = IF(value <= ?, CAST(LAST_INSERT_ID(value + ?) AS SIGNED), IF(LAST_INSERT_ID(0) = 0, value, 0))",
			tbl,
		)
		if _, err := exec.Exec(ctx, upsertSQL, tenantID, name, period, count, maxBefore, count); err != nil {
			return BatchRange{}, err
		}
		if err := exec.QueryRow(ctx, "SELECT CAST(LAST_INSERT_ID() AS SIGNED)").Scan(&endVal); err != nil {
			return BatchRange{}, err
		}
		if endVal == 0 {
			return BatchRange{}, fmt.Errorf("%w: sequence %q overflows int64", ErrOverflow, name)
		}
	case dbport.EngineSQLite:
		q := fmt.Sprintf(
			"INSERT INTO %s (tenant_id, name, period, value) VALUES (?, ?, ?, ?) "+
				"ON CONFLICT (tenant_id, name, period) DO UPDATE SET value = value + excluded.value "+
				"WHERE typeof(value) = 'integer' AND value <= ? "+
				"RETURNING value",
			tbl,
		)
		if err := exec.QueryRowWrite(ctx, q, tenantID, name, period, count, maxBefore).Scan(&endVal); err != nil {
			if errors.Is(err, dbport.ErrNoRows) {
				return BatchRange{}, fmt.Errorf("%w: sequence %q overflows int64", ErrOverflow, name)
			}
			return BatchRange{}, err
		}
	default: // PostgreSQL
		q := fmt.Sprintf(
			"INSERT INTO %s AS s (tenant_id, name, period, value) VALUES ($1, $2, $3, $4) "+
				"ON CONFLICT (tenant_id, name, period) DO UPDATE SET value = s.value + EXCLUDED.value "+
				"WHERE s.value <= $5 "+
				"RETURNING value",
			tbl,
		)
		if err := exec.QueryRowWrite(ctx, q, tenantID, name, period, count, maxBefore).Scan(&endVal); err != nil {
			if errors.Is(err, dbport.ErrNoRows) {
				return BatchRange{}, fmt.Errorf("%w: sequence %q overflows int64", ErrOverflow, name)
			}
			return BatchRange{}, err
		}
	}

	if endVal < count {
		return BatchRange{}, ErrOverflow
	}
	return BatchRange{Start: endVal - count + 1, End: endVal}, nil
}

var _ Counter = (*Store)(nil)
