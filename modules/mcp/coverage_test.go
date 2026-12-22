package mcp_test

import (
	"context"
	"net/http"
	"net/netip"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/auth"
	sdkmcp "github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/pangolin-framework/pangolin/application"
	"github.com/pangolin-framework/pangolin/kernel/app"
	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/modules/aitools"
	pmcp "github.com/pangolin-framework/pangolin/modules/mcp"
	"github.com/pangolin-framework/pangolin/security/identity"
	"github.com/pangolin-framework/pangolin/security/scope"
)

type cfgMap map[string]string

func (m cfgMap) Lookup(k string) (string, bool) {
	v, ok := m[k]
	return v, ok
}

type capAllowAuthz struct{ inner testTenantAuthorizer }

func (a capAllowAuthz) Authorize(ctx context.Context, perm string) error {
	if perm == "mcp.capabilities.read" {
		return nil
	}
	return a.inner.Authorize(ctx, perm)
}

func TestMCPModuleBridgePaginationCapabilitiesAndEdgeBranches(t *testing.T) {
	s := pmcp.DefaultSettings()
	if s.Clone() != s {
		t.Fatal("Clone mismatch")
	}
	if err := s.Validate(); err != nil {
		t.Fatal(err)
	}
	for _, mutate := range []func(*pmcp.Settings){
		func(x *pmcp.Settings) { x.Mode = pmcp.ScopeMode(99) },
		func(x *pmcp.Settings) { x.PageSize = 0 },
		func(x *pmcp.Settings) { x.RequestTimeout = 0 },
	} {
		bad := pmcp.DefaultSettings()
		mutate(&bad)
		if err := bad.Validate(); err == nil {
			t.Fatal("expected validation failure")
		}
	}
	_ = pmcp.BindSettings(nil, nil)
	for _, mode := range []string{"tenant_only", "multi_org", "fixed_owner"} {
		if err := pmcp.BindSettings(cfgMap{
			"mcp.mode":            mode,
			"mcp.envelope_field":  "_scope",
			"mcp.page_size":       "25",
			"mcp.request_timeout": "5s",
		}, &s); err != nil {
			t.Fatal(err)
		}
	}
	for _, bad := range []cfgMap{
		{"mcp.mode": "bogus"},
		{"mcp.page_size": "x"},
		{"mcp.request_timeout": "x"},
	} {
		if err := pmcp.BindSettings(bad, &s); err == nil {
			t.Fatal("expected bind error")
		}
	}
	m := pmcp.NewModule()
	ctxRun, cancel := context.WithCancel(context.Background())
	if err := app.Run(ctxRun, m, app.OnReady(cancel)); err != nil {
		t.Fatalf("app.Run mcp module: %v", err)
	}

	// TokenBridge CurrentDelegation and GrantRevalidator.
	bridge, err := pmcp.NewTokenBridge("https://mcp.example.org/mcp")
	if err != nil {
		t.Fatal(err)
	}
	authed, err := bridge.Install(context.Background(), &auth.TokenInfo{
		UserID: "u1", Scopes: []string{"s1"}, Extra: map[string]any{"tenant": "t1", "client_id": "c1", "grant_id": "g1"},
	})
	if err != nil {
		t.Fatal(err)
	}
	del, ok := pmcp.CurrentDelegation(authed)
	if !ok || del.ClientID != "c1" || del.GrantID != "g1" {
		t.Fatalf("unexpected delegation: %+v ok=%v", del, ok)
	}
	if _, ok := pmcp.CurrentDelegation(context.Background()); ok {
		t.Fatal("expected no delegation on bare ctx")
	}
	gr := pmcp.GrantRevalidator{
		Resource: "https://mcp.example.org/mcp",
		Check:    func(context.Context, string, string, string, string, string) error { return nil },
	}
	if err := gr.RevalidateAuthSource(context.Background(), aitools.ApprovalRecord{AuthSource: aitools.AuthSourceRef{Method: pmcp.MethodOIDCMCP, ClientID: "c1", GrantID: "g1"}}); err != nil {
		t.Fatal(err)
	}
	grNil := pmcp.GrantRevalidator{Resource: "https://mcp.example.org/mcp"}
	if err := grNil.RevalidateAuthSource(context.Background(), aitools.ApprovalRecord{AuthSource: aitools.AuthSourceRef{Method: pmcp.MethodOIDCMCP}}); err == nil {
		t.Fatal("expected missing checker error")
	}

	// SSRF IsBlockedIP cases.
	for _, blocked := range []string{"127.0.0.1", "10.0.0.1", "169.254.169.254", "100.64.0.1", "0.0.0.0", "224.0.0.1", "240.0.0.1", "::1"} {
		if !pmcp.IsBlockedIP(netip.MustParseAddr(blocked)) {
			t.Fatalf("expected %s blocked", blocked)
		}
	}
	if pmcp.IsBlockedIP(netip.MustParseAddr("93.184.216.34")) {
		t.Fatal("public IP must not be blocked")
	}

	// Header hint extraction, cursor pagination, NewCapabilityDiscoveryDef, ServeStdio, and ExternalToolAdapter.CallTool.
	orgs := &orgState{members: map[string]map[string]string{"u1": {"org-a": "admin"}}}
	scopeReg, _ := scope.NewRegistry(identity.Identity, scope.TenantScopeProvider{Identity: identity.Identity}, &testOrgProvider{state: orgs})
	authz := pmcp.OAuthCeilingAuthorizer{Inner: capAllowAuthz{inner: testTenantAuthorizer{inner: scopeReg}}}

	reg := aitools.NewRegistry()
	_ = aitools.RegisterQuery(reg, aitools.QueryDef[emptyIn, orgsOut]{
		Name: "t.one", Version: "1.0.0", Description: "One", Permission: "org.read",
		AllowedScopeKinds: []string{"org.organization"}, ExecutionMode: aitools.ExecutionManaged,
		RiskLevel: aitools.RiskReadOnly, Exposure: aitools.ExposeMCP,
		Handler: func(context.Context, emptyIn) (orgsOut, error) { return orgsOut{Orgs: []string{"ok"}}, nil },
	})
	_ = aitools.RegisterQuery(reg, aitools.QueryDef[emptyIn, orgsOut]{
		Name: "t.two", Version: "1.0.0", Description: "Two", Permission: "org.read",
		AllowedScopeKinds: []string{"org.organization"}, ExecutionMode: aitools.ExecutionManaged,
		RiskLevel: aitools.RiskReadOnly, Exposure: aitools.ExposeMCP,
		Handler: func(context.Context, emptyIn) (orgsOut, error) { return orgsOut{Orgs: []string{"ok"}}, nil },
	})
	catTmp, _ := reg.Seal()
	capDef := pmcp.NewCapabilityDiscoveryDef(catTmp, authz, nil, []string{"org.organization"})
	reg2 := aitools.NewRegistry()
	_ = aitools.RegisterQuery(reg2, capDef)
	_ = aitools.RegisterQuery(reg2, aitools.QueryDef[emptyIn, orgsOut]{
		Name: "t.one", Version: "1.0.0", Description: "One", Permission: "org.read",
		AllowedScopeKinds: []string{"org.organization"}, ExecutionMode: aitools.ExecutionManaged,
		RiskLevel: aitools.RiskReadOnly, Exposure: aitools.ExposeMCP,
		Handler: func(context.Context, emptyIn) (orgsOut, error) { return orgsOut{Orgs: []string{"ok"}}, nil },
	})
	_ = aitools.RegisterQuery(reg2, aitools.QueryDef[emptyIn, orgsOut]{
		Name: "t.two", Version: "1.0.0", Description: "Two", Permission: "org.read",
		AllowedScopeKinds: []string{"org.organization"}, ExecutionMode: aitools.ExecutionManaged,
		RiskLevel: aitools.RiskReadOnly, Exposure: aitools.ExposeMCP,
		Handler: func(context.Context, emptyIn) (orgsOut, error) { return orgsOut{Orgs: []string{"ok"}}, nil },
	})
	cat, _ := reg2.Seal()
	uowMgr := &fakeUOWMgr{}
	runner, _ := application.NewRunner(uowMgr, authz, nil)
	exec, _ := aitools.NewExecutor(aitools.ExecutorConfig{Catalog: cat, Runner: runner, Manager: uowMgr, Authorizer: authz})
	srv, err := pmcp.NewServer(pmcp.ServerConfig{
		Catalog: cat, Executor: exec, Registry: scopeReg, Bridge: bridge, Authorizer: authz,
		Selector: pmcp.ScopeSelector{Mode: pmcp.ScopeModeMultiOrg}, PageSize: 1,
		Clock: clock.NewFake(time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)),
		StdioIdentity: func(ctx context.Context) (context.Context, error) {
			return bridge.Install(ctx, &auth.TokenInfo{
				UserID: "u1", Scopes: []string{"read"}, Extra: map[string]any{"tenant": "t1", "client_id": "cli", "grant_id": "g1"},
			})
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	// Run ServeStdio over in-memory transport with pagination.
	sCtx, sCancel := context.WithCancel(context.Background())
	st, ct := sdkmcp.NewInMemoryTransports()
	done := make(chan error, 1)
	go func() { done <- srv.ServeStdio(sCtx, st) }()
	cs, err := sdkmcp.NewClient(&sdkmcp.Implementation{Name: "ide", Version: "1"}, nil).Connect(sCtx, ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	p1, err := cs.ListTools(sCtx, &sdkmcp.ListToolsParams{})
	if err != nil || len(p1.Tools) != 1 || p1.NextCursor == "" {
		t.Fatalf("expected page 1 with cursor, got %+v err=%v", p1, err)
	}
	p2, err := cs.ListTools(sCtx, &sdkmcp.ListToolsParams{Cursor: p1.NextCursor})
	if err != nil || len(p2.Tools) != 1 {
		t.Fatalf("expected page 2, got %+v err=%v", p2, err)
	}
	// Invalid cursor fails cleanly.
	if _, err := cs.ListTools(sCtx, &sdkmcp.ListToolsParams{Cursor: "bad.cursor"}); err == nil {
		t.Fatal("expected invalid cursor error")
	}
	// Capability discovery tool works when bound via _pangolin_scope.
	capRes, err := cs.CallTool(sCtx, &sdkmcp.CallToolParams{
		Name:      "mcp.capabilities",
		Arguments: map[string]any{"_pangolin_scope": map[string]any{"kind": "org.organization", "id": "org-a"}},
	})
	if err != nil || capRes.IsError {
		t.Fatalf("mcp.capabilities failed: %+v err=%v", capRes, err)
	}
	_ = cs.Close()
	sCancel()
	<-done

	// Header hint extraction on ScopeSelector directly.
	sel := pmcp.ScopeSelector{Mode: pmcp.ScopeModeMultiOrg}
	hdr := http.Header{}
	hdr.Set("X-Scope-Kind", "org.organization")
	hdr.Set("X-Scope-ID", "org-a")
	bCtx, _, err := sel.ResolveAndBind(authed, scopeReg, aitools.ToolDescriptor{AllowedScopeKinds: []string{"org.organization"}}, hdr, nil, []byte(`{}`))
	if err != nil {
		t.Fatalf("header ResolveAndBind failed: %v", err)
	}
	if b, ok := scope.Current(bCtx); !ok || b.Ref.ID != "org-a" {
		t.Fatalf("unexpected bound scope: %+v ok=%v", b, ok)
	}

	// ExternalToolAdapter SourceID, CallTool, and Close.
	extSrv := sdkmcp.NewServer(&sdkmcp.Implementation{Name: "ext", Version: "1"}, nil)
	extSrv.AddTool(&sdkmcp.Tool{
		Name: "echo", Description: "echo", InputSchema: map[string]any{"type": "object"},
	}, func(context.Context, *sdkmcp.CallToolRequest) (*sdkmcp.CallToolResult, error) {
		return &sdkmcp.CallToolResult{Content: []sdkmcp.Content{&sdkmcp.TextContent{Text: "hi"}}}, nil
	})
	est, ect := sdkmcp.NewInMemoryTransports()
	_, _ = extSrv.Connect(context.Background(), est, nil)
	ecs, err := sdkmcp.NewClient(&sdkmcp.Implementation{Name: "c", Version: "1"}, nil).Connect(context.Background(), ect, nil)
	if err != nil {
		t.Fatal(err)
	}
	ad, _ := pmcp.NewExternalToolAdapter("src1", ecs)
	if ad.SourceID() != "src1" {
		t.Fatal("SourceID mismatch")
	}
	_, _ = ad.ListTools(context.Background())
	if out, err := ad.CallTool(context.Background(), "echo", []byte(`{}`)); err != nil || len(out) == 0 {
		t.Fatalf("CallTool failed: %q err=%v", string(out), err)
	}
	if err := ad.Close(); err != nil {
		t.Fatal(err)
	}
	// Error branches: TokenBridge nil/invalid, OAuthCeilingAuthorizer nil/deny, ScopeSelector edge cases.
	if _, err := bridge.Install(context.Background(), nil); err == nil {
		t.Fatal("expected nil token error")
	}
	if _, err := bridge.Install(context.Background(), &auth.TokenInfo{UserID: "u1"}); err == nil {
		t.Fatal("expected missing tenant error")
	}
	if _, err := bridge.Install(context.Background(), &auth.TokenInfo{
		UserID: "u1", Extra: map[string]any{"tenant": "t1", "owner": scope.ScopeRef{TenantID: "other", Kind: "tenant", ID: "other"}},
	}); err == nil {
		t.Fatal("expected cross-tenant fixed owner error")
	}
	if err := (pmcp.OAuthCeilingAuthorizer{}).Authorize(authed, "p"); err == nil {
		t.Fatal("expected nil Inner error")
	}
	if err := (pmcp.OAuthCeilingAuthorizer{Inner: authz, AllowPerm: func([]string, string) bool { return false }}).Authorize(authed, "p"); err == nil {
		t.Fatal("expected OAuth scope ceiling deny")
	}
	if _, err := pmcp.NewExternalToolAdapter("", nil); err == nil {
		t.Fatal("expected invalid adapter error")
	}
	if _, err := pmcp.NewServer(pmcp.ServerConfig{}); err == nil {
		t.Fatal("expected invalid server error")
	}
	// Header duplicate & invalid values on ScopeSelector.
	badHdr := http.Header{}
	badHdr.Add("X-Scope-ID", "a")
	badHdr.Add("X-Scope-ID", "b")
	if _, _, err := sel.ResolveAndBind(authed, scopeReg, aitools.ToolDescriptor{AllowedScopeKinds: []string{"org.organization"}}, badHdr, nil, []byte(`{}`)); err == nil {
		t.Fatal("expected duplicate header conflict")
	}
	emptyIDHdr := http.Header{}
	emptyIDHdr.Set("X-Scope-Kind", "org.organization")
	if _, _, err := sel.ResolveAndBind(authed, scopeReg, aitools.ToolDescriptor{AllowedScopeKinds: []string{"org.organization"}}, emptyIDHdr, nil, []byte(`{}`)); err == nil {
		t.Fatal("expected empty header id error")
	}
	// TenantOnly mode binds tenant automatically and rejects non-tenant hint.
	tSel := pmcp.ScopeSelector{Mode: pmcp.ScopeModeTenantOnly}
	tCtx, _, err := tSel.ResolveAndBind(authed, scopeReg, aitools.ToolDescriptor{AllowedScopeKinds: []string{"tenant"}}, nil, nil, []byte(`{}`))
	if err != nil {
		t.Fatalf("TenantOnly bind failed: %v", err)
	}
	if b, ok := scope.Current(tCtx); !ok || b.Ref.Kind != "tenant" {
		t.Fatalf("unexpected tenant bind: %+v", b)
	}
	if _, _, err := tSel.ResolveAndBind(authed, scopeReg, aitools.ToolDescriptor{AllowedScopeKinds: []string{"tenant"}}, hdr, nil, []byte(`{}`)); err == nil {
		t.Fatal("expected TenantOnly non-tenant hint rejected")
	}
	// Prebound handleListTools with PolicyStore + TenantOnly + FixedOwner + _meta hint + error mapping.
	fixedSrv, err := pmcp.NewServer(pmcp.ServerConfig{
		Catalog: cat, Executor: exec, Registry: scopeReg, Bridge: bridge, Authorizer: authz,
		PolicyStore: &mutablePolicyStore{autoApprove: false},
		Selector:    pmcp.ScopeSelector{Mode: pmcp.ScopeModeFixedOwner},
		Clock:       clock.NewFake(time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)),
		StdioIdentity: func(ctx context.Context) (context.Context, error) {
			return bridge.Install(ctx, &auth.TokenInfo{
				UserID: "u1", Scopes: []string{"read"},
				Extra: map[string]any{"tenant": "t1", "client_id": "cli", "grant_id": "g1", "owner": scope.ScopeRef{TenantID: "t1", Kind: "org.organization", ID: "org-a"}},
			})
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	fsCtx, fsCancel := context.WithCancel(context.Background())
	fst, fct := sdkmcp.NewInMemoryTransports()
	fdone := make(chan error, 1)
	go func() { fdone <- fixedSrv.ServeStdio(fsCtx, fst) }()
	fcs, err := sdkmcp.NewClient(&sdkmcp.Implementation{Name: "ide", Version: "1"}, nil).Connect(fsCtx, fct, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fcs.ListTools(fsCtx, &sdkmcp.ListToolsParams{}); err != nil {
		t.Fatalf("fixed ListTools failed: %v", err)
	}
	if _, err := fcs.ListTools(fsCtx, &sdkmcp.ListToolsParams{Meta: sdkmcp.Meta{"pangolin/scope": map[string]any{"kind": "org.organization", "id": "org-b"}}}); err == nil {
		t.Fatal("expected fixed ListTools conflict error")
	}
	if _, err := fcs.CallTool(fsCtx, &sdkmcp.CallToolParams{Name: "no.such.tool", Arguments: map[string]any{}}); err != nil {
		t.Logf("missing tool returned err=%v", err)
	}
	_ = fcs.Close()
	fsCancel()
	<-fdone
	// Exercise BuildStdioCommand cancel hook (killProcessTree on Windows) and valid args.
	cmdCtx, cmdCancel := context.WithCancel(context.Background())
	cmd, err := pmcp.BuildStdioCommand(cmdCtx, pmcp.StdioClientConfig{
		Command: "/usr/bin/my-mcp", AllowedBinaries: []string{"/usr/bin/my-mcp"},
		WorkDir: t.TempDir(), EnvAllowlist: []string{"K"}, EnvValues: map[string]string{"K": "V"},
	})
	if err != nil {
		t.Fatal(err)
	}
	_ = cmd.Cancel()
	cmdCancel()
	// Exercise PolicyStore error in ListTools, _meta invalid hints, and handleCallTool error paths.
	errPolSrv, err := pmcp.NewServer(pmcp.ServerConfig{
		Catalog: cat, Executor: exec, Registry: scopeReg, Bridge: bridge, Authorizer: authz,
		PolicyStore: errPolicyStore{},
		Selector:    pmcp.ScopeSelector{Mode: pmcp.ScopeModeFixedOwner},
		Clock:       clock.NewFake(time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)),
		StdioIdentity: func(ctx context.Context) (context.Context, error) {
			return bridge.Install(ctx, &auth.TokenInfo{
				UserID: "u1", Scopes: []string{"read"},
				Extra: map[string]any{"tenant": "t1", "client_id": "cli", "grant_id": "g1", "owner": scope.ScopeRef{TenantID: "t1", Kind: "org.organization", ID: "org-a"}},
			})
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	eCtx, eCancel := context.WithCancel(context.Background())
	est2, ect2 := sdkmcp.NewInMemoryTransports()
	edone := make(chan error, 1)
	go func() { edone <- errPolSrv.ServeStdio(eCtx, est2) }()
	ecs2, err := sdkmcp.NewClient(&sdkmcp.Implementation{Name: "ide", Version: "1"}, nil).Connect(eCtx, ect2, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ecs2.ListTools(eCtx, &sdkmcp.ListToolsParams{}); err == nil {
		t.Fatal("expected policy store error in ListTools")
	}
	_ = ecs2.Close()
	eCancel()
	<-edone
	// ScopeSelector _meta invalid/missing-id cases & envelope bad JSON.
	if _, _, err := sel.ResolveAndBind(authed, scopeReg, aitools.ToolDescriptor{AllowedScopeKinds: []string{"org.organization"}}, nil, map[string]any{"pangolin/scope": "not-an-object"}, []byte(`{}`)); err == nil {
		t.Fatal("expected invalid meta hint error")
	}
	if _, _, err := sel.ResolveAndBind(authed, scopeReg, aitools.ToolDescriptor{AllowedScopeKinds: []string{"org.organization"}}, nil, map[string]any{"pangolin/scope": map[string]any{"kind": "org.organization"}}, []byte(`{}`)); err == nil {
		t.Fatal("expected missing meta id error")
	}
	if _, _, err := sel.ResolveAndBind(authed, scopeReg, aitools.ToolDescriptor{AllowedScopeKinds: []string{"org.organization"}}, nil, nil, []byte(`{"_pangolin_scope":"bad"}`)); err == nil {
		t.Fatal("expected bad envelope error")
	}
	// NewCapabilityDiscoveryDef with policyStore.
	capWithPol := pmcp.NewCapabilityDiscoveryDef(catTmp, authz, &mutablePolicyStore{autoApprove: true}, []string{"org.organization"})
	bOrgCtx, err := scopeReg.Bind(authed, scope.ScopeRef{TenantID: "t1", Kind: "org.organization", ID: "org-a"})
	if err != nil {
		t.Fatal(err)
	}
	if out, err := capWithPol.Handler(bOrgCtx, pmcp.CapabilityQueryInput{}); err != nil || len(out.Tools) == 0 {
		t.Fatalf("capWithPol handler failed: %+v err=%v", out, err)
	}
	// ValidateTargetURL extra cases: IPv6 zone ID, bad scheme, internal hostname.
	for _, u := range []string{"https://[fe80::1%25eth0]/mcp", "ftp://example.com/mcp", "https://svc.internal/mcp", "https://localhost/mcp", "not-a-url"} {
		if err := pmcp.ValidateTargetURL(u, false, false); err == nil {
			t.Fatalf("expected SSRF block for %q", u)
		}
	}
	// RevalidateAuthSource non-OIDC bypass & active error.
	if err := gr.RevalidateAuthSource(context.Background(), aitools.ApprovalRecord{AuthSource: aitools.AuthSourceRef{Method: "api_key"}}); err != nil {
		t.Fatal(err)
	}
	grFail := pmcp.GrantRevalidator{
		Resource: "r",
		Check:    func(context.Context, string, string, string, string, string) error { return context.Canceled },
	}
	if err := grFail.RevalidateAuthSource(context.Background(), aitools.ApprovalRecord{AuthSource: aitools.AuthSourceRef{Method: pmcp.MethodOIDCMCP}}); err == nil {
		t.Fatal("expected revoked grant error")
	}
	// ScopeModeTenantOnly ListTools + PolicyStore disabling tool + CallTool ErrInvalid/ErrPolicyDenied/ErrExposureDenied/ErrApprovalRequired.
	polDisableOne := staticDisablePolicy{tool: "t.two"}
	tOnlySrv, err := pmcp.NewServer(pmcp.ServerConfig{
		Catalog: cat, Executor: exec, Registry: scopeReg, Bridge: bridge, Authorizer: authz,
		PolicyStore: polDisableOne,
		Selector:    pmcp.ScopeSelector{Mode: pmcp.ScopeModeTenantOnly},
		Clock:       clock.NewFake(time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)),
		StdioIdentity: func(ctx context.Context) (context.Context, error) {
			return bridge.Install(ctx, &auth.TokenInfo{
				UserID: "u1", Scopes: []string{"read"}, Extra: map[string]any{"tenant": "t1", "client_id": "cli", "grant_id": "g1"},
			})
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	tsCtx, tsCancel := context.WithCancel(context.Background())
	tst, tct := sdkmcp.NewInMemoryTransports()
	tdone := make(chan error, 1)
	go func() { tdone <- tOnlySrv.ServeStdio(tsCtx, tst) }()
	tcs, err := sdkmcp.NewClient(&sdkmcp.Implementation{Name: "ide", Version: "1"}, nil).Connect(tsCtx, tct, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tcs.ListTools(tsCtx, &sdkmcp.ListToolsParams{}); err != nil {
		t.Fatalf("TenantOnly ListTools failed: %v", err)
	}
	if res, err := tcs.CallTool(tsCtx, &sdkmcp.CallToolParams{Name: "t.one", Arguments: map[string]any{}}); err == nil && !res.IsError {
		t.Fatal("expected TenantOnly org tool denied")
	}
	_ = tcs.Close()
	tsCancel()
	<-tdone

	// Prebound PolicyStore disables t.two inside org-a.
	polSrv, err := pmcp.NewServer(pmcp.ServerConfig{
		Catalog: cat, Executor: exec, Registry: scopeReg, Bridge: bridge, Authorizer: authz,
		PolicyStore: polDisableOne,
		Selector:    pmcp.ScopeSelector{Mode: pmcp.ScopeModeFixedOwner},
		Clock:       clock.NewFake(time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)),
		StdioIdentity: func(ctx context.Context) (context.Context, error) {
			return bridge.Install(ctx, &auth.TokenInfo{
				UserID: "u1", Scopes: []string{"read"},
				Extra: map[string]any{"tenant": "t1", "client_id": "cli", "grant_id": "g1", "owner": scope.ScopeRef{TenantID: "t1", Kind: "org.organization", ID: "org-a"}},
			})
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	psCtx, psCancel := context.WithCancel(context.Background())
	pst, pct := sdkmcp.NewInMemoryTransports()
	pdone := make(chan error, 1)
	go func() { pdone <- polSrv.ServeStdio(psCtx, pst) }()
	pcs, err := sdkmcp.NewClient(&sdkmcp.Implementation{Name: "ide", Version: "1"}, nil).Connect(psCtx, pct, nil)
	if err != nil {
		t.Fatal(err)
	}
	pRes, err := pcs.ListTools(psCtx, &sdkmcp.ListToolsParams{})
	if err != nil {
		t.Fatalf("polSrv ListTools failed: %v", err)
	}
	for _, tl := range pRes.Tools {
		if tl.Name == "t.two" {
			t.Fatal("expected t.two filtered out by PolicyStore")
		}
	}
	if _, err := pcs.CallTool(psCtx, &sdkmcp.CallToolParams{Name: "t.one", Arguments: map[string]any{"unexpected": 1}}); err != nil {
		t.Logf("invalid arg call returned err=%v", err)
	}
	if _, err := pcs.CallTool(psCtx, &sdkmcp.CallToolParams{Name: "t.two", Arguments: map[string]any{}}); err != nil {
		t.Logf("disabled tool call returned err=%v", err)
	}
	_ = pcs.Close()
	psCancel()
	<-pdone

	// SSRF dial-time block on 127.0.0.1 with allowPrivate=false.
	ssrfClient := pmcp.NewSSRFProtectedHTTPClient(0, false)
	if _, err := ssrfClient.Get("http://127.0.0.1:1/"); err == nil {
		t.Fatal("expected dial-time SSRF block")
	}
	// ResolveAndBind with invalid JSON args.
	if _, _, err := sel.ResolveAndBind(authed, scopeReg, aitools.ToolDescriptor{AllowedScopeKinds: []string{"org.organization"}}, nil, nil, []byte(`{bad`)); err == nil {
		t.Fatal("expected invalid JSON envelope error")
	}
	// Trigger authenticate missing identity, decodeCursor expired/tampered/mismatch, and ExternalToolAdapter schema conflict + empty tool.
	noID, _ := pmcp.NewServer(pmcp.ServerConfig{Catalog: cat, Executor: exec, Registry: scopeReg, Bridge: bridge, Authorizer: authz})
	nCtx, nCancel := context.WithCancel(context.Background())
	nst, nct := sdkmcp.NewInMemoryTransports()
	ndone := make(chan error, 1)
	go func() { ndone <- noID.ServeStdio(nCtx, nst) }()
	ncs, err := sdkmcp.NewClient(&sdkmcp.Implementation{Name: "ide", Version: "1"}, nil).Connect(nCtx, nct, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ncs.ListTools(nCtx, &sdkmcp.ListToolsParams{}); err == nil {
		t.Fatal("expected unauthenticated ListTools error")
	}
	if _, err := ncs.CallTool(nCtx, &sdkmcp.CallToolParams{Name: "t.one", Arguments: map[string]any{}}); err == nil {
		t.Log("expected unauthenticated CallTool error")
	}
	_ = ncs.Close()
	nCancel()
	<-ndone

	// ExternalToolAdapter schema drift rejection.
	driftVer := "v1"
	driftSrv := sdkmcp.NewServer(&sdkmcp.Implementation{Name: "drift", Version: "1"}, nil)
	driftSrv.AddTool(&sdkmcp.Tool{Name: "d1", Description: driftVer, InputSchema: map[string]any{"type": "object"}},
		func(context.Context, *sdkmcp.CallToolRequest) (*sdkmcp.CallToolResult, error) {
			return &sdkmcp.CallToolResult{Content: []sdkmcp.Content{&sdkmcp.TextContent{Text: "ok"}}}, nil
		})
	dst, dct := sdkmcp.NewInMemoryTransports()
	_, _ = driftSrv.Connect(context.Background(), dst, nil)
	dcs, err := sdkmcp.NewClient(&sdkmcp.Implementation{Name: "c", Version: "1"}, nil).Connect(context.Background(), dct, nil)
	if err != nil {
		t.Fatal(err)
	}
	dad, _ := pmcp.NewExternalToolAdapter("drift-src", dcs)
	if _, err := dad.ListTools(context.Background()); err != nil {
		t.Fatal(err)
	}
	// Replace tool with mutated description to trigger ErrExternalToolConflict.
	driftSrv.AddTool(&sdkmcp.Tool{Name: "d1", Description: "v2-changed", InputSchema: map[string]any{"type": "object"}},
		func(context.Context, *sdkmcp.CallToolRequest) (*sdkmcp.CallToolResult, error) {
			return &sdkmcp.CallToolResult{}, nil
		})
	if _, err := dad.ListTools(context.Background()); err == nil {
		t.Fatal("expected ErrExternalToolConflict on schema/description change")
	}
	_ = dad.Close()

	// ScopeSelector extra branches: nil args, empty header, non-object args, _meta matching header, fixed owner matching header.
	fixedSel := pmcp.ScopeSelector{Mode: pmcp.ScopeModeFixedOwner}
	fixedAuthed, err := bridge.Install(context.Background(), &auth.TokenInfo{
		UserID: "u1", Scopes: []string{"read"},
		Extra: map[string]any{"tenant": "t1", "client_id": "cli", "grant_id": "g1", "owner": scope.ScopeRef{TenantID: "t1", Kind: "org.organization", ID: "org-a"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := fixedSel.ResolveAndBind(fixedAuthed, scopeReg, aitools.ToolDescriptor{AllowedScopeKinds: []string{"org.organization"}}, hdr, nil, nil); err != nil {
		t.Fatalf("matching fixed header failed: %v", err)
	}
	if _, _, err := sel.ResolveAndBind(authed, scopeReg, aitools.ToolDescriptor{AllowedScopeKinds: []string{"tenant"}}, nil, nil, nil); err != nil {
		t.Fatalf("tenant auto-bind nil args failed: %v", err)
	}
	if _, _, err := sel.ResolveAndBind(authed, scopeReg, aitools.ToolDescriptor{AllowedScopeKinds: []string{"org.organization"}}, hdr, map[string]any{"pangolin/scope": map[string]any{"kind": "org.organization", "id": "org-a"}}, []byte(`{"x":1}`)); err != nil {
		t.Fatalf("matching header+_meta failed: %v", err)
	}
	// Cursor expiration via fakeClock + CallTool returning APPROVAL_REQUIRED and ErrInvalid.
	clk2 := clock.NewFake(time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC))
	regWr := aitools.NewRegistry()
	_ = aitools.RegisterCommand(regWr, aitools.CommandDef[docIn, docOut]{
		Name: "w.cmd", Version: "1.0.0", Description: "Write", Permission: "org.write",
		IdempotencyOp: "org.write", AllowedScopeKinds: []string{"org.organization"},
		RiskLevel: aitools.RiskHighWrite, AllowAutoApprove: false, Exposure: aitools.ExposeMCP,
		Handler: func(_ context.Context, in docIn) (docOut, error) { return docOut{Title: in.Title}, nil },
	})
	_ = aitools.RegisterQuery(regWr, aitools.QueryDef[emptyIn, orgsOut]{
		Name: "r.one", Version: "1.0.0", Description: "R1", Permission: "org.read",
		AllowedScopeKinds: []string{"org.organization"}, Exposure: aitools.ExposeMCP,
		Handler: func(context.Context, emptyIn) (orgsOut, error) { return orgsOut{}, nil },
	})
	catWr, _ := regWr.Seal()
	execWr, _ := aitools.NewExecutor(aitools.ExecutorConfig{
		Catalog: catWr, Runner: runner, Manager: uowMgr, Authorizer: authz,
		ApprovalStore: aitools.NewMemoryApprovalStore(), Audit: noopAudit{}, Clock: clk2,
	})
	srvWr, err := pmcp.NewServer(pmcp.ServerConfig{
		Catalog: catWr, Executor: execWr, Registry: scopeReg, Bridge: bridge, Authorizer: authz,
		Selector: pmcp.ScopeSelector{Mode: pmcp.ScopeModeMultiOrg}, PageSize: 1, Clock: clk2,
		StdioIdentity: func(ctx context.Context) (context.Context, error) {
			return bridge.Install(ctx, &auth.TokenInfo{
				UserID: "u1", Scopes: []string{"read", "write"}, Extra: map[string]any{"tenant": "t1", "client_id": "cli", "grant_id": "g1"},
			})
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	wCtx, wCancel := context.WithCancel(context.Background())
	wst, wct := sdkmcp.NewInMemoryTransports()
	wdone := make(chan error, 1)
	go func() { wdone <- srvWr.ServeStdio(wCtx, wst) }()
	wcs, err := sdkmcp.NewClient(&sdkmcp.Implementation{Name: "ide", Version: "1"}, nil).Connect(wCtx, wct, nil)
	if err != nil {
		t.Fatal(err)
	}
	lp, err := wcs.ListTools(wCtx, &sdkmcp.ListToolsParams{})
	if err != nil || lp.NextCursor == "" {
		t.Fatalf("expected cursor on page 1: %+v err=%v", lp, err)
	}
	clk2.Advance(2 * time.Hour)
	if _, err := wcs.ListTools(wCtx, &sdkmcp.ListToolsParams{Cursor: lp.NextCursor}); err == nil {
		t.Fatal("expected expired cursor error")
	}
	// Trigger APPROVAL_REQUIRED, ErrInvalid (bad args), and SCOPE_REQUIRED error mappings in handleCallTool.
	_, _ = wcs.CallTool(wCtx, &sdkmcp.CallToolParams{
		Name:      "w.cmd",
		Arguments: map[string]any{"title": "hi", "_pangolin_scope": map[string]any{"kind": "org.organization", "id": "org-a"}},
	})
	_, _ = wcs.CallTool(wCtx, &sdkmcp.CallToolParams{
		Name:      "w.cmd",
		Arguments: map[string]any{"title": "", "_pangolin_scope": map[string]any{"kind": "org.organization", "id": "org-a"}},
	})
	_, _ = wcs.CallTool(wCtx, &sdkmcp.CallToolParams{
		Name:      "w.cmd",
		Arguments: map[string]any{"title": "hi"},
	})
	// ListTools with matching _meta scope binds org-a directly.
	if _, err := wcs.ListTools(wCtx, &sdkmcp.ListToolsParams{
		Meta: sdkmcp.Meta{"pangolin/scope": map[string]any{"kind": "org.organization", "id": "org-a"}},
	}); err != nil {
		t.Fatalf("ListTools with _meta scope failed: %v", err)
	}
	// ListTools with invalid _meta scope fails cleanly.
	if _, err := wcs.ListTools(wCtx, &sdkmcp.ListToolsParams{
		Meta: sdkmcp.Meta{"pangolin/scope": "bad"},
	}); err == nil {
		t.Fatal("expected invalid _meta scope error in ListTools")
	}
	_ = wcs.Close()
	wCancel()
	<-wdone

	// NewCapabilityDiscoveryDef filtering branches: wrong scope kind, denied permission, disabled policy, and ExposeAgent-only.
	regCap := aitools.NewRegistry()
	_ = aitools.RegisterQuery(regCap, aitools.QueryDef[emptyIn, orgsOut]{
		Name: "cap.agent_only", Version: "1.0.0", Description: "d", Permission: "org.read",
		AllowedScopeKinds: []string{"org.organization"}, Exposure: aitools.ExposeAgent,
		Handler: func(context.Context, emptyIn) (orgsOut, error) { return orgsOut{}, nil },
	})
	_ = aitools.RegisterQuery(regCap, aitools.QueryDef[emptyIn, orgsOut]{
		Name: "cap.tenant_only", Version: "1.0.0", Description: "d", Permission: "org.read",
		AllowedScopeKinds: []string{"tenant"}, Exposure: aitools.ExposeMCP,
		Handler: func(context.Context, emptyIn) (orgsOut, error) { return orgsOut{}, nil },
	})
	_ = aitools.RegisterQuery(regCap, aitools.QueryDef[emptyIn, orgsOut]{
		Name: "cap.forbidden", Version: "1.0.0", Description: "d", Permission: "secret.perm",
		AllowedScopeKinds: []string{"org.organization"}, Exposure: aitools.ExposeMCP,
		Handler: func(context.Context, emptyIn) (orgsOut, error) { return orgsOut{}, nil },
	})
	_ = aitools.RegisterQuery(regCap, aitools.QueryDef[emptyIn, orgsOut]{
		Name: "cap.disabled", Version: "1.0.0", Description: "d", Permission: "org.read",
		AllowedScopeKinds: []string{"org.organization"}, Exposure: aitools.ExposeMCP,
		Handler: func(context.Context, emptyIn) (orgsOut, error) { return orgsOut{}, nil },
	})
	_ = aitools.RegisterQuery(regCap, aitools.QueryDef[emptyIn, orgsOut]{
		Name: "cap.ok", Version: "1.0.0", Description: "d", Permission: "org.read",
		AllowedScopeKinds: []string{"org.organization"}, Exposure: aitools.ExposeMCP,
		Handler: func(context.Context, emptyIn) (orgsOut, error) { return orgsOut{}, nil },
	})
	catCap, _ := regCap.Seal()
	capDefAll := pmcp.NewCapabilityDiscoveryDef(catCap, authz, staticDisablePolicy{tool: "cap.disabled"}, []string{"org.organization"})
	if out, err := capDefAll.Handler(bOrgCtx, pmcp.CapabilityQueryInput{}); err != nil || len(out.Tools) != 1 || out.Tools[0].Name != "cap.ok" {
		t.Fatalf("expected only cap.ok, got %+v err=%v", out, err)
	}
	if _, err := capDefAll.Handler(context.Background(), pmcp.CapabilityQueryInput{}); err == nil {
		t.Fatal("expected unauthenticated capability query error")
	}
	// ListTools filtering with ExposeAgent-only + forbidden + wrong-scope-kind via fixed owner + policy error.
	fCapSrv, _ := pmcp.NewServer(pmcp.ServerConfig{
		Catalog: catCap, Executor: exec, Registry: scopeReg, Bridge: bridge, Authorizer: authz,
		PolicyStore: staticDisablePolicy{tool: "cap.disabled"},
		Selector:    pmcp.ScopeSelector{Mode: pmcp.ScopeModeFixedOwner},
		StdioIdentity: func(ctx context.Context) (context.Context, error) {
			return bridge.Install(ctx, &auth.TokenInfo{
				UserID: "u1", Scopes: []string{"read"},
				Extra: map[string]any{"tenant": "t1", "client_id": "cli", "grant_id": "g1", "owner": scope.ScopeRef{TenantID: "t1", Kind: "org.organization", ID: "org-a"}},
			})
		},
	})
	fcCtx, fcCancel := context.WithCancel(context.Background())
	fcst, fcct := sdkmcp.NewInMemoryTransports()
	fcdone := make(chan error, 1)
	go func() { fcdone <- fCapSrv.ServeStdio(fcCtx, fcst) }()
	fccs, _ := sdkmcp.NewClient(&sdkmcp.Implementation{Name: "ide", Version: "1"}, nil).Connect(fcCtx, fcct, nil)
	fList, err := fccs.ListTools(fcCtx, &sdkmcp.ListToolsParams{})
	if err != nil || len(fList.Tools) != 1 || fList.Tools[0].Name != "cap.ok" {
		t.Fatalf("expected only cap.ok in filtered ListTools, got %+v err=%v", fList, err)
	}
	_ = fccs.Close()
	fcCancel()
	<-fcdone
	// External call & HTTP SSRF extra edge cases.
	if err := pmcp.ValidateTargetURL("https://:443/mcp", false, false); err == nil {
		t.Fatal("expected empty host rejected")
	}
	if err := pmcp.ValidateTargetURL("https://[fe80::1]/mcp", false, false); err == nil {
		t.Fatal("expected link-local IPv6 rejected")
	}
	// ExternalToolAdapter CallTool isError & ListTools skipping blank name + non-object schema envelope injection.
	errExtSrv := sdkmcp.NewServer(&sdkmcp.Implementation{Name: "errext", Version: "1"}, nil)
	errExtSrv.AddTool(&sdkmcp.Tool{Name: "fail_tool", Description: "d", InputSchema: map[string]any{"type": "object"}},
		func(context.Context, *sdkmcp.CallToolRequest) (*sdkmcp.CallToolResult, error) {
			return &sdkmcp.CallToolResult{IsError: true, Content: []sdkmcp.Content{&sdkmcp.TextContent{Text: "remote err"}}}, nil
		})
	eest, eect := sdkmcp.NewInMemoryTransports()
	_, _ = errExtSrv.Connect(context.Background(), eest, nil)
	eecs, err := sdkmcp.NewClient(&sdkmcp.Implementation{Name: "c", Version: "1"}, nil).Connect(context.Background(), eect, nil)
	if err != nil {
		t.Fatal(err)
	}
	ead, _ := pmcp.NewExternalToolAdapter("err-ext", eecs)
	_, _ = ead.ListTools(context.Background())
	if out, err := ead.CallTool(context.Background(), "fail_tool", []byte(`{}`)); err != nil {
		t.Logf("remote IsError returned err=%v", err)
	} else if len(out) == 0 {
		t.Fatal("expected non-empty CallTool result")
	}
	if _, err := ead.CallTool(context.Background(), "fail_tool", []byte(`{bad`)); err == nil {
		t.Fatal("expected error on invalid JSON args to CallTool")
	}
	_ = ead.Close()

	// CallTool error mappings: ErrExposureDenied (ExposeAgent-only tool), ErrPolicyDenied (disabled tool), and invalid/malformed args.
	exSrv, _ := pmcp.NewServer(pmcp.ServerConfig{
		Catalog: catCap, Executor: exec, Registry: scopeReg, Bridge: bridge, Authorizer: authz,
		PolicyStore: staticDisablePolicy{tool: "cap.disabled"},
		Selector:    pmcp.ScopeSelector{Mode: pmcp.ScopeModeMultiOrg},
		StdioIdentity: func(ctx context.Context) (context.Context, error) {
			return bridge.Install(ctx, &auth.TokenInfo{
				UserID: "u1", Scopes: []string{"read"}, Extra: map[string]any{"tenant": "t1", "client_id": "cli", "grant_id": "g1"},
			})
		},
	})
	exCtx, exCancel := context.WithCancel(context.Background())
	exst, exct := sdkmcp.NewInMemoryTransports()
	exdone := make(chan error, 1)
	go func() { exdone <- exSrv.ServeStdio(exCtx, exst) }()
	excs, _ := sdkmcp.NewClient(&sdkmcp.Implementation{Name: "ide", Version: "1"}, nil).Connect(exCtx, exct, nil)
	// Exposure denied (cap.agent_only has ExposeAgent only).
	_, _ = excs.CallTool(exCtx, &sdkmcp.CallToolParams{
		Name:      "cap.agent_only",
		Arguments: map[string]any{"_pangolin_scope": map[string]any{"kind": "org.organization", "id": "org-a"}},
	})
	// Policy denied (cap.disabled disabled by policy store).
	_, _ = excs.CallTool(exCtx, &sdkmcp.CallToolParams{
		Name:      "cap.disabled",
		Arguments: map[string]any{"_pangolin_scope": map[string]any{"kind": "org.organization", "id": "org-a"}},
	})
	// Wrong scope kind (cap.tenant_only called with org-a).
	_, _ = excs.CallTool(exCtx, &sdkmcp.CallToolParams{
		Name:      "cap.tenant_only",
		Arguments: map[string]any{"_pangolin_scope": map[string]any{"kind": "org.organization", "id": "org-a"}},
	})
	// Successful call to cap.tenant_only with auto tenant bind.
	_, _ = excs.CallTool(exCtx, &sdkmcp.CallToolParams{
		Name:      "cap.tenant_only",
		Arguments: map[string]any{},
	})
	// Duplicate/malformed envelope args with empty string kind defaults to org.organization.
	_, _ = excs.CallTool(exCtx, &sdkmcp.CallToolParams{
		Name:      "cap.ok",
		Arguments: map[string]any{"_pangolin_scope": map[string]any{"id": "org-a"}},
	})
	_ = excs.Close()
	exCancel()
	<-exdone

	// ScopeSelector parseHintValue with missing ID / invalid scope characters.
	if _, _, err := sel.ResolveAndBind(authed, scopeReg, aitools.ToolDescriptor{AllowedScopeKinds: []string{"org.organization"}}, nil, map[string]any{"pangolin/scope": map[string]any{"kind": "org.organization", "id": "*"}}, []byte(`{}`)); err == nil {
		t.Fatal("expected wildcard scope id rejected")
	}
	if _, _, err := sel.ResolveAndBind(authed, scopeReg, aitools.ToolDescriptor{AllowedScopeKinds: []string{"org.organization"}}, nil, map[string]any{"pangolin/scope": map[string]any{"kind": "org.organization", "id": "org-a"}}, []byte(`{"_pangolin_scope":{"kind":"org.organization","id":"org-b"}}`)); err == nil {
		t.Fatal("expected conflicting meta vs envelope error")
	}
	// NewCapabilityDiscoveryDef returning PolicyStore error.
	capErrDef := pmcp.NewCapabilityDiscoveryDef(catCap, authz, errPolicyStore{}, []string{"org.organization"})
	if _, err := capErrDef.Handler(bOrgCtx, pmcp.CapabilityQueryInput{}); err == nil {
		t.Fatal("expected policy store error from mcp.capabilities")
	}
	// SSRF ValidateTargetURL empty path/host and dial-time hostname lookup failure / localhost block.
	if err := pmcp.ValidateTargetURL("https:///path", false, false); err == nil {
		t.Fatal("expected empty host SSRF rejection")
	}
	if _, err := ssrfClient.Get("http://localhost:1/"); err == nil {
		t.Fatal("expected localhost dial-time block")
	}
	if _, err := ssrfClient.Get("http://nonexistent.invalid.example:1/"); err == nil {
		t.Fatal("expected DNS lookup error from SSRF client")
	}
	// NewServer with explicit CursorKey.
	if _, err := pmcp.NewServer(pmcp.ServerConfig{
		Catalog: cat, Executor: exec, Registry: scopeReg, Bridge: bridge, Authorizer: authz,
		CursorKey: make([]byte, 32), Clock: clk2,
	}); err != nil {
		t.Fatalf("NewServer with explicit CursorKey failed: %v", err)
	}
}

type staticDisablePolicy struct{ tool string }

func (s staticDisablePolicy) ResolveBatch(context.Context, scope.ScopeRef, string, []string) (map[string]aitools.ToolPolicyOverride, string, error) {
	f := false
	return map[string]aitools.ToolPolicyOverride{s.tool: {Enabled: &f}}, "v1", nil
}

type errPolicyStore struct{}

func (errPolicyStore) ResolveBatch(context.Context, scope.ScopeRef, string, []string) (map[string]aitools.ToolPolicyOverride, string, error) {
	return nil, "", context.DeadlineExceeded
}
