// Package audit separates transactional required audit from independent security logs.
package audit

import (
	"context"
	"crypto/rand"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"regexp"
	"sync"
	"time"

	"github.com/pangolin-framework/pangolin/domain"
	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/security/identity"
	"github.com/pangolin-framework/pangolin/security/scope"
)

var ErrInvalid = errors.New("AUDIT_INVALID")
var identifier = regexp.MustCompile(`^[a-zA-Z0-9_.:-]{1,160}$`)

// Record carries structured, validated audit metadata.
// Core identifier fields remain strictly bounded; optional structured
// extensions live in Extra (domain.ExtraProperties) guarded against sensitive
// keys and size/depth abuse.
type Record struct {
	Action   string                 `json:"action"`
	Resource string                 `json:"resource"`
	Result   string                 `json:"result"`
	Trace    string                 `json:"trace"`
	Duration time.Duration          `json:"duration_ns"`
	Extra    domain.ExtraProperties `json:"extra_properties,omitzero"`
}

// GetExtraProperties implements domain.HasExtraProperties.
func (r *Record) GetExtraProperties() *domain.ExtraProperties { return &r.Extra }

func valid(r Record) bool {
	return identifier.MatchString(r.Action) && identifier.MatchString(r.Resource) && identifier.MatchString(r.Result) && identifier.MatchString(r.Trace) && r.Duration >= 0
}

// Recorder uses only the active write executor. Required audit failure fails UOW.
// A zero-value Recorder defaults to PostgreSQL dialect for backward compatibility;
// use NewRecorder(dialect) for configuration-driven multi-database deployments.
type Recorder struct {
	Dialect database.Dialect
	Clock   clock.Clock
}

// NewRecorder returns a transactional audit Recorder configured for dialect.
func NewRecorder(dialect database.Dialect) Recorder {
	return Recorder{Dialect: dialect.Effective()}
}

func (rec Recorder) now() time.Time { return clock.Effective(rec.Clock).Now().UTC() }

func (rec Recorder) Record(ctx context.Context, r Record) error {
	if !valid(r) {
		return ErrInvalid
	}
	b, ok := scope.Current(ctx)
	if !ok {
		return scope.ErrDenied
	}
	ex, err := database.Current(ctx)
	if err != nil {
		return err
	}
	attributeCredential(ctx, &r)
	d := rec.Dialect.Effective()
	if len(r.Extra.Keys()) == 0 {
		query := fmt.Sprintf(
			"INSERT INTO %s(id,tenant_id,scope_kind,scope_id,principal_kind,principal_id,action,resource,result,trace,duration_ns,at) VALUES(%s)",
			d.Table("pangolin_audit", "records"),
			d.Placeholders(1, 12),
		)
		_, err = ex.Exec(
			ctx,
			query,
			rand.Text(),
			b.Ref.TenantID,
			b.Ref.Kind,
			b.Ref.ID,
			b.Principal.Kind,
			b.Principal.ID,
			r.Action,
			r.Resource,
			r.Result,
			r.Trace,
			int64(r.Duration),
			database.TimestampParam(d, rec.now()),
		)
		return err
	}
	_, extraJSON, err := prepareExtraProperties(r.Extra, extraGuardConfig{})
	if err != nil {
		return err
	}
	query := fmt.Sprintf(
		"INSERT INTO %s(id,tenant_id,scope_kind,scope_id,principal_kind,principal_id,action,resource,result,trace,duration_ns,at,extra_properties) VALUES(%s)",
		d.Table("pangolin_audit", "records"),
		d.Placeholders(1, 13),
	)
	_, err = ex.Exec(
		ctx,
		query,
		rand.Text(),
		b.Ref.TenantID,
		b.Ref.Kind,
		b.Ref.ID,
		b.Principal.Kind,
		b.Principal.ID,
		r.Action,
		r.Resource,
		r.Result,
		r.Trace,
		int64(r.Duration),
		database.TimestampParam(d, rec.now()),
		extraJSON,
	)
	return err
}

type Entry struct {
	At        time.Time          `json:"at"`
	Principal scope.PrincipalRef `json:"principal"`
	Scope     scope.ScopeRef     `json:"scope"`
	Record    Record             `json:"record"`
}

// SecurityLog is independent of DB transactions. The owner closes its writer.
type SecurityLog struct {
	writer   io.Writer
	mu       sync.Mutex
	identity scope.IdentityReader
	clock    clock.Clock
}

// SetClock overrides the clock used for SecurityLog entry timestamps.
func (l *SecurityLog) SetClock(c clock.Clock) {
	if l == nil {
		return
	}
	l.mu.Lock()
	l.clock = clock.Effective(c)
	l.mu.Unlock()
}

func NewSecurityLog(writer io.Writer, identity ...scope.IdentityReader) (*SecurityLog, error) {
	if writer == nil || len(identity) > 1 || len(identity) == 1 && identity[0] == nil {
		return nil, ErrInvalid
	}
	log := &SecurityLog{writer: writer}
	if len(identity) == 1 {
		log.identity = identity[0]
	}
	return log, nil
}
func (l *SecurityLog) Write(ctx context.Context, r Record) error {
	if ctx == nil || l == nil || !valid(r) {
		return ErrInvalid
	}
	attributeCredential(ctx, &r)
	if len(r.Extra.Keys()) > 0 {
		cleanExtra, _, err := prepareExtraProperties(r.Extra, extraGuardConfig{})
		if err != nil {
			return err
		}
		r.Extra = cleanExtra
	} else {
		r.Extra = domain.ExtraProperties{}
	}
	b, bound := scope.Current(ctx)
	if !bound && l.identity != nil {
		p, _, verified := l.identity(ctx)
		if verified && p.ID != "" && (p.Kind == "user" || p.Kind == "service") {
			b.Principal = p
		}
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	entry := Entry{At: clock.Effective(l.clock).Now().UTC(), Principal: b.Principal, Scope: b.Ref, Record: r}
	return json.NewEncoder(l.writer).Encode(entry)
}

//go:embed migrations/*.sql
var Migrations embed.FS

//go:embed migrations_mysql/*.sql
var migrationsMySQL embed.FS

//go:embed migrations_sqlite/*.sql
var migrationsSQLite embed.FS

// MigrationsFor returns the audit SQL migrations rooted directly at the SQL
// files for engine (PostgreSQL, MySQL, or SQLite).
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

// delegated_key_id is reserved for verified, non-secret key attribution.
func attributeCredential(ctx context.Context, r *Record) {
	id, _, ok := identity.DelegatedKey(ctx)
	if !ok && !r.Extra.Has("delegated_key_id") {
		return
	}
	r.Extra = r.Extra.Clone()
	r.Extra.Delete("delegated_key_id")
	if ok {
		r.Extra.Set("delegated_key_id", id)
	}
}
