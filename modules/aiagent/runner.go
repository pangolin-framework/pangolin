package aiagent

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/modules/ai"
	"github.com/pangolin-framework/pangolin/modules/aitools"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/security/policy"
	"github.com/pangolin-framework/pangolin/security/scope"
)

// RunnerConfig wires the multi-turn agent loop. Catalog and Executor may be nil
// for pure-conversation mode.
type RunnerConfig struct {
	Provider           string
	DefaultModel       string
	Generator          ai.Generator
	Streamer           ai.Streamer
	Compactor          ai.Compactor
	Conversations      ConversationStore
	Runs               RunStore
	ContextStore       ProviderContextStore
	Catalog            *aitools.Catalog
	Executor           *aitools.Executor
	PolicyStore        aitools.ToolPolicyStore
	Authorizer         policy.Authorizer
	Manager            uow.UnitOfWorkManager
	Clock              clock.Clock
	RequireDurable     bool
	MaxSteps           int
	MaxToolCalls       int
	MaxTokenBudget     int64
	MaxToolOutputBytes int
}

// RunRequest starts a new multi-turn run within an existing ConversationID.
type RunRequest struct {
	RunID          string
	ConversationID string
	WorkspaceID    string
	Model          string
	Instructions   string
	UserMessage    string
	AuthSource     aitools.AuthSourceRef
	IdempotencyKey string
}

// ResumeRequest resumes a run paused on WaitingForApproval.
type ResumeRequest struct {
	RunID          string
	ApprovalID     string
	Instructions   string
	AuthSource     aitools.AuthSourceRef
	IdempotencyKey string
}

// Runner orchestrates multi-turn generation, sequential tool execution,
// approval pauses/resumes, and revocation-safe context snapshots.
type Runner struct {
	cfg RunnerConfig
}

// NewRunner validates cfg and constructs an agent Runner.
func NewRunner(cfg RunnerConfig) (*Runner, error) {
	if isNilInterface(cfg.Generator) || isNilInterface(cfg.Conversations) || isNilInterface(cfg.Runs) {
		return nil, ErrInvalid
	}
	if cfg.RequireDurable && (!cfg.Conversations.Durable() || !cfg.Runs.Durable()) {
		return nil, ErrDurableStoreRequired
	}
	if strings.TrimSpace(cfg.Provider) == "" {
		cfg.Provider = "default"
	}
	if cfg.MaxSteps <= 0 {
		cfg.MaxSteps = 12
	}
	if cfg.MaxToolCalls <= 0 {
		cfg.MaxToolCalls = 24
	}
	if cfg.MaxTokenBudget <= 0 {
		cfg.MaxTokenBudget = 200_000
	}
	if cfg.MaxToolOutputBytes <= 0 {
		cfg.MaxToolOutputBytes = 64 << 10
	}
	cfg.Clock = clock.Effective(cfg.Clock)
	return &Runner{cfg: cfg}, nil
}

func (r *Runner) assertNoActiveUOW(ctx context.Context) error {
	if isNilInterface(r.cfg.Manager) {
		return nil
	}
	if _, busy := r.cfg.Manager.Current(ctx); busy {
		return uow.ErrBusy
	}
	return nil
}

func (r *Runner) emit(ctx context.Context, sink EventSink, run RunRecord, seq *int64, kind EventKind, mutate func(*Event)) error {
	if isNilInterface(sink) {
		return nil
	}
	*seq++
	ev := Event{
		RunID:          run.RunID,
		ConversationID: run.ConversationID,
		Owner:          run.Owner,
		Seq:            *seq,
		Kind:           kind,
		At:             r.cfg.Clock.Now().UTC(),
	}
	if mutate != nil {
		mutate(&ev)
	}
	return sink.Emit(ctx, ev)
}

// Start begins a new run, persisting neutral conversation history and run state
// while holding zero UOWs during LLM calls, tool execution, or approval waits.
func (r *Runner) Start(ctx context.Context, req RunRequest, sink EventSink) (RunRecord, error) {
	if ctx == nil || strings.TrimSpace(req.ConversationID) == "" || strings.TrimSpace(req.UserMessage) == "" {
		return RunRecord{}, ErrInvalid
	}
	b, ok := scope.Current(ctx)
	if !ok {
		return RunRecord{}, scope.ErrDenied
	}
	if err := r.assertNoActiveUOW(ctx); err != nil {
		return RunRecord{}, err
	}
	model := strings.TrimSpace(req.Model)
	if model == "" {
		model = strings.TrimSpace(r.cfg.DefaultModel)
	}
	runID := strings.TrimSpace(req.RunID)
	if runID == "" {
		runID = "run_" + randHex()
	}

	now := r.cfg.Clock.Now().UTC()
	convKey := ConversationKey{
		Owner:          b.Ref,
		Principal:      b.Principal,
		WorkspaceID:    req.WorkspaceID,
		ConversationID: req.ConversationID,
	}
	conv, err := r.cfg.Conversations.GetOrCreate(ctx, convKey, now)
	if err != nil {
		return RunRecord{}, err
	}
	userMsg := ai.TextMessage(ai.RoleUser, req.UserMessage)
	conv, err = r.cfg.Conversations.AppendMessagesCAS(ctx, convKey, conv.Revision, []ai.Message{userMsg}, now)
	if err != nil {
		return RunRecord{}, err
	}

	_, policyVer, err := r.resolveTools(ctx, b.Ref, req.WorkspaceID)
	if err != nil {
		return RunRecord{}, err
	}
	run := RunRecord{
		RunID:          runID,
		ConversationID: req.ConversationID,
		WorkspaceID:    req.WorkspaceID,
		Owner:          b.Ref,
		Principal:      b.Principal,
		Provider:       r.cfg.Provider,
		Model:          model,
		AuthRevision:   b.AuthorityRevision,
		PolicyVersion:  policyVer,
		Status:         RunRunning,
		ClaimToken:     "clm_" + randHex(),
		Revision:       1,
		CreatedAt:      now,
		UpdatedAt:      now,
	}
	run, err = r.cfg.Runs.Create(ctx, run)
	if err != nil {
		return RunRecord{}, err
	}
	var seq int64
	_ = r.emit(ctx, sink, run, &seq, EventRunStarted, nil)
	return r.loop(ctx, b, convKey, conv, run, req.Instructions, req.AuthSource, req.IdempotencyKey, sink, &seq)
}

// Resume continues a WaitingForApproval run after human approval. It verifies
// the caller's live scope/principal, never re-runs already-succeeded tool calls,
// and blocks execution if authorization was revoked in the meantime.
func (r *Runner) Resume(ctx context.Context, req ResumeRequest, sink EventSink) (RunRecord, error) {
	if ctx == nil || strings.TrimSpace(req.RunID) == "" || strings.TrimSpace(req.ApprovalID) == "" {
		return RunRecord{}, ErrInvalid
	}
	b, ok := scope.Current(ctx)
	if !ok {
		return RunRecord{}, scope.ErrDenied
	}
	if err := r.assertNoActiveUOW(ctx); err != nil {
		return RunRecord{}, err
	}
	run, err := r.cfg.Runs.Get(ctx, b.Ref, req.RunID)
	if err != nil {
		return RunRecord{}, err
	}
	if run.Owner != b.Ref || run.Principal != b.Principal {
		return RunRecord{}, scope.ErrDenied
	}
	if run.Status != RunWaitingForApproval {
		return RunRecord{}, ErrApprovalResumeMismatch
	}
	idx := -1
	for i := range run.ToolCalls {
		if run.ToolCalls[i].ApprovalID == req.ApprovalID && run.ToolCalls[i].Status == ToolCallWaitingApproval {
			idx = i
			break
		}
	}
	if idx < 0 {
		return RunRecord{}, ErrApprovalResumeMismatch
	}

	now := r.cfg.Clock.Now().UTC()
	convKey := ConversationKey{
		Owner:          b.Ref,
		Principal:      b.Principal,
		WorkspaceID:    run.WorkspaceID,
		ConversationID: run.ConversationID,
	}
	conv, err := r.cfg.Conversations.GetOrCreate(ctx, convKey, now)
	if err != nil {
		return RunRecord{}, err
	}

	run.Status = RunRunning
	run.AuthRevision = b.AuthorityRevision
	run.ClaimToken = "clm_" + randHex()
	run.UpdatedAt = now
	run, err = r.cfg.Runs.SaveCAS(ctx, b.Ref, run.RunID, run.Revision, run)
	if err != nil {
		return RunRecord{}, err
	}
	var seq int64
	_ = r.emit(ctx, sink, run, &seq, EventRunResumed, func(ev *Event) {
		ev.ApprovalID = req.ApprovalID
		ev.CallID = run.ToolCalls[idx].CallID
	})

	// Execute only pending calls starting from the approved item; already-succeeded calls are untouched.
	for i := idx; i < len(run.ToolCalls); i++ {
		if run.ToolCalls[i].Status == ToolCallSucceeded {
			continue
		}
		approvalID := ""
		if i == idx {
			approvalID = req.ApprovalID
		}
		var paused bool
		conv, run, paused, err = r.dispatchToolCall(ctx, b, convKey, conv, run, i, approvalID, req.AuthSource, req.IdempotencyKey, sink, &seq)
		if err != nil || paused {
			return run, err
		}
	}
	return r.loop(ctx, b, convKey, conv, run, req.Instructions, req.AuthSource, req.IdempotencyKey, sink, &seq)
}

func (r *Runner) resolveTools(ctx context.Context, owner scope.ScopeRef, workspaceID string) ([]ai.ToolSpec, string, error) {
	if r.cfg.Catalog == nil || r.cfg.Executor == nil {
		return nil, "none", nil
	}
	all := r.cfg.Catalog.List()
	names := make([]string, 0, len(all))
	for _, d := range all {
		names = append(names, d.Name)
	}
	policyVer := "default"
	var overrides map[string]aitools.ToolPolicyOverride
	if !isNilInterface(r.cfg.PolicyStore) && len(names) > 0 {
		var err error
		overrides, policyVer, err = r.cfg.PolicyStore.ResolveBatch(ctx, owner, workspaceID, names)
		if err != nil {
			return nil, "", err
		}
	}
	specs := make([]ai.ToolSpec, 0, len(all))
	for _, d := range all {
		if !d.Exposure.Allows(aitools.ExposeAgent) {
			continue
		}
		if len(d.AllowedScopeKinds) > 0 && !slices.Contains(d.AllowedScopeKinds, owner.Kind) {
			continue
		}
		if !isNilInterface(r.cfg.Authorizer) && policy.Require(ctx, r.cfg.Authorizer, d.Permission, nil) != nil {
			continue
		}
		ov := aitools.ToolPolicyOverride{}
		if overrides != nil {
			ov = overrides[d.Name]
		}
		eff := aitools.ResolveEffectivePolicy(d, ov, policyVer)
		if !eff.Enabled {
			continue
		}
		params := d.InputSchema.Strict
		strict := len(params) > 0
		if !strict {
			params = d.InputSchema.MCP
		}
		specs = append(specs, ai.ToolSpec{
			Name:        d.Name,
			Description: d.Description,
			Parameters:  params,
			Strict:      strict,
		})
	}
	return specs, policyVer, nil
}

func (r *Runner) loop(
	ctx context.Context,
	b scope.ScopeBinding,
	convKey ConversationKey,
	conv ConversationRecord,
	run RunRecord,
	instructions string,
	authSource aitools.AuthSourceRef,
	idemPrefix string,
	sink EventSink,
	seq *int64,
) (RunRecord, error) {
	for {
		if err := ctx.Err(); err != nil {
			return r.failRun(ctx, b.Ref, run, RunCancelled, "CANCELLED", err, sink, seq)
		}
		if run.StepCount >= r.cfg.MaxSteps {
			return r.failRun(ctx, b.Ref, run, RunFailed, "MAX_STEPS_EXCEEDED", ErrMaxStepsExceeded, sink, seq)
		}
		if err := r.assertNoActiveUOW(ctx); err != nil {
			return r.failRun(ctx, b.Ref, run, RunFailed, "UOW_BUSY", err, sink, seq)
		}

		// Recompute effective tools & policy version on every turn.
		toolSpecs, policyVer, err := r.resolveTools(ctx, b.Ref, run.WorkspaceID)
		if err != nil {
			return r.failRun(ctx, b.Ref, run, RunFailed, "POLICY_ERROR", err, sink, seq)
		}
		run.PolicyVersion = policyVer
		binding := ContextBinding{
			Provider:      run.Provider,
			Model:         run.Model,
			AuthRevision:  b.AuthorityRevision,
			PolicyVersion: policyVer,
		}
		ctxKey := ProviderContextKey{
			Owner:          b.Ref,
			Principal:      b.Principal,
			WorkspaceID:    run.WorkspaceID,
			ConversationID: run.ConversationID,
		}
		opaque, _, invalidated, err := r.loadValidContext(ctx, ctxKey, binding)
		if err != nil {
			return r.failRun(ctx, b.Ref, run, RunFailed, "CONTEXT_ERROR", err, sink, seq)
		}
		if invalidated {
			run.AuthRevision = b.AuthorityRevision
		}
		genReq := ai.GenerateRequest{
			Model:         run.Model,
			Instructions:  instructions,
			Messages:      conv.Messages,
			Tools:         toolSpecs,
			OpaqueContext: opaque,
		}
		// Never pass stale opaque context after invalidation; neutral history rebuilds.
		var resp ai.GenerateResponse
		if !isNilInterface(r.cfg.Streamer) {
			resp, err = r.cfg.Streamer.Stream(ctx, genReq, func(ev ai.StreamEvent) error {
				if ev.Kind == ai.StreamEventTextDelta {
					return r.emit(ctx, sink, run, seq, EventTextDelta, func(e *Event) { e.TextDelta = ev.TextDelta })
				}
				return nil
			})
		} else {
			resp, err = r.cfg.Generator.Generate(ctx, genReq)
		}
		if err != nil {
			return r.failRun(ctx, b.Ref, run, RunFailed, "MODEL_ERROR", err, sink, seq)
		}

		run.StepCount++
		run.Usage.InputTokens += resp.Usage.InputTokens
		run.Usage.OutputTokens += resp.Usage.OutputTokens
		run.Usage.TotalTokens += resp.Usage.TotalTokens
		if run.Usage.TotalTokens > r.cfg.MaxTokenBudget {
			return r.failRun(ctx, b.Ref, run, RunFailed, "TOKEN_BUDGET_EXCEEDED", ErrTokenBudgetExceeded, sink, seq)
		}

		// Persist assistant message into provider-neutral ConversationStore.
		assistantMsg := resp.Message
		if len(assistantMsg.Parts) == 0 && resp.Text != "" {
			assistantMsg = ai.TextMessage(ai.RoleAssistant, resp.Text)
		}
		if len(assistantMsg.Parts) > 0 {
			conv, err = r.cfg.Conversations.AppendMessagesCAS(ctx, convKey, conv.Revision, []ai.Message{assistantMsg}, r.cfg.Clock.Now().UTC())
			if err != nil {
				return run, err
			}
		}

		if len(resp.ToolCalls) == 0 {
			run.Status = RunCompleted
			run.FinalText = resp.Text
			run.UpdatedAt = r.cfg.Clock.Now().UTC()
			run, err = r.cfg.Runs.SaveCAS(ctx, b.Ref, run.RunID, run.Revision, run)
			if err != nil {
				return run, err
			}
			_ = r.emit(ctx, sink, run, seq, EventRunCompleted, func(e *Event) { e.TextDelta = resp.Text })
			return run, nil
		}

		// Verify all selected tool names belong to this turn's snapshot.
		allowedTools := make(map[string]struct{}, len(toolSpecs))
		for _, ts := range toolSpecs {
			allowedTools[ts.Name] = struct{}{}
		}
		if run.ToolCallCount+len(resp.ToolCalls) > r.cfg.MaxToolCalls {
			return r.failRun(ctx, b.Ref, run, RunFailed, "MAX_TOOL_CALLS_EXCEEDED", ErrMaxToolCallsExceeded, sink, seq)
		}
		startIdx := len(run.ToolCalls)
		now := r.cfg.Clock.Now().UTC()
		for _, tc := range resp.ToolCalls {
			if _, ok := allowedTools[tc.Name]; !ok {
				return r.failRun(ctx, b.Ref, run, RunFailed, "UNKNOWN_TOOL", fmt.Errorf("%w: %s", ErrUnknownTool, tc.Name), sink, seq)
			}
			callID := tc.ID
			if callID == "" {
				callID = "call_" + randHex()
			}
			run.ToolCallCount++
			run.ToolCalls = append(run.ToolCalls, ToolCallRecord{
				CallID:    callID,
				Seq:       run.ToolCallCount,
				ToolName:  tc.Name,
				Arguments: append([]byte(nil), tc.Arguments...),
				Status:    ToolCallPlanned,
				CreatedAt: now,
				UpdatedAt: now,
			})
		}
		run.UpdatedAt = now
		run, err = r.cfg.Runs.SaveCAS(ctx, b.Ref, run.RunID, run.Revision, run)
		if err != nil {
			return run, err
		}

		// Execute planned tool calls sequentially.
		for i := startIdx; i < len(run.ToolCalls); i++ {
			var paused bool
			conv, run, paused, err = r.dispatchToolCall(ctx, b, convKey, conv, run, i, "", authSource, idemPrefix, sink, seq)
			if err != nil || paused {
				return run, err
			}
		}
	}
}

func (r *Runner) dispatchToolCall(
	ctx context.Context,
	b scope.ScopeBinding,
	convKey ConversationKey,
	conv ConversationRecord,
	run RunRecord,
	idx int,
	approvalID string,
	authSource aitools.AuthSourceRef,
	idemPrefix string,
	sink EventSink,
	seq *int64,
) (ConversationRecord, RunRecord, bool, error) {
	if err := r.assertNoActiveUOW(ctx); err != nil {
		failed, fErr := r.failRun(ctx, b.Ref, run, RunFailed, "UOW_BUSY", err, sink, seq)
		return conv, failed, false, fErr
	}
	tc := &run.ToolCalls[idx]
	_ = r.emit(ctx, sink, run, seq, EventToolSelected, func(e *Event) {
		e.ToolName = tc.ToolName
		e.CallID = tc.CallID
	})
	idemKey := ""
	if idemPrefix != "" {
		idemKey = idemPrefix + ":" + tc.CallID
	} else {
		idemKey = run.RunID + ":" + tc.CallID
	}
	res, err := r.cfg.Executor.Execute(ctx, aitools.CallRequest{
		ToolName:       tc.ToolName,
		Args:           tc.Arguments,
		Surface:        aitools.ExposeAgent,
		WorkspaceID:    run.WorkspaceID,
		RunID:          run.RunID,
		CallID:         tc.CallID,
		ApprovalID:     approvalID,
		IdempotencyKey: idemKey,
		AuthSource:     authSource,
	})
	now := r.cfg.Clock.Now().UTC()
	var aprErr *aitools.ApprovalRequiredError
	if errors.As(err, &aprErr) {
		tc.Status = ToolCallWaitingApproval
		tc.ApprovalID = aprErr.ApprovalID
		tc.UpdatedAt = now
		run.Status = RunWaitingForApproval
		run.UpdatedAt = now
		saved, sErr := r.cfg.Runs.SaveCAS(ctx, b.Ref, run.RunID, run.Revision, run)
		if sErr != nil {
			return conv, run, false, sErr
		}
		_ = r.emit(ctx, sink, saved, seq, EventWaitingApproval, func(e *Event) {
			e.ToolName = tc.ToolName
			e.CallID = tc.CallID
			e.ApprovalID = aprErr.ApprovalID
		})
		return conv, saved, true, aprErr
	}
	if errors.Is(err, uow.ErrCommitUnknown) {
		tc.Status = ToolCallUnknown
		tc.UpdatedAt = now
		run.Status = RunPendingReconciliation
		run.LastErrorCode = "UOW_COMMIT_UNKNOWN"
		run.UpdatedAt = now
		saved, sErr := r.cfg.Runs.SaveCAS(ctx, b.Ref, run.RunID, run.Revision, run)
		if sErr != nil {
			return conv, run, false, sErr
		}
		return conv, saved, true, ErrPendingReconciliation
	}
	if err != nil {
		tc.Status = ToolCallFailed
		tc.IsError = true
		tc.Result = err.Error()
		tc.UpdatedAt = now
		saved, sErr := r.cfg.Runs.SaveCAS(ctx, b.Ref, run.RunID, run.Revision, run)
		if sErr != nil {
			return conv, run, false, sErr
		}
		return conv, saved, false, err
	}
	if len(res.Output) > r.cfg.MaxToolOutputBytes {
		failed, fErr := r.failRun(ctx, b.Ref, run, RunFailed, "TOOL_OUTPUT_TOO_LARGE", ErrToolOutputTooLarge, sink, seq)
		return conv, failed, false, fErr
	}
	tc.Status = ToolCallSucceeded
	tc.Result = string(res.Output)
	tc.UpdatedAt = now
	run.UpdatedAt = now
	run, err = r.cfg.Runs.SaveCAS(ctx, b.Ref, run.RunID, run.Revision, run)
	if err != nil {
		return conv, run, false, err
	}
	toolMsg := ai.Message{
		Role: ai.RoleTool,
		Parts: []ai.ContentPart{{
			Type: "tool_result",
			ToolResult: &ai.ToolResult{
				CallID:  tc.CallID,
				Name:    tc.ToolName,
				Content: string(res.Output),
			},
		}},
	}
	conv, err = r.cfg.Conversations.AppendMessagesCAS(ctx, convKey, conv.Revision, []ai.Message{toolMsg}, now)
	if err != nil {
		return conv, run, false, err
	}
	_ = r.emit(ctx, sink, run, seq, EventToolResult, func(e *Event) {
		e.ToolName = tc.ToolName
		e.CallID = tc.CallID
	})
	return conv, run, false, nil
}

func (r *Runner) failRun(ctx context.Context, owner scope.ScopeRef, run RunRecord, status RunStatus, code string, cause error, sink EventSink, seq *int64) (RunRecord, error) {
	run.Status = status
	run.LastErrorCode = code
	run.UpdatedAt = r.cfg.Clock.Now().UTC()
	saved, sErr := r.cfg.Runs.SaveCAS(ctx, owner, run.RunID, run.Revision, run)
	if sErr == nil {
		run = saved
	}
	kind := EventRunFailed
	if status == RunCancelled {
		kind = EventRunCancelled
	}
	_ = r.emit(ctx, sink, run, seq, kind, func(e *Event) { e.ErrorCode = code })
	return run, cause
}

func randHex() string {
	var b [12]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

// Keep unused imports avoided cleanly.
var _ = json.Valid
var _ = time.Second
