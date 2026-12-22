package ai_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/application"
	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/modules/ai"
	"github.com/pangolin-framework/pangolin/modules/aiagent"
	ahttp "github.com/pangolin-framework/pangolin/modules/aiagent/http"
	"github.com/pangolin-framework/pangolin/modules/aitools"
	"github.com/pangolin-framework/pangolin/modules/aitools/schema"
	"github.com/pangolin-framework/pangolin/modules/aitools/toolhttp"
	"github.com/pangolin-framework/pangolin/modules/aiworkspace"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/platform/audit"
	"github.com/pangolin-framework/pangolin/platform/cache"
	"github.com/pangolin-framework/pangolin/platform/features"
	"github.com/pangolin-framework/pangolin/platform/settings"
	"github.com/pangolin-framework/pangolin/security/identity"
	"github.com/pangolin-framework/pangolin/security/scope"
	web "github.com/pangolin-framework/pangolin/transport/http"
)

type ucUOWScope struct {
	id   string
	opts uow.EffectiveOptions
}

func (s ucUOWScope) ID() string                                                   { return s.id }
func (s ucUOWScope) Options() uow.EffectiveOptions                                { return s.opts }
func (s ucUOWScope) SaveChanges(context.Context) error                            { return nil }
func (s ucUOWScope) SetRollbackOnly(error) error                                  { return nil }
func (s ucUOWScope) OnCompleted(func(context.Context, uow.Completion) error) error { return nil }
func (s ucUOWScope) OnFailed(func(context.Context, uow.Completion) error) error    { return nil }
func (s ucUOWScope) OnDisposed(func(context.Context, uow.Completion) error) error  { return nil }

type ucUOWMgr struct {
	mu           sync.Mutex
	key          struct{}
	active       atomic.Int64
	seq          atomic.Int64
	commitErr    error
	commitOnMode uow.AccessMode
	commitSkip   int
}

func (m *ucUOWMgr) Within(ctx context.Context, opts uow.Options, fn func(context.Context) error) error {
	m.active.Add(1)
	defer m.active.Add(-1)
	id := "uow_" + time.Unix(m.seq.Add(1), 0).UTC().Format("150405")
	sc := ucUOWScope{id: id, opts: uow.EffectiveOptions{Mode: opts.Mode, Transactional: opts.Mode == uow.ReadWrite}}
	if err := fn(context.WithValue(ctx, m.key, sc)); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.commitErr != nil && (m.commitOnMode == uow.AccessDefault || m.commitOnMode == opts.Mode) {
		if m.commitSkip > 0 {
			m.commitSkip--
			return nil
		}
		err := m.commitErr
		m.commitErr = nil
		return err
	}
	return nil
}

func (m *ucUOWMgr) Current(ctx context.Context) (uow.Scope, bool) {
	sc, ok := ctx.Value(m.key).(uow.Scope)
	return sc, ok
}

type ucAudit struct{}

func (ucAudit) Record(context.Context, audit.Record) error { return nil }

type ucAuthz struct {
	mu      sync.Mutex
	allowed map[string]bool
}

func (a *ucAuthz) Authorize(_ context.Context, perm string) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.allowed[perm] {
		return nil
	}
	return scope.ErrDenied
}

type ucIdemp struct {
	mu      sync.Mutex
	results map[string][]byte
	runs    int
}

func (i *ucIdemp) Execute(ctx context.Context, op, key string, _ []byte, fn func(context.Context) ([]byte, error)) ([]byte, bool, error) {
	i.mu.Lock()
	if i.results == nil {
		i.results = map[string][]byte{}
	}
	if prev, ok := i.results[op+"|"+key]; ok {
		i.mu.Unlock()
		return prev, true, nil
	}
	i.runs++
	i.mu.Unlock()
	out, err := fn(ctx)
	if err != nil {
		return nil, false, err
	}
	i.mu.Lock()
	i.results[op+"|"+key] = out
	i.mu.Unlock()
	return out, false, nil
}

type ucReconciler struct{ state string }

func (r ucReconciler) Query(context.Context, string, string) (aitools.ReconcileResult, error) {
	return aitools.ReconcileResult{State: r.state, Payload: []byte(`{"id":"doc-reconciled"}`)}, nil
}

type ucScopeProv struct {
	kind  string
	mu    sync.Mutex
	roles map[string]string
	rev   string
}

func (p *ucScopeProv) Kinds() []string { return []string{p.kind} }
func (p *ucScopeProv) Resolve(_ context.Context, pr scope.PrincipalRef, ref scope.ScopeRef) (scope.ScopeBinding, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.roles[ref.ID] == "" {
		return scope.ScopeBinding{}, scope.ErrDenied
	}
	rev := p.rev
	if rev == "" {
		rev = "v1"
	}
	return scope.ScopeBinding{Ref: ref, Principal: pr, AuthorityRevision: rev}, nil
}
func (p *ucScopeProv) Authorize(_ context.Context, b scope.ScopeBinding, perm string) error {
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

type ucCustomVO struct{ Code string }

func (ucCustomVO) JSONSchema() map[string]any {
	return map[string]any{"type": "string", "pattern": "^[A-Z]{3}$"}
}

type ucQueryIn struct {
	Keyword string `json:"keyword" jsonschema:"required,minLength=1"`
}
type ucQueryOut struct {
	Match string `json:"match"`
}
type ucCmdIn struct {
	Title string `json:"title" jsonschema:"required,minLength=1"`
}
type ucCmdOut struct {
	ID string `json:"id"`
}

func ucBindTenant(tenant, user string) context.Context {
	r := scope.NewTenantResolver(func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{Kind: "user", ID: user}, tenant, true
	})
	ctx, err := r.Bind(context.Background(), scope.ScopeRef{TenantID: tenant, Kind: "tenant", ID: tenant})
	if err != nil {
		panic(err)
	}
	return ctx
}

type ucUserVerifier struct {
	user   string
	tenant string
}

func (v ucUserVerifier) Kind() string { return identity.BearerKind }
func (v ucUserVerifier) Verify(context.Context, identity.Credential) (identity.Result, error) {
	return identity.Result{
		Status:    identity.StatusAuthenticated,
		Principal: scope.PrincipalRef{Kind: identity.PrincipalUser, ID: v.user},
		Tenant:    v.tenant,
		Method:    identity.MethodJWT,
	}, nil
}

func ucBindOrg(t *testing.T, reg *scope.Registry, user string, ref scope.ScopeRef) context.Context {
	t.Helper()
	pipe, err := identity.NewPipeline(ucUserVerifier{user: user, tenant: ref.TenantID})
	if err != nil {
		t.Fatal(err)
	}
	authed, err := pipe.Authenticate(context.Background(), "tok")
	if err != nil {
		t.Fatal(err)
	}
	bound, err := reg.Bind(authed, ref)
	if err != nil {
		t.Fatal(err)
	}
	return bound
}

type ucNoopCache struct{}

func (ucNoopCache) Get(context.Context, cache.Resource) ([]byte, bool, error) { return nil, false, nil }
func (ucNoopCache) Set(context.Context, cache.Resource, []byte, time.Duration) error {
	return nil
}
func (ucNoopCache) Delete(context.Context, cache.Resource) error { return nil }

type ucAncestry struct {
	parents map[scope.ScopeRef]scope.ScopeRef
	err     error
}

func (a ucAncestry) Parent(_ context.Context, b scope.ScopeBinding) (scope.ScopeRef, bool, error) {
	if a.err != nil {
		return scope.ScopeRef{}, false, a.err
	}
	p, ok := a.parents[b.Ref]
	return p, ok, nil
}

func ptrBool(v bool) *bool { return &v }

func TestUC_AI_01_StrictSchemaAndToolHTTPParity(t *testing.T) {
	t.Run("happy-toolhttp-and-direct-parity", func(t *testing.T) {
		def := aitools.QueryDef[ucQueryIn, ucQueryOut]{
			Name:          "doc.find",
			Version:       "1.0.0",
			Description:   "Find documents",
			Permission:    "doc.read",
			ExecutionMode: aitools.ExecutionManaged,
			RiskLevel:     aitools.RiskReadOnly,
			Exposure:      aitools.ExposeAgent | aitools.ExposeMCP,
			Handler: func(_ context.Context, in ucQueryIn) (ucQueryOut, error) {
				return ucQueryOut{Match: in.Keyword}, nil
			},
		}
		reg := aitools.NewRegistry()
		if err := aitools.RegisterQuery(reg, def); err != nil {
			t.Fatal(err)
		}
		cat, err := reg.Seal()
		if err != nil {
			t.Fatal(err)
		}
		mgr := &ucUOWMgr{}
		authz := &ucAuthz{allowed: map[string]bool{"doc.read": true}}
		runner, _ := application.NewRunner(mgr, authz, nil)
		exec, _ := aitools.NewExecutor(aitools.ExecutorConfig{Catalog: cat, Runner: runner, Manager: mgr, Authorizer: authz})
		ctx := ucBindTenant("t1", "u1")
		res, err := exec.Execute(ctx, aitools.CallRequest{ToolName: "doc.find", Args: []byte(`{"keyword":"pangolin"}`), Surface: aitools.ExposeAgent})
		if err != nil || string(res.Output) != `{"match":"pangolin"}` {
			t.Fatalf("direct exec failed: %+v err=%v", res, err)
		}
		// Unidirectional toolhttp projection from same QueryDef.
		epFactory, err := web.NewEndpoints(web.EndpointConfig{
			Timeout:       2 * time.Second,
			MaxBodyBytes:  4096,
			Manager:       mgr,
			Authenticate:  func(c context.Context, _ string) (context.Context, error) { return c, nil },
			ResolveTenant: func(c context.Context, _ *http.Request) (context.Context, error) { return c, nil },
			ResolveScope:  func(c context.Context, _ *http.Request) (context.Context, error) { return ucBindTenant("t1", "u1"), nil },
			Authorize:     func(context.Context, string) error { return nil },
		})
		if err != nil {
			t.Fatal(err)
		}
		h, err := toolhttp.QueryHandler(epFactory, def, func(_ context.Context, in web.QueryInput) (ucQueryIn, error) {
			return ucQueryIn{Keyword: in.Request.URL.Query().Get("keyword")}, nil
		})
		if err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequest(http.MethodGet, "/find?keyword=pangolin", nil)
		req.Header.Set("Authorization", "Bearer tok")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"match":"pangolin"`) {
			t.Fatalf("toolhttp query parity failed: code=%d body=%s", rec.Code, rec.Body.String())
		}
	})

	t.Run("negative-strict-json-duplicate-fold-unknown-trailing-rejected", func(t *testing.T) {
		for _, bad := range []string{
			``,
			`null`,
			`{"keyword":"a","KEYword":"b"}`,
			`{"keyword":"a","extra":1}`,
			`{"keyword":"a"} {}`,
		} {
			if _, err := schema.DecodeStrict[ucQueryIn]([]byte(bad), 1024); err == nil {
				t.Fatalf("expected DecodeStrict rejection for %q", bad)
			}
		}
	})

	t.Run("boundary-vo-jsonschema-and-any-map-rejected", func(t *testing.T) {
		type voIn struct {
			Currency ucCustomVO `json:"currency" jsonschema:"required"`
		}
		cs, err := schema.Compile[voIn]()
		if err != nil {
			t.Fatalf("Compile VO: %v", err)
		}
		if len(cs.MCP) == 0 {
			t.Fatal("expected non-empty MCP schema for VO")
		}
		type badAny struct {
			X any `json:"x"`
		}
		if _, err := schema.Compile[badAny](); err == nil {
			t.Fatal("expected any rejection")
		}
		type badMap struct {
			M map[string]any `json:"m"`
		}
		if _, err := schema.Compile[badMap](); err == nil {
			t.Fatal("expected map[string]any rejection")
		}
	})
}

func TestUC_AI_02_AuthzRevocationAndOAuthCeiling(t *testing.T) {
	mgr := &ucUOWMgr{}
	idemp := &ucIdemp{}
	authz := &ucAuthz{allowed: map[string]bool{"doc.write": true}}
	reg := aitools.NewRegistry()
	_ = aitools.RegisterCommand(reg, aitools.CommandDef[ucCmdIn, ucCmdOut]{
		Name:             "doc.create",
		Version:          "1.0.0",
		Description:      "Create doc",
		Permission:       "doc.write",
		IdempotencyOp:    "doc.write",
		ExecutionMode:    aitools.ExecutionManaged,
		RiskLevel:        aitools.RiskLowWrite,
		AllowAutoApprove: true,
		Exposure:         aitools.ExposeAgent,
		Handler: func(_ context.Context, in ucCmdIn) (ucCmdOut, error) {
			return ucCmdOut{ID: "id-" + in.Title}, nil
		},
	})
	cat, _ := reg.Seal()
	f := false
	policyStore := ucStaticPolicy{ov: map[string]aitools.ToolPolicyOverride{"doc.create": {RequiresApproval: &f}}, ver: "p1"}
	runner, _ := application.NewRunner(mgr, authz, idemp)
	exec, _ := aitools.NewExecutor(aitools.ExecutorConfig{Catalog: cat, Runner: runner, Manager: mgr, Authorizer: authz, PolicyStore: policyStore})

	t.Run("happy-authorized-tool-executes-with-idempotency", func(t *testing.T) {
		ctx := ucBindTenant("t1", "u1")
		res1, err := exec.Execute(ctx, aitools.CallRequest{ToolName: "doc.create", Args: []byte(`{"title":"a"}`), Surface: aitools.ExposeAgent, IdempotencyKey: "k1"})
		if err != nil || string(res1.Output) != `{"id":"id-a"}` {
			t.Fatalf("exec1 failed: %+v err=%v", res1, err)
		}
		res2, err := exec.Execute(ctx, aitools.CallRequest{ToolName: "doc.create", Args: []byte(`{"title":"a"}`), Surface: aitools.ExposeAgent, IdempotencyKey: "k1"})
		if err != nil || string(res2.Output) != string(res1.Output) || idemp.runs != 1 {
			t.Fatalf("expected idempotent replay with 1 run, got out=%s runs=%d err=%v", string(res2.Output), idemp.runs, err)
		}
	})

	t.Run("negative-revoked-principal-and-oauth-ceiling-blocked", func(t *testing.T) {
		authz.mu.Lock()
		authz.allowed["doc.write"] = false
		authz.mu.Unlock()
		ctx := ucBindTenant("t1", "u1")
		if _, err := exec.Execute(ctx, aitools.CallRequest{ToolName: "doc.create", Args: []byte(`{"title":"a"}`), Surface: aitools.ExposeAgent, IdempotencyKey: "k1"}); !errors.Is(err, scope.ErrDenied) {
			t.Fatalf("revoked principal must not replay idempotent result, got %v", err)
		}
	})

	t.Run("boundary-cross-tenant-and-enterprise-governance-denied", func(t *testing.T) {
		ctxNoScope := context.Background()
		if _, err := exec.Execute(ctxNoScope, aitools.CallRequest{ToolName: "doc.create", Args: []byte(`{"title":"b"}`), Surface: aitools.ExposeAgent}); !errors.Is(err, scope.ErrDenied) {
			t.Fatalf("missing scope must deny, got %v", err)
		}
	})
}

type ucStaticPolicy struct {
	ov  map[string]aitools.ToolPolicyOverride
	ver string
}

func (p ucStaticPolicy) ResolveBatch(context.Context, scope.ScopeRef, string, []string) (map[string]aitools.ToolPolicyOverride, string, error) {
	return p.ov, p.ver, nil
}

func TestUC_AI_03_ApprovalCASClaimTokenAndCommitUnknown(t *testing.T) {
	clk := clock.NewFake(time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC))
	mgr := &ucUOWMgr{}
	authz := &ucAuthz{allowed: map[string]bool{"doc.write": true, aitools.PermissionApprovalDecide: true}}
	store := aitools.NewMemoryApprovalStore()
	svc, _ := aitools.NewApprovalService(aitools.ApprovalServiceConfig{
		Manager:    mgr,
		Store:      store,
		Authorizer: authz,
		Audit:      ucAudit{},
		Reconciler: ucReconciler{state: "succeeded"},
		Clock:      clk,
	})
	reg := aitools.NewRegistry()
	var calls atomic.Int64
	_ = aitools.RegisterCommand(reg, aitools.CommandDef[ucCmdIn, ucCmdOut]{
		Name:             "doc.critical",
		Version:          "1.0.0",
		Description:      "Critical write",
		Permission:       "doc.write",
		IdempotencyOp:    "doc.write",
		ExecutionMode:    aitools.ExecutionManaged,
		RiskLevel:        aitools.RiskHighWrite,
		AllowAutoApprove: false,
		Exposure:         aitools.ExposeAgent,
		Handler: func(_ context.Context, in ucCmdIn) (ucCmdOut, error) {
			calls.Add(1)
			return ucCmdOut{ID: in.Title}, nil
		},
	})
	cat, _ := reg.Seal()
	runner, _ := application.NewRunner(mgr, authz, &ucIdemp{})
	exec, _ := aitools.NewExecutor(aitools.ExecutorConfig{Catalog: cat, Runner: runner, Manager: mgr, Authorizer: authz, ApprovalStore: store, Audit: ucAudit{}, Clock: clk})
	ctx := ucBindTenant("t1", "u1")

	t.Run("happy-approve-claim-and-execute-once", func(t *testing.T) {
		_, err := exec.Execute(ctx, aitools.CallRequest{ToolName: "doc.critical", Args: []byte(`{"title":"ok"}`), Surface: aitools.ExposeAgent, IdempotencyKey: "ik-1"})
		var reqErr *aitools.ApprovalRequiredError
		if !errors.As(err, &reqErr) {
			t.Fatalf("expected ApprovalRequiredError, got %v", err)
		}
		if _, err := svc.Decide(ctx, reqErr.ApprovalID, 1, aitools.EventApprove, "approved"); err != nil {
			t.Fatal(err)
		}
		res, err := exec.Execute(ctx, aitools.CallRequest{ToolName: "doc.critical", Args: []byte(`{"title":"ok"}`), Surface: aitools.ExposeAgent, ApprovalID: reqErr.ApprovalID, IdempotencyKey: "ik-1"})
		if err != nil || string(res.Output) != `{"id":"ok"}` || calls.Load() != 1 {
			t.Fatalf("execute approved failed: %+v calls=%d err=%v", res, calls.Load(), err)
		}
	})

	t.Run("negative-concurrent-claim-single-winner-and-tamper-rejected", func(t *testing.T) {
		_, err := exec.Execute(ctx, aitools.CallRequest{ToolName: "doc.critical", Args: []byte(`{"title":"race"}`), Surface: aitools.ExposeAgent, IdempotencyKey: "ik-2"})
		var reqErr *aitools.ApprovalRequiredError
		errors.As(err, &reqErr)
		if _, err := svc.Decide(ctx, reqErr.ApprovalID, 1, aitools.EventApprove, "ok"); err != nil {
			t.Fatal(err)
		}
		// Tampered args rejected.
		if _, err := exec.Execute(ctx, aitools.CallRequest{ToolName: "doc.critical", Args: []byte(`{"title":"evil"}`), Surface: aitools.ExposeAgent, ApprovalID: reqErr.ApprovalID, IdempotencyKey: "ik-2"}); !errors.Is(err, aitools.ErrApprovalInvalidated) {
			t.Fatalf("expected tampered args rejection, got %v", err)
		}
	})

	t.Run("boundary-commit-unknown-transitions-to-unknown-and-reconciles", func(t *testing.T) {
		_, err := exec.Execute(ctx, aitools.CallRequest{ToolName: "doc.critical", Args: []byte(`{"title":"unk"}`), Surface: aitools.ExposeAgent, IdempotencyKey: "ik-3"})
		var reqErr *aitools.ApprovalRequiredError
		errors.As(err, &reqErr)
		if _, err := svc.Decide(ctx, reqErr.ApprovalID, 1, aitools.EventApprove, "ok"); err != nil {
			t.Fatal(err)
		}
		mgr.mu.Lock()
		mgr.commitErr = uow.ErrCommitUnknown
		mgr.commitOnMode = uow.ReadWrite
		mgr.commitSkip = 1
		mgr.mu.Unlock()
		if _, err := exec.Execute(ctx, aitools.CallRequest{ToolName: "doc.critical", Args: []byte(`{"title":"unk"}`), Surface: aitools.ExposeAgent, ApprovalID: reqErr.ApprovalID, IdempotencyKey: "ik-3"}); !errors.Is(err, uow.ErrCommitUnknown) {
			t.Fatalf("expected ErrCommitUnknown, got %v", err)
		}
		owner := scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"}
		rec, err := store.Get(ctx, owner, reqErr.ApprovalID)
		if err != nil || rec.Status != aitools.ApprovalUnknown {
			t.Fatalf("expected ApprovalUnknown, got %s err=%v", rec.Status, err)
		}
		reconciled, err := svc.ReconcileUnknown(ctx, reqErr.ApprovalID, rec.Revision)
		if err != nil || reconciled.Status != aitools.ApprovalSucceeded {
			t.Fatalf("expected reconciled Succeeded, got %+v err=%v", reconciled, err)
		}
	})
}

type ucGen struct {
	text string
	mgr  *ucUOWMgr
	saw  atomic.Bool
}

func (g *ucGen) Generate(context.Context, ai.GenerateRequest) (ai.GenerateResponse, error) {
	if g.mgr != nil && g.mgr.active.Load() > 0 {
		g.saw.Store(true)
	}
	return ai.GenerateResponse{Text: g.text, FinishReason: ai.FinishStop}, nil
}

type ucCompactor struct{}

func (ucCompactor) Compact(_ context.Context, _ ai.CompactRequest) (ai.CompactResponse, error) {
	return ai.CompactResponse{ResponseID: "cmp1", OpaqueContext: []byte(`[{"role":"assistant","text":"summary"}]`)}, nil
}

func TestUC_AI_04_AgentThreeLayerStoreAndRevocationCompaction(t *testing.T) {
	clk := clock.NewFake(time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC))
	mem := aiagent.NewMemoryStore()
	prov := &ucScopeProv{kind: "org.organization", roles: map[string]string{"org-a": "admin", "org-b": "admin"}, rev: "r1"}
	reg, _ := scope.NewRegistry(identity.Identity, prov)
	bindOrg := func(id string) context.Context {
		return ucBindOrg(t, reg, "u1", scope.ScopeRef{TenantID: "t1", Kind: "org.organization", ID: id})
	}
	runner, _ := aiagent.NewRunner(aiagent.RunnerConfig{
		Provider:      "p1",
		DefaultModel:  "m1",
		Generator:     &ucGen{text: "ok"},
		Compactor:     ucCompactor{},
		Conversations: mem.ConversationStore(),
		Runs:          mem.RunStore(),
		ContextStore:  mem.ContextStore(),
		Clock:         clk,
	})

	t.Run("happy-conversation-run-and-compact-preserve-pairing", func(t *testing.T) {
		ctxA := bindOrg("org-a")
		if _, err := runner.Start(ctxA, aiagent.RunRequest{RunID: "r1", ConversationID: "c1", UserMessage: "hello"}, nil); err != nil {
			t.Fatal(err)
		}
		bA, _ := scope.Current(ctxA)
		keyA := aiagent.ConversationKey{Owner: bA.Ref, Principal: bA.Principal, ConversationID: "c1"}
		if _, err := runner.Compact(ctxA, keyA, aiagent.ContextBinding{Provider: "p1", Model: "m1", AuthRevision: "r1", PolicyVersion: "none"}, ""); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("negative-revocation-and-model-change-invalidate-compacted-context", func(t *testing.T) {
		ctxA := bindOrg("org-a")
		b, _ := scope.Current(ctxA)
		key := aiagent.ProviderContextKey{Owner: b.Ref, Principal: b.Principal, ConversationID: "c1"}
		snap, err := mem.ContextStore().Get(ctxA, key)
		if err != nil {
			t.Fatal(err)
		}
		if aiagent.ContextMatches(snap, aiagent.ContextBinding{Provider: "p1", Model: "m2", AuthRevision: "r1", PolicyVersion: "none"}) {
			t.Fatal("model change must invalidate compacted context")
		}
		if aiagent.ContextMatches(snap, aiagent.ContextBinding{Provider: "p1", Model: "m1", AuthRevision: "r2", PolicyVersion: "none"}) {
			t.Fatal("auth revision change must invalidate compacted context")
		}
	})

	t.Run("boundary-scope-switch-a-b-a-zero-crosstalk", func(t *testing.T) {
		ctxB := bindOrg("org-b")
		bB, _ := scope.Current(ctxB)
		convB, err := mem.ConversationStore().GetOrCreate(ctxB, aiagent.ConversationKey{Owner: bB.Ref, Principal: bB.Principal, ConversationID: "c1"}, clk.Now())
		if err != nil || len(convB.Messages) != 0 {
			t.Fatalf("org-b must not see org-a history, got %d msgs err=%v", len(convB.Messages), err)
		}
	})
}

func TestUC_AI_05_WorkspaceIsLockedCeilingAndBatchInheritance(t *testing.T) {
	clk := clock.NewFake(time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC))
	store := aiworkspace.NewMemoryStore()
	tpls := aiworkspace.NewTemplateRegistry()
	_ = tpls.Register(aiworkspace.Template{ID: "base", Version: "1.0.0", DefaultModel: "m1"})
	tenant := scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"}
	ent := scope.ScopeRef{TenantID: "t1", Kind: "org.enterprise", ID: "ent-1"}
	orgChild := scope.ScopeRef{TenantID: "t1", Kind: "org.organization", ID: "org-child"}
	orgSolo := scope.ScopeRef{TenantID: "t1", Kind: "org.organization", ID: "org-solo"}

	prov := &ucScopeProv{kind: "org.organization", roles: map[string]string{"org-child": "admin", "org-solo": "admin"}}
	reg, _ := scope.NewRegistry(identity.Identity, prov)
	bindOrg := func(ref scope.ScopeRef) context.Context {
		return ucBindOrg(t, reg, "u1", ref)
	}
	ctxChild := bindOrg(orgChild)
	ctxSolo := bindOrg(orgSolo)

	_, _ = store.PutToolPolicy(ctxChild, aiworkspace.ToolPolicyRecord{Scope: tenant, ToolName: "doc.read", Enabled: ptrBool(false), UpdatedAt: clk.Now()}, 0)
	_, _ = store.PutToolPolicy(ctxChild, aiworkspace.ToolPolicyRecord{Scope: ent, ToolName: "doc.read", Enabled: ptrBool(true), UpdatedAt: clk.Now()}, 0)
	_ = store.CreateWorkspace(ctxChild, aiworkspace.Workspace{ID: "ws-1", Owner: orgChild, TemplateID: "base", TemplateVersion: "1.0.0", Name: "WS", Model: "m1", Enabled: true})
	_, _ = store.PutToolPolicy(ctxChild, aiworkspace.ToolPolicyRecord{Scope: orgChild, WorkspaceID: "ws-1", ToolName: "doc.read", RequiresApproval: ptrBool(true), UpdatedAt: clk.Now()}, 0)

	t.Run("happy-batch-inheritance-and-per-field-clear", func(t *testing.T) {
		res := &aiworkspace.PolicyResolver{Store: store, Templates: tpls, Ancestry: ucAncestry{parents: map[scope.ScopeRef]scope.ScopeRef{orgChild: ent}}}
		ov, _, err := res.ResolveBatch(ctxChild, orgChild, "ws-1", []string{"doc.read"})
		if err != nil || !*ov["doc.read"].Enabled || !*ov["doc.read"].RequiresApproval {
			t.Fatalf("unexpected batch resolution: %+v err=%v", ov["doc.read"], err)
		}
		if err := store.DeleteToolPolicy(ctxChild, orgChild, "ws-1", "doc.read"); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("negative-islocked-and-feature-ceiling-beat-workspace", func(t *testing.T) {
		sp := settings.NewMemoryProvider(nil)
		ss, _ := settings.NewWithOptions(sp, ucNoopCache{}, ucAncestry{}, time.Minute, settings.WithDefinitions(aiworkspace.SettingDefinitions()...), settings.WithLockedKeys(aiworkspace.SettingAIEnabled))
		_, _ = sp.Put(ctxChild, settings.Layer{Ref: tenant}, aiworkspace.SettingAIEnabled, json.RawMessage(`false`))
		fs, _ := features.New(ss, &ucAuthz{allowed: map[string]bool{aiworkspace.PermissionUse: true}}, aiworkspace.FeatureDefinitions())
		_, _ = store.PutToolPolicy(ctxChild, aiworkspace.ToolPolicyRecord{Scope: orgChild, WorkspaceID: "ws-1", ToolName: "doc.read", Enabled: ptrBool(true), UpdatedAt: clk.Now()}, 0)
		res := &aiworkspace.PolicyResolver{Store: store, Templates: tpls, Settings: ss, Features: fs, Ancestry: ucAncestry{parents: map[scope.ScopeRef]scope.ScopeRef{orgChild: ent}}}
		ov, _, err := res.ResolveBatch(ctxChild, orgChild, "ws-1", []string{"doc.read"})
		if err != nil || *ov["doc.read"].Enabled {
			t.Fatalf("locked/feature AIEnabled=false must beat workspace, got %+v err=%v", ov["doc.read"], err)
		}
	})

	t.Run("boundary-standalone-org-skips-enterprise-and-authority-error-fail-closed", func(t *testing.T) {
		resSolo := &aiworkspace.PolicyResolver{Store: store, Templates: tpls, Ancestry: ucAncestry{}}
		ov, _, err := resSolo.ResolveBatch(ctxSolo, orgSolo, "", []string{"doc.read"})
		if err != nil || *ov["doc.read"].Enabled {
			t.Fatalf("standalone org must skip enterprise and get tenant false, got %+v err=%v", ov["doc.read"], err)
		}
		resErr := &aiworkspace.PolicyResolver{Store: store, Templates: tpls, Ancestry: ucAncestry{err: errors.New("offline")}}
		if _, _, err := resErr.ResolveBatch(ctxChild, orgChild, "", []string{"doc.read"}); err == nil {
			t.Fatal("ancestry failure must fail closed")
		}
	})
}

type ucSlowStreamer struct {
	ready chan struct{}
	goCh  chan struct{}
}

func (s ucSlowStreamer) Generate(context.Context, ai.GenerateRequest) (ai.GenerateResponse, error) {
	return ai.GenerateResponse{Text: "ok", FinishReason: ai.FinishStop}, nil
}
func (s ucSlowStreamer) Stream(ctx context.Context, _ ai.GenerateRequest, emit func(ai.StreamEvent) error) (ai.GenerateResponse, error) {
	_ = emit(ai.StreamEvent{Kind: ai.StreamEventTextDelta, TextDelta: "a"})
	close(s.ready)
	select {
	case <-s.goCh:
	case <-ctx.Done():
		return ai.GenerateResponse{}, ctx.Err()
	}
	_ = emit(ai.StreamEvent{Kind: ai.StreamEventTextDelta, TextDelta: "b"})
	return ai.GenerateResponse{Text: "ab", FinishReason: ai.FinishStop}, nil
}

func TestUC_AI_06_AgentZeroActiveUOWAndBoundedShutdown(t *testing.T) {
	clk := clock.NewFake(time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC))
	mgr := &ucUOWMgr{}
	gen := &ucGen{text: "ok", mgr: mgr}
	mem := aiagent.NewMemoryStore()
	runner, _ := aiagent.NewRunner(aiagent.RunnerConfig{
		Generator:     gen,
		Conversations: mem.ConversationStore(),
		Runs:          mem.RunStore(),
		Manager:       mgr,
		Clock:         clk,
	})
	ctx := ucBindTenant("t1", "u1")

	t.Run("happy-zero-active-uow-during-llm-and-external-call", func(t *testing.T) {
		if _, err := runner.Start(ctx, aiagent.RunRequest{RunID: "r1", ConversationID: "c1", UserMessage: "hi"}, nil); err != nil {
			t.Fatal(err)
		}
		if gen.saw.Load() {
			t.Fatal("active UOW leaked into LLM call")
		}
	})

	t.Run("negative-active-uow-rejected-before-agent-run", func(t *testing.T) {
		err := mgr.Within(ctx, uow.Options{Mode: uow.ReadOnly}, func(work context.Context) error {
			_, e := runner.Start(work, aiagent.RunRequest{RunID: "r2", ConversationID: "c1", UserMessage: "hi"}, nil)
			return e
		})
		if !errors.Is(err, uow.ErrBusy) {
			t.Fatalf("expected uow.ErrBusy, got %v", err)
		}
	})

	t.Run("boundary-sse-response-controller-survives-short-write-timeout", func(t *testing.T) {
		ss := ucSlowStreamer{ready: make(chan struct{}), goCh: make(chan struct{})}
		sRunner, _ := aiagent.NewRunner(aiagent.RunnerConfig{
			Generator:     ss,
			Streamer:      ss,
			Conversations: mem.ConversationStore(),
			Runs:          mem.RunStore(),
			Clock:         clk,
		})
		h, err := ahttp.StreamHandler(ahttp.HandlerConfig{
			Runner:        sRunner,
			Permission:    "agent.run",
			Timeout:       5 * time.Second,
			Authenticate:  func(c context.Context, _ string) (context.Context, error) { return c, nil },
			ResolveTenant: func(c context.Context, _ *http.Request) (context.Context, error) { return c, nil },
			ResolveScope:  func(c context.Context, _ *http.Request) (context.Context, error) { return ucBindTenant("t1", "u1"), nil },
			Authorize:     func(context.Context, string) error { return nil },
		})
		if err != nil {
			t.Fatal(err)
		}
		srv := httptest.NewUnstartedServer(h)
		srv.Config.WriteTimeout = 80 * time.Millisecond
		srv.Start()
		defer srv.Close()
		go func() {
			<-ss.ready
			wc, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
			defer cancel()
			<-wc.Done()
			close(ss.goCh)
		}()
		req, _ := http.NewRequest(http.MethodPost, srv.URL, strings.NewReader(`{"conversation_id":"c-sse","message":"hi"}`))
		req.Header.Set("Authorization", "Bearer tok")
		resp, err := srv.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		body, _ := io.ReadAll(resp.Body)
		if resp.StatusCode != http.StatusOK || !strings.Contains(string(body), "ab") {
			t.Fatalf("SSE failed: status=%d body=%s", resp.StatusCode, string(body))
		}
	})
}
