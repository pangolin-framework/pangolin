package migration

import (
	"errors"
	"fmt"
	"strings"

	"github.com/pangolin-framework/pangolin/persistence/database"
)

// ErrInvalidOption reports a malformed migration Runner option.
var ErrInvalidOption = errors.New("MIGRATION_INVALID_OPTION")

// Option configures a migration Runner at construction time.
type Option func(*runnerOptions) error

type runnerOptions struct {
	allowOutOfOrder bool
	versionTable    string
	checksumTable   string
	tablesSet       bool
	required        []ModuleMigrations
	lockKey         int64
	postgresRLS     bool
}

func defaultRunnerOptions() runnerOptions {
	// panGOlin composes framework and product migrations in one version space.
	// A framework upgrade routinely introduces versions lower than an already
	// applied product migration, so out-of-order (missing) migrations are
	// applied by default. WithAllowOutOfOrder(false) restores strict ordering.
	return runnerOptions{allowOutOfOrder: true, lockKey: LockKey, postgresRLS: true}
}

// WithPostgresRLS controls whether PostgreSQL migrations apply FORCE RLS,
// policies, and pangolin_* role grants (default true / "enforced"). Setting
// false strips those statements at apply time while keeping canonical SHA-256
// checksums computed over the unmodified embedded SQL files and recording
// rls_posture = 'app_only'.
func WithPostgresRLS(enabled bool) Option {
	return func(o *runnerOptions) error {
		o.postgresRLS = enabled
		return nil
	}
}

func (o runnerOptions) targetPosture() string {
	if o.postgresRLS {
		return string(database.RLSEnforced)
	}
	return string(database.RLSAppOnly)
}

// WithAllowOutOfOrder controls whether Apply runs missing migrations whose
// version is lower than the highest applied version (default true). With
// false, Goose rejects such a plan before any DDL.
func WithAllowOutOfOrder(allow bool) Option {
	return func(o *runnerOptions) error {
		o.allowOutOfOrder = allow
		return nil
	}
}

// WithTableNames selects a dedicated version table and checksum table, for
// example to keep product migrations in a version space separate from the
// framework. PostgreSQL accepts "schema.table" or "table"; MySQL and SQLite
// accept a flat "table". Each part must match [A-Za-z_][A-Za-z0-9_]* and be at
// most 63 bytes; the two names must differ.
func WithTableNames(versionTable, checksumTable string) Option {
	return func(o *runnerOptions) error {
		o.versionTable = versionTable
		o.checksumTable = checksumTable
		o.tablesSet = true
		return nil
	}
}

// WithRequiredModules makes CheckCompatibility also verify that every
// migration of modules is applied (and unmodified when checksums exist),
// instead of trusting the highest applied version alone. The plan is
// validated at construction.
func WithRequiredModules(modules []ModuleMigrations) Option {
	return func(o *runnerOptions) error {
		o.required = cloneModules(modules)
		return nil
	}
}

// WithLockKey overrides the deployment advisory lock key (default LockKey).
// Runners sharing one database should keep the same key so their DDL
// serializes.
func WithLockKey(key int64) Option {
	return func(o *runnerOptions) error {
		o.lockKey = key
		return nil
	}
}

func cloneModules(modules []ModuleMigrations) []ModuleMigrations {
	if modules == nil {
		return nil
	}
	out := make([]ModuleMigrations, len(modules))
	for i, m := range modules {
		out[i] = m
		out[i].DependsOn = append([]string(nil), m.DependsOn...)
	}
	return out
}

func defaultVersionTable(engine database.Engine) string {
	if engine == database.EnginePostgres {
		return "pangolin.goose_db_version"
	}
	return "pangolin_goose_db_version"
}

func resolveOptions(engine database.Engine, opts []Option) (runnerOptions, error) {
	o := defaultRunnerOptions()
	for _, opt := range opts {
		if opt == nil {
			return runnerOptions{}, fmt.Errorf("%w: nil option", ErrInvalidOption)
		}
		if err := opt(&o); err != nil {
			return runnerOptions{}, err
		}
	}
	if !o.tablesSet {
		o.versionTable = defaultVersionTable(engine)
		o.checksumTable = checksumTableName(engine)
		return o, nil
	}
	allowSchema := engine == database.EnginePostgres
	for _, name := range []string{o.versionTable, o.checksumTable} {
		if !validTableName(name, allowSchema) {
			return runnerOptions{}, fmt.Errorf("%w: invalid table name %q", ErrInvalidOption, name)
		}
	}
	if strings.EqualFold(o.versionTable, o.checksumTable) {
		return runnerOptions{}, fmt.Errorf("%w: version and checksum tables must differ", ErrInvalidOption)
	}
	return o, nil
}

func validTableName(name string, allowSchema bool) bool {
	parts := strings.Split(name, ".")
	if len(parts) > 2 || (len(parts) == 2 && !allowSchema) {
		return false
	}
	for _, part := range parts {
		if !validIdentifier(part) {
			return false
		}
	}
	return true
}

func validIdentifier(s string) bool {
	if s == "" || len(s) > 63 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		letter := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || c == '_'
		if !letter && (i == 0 || c < '0' || c > '9') {
			return false
		}
	}
	return true
}

// schemaOf returns the schema part of a PostgreSQL qualified table name.
func schemaOf(table string) string {
	if schema, _, ok := strings.Cut(table, "."); ok {
		return schema
	}
	return ""
}
