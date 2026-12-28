package decisions_test

import (
	"context"
	"encoding/json"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/modules/decisions"
	"github.com/pangolin-framework/pangolin/persistence/sqlite"
	"github.com/pangolin-framework/pangolin/persistence/uow"
)

type errLogStore struct{ err error }

func (e errLogStore) InsertLog(context.Context, decisions.DecisionLogRecord) error { return e.err }
func (e errLogStore) GetLog(context.Context, string) (decisions.DecisionLogRecord, bool, error) {
	return decisions.DecisionLogRecord{}, false, e.err
}
func (e errLogStore) ListLogs(context.Context, decisions.LogFilter) ([]decisions.DecisionLogRecord, error) {
	return nil, e.err
}

type failingBatchProv struct {
	name string
	caps decisions.ProviderCapabilities
	val  error
}

func (f failingBatchProv) Name() string                                 { return f.name }
func (f failingBatchProv) Capabilities() decisions.ProviderCapabilities { return f.caps }
func (f failingBatchProv) ValidateDeclaration(decisions.Declaration) error {
	return f.val
}
func (f failingBatchProv) Evaluate(context.Context, decisions.EvalRequest) decisions.EvalResponse {
	return decisions.EvalResponse{Undetermined: &decisions.UndeterminedReason{Code: decisions.CodeProviderFatal, Message: "fatal"}}
}
func (f failingBatchProv) EvaluateBatch(_ context.Context, reqs []decisions.EvalRequest) []decisions.EvalResponse {
	out := make([]decisions.EvalResponse, len(reqs))
	for i := range reqs {
		out[i] = decisions.EvalResponse{ValueJSON: json.RawMessage(`true`), ModelVersion: "bv1"}
	}
	return out
}

func TestDecisionsExtraCoverage(t *testing.T) {
	ctx := context.Background()
	clk := clock.NewFake(time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC))

	// ValidDottedName & UndeterminedCode.Valid & Result helpers.
	if decisions.ValidDottedName("") || decisions.ValidDottedName("Bad.Name") {
		t.Fatal("expected invalid dotted names rejected")
	}
	if !decisions.CodeTimeout.Valid() || decisions.UndeterminedCode("nope").Valid() {
		t.Fatal("UndeterminedCode.Valid mismatch")
	}
	var failRes decisions.Result[bool]
	if failRes.ValueOr(true) != true || failRes.Err() == nil {
		t.Fatal("Result undetermined helper mismatch")
	}
	if (&decisions.Result[bool]{Undetermined: &decisions.UndeterminedReason{Code: decisions.CodeTimeout}}).Err() == nil {
		t.Fatal("expected error")
	}

	// RedactValue across binary attachment, nested slices, arrays, pointers, nil, and non-string map keys.
	var nilPtr *string
	rawBin := decisions.BinaryAttachment{Name: "f.bin", ContentType: "application/octet-stream", Data: []byte{1, 2, 3, 4}}
	type complexIn struct {
		NilPtr *string                    `json:"nil_ptr"`
		Att    decisions.BinaryAttachment `json:"att"`
		Arr    [2]string                  `json:"arr"`
		MapK   map[uint]string            `json:"map_k"`
		MapAny map[string]any             `json:"map_any"`
		Skip   string                     `json:"-"`
		Priv   string
	}
	if _, err := decisions.RedactValue(complexIn{
		NilPtr: nilPtr, Att: rawBin, Arr: [2]string{"a", "b"},
		MapK: map[uint]string{7: "seven"}, MapAny: map[string]any{"token": "xyz", "ok": 42, "nested": []any{map[string]any{"api_key": "k"}}},
	}, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := decisions.RedactValue(nil, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := decisions.RedactJSON(json.RawMessage(`{"token":"secret","arr":[{"password":"p","x":1}]}`), nil); err != nil {
		t.Fatal(err)
	}

	// Service.Validate error paths: missing provider, missing batch/binary cap, ValidateDeclaration error.
	svcBad, _ := decisions.NewService(decisions.Config{Clock: clk})
	_ = svcBad.RegisterProvider(failingBatchProv{name: "weak", caps: decisions.ProviderCapabilities{}})
	_ = svcBad.RegisterProvider(failingBatchProv{name: "badval", val: errors.New("bad decl")})
	sMiss, _ := decisions.Define[struct{}, bool]("d.miss", decisions.WithProvider("missing"))
	sBatch, _ := decisions.Define[struct{}, bool]("d.batch", decisions.WithProvider("weak"), decisions.WithRequireBatch())
	sBin, _ := decisions.Define[struct{}, bool]("d.bin", decisions.WithProvider("weak"), decisions.WithRequireBinary())
	sVal, _ := decisions.Define[struct{}, bool]("d.val", decisions.WithProvider("badval"))
	_ = decisions.RegisterSpec(svcBad, sMiss)
	_ = decisions.RegisterSpec(svcBad, sBatch)
	_ = decisions.RegisterSpec(svcBad, sBin)
	_ = decisions.RegisterSpec(svcBad, sVal)
	if err := svcBad.Validate(); err == nil {
		t.Fatal("expected Validate error aggregating missing provider/caps/decl")
	}

	// Evaluate edge cases: nil ctx, canceled ctx, invalid input schema, malformed JSON, provider override,
	// missing provider override, resolver error, version source error, LogNone / LogUndeterminedOnly.
	memLog := decisions.NewMemoryLogStore()
	svc, _ := decisions.NewService(decisions.Config{
		Clock: clk, LogStore: memLog,
		ModelResolver: &mapResolver{err: errors.New("resolver down")},
	})
	_ = svc.RegisterProvider(failingBatchProv{name: "fb", caps: decisions.ProviderCapabilities{SupportsBatch: true, SupportsConfidence: true}})
	sp, _ := decisions.Define[struct {
		Age int `json:"age"`
	}, bool]("d.edge", decisions.WithProvider("fb"), decisions.WithLogPolicy(decisions.LogUndeterminedOnly))
	_ = decisions.RegisterSpec(svc, sp)
	aCtx := bindCovScope(t, "t-e")
	if r := svc.EvaluateDynamic(nil, "d.edge", nil); r.Determined {
		t.Fatal("expected undetermined on nil ctx")
	}
	cctx, cancel := context.WithCancel(aCtx)
	cancel()
	if r := svc.EvaluateDynamic(cctx, "d.edge", json.RawMessage(`{"age":1}`)); r.Undetermined == nil || r.Undetermined.Code != decisions.CodeTimeout {
		t.Fatalf("expected timeout on canceled ctx, got %+v", r)
	}
	if r := svc.EvaluateDynamic(aCtx, "d.edge", json.RawMessage(`{bad`)); r.Undetermined == nil || r.Undetermined.Code != decisions.CodeParseError {
		t.Fatalf("expected parse error, got %+v", r)
	}
	if r := svc.EvaluateDynamic(aCtx, "d.edge", json.RawMessage(`{"age":"oops"}`)); r.Undetermined == nil || r.Undetermined.Code != decisions.CodeInvalidInput {
		t.Fatalf("expected invalid input, got %+v", r)
	}
	if r := svc.EvaluateDynamic(aCtx, "d.edge", json.RawMessage(`{"age":10}`)); r.Undetermined == nil || r.Undetermined.Code != decisions.CodeProviderUnavailable {
		t.Fatalf("expected resolver error, got %+v", r)
	}
	if r := svc.EvaluateDynamic(aCtx, "d.edge", json.RawMessage(`{"age":10}`), decisions.EvalOptions{ProviderOverride: "nope"}); r.Undetermined == nil || r.Undetermined.Code != decisions.CodeProviderUnavailable {
		t.Fatalf("expected missing override error, got %+v", r)
	}
	if r := svc.EvaluateDynamic(aCtx, "d.edge", json.RawMessage(`{"age":10}`), decisions.EvalOptions{ProviderOverride: "fb", ModelVersionOverride: "m1"}); r.Undetermined == nil || r.Undetermined.Code != decisions.CodeProviderFatal {
		t.Fatalf("expected provider fatal, got %+v", r)
	}
	// EvaluateBatch using BatchProvider!
	res, _ := sqlite.Open(sqlite.Config{Path: ":memory:", MaxOpen: 1})
	defer func() { _ = res.Pool().Close() }()
	mgr, _ := uow.NewManager(res, uow.DefaultOptions{
		DefaultTimeout: 5 * time.Second, CleanupTimeout: 2 * time.Second, HookTimeout: 2 * time.Second,
		MaxRequiresNewDepth: 4, DefaultIsolation: uow.Serializable,
	})
	svcBatch, _ := decisions.NewService(decisions.Config{Clock: clk, LogStore: memLog, UOWManager: mgr})
	_ = svcBatch.RegisterProvider(failingBatchProv{name: "fb", caps: decisions.ProviderCapabilities{SupportsBatch: true}})
	_ = decisions.RegisterSpec(svcBatch, sp)
	out := decisions.EvaluateBatch(aCtx, svcBatch, sp, []struct {
		Age int `json:"age"`
	}{{Age: 1}, {Age: 2}})
	if len(out) != 2 || !out[0].IsDetermined() {
		t.Fatalf("BatchProvider failed: %+v", out)
	}
	// Evaluate inside RW UOW schedules OnRootDisposed log callback cleanly.
	_ = mgr.Within(aCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
		_ = svcBatch.EvaluateDynamic(txCtx, "d.edge", json.RawMessage(`{"age":5}`), decisions.EvalOptions{ProviderOverride: "fb"})
		return nil
	})
	// MemoryLogStore unscoped & duplicate & AsyncLogWriter full queue + error hook.
	if err := memLog.InsertLog(ctx, decisions.DecisionLogRecord{DecisionID: "x"}); err == nil {
		t.Fatal("expected scope denied")
	}
	if _, _, err := memLog.GetLog(ctx, "x"); err == nil {
		t.Fatal("expected scope denied")
	}
	if _, err := memLog.ListLogs(ctx, decisions.LogFilter{}); err == nil {
		t.Fatal("expected scope denied")
	}
	var errCount atomic.Int32
	aw := decisions.NewAsyncLogWriter(errLogStore{err: errors.New("write fail")}, nil, 1, func(error) { errCount.Add(1) })
	aw.Start()
	aw.Enqueue(aCtx, decisions.DecisionLogRecord{DecisionID: "1", DecisionName: "x"})
	aw.Enqueue(aCtx, decisions.DecisionLogRecord{DecisionID: "2", DecisionName: "x"})
	aw.Enqueue(aCtx, decisions.DecisionLogRecord{DecisionID: "3", DecisionName: "x"})
	if err := aw.Close(ctx); err != nil {
		t.Fatal(err)
	}
	// Every enqueue either overflows the queue or reaches the failing store.
	if got := errCount.Load(); got != 3 {
		t.Fatalf("error callbacks = %d, want 3", got)
	}
	// Nil service EvaluateBatch/EvaluateDynamic safety.
	var nilSvc *decisions.Service
	if nilSvc.EvaluateDynamic(aCtx, "x", nil).Determined {
		t.Fatal("expected undetermined on nil service")
	}
	if b := decisions.EvaluateBatch(aCtx, nilSvc, sp, []struct {
		Age int `json:"age"`
	}{{Age: 1}}); len(b) != 1 || b[0].IsDetermined() {
		t.Fatal("expected undetermined batch on nil service")
	}
}
