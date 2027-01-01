package policybridge_test

import (
	"context"
	"encoding/json"
	"errors"
	"sync/atomic"
	"testing"

	"github.com/pangolin-framework/pangolin/modules/decisions"
	policybridge "github.com/pangolin-framework/pangolin/modules/decisions/policy"
	"github.com/pangolin-framework/pangolin/security/policy"
	"github.com/pangolin-framework/pangolin/security/scope"
)

type stubBatchProvider struct {
	batchCalls  atomic.Int64
	singleCalls atomic.Int64
	fn          func(decisions.EvalRequest) decisions.EvalResponse
}

func (p *stubBatchProvider) Name() string { return "stub" }
func (p *stubBatchProvider) Capabilities() decisions.ProviderCapabilities {
	return decisions.ProviderCapabilities{SupportsBatch: true}
}
func (p *stubBatchProvider) ValidateDeclaration(decisions.Declaration) error { return nil }
func (p *stubBatchProvider) Evaluate(_ context.Context, req decisions.EvalRequest) decisions.EvalResponse {
	p.singleCalls.Add(1)
	return p.fn(req)
}
func (p *stubBatchProvider) EvaluateBatch(_ context.Context, reqs []decisions.EvalRequest) []decisions.EvalResponse {
	p.batchCalls.Add(1)
	out := make([]decisions.EvalResponse, len(reqs))
	for i, req := range reqs {
		out[i] = p.fn(req)
	}
	return out
}

func TestBridgeThreeStateRestrictOnlyAndBatch(t *testing.T) {
	ctx := context.Background()
	if _, err := policybridge.NewEvaluator(policybridge.Config{}); !errors.Is(err, policy.ErrInvalid) {
		t.Fatal("missing service must fail")
	}

	spec, err := policybridge.DefineSpec("authz.deploy.guard", decisions.WithProvider("stub"))
	if err != nil {
		t.Fatal(err)
	}
	svc, err := decisions.NewService(decisions.Config{})
	if err != nil {
		t.Fatal(err)
	}
	var mode string
	prov := &stubBatchProvider{
		fn: func(req decisions.EvalRequest) decisions.EvalResponse {
			var in policybridge.EvalInput
			_ = json.Unmarshal(req.InputJSON, &in)
			switch mode {
			case "undetermined":
				return decisions.EvalResponse{Undetermined: &decisions.UndeterminedReason{Code: decisions.CodeTimeout, Message: "timed out"}}
			case "invalid":
				raw, _ := json.Marshal(policybridge.OutputDecision{Effect: "maybe"})
				return decisions.EvalResponse{ValueJSON: raw}
			}
			eff := "abstain"
			if in.Permission == "ci.deploy.prod" && in.Attributes["maintenance"] == true {
				eff = "deny"
			} else if in.Permission == "ci.repo.read" {
				eff = "allow"
			}
			raw, _ := json.Marshal(policybridge.OutputDecision{Effect: eff})
			return decisions.EvalResponse{ValueJSON: raw}
		},
	}
	if err := svc.RegisterProvider(prov); err != nil {
		t.Fatal(err)
	}
	if err := decisions.RegisterSpec(svc, spec); err != nil {
		t.Fatal(err)
	}
	if err := svc.Validate(); err != nil {
		t.Fatal(err)
	}

	if _, err := policybridge.NewEvaluator(policybridge.Config{Service: svc}); !errors.Is(err, policy.ErrInvalid) {
		t.Fatal("missing spec must fail")
	}

	repo := scope.ScopeRef{TenantID: "t1", Kind: "git.repo", ID: "r1"}
	alice := scope.PrincipalRef{Kind: "user", ID: "alice"}

	maintenance := true
	eval, err := policybridge.NewEvaluator(policybridge.Config{
		Service:      svc,
		Spec:         spec,
		RestrictOnly: false,
		AttrExtractor: func(context.Context, scope.ScopeRef, scope.PrincipalRef, string) (map[string]any, error) {
			return map[string]any{"maintenance": maintenance}, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	if d, err := eval.Evaluate(ctx, repo, alice, "ci.repo.read"); err != nil || d != policy.Allow {
		t.Fatalf("Evaluate(read) = (%v, %v), want Allow", d, err)
	}
	if d, err := eval.Evaluate(ctx, repo, alice, "ci.deploy.prod"); err != nil || d != policy.Deny {
		t.Fatalf("Evaluate(deploy during maintenance) = (%v, %v), want Deny", d, err)
	}
	maintenance = false
	if d, err := eval.Evaluate(ctx, repo, alice, "ci.deploy.prod"); err != nil || d != policy.Abstain {
		t.Fatalf("Evaluate(deploy outside maintenance) = (%v, %v), want Abstain", d, err)
	}

	// RestrictOnly suppresses Allow -> Abstain while keeping Deny.
	restrictEval, _ := policybridge.NewEvaluator(policybridge.Config{
		Service:      svc,
		Spec:         spec,
		RestrictOnly: true,
		AttrExtractor: func(context.Context, scope.ScopeRef, scope.PrincipalRef, string) (map[string]any, error) {
			return map[string]any{"maintenance": true}, nil
		},
	})
	if d, err := restrictEval.Evaluate(ctx, repo, alice, "ci.repo.read"); err != nil || d != policy.Abstain {
		t.Fatalf("RestrictOnly Allow must map to Abstain, got (%v, %v)", d, err)
	}
	if d, err := restrictEval.Evaluate(ctx, repo, alice, "ci.deploy.prod"); err != nil || d != policy.Deny {
		t.Fatalf("RestrictOnly Deny must remain Deny, got (%v, %v)", d, err)
	}

	// Batch evaluation uses single EvaluateBatch round-trip.
	prov.batchCalls.Store(0)
	prov.singleCalls.Store(0)
	batch, err := restrictEval.EvaluateBatch(ctx, repo, alice, []string{"ci.repo.read", "ci.deploy.prod"})
	if err != nil || batch["ci.deploy.prod"] != policy.Deny || len(batch) != 1 {
		t.Fatalf("EvaluateBatch = (%v, %v)", batch, err)
	}
	if prov.batchCalls.Load() != 1 || prov.singleCalls.Load() != 0 {
		t.Fatalf("expected 1 batch call and 0 single calls, got batch=%d single=%d", prov.batchCalls.Load(), prov.singleCalls.Load())
	}

	// Undetermined fails closed wrapping ErrAuthorityUnavailable & UndeterminedReason.
	mode = "undetermined"
	_, err = eval.Evaluate(ctx, repo, alice, "ci.deploy.prod")
	var ur *decisions.UndeterminedReason
	if !errors.Is(err, scope.ErrAuthorityUnavailable) || !errors.As(err, &ur) || ur.Code != decisions.CodeTimeout {
		t.Fatalf("Undetermined error = %v, want ErrAuthorityUnavailable + CodeTimeout", err)
	}
	if _, err := eval.EvaluateBatch(ctx, repo, alice, []string{"ci.deploy.prod"}); !errors.Is(err, scope.ErrAuthorityUnavailable) {
		t.Fatalf("EvaluateBatch Undetermined = %v", err)
	}

	// Invalid effect fails closed with policy.ErrInvalid.
	mode = "invalid"
	if _, err := eval.Evaluate(ctx, repo, alice, "ci.deploy.prod"); !errors.Is(err, policy.ErrInvalid) {
		t.Fatalf("invalid effect = %v, want policy.ErrInvalid", err)
	}

	// Empty permissions list short-circuits cleanly.
	if empty, err := eval.EvaluateBatch(ctx, repo, alice, nil); err != nil || len(empty) != 0 {
		t.Fatalf("empty EvaluateBatch = (%v, %v)", empty, err)
	}
	// Nil receiver / AttrExtractor error fail closed.
	var nilEval *policybridge.Evaluator
	if _, err := nilEval.Evaluate(ctx, repo, alice, "ci.read"); !errors.Is(err, policy.ErrInvalid) {
		t.Fatal("nil evaluator Evaluate must fail")
	}
	if _, err := nilEval.EvaluateBatch(ctx, repo, alice, []string{"ci.read"}); !errors.Is(err, policy.ErrInvalid) {
		t.Fatal("nil evaluator EvaluateBatch must fail")
	}
	boom := errors.New("attr boom")
	errEval, _ := policybridge.NewEvaluator(policybridge.Config{
		Service: svc, Spec: spec,
		AttrExtractor: func(context.Context, scope.ScopeRef, scope.PrincipalRef, string) (map[string]any, error) {
			return nil, boom
		},
	})
	if _, err := errEval.Evaluate(ctx, repo, alice, "ci.read"); !errors.Is(err, boom) {
		t.Fatalf("AttrExtractor error = %v", err)
	}
	if _, err := errEval.EvaluateBatch(ctx, repo, alice, []string{"ci.read"}); !errors.Is(err, boom) {
		t.Fatalf("AttrExtractor batch error = %v", err)
	}
}
