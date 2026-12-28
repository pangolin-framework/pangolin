package decisions_test

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/modules/decisions"
	"github.com/pangolin-framework/pangolin/security/scope"
)

type memErrProv struct {
	name string
	fn   func(context.Context, decisions.EvalRequest) decisions.EvalResponse
}

func (p memErrProv) Name() string { return p.name }
func (p memErrProv) Capabilities() decisions.ProviderCapabilities {
	return decisions.ProviderCapabilities{SupportsConfidence: true, SupportsDynamic: true}
}
func (p memErrProv) ValidateDeclaration(decisions.Declaration) error { return nil }
func (p memErrProv) Evaluate(ctx context.Context, req decisions.EvalRequest) decisions.EvalResponse {
	return p.fn(ctx, req)
}

func bindCovScope(t *testing.T, tenant string) context.Context {
	t.Helper()
	idFn := func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{Kind: "user", ID: "alice"}, tenant, true
	}
	reg, _ := scope.NewRegistry(idFn, scope.TenantScopeProvider{Identity: idFn})
	c, _ := reg.Bind(context.Background(), scope.ScopeRef{TenantID: tenant, Kind: "tenant", ID: tenant})
	return c
}

func TestDecisionsCoverageModuleRedactLogsAndBatch(t *testing.T) {
	ctx := context.Background()
	clk := clock.NewFake(time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC))
	memLog := decisions.NewMemoryLogStore()
	svc, err := decisions.NewService(decisions.Config{
		Clock: clk, LogStore: memLog, DefaultTimeout: time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}
	mod := decisions.NewModule(svc)
	if err := mod.Start(ctx); err != nil {
		t.Fatal(err)
	}
	var nilMod *decisions.Module
	if err := nilMod.Start(ctx); !errors.Is(err, decisions.ErrInvalid) {
		t.Fatalf("nil module Start err = %v", err)
	}
	var nilUR *decisions.UndeterminedReason
	if nilUR.Error() != "" || nilUR.Unwrap() != nil {
		t.Fatal("nil UndeterminedReason mismatch")
	}
	ur := &decisions.UndeterminedReason{Code: decisions.CodeTimeout, Message: "timed out", Cause: errors.New("root")}
	if ur.Error() == "" || ur.Unwrap() == nil {
		t.Fatal("UndeterminedReason mismatch")
	}
	if (&decisions.UndeterminedReason{Code: decisions.CodeGeneral}).Error() != string(decisions.CodeGeneral) {
		t.Fatal("UndeterminedReason empty message mismatch")
	}

	type nested struct {
		Password string         `json:"password"`
		Blob     []byte         `json:"blob"`
		Keep     string         `json:"keep"`
		Tags     []string       `json:"tags"`
		IntMap   map[int]string `json:"int_map"`
		Ptr      *string        `json:"ptr"`
		Extra    string         `json:"custom_secret"`
		Hidden   string         `json:"-"`
	}
	okVal := "visible"
	rv, err := decisions.RedactValue(nested{
		Password: "secret", Blob: []byte{1, 2, 3}, Keep: "ok",
		Tags: []string{"a"}, IntMap: map[int]string{1: "one"}, Ptr: &okVal, Extra: "hide",
	}, []string{"custom_secret"})
	if err != nil {
		t.Fatal(err)
	}
	rawRV, _ := json.Marshal(rv)
	if len(rawRV) < 10 {
		t.Fatalf("unexpected RedactValue output: %s", rawRV)
	}
	// Malformed JSON falls back to digest object rather than leaking raw input.
	rj, err := decisions.RedactJSON(json.RawMessage(`{invalid`), nil)
	if err != nil || len(rj) == 0 {
		t.Fatalf("RedactJSON malformed = (%s, %v)", rj, err)
	}
	if out, err := decisions.RedactJSON(nil, nil); err != nil || out != nil {
		t.Fatalf("RedactJSON nil = (%v, %v)", out, err)
	}

	// Register providers and specs, exercise EvaluateBatch, EvaluateDynamic, Declaration, Validate.
	_ = svc.RegisterProvider(memErrProv{name: "p1", fn: func(_ context.Context, _ decisions.EvalRequest) decisions.EvalResponse {
		c := 0.9
		return decisions.EvalResponse{ValueJSON: json.RawMessage(`true`), Confidence: &c, ModelVersion: "v1"}
	}})
	if err := svc.RegisterProvider(nil); !errors.Is(err, decisions.ErrInvalid) {
		t.Fatalf("nil provider err = %v", err)
	}
	spec, err := decisions.Define[struct {
		X int `json:"x"`
	}, bool]("cov.batch",
		decisions.WithProvider("p1"),
		decisions.WithDescription("batch test"),
		decisions.WithMinConfidence(0.5),
		decisions.WithLogPolicy(decisions.LogAll),
		decisions.WithTimeout(2*time.Second),
		decisions.WithSensitiveFields("secret"),
	)
	if err != nil {
		t.Fatal(err)
	}
	if err := decisions.RegisterSpec(svc, spec); err != nil {
		t.Fatal(err)
	}
	if _, ok := svc.Declaration("cov.batch"); !ok {
		t.Fatal("missing declaration")
	}
	if _, ok := svc.Declaration("nope"); ok {
		t.Fatal("unexpected declaration")
	}
	if err := decisions.RegisterSpec(svc, spec); !errors.Is(err, decisions.ErrConflict) {
		t.Fatalf("dup spec err = %v", err)
	}
	aCtx := bindCovScope(t, "t-cov")
	batch := decisions.EvaluateBatch(aCtx, svc, spec, []struct {
		X int `json:"x"`
	}{{X: 1}, {X: 2}})
	if len(batch) != 2 || !batch[0].IsDetermined() || !batch[1].IsDetermined() {
		t.Fatalf("unexpected batch: %+v", batch)
	}
	if batch[0].Err() != nil || !batch[0].ValueOr(false) {
		t.Fatal("unexpected Result helper values")
	}
	dyn := svc.EvaluateDynamic(aCtx, "missing.dec", json.RawMessage(`{}`))
	if dyn.Determined || dyn.Undetermined == nil {
		t.Fatalf("expected undetermined dynamic result: %+v", dyn)
	}
	det := true
	logs, err := memLog.ListLogs(aCtx, decisions.LogFilter{DecisionName: "cov.batch", DeterminedOnly: &det, Limit: 1, Offset: 0})
	if err != nil || len(logs) != 1 {
		t.Fatalf("ListLogs = (%+v, %v)", logs, err)
	}
	if got, ok, err := memLog.GetLog(aCtx, logs[0].DecisionID); err != nil || !ok || got.DecisionID != logs[0].DecisionID {
		t.Fatalf("GetLog = (%+v, %v, %v)", got, ok, err)
	}
	if _, ok, _ := memLog.GetLog(aCtx, "nope"); ok {
		t.Fatal("unexpected log hit")
	}
	var gotErr error
	w := decisions.NewAsyncLogWriter(memLog, nil, 4, func(e error) { gotErr = e })
	w.Start()
	w.Start()
	if !w.Enqueue(aCtx, decisions.DecisionLogRecord{DecisionID: "aw-1", DecisionName: "cov.batch", CreatedAt: clk.Now()}) {
		t.Fatal("expected Enqueue true")
	}
	if err := w.Close(ctx); err != nil {
		t.Fatalf("AsyncLogWriter.Close: %v", err)
	}
	if w.Enqueue(aCtx, decisions.DecisionLogRecord{DecisionID: "aw-2", DecisionName: "cov.batch"}) {
		t.Fatal("expected Enqueue false after close")
	}
	_ = gotErr
}
