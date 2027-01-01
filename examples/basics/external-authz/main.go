package main

import (
	"context"
	"fmt"
	"log"

	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/security/policy"
	"github.com/pangolin-framework/pangolin/security/scope"
	"github.com/pangolin-framework/pangolin/security/scope/external"
)

func main() {
	if err := run(); err != nil {
		log.Fatal(err)
	}
}

func run() error {
	ctx := context.Background()
	clk := clock.NewSentinelFake()
	alice := scope.PrincipalRef{Kind: "user", ID: "alice"}
	idFn := func(context.Context) (scope.PrincipalRef, string, bool) { return alice, "t1", true }

	store := policy.NewMemoryGrantStore(policy.WithGrantStoreClock(clk))
	_, err := store.CreateRoleTemplate(ctx, policy.RoleTemplate{
		TenantID: "t1", TargetScopeKind: "git.repo", ID: "git.writer", Name: "Writer", IsStatic: true,
	})
	if err != nil {
		return err
	}
	if err := store.SetTemplateGrant(ctx, policy.RoleTemplateGrant{
		TenantID: "t1", TargetScopeKind: "git.repo", RoleID: "git.writer",
		Permission: "ci.build.trigger", Decision: policy.Allow,
	}); err != nil {
		return err
	}
	reg, err := policy.NewRegistry(policy.DefinitionProviderFunc(func(b *policy.DefinitionBuilder) error {
		b.Add(policy.PermissionDefinition{Code: "ci.build.trigger", Group: "ci", AllowedScopeKinds: []string{"git.repo"}})
		return nil
	}))
	if err != nil {
		return err
	}
	ga := &policy.GrantAuthorizer{Store: store, Registry: reg}
	prov, err := external.NewProvider(external.ProviderConfig{
		Kind:        "git.repo",
		Parents:     []scope.ParentEdge{{ParentKind: "tenant", Mode: scope.GovernanceOnly}},
		Identity:    idFn,
		Permissions: ga,
		Clock:       clk,
		FetchAuthority: func(_ context.Context, _ scope.PrincipalRef, ref scope.ScopeRef) (external.ExternalSnapshot, error) {
			return external.ExternalSnapshot{Ref: ref, State: "active", Roles: []string{"git.writer"}}, nil
		},
	})
	if err != nil {
		return err
	}
	ga.RoleResolvers = []policy.RoleResolver{prov}
	ga.RuleEvaluators = []policy.RuleEvaluator{prov}

	rb, err := scope.NewRegistryBuilder(idFn)
	if err != nil {
		return err
	}
	if err := rb.RegisterKind(scope.KindRegistration{Kind: "tenant", Provider: scope.TenantScopeProvider{Identity: idFn}}); err != nil {
		return err
	}
	if err := prov.RegisterWithBuilder(rb); err != nil {
		return err
	}
	sreg, err := rb.Build()
	if err != nil {
		return err
	}
	bound, err := sreg.Bind(ctx, scope.ScopeRef{TenantID: "t1", Kind: "git.repo", ID: "repo-42"})
	if err != nil {
		return err
	}
	if err := sreg.Authorize(bound, "ci.build.trigger"); err != nil {
		return err
	}
	fmt.Println("external authorization allowed")
	return nil
}
