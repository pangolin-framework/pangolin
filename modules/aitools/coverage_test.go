package aitools_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/application"
	"github.com/pangolin-framework/pangolin/kernel/app"
	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/kernel/di"
	"github.com/pangolin-framework/pangolin/modules/aitools"
	"github.com/pangolin-framework/pangolin/persistence/idempotency"
	"github.com/pangolin-framework/pangolin/security/keyring"
	"github.com/pangolin-framework/pangolin/security/policy"
	"github.com/pangolin-framework/pangolin/security/scope"
)

type cfgMap map[string]string

func (m cfgMap) Lookup(k string) (string, bool) {
	v, ok := m[k]
	return v, ok
}

func TestAIToolsModuleAndApprovalEdgeCoverage(t *testing.T) {
	s := aitools.DefaultSettings()
	if s.Clone() != s {
		t.Fatal("Clone mismatch")
	}
	if err := s.Validate(); err != nil {
		t.Fatal(err)
	}
	for _, mutate := range []func(*aitools.Settings){
		func(x *aitools.Settings) { x.MaxInputBytes = 0 },
		func(x *aitools.Settings) { x.MaxOutputBytes = 0 },
		func(x *aitools.Settings) { x.DefaultApprovalTTL = 0 },
	} {
		bad := aitools.DefaultSettings()
		mutate(&bad)
		if err := bad.Validate(); err == nil {
			t.Fatal("expected validation failure")
		}
	}
	_ = aitools.BindSettings(nil, nil)
	if err := aitools.BindSettings(cfgMap{
		"aitools.max_input_bytes":           "1024",
		"aitools.max_output_bytes":          "2048",
		"aitools.default_approval_ttl":      "2h",
		"aitools.require_durable_approvals": "true",
	}, &s); err != nil {
		t.Fatal(err)
	}
	for _, badCfg := range []cfgMap{
		{"aitools.max_input_bytes": "x"},
		{"aitools.max_output_bytes": "x"},
		{"aitools.default_approval_ttl": "x"},
		{"aitools.require_durable_approvals": "x"},
	} {
		if err := aitools.BindSettings(badCfg, &s); err == nil {
			t.Fatal("expected bind error")
		}
	}
	m := aitools.NewModule()
	ctxRun, cancel := context.WithCancel(context.Background())
	if err := app.Run(ctxRun, m, app.OnReady(cancel)); err != nil {
		t.Fatalf("app.Run aitools module: %v", err)
	}

	// Error, Unwrap, String, and catalog helpers.
	var nilErr *aitools.ApprovalRequiredError
	if nilErr.Error() == "" || !errors.Is(nilErr, aitools.ErrApprovalRequired) {
		t.Fatal("nil ApprovalRequiredError")
	}
	errObj := &aitools.ApprovalRequiredError{ApprovalID: "a1", ToolName: "t1"}
	if errObj.Error() == "" || !errors.Is(errObj, aitools.ErrApprovalRequired) {
		t.Fatal("ApprovalRequiredError mismatch")
	}
	if aitools.KindQuery.String() != "query" || aitools.KindCommand.String() != "command" || aitools.OperationKind(99).String() != "unknown" {
		t.Fatal("OperationKind.String mismatch")
	}
	if aitools.OriginLocal.String() != "local" || aitools.OriginExternal.String() != "external" || aitools.ToolOrigin(99).String() != "unknown" {
		t.Fatal("ToolOrigin.String mismatch")
	}

	// Expire, DecryptArgs, NewIdempotencyReconciler, Catalog Version/Lookup/List.
	clk := clock.NewFake(time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC))
	mgr := &fakeUOWManager{}
	authz := &fakeAuthz{allowed: map[string]bool{aitools.PermissionApprovalDecide: true}}
	store := aitools.NewMemoryApprovalStore()
	if store.Durable() {
		t.Fatal("MemoryApprovalStore must not claim Durable")
	}
	memKeys, err := keyring.NewMemoryStore()
	if err != nil {
		t.Fatal(err)
	}
	km, err := keyring.NewManager(memKeys, keyring.WithClock(clk))
	if err != nil {
		t.Fatal(err)
	}
	enc, err := keyring.NewAESGCMEncryptor(km, true)
	if err != nil {
		t.Fatal(err)
	}
	svc, err := aitools.NewApprovalService(aitools.ApprovalServiceConfig{
		Manager:    mgr,
		Store:      store,
		Authorizer: authz,
		Audit:      &fakeAudit{},
		Encryptor:  enc,
		Clock:      clk,
	})
	if err != nil {
		t.Fatal(err)
	}
	owner := scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"}
	ctx := bindTenant(t, "t1", "u1")
	aad := aitools.ApprovalAAD(owner, "ap-exp", "doc.create")
	cipherArgs, err := enc.Encrypt(ctx, "aitools.approval", []byte(`{"x":1}`), aad)
	if err != nil {
		t.Fatal(err)
	}
	rec, err := store.Create(ctx, aitools.ApprovalRecord{
		ApprovalID:    "ap-exp",
		Owner:         owner,
		Initiator:     scope.PrincipalRef{Kind: "user", ID: "u1"},
		ToolSource:    "local",
		ToolName:      "doc.create",
		ToolVersion:   "1.0.0",
		Status:        aitools.ApprovalPending,
		EncryptedArgs: cipherArgs,
		ExpiresAt:     clk.Now().Add(time.Minute),
		CreatedAt:     clk.Now(),
		UpdatedAt:     clk.Now(),
	})
	if err != nil {
		t.Fatal(err)
	}
	plain, err := svc.DecryptArgs(ctx, rec)
	if err != nil || string(plain) != `{"x":1}` {
		t.Fatalf("DecryptArgs: %q err=%v", string(plain), err)
	}
	// Cannot expire before ExpiresAt.
	if _, err := svc.Expire(ctx, "ap-exp", 1); err == nil {
		t.Fatal("expected error expiring early")
	}
	clk.Advance(2 * time.Minute)
	expired, err := svc.Expire(ctx, "ap-exp", 1)
	if err != nil || expired.Status != aitools.ApprovalExpired {
		t.Fatalf("Expire failed: %+v err=%v", expired, err)
	}
	if _, err := aitools.NewIdempotencyReconciler(nil, nil); err == nil {
		t.Fatal("expected error on nil reconciler deps")
	}
	if _, err := svc.Decide(ctx, "ap-exp", 2, aitools.EventExpire, ""); err == nil {
		t.Fatal("expected invalid decision event error")
	}
	// Approval state machine extra branches.
	if _, err := aitools.TransitionApproval(aitools.ApprovalPending, aitools.EventReject, clk.Now().Add(time.Hour), clk.Now()); err != nil {
		t.Fatal(err)
	}
	if _, err := aitools.TransitionApproval(aitools.ApprovalPending, aitools.EventCancel, clk.Now().Add(time.Hour), clk.Now()); err != nil {
		t.Fatal(err)
	}
	if _, err := aitools.TransitionApproval(aitools.ApprovalApproved, aitools.EventExpire, clk.Now().Add(-time.Second), clk.Now()); err != nil {
		t.Fatal(err)
	}
	if _, err := aitools.TransitionApproval(aitools.ApprovalApproved, aitools.EventInvalidate, clk.Now().Add(time.Hour), clk.Now()); err != nil {
		t.Fatal(err)
	}
	if _, err := aitools.TransitionApproval(aitools.ApprovalExecuting, aitools.EventCompleteFailure, clk.Now().Add(time.Hour), clk.Now()); err != nil {
		t.Fatal(err)
	}
	if _, err := aitools.TransitionApproval(aitools.ApprovalUnknown, aitools.EventReconcileFailed, clk.Now().Add(time.Hour), clk.Now()); err != nil {
		t.Fatal(err)
	}
	if _, err := aitools.TransitionApproval(aitools.ApprovalPending, aitools.EventClaim, clk.Now().Add(time.Hour), clk.Now()); err == nil {
		t.Fatal("expected invalid transition")
	}

	reg := aitools.NewRegistry()
	if err := aitools.RegisterQuery(reg, aitools.QueryDef[searchIn, searchOut]{
		Name: "q1", Version: "1.0.0", Description: "desc", Permission: "p",
		Exposure: aitools.ExposeAgent,
		Handler:  func(context.Context, searchIn) (searchOut, error) { return searchOut{}, nil },
	}); err != nil {
		t.Fatal(err)
	}
	cat, err := reg.Seal()
	if err != nil {
		t.Fatal(err)
	}
	if cat.Version() == "" || len(cat.List()) != 1 {
		t.Fatal("unexpected catalog Version/List")
	}
	if _, ok := cat.Lookup("q1"); !ok {
		t.Fatal("expected q1 lookup")
	}
	if _, ok := cat.Lookup("missing"); ok {
		t.Fatal("expected missing lookup")
	}
	// Invalid executor & service constructors + RegisterQuery/Command error checks + PermissionForIdempotencyOp.
	if _, err := aitools.NewExecutor(aitools.ExecutorConfig{}); err == nil {
		t.Fatal("expected invalid executor error")
	}
	if _, err := aitools.NewApprovalService(aitools.ApprovalServiceConfig{}); err == nil {
		t.Fatal("expected invalid approval service error")
	}
	if _, ok := cat.PermissionForIdempotencyOp("missing"); ok {
		t.Fatal("expected missing idempotency op")
	}
	if _, err := store.Get(ctx, owner, "missing"); !errors.Is(err, aitools.ErrNotFound) {
		t.Fatalf("expected ErrNotFound, got %v", err)
	}
	if _, err := store.Create(ctx, rec); !errors.Is(err, aitools.ErrConflict) {
		t.Fatalf("expected ErrConflict dup create, got %v", err)
	}
	if _, err := store.Transition(ctx, owner, "missing", 1, aitools.ApprovalTransitionUpdate{}); !errors.Is(err, aitools.ErrNotFound) {
		t.Fatalf("expected ErrNotFound, got %v", err)
	}
	if _, err := svc.Decide(context.Background(), "ap-exp", 1, aitools.EventApprove, ""); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("expected ErrDenied without scope, got %v", err)
	}
	if _, err := svc.Expire(context.Background(), "ap-exp", 1); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("expected ErrDenied without scope, got %v", err)
	}
	if _, err := svc.ReconcileUnknown(context.Background(), "ap-exp", 1); !errors.Is(err, aitools.ErrReconciliationRequired) {
		t.Fatalf("expected ErrReconciliationRequired without reconciler, got %v", err)
	}
	if err := aitools.RegisterQuery(reg, aitools.QueryDef[searchIn, searchOut]{}); err == nil {
		t.Fatal("expected invalid query def error")
	}
	if err := aitools.RegisterCommand(reg, aitools.CommandDef[createIn, createOut]{}); err == nil {
		t.Fatal("expected invalid cmd def error")
	}
	if err := aitools.RegisterQuery(nil, aitools.QueryDef[searchIn, searchOut]{}); err == nil {
		t.Fatal("expected nil reg error")
	}
	if err := aitools.RegisterCommand(nil, aitools.CommandDef[createIn, createOut]{}); err == nil {
		t.Fatal("expected nil reg error")
	}
	if err := aitools.RegisterPermissions(nil); err == nil {
		t.Fatal("expected nil builder error")
	}
	// Invalid Execute requests.
	mgr2 := &fakeUOWManager{}
	exec2, err := aitools.NewExecutor(aitools.ExecutorConfig{
		Catalog: cat, Runner: mustRunner(t, mgr2, authz), Manager: mgr2, Authorizer: authz,
		RequireDurableApprovals: true, ApprovalStore: store,
	})
	if err == nil || exec2 != nil {
		t.Fatal("expected ErrDurableStoreRequired for MemoryApprovalStore")
	}
	exec3, err := aitools.NewExecutor(aitools.ExecutorConfig{
		Catalog: cat, Runner: mustRunner(t, mgr2, authz), Manager: mgr2, Authorizer: authz,
		ApprovalStore: store, Audit: &fakeAudit{}, Clock: clk,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := exec3.Execute(ctx, aitools.CallRequest{}); err == nil {
		t.Fatal("expected invalid call error")
	}
	if _, err := exec3.Execute(context.Background(), aitools.CallRequest{ToolName: "q1", Surface: aitools.ExposeAgent}); !errors.Is(err, scope.ErrDenied) {
		t.Fatal("expected missing scope error")
	}
	if _, err := exec3.Execute(ctx, aitools.CallRequest{ToolName: "no.such.tool", Surface: aitools.ExposeAgent}); !errors.Is(err, aitools.ErrNotFound) {
		t.Fatal("expected ErrNotFound")
	}
	if _, err := exec3.Execute(ctx, aitools.CallRequest{ToolName: "q1", Surface: aitools.ExposeMCP}); !errors.Is(err, aitools.ErrExposureDenied) {
		t.Fatal("expected ErrExposureDenied")
	}
	// ApprovalService.ReconcileUnknown with non-Unknown record & missing scope.
	svc2, _ := aitools.NewApprovalService(aitools.ApprovalServiceConfig{
		Manager: mgr, Store: store, Authorizer: authz, Audit: &fakeAudit{},
		Reconciler: fakeReconciler{state: "pending"}, Clock: clk,
	})
	if _, err := svc2.ReconcileUnknown(ctx, "ap-exp", 2); !errors.Is(err, aitools.ErrApprovalInvalidTransition) {
		t.Fatalf("expected invalid transition on Expired, got %v", err)
	}
	if _, err := svc2.ReconcileUnknown(context.Background(), "ap-exp", 2); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("expected ErrDenied without scope, got %v", err)
	}
	// Query policy deny & invalid JSON input.
	authzAll := &fakeAuthz{allowed: map[string]bool{"p": true}}
	exec4, _ := aitools.NewExecutor(aitools.ExecutorConfig{
		Catalog: cat, Runner: mustRunner(t, mgr2, authzAll), Manager: mgr2, Authorizer: authzAll,
		PolicyStore: fakePolicyStore{overrides: map[string]aitools.ToolPolicyOverride{"q1": {Enabled: boolPtr(false)}}},
		Clock:       clk,
	})
	if _, err := exec4.Execute(ctx, aitools.CallRequest{ToolName: "q1", Args: []byte(`{"keyword":"x"}`), Surface: aitools.ExposeAgent}); !errors.Is(err, aitools.ErrPolicyDenied) {
		t.Fatalf("expected ErrPolicyDenied, got %v", err)
	}
	exec5, _ := aitools.NewExecutor(aitools.ExecutorConfig{
		Catalog: cat, Runner: mustRunner(t, mgr2, authzAll), Manager: mgr2, Authorizer: authzAll, Clock: clk,
	})
	if _, err := exec5.Execute(ctx, aitools.CallRequest{ToolName: "q1", Args: []byte(`{bad`), Surface: aitools.ExposeAgent}); err == nil {
		t.Fatal("expected malformed JSON error")
	}
	// RegisterPermissions valid builder + ScopedQuery/ScopedCommand + AllowedScopeKinds normalization.
	pb := policy.NewDefinitionBuilder()
	if err := aitools.RegisterPermissions(pb); err != nil {
		t.Fatal(err)
	}
	reg2 := aitools.NewRegistry()
	if err := aitools.RegisterQuery(reg2, aitools.QueryDef[searchIn, searchOut]{
		Name: "q.scoped", Version: "1.0.0", Description: "Scoped query", Permission: "p",
		AllowedScopeKinds: []string{"tenant", "tenant"},
		Exposure:          aitools.ExposeAgent,
		Handler: aitools.ScopedQuery(func(context.Context) (di.Scope, error) {
			return nil, errors.New("open failed")
		}, func(struct{}, context.Context, searchIn) (searchOut, error) { return searchOut{}, nil }),
	}); err != nil {
		t.Fatal(err)
	}
	if err := aitools.RegisterCommand(reg2, aitools.CommandDef[createIn, createOut]{
		Name: "c.scoped", Version: "1.0.0", Description: "Scoped cmd", Permission: "p",
		IdempotencyOp:     "p",
		RiskLevel:         aitools.RiskLowWrite,
		AllowedScopeKinds: []string{"tenant"},
		Exposure:          aitools.ExposeAgent,
		Handler: aitools.ScopedCommand(func(context.Context) (di.Scope, error) {
			return nil, nil
		}, func(struct{}, context.Context, createIn) (createOut, error) { return createOut{}, nil }),
	}); err != nil {
		t.Fatal(err)
	}
	cat2, err := reg2.Seal()
	if err != nil {
		t.Fatal(err)
	}
	exec6, _ := aitools.NewExecutor(aitools.ExecutorConfig{
		Catalog: cat2, Runner: mustRunner(t, mgr2, authzAll), Manager: mgr2, Authorizer: authzAll, Clock: clk,
	})
	if _, err := exec6.Execute(ctx, aitools.CallRequest{ToolName: "q.scoped", Args: []byte(`{"keyword":"k"}`), Surface: aitools.ExposeAgent}); err == nil {
		t.Fatal("expected open scope error")
	}
	// Invalid AllowedScopeKinds wildcard rejected.
	if err := aitools.RegisterQuery(aitools.NewRegistry(), aitools.QueryDef[searchIn, searchOut]{
		Name: "q.bad", Version: "1.0.0", Description: "Bad", Permission: "p",
		AllowedScopeKinds: []string{"*"}, Exposure: aitools.ExposeAgent,
		Handler: func(context.Context, searchIn) (searchOut, error) { return searchOut{}, nil },
	}); err == nil {
		t.Fatal("expected wildcard scope kind error")
	}
	// Check duplicate registration & bad semver.
	if err := aitools.RegisterQuery(reg2, aitools.QueryDef[searchIn, searchOut]{
		Name: "q.badver", Version: "nope", Description: "Bad", Permission: "p", Exposure: aitools.ExposeAgent,
		Handler: func(context.Context, searchIn) (searchOut, error) { return searchOut{}, nil },
	}); err == nil {
		t.Fatal("expected bad semver error")
	}
	// ScopedQuery with real di container opening & closing scope + nil args + SelfManaged CommandDef + ResourcePolicy + Encryptor on Executor.
	diReg, err := di.NewRegistry(time.Second)
	if err != nil {
		t.Fatal(err)
	}
	type svcStub struct{}
	if err := diReg.Provide(di.Provider{
		Key:      di.NewKey[svcStub]("github.com/pangolin-framework/pangolin/modules/aitools_test.svcStub"),
		Lifetime: di.Operation,
		Factory:  func(context.Context, di.Resolver) (any, di.Cleanup, error) { return svcStub{}, nil, nil },
	}); err != nil {
		t.Fatal(err)
	}
	container, err := diReg.Seal(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	scopedFn := aitools.ScopedQuery(func(c context.Context) (di.Scope, error) {
		return container.OpenScope(c)
	}, func(_ svcStub, _ context.Context, in searchIn) (searchOut, error) {
		return searchOut{Items: []string{in.Keyword}}, nil
	})
	if out, err := scopedFn(ctx, searchIn{Keyword: "ok"}); err != nil || len(out.Items) != 1 {
		t.Fatalf("ScopedQuery real DI failed: %+v err=%v", out, err)
	}
	if _, err := scopedFn(nil, searchIn{}); err == nil {
		t.Fatal("expected nil ctx error")
	}
	reg3 := aitools.NewRegistry()
	_ = aitools.RegisterCommand(reg3, aitools.CommandDef[createIn, createOut]{
		Name: "cmd.rp", Version: "1.0.0", Description: "RP", Permission: "p",
		IdempotencyOp: "p", RiskLevel: aitools.RiskLowWrite, AllowAutoApprove: true,
		ExecutionMode: aitools.ExecutionSelfManaged, Exposure: aitools.ExposeAgent,
		ResourcePolicy: func(_ context.Context, in createIn) error {
			if in.Title == "deny" {
				return scope.ErrDenied
			}
			return nil
		},
		Handler: func(_ context.Context, in createIn) (createOut, error) { return createOut{ID: in.Title}, nil },
	})
	_ = aitools.RegisterCommand(reg3, aitools.CommandDef[createIn, createOut]{
		Name: "cmd.enc", Version: "1.0.0", Description: "Enc", Permission: "p",
		IdempotencyOp: "p", RiskLevel: aitools.RiskHighWrite, AllowAutoApprove: false,
		Exposure: aitools.ExposeAgent,
		Handler:  func(_ context.Context, in createIn) (createOut, error) { return createOut{ID: in.Title}, nil },
	})
	cat3, err := reg3.Seal()
	if err != nil {
		t.Fatal(err)
	}
	fAuto := false
	execEnc, err := aitools.NewExecutor(aitools.ExecutorConfig{
		Catalog: cat3, Runner: mustRunner(t, mgr2, authzAll), Manager: mgr2, Authorizer: authzAll,
		ApprovalStore: store, Audit: &fakeAudit{}, Encryptor: enc, Clock: clk,
		PolicyStore: fakePolicyStore{overrides: map[string]aitools.ToolPolicyOverride{"cmd.rp": {RequiresApproval: &fAuto}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := execEnc.Execute(ctx, aitools.CallRequest{ToolName: "cmd.rp", Args: []byte(`{"title":"ok"}`), Surface: aitools.ExposeAgent}); err != nil {
		t.Fatalf("SelfManaged cmd ok failed: %v", err)
	}
	if _, err := execEnc.Execute(ctx, aitools.CallRequest{ToolName: "cmd.rp", Args: []byte(`{"title":"deny"}`), Surface: aitools.ExposeAgent}); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("SelfManaged cmd deny failed: %v", err)
	}
	if _, err := execEnc.Execute(ctx, aitools.CallRequest{ToolName: "cmd.enc", Args: []byte(`{"title":"secret"}`), Surface: aitools.ExposeAgent}); !errors.Is(err, aitools.ErrApprovalRequired) {
		t.Fatalf("expected ErrApprovalRequired with Encryptor, got %v", err)
	}
	// ApprovalRecord clone with Actor, DecidedBy, DecidedAt.
	actor := scope.PrincipalRef{Kind: "user", ID: "actor"}
	decAt := clk.Now()
	_, err = store.Create(ctx, aitools.ApprovalRecord{
		ApprovalID: "ap-actor", Owner: owner, Initiator: scope.PrincipalRef{Kind: "user", ID: "u1"},
		Actor: &actor, DecidedBy: &actor, DecidedAt: &decAt,
		ToolSource: "local", ToolName: "cmd.enc", ToolVersion: "1.0.0", Status: aitools.ApprovalPending,
		CreatedAt: clk.Now(), UpdatedAt: clk.Now(),
	})
	if err != nil {
		t.Fatal(err)
	}
	if got, err := store.Get(ctx, owner, "ap-actor"); err != nil || got.Actor == nil || got.DecidedAt == nil {
		t.Fatalf("cloneApprovalRecord Actor/DecidedAt failed: %+v err=%v", got, err)
	}
	// Command RegisterCommand with custom invalid inputs + duplicate name + post-seal.
	if err := aitools.RegisterQuery(reg3, aitools.QueryDef[searchIn, searchOut]{
		Name: "q.after", Version: "1.0.0", Description: "d", Permission: "p", Exposure: aitools.ExposeAgent,
		Handler: func(context.Context, searchIn) (searchOut, error) { return searchOut{}, nil },
	}); err == nil {
		t.Fatal("expected post-seal error")
	}
	regDup := aitools.NewRegistry()
	_ = aitools.RegisterQuery(regDup, aitools.QueryDef[searchIn, searchOut]{
		Name: "q.dup", Version: "1.0.0", Description: "d", Permission: "p", Exposure: aitools.ExposeAgent,
		Handler: func(context.Context, searchIn) (searchOut, error) { return searchOut{}, nil },
	})
	if err := aitools.RegisterQuery(regDup, aitools.QueryDef[searchIn, searchOut]{
		Name: "q.dup", Version: "1.0.0", Description: "d", Permission: "p", Exposure: aitools.ExposeAgent,
		Handler: func(context.Context, searchIn) (searchOut, error) { return searchOut{}, nil },
	}); err == nil {
		t.Fatal("expected dup tool error")
	}
	// Query RiskReadOnly enforcement + Managed ResourcePolicy + SelfManaged decode error + unsupported schema rejections.
	if err := aitools.RegisterQuery(regDup, aitools.QueryDef[searchIn, searchOut]{
		Name: "q.bad.risk", Version: "1.0.0", Description: "d", Permission: "p", RiskLevel: aitools.RiskLowWrite, Exposure: aitools.ExposeAgent,
		Handler: func(context.Context, searchIn) (searchOut, error) { return searchOut{}, nil },
	}); err == nil {
		t.Fatal("expected query RiskReadOnly error")
	}
	type badSchemaIn struct {
		X any `json:"x"`
	}
	if err := aitools.RegisterQuery(regDup, aitools.QueryDef[badSchemaIn, searchOut]{
		Name: "q.bad.in", Version: "1.0.0", Description: "d", Permission: "p", Exposure: aitools.ExposeAgent,
		Handler: func(context.Context, badSchemaIn) (searchOut, error) { return searchOut{}, nil },
	}); err == nil {
		t.Fatal("expected unsupported query input schema error")
	}
	if err := aitools.RegisterQuery(regDup, aitools.QueryDef[searchIn, badSchemaIn]{
		Name: "q.bad.out", Version: "1.0.0", Description: "d", Permission: "p", Exposure: aitools.ExposeAgent,
		Handler: func(context.Context, searchIn) (badSchemaIn, error) { return badSchemaIn{}, nil },
	}); err == nil {
		t.Fatal("expected unsupported query output schema error")
	}
	if err := aitools.RegisterCommand(regDup, aitools.CommandDef[badSchemaIn, createOut]{
		Name: "c.bad.in", Version: "1.0.0", Description: "d", Permission: "p", RiskLevel: aitools.RiskLowWrite, Exposure: aitools.ExposeAgent,
		Handler: func(context.Context, badSchemaIn) (createOut, error) { return createOut{}, nil },
	}); err == nil {
		t.Fatal("expected unsupported command input schema error")
	}
	if err := aitools.RegisterCommand(regDup, aitools.CommandDef[createIn, badSchemaIn]{
		Name: "c.bad.out", Version: "1.0.0", Description: "d", Permission: "p", RiskLevel: aitools.RiskLowWrite, Exposure: aitools.ExposeAgent,
		Handler: func(context.Context, createIn) (badSchemaIn, error) { return badSchemaIn{}, nil },
	}); err == nil {
		t.Fatal("expected unsupported command output schema error")
	}
	regRP := aitools.NewRegistry()
	_ = aitools.RegisterQuery(regRP, aitools.QueryDef[searchIn, searchOut]{
		Name: "q.rp", Version: "1.0.0", Description: "d", Permission: "p", Exposure: aitools.ExposeAgent,
		ResourcePolicy: func(_ context.Context, in searchIn) error {
			if in.Keyword == "no" {
				return scope.ErrDenied
			}
			return nil
		},
		Handler: func(_ context.Context, in searchIn) (searchOut, error) { return searchOut{Items: []string{in.Keyword}}, nil },
	})
	_ = aitools.RegisterCommand(regRP, aitools.CommandDef[createIn, createOut]{
		Name: "c.rp", Version: "1.0.0", Description: "d", Permission: "p", IdempotencyOp: "p",
		RiskLevel: aitools.RiskLowWrite, AllowAutoApprove: true, Exposure: aitools.ExposeAgent,
		ResourcePolicy: func(_ context.Context, in createIn) error {
			if in.Title == "no" {
				return scope.ErrDenied
			}
			return nil
		},
		Handler: func(_ context.Context, in createIn) (createOut, error) { return createOut{ID: in.Title}, nil },
	})
	catRP, _ := regRP.Seal()
	rRP, _ := application.NewRunner(mgr2, authzAll, &fakeIdemp{})
	execRP, _ := aitools.NewExecutor(aitools.ExecutorConfig{
		Catalog: catRP, Runner: rRP, Manager: mgr2, Authorizer: authzAll,
		PolicyStore: fakePolicyStore{overrides: map[string]aitools.ToolPolicyOverride{"c.rp": {RequiresApproval: &fAuto}}},
		Clock:       clk,
	})
	if _, err := execRP.Execute(ctx, aitools.CallRequest{ToolName: "q.rp", Args: []byte(`{"keyword":"no"}`), Surface: aitools.ExposeAgent}); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("expected managed query RP deny, got %v", err)
	}
	if _, err := execRP.Execute(ctx, aitools.CallRequest{ToolName: "c.rp", Args: []byte(`{"title":"no"}`), Surface: aitools.ExposeAgent, IdempotencyKey: "k-rp"}); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("expected managed command RP deny, got %v", err)
	}
	// SelfManaged bad args decode error.
	if _, err := execEnc.Execute(ctx, aitools.CallRequest{ToolName: "cmd.rp", Args: []byte(`{bad`), Surface: aitools.ExposeAgent}); err == nil {
		t.Fatal("expected SelfManaged malformed JSON error")
	}
	// ScopedQuery / ScopedCommand nil guards.
	if _, err := aitools.ScopedCommand(func(context.Context) (di.Scope, error) { return nil, nil }, func(struct{}, context.Context, createIn) (createOut, error) { return createOut{}, nil })(ctx, createIn{}); err == nil {
		t.Fatal("expected nil scope error")
	}
	if _, err := aitools.ScopedQuery[struct{}, searchIn, searchOut](nil, nil)(ctx, searchIn{}); err == nil {
		t.Fatal("expected nil openScope error")
	}
	// ReconcileUnknown with non-empty IdempotencyOp/Key returning pending -> ErrReconciliationRequired.
	_, _ = store.Create(ctx, aitools.ApprovalRecord{
		ApprovalID: "ap-unk2", Owner: owner, Initiator: scope.PrincipalRef{Kind: "user", ID: "u1"},
		ToolSource: "local", ToolName: "cmd.enc", ToolVersion: "1.0.0",
		IdempotencyOp: "p", IdempotencyKey: "k-unk",
		Status: aitools.ApprovalUnknown, CreatedAt: clk.Now(), UpdatedAt: clk.Now(),
	})
	if _, err := svc2.ReconcileUnknown(ctx, "ap-unk2", 1); !errors.Is(err, aitools.ErrReconciliationRequired) {
		t.Fatalf("expected ErrReconciliationRequired on pending reconcile, got %v", err)
	}
	// ReconcileUnknown with empty IdempotencyOp/Key -> ErrReconciliationRequired.
	_, _ = store.Create(ctx, aitools.ApprovalRecord{
		ApprovalID: "ap-unk3", Owner: owner, Initiator: scope.PrincipalRef{Kind: "user", ID: "u1"},
		ToolSource: "local", ToolName: "cmd.enc", ToolVersion: "1.0.0",
		Status: aitools.ApprovalUnknown, CreatedAt: clk.Now(), UpdatedAt: clk.Now(),
	})
	if _, err := svc2.ReconcileUnknown(ctx, "ap-unk3", 1); !errors.Is(err, aitools.ErrReconciliationRequired) {
		t.Fatalf("expected ErrReconciliationRequired on blank idem key, got %v", err)
	}
	// Approval TransitionApproval terminal error, expired approve, expired claim, and ApprovalService with failing audit.
	if _, err := aitools.TransitionApproval(aitools.ApprovalSucceeded, aitools.EventCancel, clk.Now(), clk.Now()); err == nil {
		t.Fatal("expected terminal transition error")
	}
	if _, err := aitools.TransitionApproval(aitools.ApprovalPending, aitools.EventApprove, clk.Now().Add(-time.Minute), clk.Now()); !errors.Is(err, aitools.ErrApprovalExpired) {
		t.Fatalf("expected ErrApprovalExpired approve, got %v", err)
	}
	if _, err := aitools.TransitionApproval(aitools.ApprovalApproved, aitools.EventClaim, clk.Now().Add(-time.Minute), clk.Now()); !errors.Is(err, aitools.ErrApprovalExpired) {
		t.Fatalf("expected ErrApprovalExpired claim, got %v", err)
	}
	// Seal duplicate IdempotencyOp mismatch check + empty registry Seal.
	emptyCat, err := aitools.NewRegistry().Seal()
	if err != nil || emptyCat.Version() == "" {
		t.Fatalf("empty Seal failed: %v", err)
	}
	// DecryptArgs with nil Encryptor returns plaintext copy.
	svcPlain, _ := aitools.NewApprovalService(aitools.ApprovalServiceConfig{
		Manager: mgr, Store: store, Authorizer: authz, Audit: &fakeAudit{}, Clock: clk,
	})
	if out, err := svcPlain.DecryptArgs(ctx, aitools.ApprovalRecord{EncryptedArgs: []byte(`{"a":1}`)}); err != nil || string(out) != `{"a":1}` {
		t.Fatalf("DecryptArgs plaintext failed: %q err=%v", string(out), err)
	}
	// SelfManagedQueryHandler inside active UOW / RegisterCommand duplicate / empty IdempotencyOp default.
	regSelf := aitools.NewRegistry()
	_ = aitools.RegisterQuery(regSelf, aitools.QueryDef[searchIn, searchOut]{
		Name: "q.self.rp", Version: "1.0.0", Description: "d", Permission: "p",
		ExecutionMode: aitools.ExecutionSelfManaged, Exposure: aitools.ExposeAgent,
		ResourcePolicy: func(_ context.Context, in searchIn) error {
			if in.Keyword == "no" {
				return scope.ErrDenied
			}
			return nil
		},
		Handler: func(_ context.Context, in searchIn) (searchOut, error) { return searchOut{Items: []string{in.Keyword}}, nil },
	})
	catSelf, _ := regSelf.Seal()
	execSelf, _ := aitools.NewExecutor(aitools.ExecutorConfig{
		Catalog: catSelf, Runner: mustRunner(t, mgr2, authzAll), Manager: mgr2, Authorizer: authzAll, Clock: clk,
	})
	if _, err := execSelf.Execute(ctx, aitools.CallRequest{ToolName: "q.self.rp", Args: []byte(`{"keyword":"no"}`), Surface: aitools.ExposeAgent}); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("expected SelfManaged query RP deny, got %v", err)
	}
	if _, err := execSelf.Execute(ctx, aitools.CallRequest{ToolName: "q.self.rp", Args: []byte(`{bad`), Surface: aitools.ExposeAgent}); err == nil {
		t.Fatal("expected SelfManaged query malformed JSON error")
	}
	// Nil Catalog receivers and nil/already-sealed Registry.Seal.
	var nilCat *aitools.Catalog
	if nilCat.Version() != "" || nilCat.List() != nil {
		t.Fatal("expected empty nil catalog Version/List")
	}
	if _, ok := nilCat.Lookup("x"); ok {
		t.Fatal("expected false on nil catalog Lookup")
	}
	if _, ok := nilCat.PermissionForIdempotencyOp("x"); ok {
		t.Fatal("expected false on nil catalog PermissionForIdempotencyOp")
	}
	var nilReg *aitools.Registry
	if _, err := nilReg.Seal(); err == nil {
		t.Fatal("expected error sealing nil registry")
	}
	if _, err := reg3.Seal(); err == nil {
		t.Fatal("expected error re-sealing sealed registry")
	}
	// NewIdempotencyReconciler valid construction and Query error path (no extra DB import).
	idStore, err := idempotency.New(idempotency.Config{
		MaxKeyBytes:  64,
		MaxBodyBytes: 1024,
		RetryWindow:  time.Minute,
		Retention:    time.Hour,
		Protect:      func(b []byte) ([]byte, error) { return b, nil },
		Unprotect:    func(b []byte) ([]byte, error) { return b, nil },
		Clock:        clk,
	}, func(context.Context, string) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	recAdapt, err := aitools.NewIdempotencyReconciler(mgr, idStore)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := recAdapt.Query(context.Background(), "op", "key"); err == nil {
		t.Fatal("expected scope error from reconciler Query without scope")
	}
	// ScopedQuery resolve error (unregistered DI key) and close-scope error.
	type missingSvc struct{}
	badResolveFn := aitools.ScopedQuery(func(c context.Context) (di.Scope, error) {
		return container.OpenScope(c)
	}, func(_ missingSvc, _ context.Context, _ searchIn) (searchOut, error) {
		return searchOut{}, nil
	})
	if _, err := badResolveFn(ctx, searchIn{Keyword: "k"}); err == nil {
		t.Fatal("expected DI resolve error for missingSvc")
	}
	errCloseReg, err := di.NewRegistry(time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if err := errCloseReg.Provide(di.Provider{
		Key:      di.NewKey[svcStub]("github.com/pangolin-framework/pangolin/modules/aitools_test.svcStub"),
		Lifetime: di.Operation,
		Factory: func(context.Context, di.Resolver) (any, di.Cleanup, error) {
			return svcStub{}, func(context.Context) error { return errors.New("close boom") }, nil
		},
	}); err != nil {
		t.Fatal(err)
	}
	errCloseCont, err := errCloseReg.Seal(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	errCloseFn := aitools.ScopedQuery(func(c context.Context) (di.Scope, error) {
		return errCloseCont.OpenScope(c)
	}, func(_ svcStub, _ context.Context, in searchIn) (searchOut, error) {
		return searchOut{Items: []string{in.Keyword}}, nil
	})
	if _, err := errCloseFn(ctx, searchIn{Keyword: "k"}); err == nil {
		t.Fatal("expected DI close-scope error")
	}
}

func boolPtr(v bool) *bool { return &v }

func mustRunner(t *testing.T, mgr *fakeUOWManager, authz *fakeAuthz) *application.Runner {
	t.Helper()
	r, err := application.NewRunner(mgr, authz, nil)
	if err != nil {
		t.Fatal(err)
	}
	return r
}
