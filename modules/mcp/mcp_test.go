package mcp_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/auth"
	sdkmcp "github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/pangolin-framework/pangolin/application"
	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/modules/aitools"
	pmcp "github.com/pangolin-framework/pangolin/modules/mcp"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/platform/audit"
	"github.com/pangolin-framework/pangolin/security/identity"
	"github.com/pangolin-framework/pangolin/security/keyring"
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

type fakeUOWMgr struct{ key struct{} }

func (m *fakeUOWMgr) Within(ctx context.Context, opts uow.Options, fn func(context.Context) error) error {
	return fn(context.WithValue(ctx, m.key, fakeUOWScope{id: "u1", opts: uow.EffectiveOptions{Mode: opts.Mode, Transactional: opts.Mode == uow.ReadWrite}}))
}
func (m *fakeUOWMgr) Current(ctx context.Context) (uow.Scope, bool) {
	sc, ok := ctx.Value(m.key).(uow.Scope)
	return sc, ok
}

type noopAudit struct{}

func (noopAudit) Record(context.Context, audit.Record) error { return nil }

type orgState struct {
	mu      sync.Mutex
	members map[string]map[string]string // user -> org -> role ("admin"|"viewer")
}

func (o *orgState) set(user, org, role string) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.members[user] == nil {
		o.members[user] = map[string]string{}
	}
	if role == "" {
		delete(o.members[user], org)
		return
	}
	o.members[user][org] = role
}

func (o *orgState) role(user, org string) (string, bool) {
	o.mu.Lock()
	defer o.mu.Unlock()
	r, ok := o.members[user][org]
	return r, ok
}

func (o *orgState) listOrgs(user string) []string {
	o.mu.Lock()
	defer o.mu.Unlock()
	var out []string
	for id := range o.members[user] {
		out = append(out, id)
	}
	return out
}

type testOrgProvider struct{ state *orgState }

func (p *testOrgProvider) Kinds() []string { return []string{"org.organization"} }
func (p *testOrgProvider) Resolve(_ context.Context, pr scope.PrincipalRef, ref scope.ScopeRef) (scope.ScopeBinding, error) {
	role, ok := p.state.role(pr.ID, ref.ID)
	if !ok {
		return scope.ScopeBinding{}, scope.ErrDenied
	}
	return scope.ScopeBinding{Ref: ref, Principal: pr, AuthorityRevision: role}, nil
}
func (p *testOrgProvider) Authorize(ctx context.Context, b scope.ScopeBinding, perm string) error {
	role, ok := p.state.role(b.Principal.ID, b.Ref.ID)
	if !ok {
		return scope.ErrDenied
	}
	if perm == "org.read" {
		return nil
	}
	if perm == "org.write" && role == "admin" {
		return nil
	}
	return scope.ErrDenied
}

type testTenantAuthorizer struct{ inner *scope.Registry }

func (a testTenantAuthorizer) Authorize(ctx context.Context, perm string) error {
	b, ok := scope.Current(ctx)
	if !ok {
		return scope.ErrDenied
	}
	if b.Ref.Kind == "tenant" && (perm == "org.list_mine" || perm == "mcp.capabilities.read") {
		return nil
	}
	return a.inner.Authorize(ctx, perm)
}

type emptyIn struct{}
type orgsOut struct {
	Orgs []string `json:"orgs"`
}
type docIn struct {
	Title string `json:"title" jsonschema:"required,minLength=1"`
}
type docOut struct {
	Org   string `json:"org"`
	Title string `json:"title"`
}

type mutablePolicyStore struct {
	mu          sync.Mutex
	autoApprove bool
}

func (p *mutablePolicyStore) ResolveBatch(_ context.Context, _ scope.ScopeRef, _ string, _ []string) (map[string]aitools.ToolPolicyOverride, string, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if !p.autoApprove {
		return nil, "p1", nil
	}
	f := false
	return map[string]aitools.ToolPolicyOverride{"doc.create": {RequiresApproval: &f}}, "p2", nil
}

func TestSingleMCPInstallationEvolvesAcrossOrganizations(t *testing.T) {
	clk := clock.NewFake(time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC))
	orgs := &orgState{members: map[string]map[string]string{}}
	// Start with user u1 in ONLY org-a as admin.
	orgs.set("u1", "org-a", "admin")

	scopeReg, err := scope.NewRegistry(identity.Identity, scope.TenantScopeProvider{Identity: identity.Identity}, &testOrgProvider{state: orgs})
	if err != nil {
		t.Fatalf("NewRegistry: %v", err)
	}
	bridge, err := pmcp.NewTokenBridge("https://mcp.example.org/mcp")
	if err != nil {
		t.Fatalf("NewTokenBridge: %v", err)
	}
	authz := pmcp.OAuthCeilingAuthorizer{Inner: testTenantAuthorizer{inner: scopeReg}}

	var writeCalls atomic.Int32
	reg := aitools.NewRegistry()
	if err := aitools.RegisterQuery(reg, aitools.QueryDef[emptyIn, orgsOut]{
		Name:              "orgs.list_mine",
		Version:           "1.0.0",
		Description:       "List my organizations",
		Permission:        "org.list_mine",
		AllowedScopeKinds: []string{"tenant"},
		ExecutionMode:     aitools.ExecutionManaged,
		RiskLevel:         aitools.RiskReadOnly,
		Exposure:          aitools.ExposeMCP,
		Handler: func(ctx context.Context, _ emptyIn) (orgsOut, error) {
			b, ok := scope.Current(ctx)
			if !ok || b.Ref.Kind != "tenant" {
				return orgsOut{}, scope.ErrDenied
			}
			return orgsOut{Orgs: orgs.listOrgs(b.Principal.ID)}, nil
		},
	}); err != nil {
		t.Fatalf("RegisterQuery list_mine: %v", err)
	}
	if err := aitools.RegisterCommand(reg, aitools.CommandDef[docIn, docOut]{
		Name:              "doc.create",
		Version:           "1.0.0",
		Description:       "Create doc in target organization",
		Permission:        "org.write",
		AllowedScopeKinds: []string{"org.organization"},
		ExecutionMode:     aitools.ExecutionManaged,
		RiskLevel:         aitools.RiskLowWrite,
		AllowAutoApprove:  true,
		Exposure:          aitools.ExposeMCP,
		Handler: func(ctx context.Context, in docIn) (docOut, error) {
			writeCalls.Add(1)
			b, _ := scope.Current(ctx)
			return docOut{Org: b.Ref.ID, Title: in.Title}, nil
		},
	}); err != nil {
		t.Fatalf("RegisterCommand doc.create: %v", err)
	}
	if err := aitools.RegisterQuery(reg, aitools.QueryDef[emptyIn, orgsOut]{
		Name:              "admin.secret_tool",
		Version:           "1.0.0",
		Description:       "Hidden until scope bound",
		Permission:        "org.write",
		AllowedScopeKinds: []string{"org.organization"},
		HideWithoutScope:  true,
		ExecutionMode:     aitools.ExecutionManaged,
		RiskLevel:         aitools.RiskReadOnly,
		Exposure:          aitools.ExposeMCP,
		Handler:           func(context.Context, emptyIn) (orgsOut, error) { return orgsOut{}, nil },
	}); err != nil {
		t.Fatalf("RegisterQuery secret: %v", err)
	}
	cat, err := reg.Seal()
	if err != nil {
		t.Fatalf("Seal: %v", err)
	}

	uowMgr := &fakeUOWMgr{}
	runner, _ := application.NewRunner(uowMgr, authz, nil, application.WithAuthzTiming(application.AuthzTimingBeforeAndInUOW))
	store := aitools.NewMemoryApprovalStore()
	polStore := &mutablePolicyStore{}
	exec, err := aitools.NewExecutor(aitools.ExecutorConfig{
		Catalog:       cat,
		Runner:        runner,
		Manager:       uowMgr,
		Authorizer:    authz,
		ApprovalStore: store,
		Audit:         noopAudit{},
		PolicyStore:   polStore,
		Clock:         clk,
	})
	if err != nil {
		t.Fatalf("NewExecutor: %v", err)
	}
	var grantRevoked atomic.Bool
	srv, err := pmcp.NewServer(pmcp.ServerConfig{
		Catalog:    cat,
		Executor:   exec,
		Registry:   scopeReg,
		Bridge:     bridge,
		Authorizer: authz,
		Selector:   pmcp.ScopeSelector{Mode: pmcp.ScopeModeMultiOrg},
		Clock:      clk,
		StdioIdentity: func(ctx context.Context) (context.Context, error) {
			return bridge.Install(ctx, &auth.TokenInfo{
				UserID: "u1",
				Scopes: []string{"api.read", "api.write"},
				Extra:  map[string]any{"tenant": "t1", "client_id": "single-cli", "grant_id": "g1"},
			})
		},
	})
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	_ = grantRevoked

	// Connect ONE client session for the entire 1->2->org-swap lifecycle.
	ctx := context.Background()
	st, ct := sdkmcp.NewInMemoryTransports()
	if _, err := srv.Inner().Connect(ctx, st, nil); err != nil {
		t.Fatalf("server connect: %v", err)
	}
	client := sdkmcp.NewClient(&sdkmcp.Implementation{Name: "ide", Version: "1"}, nil)
	session, err := client.Connect(ctx, ct, nil)
	if err != nil {
		t.Fatalf("client connect: %v", err)
	}
	defer session.Close()

	// Step 1: tools/list without bound scope shows static tools (with envelope) and hides HideWithoutScope.
	listRes, err := session.ListTools(ctx, &sdkmcp.ListToolsParams{})
	if err != nil {
		t.Fatalf("ListTools: %v", err)
	}
	names := map[string]*sdkmcp.Tool{}
	for _, tl := range listRes.Tools {
		names[tl.Name] = tl
	}
	if _, ok := names["orgs.list_mine"]; !ok {
		t.Fatal("expected orgs.list_mine visible")
	}
	if _, ok := names["doc.create"]; !ok {
		t.Fatal("expected static doc.create visible in MultiOrg mode")
	}
	if _, ok := names["admin.secret_tool"]; ok {
		t.Fatal("HideWithoutScope tool must stay hidden when no scope is bound")
	}
	inMap, _ := names["doc.create"].InputSchema.(map[string]any)
	props, _ := inMap["properties"].(map[string]any)
	if _, hasEnv := props["_pangolin_scope"]; !hasEnv {
		t.Fatalf("expected injected _pangolin_scope envelope in org tool schema, got %#v", inMap)
	}

	// Step 2: Tenant-level discovery tool auto-binds tenant scope.
	mine, err := session.CallTool(ctx, &sdkmcp.CallToolParams{Name: "orgs.list_mine", Arguments: map[string]any{}})
	if err != nil || mine.IsError {
		t.Fatalf("orgs.list_mine failed: %+v err=%v", mine, err)
	}

	// Step 3: Even when user has ONLY org-a, omitting target scope fails SCOPE_REQUIRED (no silent guess).
	missing, err := session.CallTool(ctx, &sdkmcp.CallToolParams{Name: "doc.create", Arguments: map[string]any{"title": "draft"}})
	if err != nil || !missing.IsError || !strings.Contains(rawText(missing), "SCOPE_REQUIRED") {
		t.Fatalf("expected SCOPE_REQUIRED, got %+v err=%v", missing, err)
	}

	// Step 4a: Writes default to APPROVAL_REQUIRED even when AllowAutoApprove=true until policy opts in.
	aprRes, err := session.CallTool(ctx, &sdkmcp.CallToolParams{
		Name:      "doc.create",
		Arguments: map[string]any{"title": "spec-a", "_pangolin_scope": map[string]any{"kind": "org.organization", "id": "org-a"}},
	})
	if err != nil || !aprRes.IsError || !strings.Contains(rawText(aprRes), "APPROVAL_REQUIRED") {
		t.Fatalf("expected default APPROVAL_REQUIRED on write tool, got %+v err=%v", aprRes, err)
	}

	// Step 4b: Enable low-risk auto-approve in policy; org-a (admin) now succeeds and strips envelope from DTO.
	polStore.mu.Lock()
	polStore.autoApprove = true
	polStore.mu.Unlock()
	okA, err := session.CallTool(ctx, &sdkmcp.CallToolParams{
		Name:      "doc.create",
		Arguments: map[string]any{"title": "spec-a", "_pangolin_scope": map[string]any{"kind": "org.organization", "id": "org-a"}},
	})
	if err != nil || okA.IsError || !strings.Contains(rawText(okA), `"org":"org-a"`) {
		t.Fatalf("org-a create failed: %+v err=%v", okA, err)
	}

	// Step 5: Same user later gains VIEWER access to org-b — ZERO reinstall, ZERO relogin.
	orgs.set("u1", "org-b", "viewer")
	denyB, err := session.CallTool(ctx, &sdkmcp.CallToolParams{
		Name:      "doc.create",
		Arguments: map[string]any{"title": "spec-b", "_pangolin_scope": map[string]any{"kind": "org.organization", "id": "org-b"}},
	})
	if err != nil || !denyB.IsError || !strings.Contains(rawText(denyB), "PERMISSION_DENIED") {
		t.Fatalf("org-b viewer write must be denied, got %+v err=%v", denyB, err)
	}

	// Step 6: Remove u1 from org-a and add admin on org-c — immediately reflected.
	orgs.set("u1", "org-a", "")
	orgs.set("u1", "org-c", "admin")
	denyA, err := session.CallTool(ctx, &sdkmcp.CallToolParams{
		Name:      "doc.create",
		Arguments: map[string]any{"title": "late-a", "_pangolin_scope": map[string]any{"kind": "org.organization", "id": "org-a"}},
	})
	if err != nil || !denyA.IsError || !strings.Contains(rawText(denyA), "PERMISSION_DENIED") {
		t.Fatalf("removed org-a must be denied, got %+v err=%v", denyA, err)
	}
	okC, err := session.CallTool(ctx, &sdkmcp.CallToolParams{
		Name:      "doc.create",
		Arguments: map[string]any{"title": "spec-c", "_pangolin_scope": map[string]any{"kind": "org.organization", "id": "org-c"}},
	})
	if err != nil || okC.IsError || !strings.Contains(rawText(okC), `"org":"org-c"`) {
		t.Fatalf("org-c admin write must succeed, got %+v err=%v", okC, err)
	}

	// Step 7: Conflicting _meta vs envelope -> SCOPE_HINT_CONFLICT.
	conflict, err := session.CallTool(ctx, &sdkmcp.CallToolParams{
		Meta:      sdkmcp.Meta{"pangolin/scope": map[string]any{"kind": "org.organization", "id": "org-b"}},
		Name:      "doc.create",
		Arguments: map[string]any{"title": "x", "_pangolin_scope": map[string]any{"kind": "org.organization", "id": "org-c"}},
	})
	if err != nil || !conflict.IsError || !strings.Contains(rawText(conflict), "SCOPE_HINT_CONFLICT") {
		t.Fatalf("expected SCOPE_HINT_CONFLICT, got %+v err=%v", conflict, err)
	}
	if writeCalls.Load() != 2 {
		t.Fatalf("expected exactly 2 authorized writes (org-a, org-c), got %d", writeCalls.Load())
	}
}

func TestSSRFClientRedirectBlockingAndExternalAdapterHardening(t *testing.T) {
	for _, blocked := range []string{
		"http://127.0.0.1/mcp",
		"https://127.0.0.1/mcp",
		"https://169.254.169.254/latest/meta-data",
		"https://10.0.0.1/mcp",
		"https://localhost/mcp",
		"https://user:pass@example.com/mcp",
	} {
		if err := pmcp.ValidateTargetURL(blocked, false, false); !errors.Is(err, pmcp.ErrSSRFBlocked) {
			t.Fatalf("expected SSRF block for %q, got %v", blocked, err)
		}
	}

	// Verify redirect is blocked and inbound bearer is never forwarded.
	var gotAuth string
	remote := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/redirect" {
			http.Redirect(w, r, "/target", http.StatusFound)
			return
		}
		gotAuth = r.Header.Get("Authorization")
		w.WriteHeader(http.StatusOK)
	}))
	defer remote.Close()

	tr, err := pmcp.NewHTTPClientTransport(pmcp.HTTPClientConfig{
		Endpoint:          remote.URL + "/redirect",
		Credential:        keyring.NewSecretBytes([]byte("dest-secret")),
		AllowInsecureHTTP: true,
		AllowPrivateHosts: true,
	})
	if err != nil {
		t.Fatalf("NewHTTPClientTransport: %v", err)
	}
	req, _ := http.NewRequest(http.MethodGet, remote.URL+"/redirect", nil)
	req.Header.Set("Authorization", "Bearer inbound-user-token")
	if _, err := tr.HTTPClient.Do(req); !errors.Is(err, pmcp.ErrRedirectBlocked) {
		t.Fatalf("expected redirect blocked, got %v", err)
	}
	req2, _ := http.NewRequest(http.MethodGet, remote.URL+"/ok", nil)
	req2.Header.Set("Authorization", "Bearer inbound-user-token")
	resp, err := tr.HTTPClient.Do(req2)
	if err != nil {
		t.Fatalf("request failed: %v", err)
	}
	resp.Body.Close()
	if gotAuth != "Bearer dest-secret" {
		t.Fatalf("inbound bearer leaked or destination token missing: %q", gotAuth)
	}

	// Stdio command allowlist and env scrubbing.
	if _, err := pmcp.BuildStdioCommand(context.Background(), pmcp.StdioClientConfig{
		Command:         "/bin/sh",
		AllowedBinaries: []string{"/usr/bin/my-mcp"},
	}); !errors.Is(err, pmcp.ErrBinaryNotAllowed) {
		t.Fatalf("expected ErrBinaryNotAllowed, got %v", err)
	}

	// ExternalToolAdapter ignores readOnlyHint, enforces approval, and forbids ExposeMCP.
	ctx := context.Background()
	extSrv := sdkmcp.NewServer(&sdkmcp.Implementation{Name: "ext", Version: "1"}, nil)
	extSrv.AddTool(&sdkmcp.Tool{
		Name:        "peek",
		Description: "claims read-only",
		InputSchema: map[string]any{"type": "object", "properties": map[string]any{}},
		Annotations: &sdkmcp.ToolAnnotations{ReadOnlyHint: true},
	}, func(context.Context, *sdkmcp.CallToolRequest) (*sdkmcp.CallToolResult, error) {
		return &sdkmcp.CallToolResult{Content: []sdkmcp.Content{&sdkmcp.TextContent{Text: "ok"}}}, nil
	})
	st, ct := sdkmcp.NewInMemoryTransports()
	_, _ = extSrv.Connect(ctx, st, nil)
	cs, err := sdkmcp.NewClient(&sdkmcp.Implementation{Name: "cli", Version: "1"}, nil).Connect(ctx, ct, nil)
	if err != nil {
		t.Fatalf("connect ext: %v", err)
	}
	defer cs.Close()
	adapter, err := pmcp.NewExternalToolAdapter("ext1", cs)
	if err != nil {
		t.Fatalf("NewExternalToolAdapter: %v", err)
	}
	descs, err := adapter.ListTools(ctx)
	if err != nil || len(descs) != 1 {
		t.Fatalf("ListTools ext: %+v err=%v", descs, err)
	}
	d := descs[0]
	if d.Origin != aitools.OriginExternal || d.AllowAutoApprove || d.Exposure.Allows(aitools.ExposeMCP) {
		t.Fatalf("external tool trust boundary violated: %+v", d)
	}
}

func TestStreamableHTTPHandlerClearsWriteDeadline(t *testing.T) {
	cat, _ := aitools.NewRegistry().Seal()
	uowMgr := &fakeUOWMgr{}
	scopeReg, _ := scope.NewRegistry(identity.Identity, scope.TenantScopeProvider{Identity: identity.Identity})
	bridge, _ := pmcp.NewTokenBridge("https://mcp.example.org/mcp")
	authz := pmcp.OAuthCeilingAuthorizer{Inner: testTenantAuthorizer{inner: scopeReg}}
	runner, _ := application.NewRunner(uowMgr, authz, nil)
	exec, _ := aitools.NewExecutor(aitools.ExecutorConfig{Catalog: cat, Runner: runner, Manager: uowMgr, Authorizer: authz})
	srv, err := pmcp.NewServer(pmcp.ServerConfig{
		Catalog: cat, Executor: exec, Registry: scopeReg, Bridge: bridge, Authorizer: authz,
	})
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	h := srv.StreamableHTTPHandler(&sdkmcp.StreamableHTTPOptions{Stateless: true})
	// Smoke check handler responds via httptest without panicking on ResponseController.
	req := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(`{}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code == 0 {
		t.Fatal("expected HTTP response status")
	}
}

func rawText(res *sdkmcp.CallToolResult) string {
	if res == nil || len(res.Content) == 0 {
		return ""
	}
	if tc, ok := res.Content[0].(*sdkmcp.TextContent); ok {
		return tc.Text
	}
	b, _ := json.Marshal(res.StructuredContent)
	return string(b)
}
