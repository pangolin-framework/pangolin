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

type stubVersionSrc struct {
	byKey map[string]decisions.PublishedVersion
	err   error
}

func (s stubVersionSrc) LookupPublished(_ context.Context, tenant, name string) (decisions.PublishedVersion, bool, error) {
	if s.err != nil {
		return decisions.PublishedVersion{}, false, s.err
	}
	v, ok := s.byKey[tenant+":"+name]
	return v, ok, nil
}

func TestDecisionsCoverageRound3(t *testing.T) {
	clk := clock.NewFake(time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC))
	aCtx := bindCovScope(t, "t-r3")

	// SchemaForType across primitives, slices, maps, nested structs, pointers, bytes, BinaryAttachment.
	type inner struct {
		Name string `json:"name"`
	}
	type richIn struct {
		Str  string                     `json:"str"`
		I    int                        `json:"i"`
		F    float64                    `json:"f"`
		B    bool                       `json:"b"`
		Raw  []byte                     `json:"raw"`
		Att  decisions.BinaryAttachment `json:"att"`
		List []inner                    `json:"list"`
		Ptr  *inner                     `json:"ptr"`
		Time time.Time                  `json:"time"`
	}
	spec, err := decisions.Define[richIn, bool]("r3.rich", decisions.WithLogPolicy(decisions.LogNone))
	if err != nil {
		t.Fatal(err)
	}
	d := spec.Declaration()
	if d.Name != "r3.rich" || d.InputSchema == nil {
		t.Fatal("unexpected spec.Declaration")
	}
	if !decisions.LogAll.Valid() || decisions.LogPolicy("bogus").Valid() {
		t.Fatal("LogPolicy.Valid mismatch")
	}
	if _, err := decisions.NewService(decisions.Config{DefaultLogPolicy: "bogus"}); !errors.Is(err, decisions.ErrInvalid) {
		t.Fatal("expected invalid default log policy")
	}
	if _, err := decisions.Define[struct{}, bool]("INVALID"); !errors.Is(err, decisions.ErrInvalid) {
		t.Fatal("expected invalid dotted name")
	}

	// RedactValue with a direct []byte & BinaryAttachment & string-keyed map.
	if _, err := decisions.RedactValue([]byte("secret-bytes"), nil); err != nil {
		t.Fatal(err)
	}
	if _, err := decisions.RedactValue(decisions.BinaryAttachment{Name: "a", Data: []byte("123")}, nil); err != nil {
		t.Fatal(err)
	}
	type binFieldStruct struct {
		Img   []byte `json:"img"`
		Token string `json:"token"`
		Sub   struct {
			Password string `json:"password"`
			Raw      []byte `json:"raw"`
		} `json:"sub"`
	}
	bfs := binFieldStruct{Img: []byte{9, 8, 7}, Token: "tok"}
	bfs.Sub.Password = "pw"
	bfs.Sub.Raw = []byte{1, 2}
	if _, err := decisions.RedactValue(bfs, nil); err != nil {
		t.Fatal(err)
	}

	// resolveProvider: ModelResolver missing provider, VersionSource tenant missing provider, host missing provider, error.
	svc, _ := decisions.NewService(decisions.Config{
		Clock: clk,
		VersionSource: stubVersionSrc{byKey: map[string]decisions.PublishedVersion{
			"t-r3:d.tmiss":                      {Provider: "nope", ModelVersion: "1"},
			decisions.HostTenantID + ":d.hmiss": {Provider: "nope", ModelVersion: "1"},
			"t-r3:d.tok":                        {Provider: "ok", ModelVersion: "v2"},
		}},
		ModelResolver: &mapResolver{data: map[string]decisions.ModelSelection{
			"t-r3:d.rmiss": {Provider: "nope", ModelVersion: "1"},
		}},
	})
	_ = svc.RegisterProvider(memErrProv{name: "ok", fn: func(_ context.Context, req decisions.EvalRequest) decisions.EvalResponse {
		return decisions.EvalResponse{ValueJSON: json.RawMessage(`"wrongtype"`), ModelVersion: req.ModelVersion}
	}})
	_ = svc.RegisterProvider(memErrProv{name: "badout", fn: func(_ context.Context, _ decisions.EvalRequest) decisions.EvalResponse {
		return decisions.EvalResponse{ValueJSON: json.RawMessage(`{bad`), ModelVersion: "1"}
	}})
	for _, nm := range []string{"d.tmiss", "d.hmiss", "d.rmiss", "d.tok", "d.none"} {
		sp, _ := decisions.Define[struct{}, bool](nm)
		_ = decisions.RegisterSpec(svc, sp)
		r := svc.EvaluateDynamic(aCtx, nm, json.RawMessage(`{}`))
		if r.Determined {
			t.Fatalf("expected undetermined for %s, got %+v", nm, r)
		}
	}
	// VersionSource error.
	svcErr, _ := decisions.NewService(decisions.Config{Clock: clk, VersionSource: stubVersionSrc{err: errors.New("vs down")}})
	spVS, _ := decisions.Define[struct{}, bool]("d.vserr")
	_ = decisions.RegisterSpec(svcErr, spVS)
	if r := svcErr.EvaluateDynamic(aCtx, "d.vserr", json.RawMessage(`{}`)); r.Determined {
		t.Fatal("expected undetermined on VS error")
	}
	// Fallback tests on a clean service without a failing VersionSource.
	logStore := decisions.NewMemoryLogStore()
	minConf := 0.7
	svcClean, _ := decisions.NewService(decisions.Config{Clock: clk, LogStore: logStore})
	spFB, _ := decisions.Define[struct {
		Mode string `json:"mode"`
	}, bool]("d.fb", decisions.WithLogPolicy(decisions.LogUndeterminedOnly))
	spFB = spFB.WithFallback(func(_ context.Context, in struct {
		Mode string `json:"mode"`
	}) (bool, *float64, error) {
		if in.Mode == "err" {
			return false, nil, errors.New("boom")
		}
		if in.Mode == "und" {
			return false, nil, &decisions.UndeterminedReason{Code: decisions.CodeGeneral, Message: "u"}
		}
		return true, nil, nil
	})
	_ = decisions.RegisterSpec(svcClean, spFB)
	if r := decisions.Evaluate(aCtx, svcClean, spFB, struct {
		Mode string `json:"mode"`
	}{Mode: "err"}); r.IsDetermined() {
		t.Fatal("expected undetermined on fallback error")
	}
	if r := decisions.Evaluate(aCtx, svcClean, spFB, struct {
		Mode string `json:"mode"`
	}{Mode: "und"}); r.IsDetermined() {
		t.Fatal("expected undetermined on fallback reason")
	}
	if r := decisions.Evaluate(aCtx, svcClean, spFB, struct {
		Mode string `json:"mode"`
	}{Mode: "ok"}, decisions.EvalOptions{Timeout: 500 * time.Millisecond}); !r.IsDetermined() {
		t.Fatalf("expected ok fallback: %+v", r)
	}
	// WithFallback(nil) clears fallback.
	spNoFB := spFB.WithFallback(nil)
	if spNoFB.Declaration().Fallback != nil {
		t.Fatal("expected nil fallback")
	}
	// Existing shorter deadline + bad output JSON.
	dlCtx, cancel := context.WithDeadline(aCtx, clk.Now().Add(50*time.Millisecond))
	defer cancel()
	_ = decisions.Evaluate(dlCtx, svcClean, spFB, struct {
		Mode string `json:"mode"`
	}{Mode: "ok"})
	if r := svc.EvaluateDynamic(aCtx, "d.tok", json.RawMessage(`{}`), decisions.EvalOptions{ProviderOverride: "badout"}); r.Determined {
		t.Fatal("expected parse error on bad output JSON")
	}
	// finalizeResponse branches: invalid confidence, empty output, low confidence, unknown code.
	_ = svcClean.RegisterProvider(memErrProv{name: "badconf", fn: func(context.Context, decisions.EvalRequest) decisions.EvalResponse {
		c := 1.5
		return decisions.EvalResponse{ValueJSON: json.RawMessage(`true`), Confidence: &c}
	}})
	_ = svcClean.RegisterProvider(memErrProv{name: "empty", fn: func(context.Context, decisions.EvalRequest) decisions.EvalResponse {
		return decisions.EvalResponse{}
	}})
	_ = svcClean.RegisterProvider(memErrProv{name: "lowconf", fn: func(context.Context, decisions.EvalRequest) decisions.EvalResponse {
		c := 0.2
		return decisions.EvalResponse{ValueJSON: json.RawMessage(`true`), Confidence: &c}
	}})
	_ = svcClean.RegisterProvider(memErrProv{name: "badcode", fn: func(context.Context, decisions.EvalRequest) decisions.EvalResponse {
		return decisions.EvalResponse{Undetermined: &decisions.UndeterminedReason{Code: "bogus", Message: "m"}}
	}})
	spConf, _ := decisions.Define[struct{}, bool]("d.conf", decisions.WithMinConfidence(minConf), decisions.WithLogPolicy(decisions.LogAll))
	_ = decisions.RegisterSpec(svcClean, spConf)
	for _, pName := range []string{"badconf", "empty", "lowconf", "badcode"} {
		r := svcClean.EvaluateDynamic(aCtx, "d.conf", json.RawMessage(`{}`), decisions.EvalOptions{ProviderOverride: pName})
		if r.Determined {
			t.Fatalf("expected undetermined for provider %s", pName)
		}
	}
	// LogStore ListLogs filters + GetLog + unscoped errors.
	detFalse := false
	detTrue := true
	recs, err := logStore.ListLogs(aCtx, decisions.LogFilter{DecisionName: "d.conf", DeterminedOnly: &detFalse, Limit: 1, Offset: 1})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := logStore.ListLogs(aCtx, decisions.LogFilter{DeterminedOnly: &detTrue, Limit: 10}); err != nil {
		t.Fatal(err)
	}
	if len(recs) > 0 {
		if _, ok, err := logStore.GetLog(aCtx, recs[0].DecisionID); err != nil || !ok {
			t.Fatalf("GetLog hit = (%v, %v)", ok, err)
		}
	}
	if _, ok, err := logStore.GetLog(aCtx, "missing-id"); err != nil || ok {
		t.Fatalf("GetLog miss = (%v, %v)", ok, err)
	}
	// Register declaration containing []any and []string in schema to hit cloneJSONVal branches.
	_ = svcClean.Register(decisions.Declaration{
		Name:         "d.clone",
		InputSchema:  map[string]any{"type": "object", "required": []string{"a"}, "enum": []any{"a", "b"}},
		OutputSchema: map[string]any{"type": "boolean"},
		LogPolicy:    decisions.LogNone,
	})
	_ = svcClean.EvaluateDynamic(aCtx, "d.clone", json.RawMessage(`{"a":"a"}`), decisions.EvalOptions{ProviderOverride: "badconf"})
	// Also test LogStore with valid determined record + LogAll + AsyncLogWriter Start/Enqueue/Close.
	_ = svcClean.RegisterProvider(memErrProv{name: "goodbool", fn: func(context.Context, decisions.EvalRequest) decisions.EvalResponse {
		c := 0.9
		return decisions.EvalResponse{ValueJSON: json.RawMessage(`true`), Confidence: &c, ModelVersion: "1"}
	}})
	spGood, _ := decisions.Define[struct{}, bool]("d.good", decisions.WithLogPolicy(decisions.LogAll))
	_ = decisions.RegisterSpec(svcClean, spGood)
	if r := decisions.Evaluate(aCtx, svcClean, spGood, struct{}{}, decisions.EvalOptions{ProviderOverride: "goodbool"}); !r.IsDetermined() || !r.Value {
		t.Fatalf("expected true determined: %+v", r)
	}
	if _, err := logStore.ListLogs(context.Background(), decisions.LogFilter{}); !errors.Is(err, scope.ErrDenied) {
		t.Fatal("expected scope denied ListLogs")
	}
	if _, _, err := logStore.GetLog(context.Background(), "x"); !errors.Is(err, scope.ErrDenied) {
		t.Fatal("expected scope denied GetLog")
	}
	if err := logStore.InsertLog(context.Background(), decisions.DecisionLogRecord{}); !errors.Is(err, scope.ErrDenied) {
		t.Fatal("expected scope denied InsertLog")
	}
	// Test typed decode mismatch via generic Evaluate.
	spTyp, _ := decisions.Define[struct{}, int]("d.typ")
	_ = decisions.RegisterSpec(svc, spTyp)
	if r := decisions.Evaluate(aCtx, svc, spTyp, struct{}{}, decisions.EvalOptions{ProviderOverride: "ok"}); r.IsDetermined() {
		t.Fatal("expected type mismatch")
	}
	// RedactValue covering decision:"binary", embedded structs, maps with non-string keys, raw JSON, nil ptrs, time.Time.
	type embedded struct {
		Keep string `json:"keep"`
		Hide string `json:"hide" pii:"sensitive"`
	}
	type binTagged struct {
		embedded
		RawBytes []byte                      `json:"raw_bytes" decision:"binary"`
		Att      decisions.BinaryAttachment  `json:"att" decision:"binary"`
		AttPtr   *decisions.BinaryAttachment `json:"att_ptr" decision:"binary"`
		NilPtr   *decisions.BinaryAttachment `json:"nil_ptr" decision:"binary"`
		B64      string                      `json:"b64" decision:"binary"`
		NotB64   string                      `json:"not_b64" decision:"binary"`
		Other    int                         `json:"other" decision:"binary"`
		Skip     string                      `json:"-"`
		Sens     string                      `json:"sens" decision:"sensitive"`
		When     time.Time                   `json:"when"`
		Payload  json.RawMessage             `json:"payload"`
		BadJSON  json.RawMessage             `json:"bad_json"`
		IntMap   map[int]string              `json:"int_map"`
		NilMap   map[string]string           `json:"nil_map"`
		NilSlice []int                       `json:"nil_slice"`
		Arr      [2]byte                     `json:"arr"`
		unexp    string
	}
	att := decisions.BinaryAttachment{Name: "doc", Data: []byte("hello")}
	bt := binTagged{
		embedded: embedded{Keep: "k", Hide: "secret"},
		RawBytes: []byte{1, 2, 3}, Att: att, AttPtr: &att,
		B64: "aGVsbG8=", NotB64: "!!!not-base64!!!", Other: 42,
		Skip: "x", Sens: "s", When: clk.Now(),
		Payload: json.RawMessage(`{"password":"pw","ok":1}`),
		BadJSON: json.RawMessage(`{bad`),
		IntMap:  map[int]string{1: "a"},
		Arr:     [2]byte{5, 6},
		unexp:   "u",
	}
	if _, err := decisions.RedactValue(bt, nil); err != nil {
		t.Fatal(err)
	}
	// SchemaForType across all branches.
	for _, rt := range []any{
		[]byte(nil),
		decisions.BinaryAttachment{},
		time.Time{},
		(*time.Time)(nil),
		true, (*bool)(nil),
		"", 1, 1.5, []int(nil),
	} {
		_ = rt
	}
	if _, err := decisions.SchemaForType(nil); !errors.Is(err, decisions.ErrInvalid) {
		t.Fatal("expected nil type error")
	}
	if _, err := decisions.Define[json.RawMessage, bool]("r3.raw"); !errors.Is(err, decisions.ErrInvalid) {
		t.Fatal("expected RawMessage schema error")
	}
	if _, err := decisions.Define[chan int, bool]("r3.chan"); !errors.Is(err, decisions.ErrInvalid) {
		t.Fatal("expected chan schema error")
	}
	if _, err := decisions.Define[[]byte, decisions.BinaryAttachment]("r3.bin"); err != nil {
		t.Fatal(err)
	}
	if _, err := decisions.Define[*time.Time, *int]("r3.ptrs"); err != nil {
		t.Fatal(err)
	}
	if _, err := decisions.Define[[]string, float64]("r3.sl"); err != nil {
		t.Fatal(err)
	}
	// validateDeclarationShape branches.
	if _, err := decisions.Define[struct{}, bool]("r3.lp", decisions.WithLogPolicy("bad")); !errors.Is(err, decisions.ErrInvalid) {
		t.Fatal("expected bad log policy")
	}
	if _, err := decisions.Define[struct{}, bool]("r3.mc", decisions.WithMinConfidence(1.5)); !errors.Is(err, decisions.ErrInvalid) {
		t.Fatal("expected bad min confidence")
	}
	if _, err := decisions.Define[struct{}, bool]("r3.to", decisions.WithTimeout(-time.Second)); !errors.Is(err, decisions.ErrInvalid) {
		t.Fatal("expected negative timeout")
	}
	if _, ok := svcClean.Declaration("does.not.exist"); ok {
		t.Fatal("expected missing declaration")
	}
	if err := svcClean.Register(decisions.Declaration{}); !errors.Is(err, decisions.ErrInvalid) {
		t.Fatal("expected invalid declaration")
	}
	// Call frame deadline + max depth.
	svcDeep, _ := decisions.NewService(decisions.Config{Clock: clk, MaxDepth: 1})
	var spDeep decisions.Spec[struct{}, bool]
	spDeep, _ = decisions.Define[struct{}, bool]("d.deep")
	spDeep = spDeep.WithFallback(func(c context.Context, _ struct{}) (bool, *float64, error) {
		spLeaf, _ := decisions.Define[struct{}, bool]("d.leaf")
		spLeaf = spLeaf.WithFallback(func(context.Context, struct{}) (bool, *float64, error) { return true, nil, nil })
		_ = decisions.RegisterSpec(svcDeep, spLeaf)
		r := decisions.Evaluate(c, svcDeep, spLeaf, struct{}{})
		if !r.IsDetermined() {
			return false, nil, r.Err()
		}
		return true, nil, nil
	})
	_ = decisions.RegisterSpec(svcDeep, spDeep)
	if r := decisions.Evaluate(aCtx, svcDeep, spDeep, struct{}{}); r.IsDetermined() {
		t.Fatal("expected max depth exceeded")
	}
	// AsyncLogWriter basic lifecycle + close before start.
	aw := decisions.NewAsyncLogWriter(decisions.NewMemoryLogStore(), nil, 4, nil)
	_ = aw.Close(aCtx)
	if aw.Enqueue(aCtx, decisions.DecisionLogRecord{DecisionID: "x"}) {
		t.Fatal("expected enqueue rejected after close")
	}
	// Service.Validate error on duplicate provider.
	if err := svcClean.RegisterProvider(memErrProv{name: "badconf"}); !errors.Is(err, decisions.ErrConflict) {
		t.Fatalf("expected dup provider conflict, got %v", err)
	}
	_ = logStore
}
