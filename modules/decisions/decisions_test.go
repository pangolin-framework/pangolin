package decisions_test

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/modules/decisions"
	"github.com/pangolin-framework/pangolin/security/scope"
)

type stubProvider struct {
	name string
	caps decisions.ProviderCapabilities
	val  func(decisions.Declaration) error
	eval func(context.Context, decisions.EvalRequest) decisions.EvalResponse
}

func (p *stubProvider) Name() string                                 { return p.name }
func (p *stubProvider) Capabilities() decisions.ProviderCapabilities { return p.caps }
func (p *stubProvider) ValidateDeclaration(d decisions.Declaration) error {
	if p.val != nil {
		return p.val(d)
	}
	return nil
}
func (p *stubProvider) Evaluate(ctx context.Context, req decisions.EvalRequest) decisions.EvalResponse {
	return p.eval(ctx, req)
}

type stubBatchProvider struct {
	stubProvider
	batchFn func(context.Context, []decisions.EvalRequest) []decisions.EvalResponse
}

func (p *stubBatchProvider) EvaluateBatch(ctx context.Context, reqs []decisions.EvalRequest) []decisions.EvalResponse {
	return p.batchFn(ctx, reqs)
}

type mapResolver struct {
	mu   sync.RWMutex
	data map[string]decisions.ModelSelection
	err  error
}

func (r *mapResolver) ResolveModel(_ context.Context, tenant, name string) (decisions.ModelSelection, bool, error) {
	if r.err != nil {
		return decisions.ModelSelection{}, false, r.err
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	sel, ok := r.data[tenant+":"+name]
	return sel, ok, nil
}

type mapVersions struct {
	data map[string]decisions.PublishedVersion
	err  error
}

func (v *mapVersions) LookupPublished(_ context.Context, tenant, name string) (decisions.PublishedVersion, bool, error) {
	if v.err != nil {
		return decisions.PublishedVersion{}, false, v.err
	}
	pv, ok := v.data[tenant+":"+name]
	return pv, ok, nil
}

func bindTenant(t *testing.T, tenant string) context.Context {
	t.Helper()
	idFn := func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{Kind: "user", ID: "u-1"}, tenant, true
	}
	reg, err := scope.NewRegistry(idFn, scope.TenantScopeProvider{Identity: idFn})
	if err != nil {
		t.Fatal(err)
	}
	ctx, err := reg.Bind(context.Background(), scope.ScopeRef{TenantID: tenant, Kind: "tenant", ID: tenant})
	if err != nil {
		t.Fatal(err)
	}
	return ctx
}

type creditInput struct {
	Amount   int    `json:"amount"`
	Password string `json:"password"`
	Custom   string `json:"custom_secret" decision:"sensitive"`
	Photo    []byte `json:"photo,omitempty"`
}

type creditOutput struct {
	Tier string `json:"tier"`
}

func TestDecisionsThreeStateConfidenceResolutionAndRedaction(t *testing.T) {
	ctx := bindTenant(t, "t-1")
	clk := clock.NewFake(time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC))
	logStore := decisions.NewMemoryLogStore()
	prov := &stubBatchProvider{
		stubProvider: stubProvider{
			name: "stub",
			caps: decisions.ProviderCapabilities{SupportsBatch: true, SupportsConfidence: true, SupportsBinary: true},
			eval: func(_ context.Context, req decisions.EvalRequest) decisions.EvalResponse {
				var in creditInput
				if err := json.Unmarshal(req.InputJSON, &in); err != nil {
					return decisions.EvalResponse{Undetermined: &decisions.UndeterminedReason{Code: decisions.CodeInvalidInput, Message: err.Error()}}
				}
				if in.Amount == -1 {
					conf := 0.2
					return decisions.EvalResponse{ValueJSON: json.RawMessage(`{"tier":"low"}`), Confidence: &conf}
				}
				if in.Amount == -2 {
					bad := math.NaN()
					return decisions.EvalResponse{ValueJSON: json.RawMessage(`{"tier":"nan"}`), Confidence: &bad}
				}
				if in.Amount == -3 {
					return decisions.EvalResponse{ValueJSON: json.RawMessage(`{"wrong":1}`)}
				}
				conf := 0.9
				if in.Amount >= 1000 {
					return decisions.EvalResponse{ValueJSON: json.RawMessage(`{"tier":"gold"}`), Confidence: &conf}
				}
				return decisions.EvalResponse{ValueJSON: json.RawMessage(`{"tier":"std"}`), Confidence: &conf}
			},
		},
		batchFn: func(_ context.Context, reqs []decisions.EvalRequest) []decisions.EvalResponse {
			out := make([]decisions.EvalResponse, len(reqs))
			conf := 0.95
			for i := range reqs {
				out[i] = decisions.EvalResponse{ValueJSON: json.RawMessage(`{"tier":"batch"}`), Confidence: &conf}
			}
			return out
		},
	}

	resolver := &mapResolver{data: map[string]decisions.ModelSelection{
		"t-res:credit.tier": {Provider: "stub", ModelVersion: "v-resolver"},
	}}
	versions := &mapVersions{data: map[string]decisions.PublishedVersion{
		"t-ten:credit.tier":                     {Provider: "stub", ModelVersion: "v-tenant"},
		decisions.HostTenantID + ":credit.tier": {Provider: "stub", ModelVersion: "v-host"},
	}}

	svc, err := decisions.NewService(decisions.Config{
		Clock:         clk,
		LogStore:      logStore,
		ModelResolver: resolver,
		VersionSource: versions,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.RegisterProvider(prov); err != nil {
		t.Fatal(err)
	}
	spec, err := decisions.Define[creditInput, creditOutput](
		"credit.tier",
		decisions.WithProvider("stub"),
		decisions.WithMinConfidence(0.7),
		decisions.WithLogPolicy(decisions.LogAll),
		decisions.WithRequireBatch(),
		decisions.WithRequireBinary(),
		decisions.WithSensitiveFields("extra_key"),
	)
	if err != nil {
		t.Fatal(err)
	}
	spec = spec.WithFallback(func(_ context.Context, in creditInput) (creditOutput, *float64, error) {
		c := 1.0
		return creditOutput{Tier: "fb"}, &c, nil
	})
	if err := decisions.RegisterSpec(svc, spec); err != nil {
		t.Fatal(err)
	}
	mod := decisions.NewModule(svc)
	if err := mod.Start(ctx); err != nil {
		t.Fatalf("module Start: %v", err)
	}

	// Determined + redaction verification
	res := decisions.Evaluate(ctx, svc, spec, creditInput{
		Amount:   2000,
		Password: "super-secret-password",
		Custom:   "hidden-custom",
		Photo:    []byte("raw-image-bytes"),
	})
	if !res.IsDetermined() || res.Value.Tier != "gold" || res.Err() != nil {
		t.Fatalf("unexpected res: %+v", res)
	}
	rec, ok, err := logStore.GetLog(ctx, res.DecisionID)
	if err != nil || !ok {
		t.Fatalf("log missing: ok=%v err=%v", ok, err)
	}
	inStr := string(rec.InputRedacted)
	if strings.Contains(inStr, "super-secret-password") || strings.Contains(inStr, "hidden-custom") || strings.Contains(inStr, "raw-image-bytes") {
		t.Fatalf("sensitive data leaked in log: %s", inStr)
	}
	if !strings.Contains(inStr, `"***"`) || !strings.Contains(inStr, `"sha256"`) || !strings.Contains(inStr, `"length":15`) {
		t.Fatalf("expected redaction masks and binary digest: %s", inStr)
	}

	// Low confidence -> Undetermined(CodeLowConfidence)
	low := decisions.Evaluate(ctx, svc, spec, creditInput{Amount: -1})
	if low.IsDetermined() || low.Undetermined == nil || low.Undetermined.Code != decisions.CodeLowConfidence {
		t.Fatalf("expected low confidence, got %+v", low)
	}
	if low.ValueOr(creditOutput{Tier: "manual"}).Tier != "manual" {
		t.Fatal("ValueOr did not return fallback on undetermined")
	}
	// NaN confidence -> CodeParseError
	nanRes := decisions.Evaluate(ctx, svc, spec, creditInput{Amount: -2})
	if !nanRes.IsUndetermined() || nanRes.Undetermined.Code != decisions.CodeParseError {
		t.Fatalf("expected parse_error for NaN confidence, got %+v", nanRes)
	}
	// Schema mismatch -> CodeTypeMismatch
	badOut := decisions.Evaluate(ctx, svc, spec, creditInput{Amount: -3})
	if !badOut.IsUndetermined() || badOut.Undetermined.Code != decisions.CodeTypeMismatch {
		t.Fatalf("expected type_mismatch, got %+v", badOut)
	}

	// Version resolution precedence: ModelResolver > tenant > host
	r1 := decisions.Evaluate(bindTenant(t, "t-res"), svc, spec, creditInput{Amount: 100})
	if r1.ResolutionSource != decisions.SourceModelResolver || r1.ModelVersion != "v-resolver" {
		t.Fatalf("resolver precedence failed: %+v", r1)
	}
	r2 := decisions.Evaluate(bindTenant(t, "t-ten"), svc, spec, creditInput{Amount: 100})
	if r2.ResolutionSource != decisions.SourceTenantPublished || r2.ModelVersion != "v-tenant" {
		t.Fatalf("tenant precedence failed: %+v", r2)
	}
	r3 := decisions.Evaluate(bindTenant(t, "t-other"), svc, spec, creditInput{Amount: 100})
	if r3.ResolutionSource != decisions.SourceHostPublished || r3.ModelVersion != "v-host" {
		t.Fatalf("host precedence failed: %+v", r3)
	}

	// Batch evaluation path
	batch := decisions.EvaluateBatch(ctx, svc, spec, []creditInput{{Amount: 1}, {Amount: 2}})
	if len(batch) != 2 || !batch[0].IsDetermined() || batch[0].Value.Tier != "batch" {
		t.Fatalf("batch failed: %+v", batch)
	}

	// Dynamic evaluation path & ListLogs tenant isolation
	dyn := svc.EvaluateDynamic(ctx, "credit.tier", json.RawMessage(`{"amount":10,"password":"pw","custom_secret":"x"}`))
	if !dyn.Determined || !strings.Contains(string(dyn.ValueJSON), `"std"`) {
		t.Fatalf("EvaluateDynamic failed: %+v", dyn)
	}
	logs, err := logStore.ListLogs(ctx, decisions.LogFilter{DecisionName: "credit.tier", Limit: 10})
	if err != nil || len(logs) < 4 {
		t.Fatalf("ListLogs = (%d, %v)", len(logs), err)
	}
	otherLogs, err := logStore.ListLogs(bindTenant(t, "t-empty"), decisions.LogFilter{})
	if err != nil || len(otherLogs) != 0 {
		t.Fatalf("cross-tenant log leak: %+v %v", otherLogs, err)
	}
}

func TestDecisionsNestedCycleDepthAndStartupValidation(t *testing.T) {
	ctx := bindTenant(t, "t-1")
	svc, err := decisions.NewService(decisions.Config{MaxDepth: 3})
	if err != nil {
		t.Fatal(err)
	}
	var selfSpec decisions.Spec[struct{}, bool]
	selfSpec, err = decisions.Define[struct{}, bool]("loop.self")
	if err != nil {
		t.Fatal(err)
	}
	selfSpec = selfSpec.WithFallback(func(c context.Context, _ struct{}) (bool, *float64, error) {
		if decisions.CurrentCallID(c) == "" {
			t.Error("missing parent DecisionID in ambient frame")
		}
		nested := decisions.Evaluate(c, svc, selfSpec, struct{}{})
		if !nested.IsUndetermined() || !errors.Is(nested.Err(), decisions.ErrCycleDetected) {
			return false, nil, nested.Err()
		}
		return true, nil, nil
	})
	if err := decisions.RegisterSpec(svc, selfSpec); err != nil {
		t.Fatal(err)
	}
	res := decisions.Evaluate(ctx, svc, selfSpec, struct{}{})
	if !res.IsDetermined() || !res.Value {
		t.Fatalf("expected outer call to detect inner cycle and return true: %+v", res)
	}

	// Startup validation aggregates all errors.
	badSvc, _ := decisions.NewService(decisions.Config{})
	d1, _ := decisions.Define[struct{}, bool]("bad.one", decisions.WithProvider("missing-a"))
	d2, _ := decisions.Define[struct{}, bool]("bad.two")
	_ = decisions.RegisterSpec(badSvc, d1)
	_ = decisions.RegisterSpec(badSvc, d2)
	verr := badSvc.Validate()
	if verr == nil || !strings.Contains(verr.Error(), "bad.one") || !strings.Contains(verr.Error(), "bad.two") {
		t.Fatalf("expected aggregated startup errors, got %v", verr)
	}
}

func TestDecisionsAsyncLogWriterAndAllUndeterminedCodes(t *testing.T) {
	codes := []decisions.UndeterminedCode{
		decisions.CodeProviderUnavailable, decisions.CodeModelNotFound, decisions.CodeInvalidInput,
		decisions.CodeTypeMismatch, decisions.CodeParseError, decisions.CodeTimeout,
		decisions.CodeLowConfidence, decisions.CodeProviderFatal, decisions.CodeGeneral,
	}
	for _, c := range codes {
		if !c.Valid() {
			t.Fatalf("code %q should be valid", c)
		}
	}
	if decisions.UndeterminedCode("nope").Valid() {
		t.Fatal("unknown code should be invalid")
	}

	ctx := bindTenant(t, "t-async")
	store := decisions.NewMemoryLogStore()
	aw := decisions.NewAsyncLogWriter(store, nil, 16, nil)
	aw.Start()
	svc, err := decisions.NewService(decisions.Config{AsyncLogs: aw})
	if err != nil {
		t.Fatal(err)
	}
	spec, _ := decisions.Define[struct{ V int }, bool]("async.check")
	spec = spec.WithFallback(func(_ context.Context, in struct{ V int }) (bool, *float64, error) {
		return in.V > 0, nil, nil
	})
	_ = decisions.RegisterSpec(svc, spec)
	res := decisions.Evaluate(ctx, svc, spec, struct{ V int }{V: 1})
	if !res.IsDetermined() || !res.Value {
		t.Fatalf("unexpected res: %+v", res)
	}
	if err := aw.Close(ctx); err != nil {
		t.Fatalf("AsyncLogWriter Close: %v", err)
	}
	if _, ok, err := store.GetLog(ctx, res.DecisionID); err != nil || !ok {
		t.Fatalf("async log not drained: ok=%v err=%v", ok, err)
	}
}

func TestDecisionsInvalidNamesAndFallback(t *testing.T) {
	for _, bad := range []string{"", "UPPER", ".lead", "trail.", "a..b", strings.Repeat("a", 151)} {
		if decisions.ValidDottedName(bad) {
			t.Fatalf("expected invalid name %q", bad)
		}
	}
	if !decisions.ValidDottedName("credit.approval.tier-v1_a") {
		t.Fatal("expected valid dotted name")
	}
	raw, err := decisions.RedactJSON([]byte(`{"token":"abc","nested":{"api_key":"xyz","ok":1}}`), nil)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "abc") || strings.Contains(string(raw), "xyz") || !strings.Contains(string(raw), `"ok":1`) {
		t.Fatalf("RedactJSON failed: %s", string(raw))
	}
}
