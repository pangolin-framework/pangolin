package aitools_test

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
	"github.com/pangolin-framework/pangolin/modules/aitools"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/platform/audit"
	"github.com/pangolin-framework/pangolin/security/scope"
)

type fakeUOWScope struct {
	id   string
	opts uow.EffectiveOptions
}

func (f *fakeUOWScope) ID() string                                          { return f.id }
func (f *fakeUOWScope) Options() uow.EffectiveOptions                       { return f.opts }
func (f *fakeUOWScope) SaveChanges(context.Context) error                   { return nil }
func (f *fakeUOWScope) SetRollbackOnly(error) error                         { return nil }
func (f *fakeUOWScope) OnCompleted(func(context.Context, uow.Completion) error) error { return nil }
func (f *fakeUOWScope) OnFailed(func(context.Context, uow.Completion) error) error    { return nil }
func (f *fakeUOWScope) OnDisposed(func(context.Context, uow.Completion) error) error  { return nil }

type fakeUOWManager struct {
	mu           sync.Mutex
	commit       error
	commitOnMode uow.AccessMode
	commitSkip   int
	curKey       struct{}
	counter      atomic.Int64
	active       atomic.Int64
}

func (m *fakeUOWManager) Within(ctx context.Context, opts uow.Options, fn func(context.Context) error) error {
	id := "uow_" + time.Unix(m.counter.Add(1), 0).UTC().Format("150405")
	sc := &fakeUOWScope{
		id: id,
		opts: uow.EffectiveOptions{
			Mode:          opts.Mode,
			Transactional: opts.Transaction == uow.Transactional || opts.Mode == uow.ReadWrite,
		},
	}
	m.active.Add(1)
	defer m.active.Add(-1)
	next := context.WithValue(ctx, m.curKey, sc)
	if err := fn(next); err != nil {
		return err
	}
	m.mu.Lock()
	var cErr error
	if m.commit != nil && (m.commitOnMode == uow.AccessDefault || m.commitOnMode == opts.Mode) {
		if m.commitSkip > 0 {
			m.commitSkip--
		} else {
			cErr = m.commit
			m.commit = nil
		}
	}
	m.mu.Unlock()
	return cErr
}

func (m *fakeUOWManager) Current(ctx context.Context) (uow.Scope, bool) {
	sc, ok := ctx.Value(m.curKey).(uow.Scope)
	return sc, ok
}

type fakeAudit struct {
	mu      sync.Mutex
	records []audit.Record
	failErr error
}

func (a *fakeAudit) Record(_ context.Context, r audit.Record) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.failErr != nil {
		return a.failErr
	}
	a.records = append(a.records, r)
	return nil
}

type fakeAuthz struct {
	mu      sync.Mutex
	allowed map[string]bool
}

func (a *fakeAuthz) Authorize(_ context.Context, perm string) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.allowed[perm] {
		return nil
	}
	return scope.ErrDenied
}

type fakeIdemp struct {
	mu       sync.Mutex
	ops      []string
	keys     []string
	fps      [][]byte
	results  map[string][]byte
	executed int
}

func (f *fakeIdemp) Execute(ctx context.Context, op, key string, body []byte, work func(context.Context) ([]byte, error)) ([]byte, bool, error) {
	f.mu.Lock()
	f.ops = append(f.ops, op)
	f.keys = append(f.keys, key)
	f.fps = append(f.fps, append([]byte(nil), body...))
	if f.results == nil {
		f.results = map[string][]byte{}
	}
	if prev, ok := f.results[op+"|"+key]; ok {
		f.mu.Unlock()
		return prev, true, nil
	}
	f.executed++
	f.mu.Unlock()
	out, err := work(ctx)
	if err != nil {
		return nil, false, err
	}
	f.mu.Lock()
	f.results[op+"|"+key] = out
	f.mu.Unlock()
	return out, false, nil
}

type fakePolicyStore struct {
	overrides map[string]aitools.ToolPolicyOverride
	version   string
}

func (f fakePolicyStore) ResolveBatch(_ context.Context, _ scope.ScopeRef, _ string, _ []string) (map[string]aitools.ToolPolicyOverride, string, error) {
	return f.overrides, f.version, nil
}

type fakeReconciler struct {
	state   string
	payload []byte
}

func (r fakeReconciler) Query(_ context.Context, _, _ string) (aitools.ReconcileResult, error) {
	return aitools.ReconcileResult{State: r.state, Payload: r.payload}, nil
}

type searchIn struct {
	Keyword string `json:"keyword" jsonschema:"required,minLength=1"`
}

type searchOut struct {
	Items []string `json:"items"`
}

type createIn struct {
	Title string `json:"title" jsonschema:"required,minLength=1"`
}

type createOut struct {
	ID string `json:"id"`
}

func bindTenant(t *testing.T, tenant, user string) context.Context {
	t.Helper()
	resolver := scope.NewTenantResolver(func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{Kind: "user", ID: user}, tenant, true
	})
	ctx, err := resolver.Bind(context.Background(), scope.ScopeRef{TenantID: tenant, Kind: "tenant", ID: tenant})
	if err != nil {
		t.Fatalf("bind tenant: %v", err)
	}
	return ctx
}

func TestRegistrySealValidatesIdempotencyOpMapping(t *testing.T) {
	reg := aitools.NewRegistry()
	err := aitools.RegisterCommand(reg, aitools.CommandDef[createIn, createOut]{
		Name:          "item.create",
		Version:       "1.0.0",
		Description:   "Create item",
		Permission:    "item.write",
		IdempotencyOp: "legacy.item.create",
		RiskLevel:     aitools.RiskStandardWrite,
		Exposure:      aitools.ExposeAgent,
		Handler:       func(context.Context, createIn) (createOut, error) { return createOut{ID: "1"}, nil },
	})
	if err != nil {
		t.Fatalf("RegisterCommand: %v", err)
	}
	if _, err := reg.Seal(); !errors.Is(err, aitools.ErrInvalid) {
		t.Fatalf("expected ErrInvalid for unmapped idempotency_op, got %v", err)
	}
	cat, err := reg.Seal(aitools.WithIdempotencyOpMapping(map[string]string{"legacy.item.create": "item.write"}))
	if err != nil {
		t.Fatalf("Seal with explicit mapping failed: %v", err)
	}
	perm, ok := cat.PermissionForIdempotencyOp("legacy.item.create")
	if !ok || perm != "item.write" {
		t.Fatalf("unexpected mapping: %q %v", perm, ok)
	}
}

func TestPureTransitionApprovalAndPolicyCeilings(t *testing.T) {
	base := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
	exp := base.Add(1 * time.Hour)

	next, err := aitools.TransitionApproval(aitools.ApprovalPending, aitools.EventApprove, exp, base.Add(10*time.Minute))
	if err != nil || next != aitools.ApprovalApproved {
		t.Fatalf("expected Approved, got %s err=%v", next, err)
	}
	if _, err := aitools.TransitionApproval(aitools.ApprovalPending, aitools.EventApprove, exp, exp); !errors.Is(err, aitools.ErrApprovalExpired) {
		t.Fatalf("expected ErrApprovalExpired, got %v", err)
	}
	if _, err := aitools.TransitionApproval(aitools.ApprovalSucceeded, aitools.EventClaim, exp, base); !errors.Is(err, aitools.ErrApprovalInvalidTransition) {
		t.Fatalf("terminal state must reject transitions, got %v", err)
	}

	falseVal := false
	localNoAuto := aitools.ToolDescriptor{Kind: aitools.KindCommand, Origin: aitools.OriginLocal, AllowAutoApprove: false}
	eff := aitools.ResolveEffectivePolicy(localNoAuto, aitools.ToolPolicyOverride{RequiresApproval: &falseVal}, "v1")
	if !eff.RequiresApproval {
		t.Fatal("policy must never disable approval when AllowAutoApprove is false")
	}
	extReadOnly := aitools.ToolDescriptor{Kind: aitools.KindQuery, Origin: aitools.OriginExternal, AllowAutoApprove: true}
	effExt := aitools.ResolveEffectivePolicy(extReadOnly, aitools.ToolPolicyOverride{RequiresApproval: &falseVal}, "v1")
	if !effExt.RequiresApproval {
		t.Fatal("external tool must always require approval")
	}
}

func TestExecutorApprovalLifecycleConcurrencyAndUnknownReconciliation(t *testing.T) {
	clk := clock.NewFake(time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC))
	uowMgr := &fakeUOWManager{}
	aud := &fakeAudit{}
	authz := &fakeAuthz{allowed: map[string]bool{
		"item.read":                      true,
		"item.create":                    true,
		aitools.PermissionApprovalDecide: true,
	}}
	idemp := &fakeIdemp{}
	store := aitools.NewMemoryApprovalStore()

	var calls atomic.Int32
	reg := aitools.NewRegistry()
	if err := aitools.RegisterQuery(reg, aitools.QueryDef[searchIn, searchOut]{
		Name:          "item.search",
		Version:       "1.0.0",
		Description:   "Search items",
		Permission:    "item.read",
		ExecutionMode: aitools.ExecutionManaged,
		RiskLevel:     aitools.RiskReadOnly,
		Exposure:      aitools.ExposeAgent | aitools.ExposeMCP,
		Handler: func(_ context.Context, in searchIn) (searchOut, error) {
			return searchOut{Items: []string{in.Keyword}}, nil
		},
	}); err != nil {
		t.Fatalf("RegisterQuery: %v", err)
	}
	if err := aitools.RegisterCommand(reg, aitools.CommandDef[createIn, createOut]{
		Name:             "item.create",
		Version:          "1.0.0",
		Description:      "Create item",
		Permission:       "item.create",
		IdempotencyOp:    "item.create",
		ExecutionMode:    aitools.ExecutionManaged,
		RiskLevel:        aitools.RiskStandardWrite,
		AllowAutoApprove: false,
		Exposure:         aitools.ExposeAgent | aitools.ExposeMCP,
		Handler: func(_ context.Context, in createIn) (createOut, error) {
			calls.Add(1)
			return createOut{ID: "id_" + in.Title}, nil
		},
	}); err != nil {
		t.Fatalf("RegisterCommand: %v", err)
	}
	cat, err := reg.Seal()
	if err != nil {
		t.Fatalf("Seal: %v", err)
	}
	runner, err := application.NewRunner(uowMgr, authz, idemp, application.WithAuthzTiming(application.AuthzTimingBeforeAndInUOW))
	if err != nil {
		t.Fatalf("NewRunner: %v", err)
	}
	falseVal := false
	exec, err := aitools.NewExecutor(aitools.ExecutorConfig{
		Catalog:       cat,
		Runner:        runner,
		Manager:       uowMgr,
		Authorizer:    authz,
		ApprovalStore: store,
		Audit:         aud,
		PolicyStore: fakePolicyStore{
			overrides: map[string]aitools.ToolPolicyOverride{"item.create": {RequiresApproval: &falseVal}},
			version:   "p1",
		},
		Clock: clk,
	})
	if err != nil {
		t.Fatalf("NewExecutor: %v", err)
	}
	ctx := bindTenant(t, "t1", "u1")

	// Query runs without approval.
	qRes, err := exec.Execute(ctx, aitools.CallRequest{ToolName: "item.search", Args: []byte(`{"keyword":"go"}`), Surface: aitools.ExposeMCP})
	if err != nil || string(qRes.Output) != `{"items":["go"]}` {
		t.Fatalf("query failed: res=%+v err=%v", qRes, err)
	}

	// Write pauses with ApprovalRequired even though policy tried to disable approval.
	_, err = exec.Execute(ctx, aitools.CallRequest{
		ToolName:       "item.create",
		Args:           []byte(`{"title":"widget"}`),
		Surface:        aitools.ExposeAgent,
		IdempotencyKey: "idem-1",
	})
	var aprErr *aitools.ApprovalRequiredError
	if !errors.As(err, &aprErr) || aprErr.ApprovalID == "" {
		t.Fatalf("expected ApprovalRequiredError, got %v", err)
	}
	if calls.Load() != 0 {
		t.Fatalf("business handler must not run before approval, got %d calls", calls.Load())
	}

	svc, err := aitools.NewApprovalService(aitools.ApprovalServiceConfig{
		Manager:    uowMgr,
		Store:      store,
		Authorizer: authz,
		Audit:      aud,
		Reconciler: fakeReconciler{state: "succeeded"},
		Clock:      clk,
	})
	if err != nil {
		t.Fatalf("NewApprovalService: %v", err)
	}
	approved, err := svc.Decide(ctx, aprErr.ApprovalID, 1, aitools.EventApprove, "looks safe")
	if err != nil || approved.Status != aitools.ApprovalApproved {
		t.Fatalf("Decide approve failed: %+v err=%v", approved, err)
	}

	// Two concurrent resumes must produce exactly one winner via CAS claim_token.
	var wg sync.WaitGroup
	var winners atomic.Int32
	for range 2 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, e := exec.Execute(ctx, aitools.CallRequest{
				ToolName:       "item.create",
				Args:           []byte(`{"title":"widget"}`),
				Surface:        aitools.ExposeAgent,
				ApprovalID:     aprErr.ApprovalID,
				IdempotencyKey: "idem-1",
			})
			if e == nil {
				winners.Add(1)
			}
		}()
	}
	wg.Wait()
	if winners.Load() != 1 || calls.Load() != 1 {
		t.Fatalf("expected exactly 1 CAS winner and 1 call, got winners=%d calls=%d", winners.Load(), calls.Load())
	}
	if len(idemp.fps) != 1 {
		t.Fatalf("expected 1 canonical fingerprint, got %d", len(idemp.fps))
	}
	var fp map[string]any
	if err := json.Unmarshal(idemp.fps[0], &fp); err != nil {
		t.Fatalf("fingerprint must be canonical JSON: %v", err)
	}
	if fp["tool_name"] != "item.create" || fp["tool_version"] != "1.0.0" || fp["schema_hash"] == "" {
		t.Fatalf("unexpected fingerprint payload: %+v", fp)
	}

	// Simulate Unknown outcome on commit ambiguity and reconcile safely.
	_, err = exec.Execute(ctx, aitools.CallRequest{
		ToolName:       "item.create",
		Args:           []byte(`{"title":"ghost"}`),
		Surface:        aitools.ExposeAgent,
		IdempotencyKey: "idem-2",
	})
	var apr2 *aitools.ApprovalRequiredError
	if !errors.As(err, &apr2) {
		t.Fatalf("expected second ApprovalRequiredError, got %v", err)
	}
	if _, err := svc.Decide(ctx, apr2.ApprovalID, 1, aitools.EventApprove, "ok"); err != nil {
		t.Fatalf("approve 2: %v", err)
	}
	// Skip claim UOW (1st ReadWrite), inject ErrCommitUnknown on command UOW (2nd ReadWrite).
	uowMgr.mu.Lock()
	uowMgr.commit = uow.ErrCommitUnknown
	uowMgr.commitOnMode = uow.ReadWrite
	uowMgr.commitSkip = 1
	uowMgr.mu.Unlock()
	if _, err := exec.Execute(ctx, aitools.CallRequest{
		ToolName:       "item.create",
		Args:           []byte(`{"title":"ghost"}`),
		Surface:        aitools.ExposeAgent,
		ApprovalID:     apr2.ApprovalID,
		IdempotencyKey: "idem-2",
	}); !errors.Is(err, uow.ErrCommitUnknown) {
		t.Fatalf("expected ErrCommitUnknown, got %v", err)
	}
	owner := scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"}
	rec2, err := store.Get(ctx, owner, apr2.ApprovalID)
	if err != nil || rec2.Status != aitools.ApprovalUnknown {
		t.Fatalf("expected Executor to mark approval Unknown, got %s err=%v", rec2.Status, err)
	}
	reconciled, err := svc.ReconcileUnknown(ctx, apr2.ApprovalID, rec2.Revision)
	if err != nil || reconciled.Status != aitools.ApprovalSucceeded {
		t.Fatalf("ReconcileUnknown failed: %+v err=%v", reconciled, err)
	}
}

func TestExecutorRejectsSelfManagedInsideActiveUOW(t *testing.T) {
	uowMgr := &fakeUOWManager{}
	authz := &fakeAuthz{allowed: map[string]bool{"self.read": true}}
	reg := aitools.NewRegistry()
	if err := aitools.RegisterQuery(reg, aitools.QueryDef[searchIn, searchOut]{
		Name:          "self.search",
		Version:       "1.0.0",
		Description:   "Self managed query",
		Permission:    "self.read",
		ExecutionMode: aitools.ExecutionSelfManaged,
		RiskLevel:     aitools.RiskReadOnly,
		Exposure:      aitools.ExposeAgent,
		Handler:       func(context.Context, searchIn) (searchOut, error) { return searchOut{Items: []string{"ok"}}, nil },
	}); err != nil {
		t.Fatalf("RegisterQuery: %v", err)
	}
	cat, err := reg.Seal()
	if err != nil {
		t.Fatalf("Seal: %v", err)
	}
	runner, _ := application.NewRunner(uowMgr, authz, nil)
	exec, _ := aitools.NewExecutor(aitools.ExecutorConfig{Catalog: cat, Runner: runner, Manager: uowMgr, Authorizer: authz})
	ctx := bindTenant(t, "t1", "u1")

	err = uowMgr.Within(ctx, uow.Options{Mode: uow.ReadOnly}, func(work context.Context) error {
		_, e := exec.Execute(work, aitools.CallRequest{ToolName: "self.search", Args: []byte(`{"keyword":"x"}`), Surface: aitools.ExposeAgent})
		return e
	})
	if !errors.Is(err, uow.ErrBusy) {
		t.Fatalf("expected uow.ErrBusy when calling SelfManaged inside active UOW, got %v", err)
	}
	// Outside active UOW it succeeds.
	res, err := exec.Execute(ctx, aitools.CallRequest{ToolName: "self.search", Args: []byte(`{"keyword":"x"}`), Surface: aitools.ExposeAgent})
	if err != nil || string(res.Output) != `{"items":["ok"]}` {
		t.Fatalf("expected success outside UOW: %+v err=%v", res, err)
	}
}

func BenchmarkRegistryCatalogAndExecute(b *testing.B) {
	uowMgr := &fakeUOWManager{}
	authz := &fakeAuthz{allowed: map[string]bool{"bench.read": true}}
	reg := aitools.NewRegistry()
	if err := aitools.RegisterQuery(reg, aitools.QueryDef[searchIn, searchOut]{
		Name:          "bench.search",
		Version:       "1.0.0",
		Description:   "Benchmark query",
		Permission:    "bench.read",
		ExecutionMode: aitools.ExecutionManaged,
		RiskLevel:     aitools.RiskReadOnly,
		Exposure:      aitools.ExposeAgent | aitools.ExposeMCP,
		Handler:       func(context.Context, searchIn) (searchOut, error) { return searchOut{Items: []string{"ok"}}, nil },
	}); err != nil {
		b.Fatal(err)
	}
	cat, err := reg.Seal()
	if err != nil {
		b.Fatal(err)
	}
	runner, err := application.NewRunner(uowMgr, authz, nil)
	if err != nil {
		b.Fatal(err)
	}
	exec, err := aitools.NewExecutor(aitools.ExecutorConfig{Catalog: cat, Runner: runner, Manager: uowMgr, Authorizer: authz})
	if err != nil {
		b.Fatal(err)
	}
	ctx := bindTenant(&testing.T{}, "t1", "u1")
	req := aitools.CallRequest{ToolName: "bench.search", Args: []byte(`{"keyword":"k"}`), Surface: aitools.ExposeAgent}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := exec.Execute(ctx, req); err != nil {
			b.Fatal(err)
		}
	}
}
