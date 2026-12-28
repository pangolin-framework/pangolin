package organization

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"embed"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"regexp"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/pangolin-framework/pangolin/internal/readsnapshot"
	"github.com/pangolin-framework/pangolin/kernel/ambient"
	kcache "github.com/pangolin-framework/pangolin/kernel/cache"
	"github.com/pangolin-framework/pangolin/modules/organization/contracts"
	dbport "github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/idempotency"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/security/scope"
)

var (
	ErrNotFound          = errors.New("RESOURCE_NOT_FOUND")
	ErrConflict          = errors.New("RESOURCE_CONFLICT")
	ErrLastOwner         = errors.New("ORGANIZATION_LAST_OWNER")
	ErrInUse             = errors.New("ORGANIZATION_IN_USE")
	ErrMigrationRequired = scope.ErrMigrationRequired
)

// TenantAccess is the neutral Tenant authority. It does not create organization users.
type TenantAccess interface {
	Check(context.Context, scope.PrincipalRef, string) (string, error)
}
type Permission interface {
	Check(context.Context, Snapshot, string) error
}
type PermissionFunc func(context.Context, Snapshot, string) error

func (f PermissionFunc) Check(c context.Context, s Snapshot, a string) error { return f(c, s, a) }

// Change belongs to the initiating governance operation's scope; Target is metadata.
// Effects MUST atomically save required Audit and an Outbox event via the supplied UOW context.
type Change struct {
	Action         string
	Actor          scope.PrincipalRef
	OperationScope scope.ScopeRef
	Target         scope.ScopeRef
	Revision       int64
	Payload        json.RawMessage
}
type Effects interface {
	Record(context.Context, Change) error
}
type EffectsFunc func(context.Context, Change) error

func (f EffectsFunc) Record(c context.Context, e Change) error { return f(c, e) }

type UseChecker interface {
	InUse(context.Context, scope.ScopeRef) (bool, error)
}
type UseCheckerFunc func(context.Context, scope.ScopeRef) (bool, error)

func (f UseCheckerFunc) InUse(c context.Context, r scope.ScopeRef) (bool, error) { return f(c, r) }

type StoreOptions struct {
	// AuthorityPool is the PostgreSQL metadata-read-only infrastructure pool.
	// Either AuthorityPool or AuthorityDB must be provided.
	AuthorityPool *pgxpool.Pool
	// AuthorityDB is the driver-neutral metadata-read-only infrastructure *sql.DB
	// for PostgreSQL, MySQL, or SQLite deployments.
	AuthorityDB *sql.DB
	// Dialect selects SQL generation for PostgreSQL, MySQL, or SQLite.
	// A zero value defaults to database.PostgresDialect.
	Dialect     dbport.Dialect
	Manager     uow.UnitOfWorkManager
	Identity    scope.IdentityReader
	Tenants     TenantAccess
	Permissions Permission
	Effects     Effects
	UseChecker       UseChecker
	ExtraUseCheckers *scope.UseCheckerRegistry
	Idempotency      *idempotency.Store
	// PrivateSchema permits an independently deployed replacement to import the
	// logical Bundle into its own tables. It never changes the neutral catalog.
	PrivateSchema string
	// Cache optionally injects a shared kernel/cache.Store for O(1) version-stamped
	// scope snapshots and parent lookups (default Nop).
	Cache kcache.Store
	// CacheTTL sets the TTL for cached scope entries (default 30s).
	CacheTTL time.Duration
	// CacheEpochTTL optionally overrides the TTL for scope version-stamp epoch
	// keys (0 defaults to max(CacheTTL*4, 5m); negative returns scope.ErrInvalid).
	CacheEpochTTL time.Duration
	// CacheCleanupTimeout sets the bounded timeout for detached confirmation
	// reads on cold parent discovery (0 defaults to 1s; negative returns scope.ErrInvalid).
	CacheCleanupTimeout time.Duration
	// AllowCrossRequestAdmitCache opts Admit and CheckMembership into reading
	// and populating the cross-request distributed cache. By default (false),
	// Admit and CheckMembership allow per-request memoization only so new
	// top-level UOWs and creator-bound API keys always observe live state.
	AllowCrossRequestAdmitCache bool
}
type Store struct {
	options    StoreOptions
	authority  authorityBackend
	dialect    dbport.Dialect
	signingKey [32]byte
}

// Snapshot is an immutable admission snapshot, including the local Tenant projection.
// Permissions should use its role and revision; Features never create permission.
type Snapshot struct {
	Ref            scope.ScopeRef
	Principal      scope.PrincipalRef
	Role           string
	State          string
	Version        int64
	TenantRevision int64
	ParentID       string
	ParentVersion  int64
	ParentState    string
	Denied         []string
}

func NewStore(o StoreOptions) (*Store, error) {
	if (o.AuthorityPool == nil && o.AuthorityDB == nil) || o.Manager == nil || o.Identity == nil || o.Tenants == nil || o.Permissions == nil || o.Effects == nil || o.UseChecker == nil || o.Idempotency == nil {
		return nil, scope.ErrInvalid
	}
	if o.PrivateSchema == "" {
		o.PrivateSchema = "pangolin_organization"
	}
	if !regexp.MustCompile(`^[a-z][a-z0-9_]{0,62}$`).MatchString(o.PrivateSchema) {
		return nil, scope.ErrInvalid
	}
	o.Cache = kcache.Effective(o.Cache)
	if o.CacheTTL <= 0 {
		o.CacheTTL = defaultScopeCacheTTL
	}
	if o.CacheEpochTTL < 0 || o.CacheCleanupTimeout < 0 {
		return nil, scope.ErrInvalid
	}
	d := o.Dialect.Effective()
	var auth authorityBackend
	if o.AuthorityDB != nil {
		auth = sqlAuthority{db: o.AuthorityDB, dialect: d}
	} else {
		auth = pgxAuthority{pool: o.AuthorityPool}
	}
	s := &Store{options: o, authority: auth, dialect: d}
	_, _ = rand.Read(s.signingKey[:])
	return s, nil
}

//go:embed migrations/*.sql
var migrationFiles embed.FS

//go:embed migrations_mysql/*.sql
var migrationFilesMySQL embed.FS

//go:embed migrations_sqlite/*.sql
var migrationFilesSQLite embed.FS

// Migrations returns the PostgreSQL organization schema migrations for backward
// compatibility. Use MigrationsFor for multi-engine deployments.
func Migrations() fs.FS { f, _ := fs.Sub(migrationFiles, "migrations"); return f }

// MigrationsFor returns the organization SQL migrations rooted directly at the
// SQL files for engine (PostgreSQL, MySQL, or SQLite).
func MigrationsFor(engine dbport.Engine) fs.FS {
	switch engine {
	case dbport.EngineMySQL:
		f, _ := fs.Sub(migrationFilesMySQL, "migrations_mysql")
		return f
	case dbport.EngineSQLite:
		f, _ := fs.Sub(migrationFilesSQLite, "migrations_sqlite")
		return f
	default:
		f, _ := fs.Sub(migrationFiles, "migrations")
		return f
	}
}

var slugPattern = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?$`)

func validSlug(s string) bool { return slugPattern.MatchString(s) }
func validPrincipal(p scope.PrincipalRef) bool {
	return p.ID != "" && strings.TrimSpace(p.ID) == p.ID && (p.Kind == "user" || p.Kind == "service")
}
func validUserPrincipal(p scope.PrincipalRef) bool {
	return p.Kind == "user" && p.ID != "" && strings.TrimSpace(p.ID) == p.ID
}
func newID() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	b[6] = (b[6] & 15) | 64
	b[8] = (b[8] & 63) | 128
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[:4], b[4:6], b[6:8], b[8:10], b[10:])
}
func pageLimit(n int) (int, error) {
	if n < 1 || n > 100 {
		return 0, scope.ErrInvalid
	}
	return n, nil
}
func encodeCursor(s string) string { return base64.RawURLEncoding.EncodeToString([]byte(s)) }
func decodeCursor(s string) (string, error) {
	if s == "" {
		return "", nil
	}
	b, err := base64.RawURLEncoding.DecodeString(s)
	if err != nil || len(b) > 128 || len(b) == 0 {
		return "", scope.ErrInvalid
	}
	return string(b), nil
}

func (s *Store) sign(snapshot Snapshot) string {
	raw, _ := json.Marshal(snapshot)
	mac := hmac.New(sha256.New, s.signingKey[:])
	_, _ = mac.Write(raw)
	return base64.RawURLEncoding.EncodeToString(raw) + "." + base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}
func (s *Store) verify(b scope.ScopeBinding) (Snapshot, error) {
	parts := strings.Split(b.AuthorityRevision, ".")
	if len(parts) != 2 {
		return Snapshot{}, scope.ErrDenied
	}
	raw, e := base64.RawURLEncoding.DecodeString(parts[0])
	if e != nil || len(raw) > 8192 {
		return Snapshot{}, scope.ErrDenied
	}
	sig, e := base64.RawURLEncoding.DecodeString(parts[1])
	if e != nil {
		return Snapshot{}, scope.ErrDenied
	}
	mac := hmac.New(sha256.New, s.signingKey[:])
	_, _ = mac.Write(raw)
	var snapshot Snapshot
	if !hmac.Equal(sig, mac.Sum(nil)) || json.Unmarshal(raw, &snapshot) != nil || snapshot.Ref != b.Ref || snapshot.Principal != b.Principal {
		return Snapshot{}, scope.ErrDenied
	}
	return snapshot, nil
}

func (s *Store) Resolve(ctx context.Context, p scope.PrincipalRef, ref scope.ScopeRef) (scope.ScopeBinding, error) {
	snapshot, err := s.snapshot(ctx, p, ref)
	if err != nil {
		return scope.ScopeBinding{}, err
	}
	return scope.ScopeBinding{Ref: ref, Principal: p, AuthorityRevision: s.sign(snapshot)}, nil
}

// CheckMembership implements scope.MembershipChecker by verifying principal's
// live active enterprise/organization membership and tenant qualification inside
// one consistent read snapshot without requiring ctx's identity to equal p.
func (s *Store) CheckMembership(ctx context.Context, p scope.PrincipalRef, ref scope.ScopeRef) (string, error) {
	if s == nil {
		return "", scope.ErrDenied
	}
	snapshot, err := s.snapshotForPrincipal(scope.WithFreshAuthority(ctx), p, ref, false, "active")
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return "", scope.ErrDenied
		}
		return "", err
	}
	return s.sign(snapshot), nil
}

var _ scope.MembershipChecker = (*Store)(nil)

// Parents returns the verified parent scope link for org.enterprise or
// org.organization strictly from the authority snapshot (never from DTO hints).
func (s *Store) Parents(ctx context.Context, b scope.ScopeBinding) ([]scope.ParentLink, error) {
	if s == nil || ctx == nil || scope.Validate(b.Ref) != nil {
		return nil, scope.ErrDenied
	}
	tenantRef := scope.ScopeRef{TenantID: b.Ref.TenantID, Kind: "tenant", ID: b.Ref.TenantID}
	if b.Ref.Kind == contracts.EnterpriseKind {
		return []scope.ParentLink{{Ref: tenantRef, EdgeMode: scope.GovernanceOnly}}, nil
	}
	if b.Ref.Kind != contracts.OrganizationKind || !validOrganizationID(b.Ref.ID) {
		return nil, scope.ErrDenied
	}
	if cur, ok := scope.Current(ctx); ok && cur.Ref.TenantID != b.Ref.TenantID {
		return nil, scope.ErrDenied
	}
	if s.options.Identity != nil {
		if _, tenant, ok := s.options.Identity(ctx); ok && tenant != b.Ref.TenantID {
			return nil, scope.ErrDenied
		}
	}
	cachedLinks, parentCacheKey, parentHit := s.readCachedParents(ctx, b.Ref)
	if parentHit {
		return cachedLinks, nil
	}
	var parentID sql.NullString
	d := s.dialect
	q := fmt.Sprintf(
		"SELECT enterprise_id FROM %s WHERE tenant_id = %s AND id = %s",
		s.tbl("pangolin_organization", "organizations"), d.Placeholder(1), d.Placeholder(2),
	)
	if ex, err := dbport.Current(ctx); err == nil {
		err = ex.QueryRow(ctx, q, b.Ref.TenantID, b.Ref.ID).Scan(&parentID)
		if isNoRows(err) {
			return nil, ErrNotFound
		}
		if err != nil {
			return nil, errors.Join(scope.ErrAuthorityUnavailable, err)
		}
	} else if errors.Is(err, uow.ErrRequired) {
		if sqlAuth, ok := s.authority.(sqlAuthority); ok {
			if snapTx, ok := readsnapshot.Lookup(ctx, sqlAuth.db, b.Ref.TenantID); ok {
				err = snapTx.QueryRowContext(ctx, q, b.Ref.TenantID, b.Ref.ID).Scan(&parentID)
				if isNoRows(err) {
					return nil, ErrNotFound
				}
				if err != nil {
					return nil, errors.Join(scope.ErrAuthorityUnavailable, err)
				}
				goto buildLinks
			}
		}
		tx, tErr := s.authority.BeginReadTx(ctx)
		if tErr != nil {
			return nil, errors.Join(scope.ErrAuthorityUnavailable, tErr)
		}
		defer func() {
			clean, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Second)
			defer cancel()
			_ = tx.Rollback(clean)
		}()
		err = tx.QueryRow(ctx, q, b.Ref.TenantID, b.Ref.ID).Scan(&parentID)
		if isNoRows(err) {
			return nil, ErrNotFound
		}
		if err != nil {
			return nil, errors.Join(scope.ErrAuthorityUnavailable, err)
		}
		if err = tx.Commit(ctx); err != nil {
			return nil, errors.Join(scope.ErrAuthorityUnavailable, err)
		}
	} else {
		return nil, errors.Join(scope.ErrAuthorityUnavailable, err)
	}
buildLinks:
	var links []scope.ParentLink
	if parentID.Valid && parentID.String != "" {
		links = []scope.ParentLink{{
			Ref:      scope.ScopeRef{TenantID: b.Ref.TenantID, Kind: contracts.EnterpriseKind, ID: parentID.String},
			EdgeMode: scope.GovernanceOnly,
		}}
	} else {
		links = []scope.ParentLink{{Ref: tenantRef, EdgeMode: scope.GovernanceOnly}}
	}
	s.storeCachedParents(ctx, b.Ref, parentCacheKey, links)
	return links, nil
}

func (s *Store) Authorize(ctx context.Context, b scope.ScopeBinding, action string) error {
	if ctx == nil || action == "" || scope.Validate(b.Ref) != nil || !validPrincipal(b.Principal) || s.options.Permissions == nil {
		return scope.ErrDenied
	}
	current, ok := scope.Current(ctx)
	if !ok || current != b {
		return scope.ErrDenied
	}
	var snapshot Snapshot
	var err error
	uowErr := uow.Check(ctx, false)
	if uowErr == nil {
		snapshot, err = s.verify(b)
	} else {
		if !errors.Is(uowErr, uow.ErrRequired) {
			return uowErr
		}
		if _, err = s.verify(b); err != nil {
			return err
		}
		snapshot, err = s.snapshot(ctx, b.Principal, b.Ref)
		if err == nil && s.sign(snapshot) != b.AuthorityRevision {
			return scope.ErrDenied
		}
	}
	if err != nil {
		return err
	}
	for _, a := range snapshot.Denied {
		if a == action || a == "*" {
			return scope.ErrDenied
		}
	}
	return s.options.Permissions.Check(ctx, snapshot, action)
}

func (s *Store) tbl(schema, table string) string {
	if schema == "pangolin_organization" {
		schema = s.options.PrivateSchema
	}
	return s.dialect.Table(schema, table)
}

// snapshot reads membership, parent, owners, restrictions and Tenant
// qualification from one consistent read-only visibility snapshot across
// PostgreSQL, MySQL, and SQLite.
func (s *Store) snapshot(ctx context.Context, p scope.PrincipalRef, ref scope.ScopeRef) (Snapshot, error) {
	return s.snapshotWithStates(ctx, p, ref, "active")
}

func (s *Store) snapshotWithStates(ctx context.Context, p scope.PrincipalRef, ref scope.ScopeRef, allowedStates ...string) (Snapshot, error) {
	return s.snapshotForPrincipal(ctx, p, ref, true, allowedStates...)
}

func (s *Store) snapshotForPrincipal(ctx context.Context, p scope.PrincipalRef, ref scope.ScopeRef, requireCallerIdentity bool, allowedStates ...string) (Snapshot, error) {
	if ctx == nil || scope.Validate(ref) != nil || !validPrincipal(p) || (ref.Kind != contracts.OrganizationKind && ref.Kind != contracts.EnterpriseKind) || s.authority == nil || len(allowedStates) == 0 {
		return Snapshot{}, scope.ErrDenied
	}
	if requireCallerIdentity {
		principal, tenant, ok := s.options.Identity(ctx)
		if !ok || principal != p || tenant != ref.TenantID {
			return Snapshot{}, scope.ErrDenied
		}
	} else {
		if b, ok := scope.Current(ctx); ok && b.Ref.TenantID != ref.TenantID {
			return Snapshot{}, scope.ErrDenied
		}
		if s.options.Identity != nil {
			if _, tenant, ok := s.options.Identity(ctx); ok && tenant != ref.TenantID {
				return Snapshot{}, scope.ErrDenied
			}
		}
	}
	activeOnly := len(allowedStates) == 1 && allowedStates[0] == "active"
	var snapState orgSnapReadState
	if activeOnly {
		var cached Snapshot
		var hit bool
		cached, snapState, hit = s.readCachedSnapshot(ctx, p, ref)
		if hit {
			return cached, nil
		}
	}
	var (
		tx     authTx
		ownsTx bool
		err    error
	)
	if !requireCallerIdentity {
		if b, ok := scope.Current(ctx); ok && b.Ref.TenantID == ref.TenantID {
			if ex, uowErr := dbport.Current(ctx); uowErr == nil {
				tx = uowAuthTx{ex: ex}
			} else if !errors.Is(uowErr, uow.ErrRequired) {
				return Snapshot{}, errors.Join(scope.ErrAuthorityUnavailable, uowErr)
			}
		}
	}
	if tx == nil {
		tx, err = s.authority.BeginReadTx(ctx)
		if err != nil {
			return Snapshot{}, errors.Join(scope.ErrAuthorityUnavailable, err)
		}
		ownsTx = true
	}
	if ownsTx {
		defer func() {
			clean, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Second)
			defer cancel()
			_ = tx.Rollback(clean)
		}()
	}

	d := s.dialect
	scopesTbl := s.tbl("pangolin", "resource_scopes")
	tmTbl := s.tbl("pangolin_security", "tenant_memberships")
	orgsTbl := s.tbl("pangolin_organization", "organizations")
	entsTbl := s.tbl("pangolin_organization", "enterprises")
	memTbl := s.tbl("pangolin_organization", "organization_memberships")
	erTbl := s.tbl("pangolin_organization", "enterprise_roles")
	grantsTbl := s.tbl("pangolin_organization", "scope_grants")
	ownersTbl := s.tbl("pangolin_organization", "owners")
	restTbl := s.tbl("pangolin_organization", "restrictions")

	statePlaceholders := make([]string, len(allowedStates))
	for i := range allowedStates {
		statePlaceholders[i] = d.Placeholder(14 + i)
	}
	nextPH := 14 + len(allowedStates)
	var result Snapshot
	result.Ref = ref
	result.Principal = p
	mainSQL := fmt.Sprintf(`SELECT c.state,c.version,tm.revision,
 COALESCE(o.enterprise_id,''),COALESCE(parent.version,0),COALESCE(parent.state,'active'),
 CASE WHEN %s='service' THEN g.role WHEN %s='org.organization' THEN m.role ELSE er.role END
 FROM %s c
 JOIN %s tm ON tm.tenant_id=c.tenant_id AND tm.principal_kind=%s AND tm.principal_id=%s AND tm.state='active'
 LEFT JOIN %s o ON c.scope_kind='org.organization' AND o.tenant_id=c.tenant_id AND o.id=c.scope_id
 LEFT JOIN %s parent ON parent.tenant_id=o.tenant_id AND parent.id=o.enterprise_id
 LEFT JOIN %s m ON m.tenant_id=c.tenant_id AND m.organization_id=c.scope_id AND m.principal_id=%s AND m.principal_kind=%s AND m.state='active'
 LEFT JOIN %s er ON er.tenant_id=c.tenant_id AND er.enterprise_id=c.scope_id AND er.principal_id=%s AND er.principal_kind=%s AND er.state='active'
 LEFT JOIN %s g ON g.tenant_id=c.tenant_id AND g.scope_kind=c.scope_kind AND g.scope_id=c.scope_id AND g.principal_id=%s AND g.principal_kind=%s AND g.state='active'
 WHERE c.tenant_id=%s AND c.scope_kind=%s AND c.scope_id=%s AND c.state IN (%s)
 AND (o.enterprise_id IS NULL OR parent.state='active')
 AND CASE WHEN %s='service' THEN g.role IS NOT NULL WHEN %s='org.organization' THEN m.role IS NOT NULL ELSE er.role IS NOT NULL END
 AND EXISTS (SELECT 1 FROM %s ow JOIN %s ot ON ot.tenant_id=ow.tenant_id AND ot.principal_kind=ow.principal_kind AND ot.principal_id=ow.principal_id AND ot.state='active'
 WHERE ow.tenant_id=c.tenant_id AND ow.scope_kind=c.scope_kind AND ow.scope_id=c.scope_id AND ow.principal_kind='user' AND ow.state='active')`,
		d.Placeholder(1), d.Placeholder(2),
		scopesTbl, tmTbl, d.Placeholder(3), d.Placeholder(4),
		orgsTbl, entsTbl,
		memTbl, d.Placeholder(5), d.Placeholder(6),
		erTbl, d.Placeholder(7), d.Placeholder(8),
		grantsTbl, d.Placeholder(9), d.Placeholder(10),
		d.Placeholder(11), d.Placeholder(12), d.Placeholder(13), strings.Join(statePlaceholders, ","),
		d.Placeholder(nextPH), d.Placeholder(nextPH+1),
		ownersTbl, tmTbl,
	)
	mainArgs := []any{
		p.Kind, ref.Kind,
		p.Kind, p.ID,
		p.ID, p.Kind,
		p.ID, p.Kind,
		p.ID, p.Kind,
		ref.TenantID, ref.Kind, ref.ID,
	}
	for _, st := range allowedStates {
		mainArgs = append(mainArgs, st)
	}
	mainArgs = append(mainArgs, p.Kind, ref.Kind)
	err = tx.QueryRow(ctx, mainSQL, mainArgs...).Scan(&result.State, &result.Version, &result.TenantRevision, &result.ParentID, &result.ParentVersion, &result.ParentState, &result.Role)
	if isNoRows(err) {
		return Snapshot{}, ErrNotFound
	}
	if err != nil {
		return Snapshot{}, errors.Join(scope.ErrAuthorityUnavailable, err)
	}

	var restSQL string
	var restArgs []any
	if result.ParentID != "" {
		restSQL = fmt.Sprintf(
			"SELECT DISTINCT action FROM %s WHERE tenant_id=%s AND ((scope_kind=%s AND scope_id=%s) OR (scope_kind='org.enterprise' AND scope_id=%s) OR (scope_kind='tenant' AND scope_id=%s)) ORDER BY action",
			restTbl, d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4), d.Placeholder(5),
		)
		restArgs = []any{ref.TenantID, ref.Kind, ref.ID, result.ParentID, ref.TenantID}
	} else {
		restSQL = fmt.Sprintf(
			"SELECT DISTINCT action FROM %s WHERE tenant_id=%s AND ((scope_kind=%s AND scope_id=%s) OR (scope_kind='tenant' AND scope_id=%s)) ORDER BY action",
			restTbl, d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4),
		)
		restArgs = []any{ref.TenantID, ref.Kind, ref.ID, ref.TenantID}
	}
	rows, err := tx.Query(ctx, restSQL, restArgs...)
	if err != nil {
		return Snapshot{}, errors.Join(scope.ErrAuthorityUnavailable, err)
	}
	defer rows.Close()
	result.Denied = []string{}
	for rows.Next() {
		var action string
		if err = rows.Scan(&action); err != nil {
			return Snapshot{}, errors.Join(scope.ErrAuthorityUnavailable, err)
		}
		result.Denied = append(result.Denied, action)
	}
	if err = rows.Err(); err != nil {
		return Snapshot{}, errors.Join(scope.ErrAuthorityUnavailable, err)
	}
	rows.Close()
	if err = tx.Commit(ctx); err != nil {
		return Snapshot{}, errors.Join(scope.ErrAuthorityUnavailable, err)
	}
	if activeOnly {
		s.storeCachedSnapshot(ctx, p, ref, snapState, result)
	}
	return result, nil
}

func (s *Store) actor(ctx context.Context, tenant string) (scope.ScopeBinding, error) {
	b, ok := scope.Current(ctx)
	if !ok || b.Ref.TenantID != tenant || !validPrincipal(b.Principal) {
		return scope.ScopeBinding{}, scope.ErrDenied
	}
	p, t, ok := s.options.Identity(ctx)
	if !ok || p != b.Principal || t != tenant {
		return scope.ScopeBinding{}, scope.ErrDenied
	}
	if _, err := s.options.Tenants.Check(ctx, p, tenant); err != nil {
		return scope.ScopeBinding{}, err
	}
	return b, nil
}
func (s *Store) tenantPermission(ctx context.Context, b scope.ScopeBinding, action string) error {
	if b.Ref.Kind != "tenant" || b.Ref.ID != b.Ref.TenantID {
		return scope.ErrDenied
	}
	return s.options.Permissions.Check(ctx, Snapshot{Ref: b.Ref, Principal: b.Principal, Role: "tenant", State: "active"}, action)
}
func (s *Store) targetPermission(ctx context.Context, b scope.ScopeBinding, target scope.ScopeRef, action string) error {
	return s.targetPermissionWithStates(ctx, b, target, action, "active")
}
func (s *Store) targetPermissionWithStates(ctx context.Context, b scope.ScopeBinding, target scope.ScopeRef, action string, allowedStates ...string) error {
	if target.TenantID != b.Ref.TenantID {
		return ErrNotFound
	}
	snapshot, err := s.snapshotWithStates(ctx, b.Principal, target, allowedStates...)
	if err != nil {
		return err
	}
	for _, a := range snapshot.Denied {
		if a == action || a == "*" {
			return scope.ErrDenied
		}
	}
	return s.options.Permissions.Check(ctx, snapshot, action)
}
func (s *Store) emit(ctx context.Context, b scope.ScopeBinding, target scope.ScopeRef, action string, version int64, payload any) error {
	raw, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	return s.options.Effects.Record(ctx, Change{Action: action, Actor: b.Principal, OperationScope: b.Ref, Target: target, Revision: version, Payload: raw})
}

func isNoRows(err error) bool {
	return errors.Is(err, dbport.ErrNoRows) || errors.Is(err, pgx.ErrNoRows)
}

type orgCtx struct {
	schema  string
	dialect dbport.Dialect
}

var orgCtxVar = ambient.New[orgCtx]()

type orgExecutor struct {
	ex      dbport.Executor
	schema  string
	dialect dbport.Dialect
}

func (e orgExecutor) tbl(schema, table string) string {
	if schema == "pangolin_organization" {
		schema = e.schema
	}
	return e.dialect.Table(schema, table)
}

func (e orgExecutor) forUpdate() string {
	if e.dialect.Engine == dbport.EngineSQLite {
		return ""
	}
	return " FOR UPDATE"
}

func executor(ctx context.Context, write bool) (orgExecutor, error) {
	if err := uow.Check(ctx, write); err != nil {
		return orgExecutor{}, err
	}
	base, err := dbport.Current(ctx)
	if err != nil {
		return orgExecutor{}, err
	}
	meta, _ := orgCtxVar.Current(ctx)
	if meta.schema == "" {
		meta.schema = "pangolin_organization"
	}
	return orgExecutor{ex: base, schema: meta.schema, dialect: meta.dialect.Effective()}, nil
}

func commandValid(c contracts.Command) bool {
	return scope.Validate(c.Target) == nil && c.ExpectedVersion > 0 && c.IdempotencyKey != "" && len(c.IdempotencyKey) <= 128 && (c.Target.Kind == contracts.OrganizationKind || c.Target.Kind == contracts.EnterpriseKind)
}

// authorityBackend abstracts the read-only infrastructure connection so both
// PostgreSQL *pgxpool.Pool (backward compatible) and driver-neutral *sql.DB
// (PostgreSQL, MySQL, SQLite) share one code path.
type authorityBackend interface {
	Query(context.Context, string, ...any) (authRows, error)
	BeginReadTx(context.Context) (authTx, error)
}

type authRows interface {
	Next() bool
	Scan(...any) error
	Close()
	Err() error
}

type authTx interface {
	QueryRow(context.Context, string, ...any) dbport.Row
	Query(context.Context, string, ...any) (authRows, error)
	Commit(context.Context) error
	Rollback(context.Context) error
}

type uowAuthTx struct{ ex dbport.Executor }

func (t uowAuthTx) QueryRow(ctx context.Context, q string, args ...any) dbport.Row {
	return t.ex.QueryRow(ctx, q, args...)
}
func (t uowAuthTx) Query(ctx context.Context, q string, args ...any) (authRows, error) {
	return t.ex.Query(ctx, q, args...)
}
func (uowAuthTx) Commit(context.Context) error   { return nil }
func (uowAuthTx) Rollback(context.Context) error { return nil }

type pgxAuthority struct{ pool *pgxpool.Pool }

func (a pgxAuthority) Query(ctx context.Context, q string, args ...any) (authRows, error) {
	r, err := a.pool.Query(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	return pgxAuthRows{r}, nil
}
func (a pgxAuthority) BeginReadTx(ctx context.Context) (authTx, error) {
	//archguard:allow-raw-sql reason=infrastructure queue claim/read-snapshot transaction outside any business UOW
	tx, err := a.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return nil, err
	}
	return pgxAuthTx{tx}, nil
}

type pgxAuthRows struct{ pgx.Rows }
type pgxAuthTx struct{ tx pgx.Tx }

func (t pgxAuthTx) QueryRow(ctx context.Context, q string, args ...any) dbport.Row {
	return t.tx.QueryRow(ctx, q, args...)
}
func (t pgxAuthTx) Query(ctx context.Context, q string, args ...any) (authRows, error) {
	r, err := t.tx.Query(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	return pgxAuthRows{r}, nil
}
func (t pgxAuthTx) Commit(ctx context.Context) error   { return t.tx.Commit(ctx) }
func (t pgxAuthTx) Rollback(ctx context.Context) error { return t.tx.Rollback(ctx) }

type sqlAuthority struct {
	db      *sql.DB
	dialect dbport.Dialect
}

func (a sqlAuthority) Query(ctx context.Context, q string, args ...any) (authRows, error) {
	r, err := a.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	return sqlAuthRows{r}, nil
}
func (a sqlAuthority) BeginReadTx(ctx context.Context) (authTx, error) {
	var opts *sql.TxOptions
	if a.dialect.Engine != dbport.EngineSQLite {
		opts = &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true}
	}
	//archguard:allow-raw-sql reason=infrastructure queue claim/read-snapshot transaction outside any business UOW
	tx, err := a.db.BeginTx(ctx, opts)
	if err != nil {
		return nil, err
	}
	return sqlAuthTx{tx}, nil
}

type sqlAuthRows struct{ *sql.Rows }

func (r sqlAuthRows) Close() { _ = r.Rows.Close() }

type sqlAuthTx struct{ tx *sql.Tx }

func (t sqlAuthTx) QueryRow(ctx context.Context, q string, args ...any) dbport.Row {
	return t.tx.QueryRowContext(ctx, q, args...)
}
func (t sqlAuthTx) Query(ctx context.Context, q string, args ...any) (authRows, error) {
	r, err := t.tx.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	return sqlAuthRows{r}, nil
}
func (t sqlAuthTx) Commit(context.Context) error   { return t.tx.Commit() }
func (t sqlAuthTx) Rollback(context.Context) error { return t.tx.Rollback() }
