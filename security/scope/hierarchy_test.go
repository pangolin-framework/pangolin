package scope

import (
	"context"
	"errors"
	"reflect"
	"sync"
	"testing"
)

type stubHierarchyProvider struct {
	kinds   []string
	parents map[ScopeRef][]ParentLink
	anonOK  map[ScopeRef]bool
}

func (p *stubHierarchyProvider) Kinds() []string { return p.kinds }
func (p *stubHierarchyProvider) Resolve(_ context.Context, pr PrincipalRef, ref ScopeRef) (ScopeBinding, error) {
	return ScopeBinding{Ref: ref, Principal: pr, AuthorityRevision: "rev-1"}, nil
}
func (p *stubHierarchyProvider) Authorize(context.Context, ScopeBinding, string) error { return nil }
func (p *stubHierarchyProvider) Parents(_ context.Context, b ScopeBinding) ([]ParentLink, error) {
	return p.parents[b.Ref], nil
}
func (p *stubHierarchyProvider) ResolveAnonymous(_ context.Context, ref ScopeRef) (ScopeBinding, error) {
	if !p.anonOK[ref] {
		return ScopeBinding{}, ErrDenied
	}
	return ScopeBinding{
		Ref:               ref,
		Principal:         PrincipalRef{Kind: PrincipalAnonymous, ID: PrincipalAnonymous},
		AuthorityRevision: "anon-v1",
	}, nil
}

type staticCheckProvider struct {
	kinds []string
}

func (p staticCheckProvider) Kinds() []string { return p.kinds }
func (p staticCheckProvider) Resolve(_ context.Context, pr PrincipalRef, ref ScopeRef) (ScopeBinding, error) {
	return ScopeBinding{Ref: ref, Principal: pr, AuthorityRevision: "rev-1"}, nil
}
func (p staticCheckProvider) Authorize(context.Context, ScopeBinding, string) error { return nil }

type stubUseChecker struct {
	err   error
	calls *[]string
	name  string
}

func (c stubUseChecker) CheckScopeInUse(context.Context, ScopeRef) error {
	if c.calls != nil {
		*c.calls = append(*c.calls, c.name)
	}
	return c.err
}

func TestRegistryBuilderValidationAndDiamondKahnLinearization(t *testing.T) {
	idReader := func(context.Context) (PrincipalRef, string, bool) {
		return PrincipalRef{Kind: "user", ID: "alice"}, "t1", true
	}

	// Duplicate kind, missing required parent, optional parent absent, cycle, equal priority, depth > 8.
	bDup, _ := NewRegistryBuilder(idReader)
	if err := bDup.RegisterKind(KindRegistration{Kind: "tenant", Provider: staticCheckProvider{[]string{"tenant"}}}); err != nil {
		t.Fatal(err)
	}
	if err := bDup.RegisterKind(KindRegistration{Kind: "tenant", Provider: staticCheckProvider{[]string{"tenant"}}}); err == nil {
		t.Fatal("expected duplicate kind error")
	}

	bMissing, _ := NewRegistryBuilder(idReader)
	_ = bMissing.RegisterKind(KindRegistration{
		Kind:     "harbor.project",
		Provider: staticCheckProvider{[]string{"harbor.project"}},
		Parents:  []ParentEdge{{ParentKind: "org.organization", Optional: false}},
	})
	if _, err := bMissing.Build(); !errors.Is(err, ErrKindUnsupported) {
		t.Fatalf("expected ErrKindUnsupported for missing required parent, got %v", err)
	}

	bTie, _ := NewRegistryBuilder(idReader)
	if err := bTie.RegisterKind(KindRegistration{
		Kind:                 "deploy.service",
		Provider:             staticCheckProvider{[]string{"deploy.service"}},
		AllowMultipleParents: true,
		Parents: []ParentEdge{
			{ParentKind: "workspace.env", Priority: 100},
			{ParentKind: "git.repo", Priority: 100},
		},
	}); !errors.Is(err, ErrAmbiguousPrecedence) {
		t.Fatalf("expected ErrAmbiguousPrecedence for tied parallel edge priority, got %v", err)
	}

	bCycle, _ := NewRegistryBuilder(idReader)
	_ = bCycle.RegisterKind(KindRegistration{Kind: "a", Provider: staticCheckProvider{[]string{"a"}}, Parents: []ParentEdge{{ParentKind: "b"}}})
	_ = bCycle.RegisterKind(KindRegistration{Kind: "b", Provider: staticCheckProvider{[]string{"b"}}, Parents: []ParentEdge{{ParentKind: "a"}}})
	if _, err := bCycle.Build(); !errors.Is(err, ErrScopeCycle) {
		t.Fatalf("expected ErrScopeCycle, got %v", err)
	}

	bDeep, _ := NewRegistryBuilder(idReader)
	_ = bDeep.RegisterKind(KindRegistration{Kind: "tenant", Provider: staticCheckProvider{[]string{"tenant"}}})
	prev := "tenant"
	for i := 1; i <= MaxScopeDepth+1; i++ {
		cur := "l" + string(rune('0'+i))
		_ = bDeep.RegisterKind(KindRegistration{Kind: cur, Provider: staticCheckProvider{[]string{cur}}, Parents: []ParentEdge{{ParentKind: prev}}})
		prev = cur
	}
	if _, err := bDeep.Build(); !errors.Is(err, ErrInvalid) {
		t.Fatalf("expected ErrInvalid for depth > MaxScopeDepth, got %v", err)
	}

	// Optional parent absent works cleanly.
	bOpt, _ := NewRegistryBuilder(idReader)
	_ = bOpt.RegisterKind(KindRegistration{Kind: "tenant", Provider: staticCheckProvider{[]string{"tenant"}}})
	_ = bOpt.RegisterKind(KindRegistration{
		Kind:     "git.repo",
		Provider: staticCheckProvider{[]string{"git.repo"}},
		Parents: []ParentEdge{
			{ParentKind: "org.organization", Mode: InheritPermissions, Optional: true, Priority: 200},
			{ParentKind: "tenant", Mode: GovernanceOnly, Priority: 100},
		},
	})
	optReg, err := bOpt.Build()
	if err != nil {
		t.Fatalf("optional parent Build failed: %v", err)
	}
	if !optReg.IsRegisteredKind("git.repo") || optReg.IsRegisteredKind("org.organization") {
		t.Fatal("unexpected IsRegisteredKind result")
	}

	// Diamond DAG Kahn topological priority linearization (UC-SH-17 core invariant):
	// deploy.service:S1 -> workspace.env:prod (P200, InheritPermissions) -> org.organization:acme (GovernanceOnly -> Wait: test union!)
	// deploy.service:S1 -> git.repo:pay-api (P100, InheritPermissions) -> org.organization:acme
	// org.organization:acme -> enterprise:ent (GovernanceOnly) -> tenant:t1 (GovernanceOnly)
	s1 := ScopeRef{TenantID: "t1", Kind: "deploy.service", ID: "s1"}
	prod := ScopeRef{TenantID: "t1", Kind: "workspace.env", ID: "prod"}
	repo := ScopeRef{TenantID: "t1", Kind: "git.repo", ID: "pay-api"}
	acme := ScopeRef{TenantID: "t1", Kind: "org.organization", ID: "acme"}
	ent := ScopeRef{TenantID: "t1", Kind: "org.enterprise", ID: "ent"}
	t1 := ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"}

	hp := &stubHierarchyProvider{
		kinds: []string{"tenant", "org.enterprise", "org.organization", "git.repo", "workspace.env", "deploy.service"},
		parents: map[ScopeRef][]ParentLink{
			s1:   {{Ref: prod, EdgeMode: InheritPermissions}, {Ref: repo, EdgeMode: InheritPermissions}},
			prod: {{Ref: acme, EdgeMode: GovernanceOnly}},
			repo: {{Ref: acme, EdgeMode: InheritPermissions}},
			acme: {{Ref: ent, EdgeMode: GovernanceOnly}},
			ent:  {{Ref: t1, EdgeMode: GovernanceOnly}},
		},
	}

	b, _ := NewRegistryBuilder(idReader)
	_ = b.RegisterKind(KindRegistration{Kind: "tenant", Provider: hp})
	_ = b.RegisterKind(KindRegistration{
		Kind: "org.enterprise", Provider: hp,
		Parents: []ParentEdge{{ParentKind: "tenant", Mode: GovernanceOnly}},
	})
	_ = b.RegisterKind(KindRegistration{
		Kind: "org.organization", Provider: hp,
		Parents: []ParentEdge{{ParentKind: "org.enterprise", Mode: GovernanceOnly, Optional: true}, {ParentKind: "tenant", Mode: GovernanceOnly}},
	})
	_ = b.RegisterKind(KindRegistration{
		Kind: "git.repo", Provider: hp,
		Parents: []ParentEdge{{ParentKind: "org.organization", Mode: InheritPermissions}},
	})
	_ = b.RegisterKind(KindRegistration{
		Kind: "workspace.env", Provider: hp,
		Parents: []ParentEdge{{ParentKind: "org.organization", Mode: InheritPermissions, HardRestriction: true}},
	})
	_ = b.RegisterKind(KindRegistration{
		Kind: "deploy.service", Provider: hp,
		AllowMultipleParents: true,
		ParallelConflict:     ParallelPrecedenceOverride,
		Parents: []ParentEdge{
			{ParentKind: "workspace.env", Mode: InheritPermissions, Priority: 200},
			{ParentKind: "git.repo", Mode: InheritPermissions, Priority: 100},
		},
	})
	reg, err := b.Build()
	if err != nil {
		t.Fatalf("Diamond Build: %v", err)
	}
	if reg.ParallelConflict("deploy.service") != ParallelPrecedenceOverride {
		t.Fatal("expected ParallelPrecedenceOverride")
	}
	if _, ok := reg.KindRegistration("deploy.service"); !ok {
		t.Fatal("expected KindRegistration found")
	}

	ancs, err := reg.Ancestors(context.Background(), ScopeBinding{Ref: s1, Principal: PrincipalRef{Kind: "user", ID: "alice"}, AuthorityRevision: "r1"})
	if err != nil {
		t.Fatalf("Ancestors: %v", err)
	}
	gotRefs := make([]ScopeRef, len(ancs))
	for i, n := range ancs {
		gotRefs[i] = n.Ref
	}
	wantRefs := []ScopeRef{prod, repo, acme, ent, t1}
	if !reflect.DeepEqual(gotRefs, wantRefs) {
		t.Fatalf("Diamond Kahn order = %v, want %v (grandparent acme must NOT leapfrog repo!)", gotRefs, wantRefs)
	}
	// acme is PositiveReachable (union via repo path!) AND HardRestriction (union via prod edge!)
	if !ancs[2].PositiveReachable || !ancs[2].HardRestriction {
		t.Fatalf("acme union flags unexpected: %+v", ancs[2])
	}
	// ent is behind GovernanceOnly from acme, so PositiveReachable MUST be false!
	if ancs[3].PositiveReachable {
		t.Fatalf("GovernanceOnly must block PositiveReachable for ent: %+v", ancs[3])
	}

	// Same-kind dual parents with InstancePriority tie -> ErrAmbiguousPrecedence; distinct -> deterministic!
	d1 := ScopeRef{TenantID: "t1", Kind: "org.organization", ID: "host-dept"}
	d2 := ScopeRef{TenantID: "t1", Kind: "org.organization", ID: "co-dept"}
	hp.parents[s1] = []ParentLink{{Ref: prod, EdgeMode: InheritPermissions, InstancePriority: 150}, {Ref: repo, EdgeMode: InheritPermissions, InstancePriority: 150}}
	if _, err := reg.Ancestors(context.Background(), ScopeBinding{Ref: s1}); !errors.Is(err, ErrAmbiguousPrecedence) {
		t.Fatalf("expected ErrAmbiguousPrecedence on tied InstancePriority, got %v", err)
	}
	// Swap via InstancePriority so repo (300) beats prod (50).
	hp.parents[s1] = []ParentLink{{Ref: prod, EdgeMode: InheritPermissions, InstancePriority: 50}, {Ref: repo, EdgeMode: InheritPermissions, InstancePriority: 300}}
	swapped, err := reg.Ancestors(context.Background(), ScopeBinding{Ref: s1})
	if err != nil {
		t.Fatalf("swapped Ancestors: %v", err)
	}
	if swapped[0].Ref != repo || swapped[1].Ref != prod || swapped[2].Ref != acme {
		t.Fatalf("unexpected swapped order: %+v", swapped)
	}
	// Live cycle detection.
	hp.parents[prod] = []ParentLink{{Ref: d1}}
	hp.parents[d1] = []ParentLink{{Ref: d2}}
	_ = d2
	// Create a live undeclared parent check failure.
	if _, err := reg.Ancestors(context.Background(), ScopeBinding{Ref: prod}); !errors.Is(err, ErrDenied) {
		t.Fatalf("expected ErrDenied for undeclared parent kind, got %v", err)
	}
	// Cross-tenant parent rejected.
	hp.parents[prod] = []ParentLink{{Ref: ScopeRef{TenantID: "t-other", Kind: "org.organization", ID: "x"}}}
	if _, err := reg.Ancestors(context.Background(), ScopeBinding{Ref: prod}); !errors.Is(err, ErrDenied) {
		t.Fatalf("expected ErrDenied for cross-tenant parent, got %v", err)
	}
	// Self-loop rejected.
	hp.parents[prod] = []ParentLink{{Ref: prod}}
	if _, err := reg.Ancestors(context.Background(), ScopeBinding{Ref: prod}); !errors.Is(err, ErrScopeCycle) {
		t.Fatalf("expected ErrScopeCycle on self-loop, got %v", err)
	}
	// AllowMultipleParents=false with >1 parent links rejected.
	hp.parents[prod] = []ParentLink{{Ref: acme}, {Ref: t1}}
	if _, err := reg.Ancestors(context.Background(), ScopeBinding{Ref: prod}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("expected ErrInvalid for multiple parents when disallowed, got %v", err)
	}
	// Tenant root returns nil ancestors; nil builder/registry guards.
	if ancs, err := reg.Ancestors(context.Background(), ScopeBinding{Ref: t1}); err != nil || ancs != nil {
		t.Fatalf("tenant root ancestors = %v, %v", ancs, err)
	}
	if _, err := NewRegistryBuilder(nil); !errors.Is(err, ErrInvalid) {
		t.Fatalf("nil identity expected ErrInvalid, got %v", err)
	}
	var nilReg *Registry
	if nilReg.IsRegisteredKind("tenant") || nilReg.ParallelConflict("tenant") != ParallelDenyWins {
		t.Fatal("nil Registry guard mismatch")
	}
	if _, ok := nilReg.KindRegistration("tenant"); ok {
		t.Fatal("nil Registry KindRegistration must return false")
	}
	bPlain, _ := NewRegistryBuilder(idReader)
	if err := bPlain.Register(staticCheckProvider{[]string{"tenant"}}); err != nil {
		t.Fatalf("RegistryBuilder.Register: %v", err)
	}
	if err := bPlain.Register(staticCheckProvider{[]string{"tenant"}}); err == nil {
		t.Fatal("expected duplicate kind error on RegistryBuilder.Register")
	}
	if err := bPlain.Register(nil); !errors.Is(err, ErrInvalid) {
		t.Fatalf("expected ErrInvalid on nil provider, got %v", err)
	}
	if _, err := bPlain.Build(); err != nil {
		t.Fatalf("bPlain.Build: %v", err)
	}
	// Live cycle between two custom scopes (no static cycle because both registered as optional or plain).
	pX := ScopeRef{TenantID: "t1", Kind: "node.x", ID: "x1"}
	pY := ScopeRef{TenantID: "t1", Kind: "node.x", ID: "x2"}
	hpCycle := &stubHierarchyProvider{
		kinds:   []string{"tenant", "node.x"},
		parents: map[ScopeRef][]ParentLink{pX: {{Ref: pY}}, pY: {{Ref: pX}}},
	}
	bLiveCycle, _ := NewRegistryBuilder(idReader)
	_ = bLiveCycle.Register(hpCycle)
	regLC, err := bLiveCycle.Build()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := regLC.Ancestors(context.Background(), ScopeBinding{Ref: pX}); !errors.Is(err, ErrScopeCycle) {
		t.Fatalf("expected ErrScopeCycle on live cycle, got %v", err)
	}
}

func TestAnonymousScopeProviderAndUseCheckerRegistry(t *testing.T) {
	pubRef := ScopeRef{TenantID: "t1", Kind: "harbor.project", ID: "public-lib"}
	privRef := ScopeRef{TenantID: "t1", Kind: "harbor.project", ID: "private-app"}

	anonCtx := func(context.Context) (PrincipalRef, string, bool) {
		return PrincipalRef{Kind: PrincipalAnonymous, ID: PrincipalAnonymous}, "t1", true
	}
	hp := &stubHierarchyProvider{
		kinds:  []string{"harbor.project"},
		anonOK: map[ScopeRef]bool{pubRef: true},
	}
	plain := staticCheckProvider{kinds: []string{"tenant"}}

	reg, err := NewRegistry(anonCtx, hp, plain)
	if err != nil {
		t.Fatalf("NewRegistry: %v", err)
	}
	// Public project admits anonymous.
	bound, err := reg.Bind(context.Background(), pubRef)
	if err != nil {
		t.Fatalf("Bind public anonymous: %v", err)
	}
	b, ok := Current(bound)
	if !ok || b.Principal.Kind != PrincipalAnonymous {
		t.Fatalf("unexpected anonymous binding: %+v ok=%v", b, ok)
	}
	if _, err := Admit(bound); err != nil {
		t.Fatalf("Admit public anonymous: %v", err)
	}
	// Private project rejects anonymous.
	if _, err := reg.Bind(context.Background(), privRef); !errors.Is(err, ErrDenied) {
		t.Fatalf("expected ErrDenied for private anonymous bind, got %v", err)
	}
	// Provider not implementing AnonymousScopeProvider rejects anonymous.
	if _, err := reg.Bind(context.Background(), ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"}); !errors.Is(err, ErrDenied) {
		t.Fatalf("expected ErrDenied for non-anonymous provider, got %v", err)
	}

	// UseCheckerRegistry runs in sorted deterministic order and short-circuits on ErrInUse.
	ucr := NewUseCheckerRegistry()
	var calls []string
	if err := ucr.Register("z-jobs", stubUseChecker{calls: &calls, name: "z-jobs"}); err != nil {
		t.Fatal(err)
	}
	if err := ucr.Register("a-children", stubUseChecker{calls: &calls, name: "a-children", err: ErrInUse}); err != nil {
		t.Fatal(err)
	}
	if err := ucr.Register("a-children", stubUseChecker{name: "dup"}); err == nil {
		t.Fatal("expected duplicate UseChecker error")
	}
	if err := ucr.CheckAll(context.Background(), pubRef); !errors.Is(err, ErrInUse) {
		t.Fatalf("expected ErrInUse, got %v", err)
	}
	if err := ucr.Register("", stubUseChecker{name: "bad"}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("expected ErrInvalid for empty name, got %v", err)
	}
	var nilUCR *UseCheckerRegistry
	if err := nilUCR.Register("x", stubUseChecker{name: "x"}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("expected ErrInvalid on nil registry Register, got %v", err)
	}
	if err := nilUCR.CheckAll(context.Background(), pubRef); !errors.Is(err, ErrInvalid) {
		t.Fatalf("expected ErrInvalid on nil registry CheckAll, got %v", err)
	}
	if err := ucr.CheckAll(context.Background(), ScopeRef{}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("expected ErrInvalid on invalid ref CheckAll, got %v", err)
	}
	if !reflect.DeepEqual(calls, []string{"a-children"}) {
		t.Fatalf("expected sorted short-circuit calls [a-children], got %v", calls)
	}
	// Nil/invalid RegistryBuilder and RegisterKind edge cases.
	var nilBuilder *RegistryBuilder
	if err := nilBuilder.Register(plain); !errors.Is(err, ErrInvalid) {
		t.Fatalf("nil builder Register: %v", err)
	}
	if err := nilBuilder.RegisterKind(KindRegistration{Kind: "x", Provider: plain}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("nil builder RegisterKind: %v", err)
	}
	if _, err := nilBuilder.Build(); !errors.Is(err, ErrInvalid) {
		t.Fatalf("nil builder Build: %v", err)
	}
	bEdge, _ := NewRegistryBuilder(anonCtx)
	if err := bEdge.Register(staticCheckProvider{kinds: []string{" "}}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("invalid kind name: %v", err)
	}
	if err := bEdge.RegisterKind(KindRegistration{Kind: "unlisted", Provider: plain}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("provider kind mismatch: %v", err)
	}
	if err := bEdge.RegisterKind(KindRegistration{
		Kind:     "harbor.project",
		Provider: hp,
		Parents:  []ParentEdge{{ParentKind: "tenant"}, {ParentKind: "tenant"}},
	}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("duplicate parent edge: %v", err)
	}
	// ParallelConflict and KindRegistration on non-registered kind + Registry.Authorize/Admit denied.
	if reg.ParallelConflict("unknown") != ParallelDenyWins {
		t.Fatal("expected ParallelDenyWins for unknown kind")
	}
	if _, ok := reg.KindRegistration("unknown"); ok {
		t.Fatal("expected false for unknown KindRegistration")
	}
	if err := reg.Authorize(context.Background(), "p"); !errors.Is(err, ErrDenied) {
		t.Fatalf("expected ErrDenied without binding, got %v", err)
	}
	if err := reg.Authorize(bound, ""); !errors.Is(err, ErrDenied) {
		t.Fatalf("expected ErrDenied for empty permission, got %v", err)
	}
	if _, err := reg.Admit(nil, b); !errors.Is(err, ErrDenied) {
		t.Fatalf("expected ErrDenied on nil ctx Admit, got %v", err)
	}
	if _, err := reg.Admit(bound, ScopeBinding{Ref: ScopeRef{TenantID: "t1", Kind: "missing", ID: "x"}, Principal: b.Principal}); !errors.Is(err, ErrKindUnsupported) {
		t.Fatalf("expected ErrKindUnsupported on Admit, got %v", err)
	}
	// TenantResolver.Admit mismatch guards.
	tr := NewTenantResolver(func(context.Context) (PrincipalRef, string, bool) {
		return PrincipalRef{Kind: "user", ID: "u1"}, "t1", true
	})
	admitter, ok := tr.(ScopeAdmitter)
	if !ok {
		t.Fatal("expected NewTenantResolver to implement ScopeAdmitter")
	}
	if _, err := admitter.Admit(context.Background(), ScopeBinding{Ref: ScopeRef{TenantID: "t2", Kind: "tenant", ID: "t2"}, Principal: PrincipalRef{Kind: "user", ID: "u1"}}); !errors.Is(err, ErrDenied) {
		t.Fatalf("expected ErrDenied for tenant mismatch in TenantResolver.Admit, got %v", err)
	}
	// Ancestors invalid binding and MaxTotalAncestors overflow.
	if _, err := reg.Ancestors(nil, ScopeBinding{Ref: pubRef}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("expected ErrInvalid for nil ctx Ancestors, got %v", err)
	}
	if _, err := reg.Ancestors(context.Background(), ScopeBinding{Ref: ScopeRef{TenantID: "t1", Kind: "missing", ID: "x"}}); !errors.Is(err, ErrKindUnsupported) {
		t.Fatalf("expected ErrKindUnsupported for unknown kind Ancestors, got %v", err)
	}
	hpOver := &stubHierarchyProvider{kinds: []string{"tenant", "node.o"}, parents: map[ScopeRef][]ParentLink{}}
	prev := ScopeRef{TenantID: "t1", Kind: "node.o", ID: "n0"}
	start := prev
	for i := 1; i <= MaxTotalAncestors+2; i++ {
		next := ScopeRef{TenantID: "t1", Kind: "node.o", ID: "n" + string(rune('a'+(i%26))) + string(rune('0'+(i/26)))}
		hpOver.parents[prev] = []ParentLink{{Ref: next}}
		prev = next
	}
	bOver, _ := NewRegistryBuilder(anonCtx)
	_ = bOver.Register(hpOver)
	regOver, _ := bOver.Build()
	if _, err := regOver.Ancestors(context.Background(), ScopeBinding{Ref: start}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("expected ErrInvalid for exceeding MaxTotalAncestors, got %v", err)
	}
}

func TestAncestorsConcurrentLinearization(t *testing.T) {
	t1 := ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"}
	acme := ScopeRef{TenantID: "t1", Kind: "org.organization", ID: "acme"}
	repo := ScopeRef{TenantID: "t1", Kind: "git.repo", ID: "api"}
	prod := ScopeRef{TenantID: "t1", Kind: "workspace.env", ID: "prod"}
	svc := ScopeRef{TenantID: "t1", Kind: "deploy.service", ID: "s1"}

	hp := &stubHierarchyProvider{
		kinds: []string{"tenant", "org.organization", "git.repo", "workspace.env", "deploy.service"},
		parents: map[ScopeRef][]ParentLink{
			svc:  {{Ref: prod, EdgeMode: InheritPermissions}, {Ref: repo, EdgeMode: InheritPermissions}},
			prod: {{Ref: acme, EdgeMode: InheritPermissions}},
			repo: {{Ref: acme, EdgeMode: InheritPermissions}},
			acme: {{Ref: t1, EdgeMode: GovernanceOnly}},
		},
	}
	b, _ := NewRegistryBuilder(func(context.Context) (PrincipalRef, string, bool) {
		return PrincipalRef{Kind: "user", ID: "u1"}, "t1", true
	})
	_ = b.RegisterKind(KindRegistration{Kind: "tenant", Provider: hp})
	_ = b.RegisterKind(KindRegistration{Kind: "org.organization", Provider: hp, Parents: []ParentEdge{{ParentKind: "tenant", Mode: GovernanceOnly}}})
	_ = b.RegisterKind(KindRegistration{Kind: "git.repo", Provider: hp, Parents: []ParentEdge{{ParentKind: "org.organization", Mode: InheritPermissions}}})
	_ = b.RegisterKind(KindRegistration{Kind: "workspace.env", Provider: hp, Parents: []ParentEdge{{ParentKind: "org.organization", Mode: InheritPermissions}}})
	_ = b.RegisterKind(KindRegistration{
		Kind:                 "deploy.service",
		Provider:             hp,
		AllowMultipleParents: true,
		Parents: []ParentEdge{
			{ParentKind: "workspace.env", Mode: InheritPermissions, Priority: 200},
			{ParentKind: "git.repo", Mode: InheritPermissions, Priority: 100},
		},
	})
	reg, err := b.Build()
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	errs := make(chan error, 8)
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 20; j++ {
				ancs, err := reg.Ancestors(context.Background(), ScopeBinding{Ref: svc})
				if err != nil {
					errs <- err
					return
				}
				if len(ancs) != 4 || ancs[0].Ref != prod || ancs[1].Ref != repo || ancs[2].Ref != acme || ancs[3].Ref != t1 {
					errs <- errors.New("non-deterministic ancestor order")
					return
				}
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}
}
