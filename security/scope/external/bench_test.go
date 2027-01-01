package external_test

import (
	"context"
	"testing"

	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/security/scope"
	"github.com/pangolin-framework/pangolin/security/scope/external"
)

func BenchmarkExternalSnapshotVerifyAndResolveRoles(b *testing.B) {
	clk := clock.NewSentinelFake()
	alice := scope.PrincipalRef{Kind: "user", ID: "alice"}
	repo := scope.ScopeRef{TenantID: "t1", Kind: "git.repo", ID: "r1"}
	prov, err := external.NewProvider(external.ProviderConfig{
		Kind:     "git.repo",
		Identity: idReader(alice, "t1"),
		Clock:    clk,
		FetchAuthority: func(_ context.Context, _ scope.PrincipalRef, ref scope.ScopeRef) (external.ExternalSnapshot, error) {
			return external.ExternalSnapshot{Ref: ref, State: "active", Roles: []string{"git.reader", "git.writer"}}, nil
		},
	})
	if err != nil {
		b.Fatal(err)
	}
	sreg, _ := scope.NewRegistry(idReader(alice, "t1"), prov)
	ctx, err := sreg.Bind(context.Background(), repo)
	if err != nil {
		b.Fatal(err)
	}
	for b.Loop() {
		if _, err := prov.ResolveRoles(ctx, repo, alice); err != nil {
			b.Fatal(err)
		}
	}
}
