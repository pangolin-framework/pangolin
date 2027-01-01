package policybridge_test

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/pangolin-framework/pangolin/modules/decisions"
	policybridge "github.com/pangolin-framework/pangolin/modules/decisions/policy"
	"github.com/pangolin-framework/pangolin/security/scope"
)

func BenchmarkBridgeEvaluate(b *testing.B) {
	ctx := context.Background()
	spec, _ := policybridge.DefineSpec("authz.bench", decisions.WithProvider("stub"))
	svc, _ := decisions.NewService(decisions.Config{})
	rawAllow, _ := json.Marshal(policybridge.OutputDecision{Effect: "allow"})
	_ = svc.RegisterProvider(&stubBatchProvider{fn: func(decisions.EvalRequest) decisions.EvalResponse {
		return decisions.EvalResponse{ValueJSON: rawAllow}
	}})
	_ = decisions.RegisterSpec(svc, spec)
	eval, _ := policybridge.NewEvaluator(policybridge.Config{Service: svc, Spec: spec})
	repo := scope.ScopeRef{TenantID: "t1", Kind: "git.repo", ID: "r1"}
	alice := scope.PrincipalRef{Kind: "user", ID: "alice"}
	for b.Loop() {
		if _, err := eval.Evaluate(ctx, repo, alice, "ci.read"); err != nil {
			b.Fatal(err)
		}
	}
}
