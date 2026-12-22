package aiworkspace_test

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/app"
	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/modules/aitools"
	"github.com/pangolin-framework/pangolin/modules/aiworkspace"
	"github.com/pangolin-framework/pangolin/platform/features"
	"github.com/pangolin-framework/pangolin/platform/settings"
	"github.com/pangolin-framework/pangolin/security/scope"
)

func TestAIWorkspaceModuleAndServiceEdgeCoverage(t *testing.T) {
	s := aiworkspace.DefaultSettings()
	if s.Clone() != s {
		t.Fatal("Clone mismatch")
	}
	for _, badCfg := range []mapReader{
		{"aiworkspace.enabled": "notbool"},
		{"aiworkspace.allow_insecure_loopback": "notbool"},
	} {
		if err := aiworkspace.BindSettings(badCfg, &s); err == nil {
			t.Fatal("expected bind error")
		}
	}
	_ = aiworkspace.BindSettings(nil, nil)
	m := aiworkspace.NewModule()
	ctxRun, cancel := context.WithCancel(context.Background())
	if err := app.Run(ctxRun, m, app.OnReady(cancel)); err != nil {
		t.Fatalf("app.Run aiworkspace module: %v", err)
	}

	clk := clock.NewFake(time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC))
	store := aiworkspace.NewMemoryStore()
	tpls := aiworkspace.NewTemplateRegistry()
	_ = tpls.Register(aiworkspace.Template{ID: "t1", Version: "1.0.0", DefaultModel: "m1"})
	if _, ok := tpls.Latest("missing"); ok {
		t.Fatal("expected missing latest")
	}
	if _, ok := tpls.Get("t1", "9.9.9"); ok {
		t.Fatal("expected missing version")
	}
	authz := fakeAuthz{allow: map[string]bool{
		aiworkspace.PermissionUse:               true,
		aiworkspace.PermissionManage:            true,
		aiworkspace.PermissionManageConnections: true,
	}}
	if _, err := aiworkspace.NewService(aiworkspace.ServiceConfig{}); err == nil {
		t.Fatal("expected invalid config error")
	}
	svc, err := aiworkspace.NewService(aiworkspace.ServiceConfig{
		Store: store, Templates: tpls, Catalog: buildTestCatalog(t), Authorizer: authz, Clock: clk,
	})
	if err != nil {
		t.Fatal(err)
	}
	org := scope.ScopeRef{TenantID: "t1", Kind: "org.organization", ID: "org-1"}
	ctx := bindCtx(org, "u1")

	if _, err := svc.CreateWorkspace(ctx, aiworkspace.CreateWorkspaceInput{ID: "ws1", TemplateID: "t1", Name: "WS1"}); err != nil {
		t.Fatal(err)
	}
	wsList, err := svc.ListWorkspaces(ctx)
	if err != nil || len(wsList) != 1 {
		t.Fatalf("ListWorkspaces: %d err=%v", len(wsList), err)
	}
	if _, err := svc.SetToolPolicy(ctx, aiworkspace.ToolPolicyRecord{WorkspaceID: "ws1", ToolName: "doc.read", Enabled: ptrBool(true)}, 0); err != nil {
		t.Fatal(err)
	}
	if err := svc.ClearToolPolicy(ctx, "ws1", "doc.read"); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.SetToolPolicy(ctx, aiworkspace.ToolPolicyRecord{Scope: scope.ScopeRef{TenantID: "other", Kind: "tenant", ID: "other"}, ToolName: "doc.read"}, 0); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("expected cross-scope ErrDenied, got %v", err)
	}
	// Missing authz.
	if _, err := svc.ListWorkspaces(context.Background()); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("expected ErrDenied without scope, got %v", err)
	}
	// Connection get + stdio valid + count.
	conn, err := svc.CreateMCPConnection(ctx, aiworkspace.MCPConnection{
		ID: "cs1", WorkspaceID: "ws1", Name: "Stdio", Transport: "stdio", Command: "/usr/bin/mcp", Args: []string{"--stdio"}, Enabled: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	gotConn, err := svc.GetMCPConnection(ctx, conn.ID)
	if err != nil || gotConn.ID != "cs1" {
		t.Fatalf("GetMCPConnection: %+v err=%v", gotConn, err)
	}
	cnt, err := store.CountActiveData(ctx, org)
	if err != nil || cnt != 2 {
		t.Fatalf("CountActiveData: %d err=%v", cnt, err)
	}
	if _, err := store.PutToolPolicy(ctx, aiworkspace.ToolPolicyRecord{Scope: org, ToolName: "x"}, 5); !errors.Is(err, aiworkspace.ErrNotFound) {
		t.Fatalf("expected ErrNotFound updating missing policy, got %v", err)
	}
	if err := store.DeleteMCPConnection(ctx, org, "missing"); !errors.Is(err, aiworkspace.ErrNotFound) {
		t.Fatalf("expected ErrNotFound deleting missing conn, got %v", err)
	}
	if _, err := store.UpdateMCPConnection(ctx, conn, 99); !errors.Is(err, aiworkspace.ErrConflict) {
		t.Fatalf("expected ErrConflict updating stale conn, got %v", err)
	}
	if err := aiworkspace.ValidateConnection(aiworkspace.MCPConnection{ID: "x", Name: "x", Owner: org, Transport: "ftp"}, false); err == nil {
		t.Fatal("expected unsupported transport error")
	}
	if err := aiworkspace.ValidateConnection(aiworkspace.MCPConnection{ID: "x", Name: "x", Owner: org, Transport: "http", EndpointURL: "http://127.0.0.1/mcp"}, true); err != nil {
		t.Fatalf("expected allowlisted loopback HTTP valid, got %v", err)
	}
	// Extra error & edge checks on Service, PolicyResolver, TemplateRegistry, and MemoryStore.
	if _, err := svc.CreateWorkspace(ctx, aiworkspace.CreateWorkspaceInput{ID: "bad", TemplateID: "missing", Name: "X"}); !errors.Is(err, aiworkspace.ErrTemplateNotFound) {
		t.Fatalf("expected ErrTemplateNotFound, got %v", err)
	}
	if _, err := svc.CreateWorkspace(ctx, aiworkspace.CreateWorkspaceInput{}); !errors.Is(err, aiworkspace.ErrInvalid) {
		t.Fatalf("expected ErrInvalid, got %v", err)
	}
	if _, err := svc.UpdateWorkspace(ctx, aiworkspace.UpdateWorkspaceInput{}); !errors.Is(err, aiworkspace.ErrInvalid) {
		t.Fatalf("expected ErrInvalid UpdateWorkspace, got %v", err)
	}
	if _, err := svc.SetToolPolicy(ctx, aiworkspace.ToolPolicyRecord{WorkspaceID: "missing", ToolName: "doc.read"}, 0); !errors.Is(err, aiworkspace.ErrNotFound) {
		t.Fatalf("expected ErrNotFound missing ws, got %v", err)
	}
	if _, err := svc.SetToolPolicy(ctx, aiworkspace.ToolPolicyRecord{}, 0); !errors.Is(err, aiworkspace.ErrInvalid) {
		t.Fatalf("expected ErrInvalid empty tool, got %v", err)
	}
	if _, err := svc.CreateMCPConnection(ctx, aiworkspace.MCPConnection{ID: "c-badws", WorkspaceID: "missing", Name: "X", Transport: "stdio", Command: "/bin/x"}); !errors.Is(err, aiworkspace.ErrNotFound) {
		t.Fatalf("expected ErrNotFound missing ws for conn, got %v", err)
	}
	if _, err := svc.UpdateMCPConnection(ctx, aiworkspace.MCPConnection{ID: "cs1", Name: "X", Transport: "http", EndpointURL: "http://example.com"}, 1); err == nil {
		t.Fatal("expected SSRF error")
	}
	if err := aiworkspace.ValidateConnection(aiworkspace.MCPConnection{ID: "x", Name: "x", Owner: org, Transport: "http", EndpointURL: "https://example.com", Command: "/bin/x"}, false); err == nil {
		t.Fatal("expected command rejected for http transport")
	}
	if err := aiworkspace.ValidateConnection(aiworkspace.MCPConnection{ID: "x", Name: "x", Owner: org, Transport: "stdio", EndpointURL: "https://example.com", Command: "/bin/x"}, false); err == nil {
		t.Fatal("expected endpoint rejected for stdio transport")
	}
	if err := aiworkspace.ValidateConnection(aiworkspace.MCPConnection{ID: "x", Name: "x", Owner: org, Transport: "stdio", Command: "/bin/x", Args: []string{"a\nb"}}, false); err == nil {
		t.Fatal("expected newline rejected in stdio arg")
	}
	if _, _, err := (&aiworkspace.PolicyResolver{}).ResolveBatch(ctx, org, "", []string{"x"}); !errors.Is(err, aiworkspace.ErrInvalid) {
		t.Fatal("expected ErrInvalid for nil Store")
	}
	res := &aiworkspace.PolicyResolver{Store: store, Templates: tpls, Ancestry: fakeAncestry{}}
	if _, _, err := res.ResolveBatch(ctx, scope.ScopeRef{TenantID: "other", Kind: "tenant", ID: "other"}, "", []string{"x"}); !errors.Is(err, scope.ErrDenied) {
		t.Fatal("expected cross-scope ErrDenied")
	}
	if _, _, err := res.ResolveBatch(ctx, org, "missing-ws", []string{"x"}); !errors.Is(err, aiworkspace.ErrNotFound) {
		t.Fatal("expected ErrNotFound missing ws")
	}
	resNilAnc := &aiworkspace.PolicyResolver{Store: store, Templates: tpls}
	if _, _, err := resNilAnc.ResolveBatch(ctx, org, "", []string{"x"}); !errors.Is(err, scope.ErrAuthorityUnavailable) {
		t.Fatal("expected ErrAuthorityUnavailable")
	}
	// Resolve with template AllowedTools restriction + wildcard rule + disabled MCP via unlocked setting.
	tpls2 := aiworkspace.NewTemplateRegistry()
	_ = tpls2.Register(aiworkspace.Template{ID: "lim", Version: "1.0.0", DefaultModel: "m1", AllowedTools: []string{"doc.read"}})
	st2 := aiworkspace.NewMemoryStore()
	_ = st2.CreateWorkspace(ctx, aiworkspace.Workspace{ID: "ws-lim", Owner: org, TemplateID: "lim", TemplateVersion: "1.0.0", Name: "Lim", Model: "m1", Enabled: true})
	_, _ = st2.PutToolPolicy(ctx, aiworkspace.ToolPolicyRecord{Scope: org, WorkspaceID: "ws-lim", ToolName: "*", Enabled: ptrBool(true), RequiresApproval: ptrBool(false)}, 0)
	resLim := &aiworkspace.PolicyResolver{Store: st2, Templates: tpls2, Catalog: buildTestCatalog(t), Ancestry: fakeAncestry{}}
	ovLim, _, err := resLim.ResolveBatch(ctx, org, "ws-lim", []string{"doc.read", "doc.draft"})
	if err != nil {
		t.Fatal(err)
	}
	if !*ovLim["doc.read"].Enabled || *ovLim["doc.draft"].Enabled {
		t.Fatalf("template AllowedTools must disable doc.draft: %+v", ovLim)
	}
	// Tenant-scoped chain & ValidateSecretRef edge cases.
	tenant := scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"}
	tCtx := bindCtx(tenant, "u1")
	if _, _, err := resLim.ResolveBatch(tCtx, tenant, "", []string{"doc.read"}); err != nil {
		t.Fatal(err)
	}
	if err := aiworkspace.ValidateSecretRef(""); err != nil {
		t.Fatal(err)
	}
	if err := aiworkspace.ValidateConnection(aiworkspace.MCPConnection{ID: "c", Name: "c", Owner: org, Transport: "http", EndpointURL: "https://ok.example.com", SecretRef: "env://MCP_KEY"}, false); err != nil {
		t.Fatal(err)
	}
	// Service.SetToolPolicy with locked AIEnabled=false, invalid ClearToolPolicy, missing connection delete, ResolveDescriptors unlocked defaults.
	if _, err := svc.SetToolPolicy(ctx, aiworkspace.ToolPolicyRecord{WorkspaceID: "ws1", ToolName: "doc.read", Enabled: ptrBool(true)}, 0); err != nil {
		t.Fatal(err)
	}
	if err := svc.ClearToolPolicy(ctx, "ws1", "missing"); !errors.Is(err, aiworkspace.ErrNotFound) {
		t.Fatalf("expected ErrNotFound ClearToolPolicy, got %v", err)
	}
	if err := svc.DeleteMCPConnection(ctx, "missing"); !errors.Is(err, aiworkspace.ErrNotFound) {
		t.Fatalf("expected ErrNotFound DeleteMCPConnection, got %v", err)
	}
	if _, err := svc.GetWorkspace(ctx, "missing"); !errors.Is(err, aiworkspace.ErrNotFound) {
		t.Fatalf("expected ErrNotFound GetWorkspace, got %v", err)
	}
	if _, err := svc.DisableWorkspace(ctx, "missing", 1); !errors.Is(err, aiworkspace.ErrNotFound) {
		t.Fatalf("expected ErrNotFound DisableWorkspace, got %v", err)
	}
	// Unsupported scope kind in buildScopeChain.
	otherCtx := bindCtx(scope.ScopeRef{TenantID: "t1", Kind: "custom.kind", ID: "x"}, "u1")
	if _, _, err := resLim.ResolveBatch(otherCtx, scope.ScopeRef{TenantID: "t1", Kind: "custom.kind", ID: "x"}, "", []string{"doc.read"}); !errors.Is(err, scope.ErrKindUnsupported) {
		t.Fatalf("expected ErrKindUnsupported, got %v", err)
	}
	// Validate invalid Template fields & ValidateConnection edge cases.
	if err := tpls2.Register(aiworkspace.Template{ID: "bad", Version: "1.0.0", DefaultModel: "m1", AllowedTools: []string{" "}}); err == nil {
		t.Fatal("expected empty AllowedTools entry rejected")
	}
	if err := aiworkspace.ValidateConnection(aiworkspace.MCPConnection{ID: "", Name: "x", Owner: org, Transport: "http", EndpointURL: "https://a.com"}, false); err == nil {
		t.Fatal("expected empty id rejected")
	}
	if err := aiworkspace.ValidateConnection(aiworkspace.MCPConnection{ID: "c", Name: "x", Owner: scope.ScopeRef{}, Transport: "http", EndpointURL: "https://a.com"}, false); err == nil {
		t.Fatal("expected invalid owner rejected")
	}
	if err := aiworkspace.ValidateConnection(aiworkspace.MCPConnection{ID: "c", Name: "x", Owner: org, Transport: "http", EndpointURL: "https://"}, false); err == nil {
		t.Fatal("expected empty host rejected")
	}
	// Nil TemplateRegistry receivers.
	var nilReg *aiworkspace.TemplateRegistry
	if err := nilReg.Register(aiworkspace.Template{ID: "x", Version: "1.0.0", DefaultModel: "m"}); err == nil {
		t.Fatal("expected nil registry error")
	}
	nilReg.Seal()
	if _, ok := nilReg.Get("x", "1.0.0"); ok {
		t.Fatal("expected false on nil Get")
	}
	if _, ok := nilReg.Latest("x"); ok {
		t.Fatal("expected false on nil Latest")
	}
	if nilReg.List() != nil {
		t.Fatal("expected nil List")
	}
	// Fail-closed Settings/Features errors & locked SettingAIEnabled=false on SetToolPolicy and ResolveBatch.
	lockedAI := fakeSettingsResolver{vals: map[string]string{
		aiworkspace.SettingAIEnabled:                 "false",
		aiworkspace.SettingMCPEnabled:                "false",
		aiworkspace.SettingDefaultAutoApproveLowRisk: "false",
	}, locked: map[string]bool{
		aiworkspace.SettingAIEnabled:  true,
		aiworkspace.SettingMCPEnabled: true,
	}}
	svcLocked, _ := aiworkspace.NewService(aiworkspace.ServiceConfig{
		Store: store, Templates: tpls, Catalog: buildTestCatalog(t), Authorizer: authz, Settings: lockedAI, Clock: clk,
	})
	if _, err := svcLocked.SetToolPolicy(ctx, aiworkspace.ToolPolicyRecord{WorkspaceID: "ws1", ToolName: "doc.read", Enabled: ptrBool(true)}, 0); !errors.Is(err, aiworkspace.ErrPolicyLocked) {
		t.Fatalf("expected ErrPolicyLocked on AIEnabled=false, got %v", err)
	}
	resLocked := &aiworkspace.PolicyResolver{Store: store, Templates: tpls, Catalog: buildTestCatalog(t), Settings: lockedAI, Ancestry: fakeAncestry{}}
	if ov, _, err := resLocked.ResolveBatch(ctx, org, "ws1", []string{"doc.read"}); err != nil || *ov["doc.read"].Enabled {
		t.Fatalf("expected AI locked disabled, got %+v err=%v", ov, err)
	}
	unlockedMCP := fakeSettingsResolver{vals: map[string]string{
		aiworkspace.SettingAIEnabled:                 "true",
		aiworkspace.SettingMCPEnabled:                "false",
		aiworkspace.SettingDefaultAutoApproveLowRisk: "true",
	}}
	resUnlocked := &aiworkspace.PolicyResolver{Store: store, Templates: tpls, Catalog: buildTestCatalog(t), Settings: unlockedMCP, Ancestry: fakeAncestry{}}
	if _, _, err := resUnlocked.ResolveDescriptors(ctx, org, "ws1", []aitools.ToolDescriptor{{Name: "ext.x", Kind: aitools.KindQuery, Origin: aitools.OriginExternal}}); err != nil {
		t.Fatalf("ResolveDescriptors unlocked failed: %v", err)
	}
	errSet := fakeSettingsResolver{err: errors.New("settings down")}
	if _, _, err := (&aiworkspace.PolicyResolver{Store: store, Settings: errSet, Ancestry: fakeAncestry{}}).ResolveBatch(ctx, org, "", []string{"doc.read"}); err == nil {
		t.Fatal("expected settings error fail-closed")
	}
	errFeat := fakeFeatureEval{err: errors.New("features down")}
	if _, _, err := (&aiworkspace.PolicyResolver{Store: store, Features: errFeat, Ancestry: fakeAncestry{}}).ResolveBatch(ctx, org, "", []string{"doc.read"}); err == nil {
		t.Fatal("expected features error fail-closed")
	}
}

type fakeSettingsResolver struct {
	vals   map[string]string
	locked map[string]bool
	err    error
}

func (f fakeSettingsResolver) Resolve(_ context.Context, key string) (settings.Result, error) {
	if f.err != nil {
		return settings.Result{}, f.err
	}
	raw := f.vals[key]
	if raw == "" {
		raw = "true"
	}
	return settings.Result{Value: json.RawMessage(raw), Version: 1}, nil
}
func (f fakeSettingsResolver) IsLocked(key string) bool { return f.locked[key] }

type fakeFeatureEval struct{ err error }

func (f fakeFeatureEval) Evaluate(context.Context, string) (features.Value, error) {
	return features.Value{}, f.err
}
