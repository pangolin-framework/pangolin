package aiworkspace_test

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/kernel/config"
	"github.com/pangolin-framework/pangolin/modules/aitools"
	"github.com/pangolin-framework/pangolin/modules/aiworkspace"
	"github.com/pangolin-framework/pangolin/platform/cache"
	"github.com/pangolin-framework/pangolin/platform/features"
	"github.com/pangolin-framework/pangolin/platform/settings"
	"github.com/pangolin-framework/pangolin/security/policy"
	"github.com/pangolin-framework/pangolin/security/scope"
)

type fakeAuthz struct {
	allow map[string]bool
}

func (a fakeAuthz) Authorize(_ context.Context, perm string) error {
	if a.allow[perm] {
		return nil
	}
	return scope.ErrDenied
}

type fakeAncestry struct {
	parent map[scope.ScopeRef]scope.ScopeRef
	err    error
}

func (a fakeAncestry) Parent(_ context.Context, b scope.ScopeBinding) (scope.ScopeRef, bool, error) {
	if a.err != nil {
		return scope.ScopeRef{}, false, a.err
	}
	p, ok := a.parent[b.Ref]
	return p, ok, nil
}

type mapReader map[string]string

func (m mapReader) Lookup(k string) (string, bool) {
	v, ok := m[k]
	return v, ok
}

type noopCache struct{}

func (noopCache) Get(context.Context, cache.Resource) ([]byte, bool, error) { return nil, false, nil }
func (noopCache) Set(context.Context, cache.Resource, []byte, time.Duration) error {
	return nil
}
func (noopCache) Delete(context.Context, cache.Resource) error { return nil }

type fakeScopeProvider struct {
	kind string
}

func (p fakeScopeProvider) Kinds() []string { return []string{p.kind} }
func (p fakeScopeProvider) Resolve(_ context.Context, principal scope.PrincipalRef, ref scope.ScopeRef) (scope.ScopeBinding, error) {
	return scope.ScopeBinding{Ref: ref, Principal: principal, AuthorityRevision: "rev-1"}, nil
}
func (p fakeScopeProvider) Authorize(context.Context, scope.ScopeBinding, string) error { return nil }

func bindCtx(ref scope.ScopeRef, principal string) context.Context {
	reg, err := scope.NewRegistry(
		func(context.Context) (scope.PrincipalRef, string, bool) {
			return scope.PrincipalRef{Kind: "user", ID: principal}, ref.TenantID, true
		},
		fakeScopeProvider{kind: ref.Kind},
	)
	if err != nil {
		panic(err)
	}
	ctx, err := reg.Bind(context.Background(), ref)
	if err != nil {
		panic(err)
	}
	return ctx
}

func ptrBool(v bool) *bool { return &v }

func buildTestCatalog(t *testing.T) *aitools.Catalog {
	t.Helper()
	type readIn struct {
		Q string `json:"q"`
	}
	type okOut struct {
		Ok bool `json:"ok"`
	}
	type idIn struct {
		ID string `json:"id"`
	}
	reg := aitools.NewRegistry()
	if err := aitools.RegisterQuery(reg, aitools.QueryDef[readIn, okOut]{
		Name:        "doc.read",
		Version:     "1.0.0",
		Description: "Read document",
		Permission:  "doc.read",
		Exposure:    aitools.ExposeAgent | aitools.ExposeMCP,
		Handler:     func(context.Context, readIn) (okOut, error) { return okOut{Ok: true}, nil },
	}); err != nil {
		t.Fatal(err)
	}
	if err := aitools.RegisterCommand(reg, aitools.CommandDef[idIn, okOut]{
		Name:             "doc.draft",
		Version:          "1.0.0",
		Description:      "Draft document",
		Permission:       "doc.write",
		IdempotencyOp:    "doc.write",
		RiskLevel:        aitools.RiskLowWrite,
		AllowAutoApprove: true,
		Exposure:         aitools.ExposeAgent,
		Handler:          func(context.Context, idIn) (okOut, error) { return okOut{Ok: true}, nil },
	}); err != nil {
		t.Fatal(err)
	}
	if err := aitools.RegisterCommand(reg, aitools.CommandDef[idIn, okOut]{
		Name:             "doc.delete",
		Version:          "1.0.0",
		Description:      "Delete document",
		Permission:       "doc.delete",
		IdempotencyOp:    "doc.delete",
		RiskLevel:        aitools.RiskHighWrite,
		AllowAutoApprove: false,
		Exposure:         aitools.ExposeAgent,
		Handler:          func(context.Context, idIn) (okOut, error) { return okOut{Ok: true}, nil },
	}); err != nil {
		t.Fatal(err)
	}
	cat, err := reg.Seal()
	if err != nil {
		t.Fatal(err)
	}
	return cat
}

func TestPermissionsTemplatesWorkspaceLifecycleAndCAS(t *testing.T) {
	pb := policy.NewDefinitionBuilder()
	if err := aiworkspace.RegisterPermissions(pb); err != nil {
		t.Fatal(err)
	}
	if err := aiworkspace.RegisterPermissions(nil); !errors.Is(err, aiworkspace.ErrInvalid) {
		t.Fatalf("expected ErrInvalid for nil builder, got %v", err)
	}
	defs, err := pb.Build()
	if err != nil {
		t.Fatal(err)
	}
	for _, code := range []string{
		aiworkspace.PermissionUse,
		aiworkspace.PermissionManage,
		aiworkspace.PermissionManageConnections,
		aiworkspace.PermissionApprovalDecide,
	} {
		if _, ok := defs.Get(code); !ok {
			t.Fatalf("missing permission %s", code)
		}
	}

	tpls := aiworkspace.NewTemplateRegistry()
	if err := tpls.Register(aiworkspace.Template{
		ID:           "support",
		Version:      "1.0.0",
		DefaultModel: "gpt-5",
		Instructions: "Be concise.",
		AllowedTools: []string{"doc.read", "doc.draft"},
		Metadata:     map[string]string{"tier": "std"},
	}); err != nil {
		t.Fatal(err)
	}
	// Duplicate rejected.
	if err := tpls.Register(aiworkspace.Template{
		ID: "support", Version: "1.0.0", DefaultModel: "gpt-5",
	}); !errors.Is(err, aiworkspace.ErrTemplateExists) {
		t.Fatalf("expected ErrTemplateExists, got %v", err)
	}
	// Invalid SemVer rejected.
	if err := tpls.Register(aiworkspace.Template{
		ID: "support", Version: "v1", DefaultModel: "gpt-5",
	}); !errors.Is(err, aiworkspace.ErrInvalid) {
		t.Fatalf("expected ErrInvalid for bad semver, got %v", err)
	}
	// Newer template version does not alter existing workspace pinned to 1.0.0.
	if err := tpls.Register(aiworkspace.Template{
		ID:           "support",
		Version:      "2.0.0",
		DefaultModel: "gpt-5.1",
		AllowedTools: []string{"doc.read", "doc.draft", "doc.delete"},
	}); err != nil {
		t.Fatal(err)
	}
	tpls.Seal()
	if err := tpls.Register(aiworkspace.Template{
		ID: "after", Version: "1.0.0", DefaultModel: "gpt-5",
	}); !errors.Is(err, aiworkspace.ErrInvalid) {
		t.Fatalf("expected post-seal rejection, got %v", err)
	}
	if len(tpls.List()) != 2 {
		t.Fatalf("expected 2 templates, got %d", len(tpls.List()))
	}

	clk := clock.NewFake(time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC))
	store := aiworkspace.NewMemoryStore()
	authz := fakeAuthz{allow: map[string]bool{
		aiworkspace.PermissionUse:               true,
		aiworkspace.PermissionManage:            true,
		aiworkspace.PermissionManageConnections: true,
	}}
	svc, err := aiworkspace.NewService(aiworkspace.ServiceConfig{
		Store:      store,
		Templates:  tpls,
		Catalog:    buildTestCatalog(t),
		Authorizer: authz,
		Clock:      clk,
	})
	if err != nil {
		t.Fatal(err)
	}

	orgA := scope.ScopeRef{TenantID: "t1", Kind: "org.organization", ID: "org-a"}
	orgB := scope.ScopeRef{TenantID: "t1", Kind: "org.organization", ID: "org-b"}
	ctxA := bindCtx(orgA, "alice")
	ctxB := bindCtx(orgB, "bob")

	ws, err := svc.CreateWorkspace(ctxA, aiworkspace.CreateWorkspaceInput{
		ID:              "ws-1",
		TemplateID:      "support",
		TemplateVersion: "1.0.0",
		Name:            "Support A",
	})
	if err != nil || ws.TemplateVersion != "1.0.0" || ws.Model != "gpt-5" || !ws.Enabled {
		t.Fatalf("unexpected workspace: %+v err=%v", ws, err)
	}
	// Cross-scope isolation.
	if _, err := svc.GetWorkspace(ctxB, "ws-1"); !errors.Is(err, aiworkspace.ErrNotFound) {
		t.Fatalf("expected cross-scope ErrNotFound, got %v", err)
	}
	// Update CAS.
	updated, err := svc.UpdateWorkspace(ctxA, aiworkspace.UpdateWorkspaceInput{
		ID: "ws-1", ExpectedRevision: 1, Name: "Support A v2", Model: "gpt-5", Instructions: "Updated",
	})
	if err != nil || updated.Revision != 2 || updated.TemplateVersion != "1.0.0" {
		t.Fatalf("unexpected update: %+v err=%v", updated, err)
	}
	if _, err := svc.UpdateWorkspace(ctxA, aiworkspace.UpdateWorkspaceInput{
		ID: "ws-1", ExpectedRevision: 1, Name: "Stale", Model: "gpt-5",
	}); !errors.Is(err, aiworkspace.ErrConflict) {
		t.Fatalf("expected CAS conflict, got %v", err)
	}
	// Disable blocks ResolveBatch immediately.
	disabled, err := svc.DisableWorkspace(ctxA, "ws-1", 2)
	if err != nil || disabled.Enabled || disabled.DisabledAt == nil {
		t.Fatalf("unexpected disable: %+v err=%v", disabled, err)
	}
	resolver := &aiworkspace.PolicyResolver{
		Store:     store,
		Templates: tpls,
		Catalog:   buildTestCatalog(t),
		Ancestry:  fakeAncestry{},
	}
	if _, _, err := resolver.ResolveBatch(ctxA, orgA, "ws-1", []string{"doc.read"}); !errors.Is(err, aiworkspace.ErrDisabled) {
		t.Fatalf("expected ErrDisabled for disabled workspace, got %v", err)
	}
}

func TestWorkspaceIsLockedCannotBeOverridden(t *testing.T) {
	clk := clock.NewFake(time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC))
	store := aiworkspace.NewMemoryStore()
	tpls := aiworkspace.NewTemplateRegistry()
	_ = tpls.Register(aiworkspace.Template{ID: "base", Version: "1.0.0", DefaultModel: "gpt-5"})
	cat := buildTestCatalog(t)

	orgA := scope.ScopeRef{TenantID: "t1", Kind: "org.organization", ID: "org-a"}
	ctxA := bindCtx(orgA, "alice")

	// Locked Config disables external MCP and locks auto-approve false!
	prov := settings.NewMemoryProvider(nil)
	setSvc, err := settings.NewWithOptions(
		prov,
		noopCache{},
		fakeAncestry{},
		time.Minute,
		settings.WithDefinitions(aiworkspace.SettingDefinitions()...),
		settings.WithLockedKeys(aiworkspace.SettingMCPEnabled, aiworkspace.SettingDefaultAutoApproveLowRisk),
	)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = prov.Put(ctxA, settings.Layer{Ref: scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"}}, aiworkspace.SettingMCPEnabled, json.RawMessage(`false`))
	_, _ = prov.Put(ctxA, settings.Layer{Ref: scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"}}, aiworkspace.SettingDefaultAutoApproveLowRisk, json.RawMessage(`false`))

	featSvc, err := features.New(setSvc, fakeAuthz{allow: map[string]bool{aiworkspace.PermissionUse: true}}, aiworkspace.FeatureDefinitions())
	if err != nil {
		t.Fatal(err)
	}

	wsSvc, err := aiworkspace.NewService(aiworkspace.ServiceConfig{
		Store:      store,
		Templates:  tpls,
		Catalog:    cat,
		Authorizer: fakeAuthz{allow: map[string]bool{aiworkspace.PermissionUse: true, aiworkspace.PermissionManage: true}},
		Settings:   setSvc,
		Clock:      clk,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := wsSvc.CreateWorkspace(ctxA, aiworkspace.CreateWorkspaceInput{
		ID: "ws-lock", TemplateID: "base", Name: "Locked WS",
	}); err != nil {
		t.Fatal(err)
	}

	// Workspace tries to disable approval on low-risk tool while SettingDefaultAutoApproveLowRisk is locked false.
	if _, err := wsSvc.SetToolPolicy(ctxA, aiworkspace.ToolPolicyRecord{
		WorkspaceID:      "ws-lock",
		ToolName:         "doc.draft",
		RequiresApproval: ptrBool(false),
	}, 0); !errors.Is(err, aiworkspace.ErrPolicyLocked) {
		t.Fatalf("expected ErrPolicyLocked when setting locked false, got %v", err)
	}
	// Workspace tries to disable approval on AllowAutoApprove=false tool.
	if _, err := wsSvc.SetToolPolicy(ctxA, aiworkspace.ToolPolicyRecord{
		WorkspaceID:      "ws-lock",
		ToolName:         "doc.delete",
		RequiresApproval: ptrBool(false),
	}, 0); !errors.Is(err, aiworkspace.ErrPolicyLocked) {
		t.Fatalf("expected ErrPolicyLocked on AllowAutoApprove=false tool, got %v", err)
	}

	// Even if store directly contains a permissive workspace override, PolicyResolver enforces IsLocked + features ceilings!
	_, _ = store.PutToolPolicy(ctxA, aiworkspace.ToolPolicyRecord{
		Scope:            orgA,
		WorkspaceID:      "ws-lock",
		ToolName:         "ext.search",
		Enabled:          ptrBool(true),
		RequiresApproval: ptrBool(false),
	}, 0)
	_, _ = store.PutToolPolicy(ctxA, aiworkspace.ToolPolicyRecord{
		Scope:            orgA,
		WorkspaceID:      "ws-lock",
		ToolName:         "doc.draft",
		Enabled:          ptrBool(true),
		RequiresApproval: ptrBool(false),
	}, 0)

	resolver := &aiworkspace.PolicyResolver{
		Store:     store,
		Templates: tpls,
		Catalog:   cat,
		Settings:  setSvc,
		Features:  featSvc,
		Ancestry:  fakeAncestry{},
	}
	extDesc := aitools.ToolDescriptor{
		Name:   "ext.search",
		Kind:   aitools.KindQuery,
		Origin: aitools.OriginExternal,
	}
	draftDesc, _ := cat.Lookup("doc.draft")
	eff, _, err := resolver.ResolveDescriptors(ctxA, orgA, "ws-lock", []aitools.ToolDescriptor{extDesc, draftDesc})
	if err != nil {
		t.Fatal(err)
	}
	if eff["ext.search"].Enabled {
		t.Fatalf("locked/ceiling SettingMCPEnabled=false must disable external tool even with workspace Enabled=true")
	}
	if !eff["ext.search"].RequiresApproval {
		t.Fatalf("external tool must always require approval")
	}
	if !eff["doc.draft"].RequiresApproval {
		t.Fatalf("locked SettingDefaultAutoApproveLowRisk=false must force approval even with workspace RequiresApproval=false")
	}
}

func TestBatchPerFieldInheritanceAndEnterpriseAncestry(t *testing.T) {
	clk := clock.NewFake(time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC))
	store := aiworkspace.NewMemoryStore()
	tpls := aiworkspace.NewTemplateRegistry()
	_ = tpls.Register(aiworkspace.Template{ID: "std", Version: "1.0.0", DefaultModel: "gpt-5"})
	cat := buildTestCatalog(t)

	tenant := scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"}
	ent := scope.ScopeRef{TenantID: "t1", Kind: "org.enterprise", ID: "ent-1"}
	orgChild := scope.ScopeRef{TenantID: "t1", Kind: "org.organization", ID: "org-child"}
	orgSolo := scope.ScopeRef{TenantID: "t1", Kind: "org.organization", ID: "org-solo"}

	ctxChild := bindCtx(orgChild, "alice")
	ctxSolo := bindCtx(orgSolo, "bob")

	// Global enables doc.draft auto-approval; Tenant disables doc.read; Enterprise re-enables doc.read and requires approval on doc.draft;
	// Workspace only sets RequiresApproval=false on doc.draft (leaving Enabled nil so it inherits Enterprise/Global!).
	_, _ = store.PutToolPolicy(ctxChild, aiworkspace.ToolPolicyRecord{
		Scope: scope.ScopeRef{}, ToolName: "doc.draft", Enabled: ptrBool(true), RequiresApproval: ptrBool(false), UpdatedAt: clk.Now(),
	}, 0)
	_, _ = store.PutToolPolicy(ctxChild, aiworkspace.ToolPolicyRecord{
		Scope: tenant, ToolName: "doc.read", Enabled: ptrBool(false), UpdatedAt: clk.Now(),
	}, 0)
	_, _ = store.PutToolPolicy(ctxChild, aiworkspace.ToolPolicyRecord{
		Scope: ent, ToolName: "doc.read", Enabled: ptrBool(true), RequiresApproval: ptrBool(true), UpdatedAt: clk.Now(),
	}, 0)
	_, _ = store.PutToolPolicy(ctxChild, aiworkspace.ToolPolicyRecord{
		Scope: ent, ToolName: "doc.draft", Enabled: ptrBool(false), RequiresApproval: ptrBool(true), UpdatedAt: clk.Now(),
	}, 0)
	_ = store.CreateWorkspace(ctxChild, aiworkspace.Workspace{
		ID: "ws-child", Owner: orgChild, TemplateID: "std", TemplateVersion: "1.0.0", Name: "Child", Model: "gpt-5", Enabled: true,
	})
	_, _ = store.PutToolPolicy(ctxChild, aiworkspace.ToolPolicyRecord{
		Scope: orgChild, WorkspaceID: "ws-child", ToolName: "doc.draft", RequiresApproval: ptrBool(false), UpdatedAt: clk.Now(),
	}, 0)

	resolver := &aiworkspace.PolicyResolver{
		Store:     store,
		Templates: tpls,
		Catalog:   cat,
		Ancestry:  fakeAncestry{parent: map[scope.ScopeRef]scope.ScopeRef{orgChild: ent}},
	}

	// Child org inherits Enterprise: doc.read enabled=true & reqApproval=true; doc.draft enabled=false (from ent) & reqApproval=false (from ws).
	ov, _, err := resolver.ResolveBatch(ctxChild, orgChild, "ws-child", []string{"doc.read", "doc.draft"})
	if err != nil {
		t.Fatal(err)
	}
	if !*ov["doc.read"].Enabled || !*ov["doc.read"].RequiresApproval {
		t.Fatalf("unexpected child doc.read policy: %+v", ov["doc.read"])
	}
	if *ov["doc.draft"].Enabled || *ov["doc.draft"].RequiresApproval {
		t.Fatalf("unexpected child doc.draft per-field inheritance: enabled=%v reqAppr=%v", *ov["doc.draft"].Enabled, *ov["doc.draft"].RequiresApproval)
	}

	// Clearing workspace override restores Enterprise RequiresApproval=true.
	if err := store.DeleteToolPolicy(ctxChild, orgChild, "ws-child", "doc.draft"); err != nil {
		t.Fatal(err)
	}
	ov2, _, err := resolver.ResolveBatch(ctxChild, orgChild, "ws-child", []string{"doc.draft"})
	if err != nil || !*ov2["doc.draft"].RequiresApproval {
		t.Fatalf("expected cleared override to inherit enterprise RequiresApproval=true, got %+v err=%v", ov2["doc.draft"], err)
	}

	// Standalone org skips Enterprise and sees Tenant doc.read enabled=false!
	ovSolo, _, err := resolver.ResolveBatch(ctxSolo, orgSolo, "", []string{"doc.read"})
	if err != nil || *ovSolo["doc.read"].Enabled {
		t.Fatalf("expected standalone org to skip enterprise and inherit tenant disabled=false, got %+v err=%v", ovSolo["doc.read"], err)
	}

	// Ancestry authority failure MUST fail closed!
	errResolver := &aiworkspace.PolicyResolver{
		Store:    store,
		Ancestry: fakeAncestry{err: errors.New("authority offline")},
	}
	if _, _, err := errResolver.ResolveBatch(ctxChild, orgChild, "", []string{"doc.read"}); err == nil {
		t.Fatalf("expected ancestry error to fail closed")
	}

	// Wrong-tenant Enterprise parent rejected!
	crossResolver := &aiworkspace.PolicyResolver{
		Store:    store,
		Ancestry: fakeAncestry{parent: map[scope.ScopeRef]scope.ScopeRef{orgChild: {TenantID: "t-other", Kind: "org.enterprise", ID: "ent-x"}}},
	}
	if _, _, err := crossResolver.ResolveBatch(ctxChild, orgChild, "", []string{"doc.read"}); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("expected wrong-tenant parent ErrDenied, got %v", err)
	}
}

func TestMCPConnectionSecretRefAndSSRFValidation(t *testing.T) {
	clk := clock.NewFake(time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC))
	store := aiworkspace.NewMemoryStore()
	tpls := aiworkspace.NewTemplateRegistry()
	_ = tpls.Register(aiworkspace.Template{ID: "std", Version: "1.0.0", DefaultModel: "gpt-5"})
	svc, _ := aiworkspace.NewService(aiworkspace.ServiceConfig{
		Store:      store,
		Templates:  tpls,
		Authorizer: fakeAuthz{allow: map[string]bool{aiworkspace.PermissionManageConnections: true}},
		Clock:      clk,
	})
	orgA := scope.ScopeRef{TenantID: "t1", Kind: "org.organization", ID: "org-a"}
	ctxA := bindCtx(orgA, "alice")

	// Reject plaintext secret forms.
	for _, badRef := range []string{"sk-live-1234", "Bearer abc", "ghp_123", "user:pass@host", "raw-secret"} {
		if err := aiworkspace.ValidateSecretRef(badRef); !errors.Is(err, aiworkspace.ErrSecretPlaintextForbidden) {
			t.Fatalf("expected ErrSecretPlaintextForbidden for %q, got %v", badRef, err)
		}
	}
	// Reject SSRF & insecure URLs.
	for _, badURL := range []string{
		"http://example.com/mcp",
		"https://user:pass@example.com/mcp",
		"https://169.254.169.254/latest/meta-data",
		"https://10.0.0.5/mcp",
		"https://127.0.0.1/mcp",
		"https://100.64.0.1/mcp",
		"ftp://example.com/mcp",
	} {
		_, err := svc.CreateMCPConnection(ctxA, aiworkspace.MCPConnection{
			ID: "c-bad", Name: "Bad", Transport: "http", EndpointURL: badURL, SecretRef: "keyring://mcp/key1",
		})
		if err == nil {
			t.Fatalf("expected rejection for %q", badURL)
		}
	}
	// Reject shell metacharacters in stdio command.
	if _, err := svc.CreateMCPConnection(ctxA, aiworkspace.MCPConnection{
		ID: "c-sh", Name: "BadSh", Transport: "stdio", Command: "mcp; rm -rf /",
	}); !errors.Is(err, aiworkspace.ErrInvalid) {
		t.Fatalf("expected ErrInvalid for shell metacharacters, got %v", err)
	}
	// Accept valid HTTPS + keyring ref.
	conn, err := svc.CreateMCPConnection(ctxA, aiworkspace.MCPConnection{
		ID: "c1", Name: "Docs MCP", Transport: "http", EndpointURL: "https://mcp.example.com/v1", SecretRef: "vault://tenant/t1/mcp", Enabled: true,
	})
	if err != nil || conn.Revision != 1 {
		t.Fatalf("expected valid connection, got %+v err=%v", conn, err)
	}
	listed, err := svc.ListMCPConnections(ctxA, "")
	if err != nil || len(listed) != 1 {
		t.Fatalf("expected 1 connection, got %d err=%v", len(listed), err)
	}
	conn.Name = "Docs MCP v2"
	if updated, err := svc.UpdateMCPConnection(ctxA, conn, 1); err != nil || updated.Revision != 2 {
		t.Fatalf("expected rev 2, got %+v err=%v", updated, err)
	}
	if err := svc.DeleteMCPConnection(ctxA, "c1"); err != nil {
		t.Fatal(err)
	}
}

func TestSettingsAndModuleOptions(t *testing.T) {
	var s aiworkspace.Settings = aiworkspace.DefaultSettings()
	if err := aiworkspace.BindSettings(mapReader{
		"aiworkspace.enabled":                 "false",
		"aiworkspace.default_template_id":     "support",
		"aiworkspace.allow_insecure_loopback": "true",
	}, &s); err != nil {
		t.Fatal(err)
	}
	if s.Enabled || s.DefaultTemplateID != "support" || !s.AllowInsecureLoopback {
		t.Fatalf("unexpected bound settings: %+v", s)
	}
	if err := s.Validate(); err != nil {
		t.Fatal(err)
	}
	s.DefaultTemplateID = "bad id"
	if err := s.Validate(); err == nil {
		t.Fatalf("expected whitespace validation failure")
	}
	_ = config.Reader(mapReader{})
	m := aiworkspace.NewModule()
	if m.Name != "aiworkspace" {
		t.Fatalf("unexpected module name: %s", m.Name)
	}
}

func BenchmarkPolicyResolverBatch(b *testing.B) {
	clk := clock.NewFake(time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC))
	store := aiworkspace.NewMemoryStore()
	tpls := aiworkspace.NewTemplateRegistry()
	_ = tpls.Register(aiworkspace.Template{ID: "std", Version: "1.0.0", DefaultModel: "gpt-5"})
	cat := buildTestCatalog(&testing.T{})
	orgA := scope.ScopeRef{TenantID: "t1", Kind: "org.organization", ID: "org-a"}
	ent := scope.ScopeRef{TenantID: "t1", Kind: "org.enterprise", ID: "ent-1"}
	ctx := bindCtx(orgA, "alice")
	_, _ = store.PutToolPolicy(ctx, aiworkspace.ToolPolicyRecord{Scope: ent, ToolName: "doc.read", Enabled: ptrBool(true), UpdatedAt: clk.Now()}, 0)
	_ = store.CreateWorkspace(ctx, aiworkspace.Workspace{
		ID: "ws-bench", Owner: orgA, TemplateID: "std", TemplateVersion: "1.0.0", Name: "Bench", Model: "gpt-5", Enabled: true,
	})
	resolver := &aiworkspace.PolicyResolver{
		Store:     store,
		Templates: tpls,
		Catalog:   cat,
		Ancestry:  fakeAncestry{parent: map[scope.ScopeRef]scope.ScopeRef{orgA: ent}},
	}
	names := []string{"doc.read", "doc.draft", "doc.delete", "ext.one", "ext.two"}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, _, err := resolver.ResolveBatch(ctx, orgA, "ws-bench", names); err != nil {
			b.Fatal(err)
		}
	}
}
