package scope

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"sync"
)

const (
	// MaxScopeDepth bounds the longest parent-child chain (excluding target).
	MaxScopeDepth = 8
	// MaxTotalAncestors bounds the total ancestor nodes expanded for one binding.
	MaxTotalAncestors = 32
	// PrincipalAnonymous is both Kind and ID for opt-in public anonymous read principals.
	PrincipalAnonymous = "anonymous"
)

var (
	// ErrAmbiguousPrecedence fails closed when two parallel parent edges or links
	// share the exact same effective priority.
	ErrAmbiguousPrecedence = errors.New("SCOPE_AMBIGUOUS_PRECEDENCE")
	// ErrScopeCycle fails closed when a static registration graph or live instance
	// ancestry contains a cycle.
	ErrScopeCycle = errors.New("SCOPE_CYCLE")
	// ErrInUse prevents deleting a scope that still owns children, rows, or pending work.
	ErrInUse = errors.New("SCOPE_IN_USE")
)

// InheritanceMode controls whether parent roles/allows cascade to children.
// Data rows themselves ALWAYS remain exact-owner isolated regardless of mode.
type InheritanceMode uint8

const (
	// GovernanceOnly propagates restrictions, explicit denies, and settings/quota
	// ceilings without cascading parent roles or positive Allows.
	GovernanceOnly InheritanceMode = iota
	// InheritPermissions propagates restrictions, settings/quota ceilings, direct
	// user grants, and inheritable roles when AllowsScopeKind permits the child kind.
	InheritPermissions
)

// ParallelConflictMode resolves Allow vs Deny conflicts across multiple parallel parents.
type ParallelConflictMode uint8

const (
	// ParallelDenyWins (default, fail-closed) denies if any active parallel parent
	// branch explicitly denies the permission.
	ParallelDenyWins ParallelConflictMode = iota
	// ParallelPrecedenceOverride evaluates parallel parents strictly by Kahn
	// topological priority order; higher-priority Allow/Deny overrides lower-priority
	// non-HardRestriction branches, while HardRestriction denies, target denies, and
	// credential ceilings remain unbreakable.
	ParallelPrecedenceOverride
)

// ParentEdge declares one allowed parent scope kind relationship.
type ParentEdge struct {
	ParentKind      string
	Mode            InheritanceMode
	Priority        int
	HardRestriction bool
	Optional        bool
}

// KindRegistration declares a custom or built-in scope kind and its parent edges.
type KindRegistration struct {
	Kind                 string
	Provider             ScopeProvider
	Parents              []ParentEdge
	AllowMultipleParents bool
	ParallelConflict     ParallelConflictMode
}

// ParentLink represents a verified live parent edge returned by HierarchyProvider.
type ParentLink struct {
	Ref              ScopeRef
	EdgeMode         InheritanceMode
	InstancePriority int
}

// AncestorNode is one deduplicated ancestor in Kahn topological priority order.
type AncestorNode struct {
	Ref               ScopeRef
	PositiveReachable bool
	HardRestriction   bool
}

// HierarchyProvider extends ScopeProvider with trusted live parent edges.
// Implementations must derive parents solely from verified authority snapshots,
// never from unverified HTTP headers, queries, or request bodies.
type HierarchyProvider interface {
	ScopeProvider
	Parents(ctx context.Context, b ScopeBinding) ([]ParentLink, error)
}

// Ancestry exposes Kahn-linearized multi-hop/parallel ancestors and conflict mode.
type Ancestry interface {
	Ancestors(ctx context.Context, b ScopeBinding) ([]AncestorNode, error)
	ParallelConflict(kind string) ParallelConflictMode
}

// AnonymousScopeProvider opts a scope kind into read-only public anonymous admission.
type AnonymousScopeProvider interface {
	ScopeProvider
	ResolveAnonymous(ctx context.Context, ref ScopeRef) (ScopeBinding, error)
}

// UseChecker guards deletion of a scope that is still referenced by downstream data.
type UseChecker interface {
	CheckScopeInUse(ctx context.Context, ref ScopeRef) error
}

// UseCheckerRegistry coordinates deletion-protection checks across modules in
// deterministic sorted order.
type UseCheckerRegistry struct {
	mu       sync.RWMutex
	checkers map[string]UseChecker
}

// NewUseCheckerRegistry creates an empty thread-safe UseCheckerRegistry.
func NewUseCheckerRegistry() *UseCheckerRegistry {
	return &UseCheckerRegistry{checkers: map[string]UseChecker{}}
}

// Register adds a named UseChecker; empty names, nil checkers, and duplicates fail.
func (r *UseCheckerRegistry) Register(name string, checker UseChecker) error {
	if r == nil || strings.TrimSpace(name) == "" || checker == nil {
		return ErrInvalid
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, exists := r.checkers[name]; exists {
		return fmt.Errorf("%w: duplicate use checker %s", ErrInvalid, name)
	}
	r.checkers[name] = checker
	return nil
}

// CheckAll runs every registered UseChecker against ref in sorted name order.
func (r *UseCheckerRegistry) CheckAll(ctx context.Context, ref ScopeRef) error {
	if r == nil || ctx == nil || Validate(ref) != nil {
		return ErrInvalid
	}
	r.mu.RLock()
	names := make([]string, 0, len(r.checkers))
	for name := range r.checkers {
		names = append(names, name)
	}
	sort.Strings(names)
	checkers := make([]UseChecker, len(names))
	for i, name := range names {
		checkers[i] = r.checkers[name]
	}
	r.mu.RUnlock()
	for _, ch := range checkers {
		if err := ch.CheckScopeInUse(ctx, ref); err != nil {
			return err
		}
	}
	return nil
}

// RegistryBuilder composes ScopeProviders contributed by multiple modules before
// validating the static hierarchy DAG and sealing an immutable *Registry.
type RegistryBuilder struct {
	identity      IdentityReader
	providers     map[string]ScopeProvider
	registrations map[string]KindRegistration
}

// NewRegistryBuilder starts a multi-module scope registry builder.
func NewRegistryBuilder(identity IdentityReader) (*RegistryBuilder, error) {
	if identity == nil {
		return nil, ErrInvalid
	}
	return &RegistryBuilder{
		identity:      identity,
		providers:     map[string]ScopeProvider{},
		registrations: map[string]KindRegistration{},
	}, nil
}

func validKind(kind string) bool {
	return kind != "" && kind != "*" && strings.TrimSpace(kind) == kind
}

// Register adds plain ScopeProviders for all kinds returned by p.Kinds().
func (b *RegistryBuilder) Register(providers ...ScopeProvider) error {
	if b == nil {
		return ErrInvalid
	}
	for _, p := range providers {
		if p == nil || len(p.Kinds()) == 0 {
			return ErrInvalid
		}
		for _, kind := range p.Kinds() {
			if !validKind(kind) {
				return ErrInvalid
			}
			if _, ok := b.providers[kind]; ok {
				return fmt.Errorf("duplicate scope kind %s", kind)
			}
			b.providers[kind] = p
		}
	}
	return nil
}

// RegisterKind adds a single scope kind with explicit parent DAG metadata,
// inheritance mode, and parallel conflict rules.
func (b *RegistryBuilder) RegisterKind(reg KindRegistration) error {
	if b == nil || !validKind(reg.Kind) || reg.Provider == nil {
		return ErrInvalid
	}
	if !slices.Contains(reg.Provider.Kinds(), reg.Kind) {
		return fmt.Errorf("%w: provider does not declare kind %s", ErrInvalid, reg.Kind)
	}
	if _, ok := b.providers[reg.Kind]; ok {
		return fmt.Errorf("duplicate scope kind %s", reg.Kind)
	}
	seenParents := map[string]bool{}
	seenPrios := map[int]string{}
	for _, edge := range reg.Parents {
		if !validKind(edge.ParentKind) || edge.ParentKind == reg.Kind {
			return fmt.Errorf("%w: invalid parent edge %s -> %s", ErrScopeCycle, reg.Kind, edge.ParentKind)
		}
		if seenParents[edge.ParentKind] {
			return fmt.Errorf("%w: duplicate parent kind %s on %s", ErrInvalid, edge.ParentKind, reg.Kind)
		}
		seenParents[edge.ParentKind] = true
		if reg.AllowMultipleParents && len(reg.Parents) >= 2 {
			if other, dup := seenPrios[edge.Priority]; dup {
				return fmt.Errorf("%w: %s has equal priority %d for parallel parents %s and %s",
					ErrAmbiguousPrecedence, reg.Kind, edge.Priority, other, edge.ParentKind)
			}
			seenPrios[edge.Priority] = edge.ParentKind
		}
	}
	cp := reg
	cp.Parents = slices.Clone(reg.Parents)
	b.providers[reg.Kind] = reg.Provider
	b.registrations[reg.Kind] = cp
	return nil
}

// Build validates required parent existence, acyclicity, and MaxScopeDepth, then
// returns a sealed immutable *Registry.
func (b *RegistryBuilder) Build() (*Registry, error) {
	if b == nil || b.identity == nil {
		return nil, ErrInvalid
	}
	// Check required parents exist.
	for _, reg := range b.registrations {
		for _, edge := range reg.Parents {
			if !edge.Optional && b.providers[edge.ParentKind] == nil {
				return nil, fmt.Errorf("%w: %s requires parent kind %s", ErrKindUnsupported, reg.Kind, edge.ParentKind)
			}
		}
	}
	// Cycle detection and longest-path depth check across registered edges.
	const (
		unvisited = 0
		visiting  = 1
		visited   = 2
	)
	state := map[string]int{}
	depth := map[string]int{}
	var dfs func(kind string) (int, error)
	dfs = func(kind string) (int, error) {
		switch state[kind] {
		case visiting:
			return 0, fmt.Errorf("%w: cycle involving %s", ErrScopeCycle, kind)
		case visited:
			return depth[kind], nil
		}
		state[kind] = visiting
		maxD := 0
		if reg, ok := b.registrations[kind]; ok {
			for _, edge := range reg.Parents {
				if b.providers[edge.ParentKind] == nil {
					continue
				}
				pd, err := dfs(edge.ParentKind)
				if err != nil {
					return 0, err
				}
				if pd+1 > maxD {
					maxD = pd + 1
				}
			}
		}
		if maxD > MaxScopeDepth {
			return 0, fmt.Errorf("%w: scope hierarchy depth %d exceeds max %d at %s", ErrInvalid, maxD, MaxScopeDepth, kind)
		}
		state[kind] = visited
		depth[kind] = maxD
		return maxD, nil
	}
	kinds := make([]string, 0, len(b.providers))
	for k := range b.providers {
		kinds = append(kinds, k)
	}
	sort.Strings(kinds)
	for _, k := range kinds {
		if _, err := dfs(k); err != nil {
			return nil, err
		}
	}
	providers := make(map[string]ScopeProvider, len(b.providers))
	for k, p := range b.providers {
		providers[k] = p
	}
	regs := make(map[string]KindRegistration, len(b.registrations))
	for k, reg := range b.registrations {
		cp := reg
		cp.Parents = slices.Clone(reg.Parents)
		regs[k] = cp
	}
	return &Registry{
		identity:      b.identity,
		providers:     providers,
		registrations: regs,
	}, nil
}

// IsRegisteredKind reports whether kind is bound in the sealed registry.
func (r *Registry) IsRegisteredKind(kind string) bool {
	if r == nil {
		return false
	}
	return r.providers[kind] != nil
}

// KindRegistration returns a detached copy of the registration metadata for kind.
func (r *Registry) KindRegistration(kind string) (KindRegistration, bool) {
	if r == nil {
		return KindRegistration{}, false
	}
	reg, ok := r.registrations[kind]
	if !ok {
		return KindRegistration{}, false
	}
	reg.Parents = slices.Clone(reg.Parents)
	return reg, true
}

// ParallelConflict returns the configured parallel conflict policy for kind
// (defaulting to ParallelDenyWins).
func (r *Registry) ParallelConflict(kind string) ParallelConflictMode {
	if r == nil {
		return ParallelDenyWins
	}
	if reg, ok := r.registrations[kind]; ok {
		return reg.ParallelConflict
	}
	return ParallelDenyWins
}

type ancestorMeta struct {
	ref               ScopeRef
	parents           []ScopeRef
	inDegree          int
	minDepth          int
	bestPriority      int
	positiveReachable bool
	hardRestriction   bool
}

// Ancestors expands b.Ref's live ancestor DAG and returns it in deterministic
// Kahn topological priority order (every child branch precedes all of its own
// ancestors; parallel branches sort by effective priority DESC, minDepth ASC).
func (r *Registry) Ancestors(ctx context.Context, b ScopeBinding) ([]AncestorNode, error) {
	if r == nil || ctx == nil {
		return nil, ErrInvalid
	}
	if err := Validate(b.Ref); err != nil {
		return nil, err
	}
	if r.providers[b.Ref.Kind] == nil {
		return nil, fmt.Errorf("%w: %s", ErrKindUnsupported, b.Ref.Kind)
	}
	if b.Ref.Kind == "tenant" {
		return nil, nil
	}

	nodes := map[ScopeRef]*ancestorMeta{
		b.Ref: {
			ref:               b.Ref,
			minDepth:          0,
			bestPriority:      0,
			positiveReachable: true,
			hardRestriction:   false,
		},
	}
	queue := []ScopeRef{b.Ref}
	expanded := map[ScopeRef]bool{}

	for len(queue) > 0 {
		curRef := queue[0]
		queue = queue[1:]
		if expanded[curRef] {
			continue
		}
		expanded[curRef] = true
		curMeta := nodes[curRef]
		if curRef.Kind == "tenant" {
			continue
		}
		prov := r.providers[curRef.Kind]
		hp, ok := prov.(HierarchyProvider)
		if !ok {
			continue
		}
		links, err := hp.Parents(ctx, ScopeBinding{
			Ref:               curRef,
			Principal:         b.Principal,
			AuthorityRevision: b.AuthorityRevision,
		})
		if err != nil {
			return nil, err
		}
		if len(links) == 0 {
			continue
		}
		reg, hasReg := r.registrations[curRef.Kind]
		if hasReg && !reg.AllowMultipleParents && len(links) > 1 {
			return nil, fmt.Errorf("%w: %s does not allow multiple parents (%d)", ErrInvalid, curRef.Kind, len(links))
		}
		edgeByKind := map[string]ParentEdge{}
		if hasReg {
			for _, e := range reg.Parents {
				edgeByKind[e.ParentKind] = e
			}
		}
		seenEffPrio := map[int]ScopeRef{}
		seenParent := map[ScopeRef]bool{}
		for _, link := range links {
			if err := Validate(link.Ref); err != nil {
				return nil, err
			}
			if link.Ref.TenantID != b.Ref.TenantID {
				return nil, ErrDenied
			}
			if link.Ref == curRef {
				return nil, fmt.Errorf("%w: self-loop on %s/%s", ErrScopeCycle, curRef.Kind, curRef.ID)
			}
			if r.providers[link.Ref.Kind] == nil {
				return nil, fmt.Errorf("%w: parent kind %s", ErrKindUnsupported, link.Ref.Kind)
			}
			if seenParent[link.Ref] {
				continue
			}
			seenParent[link.Ref] = true

			var edge ParentEdge
			edgeMode := link.EdgeMode
			if hasReg && len(reg.Parents) > 0 {
				var allowed bool
				edge, allowed = edgeByKind[link.Ref.Kind]
				if !allowed {
					return nil, fmt.Errorf("%w: undeclared parent kind %s for %s", ErrDenied, link.Ref.Kind, curRef.Kind)
				}
				// Edge declaration controls governance vs inherit when stricter.
				if edge.Mode == GovernanceOnly {
					edgeMode = GovernanceOnly
				}
			}
			effPrio := edge.Priority
			if link.InstancePriority != 0 {
				effPrio = link.InstancePriority
			}
			if len(links) > 1 {
				if prev, dup := seenEffPrio[effPrio]; dup {
					return nil, fmt.Errorf("%w: %s/%s has tied priority %d for %s/%s and %s/%s",
						ErrAmbiguousPrecedence, curRef.Kind, curRef.ID, effPrio, prev.Kind, prev.ID, link.Ref.Kind, link.Ref.ID)
				}
				seenEffPrio[effPrio] = link.Ref
			}

			hopDepth := curMeta.minDepth + 1
			if hopDepth > MaxScopeDepth {
				return nil, fmt.Errorf("%w: live scope depth exceeds max %d", ErrInvalid, MaxScopeDepth)
			}
			posReach := curMeta.positiveReachable && edgeMode == InheritPermissions
			hardRestr := curMeta.hardRestriction || edge.HardRestriction

			pm, exists := nodes[link.Ref]
			if !exists {
				if len(nodes)-1 >= MaxTotalAncestors {
					return nil, fmt.Errorf("%w: ancestor count exceeds max %d", ErrInvalid, MaxTotalAncestors)
				}
				pm = &ancestorMeta{
					ref:               link.Ref,
					minDepth:          hopDepth,
					bestPriority:      effPrio,
					positiveReachable: posReach,
					hardRestriction:   hardRestr,
				}
				nodes[link.Ref] = pm
				queue = append(queue, link.Ref)
			} else {
				if hopDepth < pm.minDepth {
					pm.minDepth = hopDepth
				}
				if effPrio > pm.bestPriority {
					pm.bestPriority = effPrio
				}
				pm.positiveReachable = pm.positiveReachable || posReach
				pm.hardRestriction = pm.hardRestriction || hardRestr
			}
			curMeta.parents = append(curMeta.parents, link.Ref)
			pm.inDegree++
		}
	}

	totalAncestors := len(nodes) - 1
	ready := make([]*ancestorMeta, 0, totalAncestors)
	root := nodes[b.Ref]
	for _, pref := range root.parents {
		pm := nodes[pref]
		pm.inDegree--
		if pm.inDegree == 0 {
			ready = append(ready, pm)
		}
	}

	out := make([]AncestorNode, 0, totalAncestors+1)
	seenOut := map[ScopeRef]bool{}
	for len(ready) > 0 {
		// Pick highest priority DESC, then shallowest minDepth ASC, then deterministic Kind/ID.
		bestIdx := 0
		for i := 1; i < len(ready); i++ {
			a, c := ready[i], ready[bestIdx]
			if a.bestPriority != c.bestPriority {
				if a.bestPriority > c.bestPriority {
					bestIdx = i
				}
				continue
			}
			if a.minDepth != c.minDepth {
				if a.minDepth < c.minDepth {
					bestIdx = i
				}
				continue
			}
			if a.ref.Kind != c.ref.Kind {
				if a.ref.Kind < c.ref.Kind {
					bestIdx = i
				}
				continue
			}
			if a.ref.ID < c.ref.ID {
				bestIdx = i
			}
		}
		cur := ready[bestIdx]
		ready = append(ready[:bestIdx], ready[bestIdx+1:]...)
		out = append(out, AncestorNode{
			Ref:               cur.ref,
			PositiveReachable: cur.positiveReachable,
			HardRestriction:   cur.hardRestriction,
		})
		seenOut[cur.ref] = true
		for _, pref := range cur.parents {
			pm := nodes[pref]
			pm.inDegree--
			if pm.inDegree == 0 {
				ready = append(ready, pm)
			}
		}
	}
	if len(out) != totalAncestors {
		return nil, fmt.Errorf("%w: cycle detected in live ancestry for %s/%s", ErrScopeCycle, b.Ref.Kind, b.Ref.ID)
	}
	tenantRef := ScopeRef{TenantID: b.Ref.TenantID, Kind: "tenant", ID: b.Ref.TenantID}
	if !seenOut[tenantRef] {
		out = append(out, AncestorNode{
			Ref:               tenantRef,
			PositiveReachable: false,
			HardRestriction:   false,
		})
	}
	return out, nil
}

var _ Ancestry = (*Registry)(nil)
