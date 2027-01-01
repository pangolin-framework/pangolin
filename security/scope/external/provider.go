package external

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"reflect"
	"slices"
	"strings"
	"sync"

	kcache "github.com/pangolin-framework/pangolin/kernel/cache"
	"github.com/pangolin-framework/pangolin/kernel/clock"
	dbport "github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/scopecatalog"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/security/identity"
	"github.com/pangolin-framework/pangolin/security/policy"
	"github.com/pangolin-framework/pangolin/security/scope"
)

// Provider is a Mode C external-authority ScopeProvider with zero mandatory DB
// transaction coupling. It prefetches authority snapshots before UOW transactions,
// HMAC-signs them into ScopeBinding.AuthorityRevision, and serves RoleResolver
// and BatchRuleEvaluator strictly from the verified snapshot inside UOWs.
type Provider struct {
	cfg                  ProviderConfig
	dialect              dbport.Dialect
	signingKey           [32]byte
	forbidFetchInWriteTx bool
	flights              *flightGroup
	clk                  clock.Clock
	cache                kcache.Store
	restrictions         policy.RestrictionChecker

	mu       sync.RWMutex
	registry *scope.Registry
}

var (
	_ scope.ScopeProvider          = (*Provider)(nil)
	_ scope.HierarchyProvider      = (*Provider)(nil)
	_ scope.MembershipChecker      = (*Provider)(nil)
	_ scope.AnonymousScopeProvider = (*Provider)(nil)
	_ policy.RoleResolver          = (*Provider)(nil)
	_ policy.BatchRuleEvaluator    = (*Provider)(nil)
)

func missingRestrictions(checker policy.RestrictionChecker) bool {
	v := reflect.ValueOf(checker)
	switch v.Kind() {
	case reflect.Invalid:
		return true
	case reflect.Pointer, reflect.Map, reflect.Slice, reflect.Chan, reflect.Func:
		return v.IsNil()
	}
	return false
}

// NewProvider validates cfg and constructs a Mode C external-authority Provider.
func NewProvider(cfg ProviderConfig) (*Provider, error) {
	kind := strings.TrimSpace(cfg.Kind)
	if kind == "" || kind == "*" || kind != cfg.Kind || kind == "tenant" {
		return nil, scope.ErrInvalid
	}
	if cfg.FetchAuthority == nil {
		return nil, fmt.Errorf("%w: FetchAuthority is required", scope.ErrInvalid)
	}
	if cfg.CatalogPolicy == CatalogRequireActive && cfg.CatalogDB == nil {
		return nil, fmt.Errorf("%w: CatalogDB is required for CatalogRequireActive", scope.ErrInvalid)
	}
	if cfg.CustomAuthorizeEscapeHatch != nil && strings.TrimSpace(cfg.CustomAuthorizeReason) == "" {
		return nil, fmt.Errorf("%w: CustomAuthorizeReason is required when CustomAuthorizeEscapeHatch is set", scope.ErrInvalid)
	}
	if cfg.CustomAuthorizeEscapeHatch == nil && strings.TrimSpace(cfg.CustomAuthorizeReason) != "" {
		return nil, fmt.Errorf("%w: CustomAuthorizeReason set without CustomAuthorizeEscapeHatch", scope.ErrInvalid)
	}
	restrictions := cfg.Restrictions
	if restrictions == nil && cfg.Permissions != nil {
		if rc, ok := cfg.Permissions.(policy.RestrictionChecker); ok {
			restrictions = rc
		}
	}
	if cfg.CustomAuthorizeEscapeHatch != nil {
		if missingRestrictions(restrictions) {
			return nil, fmt.Errorf("%w: CustomAuthorizeEscapeHatch requires a RestrictionChecker", scope.ErrInvalid)
		}
		slog.Warn("external scope provider using CustomAuthorizeEscapeHatch",
			"scope_kind", kind,
			"reason", strings.TrimSpace(cfg.CustomAuthorizeReason),
		)
	}
	if cfg.RequestFreshnessWindow <= 0 {
		cfg.RequestFreshnessWindow = DefaultRequestFreshnessWindow
	}
	if cfg.SnapshotTTL <= 0 {
		cfg.SnapshotTTL = DefaultSnapshotTTL
	}
	if cfg.FetchTimeout <= 0 {
		cfg.FetchTimeout = DefaultFetchTimeout
	}
	forbidWriteTx := true
	if cfg.ForbidFetchInWriteTx != nil {
		forbidWriteTx = *cfg.ForbidFetchInWriteTx
	}
	key := cfg.SigningKey
	if key == ([32]byte{}) {
		if _, err := rand.Read(key[:]); err != nil {
			return nil, err
		}
	}
	cfg.Parents = slices.Clone(cfg.Parents)
	return &Provider{
		cfg:                  cfg,
		dialect:              cfg.Dialect.Effective(),
		signingKey:           key,
		forbidFetchInWriteTx: forbidWriteTx,
		flights:              newFlightGroup(),
		clk:                  clock.Effective(cfg.Clock),
		cache:                kcache.Effective(cfg.Cache),
		restrictions:         restrictions,
	}, nil
}

// SetRegistry binds the sealed *scope.Registry for registry-aware helpers.
func (p *Provider) SetRegistry(reg *scope.Registry) {
	p.mu.Lock()
	p.registry = reg
	p.mu.Unlock()
}

// RegisterWithBuilder registers p with its declared parent edges on rb.
func (p *Provider) RegisterWithBuilder(rb *scope.RegistryBuilder) error {
	if p == nil || rb == nil {
		return scope.ErrInvalid
	}
	return rb.RegisterKind(scope.KindRegistration{
		Kind:                 p.cfg.Kind,
		Provider:             p,
		Parents:              slices.Clone(p.cfg.Parents),
		AllowMultipleParents: p.cfg.AllowMultipleParents,
		ParallelConflict:     p.cfg.ParallelConflict,
	})
}

func (p *Provider) Kinds() []string { return []string{p.cfg.Kind} }

func extMemoKey(ref scope.ScopeRef, principal scope.PrincipalRef, anon bool) (kcache.Key, error) {
	mode := "u"
	if anon {
		mode = "a"
	}
	return kcache.NewKey("extscope", ref.TenantID, "memo", ref.Kind, ref.ID, mode, principal.Kind, principal.ID)
}

func extCacheKey(ref scope.ScopeRef, principal scope.PrincipalRef, anon bool) (kcache.Key, error) {
	mode := "u"
	if anon {
		mode = "a"
	}
	return kcache.NewKey("extscope", ref.TenantID, "snap", ref.Kind, ref.ID, mode, principal.Kind, principal.ID)
}

func (p *Provider) checkCatalog(ctx context.Context, ref scope.ScopeRef) error {
	if p.cfg.CatalogPolicy != CatalogRequireActive {
		return nil
	}
	rec, err := scopecatalog.GetStateVersionWithDB(ctx, p.cfg.CatalogDB, p.dialect, ref)
	if err != nil {
		if errors.Is(err, scopecatalog.ErrNotFound) {
			return scope.ErrDenied
		}
		return errors.Join(scope.ErrAuthorityUnavailable, err)
	}
	if rec.State != scopecatalog.StateActive {
		return scope.ErrDenied
	}
	return nil
}

func (p *Provider) normalizeSnapshot(ref scope.ScopeRef, principal scope.PrincipalRef, raw ExternalSnapshot, anon bool) (signedSnapshot, error) {
	if raw.Ref != ref {
		return signedSnapshot{}, scope.ErrDenied
	}
	state := strings.ToLower(strings.TrimSpace(raw.State))
	if state == "" {
		state = scopecatalog.StateActive
	}
	if state != scopecatalog.StateActive {
		return signedSnapshot{}, scope.ErrDenied
	}
	vis := strings.ToLower(strings.TrimSpace(raw.Visibility))
	if vis == "" {
		vis = "private"
	}
	if anon && vis != "public" {
		return signedSnapshot{}, scope.ErrDenied
	}
	for _, pl := range raw.Parents {
		if err := scope.Validate(pl.Ref); err != nil {
			return signedSnapshot{}, err
		}
		if pl.Ref.TenantID != ref.TenantID || pl.Ref == ref {
			return signedSnapshot{}, scope.ErrDenied
		}
	}
	now := p.clk.Now().UTC()
	fetched := raw.FetchedAt.UTC()
	if fetched.IsZero() {
		fetched = now
	}
	return signedSnapshot{
		Ref:             ref,
		Principal:       principal,
		State:           state,
		Visibility:      vis,
		Roles:           normalizeRoles(raw.Roles),
		Decisions:       maps.Clone(raw.Decisions),
		ExternalVersion: raw.ExternalVersion,
		Parents:         slices.Clone(raw.Parents),
		Metadata:        maps.Clone(raw.Metadata),
		FetchedAtUnix:   fetched.UnixNano(),
		ExpiresAtUnix:   now.Add(p.cfg.SnapshotTTL).UnixNano(),
		Anon:            anon,
	}, nil
}

func (p *Provider) readL1Window(ctx context.Context, ref scope.ScopeRef, principal scope.PrincipalRef, anon bool, enforceWindow bool) (signedSnapshot, bool) {
	mk, err := extMemoKey(ref, principal, anon)
	if err != nil {
		return signedSnapshot{}, false
	}
	snap, ok := kcache.MemoGet[signedSnapshot](ctx, mk)
	if !ok || snap.Ref != ref || snap.Principal != principal || snap.Anon != anon {
		return signedSnapshot{}, false
	}
	now := p.clk.Now().UTC()
	if !now.Before(snap.expiresAt()) {
		return signedSnapshot{}, false
	}
	if enforceWindow && now.Sub(snap.fetchedAt()) >= p.cfg.RequestFreshnessWindow {
		return signedSnapshot{}, false
	}
	return snap, true
}

func (p *Provider) storeL1(ctx context.Context, snap signedSnapshot) {
	if mk, err := extMemoKey(snap.Ref, snap.Principal, snap.Anon); err == nil {
		kcache.MemoSet(ctx, mk, snap)
	}
}

func (p *Provider) acquireSnapshot(ctx context.Context, ref scope.ScopeRef, principal scope.PrincipalRef, anon bool, bypassAll bool) (signedSnapshot, error) {
	liveReq := scope.RequiresLiveAuthority(ctx)
	freshReq := scope.RequiresFreshAuthority(ctx)

	if !bypassAll {
		if liveReq {
			if p.cfg.FreshnessPolicy == FreshnessWithinWindow {
				if snap, ok := p.readL1Window(ctx, ref, principal, anon, true); ok {
					return snap, nil
				}
			}
		} else {
			if snap, ok := p.readL1Window(ctx, ref, principal, anon, false); ok {
				return snap, nil
			}
		}
	}

	// L2 short-TTL distributed cache (strict MaxStale = 0; skipped on live/fresh/bypass).
	useL2 := !bypassAll && !liveReq && !freshReq && p.cfg.CacheTTL > 0 && kcache.BackendOf(p.cache) != "nop"
	var l2Key kcache.Key
	if useL2 {
		if k, err := extCacheKey(ref, principal, anon); err == nil {
			l2Key = k
			if raw, hit, gerr := p.cache.Get(ctx, l2Key); gerr == nil && hit {
				var cached signedSnapshot
				if json.Unmarshal(raw, &cached) == nil && cached.Ref == ref && cached.Principal == principal && cached.Anon == anon && p.clk.Now().UTC().Before(cached.expiresAt()) {
					// Only live fetches may populate the request memo used by admission.
					return cached, nil
				}
			}
		} else {
			useL2 = false
		}
	}

	if p.forbidFetchInWriteTx && uow.InWriteTransaction(ctx) {
		slog.ErrorContext(ctx, "blocked synchronous external authority fetch inside active write UOW",
			"scope_kind", ref.Kind,
			"scope_id", ref.ID,
			"tenant_id", ref.TenantID,
		)
		return signedSnapshot{}, scope.ErrAuthorityUnavailable
	}

	if err := p.checkCatalog(ctx, ref); err != nil {
		return signedSnapshot{}, err
	}

	flightKey := fmt.Sprintf("%s\x00%s\x00%s\x00%s\x00%s\x00%t", ref.TenantID, ref.Kind, ref.ID, principal.Kind, principal.ID, anon)
	snap, err := p.flights.do(ctx, flightKey, p.cfg.FetchTimeout, func(fctx context.Context) (signedSnapshot, error) {
		var (
			raw  ExternalSnapshot
			ferr error
		)
		if anon {
			raw, ferr = p.cfg.FetchAnonymous(fctx, ref)
		} else {
			raw, ferr = p.cfg.FetchAuthority(fctx, principal, ref)
		}
		if ferr != nil {
			return signedSnapshot{}, ClassifyUpstreamError(0, ferr)
		}
		return p.normalizeSnapshot(ref, principal, raw, anon)
	})
	if err != nil {
		return signedSnapshot{}, err
	}

	p.storeL1(ctx, snap)
	if useL2 {
		if encoded, merr := json.Marshal(snap); merr == nil {
			if serr := p.cache.Set(ctx, l2Key, encoded, p.cfg.CacheTTL); serr != nil {
				slog.WarnContext(ctx, "external scope cache write skipped", "scope_kind", ref.Kind, "error", serr)
			}
		}
	}
	return snap, nil
}

func (p *Provider) checkCallerTenant(ctx context.Context, principal scope.PrincipalRef, ref scope.ScopeRef, requirePrincipalMatch bool) error {
	if ctx == nil || scope.Validate(ref) != nil || ref.Kind != p.cfg.Kind {
		return scope.ErrDenied
	}
	if b, ok := scope.Current(ctx); ok && b.Ref.TenantID != ref.TenantID {
		return scope.ErrDenied
	}
	if p.cfg.Identity != nil {
		actual, tenant, ok := p.cfg.Identity(ctx)
		if requirePrincipalMatch {
			if !ok || actual != principal || tenant != ref.TenantID {
				return scope.ErrDenied
			}
		} else if ok && tenant != ref.TenantID {
			return scope.ErrDenied
		}
	}
	return nil
}

func validPrincipal(p scope.PrincipalRef) bool {
	return p.ID != "" && strings.TrimSpace(p.ID) == p.ID && (p.Kind == "user" || p.Kind == "service")
}

// Resolve implements scope.ScopeProvider.
func (p *Provider) Resolve(ctx context.Context, principal scope.PrincipalRef, ref scope.ScopeRef) (scope.ScopeBinding, error) {
	if !validPrincipal(principal) {
		return scope.ScopeBinding{}, scope.ErrDenied
	}
	if err := p.checkCallerTenant(ctx, principal, ref, true); err != nil {
		return scope.ScopeBinding{}, err
	}
	snap, err := p.acquireSnapshot(ctx, ref, principal, false, false)
	if err != nil {
		return scope.ScopeBinding{}, err
	}
	rev, err := signSnapshot(p.signingKey, snap)
	if err != nil {
		return scope.ScopeBinding{}, err
	}
	return scope.ScopeBinding{Ref: ref, Principal: principal, AuthorityRevision: rev}, nil
}

// ResolveAnonymous implements scope.AnonymousScopeProvider for read-only public scopes.
func (p *Provider) ResolveAnonymous(ctx context.Context, ref scope.ScopeRef) (scope.ScopeBinding, error) {
	if p.cfg.FetchAnonymous == nil {
		return scope.ScopeBinding{}, scope.ErrDenied
	}
	if err := p.checkCallerTenant(ctx, scope.PrincipalRef{}, ref, false); err != nil {
		return scope.ScopeBinding{}, err
	}
	anon := scope.PrincipalRef{Kind: scope.PrincipalAnonymous, ID: scope.PrincipalAnonymous}
	snap, err := p.acquireSnapshot(ctx, ref, anon, true, false)
	if err != nil {
		return scope.ScopeBinding{}, err
	}
	rev, err := signSnapshot(p.signingKey, snap)
	if err != nil {
		return scope.ScopeBinding{}, err
	}
	return scope.ScopeBinding{Ref: ref, Principal: anon, AuthorityRevision: rev}, nil
}

// CheckMembership implements scope.MembershipChecker without mutating ctx identity.
func (p *Provider) CheckMembership(ctx context.Context, principal scope.PrincipalRef, ref scope.ScopeRef) (string, error) {
	if !validPrincipal(principal) {
		return "", scope.ErrDenied
	}
	if err := p.checkCallerTenant(ctx, principal, ref, false); err != nil {
		return "", err
	}
	snap, err := p.acquireSnapshot(ctx, ref, principal, false, true)
	if err != nil {
		return "", err
	}
	return signSnapshot(p.signingKey, snap)
}

// Parents implements scope.HierarchyProvider strictly from verified snapshots.
func (p *Provider) Parents(ctx context.Context, b scope.ScopeBinding) ([]scope.ParentLink, error) {
	if err := p.checkCallerTenant(ctx, b.Principal, b.Ref, false); err != nil {
		return nil, err
	}
	if snap, err := verifyBinding(p.signingKey, p.clk, b); err == nil {
		return slices.Clone(snap.Parents), nil
	}
	snap, err := p.acquireSnapshot(ctx, b.Ref, b.Principal, b.Principal.Kind == scope.PrincipalAnonymous, false)
	if err != nil {
		return nil, err
	}
	return slices.Clone(snap.Parents), nil
}

func (p *Provider) snapshotForEval(ctx context.Context, target scope.ScopeRef, principal scope.PrincipalRef) (signedSnapshot, error) {
	// A shared authorizer invokes every dynamic provider for every kind.
	if ctx != nil && scope.Validate(target) == nil && target.Kind != p.cfg.Kind {
		return signedSnapshot{}, nil
	}
	if err := p.checkCallerTenant(ctx, principal, target, false); err != nil {
		return signedSnapshot{}, err
	}
	if b, ok := scope.Current(ctx); ok && b.Ref == target && b.Principal == principal {
		if snap, err := verifyBinding(p.signingKey, p.clk, b); err == nil {
			return snap, nil
		}
	}
	return p.acquireSnapshot(ctx, target, principal, principal.Kind == scope.PrincipalAnonymous, false)
}

// ResolveRoles implements policy.RoleResolver strictly from the verified snapshot inside UOWs.
func (p *Provider) ResolveRoles(ctx context.Context, target scope.ScopeRef, principal scope.PrincipalRef) ([]string, error) {
	snap, err := p.snapshotForEval(ctx, target, principal)
	if err != nil {
		return nil, err
	}
	return slices.Clone(snap.Roles), nil
}

// Evaluate implements policy.RuleEvaluator strictly from the verified snapshot inside UOWs.
func (p *Provider) Evaluate(ctx context.Context, target scope.ScopeRef, principal scope.PrincipalRef, permission string) (policy.Decision, error) {
	snap, err := p.snapshotForEval(ctx, target, principal)
	if err != nil {
		return policy.Abstain, err
	}
	return snap.Decisions[permission], nil
}

// EvaluateBatch implements policy.BatchRuleEvaluator strictly from the verified snapshot inside UOWs.
func (p *Provider) EvaluateBatch(ctx context.Context, target scope.ScopeRef, principal scope.PrincipalRef, permissions []string) (map[string]policy.Decision, error) {
	snap, err := p.snapshotForEval(ctx, target, principal)
	if err != nil {
		return nil, err
	}
	out := make(map[string]policy.Decision, len(permissions))
	for _, perm := range permissions {
		if d, ok := snap.Decisions[perm]; ok {
			out[perm] = d
		}
	}
	return out, nil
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
	snap, err := verifyBinding(p.signingKey, p.clk, b)
	if err != nil {
		return err
	}
	if snap.Decisions[permission] == policy.Deny {
		return scope.ErrDenied
	}
	if snap.Anon {
		allowFn := p.cfg.AllowAnonymousPerm
		if allowFn == nil {
			allowFn = defaultAllowAnonymousPerm
		}
		if !allowFn(permission) {
			return scope.ErrDenied
		}
		if p.cfg.CustomAuthorizeEscapeHatch == nil {
			return nil
		}
	}
	if err := identity.CheckDelegation(ctx, permission); err != nil {
		return err
	}
	if p.cfg.CustomAuthorizeEscapeHatch != nil {
		if err := p.restrictions.CheckRestrictions(ctx, snap.Ref, snap.Principal, permission); err != nil {
			return err
		}
		return p.cfg.CustomAuthorizeEscapeHatch(ctx, snap.toExternal(), permission)
	}
	if p.cfg.Permissions != nil {
		return p.cfg.Permissions.AuthorizePrincipal(ctx, snap.Ref, snap.Principal, permission)
	}
	return scope.ErrDenied
}
