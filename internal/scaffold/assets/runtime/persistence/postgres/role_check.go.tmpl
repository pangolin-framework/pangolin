package postgres

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// ErrUnsafeRole indicates that the PostgreSQL connection role or target table
// RLS posture violates panGOlin's fail-closed isolation invariants (SUPERUSER,
// BYPASSRLS, membership in privileged or table-owner roles, missing schemas, or
// missing FORCE ROW LEVEL SECURITY).
var ErrUnsafeRole = errors.New("POSTGRES_UNSAFE_APP_ROLE")

// TableRef identifies a PostgreSQL table by schema and relation name.
type TableRef struct {
	Schema string
	Table  string
}

type roleCheckConfig struct {
	schemas        []string
	forceRLSTables []TableRef
	rlsMode        RLSMode
	allowSuperuser bool
	logger         *slog.Logger
}

// RoleCheckOption customizes ValidateAppRole startup checks.
type RoleCheckOption func(*roleCheckConfig)

// WithRLSMode configures whether ValidateAppRole enforces full PostgreSQL
// FORCE RLS and separated non-owner roles (RLSEnforced, default) or permits a
// single non-superuser table-owner role (RLSAppOnly).
func WithRLSMode(mode RLSMode) RoleCheckOption {
	return func(c *roleCheckConfig) {
		c.rlsMode = mode
	}
}

// WithAllowSuperuser permits SUPERUSER roles only when RLSAppOnly is active
// (intended exclusively for local development fixtures).
func WithAllowSuperuser(allow bool) RoleCheckOption {
	return func(c *roleCheckConfig) {
		c.allowSuperuser = allow
	}
}

// WithLogger sets the structured logger used to emit explicit warnings when
// RLSAppOnly mode is active. Defaults to slog.Default().
func WithLogger(l *slog.Logger) RoleCheckOption {
	return func(c *roleCheckConfig) {
		c.logger = l
	}
}

// WithOwnedSchemas restricts the table-ownership check to the specified
// schemas instead of scanning all non-system schemas. Every listed schema must
// exist in pg_namespace; missing or misspelled schemas fail closed with
// ErrUnsafeRole.
func WithOwnedSchemas(schemas ...string) RoleCheckOption {
	return func(c *roleCheckConfig) {
		c.schemas = append(c.schemas, schemas...)
	}
}

// WithForceRLSTables additionally verifies that every listed table exists, is
// not owned by the active application role (directly or via any MEMBER role
// grant, including NOINHERIT/SET ROLE), and has both ROW LEVEL SECURITY and
// FORCE ROW LEVEL SECURITY enabled.
func WithForceRLSTables(tables ...TableRef) RoleCheckOption {
	return func(c *roleCheckConfig) {
		c.forceRLSTables = append(c.forceRLSTables, tables...)
	}
}

// ValidateAppRole verifies at startup that the Resource's PostgreSQL pool uses
// a least-privilege application role (not SUPERUSER, not BYPASSRLS, not a
// member of any privileged role, and not a table owner). See ValidateAppRole
// for option details.
func (r *Resource) ValidateAppRole(ctx context.Context, opts ...RoleCheckOption) error {
	if r == nil {
		return fmt.Errorf("%w: postgres resource is nil", ErrUnsafeRole)
	}
	merged := make([]RoleCheckOption, 0, len(opts)+1)
	merged = append(merged, WithRLSMode(r.EffectiveRLSMode()))
	merged = append(merged, opts...)
	return ValidateAppRole(ctx, r.Pool, merged...)
}

// ValidateAppRole fails closed unless the pool's active PostgreSQL role has
// NOSUPERUSER, NOBYPASSRLS, holds no membership (including NOINHERIT / SET ROLE)
// in any SUPERUSER or BYPASSRLS role, and owns no business tables (directly or
// via role membership). Optional checks can scope the ownership scan (verifying
// each listed schema exists in pg_namespace) or require FORCE ROW LEVEL SECURITY
// on explicit tables.
func ValidateAppRole(ctx context.Context, pool *pgxpool.Pool, opts ...RoleCheckOption) error {
	if ctx == nil || pool == nil {
		return fmt.Errorf("%w: context and pool are required", ErrUnsafeRole)
	}
	var cfg roleCheckConfig
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}
	mode := cfg.rlsMode.Effective()
	if !mode.Valid() {
		return fmt.Errorf("%w: invalid postgres RLS mode %q", ErrUnsafeRole, cfg.rlsMode)
	}

	schemas := make([]string, 0, len(cfg.schemas))
	for _, s := range cfg.schemas {
		trimmed := strings.TrimSpace(s)
		if trimmed == "" {
			return fmt.Errorf("%w: empty schema name in role check", ErrUnsafeRole)
		}
		schemas = append(schemas, trimmed)
	}
	tables := make([]TableRef, 0, len(cfg.forceRLSTables))
	for _, tbl := range cfg.forceRLSTables {
		s := strings.TrimSpace(tbl.Schema)
		t := strings.TrimSpace(tbl.Table)
		if s == "" || t == "" {
			return fmt.Errorf("%w: invalid table reference %q.%q", ErrUnsafeRole, tbl.Schema, tbl.Table)
		}
		tables = append(tables, TableRef{Schema: s, Table: t})
	}

	var (
		roleName  string
		isSuper   bool
		bypassRLS bool
	)
	if err := pool.QueryRow(ctx, `SELECT rolname, rolsuper, rolbypassrls FROM pg_roles WHERE rolname = current_user`).Scan(&roleName, &isSuper, &bypassRLS); err != nil {
		return fmt.Errorf("validate postgres app role: %w", err)
	}
	if isSuper && (mode == RLSEnforced || !cfg.allowSuperuser) {
		return fmt.Errorf("%w: role %q has SUPERUSER privilege", ErrUnsafeRole, roleName)
	}
	if mode == RLSEnforced && bypassRLS {
		return fmt.Errorf("%w: role %q has BYPASSRLS privilege", ErrUnsafeRole, roleName)
	}

	if mode == RLSEnforced || !cfg.allowSuperuser {
		var (
			privRole   string
			privSuper  bool
			privBypass bool
		)
		privErr := pool.QueryRow(ctx, `SELECT rolname, rolsuper, rolbypassrls FROM pg_roles WHERE rolname <> current_user AND (rolsuper OR rolbypassrls) AND pg_has_role(current_user, oid, 'MEMBER') ORDER BY rolname LIMIT 1`).Scan(&privRole, &privSuper, &privBypass)
		if privErr == nil {
			if privSuper {
				return fmt.Errorf("%w: role %q is a member of SUPERUSER role %q", ErrUnsafeRole, roleName, privRole)
			}
			if mode == RLSEnforced {
				return fmt.Errorf("%w: role %q is a member of BYPASSRLS role %q", ErrUnsafeRole, roleName, privRole)
			}
		}
		if privErr != nil && !errors.Is(privErr, pgx.ErrNoRows) {
			return fmt.Errorf("validate postgres role membership privileges: %w", privErr)
		}
	}

	if len(schemas) > 0 {
		var missingSchema string
		schemaErr := pool.QueryRow(ctx, `SELECT s FROM unnest($1::text[]) AS s WHERE NOT EXISTS (SELECT 1 FROM pg_namespace n WHERE n.nspname = s) ORDER BY 1 LIMIT 1`, schemas).Scan(&missingSchema)
		if schemaErr == nil {
			return fmt.Errorf("%w: schema %q not found in pg_namespace", ErrUnsafeRole, missingSchema)
		}
		if !errors.Is(schemaErr, pgx.ErrNoRows) {
			return fmt.Errorf("validate postgres schemas: %w", schemaErr)
		}
	}

	if mode == RLSAppOnly {
		for _, tbl := range tables {
			var owns, rlsEnabled, forceRLS bool
			err := pool.QueryRow(ctx, `SELECT pg_has_role(current_user, c.relowner, 'MEMBER'), c.relrowsecurity, c.relforcerowsecurity FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace WHERE n.nspname = $1 AND c.relname = $2 AND c.relkind IN ('r','p')`, tbl.Schema, tbl.Table).Scan(&owns, &rlsEnabled, &forceRLS)
			if errors.Is(err, pgx.ErrNoRows) {
				return fmt.Errorf("%w: required table %s.%s not found", ErrUnsafeRole, tbl.Schema, tbl.Table)
			}
			if err != nil {
				return fmt.Errorf("validate postgres table for %s.%s: %w", tbl.Schema, tbl.Table, err)
			}
		}
		logger := cfg.logger
		if logger == nil {
			logger = slog.Default()
		}
		logger.WarnContext(ctx, "postgres rls_mode=app_only active: relying on application-layer isolation",
			"postgres_rls_mode", string(RLSAppOnly),
			"role", roleName,
		)
		return nil
	}

	var ownedSchema, ownedTable string
	var ownErr error
	if len(schemas) > 0 {
		ownErr = pool.QueryRow(ctx, `SELECT n.nspname, c.relname FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace WHERE c.relkind IN ('r','p') AND n.nspname = ANY($1) AND pg_has_role(current_user, c.relowner, 'MEMBER') ORDER BY 1, 2 LIMIT 1`, schemas).Scan(&ownedSchema, &ownedTable)
	} else {
		ownErr = pool.QueryRow(ctx, `SELECT n.nspname, c.relname FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace WHERE c.relkind IN ('r','p') AND n.nspname NOT IN ('pg_catalog','information_schema') AND n.nspname NOT LIKE 'pg_toast%' AND n.nspname NOT LIKE 'pg_temp%' AND pg_has_role(current_user, c.relowner, 'MEMBER') ORDER BY 1, 2 LIMIT 1`).Scan(&ownedSchema, &ownedTable)
	}
	if ownErr == nil {
		return fmt.Errorf("%w: role %q owns table %s.%s", ErrUnsafeRole, roleName, ownedSchema, ownedTable)
	}
	if !errors.Is(ownErr, pgx.ErrNoRows) {
		return fmt.Errorf("validate postgres table ownership: %w", ownErr)
	}

	// Queue worker roles may bypass tenant isolation through permissive RLS
	// policies without possessing the BYPASSRLS attribute. Membership (even via
	// NOINHERIT/SET ROLE) in those roles is unsafe for an application principal.
	var policySchema, policyTable string
	policyErr := pool.QueryRow(ctx, `SELECT n.nspname, c.relname
FROM pg_policy p JOIN pg_class c ON c.oid=p.polrelid
JOIN pg_namespace n ON n.oid=c.relnamespace
WHERE p.polpermissive AND p.polcmd IN ('*','r')
AND (p.polqual IS NULL OR pg_get_expr(p.polqual,p.polrelid) = 'true')
AND EXISTS (SELECT 1 FROM unnest(p.polroles) AS role_id
            WHERE role_id=0 OR pg_has_role(current_user,role_id,'MEMBER'))
AND n.nspname NOT IN ('pg_catalog','information_schema')
AND EXISTS (SELECT 1 FROM pg_attribute a WHERE a.attrelid=c.oid
            AND a.attname='tenant_id' AND a.attnum>0 AND NOT a.attisdropped)
ORDER BY 1,2 LIMIT 1`).Scan(&policySchema, &policyTable)
	if policyErr == nil {
		return fmt.Errorf("%w: role %q can use a global RLS policy on %s.%s", ErrUnsafeRole, roleName, policySchema, policyTable)
	}
	if !errors.Is(policyErr, pgx.ErrNoRows) {
		return fmt.Errorf("validate postgres global RLS policies: %w", policyErr)
	}

	for _, tbl := range tables {
		var owns, rlsEnabled, forceRLS bool
		err := pool.QueryRow(ctx, `SELECT pg_has_role(current_user, c.relowner, 'MEMBER'), c.relrowsecurity, c.relforcerowsecurity FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace WHERE n.nspname = $1 AND c.relname = $2 AND c.relkind IN ('r','p')`, tbl.Schema, tbl.Table).Scan(&owns, &rlsEnabled, &forceRLS)
		if errors.Is(err, pgx.ErrNoRows) {
			return fmt.Errorf("%w: required RLS table %s.%s not found", ErrUnsafeRole, tbl.Schema, tbl.Table)
		}
		if err != nil {
			return fmt.Errorf("validate postgres table RLS for %s.%s: %w", tbl.Schema, tbl.Table, err)
		}
		if owns {
			return fmt.Errorf("%w: role %q owns table %s.%s", ErrUnsafeRole, roleName, tbl.Schema, tbl.Table)
		}
		if !rlsEnabled || !forceRLS {
			return fmt.Errorf("%w: table %s.%s must enable FORCE ROW LEVEL SECURITY (rls=%v force=%v)", ErrUnsafeRole, tbl.Schema, tbl.Table, rlsEnabled, forceRLS)
		}
	}

	return nil
}
