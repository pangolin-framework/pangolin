package policy_test

import (
	"testing"

	"github.com/pangolin-framework/pangolin/security/policy"
)

func BenchmarkPolicyAllowedEvaluation(b *testing.B) {
	rules := policy.Rules{
		User:   policy.Abstain,
		Roles:  []policy.Decision{policy.Abstain, policy.Allow, policy.Abstain},
		Tenant: policy.Abstain,
		System: policy.Deny,
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if !policy.Allowed(rules) {
			b.Fatal("expected allow")
		}
	}
}
