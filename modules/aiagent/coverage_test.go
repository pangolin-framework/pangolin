package aiagent_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/application"
	"github.com/pangolin-framework/pangolin/kernel/app"
	"github.com/pangolin-framework/pangolin/modules/ai"
	"github.com/pangolin-framework/pangolin/modules/aiagent"
	"github.com/pangolin-framework/pangolin/modules/aitools"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/security/identity"
	"github.com/pangolin-framework/pangolin/security/scope"
)

type cfgMap map[string]string

func (m cfgMap) Lookup(k string) (string, bool) {
	v, ok := m[k]
	return v, ok
}

func TestAIAgentModuleEventsAndStoreEdgeCoverage(t *testing.T) {
	s := aiagent.DefaultSettings()
	if s.Clone() != s {
		t.Fatal("Clone mismatch")
	}
	if err := s.Validate(); err != nil {
		t.Fatal(err)
	}
	for _, mutate := range []func(*aiagent.Settings){
		func(x *aiagent.Settings) { x.MaxSteps = 0 },
		func(x *aiagent.Settings) { x.MaxToolCalls = 0 },
		func(x *aiagent.Settings) { x.MaxTokenBudget = 0 },
		func(x *aiagent.Settings) { x.MaxToolOutputBytes = 0 },
	} {
		bad := aiagent.DefaultSettings()
		mutate(&bad)
		if err := bad.Validate(); err == nil {
			t.Fatal("expected validation failure")
		}
	}
	_ = aiagent.BindSettings(nil, nil)
	if err := aiagent.BindSettings(cfgMap{
		"aiagent.max_steps":             "8",
		"aiagent.max_tool_calls":        "16",
		"aiagent.max_token_budget":      "5000",
		"aiagent.max_tool_output_bytes": "4096",
		"aiagent.require_durable":       "true",
	}, &s); err != nil {
		t.Fatal(err)
	}
	for _, badCfg := range []cfgMap{
		{"aiagent.max_steps": "x"},
		{"aiagent.max_tool_calls": "x"},
		{"aiagent.max_token_budget": "x"},
		{"aiagent.max_tool_output_bytes": "x"},
		{"aiagent.require_durable": "x"},
	} {
		if err := aiagent.BindSettings(badCfg, &s); err == nil {
			t.Fatal("expected bind error")
		}
	}
	m := aiagent.NewModule()
	ctx, cancel := context.WithCancel(context.Background())
	if err := app.Run(ctx, m, app.OnReady(cancel)); err != nil {
		t.Fatalf("app.Run aiagent module: %v", err)
	}

	// EventSinkFunc and BoundedSink full/cancelled branches.
	var nilFn aiagent.EventSinkFunc
	if err := nilFn.Emit(context.Background(), aiagent.Event{}); err != nil {
		t.Fatal(err)
	}
	var got int
	fn := aiagent.EventSinkFunc(func(context.Context, aiagent.Event) error { got++; return nil })
	_ = fn.Emit(context.Background(), aiagent.Event{Seq: 1})
	if got != 1 {
		t.Fatal("EventSinkFunc failed")
	}
	bs := aiagent.NewBoundedSink(0)
	_ = bs.Emit(context.Background(), aiagent.Event{Seq: 1})
	bs1 := aiagent.NewBoundedSink(1)
	if err := bs1.Emit(context.Background(), aiagent.Event{Seq: 1}); err != nil {
		t.Fatal(err)
	}
	if err := bs1.Emit(context.Background(), aiagent.Event{Seq: 2}); !errors.Is(err, aiagent.ErrSinkFull) {
		t.Fatalf("expected ErrSinkFull, got %v", err)
	}
	cctx, ccancel := context.WithCancel(context.Background())
	ccancel()
	if err := bs.Emit(cctx, aiagent.Event{Seq: 2}); err == nil {
		t.Fatal("expected context cancelled error")
	}

	// MemoryStore Durable() and CAS error paths.
	mem := aiagent.NewMemoryStore()
	if mem.Durable() || mem.ConversationStore().Durable() || mem.RunStore().Durable() {
		t.Fatal("MemoryStore must not report Durable")
	}
	owner := scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"}
	user := scope.PrincipalRef{Kind: "user", ID: "u1"}
	now := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
	ck := aiagent.ConversationKey{Owner: owner, Principal: user, ConversationID: "c1"}
	if _, err := mem.ConversationStore().AppendMessagesCAS(context.Background(), ck, 1, nil, now); !errors.Is(err, aiagent.ErrNotFound) {
		t.Fatalf("expected ErrNotFound, got %v", err)
	}
	conv, err := mem.ConversationStore().GetOrCreate(context.Background(), ck, now)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := mem.ConversationStore().AppendMessagesCAS(context.Background(), ck, 99, []ai.Message{ai.TextMessage(ai.RoleUser, "x")}, now); !errors.Is(err, aiagent.ErrConflict) {
		t.Fatalf("expected ErrConflict, got %v", err)
	}
	if _, err := mem.ConversationStore().AppendMessagesCAS(context.Background(), ck, conv.Revision, []ai.Message{
		{Role: ai.RoleAssistant, Parts: []ai.ContentPart{
			{Type: "tool_call", ToolCall: &ai.ToolCall{ID: "tc1", Name: "t", Arguments: []byte(`{}`)}},
		}},
		{Role: ai.RoleTool, Parts: []ai.ContentPart{
			{Type: "tool_result", ToolResult: &ai.ToolResult{CallID: "tc1", Name: "t", Content: "ok"}},
		}},
	}, now); err != nil {
		t.Fatal(err)
	}
	if _, err := mem.RunStore().Get(context.Background(), owner, "missing"); !errors.Is(err, aiagent.ErrNotFound) {
		t.Fatalf("expected ErrNotFound, got %v", err)
	}
	if _, err := mem.RunStore().Create(context.Background(), aiagent.RunRecord{}); err == nil {
		t.Fatal("expected invalid run error")
	}
	pk := aiagent.ProviderContextKey{Owner: owner, Principal: user, ConversationID: "c1"}
	if _, err := mem.ContextStore().SaveCAS(context.Background(), pk, 0, aiagent.ProviderContextSnapshot{Provider: "p", Model: "m", AuthRevision: "r", PolicyVersion: "pv", OpaqueContext: []byte("ok")}); err != nil {
		t.Fatal(err)
	}
	if _, err := mem.ContextStore().SaveCAS(context.Background(), pk, 0, aiagent.ProviderContextSnapshot{OpaqueContext: []byte("dup")}); !errors.Is(err, aiagent.ErrConflict) {
		t.Fatalf("expected ErrConflict, got %v", err)
	}
	if _, err := mem.ContextStore().SaveCAS(context.Background(), pk, 1, aiagent.ProviderContextSnapshot{OpaqueContext: []byte("v2")}); err != nil {
		t.Fatal(err)
	}
	if err := mem.ContextStore().Invalidate(context.Background(), pk, now); err != nil {
		t.Fatal(err)
	}
	if _, err := mem.ContextStore().Get(context.Background(), pk); !errors.Is(err, aiagent.ErrNotFound) {
		t.Fatalf("expected ErrNotFound after invalidate, got %v", err)
	}
	if _, err := mem.RunStore().SaveCAS(context.Background(), owner, "missing", 1, aiagent.RunRecord{}); !errors.Is(err, aiagent.ErrNotFound) {
		t.Fatalf("expected ErrNotFound SaveCAS missing run, got %v", err)
	}
	// NewRunner & Start/Resume/Compact validation errors.
	if _, err := aiagent.NewRunner(aiagent.RunnerConfig{}); err == nil {
		t.Fatal("expected invalid runner config")
	}
	if _, err := aiagent.NewRunner(aiagent.RunnerConfig{
		Generator: &scriptGen{}, Conversations: mem.ConversationStore(), Runs: mem.RunStore(), RequireDurable: true,
	}); !errors.Is(err, aiagent.ErrDurableStoreRequired) {
		t.Fatalf("expected ErrDurableStoreRequired, got %v", err)
	}
	r, err := aiagent.NewRunner(aiagent.RunnerConfig{
		Generator: &scriptGen{}, Conversations: mem.ConversationStore(), Runs: mem.RunStore(),
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.Start(context.Background(), aiagent.RunRequest{}, nil); err == nil {
		t.Fatal("expected invalid Start request")
	}
	if _, err := r.Start(context.Background(), aiagent.RunRequest{ConversationID: "c1", UserMessage: "hi"}, nil); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("expected ErrDenied without scope, got %v", err)
	}
	if _, err := r.Resume(context.Background(), aiagent.ResumeRequest{}, nil); err == nil {
		t.Fatal("expected invalid Resume request")
	}
	if _, err := r.Resume(context.Background(), aiagent.ResumeRequest{RunID: "r1", ApprovalID: "a1"}, nil); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("expected ErrDenied Resume without scope, got %v", err)
	}
	if _, err := r.Compact(context.Background(), ck, aiagent.ContextBinding{}, ""); !errors.Is(err, ai.ErrCapabilityMissing) {
		t.Fatalf("expected ErrCapabilityMissing Compact without compactor, got %v", err)
	}
	// Exercise dispatchToolCall branches: ErrCommitUnknown -> PendingReconciliation, tool error, and MaxToolOutputBytes.
	prov := &orgProv{roles: map[string]string{"org-a": "admin"}, rev: map[string]string{"org-a": "v1"}}
	scopeReg, _ := scope.NewRegistry(identity.Identity, prov)
	ctxA := makeOrgCtx(t, scopeReg, "u1", "org-a")
	uowMgr := &fakeUOWMgr{}
	tReg := aitools.NewRegistry()
	_ = aitools.RegisterQuery(tReg, aitools.QueryDef[noteIn, noteOut]{
		Name: "note.big", Version: "1.0.0", Description: "Big output", Permission: "org.read",
		Exposure: aitools.ExposeAgent,
		Handler:  func(_ context.Context, in noteIn) (noteOut, error) { return noteOut{Saved: "1234567890abcdef"}, nil },
	})
	_ = aitools.RegisterQuery(tReg, aitools.QueryDef[noteIn, noteOut]{
		Name: "note.fail", Version: "1.0.0", Description: "Fail", Permission: "org.read",
		Exposure: aitools.ExposeAgent,
		Handler:  func(context.Context, noteIn) (noteOut, error) { return noteOut{}, errors.New("tool boom") },
	})
	_ = aitools.RegisterQuery(tReg, aitools.QueryDef[noteIn, noteOut]{
		Name: "note.unk", Version: "1.0.0", Description: "Unknown commit", Permission: "org.read",
		Exposure: aitools.ExposeAgent,
		Handler:  func(context.Context, noteIn) (noteOut, error) { return noteOut{}, uow.ErrCommitUnknown },
	})
	cat, err := tReg.Seal()
	if err != nil {
		t.Fatal(err)
	}
	runnerApp, _ := application.NewRunner(uowMgr, scopeReg, nil)
	exec, _ := aitools.NewExecutor(aitools.ExecutorConfig{Catalog: cat, Runner: runnerApp, Manager: uowMgr, Authorizer: scopeReg})
	for _, tc := range []struct {
		name      string
		tool      string
		maxOutput int
	}{
		{"tool-unk", "note.unk", 1024},
		{"tool-fail", "note.fail", 1024},
		{"tool-big", "note.big", 4},
	} {
		g := &scriptGen{responses: []ai.GenerateResponse{
			{FinishReason: ai.FinishToolCalls, ToolCalls: []ai.ToolCall{{ID: "c1", Name: tc.tool, Arguments: []byte(`{"text":"x"}`)}}},
			{FinishReason: ai.FinishStop, Text: "done"},
		}}
		rr, err := aiagent.NewRunner(aiagent.RunnerConfig{
			Generator: g, Conversations: mem.ConversationStore(), Runs: mem.RunStore(),
			Catalog: cat, Executor: exec, Authorizer: scopeReg, Manager: uowMgr, MaxToolOutputBytes: tc.maxOutput,
		})
		if err != nil {
			t.Fatal(err)
		}
		_, _ = rr.Start(ctxA, aiagent.RunRequest{RunID: tc.name, ConversationID: tc.name, UserMessage: "go"}, nil)
	}
	// Resume missing run, Resume with unknown approval, MaxToolCalls, and MaxTokenBudget.
	rrLim, _ := aiagent.NewRunner(aiagent.RunnerConfig{
		Generator: &scriptGen{responses: []ai.GenerateResponse{
			{FinishReason: ai.FinishToolCalls, ToolCalls: []ai.ToolCall{
				{ID: "c1", Name: "note.big", Arguments: []byte(`{"text":"a"}`)},
				{ID: "c2", Name: "note.big", Arguments: []byte(`{"text":"b"}`)},
			}},
		}},
		Conversations: mem.ConversationStore(), Runs: mem.RunStore(),
		Catalog: cat, Executor: exec, Authorizer: scopeReg, Manager: uowMgr, MaxToolCalls: 1,
	})
	if _, err := rrLim.Resume(ctxA, aiagent.ResumeRequest{RunID: "nonexistent", ApprovalID: "a1"}, nil); !errors.Is(err, aiagent.ErrNotFound) {
		t.Fatalf("expected ErrNotFound resume, got %v", err)
	}
	_, _ = rrLim.Start(ctxA, aiagent.RunRequest{RunID: "max-tc", ConversationID: "max-tc", UserMessage: "go"}, nil)
	rrTok, _ := aiagent.NewRunner(aiagent.RunnerConfig{
		Generator: &scriptGen{responses: []ai.GenerateResponse{
			{FinishReason: ai.FinishStop, Text: "ok", Usage: ai.Usage{TotalTokens: 99999}},
		}},
		Conversations: mem.ConversationStore(), Runs: mem.RunStore(),
		MaxTokenBudget: 10,
	})
	_, _ = rrTok.Start(ctxA, aiagent.RunRequest{RunID: "max-tok", ConversationID: "max-tok", UserMessage: "go"}, nil)
	// Resume on non-WaitingForApproval run fails closed.
	if _, err := rrTok.Resume(ctxA, aiagent.ResumeRequest{RunID: "max-tok", ApprovalID: "a1"}, nil); err == nil {
		t.Fatal("expected resume error on completed run")
	}
	// Unknown tool name requested by model fails closed.
	rrUnk, _ := aiagent.NewRunner(aiagent.RunnerConfig{
		Generator: &scriptGen{responses: []ai.GenerateResponse{
			{FinishReason: ai.FinishToolCalls, ToolCalls: []ai.ToolCall{{ID: "cx", Name: "hallucinated.tool", Arguments: []byte(`{}`)}}},
		}},
		Conversations: mem.ConversationStore(), Runs: mem.RunStore(),
		Catalog: cat, Executor: exec, Authorizer: scopeReg, Manager: uowMgr,
	})
	if _, err := rrUnk.Start(ctxA, aiagent.RunRequest{RunID: "unk-tool", ConversationID: "unk-tool", UserMessage: "go"}, nil); err == nil {
		t.Fatal("expected unknown tool error")
	}
	// Model generation error fails run cleanly.
	rrErr, _ := aiagent.NewRunner(aiagent.RunnerConfig{
		Generator: errGen{}, Conversations: mem.ConversationStore(), Runs: mem.RunStore(),
	})
	if _, err := rrErr.Start(ctxA, aiagent.RunRequest{RunID: "gen-err", ConversationID: "gen-err", UserMessage: "go"}, nil); err == nil {
		t.Fatal("expected gen error")
	}
	// PolicyStore error, PolicyStore disabling tool, EventWaitingApproval & EventRunResumed with non-nil EventSink, and Resume mismatch.
	rrPolErr, _ := aiagent.NewRunner(aiagent.RunnerConfig{
		Generator: &scriptGen{}, Conversations: mem.ConversationStore(), Runs: mem.RunStore(),
		Catalog: cat, Executor: exec, PolicyStore: errAgentPolicy{}, Authorizer: scopeReg, Manager: uowMgr,
	})
	if _, err := rrPolErr.Start(ctxA, aiagent.RunRequest{RunID: "pol-err", ConversationID: "pol-err", UserMessage: "go"}, nil); err == nil {
		t.Fatal("expected policy store error")
	}
	tReg2 := aitools.NewRegistry()
	_ = aitools.RegisterCommand(tReg2, aitools.CommandDef[noteIn, noteOut]{
		Name: "note.write", Version: "1.0.0", Description: "Write", Permission: "org.write",
		IdempotencyOp: "org.write", RiskLevel: aitools.RiskHighWrite, AllowAutoApprove: false, Exposure: aitools.ExposeAgent,
		Handler: func(_ context.Context, in noteIn) (noteOut, error) { return noteOut{Saved: in.Text}, nil },
	})
	cat2, _ := tReg2.Seal()
	aprStore := aitools.NewMemoryApprovalStore()
	exec2, _ := aitools.NewExecutor(aitools.ExecutorConfig{
		Catalog: cat2, Runner: runnerApp, Manager: uowMgr, Authorizer: scopeReg, ApprovalStore: aprStore, Audit: noopAudit{},
	})
	sink := aiagent.NewBoundedSink(32)
	rrApr, _ := aiagent.NewRunner(aiagent.RunnerConfig{
		Generator: &scriptGen{responses: []ai.GenerateResponse{
			{FinishReason: ai.FinishToolCalls, ToolCalls: []ai.ToolCall{{ID: "cw1", Name: "note.write", Arguments: []byte(`{"text":"hello"}`)}}},
			{FinishReason: ai.FinishStop, Text: "resumed"},
		}},
		Conversations: mem.ConversationStore(), Runs: mem.RunStore(),
		Catalog: cat2, Executor: exec2, Authorizer: scopeReg, Manager: uowMgr,
		PolicyStore: disabledAgentPolicy{tool: "note.big"},
	})
	pausedRun, pErr := rrApr.Start(ctxA, aiagent.RunRequest{RunID: "apr-run", ConversationID: "apr-run", UserMessage: "save"}, sink)
	if pErr == nil || pausedRun.Status != aiagent.RunWaitingForApproval {
		t.Fatalf("expected WaitingForApproval, got %+v err=%v", pausedRun, pErr)
	}
	if _, err := rrApr.Resume(ctxA, aiagent.ResumeRequest{RunID: "apr-run", ApprovalID: "wrong-apr-id"}, sink); !errors.Is(err, aiagent.ErrApprovalResumeMismatch) {
		t.Fatalf("expected ErrApprovalResumeMismatch, got %v", err)
	}
	if len(sink.Events()) == 0 {
		t.Fatal("expected emitted events in sink")
	}
	// Resume with the real ApprovalID after rejecting/failing approval exercises Resume -> dispatchToolCall -> fail path with sink.
	aprID := pausedRun.ToolCalls[0].ApprovalID
	if aprID != "" {
		_, _ = rrApr.Resume(ctxA, aiagent.ResumeRequest{RunID: "apr-run", ApprovalID: aprID}, sink)
	}
	// Exercise MaxSteps with non-nil sink so failRun emits EventRunFailed.
	rrSteps, _ := aiagent.NewRunner(aiagent.RunnerConfig{
		Generator: &scriptGen{responses: []ai.GenerateResponse{
			{FinishReason: ai.FinishToolCalls, ToolCalls: []ai.ToolCall{{ID: "cs1", Name: "note.big", Arguments: []byte(`{"text":"x"}`)}}},
		}},
		Conversations: mem.ConversationStore(), Runs: mem.RunStore(),
		Catalog: cat, Executor: exec, Authorizer: scopeReg, Manager: uowMgr, MaxSteps: 1,
	})
	_, _ = rrSteps.Start(ctxA, aiagent.RunRequest{RunID: "step-lim", ConversationID: "step-lim", UserMessage: "go"}, sink)
	// Exercise Start with disabled tool filtered out by PolicyStore + allowed tool running with sink.
	rrDis, _ := aiagent.NewRunner(aiagent.RunnerConfig{
		Generator: &scriptGen{responses: []ai.GenerateResponse{
			{FinishReason: ai.FinishStop, Text: "ok"},
		}},
		Conversations: mem.ConversationStore(), Runs: mem.RunStore(),
		Catalog: cat, Executor: exec, Authorizer: scopeReg, Manager: uowMgr,
		PolicyStore: disabledAgentPolicy{tool: "note.big"},
	})
	_, _ = rrDis.Start(ctxA, aiagent.RunRequest{RunID: "pol-dis", ConversationID: "pol-dis", UserMessage: "go"}, sink)
	// Exercise Streamer path emitting EventTextDelta + non-delta event + failRun token budget exceeded.
	rrStream, _ := aiagent.NewRunner(aiagent.RunnerConfig{
		Generator:     &scriptGen{},
		Streamer:      stubAgentStreamer{},
		Conversations: mem.ConversationStore(),
		Runs:          mem.RunStore(),
	})
	if _, err := rrStream.Start(ctxA, aiagent.RunRequest{RunID: "str-run", ConversationID: "str-run", UserMessage: "hi"}, sink); err != nil {
		t.Fatalf("Streamer Start failed: %v", err)
	}
}

type stubAgentStreamer struct{}

func (stubAgentStreamer) Stream(_ context.Context, _ ai.GenerateRequest, emit func(ai.StreamEvent) error) (ai.GenerateResponse, error) {
	_ = emit(ai.StreamEvent{Kind: ai.StreamEventTextDelta, TextDelta: "chunk"})
	_ = emit(ai.StreamEvent{Kind: ai.StreamEventCompleted})
	return ai.GenerateResponse{Text: "chunk", FinishReason: ai.FinishStop}, nil
}

type errAgentPolicy struct{}

func (errAgentPolicy) ResolveBatch(context.Context, scope.ScopeRef, string, []string) (map[string]aitools.ToolPolicyOverride, string, error) {
	return nil, "", errors.New("policy offline")
}

type disabledAgentPolicy struct{ tool string }

func (d disabledAgentPolicy) ResolveBatch(context.Context, scope.ScopeRef, string, []string) (map[string]aitools.ToolPolicyOverride, string, error) {
	f := false
	return map[string]aitools.ToolPolicyOverride{d.tool: {Enabled: &f}}, "v1", nil
}

type errGen struct{}

func (errGen) Generate(context.Context, ai.GenerateRequest) (ai.GenerateResponse, error) {
	return ai.GenerateResponse{}, errors.New("llm down")
}
