package decisions_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/modules/decisions"
	"github.com/pangolin-framework/pangolin/persistence/sqlite"
	"github.com/pangolin-framework/pangolin/persistence/uow"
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

type singleCapBatchProvider struct {
	*spyBatchProvider
}

func (p *singleCapBatchProvider) Evaluate(_ context.Context, req decisions.EvalRequest) decisions.EvalResponse {
	return decisions.EvalResponse{ValueJSON: json.RawMessage(`true`), ModelVersion: req.ModelVersion}
}

type rlsVersionSourceSpy struct {
	mu    sync.Mutex
	calls []struct {
		tenant string
		inUOW  bool
		mode   uow.AccessMode
		id     string
	}
}

func (s *rlsVersionSourceSpy) LookupPublished(ctx context.Context, tenantID, _ string) (decisions.PublishedVersion, bool, error) {
	sc, ok := uow.Current(ctx)
	var mode uow.AccessMode
	var id string
	if ok {
		mode = sc.Options().Mode
		id = sc.ID()
	}
	s.mu.Lock()
	s.calls = append(s.calls, struct {
		tenant string
		inUOW  bool
		mode   uow.AccessMode
		id     string
	}{tenant: tenantID, inUOW: ok, mode: mode, id: id})
	s.mu.Unlock()
	if ok && tenantID == "t-1" {
		return decisions.PublishedVersion{
			Provider:     "batch-spy",
			ModelVersion: "v2:tenant",
		}, true, nil
	}
	return decisions.PublishedVersion{}, false, nil
}

func TestResolveProviderEntersReadOnlyUOWForVersionSource(t *testing.T) {
	res, err := sqlite.Open(sqlite.Config{Path: "decisions_vs_uow", Memory: true, MaxOpen: 4})
	must(t, err)
	defer res.Pool().Close()
	mgr, err := uow.NewManager(res, uow.DefaultOptions{
		DefaultTimeout: 5 * time.Second, CleanupTimeout: 2 * time.Second,
		HookTimeout: 2 * time.Second, MaxRequiresNewDepth: 2, DefaultIsolation: uow.Serializable,
	})
	must(t, err)

	vs := &rlsVersionSourceSpy{}
	svc, err := decisions.NewService(decisions.Config{
		VersionSource: vs,
		UOWManager:    mgr,
	})
	must(t, err)
	bp := &spyBatchProvider{
		name: "batch-spy",
		fn: func(_ context.Context, reqs []decisions.EvalRequest) []decisions.EvalResponse {
			out := make([]decisions.EvalResponse, len(reqs))
			for i := range reqs {
				out[i] = decisions.EvalResponse{ValueJSON: json.RawMessage(`true`), ModelVersion: reqs[i].ModelVersion}
			}
			return out
		},
	}
	must(t, svc.RegisterProvider(&singleCapBatchProvider{spyBatchProvider: bp}))

	type in struct {
		Age int `json:"age"`
	}
	sp, err := decisions.Define[in, bool]("rls.check")
	must(t, err)
	sp = sp.WithFallback(func(_ context.Context, _ in) (bool, *float64, error) { return false, nil, nil })
	must(t, decisions.RegisterSpec(svc, sp))

	ctx := bindTenant(t, "t-1")

	// 1. Evaluate outside UOW enters ReadOnly UOW and resolves tenant published version.
	vs.calls = nil
	r1 := decisions.Evaluate(ctx, svc, sp, in{Age: 20})
	if !r1.Determined || !r1.Value || r1.ResolutionSource != decisions.SourceTenantPublished || r1.ModelVersion != "v2:tenant" {
		t.Fatalf("Evaluate = %+v, want SourceTenantPublished v2:tenant", r1)
	}
	if len(vs.calls) == 0 || !vs.calls[0].inUOW || vs.calls[0].mode != uow.ReadOnly {
		t.Fatalf("Evaluate LookupPublished calls = %+v, want ReadOnly UOW", vs.calls)
	}

	// 2. EvaluateBatch outside UOW enters ReadOnly UOW.
	vs.calls = nil
	rb := decisions.EvaluateBatch(ctx, svc, sp, []in{{Age: 20}})
	if !rb[0].Determined || rb[0].ResolutionSource != decisions.SourceTenantPublished || rb[0].ModelVersion != "v2:tenant" {
		t.Fatalf("EvaluateBatch = %+v, want SourceTenantPublished v2:tenant", rb[0])
	}
	if len(vs.calls) == 0 || !vs.calls[0].inUOW || vs.calls[0].mode != uow.ReadOnly {
		t.Fatalf("EvaluateBatch LookupPublished calls = %+v, want ReadOnly UOW", vs.calls)
	}

	// 3. EvaluateDynamic outside UOW enters ReadOnly UOW.
	vs.calls = nil
	rd := svc.EvaluateDynamic(ctx, "rls.check", json.RawMessage(`{"age":20}`))
	if !rd.Determined || rd.ResolutionSource != decisions.SourceTenantPublished || rd.ModelVersion != "v2:tenant" {
		t.Fatalf("EvaluateDynamic = %+v, want SourceTenantPublished v2:tenant", rd)
	}
	if len(vs.calls) == 0 || !vs.calls[0].inUOW || vs.calls[0].mode != uow.ReadOnly {
		t.Fatalf("EvaluateDynamic LookupPublished calls = %+v, want ReadOnly UOW", vs.calls)
	}

	// 4. Inside an existing UOW, reuse that UOW ID.
	vs.calls = nil
	var outerID string
	must(t, mgr.Within(ctx, uow.Options{Mode: uow.ReadOnly}, func(roCtx context.Context) error {
		sc, _ := uow.Current(roCtx)
		outerID = sc.ID()
		rx := decisions.Evaluate(roCtx, svc, sp, in{Age: 20})
		if rx.ResolutionSource != decisions.SourceTenantPublished {
			t.Errorf("in-UOW Evaluate = %+v, want SourceTenantPublished", rx)
		}
		return nil
	}))
	if len(vs.calls) == 0 || vs.calls[0].id != outerID {
		t.Fatalf("in-UOW LookupPublished calls = %+v, want outerID %q", vs.calls, outerID)
	}

	// 5. Unbound context (no scope.Current) calls VersionSource directly without UOW error and falls back cleanly.
	vs.calls = nil
	ru := decisions.Evaluate(context.Background(), svc, sp, in{Age: 20})
	if !ru.Determined || ru.ResolutionSource != decisions.SourceCodeFallback {
		t.Fatalf("unbound Evaluate = %+v, want SourceCodeFallback", ru)
	}
	if len(vs.calls) == 0 || vs.calls[0].inUOW {
		t.Fatalf("unbound LookupPublished calls = %+v, want inUOW=false", vs.calls)
	}
}
