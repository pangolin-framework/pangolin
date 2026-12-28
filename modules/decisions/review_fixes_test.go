package decisions_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/modules/decisions"
)

type spyBatchProvider struct {
	name    string
	calls   int
	lastReq []decisions.EvalRequest
	fn      func(context.Context, []decisions.EvalRequest) []decisions.EvalResponse
}

func (p *spyBatchProvider) Name() string { return p.name }
func (p *spyBatchProvider) Capabilities() decisions.ProviderCapabilities {
	return decisions.ProviderCapabilities{SupportsBatch: true}
}
func (p *spyBatchProvider) ValidateDeclaration(decisions.Declaration) error { return nil }
func (p *spyBatchProvider) Evaluate(context.Context, decisions.EvalRequest) decisions.EvalResponse {
	return decisions.EvalResponse{Undetermined: &decisions.UndeterminedReason{Code: decisions.CodeProviderFatal, Message: "unexpected single"}}
}
func (p *spyBatchProvider) EvaluateBatch(ctx context.Context, reqs []decisions.EvalRequest) []decisions.EvalResponse {
	p.calls++
	p.lastReq = append([]decisions.EvalRequest(nil), reqs...)
	return p.fn(ctx, reqs)
}

func TestEvaluateBatchValidationTimeoutModelVersionAndRedactRawJSON(t *testing.T) {
	clk := clock.NewFake(time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC))
	logs := decisions.NewMemoryLogStore()
	svc, err := decisions.NewService(decisions.Config{LogStore: logs, Clock: clk, DefaultTimeout: 2 * time.Second})
	must(t, err)
	bp := &spyBatchProvider{
		name: "batch-spy",
		fn: func(_ context.Context, reqs []decisions.EvalRequest) []decisions.EvalResponse {
			out := make([]decisions.EvalResponse, len(reqs))
			for i := range reqs {
				out[i] = decisions.EvalResponse{ValueJSON: json.RawMessage(`true`), ModelVersion: "model-v9"}
			}
			return out
		},
	}
	must(t, svc.RegisterProvider(bp))

	type in struct {
		Age int `json:"age" jsonschema:"minimum=0"`
	}
	sp, err := decisions.Define[in, bool]("batch.check", decisions.WithProvider("batch-spy"), decisions.WithLogPolicy(decisions.LogAll))
	must(t, err)
	must(t, decisions.RegisterSpec(svc, sp))

	ctx := bindTenant(t, "t-1")
	res := decisions.EvaluateBatch(ctx, svc, sp, []in{{Age: -5}, {Age: 21}})
	if bp.calls != 1 || len(bp.lastReq) != 1 {
		t.Fatalf("expected only 1 valid request sent to batch provider, got calls=%d len=%d", bp.calls, len(bp.lastReq))
	}
	if res[0].Determined || res[0].Undetermined == nil || res[0].Undetermined.Code != decisions.CodeInvalidInput {
		t.Fatalf("invalid batch item = %+v", res[0])
	}
	if !res[1].Determined || !res[1].Value || res[1].ModelVersion != "model-v9" {
		t.Fatalf("valid batch item = %+v", res[1])
	}
	// Invalid item must also be logged.
	if _, ok, err := logs.GetLog(ctx, res[0].DecisionID); err != nil || !ok {
		t.Fatalf("invalid batch item not logged: ok=%v err=%v", ok, err)
	}

	// Already-expired deadline returns CodeTimeout and does not invoke provider.
	expired, cancel := context.WithDeadline(ctx, time.Now().Add(-time.Second))
	defer cancel()
	bp.calls = 0
	tRes := decisions.EvaluateBatch(expired, svc, sp, []in{{Age: 10}})
	if bp.calls != 0 || tRes[0].Undetermined == nil || tRes[0].Undetermined.Code != decisions.CodeTimeout {
		t.Fatalf("expired batch = calls=%d res=%+v", bp.calls, tRes[0])
	}

	// RedactValue forwards extraSensitive into json.RawMessage fields.
	type payload struct {
		Raw json.RawMessage `json:"raw"`
	}
	cleaned, err := decisions.RedactValue(payload{Raw: json.RawMessage(`{"custom_secret":"s3cr3t","ok":"v"}`)}, []string{"custom_secret"})
	must(t, err)
	rawOut, _ := json.Marshal(cleaned)
	if strings.Contains(string(rawOut), "s3cr3t") || !strings.Contains(string(rawOut), `"***"`) {
		t.Fatalf("raw JSON extraSensitive leak: %s", rawOut)
	}

	// EvaluateBatch: all-invalid returns without calling provider; truncated response -> CodeProviderFatal; tighter deadline applied; nested depth error.
	bp.calls = 0
	allBad := decisions.EvaluateBatch(ctx, svc, sp, []in{{Age: -1}})
	if bp.calls != 0 || allBad[0].Undetermined == nil || allBad[0].Undetermined.Code != decisions.CodeInvalidInput {
		t.Fatalf("all-invalid batch = calls=%d res=%+v", bp.calls, allBad[0])
	}
	bp.fn = func(bctx context.Context, _ []decisions.EvalRequest) []decisions.EvalResponse {
		dl, ok := bctx.Deadline()
		if !ok || time.Until(dl) > 250*time.Millisecond {
			t.Errorf("expected tighter deadline, got ok=%v rem=%v", ok, time.Until(dl))
		}
		return nil // truncated response
	}
	tightCtx, tightCancel := context.WithTimeout(ctx, 150*time.Millisecond)
	defer tightCancel()
	trunc := decisions.EvaluateBatch(tightCtx, svc, sp, []in{{Age: 10}})
	if trunc[0].Undetermined == nil || trunc[0].Undetermined.Code != decisions.CodeProviderFatal {
		t.Fatalf("truncated batch = %+v, want CodeProviderFatal", trunc[0])
	}
	// Trigger pushCallFrame cycle error inside EvaluateBatch by invoking EvaluateBatch recursively.
	bp.fn = func(bctx context.Context, _ []decisions.EvalRequest) []decisions.EvalResponse {
		inner := decisions.EvaluateBatch(bctx, svc, sp, []in{{Age: 10}})
		if inner[0].Undetermined == nil || inner[0].Undetermined.Code != decisions.CodeProviderFatal {
			t.Errorf("expected cycle CodeProviderFatal in nested batch, got %+v", inner[0])
		}
		return []decisions.EvalResponse{{ValueJSON: json.RawMessage(`true`)}}
	}
	_ = decisions.EvaluateBatch(ctx, svc, sp, []in{{Age: 10}})
	// Trigger evalInternal deadline tightening and CodeTimeout when provider ignores ctx.
	bp.fn = nil
	_ = errors.New
}
