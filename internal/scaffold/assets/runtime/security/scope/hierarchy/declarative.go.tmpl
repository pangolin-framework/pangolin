package hierarchy

import (
	"context"
	"database/sql"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"slices"
	"strings"
	"time"

	kcache "github.com/pangolin-framework/pangolin/kernel/cache"
	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/kernel/di"
	"github.com/pangolin-framework/pangolin/kernel/module"
	dbport "github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/scopecatalog"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/security/policy"
	"github.com/pangolin-framework/pangolin/security/scope"
)

//go:embed database/migrations_postgres/*.sql
var declarativeMigrationsPostgres embed.FS

//go:embed database/migrations_mysql/*.sql
var declarativeMigrationsMySQL embed.FS

//go:embed database/migrations_sqlite/*.sql
var declarativeMigrationsSQLite embed.FS

// DeclarativeMigrationsFor returns SQL migrations (4960003) for engine.
func DeclarativeMigrationsFor(engine dbport.Engine) fs.FS {
	switch engine {
	case dbport.EngineMySQL:
		sub, _ := fs.Sub(declarativeMigrationsMySQL, "database/migrations_mysql")
		return sub
	case dbport.EngineSQLite:
		sub, _ := fs.Sub(declarativeMigrationsSQLite, "database/migrations_sqlite")
		return sub
	default:
		sub, _ := fs.Sub(declarativeMigrationsPostgres, "database/migrations_postgres")
		return sub
	}
}

// DeclarativeSpec declares a turnkey Mode B scope hierarchy backed by
// pangolin_scopes.nodes and pangolin_scopes.memberships.
type DeclarativeSpec struct {
	Kind                 string
	Parents              []scope.ParentEdge
	AllowMultipleParents bool
	ParallelConflict     scope.ParallelConflictMode
	StaticRoles          []string
	PublicReadRole       string
	InternalReadRole     string
	RobotRole            string
}

// DeclarativeNode represents a row in pangolin_scopes.nodes.
type DeclarativeNode struct {
	Ref         scope.ScopeRef
	Slug        string
	DisplayName string
	Visibility  Visibility
	State       string
	Version     int64
	Parents     []scope.ParentLink
	CreatedAt   time.Time
	UpdatedAt   time.Time
}

// DeclarativeMembership represents a row in pangolin_scopes.memberships.
type DeclarativeMembership struct {
	Ref       scope.ScopeRef
	Principal scope.PrincipalRef
	Role      string
	State     string
	Version   int64
	UpdatedAt time.Time
}

// DeclarativeStore manages Mode B declarative scope nodes and memberships.
type DeclarativeStore struct {
	db          *sql.DB
	dialect     dbport.Dialect
	clock       clock.Clock
	useCheckers *scope.UseCheckerRegistry
	cache       kcache.Store
}

// SetCache attaches a shared kernel/cache.Store used to invalidate declarative
// node version stamps after commit.
func (s *DeclarativeStore) SetCache(store kcache.Store) {
	if s == nil {
		return
	}
	s.cache = kcache.Effective(store)
}

// NewDeclarativeStore creates a dialect-neutral store for pangolin_scopes.*.
func NewDeclarativeStore(db *sql.DB, dialect dbport.Dialect, clk clock.Clock, useCheckers *scope.UseCheckerRegistry) (*DeclarativeStore, error) {
	if db == nil {
		return nil, scope.ErrInvalid
	}
	return &DeclarativeStore{
		db:          db,
		dialect:     dialect.Effective(),
		clock:       clock.Effective(clk),
		useCheckers: useCheckers,
	}, nil
}

func (s *DeclarativeStore) now() time.Time { return clock.Effective(s.clock).Now().UTC() }

func (s *DeclarativeStore) nodesTable() string {
	return s.dialect.Table("pangolin_scopes", "nodes")
}

func (s *DeclarativeStore) membershipsTable() string {
	return s.dialect.Table("pangolin_scopes", "memberships")
}

func nullableSlug(slug string) any {
	t := strings.TrimSpace(slug)
	if t == "" {
		return nil
	}
	return t
}

func encodeParents(parents []scope.ParentLink) (string, error) {
	if len(parents) == 0 {
		return "[]", nil
	}
	raw, err := json.Marshal(parents)
	if err != nil {
		return "", err
	}
	return string(raw), nil
}

func decodeParents(raw string) ([]scope.ParentLink, error) {
	if strings.TrimSpace(raw) == "" {
		return nil, nil
	}
	var out []scope.ParentLink
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		return nil, err
	}
	return out, nil
}

func validateParents(child scope.ScopeRef, parents []scope.ParentLink) error {
	seen := map[scope.ScopeRef]bool{}
	seenPrio := map[int]bool{}
	for _, pl := range parents {
		if err := scope.Validate(pl.Ref); err != nil {
			return err
		}
		if pl.Ref.TenantID != child.TenantID || pl.Ref == child {
			return scope.ErrInvalid
		}
		if seen[pl.Ref] {
			return scope.ErrInvalid
		}
		seen[pl.Ref] = true
		if len(parents) > 1 && pl.InstancePriority != 0 {
			if seenPrio[pl.InstancePriority] {
				return scope.ErrAmbiguousPrecedence
			}
			seenPrio[pl.InstancePriority] = true
		}
	}
	return nil
}

// CreateNode atomically registers the node in pangolin.resource_scopes and
// inserts its declarative metadata row inside the active writable UOW.
func (s *DeclarativeStore) CreateNode(ctx context.Context, node DeclarativeNode) (DeclarativeNode, error) {
	if err := scope.Validate(node.Ref); err != nil {
		return DeclarativeNode{}, err
	}
	if b, ok := scope.Current(ctx); ok && b.Ref.TenantID != node.Ref.TenantID {
		return DeclarativeNode{}, scope.ErrDenied
	}
	if node.Visibility == "" {
		node.Visibility = VisibilityPrivate
	}
	if !node.Visibility.Valid() {
		return DeclarativeNode{}, scope.ErrInvalid
	}
	if err := validateParents(node.Ref, node.Parents); err != nil {
		return DeclarativeNode{}, err
	}
	if err := uow.Check(ctx, true); err != nil {
		return DeclarativeNode{}, err
	}
	ex, err := dbport.Current(ctx)
	if err != nil {
		return DeclarativeNode{}, err
	}
	if err := scopecatalog.Register(ctx, s.dialect, node.Ref); err != nil {
		return DeclarativeNode{}, err
	}
	parentJSON, err := encodeParents(node.Parents)
	if err != nil {
		return DeclarativeNode{}, err
	}
	now := s.now()
	d := s.dialect
	q := fmt.Sprintf(
		"INSERT INTO %s (tenant_id, scope_kind, scope_id, slug, display_name, visibility, state, version, parent_links_json, created_at, updated_at) VALUES (%s)",
		s.nodesTable(), d.Placeholders(1, 11),
	)
	_, err = ex.Exec(ctx, q,
		node.Ref.TenantID, node.Ref.Kind, node.Ref.ID,
		nullableSlug(node.Slug), strings.TrimSpace(node.DisplayName),
		string(node.Visibility), scopecatalog.StateActive, int64(1),
		parentJSON, dbport.TimestampParam(d, now), dbport.TimestampParam(d, now),
	)
	if dbport.IsUniqueViolation(err) {
		return DeclarativeNode{}, scopecatalog.ErrConflict
	}
	if err != nil {
		return DeclarativeNode{}, err
	}
	node.Slug = strings.TrimSpace(node.Slug)
	node.DisplayName = strings.TrimSpace(node.DisplayName)
	node.State = scopecatalog.StateActive
	node.Version = 1
	node.CreatedAt = now
	node.UpdatedAt = now
	node.Parents = slices.Clone(node.Parents)
	s.invalidateNode(ctx, node.Ref)
	return node, nil
}

// GetNode reads a node by exact ScopeRef, preferring the active UOW executor.
func (s *DeclarativeStore) GetNode(ctx context.Context, ref scope.ScopeRef) (DeclarativeNode, error) {
	if err := scope.Validate(ref); err != nil {
		return DeclarativeNode{}, err
	}
	if b, ok := scope.Current(ctx); ok && b.Ref.TenantID != ref.TenantID {
		return DeclarativeNode{}, scope.ErrDenied
	}
	d := s.dialect
	q := fmt.Sprintf(
		"SELECT slug, display_name, visibility, state, version, parent_links_json, created_at, updated_at FROM %s WHERE tenant_id = %s AND scope_kind = %s AND scope_id = %s",
		s.nodesTable(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3),
	)
	var row dbport.Row
	if ex, err := dbport.Current(ctx); err == nil {
		row = ex.QueryRow(ctx, q, ref.TenantID, ref.Kind, ref.ID)
	} else if errors.Is(err, uow.ErrRequired) {
		row = s.db.QueryRowContext(ctx, q, ref.TenantID, ref.Kind, ref.ID)
	} else {
		return DeclarativeNode{}, err
	}
	return scanDeclarativeNode(ref, row)
}

// GetNodeBySlug resolves a mutable slug to an immutable ScopeRef within (tenantID, kind).
func (s *DeclarativeStore) GetNodeBySlug(ctx context.Context, tenantID, kind, slug string) (DeclarativeNode, error) {
	slug = strings.TrimSpace(slug)
	if tenantID == "" || kind == "" || slug == "" {
		return DeclarativeNode{}, scope.ErrInvalid
	}
	if b, ok := scope.Current(ctx); ok && b.Ref.TenantID != tenantID {
		return DeclarativeNode{}, scope.ErrDenied
	}
	d := s.dialect
	q := fmt.Sprintf(
		"SELECT scope_id, slug, display_name, visibility, state, version, parent_links_json, created_at, updated_at FROM %s WHERE tenant_id = %s AND scope_kind = %s AND slug = %s",
		s.nodesTable(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3),
	)
	var (
		scopeID    string
		slugPtr    sql.NullString
		vis, st    string
		ver        int64
		parentJSON string
		rawC, rawU any
	)
	var row dbport.Row
	if ex, err := dbport.Current(ctx); err == nil {
		row = ex.QueryRow(ctx, q, tenantID, kind, slug)
	} else if errors.Is(err, uow.ErrRequired) {
		row = s.db.QueryRowContext(ctx, q, tenantID, kind, slug)
	} else {
		return DeclarativeNode{}, err
	}
	var displayName string
	if err := row.Scan(&scopeID, &slugPtr, &displayName, &vis, &st, &ver, &parentJSON, &rawC, &rawU); err != nil {
		if errors.Is(err, dbport.ErrNoRows) || errors.Is(err, sql.ErrNoRows) {
			return DeclarativeNode{}, scopecatalog.ErrNotFound
		}
		return DeclarativeNode{}, err
	}
	return finishNodeScan(scope.ScopeRef{TenantID: tenantID, Kind: kind, ID: scopeID}, slugPtr, displayName, vis, st, ver, parentJSON, rawC, rawU)
}

func scanDeclarativeNode(ref scope.ScopeRef, row dbport.Row) (DeclarativeNode, error) {
	var (
		slugPtr     sql.NullString
		displayName string
		vis, st     string
		ver         int64
		parentJSON  string
		rawC, rawU  any
	)
	if err := row.Scan(&slugPtr, &displayName, &vis, &st, &ver, &parentJSON, &rawC, &rawU); err != nil {
		if errors.Is(err, dbport.ErrNoRows) || errors.Is(err, sql.ErrNoRows) {
			return DeclarativeNode{}, scopecatalog.ErrNotFound
		}
		return DeclarativeNode{}, err
	}
	return finishNodeScan(ref, slugPtr, displayName, vis, st, ver, parentJSON, rawC, rawU)
}

func finishNodeScan(ref scope.ScopeRef, slugPtr sql.NullString, displayName, vis, st string, ver int64, parentJSON string, rawC, rawU any) (DeclarativeNode, error) {
	parents, err := decodeParents(parentJSON)
	if err != nil {
		return DeclarativeNode{}, err
	}
	createdAt, err := dbport.ParseTimestamp(rawC)
	if err != nil {
		return DeclarativeNode{}, err
	}
	updatedAt, err := dbport.ParseTimestamp(rawU)
	if err != nil {
		return DeclarativeNode{}, err
	}
	return DeclarativeNode{
		Ref:         ref,
		Slug:        slugPtr.String,
		DisplayName: displayName,
		Visibility:  Visibility(vis),
		State:       st,
		Version:     ver,
		Parents:     parents,
		CreatedAt:   createdAt,
		UpdatedAt:   updatedAt,
	}, nil
}

// UpdateParents replaces ref's parent links (supporting reparenting and live
// instance priority swaps) and atomically bumps pangolin.resource_scopes.version.
func (s *DeclarativeStore) UpdateParents(ctx context.Context, ref scope.ScopeRef, parents []scope.ParentLink) (int64, error) {
	if err := validateParents(ref, parents); err != nil {
		return 0, err
	}
	if err := uow.Check(ctx, true); err != nil {
		return 0, err
	}
	ex, err := dbport.Current(ctx)
	if err != nil {
		return 0, err
	}
	newVer, err := scopecatalog.BumpVersion(ctx, s.dialect, ref)
	if err != nil {
		return 0, err
	}
	parentJSON, err := encodeParents(parents)
	if err != nil {
		return 0, err
	}
	d := s.dialect
	q := fmt.Sprintf(
		"UPDATE %s SET parent_links_json = %s, version = %s, updated_at = %s WHERE tenant_id = %s AND scope_kind = %s AND scope_id = %s",
		s.nodesTable(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4), d.Placeholder(5), d.Placeholder(6),
	)
	res, err := ex.Exec(ctx, q, parentJSON, newVer, dbport.TimestampParam(d, s.now()), ref.TenantID, ref.Kind, ref.ID)
	if err != nil {
		return 0, err
	}
	if res.RowsAffected == 0 {
		return 0, scopecatalog.ErrNotFound
	}
	s.invalidateNode(ctx, ref)
	return newVer, nil
}

// RenameSlug updates ref's slug and bumps catalog version atomically.
func (s *DeclarativeStore) RenameSlug(ctx context.Context, ref scope.ScopeRef, newSlug string) (int64, error) {
	if err := scope.Validate(ref); err != nil {
		return 0, err
	}
	if err := uow.Check(ctx, true); err != nil {
		return 0, err
	}
	ex, err := dbport.Current(ctx)
	if err != nil {
		return 0, err
	}
	newVer, err := scopecatalog.BumpVersion(ctx, s.dialect, ref)
	if err != nil {
		return 0, err
	}
	d := s.dialect
	q := fmt.Sprintf(
		"UPDATE %s SET slug = %s, version = %s, updated_at = %s WHERE tenant_id = %s AND scope_kind = %s AND scope_id = %s",
		s.nodesTable(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4), d.Placeholder(5), d.Placeholder(6),
	)
	res, err := ex.Exec(ctx, q, nullableSlug(newSlug), newVer, dbport.TimestampParam(d, s.now()), ref.TenantID, ref.Kind, ref.ID)
	if dbport.IsUniqueViolation(err) {
		return 0, scopecatalog.ErrConflict
	}
	if err != nil {
		return 0, err
	}
	if res.RowsAffected == 0 {
		return 0, scopecatalog.ErrNotFound
	}
	s.invalidateNode(ctx, ref)
	return newVer, nil
}

// SetVisibility updates ref's visibility and bumps catalog version atomically.
func (s *DeclarativeStore) SetVisibility(ctx context.Context, ref scope.ScopeRef, vis Visibility) (int64, error) {
	if err := scope.Validate(ref); err != nil {
		return 0, err
	}
	if !vis.Valid() {
		return 0, scope.ErrInvalid
	}
	if err := uow.Check(ctx, true); err != nil {
		return 0, err
	}
	ex, err := dbport.Current(ctx)
	if err != nil {
		return 0, err
	}
	newVer, err := scopecatalog.BumpVersion(ctx, s.dialect, ref)
	if err != nil {
		return 0, err
	}
	d := s.dialect
	q := fmt.Sprintf(
		"UPDATE %s SET visibility = %s, version = %s, updated_at = %s WHERE tenant_id = %s AND scope_kind = %s AND scope_id = %s",
		s.nodesTable(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4), d.Placeholder(5), d.Placeholder(6),
	)
	res, err := ex.Exec(ctx, q, string(vis), newVer, dbport.TimestampParam(d, s.now()), ref.TenantID, ref.Kind, ref.ID)
	if err != nil {
		return 0, err
	}
	if res.RowsAffected == 0 {
		return 0, scopecatalog.ErrNotFound
	}
	s.invalidateNode(ctx, ref)
	return newVer, nil
}

// SetState updates ref's lifecycle state in both resource_scopes and nodes atomically.
// Archiving runs every registered scope.UseChecker first.
func (s *DeclarativeStore) SetState(ctx context.Context, ref scope.ScopeRef, state string) (int64, error) {
	if err := scope.Validate(ref); err != nil {
		return 0, err
	}
	if state == scopecatalog.StateArchived && s.useCheckers != nil {
		if err := s.useCheckers.CheckAll(ctx, ref); err != nil {
			return 0, err
		}
	}
	if err := uow.Check(ctx, true); err != nil {
		return 0, err
	}
	ex, err := dbport.Current(ctx)
	if err != nil {
		return 0, err
	}
	newVer, err := scopecatalog.SetState(ctx, s.dialect, ref, state)
	if err != nil {
		return 0, err
	}
	d := s.dialect
	q := fmt.Sprintf(
		"UPDATE %s SET state = %s, version = %s, updated_at = %s WHERE tenant_id = %s AND scope_kind = %s AND scope_id = %s",
		s.nodesTable(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4), d.Placeholder(5), d.Placeholder(6),
	)
	res, err := ex.Exec(ctx, q, state, newVer, dbport.TimestampParam(d, s.now()), ref.TenantID, ref.Kind, ref.ID)
	if err != nil {
		return 0, err
	}
	if res.RowsAffected == 0 {
		return 0, scopecatalog.ErrNotFound
	}
	s.invalidateNode(ctx, ref)
	return newVer, nil
}

// SetMembership assigns or updates a principal's role on ref and bumps catalog version.
func (s *DeclarativeStore) SetMembership(ctx context.Context, ref scope.ScopeRef, principal scope.PrincipalRef, role string) error {
	role = strings.TrimSpace(role)
	if err := scope.Validate(ref); err != nil {
		return err
	}
	if principal.ID == "" || (principal.Kind != "user" && principal.Kind != "service") || role == "" {
		return scope.ErrInvalid
	}
	if err := uow.Check(ctx, true); err != nil {
		return err
	}
	ex, err := dbport.Current(ctx)
	if err != nil {
		return err
	}
	d := s.dialect
	now := dbport.TimestampParam(d, s.now())
	var q string
	if d.Engine == dbport.EngineMySQL {
		q = fmt.Sprintf(
			"INSERT INTO %s (tenant_id, scope_kind, scope_id, principal_kind, principal_id, role, state, version, updated_at) VALUES (%s) "+
				"ON DUPLICATE KEY UPDATE role = VALUES(role), state = 'active', version = version + 1, updated_at = VALUES(updated_at)",
			s.membershipsTable(), d.Placeholders(1, 9),
		)
	} else {
		q = fmt.Sprintf(
			"INSERT INTO %s AS cur (tenant_id, scope_kind, scope_id, principal_kind, principal_id, role, state, version, updated_at) VALUES (%s) "+
				"ON CONFLICT (tenant_id, scope_kind, scope_id, principal_kind, principal_id) DO UPDATE SET role = EXCLUDED.role, state = 'active', version = cur.version + 1, updated_at = EXCLUDED.updated_at",
			s.membershipsTable(), d.Placeholders(1, 9),
		)
	}
	if _, err := ex.Exec(ctx, q, ref.TenantID, ref.Kind, ref.ID, principal.Kind, principal.ID, role, "active", int64(1), now); err != nil {
		return err
	}
	if _, err = scopecatalog.BumpVersion(ctx, s.dialect, ref); err != nil {
		return err
	}
	s.invalidateNode(ctx, ref)
	return nil
}

// RemoveMembership revokes a principal's role on ref and bumps catalog version.
func (s *DeclarativeStore) RemoveMembership(ctx context.Context, ref scope.ScopeRef, principal scope.PrincipalRef) error {
	if err := scope.Validate(ref); err != nil {
		return err
	}
	if err := uow.Check(ctx, true); err != nil {
		return err
	}
	ex, err := dbport.Current(ctx)
	if err != nil {
		return err
	}
	d := s.dialect
	q := fmt.Sprintf(
		"UPDATE %s SET state = 'revoked', version = version + 1, updated_at = %s WHERE tenant_id = %s AND scope_kind = %s AND scope_id = %s AND principal_kind = %s AND principal_id = %s AND state = 'active'",
		s.membershipsTable(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4), d.Placeholder(5), d.Placeholder(6),
	)
	res, err := ex.Exec(ctx, q, dbport.TimestampParam(d, s.now()), ref.TenantID, ref.Kind, ref.ID, principal.Kind, principal.ID)
	if err != nil {
		return err
	}
	if res.RowsAffected == 0 {
		return scopecatalog.ErrNotFound
	}
	if _, err = scopecatalog.BumpVersion(ctx, s.dialect, ref); err != nil {
		return err
	}
	s.invalidateNode(ctx, ref)
	return nil
}

// LoadNodeFunc builds a LoadNodeFunc backed by pangolin_scopes.nodes and memberships.
func (s *DeclarativeStore) LoadNodeFunc() LoadNodeFunc {
	return func(ctx context.Context, q Queryer, ref scope.ScopeRef, principal scope.PrincipalRef) (NodeSnapshot, error) {
		d := s.dialect
		nodeQ := fmt.Sprintf(
			"SELECT slug, display_name, visibility, state, version, parent_links_json, created_at, updated_at FROM %s WHERE tenant_id = %s AND scope_kind = %s AND scope_id = %s",
			s.nodesTable(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3),
		)
		node, err := scanDeclarativeNode(ref, q.QueryRow(ctx, nodeQ, ref.TenantID, ref.Kind, ref.ID))
		if err != nil {
			if errors.Is(err, scopecatalog.ErrNotFound) {
				return NodeSnapshot{}, scope.ErrDenied
			}
			return NodeSnapshot{}, err
		}
		var role string
		hasRole := false
		if principal.Kind == "user" || principal.Kind == "service" {
			memQ := fmt.Sprintf(
				"SELECT role FROM %s WHERE tenant_id = %s AND scope_kind = %s AND scope_id = %s AND principal_kind = %s AND principal_id = %s AND state = 'active'",
				s.membershipsTable(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4), d.Placeholder(5),
			)
			err := q.QueryRow(ctx, memQ, ref.TenantID, ref.Kind, ref.ID, principal.Kind, principal.ID).Scan(&role)
			if err == nil {
				hasRole = true
			} else if !errors.Is(err, dbport.ErrNoRows) && !errors.Is(err, sql.ErrNoRows) {
				return NodeSnapshot{}, errors.Join(scope.ErrAuthorityUnavailable, err)
			}
		}
		return NodeSnapshot{
			Ref:           ref,
			State:         node.State,
			Visibility:    node.Visibility,
			Version:       node.Version,
			MemberRole:    role,
			HasActiveRole: hasRole,
			Parents:       node.Parents,
		}, nil
	}
}

// NewDeclarativeModule constructs a Mode B module that registers a declarative
// Provider for spec.Kind in DI.
func NewDeclarativeModule(spec DeclarativeSpec, store *DeclarativeStore, identityFn scope.IdentityReader, perms policy.PrincipalAuthorizer) (module.Module, *Provider, error) {
	if store == nil {
		return module.Module{}, nil, scope.ErrInvalid
	}
	prov, err := NewProvider(ProviderConfig{
		Kind:                 spec.Kind,
		Parents:              spec.Parents,
		AllowMultipleParents: spec.AllowMultipleParents,
		ParallelConflict:     spec.ParallelConflict,
		AuthorityDB:          store.db,
		Dialect:              store.dialect,
		Identity:             identityFn,
		Permissions:          perms,
		LoadNode:             store.LoadNodeFunc(),
		PublicReadRole:       spec.PublicReadRole,
		InternalReadRole:     spec.InternalReadRole,
		RobotRole:            spec.RobotRole,
		Cache:                store.cache,
	})
	if err != nil {
		return module.Module{}, nil, err
	}
	key := di.NewKey[*Provider]("security.scope.hierarchy." + spec.Kind)
	mod := module.Module{
		Name:               "scope_" + strings.ReplaceAll(spec.Kind, ".", "_"),
		Version:            "0.11.0-dev",
		RequiredScopeKinds: []string{spec.Kind},
		Configure: func(b module.Builder) error {
			return b.Provide(di.Provider{
				Key:      key,
				Lifetime: di.Singleton,
				Factory:  func(context.Context, di.Resolver) (any, di.Cleanup, error) { return prov, nil, nil },
			})
		},
	}
	return mod, prov, nil
}
