// Package hierarchy provides two turnkey modes for downstream custom and
// parallel permission-isolation scope hierarchies:
//
//   - Mode A (NewProvider): domain-owned custom scopes backed by application
//     tables with automatic UOW reuse, full Kahn ancestry snapshot HMAC
//     signing, parent-state checks, Project Robot zero-glue admission, and
//     Private/Internal/Public visibility enforcement.
//   - Mode B (NewDeclarativeModule / DeclarativeStore): zero-boilerplate
//     declarative scope hierarchies backed by pangolin_scopes.* tables.
package hierarchy

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/pangolin-framework/pangolin/internal/readsnapshot"
	kcache "github.com/pangolin-framework/pangolin/kernel/cache"
	dbport "github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/scopecatalog"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/security/identity"
	"github.com/pangolin-framework/pangolin/security/policy"
	"github.com/pangolin-framework/pangolin/security/scope"
)

// Visibility defines who may obtain a ScopeBinding for a node.
type Visibility string

const (
	VisibilityPrivate  Visibility = "private"
	VisibilityInternal Visibility = "internal"
	VisibilityPublic   Visibility = "public"
)

// Valid reports whether v is a recognized visibility level.
func (v Visibility) Valid() bool {
	return v == VisibilityPrivate || v == VisibilityInternal || v == VisibilityPublic
}

const (
	DefaultPublicReadRole   = "public_reader"
	DefaultInternalReadRole = "internal_reader"
	DefaultRobotRole        = "service_robot"
)

// Queryer is the minimal read-only query interface passed to LoadNode so both
// an active UOW Executor and a standalone read-only *sql.Tx work identically.
type Queryer interface {
	QueryRow(ctx context.Context, query string, args ...any) dbport.Row
	Query(ctx context.Context, query string, args ...any) (dbport.Rows, error)
}

// NodeSnapshot is returned by LoadNode from authoritative domain storage.
type NodeSnapshot struct {
	Ref            scope.ScopeRef
	State          string
	Visibility     Visibility
	Version        int64
	TenantRevision int64
	MemberRole     string
	HasActiveRole  bool
	Parents        []scope.ParentLink
	Denied         []string
}

// TenantAccess verifies tenant qualification for a principal.
type TenantAccess interface {
	Check(ctx context.Context, principal scope.PrincipalRef, tenantID string) (string, error)
}

// LoadNodeFunc loads a single node's authoritative snapshot for (ref, principal).
// Implementations MUST rely only on (tenant, ref, principal) and q — never HTTP values.
type LoadNodeFunc func(ctx context.Context, q Queryer, ref scope.ScopeRef, principal scope.PrincipalRef) (NodeSnapshot, error)

// AuthorizeFunc checks a permission against a verified Snapshot.
type AuthorizeFunc func(ctx context.Context, snap Snapshot, permission string) error

// ProviderConfig configures a Mode A domain-owned custom ScopeProvider.
type ProviderConfig struct {
	Kind                 string
	Parents              []scope.ParentEdge
	AllowMultipleParents bool
	ParallelConflict     scope.ParallelConflictMode
	AuthorityDB          *sql.DB
	Dialect              dbport.Dialect
	Identity             scope.IdentityReader
	Tenants              TenantAccess
	Permissions          policy.PrincipalAuthorizer
	AuthorizeFunc        AuthorizeFunc
	LoadNode             LoadNodeFunc
	PublicReadRole       string
	InternalReadRole     string
	RobotRole            string
	DisableServiceRobot  bool
	// ReadPermissions optionally restricts which permissions anonymous public
	// bindings may pass. When nil, any permission containing ".write", ".create",
	// ".update", ".delete", or ".manage" is denied for anonymous principals.
	AllowAnonymousPermission func(permission string) bool
	// SigningKey optionally pins the HMAC signing key (32 bytes); random per instance when zero.
	SigningKey [32]byte
	// Cache optionally injects a shared kernel/cache.Store for O(1) version-stamped
	// snapshots and parent links (default Nop).
	Cache kcache.Store
	// CacheTTL sets the TTL for cached entries (default 30s).
	CacheTTL time.Duration
	// CacheEpochTTL optionally overrides the TTL for hierarchy version-stamp
	// epoch keys (0 defaults to max(CacheTTL*4, 5m); negative returns scope.ErrInvalid).
	CacheEpochTTL time.Duration
	// AllowCrossRequestAdmitCache opts Admit and CheckMembership into reading
	// and populating the cross-request distributed cache. By default (false),
	// Admit and CheckMembership allow per-request memoization only so new
	// top-level UOWs and creator-bound API keys always observe live state.
	AllowCrossRequestAdmitCache bool
}

type ancestorStamp struct {
	Ref               scope.ScopeRef `json:"r"`
	State             string         `json:"s"`
	Version           int64          `json:"v"`
	PositiveReachable bool           `json:"p,omitempty"`
	HardRestriction   bool           `json:"h,omitempty"`
}

type parentStamp struct {
	Ref              scope.ScopeRef        `json:"r"`
	EdgeMode         scope.InheritanceMode `json:"m"`
	InstancePriority int                   `json:"ip"`
}

// Snapshot is the verified immutable admission payload signed into AuthorityRevision.
type Snapshot struct {
	Ref            scope.ScopeRef     `json:"ref"`
	Principal      scope.PrincipalRef `json:"principal"`
	State          string             `json:"state"`
	Visibility     Visibility         `json:"visibility"`
	Version        int64              `json:"version"`
	TenantRevision int64              `json:"tenant_rev"`
	Role           string             `json:"role"`
	Denied         []string           `json:"denied,omitempty"`
	Parents        []parentStamp      `json:"parents,omitempty"`
	Ancestors      []ancestorStamp    `json:"ancestors,omitempty"`
	IsRobot        bool               `json:"robot,omitempty"`
	IsAnonymous    bool               `json:"anon,omitempty"`
}

// Provider implements scope.ScopeProvider, scope.HierarchyProvider,
// scope.AnonymousScopeProvider, and scope.MembershipChecker.
type Provider struct {
	cfg        ProviderConfig
	dialect    dbport.Dialect
	signingKey [32]byte

	mu       sync.RWMutex
	registry *scope.Registry
}

var (
	_ scope.ScopeProvider          = (*Provider)(nil)
	_ scope.HierarchyProvider      = (*Provider)(nil)
	_ scope.AnonymousScopeProvider = (*Provider)(nil)
	_ scope.MembershipChecker      = (*Provider)(nil)
)

// NewProvider validates cfg and constructs a Mode A domain-owned ScopeProvider.
func NewProvider(cfg ProviderConfig) (*Provider, error) {
	kind := strings.TrimSpace(cfg.Kind)
	if kind == "" || kind == "*" || kind != cfg.Kind || kind == "tenant" {
		return nil, scope.ErrInvalid
	}
	if cfg.LoadNode == nil {
		return nil, scope.ErrInvalid
	}
	if cfg.PublicReadRole == "" {
		cfg.PublicReadRole = DefaultPublicReadRole
	}
	if cfg.InternalReadRole == "" {
		cfg.InternalReadRole = DefaultInternalReadRole
	}
	if cfg.RobotRole == "" {
		cfg.RobotRole = DefaultRobotRole
	}
	cfg.Parents = slices.Clone(cfg.Parents)
	cfg.Cache = kcache.Effective(cfg.Cache)
	if cfg.CacheTTL <= 0 {
		cfg.CacheTTL = defaultHierarchyCacheTTL
	}
	if cfg.CacheEpochTTL < 0 {
		return nil, scope.ErrInvalid
	}
	key := cfg.SigningKey
	if key == ([32]byte{}) {
		if _, err := rand.Read(key[:]); err != nil {
			return nil, err
		}
	}
	return &Provider{
		cfg:        cfg,
		dialect:    cfg.Dialect.Effective(),
		signingKey: key,
	}, nil
}

// SetRegistry binds the sealed *scope.Registry so snapshot signing and robot
// subtree checks can walk the full Kahn-linearized ancestry DAG.
func (p *Provider) SetRegistry(reg *scope.Registry) {
	p.mu.Lock()
	p.registry = reg
	p.mu.Unlock()
}

func (p *Provider) getRegistry() *scope.Registry {
	p.mu.RLock()
	r := p.registry
	p.mu.RUnlock()
	return r
}

// RegisterWithBuilder registers p with its declared parent edges, inheritance
// mode, and parallel conflict rules on a multi-module RegistryBuilder.
func (p *Provider) RegisterWithBuilder(b *scope.RegistryBuilder) error {
	if p == nil || b == nil {
		return scope.ErrInvalid
	}
	return b.RegisterKind(scope.KindRegistration{
		Kind:                 p.cfg.Kind,
		Provider:             p,
		Parents:              slices.Clone(p.cfg.Parents),
		AllowMultipleParents: p.cfg.AllowMultipleParents,
		ParallelConflict:     p.cfg.ParallelConflict,
	})
}

func (p *Provider) Kinds() []string { return []string{p.cfg.Kind} }

type uowQueryer struct{ ex dbport.Executor }

func (u uowQueryer) QueryRow(ctx context.Context, q string, args ...any) dbport.Row {
	return u.ex.QueryRow(ctx, q, args...)
}
func (u uowQueryer) Query(ctx context.Context, q string, args ...any) (dbport.Rows, error) {
	return u.ex.Query(ctx, q, args...)
}

type sqlTxRows struct{ *sql.Rows }

func (r sqlTxRows) Close() { _ = r.Rows.Close() }

type sqlTxQueryer struct{ tx *sql.Tx }

func (t sqlTxQueryer) QueryRow(ctx context.Context, q string, args ...any) dbport.Row {
	return t.tx.QueryRowContext(ctx, q, args...)
}
func (t sqlTxQueryer) Query(ctx context.Context, q string, args ...any) (dbport.Rows, error) {
	rows, err := t.tx.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	return sqlTxRows{Rows: rows}, nil
}

func (p *Provider) withQueryer(ctx context.Context, tenantID string, fn func(context.Context, Queryer) error) error {
	if b, ok := scope.Current(ctx); ok && b.Ref.TenantID != tenantID {
		return scope.ErrDenied
	}
	// Always prefer active same-tenant UOW executor to prevent SQLite deadlocks.
	if ex, err := dbport.Current(ctx); err == nil {
		return fn(ctx, uowQueryer{ex: ex})
	} else if !errors.Is(err, uow.ErrRequired) {
		return errors.Join(scope.ErrAuthorityUnavailable, err)
	}
	if p.cfg.AuthorityDB == nil {
		return scope.ErrAuthorityUnavailable
	}
	if snapTx, ok := readsnapshot.Lookup(ctx, p.cfg.AuthorityDB, tenantID); ok {
		return fn(ctx, sqlTxQueryer{tx: snapTx})
	}
	var opts *sql.TxOptions
	if p.dialect.Engine != dbport.EngineSQLite {
		opts = &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true}
	}
	//archguard:allow-raw-sql reason=infrastructure scope authority read-only snapshot outside business UOW
	tx, err := p.cfg.AuthorityDB.BeginTx(ctx, opts)
	if err != nil {
		return errors.Join(scope.ErrAuthorityUnavailable, err)
	}
	txCtx, endSnapshot := readsnapshot.With(ctx, p.cfg.AuthorityDB, tenantID, tx)
	txCtx = uow.AttachSlot(txCtx, readsnapshot.Slot())
	defer func() {
		endSnapshot()
		clean, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Second)
		defer cancel()
		_ = tx.Rollback()
		_ = clean
	}()
	if err := fn(txCtx, sqlTxQueryer{tx: tx}); err != nil {
		return err
	}
	endSnapshot()
	if err := tx.Commit(); err != nil {
		return errors.Join(scope.ErrAuthorityUnavailable, err)
	}
	return nil
}

func (p *Provider) readCatalogRecord(ctx context.Context, q Queryer, ref scope.ScopeRef) (scopecatalog.Record, error) {
	d := p.dialect
	query := fmt.Sprintf(
		"SELECT state, version FROM %s WHERE tenant_id = %s AND scope_kind = %s AND scope_id = %s",
		d.Table("pangolin", "resource_scopes"), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3),
	)
	rec := scopecatalog.Record{Ref: ref}
	if err := q.QueryRow(ctx, query, ref.TenantID, ref.Kind, ref.ID).Scan(&rec.State, &rec.Version); err != nil {
		if errors.Is(err, dbport.ErrNoRows) || errors.Is(err, sql.ErrNoRows) {
			return scopecatalog.Record{}, scopecatalog.ErrNotFound
		}
		return scopecatalog.Record{}, errors.Join(scope.ErrAuthorityUnavailable, err)
	}
	return rec, nil
}

func (p *Provider) readTenantRevision(ctx context.Context, q Queryer, principal scope.PrincipalRef, tenantID string) (int64, error) {
	d := p.dialect
	query := fmt.Sprintf(
		"SELECT revision FROM %s WHERE tenant_id = %s AND principal_kind = %s AND principal_id = %s AND state = 'active'",
		d.Table("pangolin_security", "tenant_memberships"),
		d.Placeholder(1), d.Placeholder(2), d.Placeholder(3),
	)
	var rev int64
	if err := q.QueryRow(ctx, query, tenantID, principal.Kind, principal.ID).Scan(&rev); err != nil {
		if errors.Is(err, dbport.ErrNoRows) || errors.Is(err, sql.ErrNoRows) {
			return 0, scope.ErrDenied
		}
		return 0, errors.Join(scope.ErrAuthorityUnavailable, err)
	}
	return rev, nil
}

func sortParentLinks(links []scope.ParentLink) []parentStamp {
	if len(links) == 0 {
		return nil
	}
	out := make([]parentStamp, len(links))
	for i, l := range links {
		out[i] = parentStamp{Ref: l.Ref, EdgeMode: l.EdgeMode, InstancePriority: l.InstancePriority}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Ref.Kind != out[j].Ref.Kind {
			return out[i].Ref.Kind < out[j].Ref.Kind
		}
		return out[i].Ref.ID < out[j].Ref.ID
	})
	return out
}

func (p *Provider) sign(s Snapshot) string {
	raw, _ := json.Marshal(s)
	mac := hmac.New(sha256.New, p.signingKey[:])
	_, _ = mac.Write(raw)
	return base64.RawURLEncoding.EncodeToString(raw) + "." + base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

func (p *Provider) verify(b scope.ScopeBinding) (Snapshot, error) {
	parts := strings.Split(b.AuthorityRevision, ".")
	if len(parts) != 2 {
		return Snapshot{}, scope.ErrDenied
	}
	raw, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil || len(raw) > 16384 {
		return Snapshot{}, scope.ErrDenied
	}
	sig, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return Snapshot{}, scope.ErrDenied
	}
	mac := hmac.New(sha256.New, p.signingKey[:])
	_, _ = mac.Write(raw)
	if !hmac.Equal(sig, mac.Sum(nil)) {
		return Snapshot{}, scope.ErrDenied
	}
	var snap Snapshot
	if err := json.Unmarshal(raw, &snap); err != nil {
		return Snapshot{}, scope.ErrDenied
	}
	if snap.Ref != b.Ref || snap.Principal != b.Principal {
		return Snapshot{}, scope.ErrDenied
	}
	return snap, nil
}

func isAPIKeyPrincipal(p scope.PrincipalRef) bool {
	return p.Kind == identity.PrincipalService && strings.HasPrefix(p.ID, "apikey:") && len(p.ID) > len("apikey:")
}

func (p *Provider) verifyKeyScope(ctx context.Context, target scope.ScopeRef, ancestors []scope.AncestorNode) bool {
	sc, ok := identity.KeyScope(ctx)
	if !ok {
		return false
	}
	if sc.BoundScope.TenantID != target.TenantID {
		return false
	}
	if sc.BoundScope == target {
		return true
	}
	isAncestor := false
	for _, anc := range ancestors {
		if anc.Ref == sc.BoundScope {
			isAncestor = true
			break
		}
	}
	if !isAncestor {
		return false
	}
	switch sc.Policy {
	case identity.ScopePolicySubtree:
		return true
	case identity.ScopePolicyAllowlist:
		return slices.Contains(sc.Allowlist, target)
	default:
		return false
	}
}

func (p *Provider) collectAncestorsAndVerifyActive(ctx context.Context, q Queryer, ref scope.ScopeRef, principal scope.PrincipalRef, directParents []scope.ParentLink) ([]scope.AncestorNode, []ancestorStamp, error) {
	// Always verify direct parent catalog states even if Registry is not yet bound.
	var stamps []ancestorStamp
	var nodes []scope.AncestorNode
	reg := p.getRegistry()
	if reg != nil {
		ancs, err := reg.Ancestors(ctx, scope.ScopeBinding{Ref: ref, Principal: principal, AuthorityRevision: "resolve"})
		if err != nil {
			return nil, nil, err
		}
		nodes = ancs
		stamps = make([]ancestorStamp, 0, len(ancs))
		for _, anc := range ancs {
			if anc.Ref.Kind == "tenant" {
				stamps = append(stamps, ancestorStamp{
					Ref:               anc.Ref,
					State:             scopecatalog.StateActive,
					Version:           1,
					PositiveReachable: anc.PositiveReachable,
					HardRestriction:   anc.HardRestriction,
				})
				continue
			}
			rec, err := p.readCatalogRecord(ctx, q, anc.Ref)
			if err != nil {
				if errors.Is(err, scopecatalog.ErrNotFound) {
					return nil, nil, scope.ErrDenied
				}
				return nil, nil, err
			}
			if rec.State != scopecatalog.StateActive {
				return nil, nil, scope.ErrDenied
			}
			stamps = append(stamps, ancestorStamp{
				Ref:               anc.Ref,
				State:             rec.State,
				Version:           rec.Version,
				PositiveReachable: anc.PositiveReachable,
				HardRestriction:   anc.HardRestriction,
			})
		}
		return nodes, stamps, nil
	}
	// Fallback when SetRegistry was not called: verify direct parents in catalog.
	for _, dp := range directParents {
		if dp.Ref.TenantID != ref.TenantID {
			return nil, nil, scope.ErrDenied
		}
		if dp.Ref.Kind == "tenant" {
			stamps = append(stamps, ancestorStamp{Ref: dp.Ref, State: scopecatalog.StateActive, Version: 1})
			nodes = append(nodes, scope.AncestorNode{Ref: dp.Ref})
			continue
		}
		rec, err := p.readCatalogRecord(ctx, q, dp.Ref)
		if err != nil {
			if errors.Is(err, scopecatalog.ErrNotFound) {
				return nil, nil, scope.ErrDenied
			}
			return nil, nil, err
		}
		if rec.State != scopecatalog.StateActive {
			return nil, nil, scope.ErrDenied
		}
		stamps = append(stamps, ancestorStamp{Ref: dp.Ref, State: rec.State, Version: rec.Version})
		nodes = append(nodes, scope.AncestorNode{Ref: dp.Ref, PositiveReachable: dp.EdgeMode == scope.InheritPermissions})
	}
	return nodes, stamps, nil
}

func (p *Provider) buildSnapshot(ctx context.Context, principal scope.PrincipalRef, ref scope.ScopeRef, requireCallerID, anonymous bool) (Snapshot, error) {
	if ctx == nil || scope.Validate(ref) != nil || ref.Kind != p.cfg.Kind {
		return Snapshot{}, scope.ErrDenied
	}
	if !anonymous {
		if principal.ID == "" || strings.TrimSpace(principal.ID) != principal.ID || (principal.Kind != "user" && principal.Kind != "service") {
			return Snapshot{}, scope.ErrDenied
		}
		if requireCallerID && p.cfg.Identity != nil {
			actual, tenant, ok := p.cfg.Identity(ctx)
			if !ok || actual != principal || tenant != ref.TenantID {
				return Snapshot{}, scope.ErrDenied
			}
		} else if !requireCallerID && p.cfg.Identity != nil {
			if _, tenant, ok := p.cfg.Identity(ctx); ok && tenant != ref.TenantID {
				return Snapshot{}, scope.ErrDenied
			}
		}
	}
	if b, ok := scope.Current(ctx); ok && b.Ref.TenantID != ref.TenantID {
		return Snapshot{}, scope.ErrDenied
	}

	var snap Snapshot
	cached, snapState, hit := p.readCachedSnapshot(ctx, principal, ref, anonymous)
	if hit {
		return cached, nil
	}
	err := p.withQueryer(ctx, ref.TenantID, func(txCtx context.Context, q Queryer) error {
		catRec, err := p.readCatalogRecord(txCtx, q, ref)
		if err != nil {
			if errors.Is(err, scopecatalog.ErrNotFound) {
				return scope.ErrDenied
			}
			return err
		}
		if catRec.State != scopecatalog.StateActive {
			return scope.ErrDenied
		}

		node, err := p.cfg.LoadNode(txCtx, q, ref, principal)
		if err != nil {
			return err
		}
		if node.Ref != ref || node.State != scopecatalog.StateActive {
			return scope.ErrDenied
		}
		if !node.Visibility.Valid() {
			node.Visibility = VisibilityPrivate
		}

		ancNodes, ancStamps, err := p.collectAncestorsAndVerifyActive(txCtx, q, ref, principal, node.Parents)
		if err != nil {
			return err
		}

		version := catRec.Version
		if node.Version > version {
			version = node.Version
		}
		role := node.MemberRole
		isRobot := false
		tenantRev := node.TenantRevision

		if anonymous {
			if node.Visibility != VisibilityPublic {
				return scope.ErrDenied
			}
			role = p.cfg.PublicReadRole
		} else if isAPIKeyPrincipal(principal) && !p.cfg.DisableServiceRobot {
			// Zero-glue Project Robot / Subtree / Allowlist admission.
			if node.HasActiveRole {
				isRobot = true
			} else if p.verifyKeyScope(txCtx, ref, ancNodes) {
				isRobot = true
				role = p.cfg.RobotRole
			} else {
				return scope.ErrDenied
			}
		} else {
			// Human user or non-apikey service principal.
			if p.cfg.Tenants != nil && tenantRev == 0 {
				if _, err := p.cfg.Tenants.Check(txCtx, principal, ref.TenantID); err != nil {
					return err
				}
				tenantRev = 1
			} else if tenantRev == 0 {
				// Best-effort read of tenant_memberships when caller omitted TenantRevision.
				rev, tErr := p.readTenantRevision(txCtx, q, principal, ref.TenantID)
				if tErr != nil {
					return tErr
				}
				tenantRev = rev
			}
			if !node.HasActiveRole {
				switch node.Visibility {
				case VisibilityInternal, VisibilityPublic:
					role = p.cfg.InternalReadRole
				default:
					// Check if an ancestor with PositiveReachable admits via InheritPermissions
					// when caller delegates authorization to policy.GrantAuthorizer.
					hasInheritParent := false
					for _, anc := range ancNodes {
						if anc.PositiveReachable {
							hasInheritParent = true
							break
						}
					}
					if !hasInheritParent {
						return scope.ErrDenied
					}
				}
			}
		}

		denied := slices.Clone(node.Denied)
		sort.Strings(denied)
		snap = Snapshot{
			Ref:            ref,
			Principal:      principal,
			State:          catRec.State,
			Visibility:     node.Visibility,
			Version:        version,
			TenantRevision: tenantRev,
			Role:           role,
			Denied:         denied,
			Parents:        sortParentLinks(node.Parents),
			Ancestors:      ancStamps,
			IsRobot:        isRobot,
			IsAnonymous:    anonymous,
		}
		return nil
	})
	if err != nil {
		return Snapshot{}, err
	}
	p.storeCachedSnapshot(ctx, principal, ref, anonymous, snapState, snap)
	return snap, nil
}

// Resolve implements scope.ScopeProvider.
func (p *Provider) Resolve(ctx context.Context, principal scope.PrincipalRef, ref scope.ScopeRef) (scope.ScopeBinding, error) {
	snap, err := p.buildSnapshot(ctx, principal, ref, true, false)
	if err != nil {
		return scope.ScopeBinding{}, err
	}
	return scope.ScopeBinding{Ref: ref, Principal: principal, AuthorityRevision: p.sign(snap)}, nil
}

// ResolveAnonymous implements scope.AnonymousScopeProvider for read-only public scopes.
func (p *Provider) ResolveAnonymous(ctx context.Context, ref scope.ScopeRef) (scope.ScopeBinding, error) {
	anon := scope.PrincipalRef{Kind: scope.PrincipalAnonymous, ID: scope.PrincipalAnonymous}
	snap, err := p.buildSnapshot(ctx, anon, ref, false, true)
	if err != nil {
		return scope.ScopeBinding{}, err
	}
	return scope.ScopeBinding{Ref: ref, Principal: anon, AuthorityRevision: p.sign(snap)}, nil
}

// Parents implements scope.HierarchyProvider from trusted snapshots only.
func (p *Provider) Parents(ctx context.Context, b scope.ScopeBinding) ([]scope.ParentLink, error) {
	if p == nil || ctx == nil || scope.Validate(b.Ref) != nil || b.Ref.Kind != p.cfg.Kind {
		return nil, scope.ErrDenied
	}
	if cur, ok := scope.Current(ctx); ok && cur.Ref.TenantID != b.Ref.TenantID {
		return nil, scope.ErrDenied
	}
	if p.cfg.Identity != nil {
		if _, tenant, ok := p.cfg.Identity(ctx); ok && tenant != b.Ref.TenantID {
			return nil, scope.ErrDenied
		}
	}
	cachedLinks, parentCacheKey, hit := p.readCachedParents(ctx, b)
	if hit {
		return cachedLinks, nil
	}
	var links []scope.ParentLink
	err := p.withQueryer(ctx, b.Ref.TenantID, func(txCtx context.Context, q Queryer) error {
		node, err := p.cfg.LoadNode(txCtx, q, b.Ref, b.Principal)
		if err != nil {
			return err
		}
		if node.Ref != b.Ref {
			return scope.ErrDenied
		}
		links = slices.Clone(node.Parents)
		return nil
	})
	if err != nil {
		return nil, err
	}
	p.storeCachedParents(ctx, b, parentCacheKey, links)
	return links, nil
}

// CheckMembership implements scope.MembershipChecker without mutating ctx identity.
func (p *Provider) CheckMembership(ctx context.Context, principal scope.PrincipalRef, ref scope.ScopeRef) (string, error) {
	snap, err := p.buildSnapshot(scope.WithFreshAuthority(ctx), principal, ref, false, false)
	if err != nil {
		return "", err
	}
	return p.sign(snap), nil
}

func defaultAllowAnonymousPermission(permission string) bool {
	lower := strings.ToLower(permission)
	for _, mut := range []string{".write", ".create", ".update", ".delete", ".manage", ".admin", ".push", ".revoke", ".rotate"} {
		if strings.Contains(lower, mut) {
			return false
		}
	}
	return strings.HasSuffix(lower, ".read") || strings.HasSuffix(lower, ".pull") || strings.HasSuffix(lower, ".view") || strings.HasSuffix(lower, ".get") || strings.HasSuffix(lower, ".list")
}

// Authorize implements scope.ScopeProvider.
func (p *Provider) Authorize(ctx context.Context, b scope.ScopeBinding, permission string) error {
	if ctx == nil || permission == "" || scope.Validate(b.Ref) != nil || b.Ref.Kind != p.cfg.Kind {
		return scope.ErrDenied
	}
	current, ok := scope.Current(ctx)
	if !ok || current != b {
		return scope.ErrDenied
	}
	snap, err := p.verify(b)
	if err != nil {
		return err
	}
	if snap.IsAnonymous {
		allowFn := p.cfg.AllowAnonymousPermission
		if allowFn == nil {
			allowFn = defaultAllowAnonymousPermission
		}
		if !allowFn(permission) {
			return scope.ErrDenied
		}
	}
	if uowErr := uow.Check(ctx, false); uowErr != nil {
		if !errors.Is(uowErr, uow.ErrRequired) {
			return uowErr
		}
		latest, err := p.buildSnapshot(ctx, b.Principal, b.Ref, !snap.IsAnonymous, snap.IsAnonymous)
		if err != nil {
			return err
		}
		if p.sign(latest) != b.AuthorityRevision {
			return scope.ErrDenied
		}
		snap = latest
	}
	for _, d := range snap.Denied {
		if d == permission || d == "*" {
			return scope.ErrDenied
		}
	}
	if snap.IsRobot {
		if err := identity.CheckDelegation(ctx, permission); err != nil {
			return err
		}
	}
	if p.cfg.AuthorizeFunc != nil {
		return p.cfg.AuthorizeFunc(ctx, snap, permission)
	}
	if p.cfg.Permissions != nil {
		return p.cfg.Permissions.AuthorizePrincipal(ctx, snap.Ref, snap.Principal, permission)
	}
	return scope.ErrDenied
}
