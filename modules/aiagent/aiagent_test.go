package aiagent_test

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/application"
	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/modules/ai"
	"github.com/pangolin-framework/pangolin/modules/aiagent"
	"github.com/pangolin-framework/pangolin/modules/aitools"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/platform/audit"
	"github.com/pangolin-framework/pangolin/security/identity"
	"github.com/pangolin-framework/pangolin/security/scope"
)

type fakeUOWScope struct{ id string; opts uow.EffectiveOptions }

func (s fakeUOWScope) ID() string                                                   { return s.id }
func (s fakeUOWScope) Options() uow.EffectiveOptions                                { return s.opts }
func (s fakeUOWScope) SaveChanges(context.Context) error                            { return nil }
func (s fakeUOWScope) SetRollbackOnly(error) error                                  { return nil }
func (s fakeUOWScope) OnCompleted(func(context.Context, uow.Completion) error) error { return nil }
func (s fakeUOWScope) OnFailed(func(context.Context, uow.Completion) error) error    { return nil }
func (s fakeUOWScope) OnDisposed(func(context.Context, uow.Completion) error) error  { return nil }

type fakeUOWMgr struct {
	key    struct{}
	active atomic.Int64
}

func (m *fakeUOWMgr) Within(ctx context.Context, opts uow.Options, fn func(context.Context) error) error {
	m.active.Add(1)
	defer m.active.Add(-1)
	return fn(context.WithValue(ctx, m.key, fakeUOWScope{id: "u1", opts: uow.EffectiveOptions{Mode: opts.Mode, Transactional: opts.Mode == uow.ReadWrite}}))
}
func (m *fakeUOWMgr) Current(ctx context.Context) (uow.Scope, bool) {
	sc, ok := ctx.Value(m.key).(uow.Scope)
	return sc, ok
}

type noopAudit struct{}

func (noopAudit) Record(context.Context, audit.Record) error { return nil }

type orgProv struct {
	mu      sync.Mutex
	roles   map[string]string
	rev     map[string]string
}

func (p *orgProv) Kinds() []string { return []string{"org.organization"} }
func (p *orgProv) Resolve(_ context.Context, pr scope.PrincipalRef, ref scope.ScopeRef) (scope.ScopeBinding, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.roles[ref.ID] == "" {
		return scope.ScopeBinding{}, scope.ErrDenied
	}
	r := p.rev[ref.ID]
	if r == "" {
		r = "v1"
	}
	return scope.ScopeBinding{Ref: ref, Principal: pr, AuthorityRevision: r}, nil
}
func (p *orgProv) Authorize(_ context.Context, b scope.ScopeBinding, perm string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	role := p.roles[b.Ref.ID]
	if role == "" {
		return scope.ErrDenied
	}
	if perm == "org.read" || perm == aitools.PermissionApprovalDecide {
		return nil
	}
	if perm == "org.write" && role == "admin" {
		return nil
	}
	return scope.ErrDenied
}

type scriptGen struct {
	mu        sync.Mutex
	step      int
	responses []ai.GenerateResponse
	requests  []ai.GenerateRequest
	uowMgr    *fakeUOWMgr
	sawUOW    bool
}

func (g *scriptGen) Generate(_ context.Context, req ai.GenerateRequest) (ai.GenerateResponse, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.uowMgr != nil && g.uowMgr.active.Load() > 0 {
		g.sawUOW = true
	}
	g.requests = append(g.requests, req)
	if g.step >= len(g.responses) {
		return ai.GenerateResponse{Text: "done", FinishReason: ai.FinishStop}, nil
	}
	resp := g.responses[g.step]
	g.step++
	return resp, nil
}

type stubCompactor struct {
	opaque []byte
}

func (c stubCompactor) Compact(context.Context, ai.CompactRequest) (ai.CompactResponse, error) {
	return ai.CompactResponse{ResponseID: "cmp_1", OpaqueContext: c.opaque}, nil
}

type noteIn struct {
	Text string `json:"text" jsonschema:"required"`
}
type noteOut struct {
	Saved string `json:"saved"`
}

func makeOrgCtx(t *testing.T, reg *scope.Registry, user, org string) context.Context {
	t.Helper()
	// Install minimal verified identity using a test pipeline.
	pipe, err := identity.NewPipeline(testUserVerifier{user: user, tenant: "t1"})
	if err != nil {
		t.Fatalf("NewPipeline: %v", err)
	}
	authed, err := pipe.Authenticate(context.Background(), "tok")
	if err != nil {
		t.Fatalf("Authenticate: %v", err)
	}
	bound, err := reg.Bind(authed, scope.ScopeRef{TenantID: "t1", Kind: "org.organization", ID: org})
	if err != nil {
		t.Fatalf("Bind: %v", err)
	}
	return bound
}

type testUserVerifier struct {
	user   string
	tenant string
}

func (v testUserVerifier) Kind() string { return identity.BearerKind }
func (v testUserVerifier) Verify(context.Context, identity.Credential) (identity.Result, error) {
	return identity.Result{
		Status:    identity.StatusAuthenticated,
		Principal: scope.PrincipalRef{Kind: identity.PrincipalUser, ID: v.user},
		Tenant:    v.tenant,
		Method:    identity.MethodJWT,
	}, nil
}

func TestAgentPureConversationAndCompactionInvalidation(t *testing.T) {
	clk := clock.NewFake(time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC))
	prov := &orgProv{roles: map[string]string{"org-a": "admin", "org-b": "viewer"}, rev: map[string]string{"org-a": "rev1", "org-b": "rev1"}}
	scopeReg, _ := scope.NewRegistry(identity.Identity, prov)
	mem := aiagent.NewMemoryStore()
	uowMgr := &fakeUOWMgr{}
	gen := &scriptGen{
		uowMgr: uowMgr,
		responses: []ai.GenerateResponse{
			{Text: "hello from A", FinishReason: ai.FinishStop, Usage: ai.Usage{TotalTokens: 10}},
			{Text: "hello from B", FinishReason: ai.FinishStop, Usage: ai.Usage{TotalTokens: 10}},
			{Text: "after rev change", FinishReason: ai.FinishStop, Usage: ai.Usage{TotalTokens: 10}},
		},
	}
	runner, err := aiagent.NewRunner(aiagent.RunnerConfig{
		Provider:      "openai",
		DefaultModel:  "gpt-test",
		Generator:     gen,
		Compactor:     stubCompactor{opaque: []byte(`[{"id":"cmp"}]`)},
		Conversations: mem.ConversationStore(),
		Runs:          mem.RunStore(),
		ContextStore:  mem.ContextStore(),
		Manager:       uowMgr,
		Clock:         clk,
	})
	if err != nil {
		t.Fatalf("NewRunner: %v", err)
	}

	ctxA := makeOrgCtx(t, scopeReg, "u1", "org-a")
	ctxB := makeOrgCtx(t, scopeReg, "u1", "org-b")
	sink := aiagent.NewBoundedSink(32)
	runA, err := runner.Start(ctxA, aiagent.RunRequest{ConversationID: "c1", UserMessage: "hi A"}, sink)
	if err != nil || runA.Status != aiagent.RunCompleted || gen.sawUOW {
		t.Fatalf("pure chat failed or held UOW: run=%+v sawUOW=%v err=%v", runA, gen.sawUOW, err)
	}
	// Compact A's context under rev1.
	keyA := aiagent.ConversationKey{Owner: scope.ScopeRef{TenantID: "t1", Kind: "org.organization", ID: "org-a"}, Principal: scope.PrincipalRef{Kind: "user", ID: "u1"}, ConversationID: "c1"}
	snap, err := runner.Compact(ctxA, keyA, aiagent.ContextBinding{Provider: "openai", Model: "gpt-test", AuthRevision: "rev1", PolicyVersion: "none"}, "")
	if err != nil || len(snap.OpaqueContext) == 0 {
		t.Fatalf("Compact failed: %+v err=%v", snap, err)
	}
	// Start run in org-b: events filter strictly by owner.
	if _, err := runner.Start(ctxB, aiagent.RunRequest{ConversationID: "c1", UserMessage: "hi B"}, sink); err != nil {
		t.Fatalf("runB failed: %v", err)
	}
	onlyB := aiagent.FilterEventsByOwner(sink.Events(), scope.ScopeRef{TenantID: "t1", Kind: "org.organization", ID: "org-b"})
	for _, ev := range onlyB {
		if ev.Owner.ID != "org-b" {
			t.Fatalf("event leaked across owners: %+v", ev)
		}
	}
	// Change org-a AuthRevision -> stale compaction snapshot must be invalidated and rebuilt from neutral history.
	prov.mu.Lock()
	prov.rev["org-a"] = "rev2"
	prov.mu.Unlock()
	ctxA2 := makeOrgCtx(t, scopeReg, "u1", "org-a")
	if _, err := runner.Start(ctxA2, aiagent.RunRequest{ConversationID: "c1", UserMessage: "continue"}, sink); err != nil {
		t.Fatalf("runA2 failed: %v", err)
	}
	if len(gen.requests[2].OpaqueContext) != 0 {
		t.Fatalf("stale compaction snapshot was NOT invalidated after auth revision change: %s", string(gen.requests[2].OpaqueContext))
	}
	if len(gen.requests[2].Messages) < 3 {
		t.Fatalf("expected neutral history rebuild after invalidation, got %d messages", len(gen.requests[2].Messages))
	}
}

func TestAgentMultiToolPauseResumeNoReplayAndRevocationBlocked(t *testing.T) {
	clk := clock.NewFake(time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC))
	prov := &orgProv{roles: map[string]string{"org-a": "admin"}, rev: map[string]string{"org-a": "v1"}}
	scopeReg, _ := scope.NewRegistry(identity.Identity, prov)
	uowMgr := &fakeUOWMgr{}
	runnerApps, _ := application.NewRunner(uowMgr, scopeReg, nil)
	var readCalls, writeCalls atomic.Int32
	reg := aitools.NewRegistry()
	_ = aitools.RegisterQuery(reg, aitools.QueryDef[noteIn, noteOut]{
		Name: "note.read", Version: "1.0.0", Description: "Read note", Permission: "org.read",
		RiskLevel: aitools.RiskReadOnly, Exposure: aitools.ExposeAgent,
		Handler: func(_ context.Context, in noteIn) (noteOut, error) {
			readCalls.Add(1)
			return noteOut{Saved: "r:" + in.Text}, nil
		},
	})
	_ = aitools.RegisterCommand(reg, aitools.CommandDef[noteIn, noteOut]{
		Name: "note.write", Version: "1.0.0", Description: "Write note", Permission: "org.write",
		RiskLevel: aitools.RiskStandardWrite, AllowAutoApprove: false, Exposure: aitools.ExposeAgent,
		Handler: func(_ context.Context, in noteIn) (noteOut, error) {
			writeCalls.Add(1)
			return noteOut{Saved: "w:" + in.Text}, nil
		},
	})
	cat, _ := reg.Seal()
	aprStore := aitools.NewMemoryApprovalStore()
	aud := noopAudit{}
	exec, _ := aitools.NewExecutor(aitools.ExecutorConfig{Catalog: cat, Runner: runnerApps, Manager: uowMgr, Authorizer: scopeReg, ApprovalStore: aprStore, Audit: aud, Clock: clk})
	aprSvc, _ := aitools.NewApprovalService(aitools.ApprovalServiceConfig{Manager: uowMgr, Store: aprStore, Authorizer: scopeReg, Audit: aud, Clock: clk})

	mem := aiagent.NewMemoryStore()
	gen := &scriptGen{
		uowMgr: uowMgr,
		responses: []ai.GenerateResponse{
			{
				FinishReason: ai.FinishToolCalls,
				ToolCalls: []ai.ToolCall{
					{ID: "c1", Name: "note.read", Arguments: json.RawMessage(`{"text":"a"}`)},
					{ID: "c2", Name: "note.write", Arguments: json.RawMessage(`{"text":"b"}`)},
				},
			},
			{Text: "all done", FinishReason: ai.FinishStop},
		},
	}
	agent, _ := aiagent.NewRunner(aiagent.RunnerConfig{
		Provider: "openai", DefaultModel: "m1", Generator: gen,
		Conversations: mem.ConversationStore(), Runs: mem.RunStore(), Catalog: cat, Executor: exec, Authorizer: scopeReg, Manager: uowMgr, Clock: clk,
	})
	ctxA := makeOrgCtx(t, scopeReg, "u1", "org-a")
	run, err := agent.Start(ctxA, aiagent.RunRequest{ConversationID: "conv-1", UserMessage: "read then write"}, nil)
	var aprErr *aitools.ApprovalRequiredError
	if !errors.As(err, &aprErr) || run.Status != aiagent.RunWaitingForApproval {
		t.Fatalf("expected WaitingForApproval, got status=%s err=%v", run.Status, err)
	}
	if readCalls.Load() != 1 || writeCalls.Load() != 0 {
		t.Fatalf("expected 1 read and 0 writes before approval, got r=%d w=%d", readCalls.Load(), writeCalls.Load())
	}

	// Approve then resume: read must NOT re-run; write executes once.
	if _, err := aprSvc.Decide(ctxA, aprErr.ApprovalID, 1, aitools.EventApprove, "ok"); err != nil {
		t.Fatalf("Decide: %v", err)
	}
	done, err := agent.Resume(ctxA, aiagent.ResumeRequest{RunID: run.RunID, ApprovalID: aprErr.ApprovalID}, nil)
	if err != nil || done.Status != aiagent.RunCompleted {
		t.Fatalf("Resume failed: status=%s err=%v", done.Status, err)
	}
	if readCalls.Load() != 1 || writeCalls.Load() != 1 || gen.sawUOW {
		t.Fatalf("unexpected execution counts or UOW leak: r=%d w=%d sawUOW=%v", readCalls.Load(), writeCalls.Load(), gen.sawUOW)
	}
}

func TestAgentMaxStepsExceeded(t *testing.T) {
	clk := clock.NewFake(time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC))
	prov := &orgProv{roles: map[string]string{"org-a": "admin"}}
	scopeReg, _ := scope.NewRegistry(identity.Identity, prov)
	reg := aitools.NewRegistry()
	_ = aitools.RegisterQuery(reg, aitools.QueryDef[noteIn, noteOut]{
		Name: "note.read", Version: "1.0.0", Description: "Read", Permission: "org.read",
		RiskLevel: aitools.RiskReadOnly, Exposure: aitools.ExposeAgent,
		Handler: func(context.Context, noteIn) (noteOut, error) { return noteOut{Saved: "ok"}, nil },
	})
	cat, _ := reg.Seal()
	uowMgr := &fakeUOWMgr{}
	runnerApps, _ := application.NewRunner(uowMgr, scopeReg, nil)
	exec, _ := aitools.NewExecutor(aitools.ExecutorConfig{Catalog: cat, Runner: runnerApps, Manager: uowMgr, Authorizer: scopeReg, Clock: clk})
	mem := aiagent.NewMemoryStore()
	loopCall := ai.GenerateResponse{FinishReason: ai.FinishToolCalls, ToolCalls: []ai.ToolCall{{ID: "x", Name: "note.read", Arguments: json.RawMessage(`{"text":"z"}`)}}}
	agent, _ := aiagent.NewRunner(aiagent.RunnerConfig{
		Generator: &scriptGen{responses: []ai.GenerateResponse{loopCall, loopCall, loopCall}},
		Conversations: mem.ConversationStore(), Runs: mem.RunStore(), Catalog: cat, Executor: exec, Authorizer: scopeReg, MaxSteps: 2, Clock: clk,
	})
	ctxA := makeOrgCtx(t, scopeReg, "u1", "org-a")
	_, err := agent.Start(ctxA, aiagent.RunRequest{ConversationID: "c-lim", UserMessage: "loop"}, nil)
	if !errors.Is(err, aiagent.ErrMaxStepsExceeded) {
		t.Fatalf("expected ErrMaxStepsExceeded, got %v", err)
	}
}
