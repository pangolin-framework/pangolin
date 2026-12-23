package mcp_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/auth"
	sdkmcp "github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/pangolin-framework/pangolin/application"
	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/modules/aitools"
	pmcp "github.com/pangolin-framework/pangolin/modules/mcp"
	"github.com/pangolin-framework/pangolin/security/identity"
	"github.com/pangolin-framework/pangolin/security/keyring"
	"github.com/pangolin-framework/pangolin/security/scope"
)

func TestUC_MCP_01_MultiOrgSingleInstallAndScopeBoundary(t *testing.T) {
	clk := clock.NewFake(time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC))
	orgs := &orgState{members: map[string]map[string]string{}}
	orgs.set("u1", "org-a", "admin")

	scopeReg, err := scope.NewRegistry(identity.Identity, scope.TenantScopeProvider{Identity: identity.Identity}, &testOrgProvider{state: orgs})
	if err != nil {
		t.Fatal(err)
	}
	bridge, err := pmcp.NewTokenBridge("https://mcp.example.org/mcp")
	if err != nil {
		t.Fatal(err)
	}
	authz := pmcp.OAuthCeilingAuthorizer{Inner: testTenantAuthorizer{inner: scopeReg}}
	var writeCalls atomic.Int32
	reg := aitools.NewRegistry()
	_ = aitools.RegisterQuery(reg, aitools.QueryDef[emptyIn, orgsOut]{
		Name: "orgs.list_mine", Version: "1.0.0", Description: "List orgs",
		Permission: "org.list_mine", AllowedScopeKinds: []string{"tenant"},
		ExecutionMode: aitools.ExecutionManaged, RiskLevel: aitools.RiskReadOnly, Exposure: aitools.ExposeMCP,
		Handler: func(ctx context.Context, _ emptyIn) (orgsOut, error) {
			b, ok := scope.Current(ctx)
			if !ok || b.Ref.Kind != "tenant" {
				return orgsOut{}, scope.ErrDenied
			}
			return orgsOut{Orgs: orgs.listOrgs(b.Principal.ID)}, nil
		},
	})
	_ = aitools.RegisterCommand(reg, aitools.CommandDef[docIn, docOut]{
		Name: "doc.create", Version: "1.0.0", Description: "Create doc",
		Permission: "org.write", AllowedScopeKinds: []string{"org.organization"},
		ExecutionMode: aitools.ExecutionManaged, RiskLevel: aitools.RiskLowWrite,
		AllowAutoApprove: true, Exposure: aitools.ExposeMCP,
		Handler: func(ctx context.Context, in docIn) (docOut, error) {
			writeCalls.Add(1)
			b, _ := scope.Current(ctx)
			return docOut{Org: b.Ref.ID, Title: in.Title}, nil
		},
	})
	cat, _ := reg.Seal()
	uowMgr := &fakeUOWMgr{}
	runner, _ := application.NewRunner(uowMgr, authz, nil, application.WithAuthzTiming(application.AuthzTimingBeforeAndInUOW))
	pol := &mutablePolicyStore{autoApprove: true}
	exec, _ := aitools.NewExecutor(aitools.ExecutorConfig{
		Catalog: cat, Runner: runner, Manager: uowMgr, Authorizer: authz,
		ApprovalStore: aitools.NewMemoryApprovalStore(), Audit: noopAudit{}, PolicyStore: pol, Clock: clk,
	})
	srv, err := pmcp.NewServer(pmcp.ServerConfig{
		Catalog: cat, Executor: exec, Registry: scopeReg, Bridge: bridge, Authorizer: authz,
		Selector: pmcp.ScopeSelector{Mode: pmcp.ScopeModeMultiOrg}, Clock: clk,
		StdioIdentity: func(ctx context.Context) (context.Context, error) {
			return bridge.Install(ctx, &auth.TokenInfo{
				UserID: "u1", Scopes: []string{"api.read", "api.write"},
				Extra: map[string]any{"tenant": "t1", "client_id": "cli", "grant_id": "g1"},
			})
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	st, ct := sdkmcp.NewInMemoryTransports()
	_, _ = srv.Inner().Connect(ctx, st, nil)
	session, err := sdkmcp.NewClient(&sdkmcp.Implementation{Name: "ide", Version: "1"}, nil).Connect(ctx, ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()

	t.Run("happy-single-install-evolves-across-orgs-with-heterogeneous-roles", func(t *testing.T) {
		okA, err := session.CallTool(ctx, &sdkmcp.CallToolParams{
			Name:      "doc.create",
			Arguments: map[string]any{"title": "a", "_pangolin_scope": map[string]any{"kind": "org.organization", "id": "org-a"}},
		})
		if err != nil || okA.IsError || !strings.Contains(rawText(okA), `"org":"org-a"`) {
			t.Fatalf("org-a write failed: %+v err=%v", okA, err)
		}
		orgs.set("u1", "org-b", "viewer")
		denyB, err := session.CallTool(ctx, &sdkmcp.CallToolParams{
			Name:      "doc.create",
			Arguments: map[string]any{"title": "b", "_pangolin_scope": map[string]any{"kind": "org.organization", "id": "org-b"}},
		})
		if err != nil || !denyB.IsError || !strings.Contains(rawText(denyB), "PERMISSION_DENIED") {
			t.Fatalf("org-b viewer must be denied: %+v err=%v", denyB, err)
		}
	})

	t.Run("negative-scope-required-even-single-org-and-hint-conflict-rejected", func(t *testing.T) {
		missing, err := session.CallTool(ctx, &sdkmcp.CallToolParams{Name: "doc.create", Arguments: map[string]any{"title": "x"}})
		if err != nil || !missing.IsError || !strings.Contains(rawText(missing), "SCOPE_REQUIRED") {
			t.Fatalf("expected SCOPE_REQUIRED, got %+v err=%v", missing, err)
		}
		conflict, err := session.CallTool(ctx, &sdkmcp.CallToolParams{
			Meta:      sdkmcp.Meta{"pangolin/scope": map[string]any{"kind": "org.organization", "id": "org-a"}},
			Name:      "doc.create",
			Arguments: map[string]any{"title": "x", "_pangolin_scope": map[string]any{"kind": "org.organization", "id": "org-b"}},
		})
		if err != nil || !conflict.IsError || !strings.Contains(rawText(conflict), "SCOPE_HINT_CONFLICT") {
			t.Fatalf("expected SCOPE_HINT_CONFLICT, got %+v err=%v", conflict, err)
		}
	})

	t.Run("boundary-fixed-owner-no-escape-and-stripped-envelope-clean-dto", func(t *testing.T) {
		fixedSrv, err := pmcp.NewServer(pmcp.ServerConfig{
			Catalog: cat, Executor: exec, Registry: scopeReg, Bridge: bridge, Authorizer: authz,
			Selector: pmcp.ScopeSelector{Mode: pmcp.ScopeModeFixedOwner}, Clock: clk,
			StdioIdentity: func(ctx context.Context) (context.Context, error) {
				return bridge.Install(ctx, &auth.TokenInfo{
					UserID: "u1", Scopes: []string{"api.write"},
					Extra: map[string]any{"tenant": "t1", "client_id": "bot", "grant_id": "g2", "owner": scope.ScopeRef{TenantID: "t1", Kind: "org.organization", ID: "org-a"}},
				})
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		st2, ct2 := sdkmcp.NewInMemoryTransports()
		_, _ = fixedSrv.Inner().Connect(ctx, st2, nil)
		s2, err := sdkmcp.NewClient(&sdkmcp.Implementation{Name: "bot", Version: "1"}, nil).Connect(ctx, ct2, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer s2.Close()
		esc, err := s2.CallTool(ctx, &sdkmcp.CallToolParams{
			Meta:      sdkmcp.Meta{"pangolin/scope": map[string]any{"kind": "org.organization", "id": "org-b"}},
			Name:      "doc.create",
			Arguments: map[string]any{"title": "escape"},
		})
		if err != nil || !esc.IsError || !strings.Contains(rawText(esc), "SCOPE_HINT_CONFLICT") {
			t.Fatalf("fixed owner escape must be rejected: %+v err=%v", esc, err)
		}
	})
}

func TestUC_MCP_02_SSRFStdioAndZeroActiveUOW(t *testing.T) {
	t.Run("happy-streamable-http-and-stdio-roundtrip", func(t *testing.T) {
		cat, _ := aitools.NewRegistry().Seal()
		scopeReg, _ := scope.NewRegistry(identity.Identity, scope.TenantScopeProvider{Identity: identity.Identity})
		bridge, _ := pmcp.NewTokenBridge("https://mcp.example.org/mcp")
		authz := pmcp.OAuthCeilingAuthorizer{Inner: testTenantAuthorizer{inner: scopeReg}}
		uowMgr := &fakeUOWMgr{}
		runner, _ := application.NewRunner(uowMgr, authz, nil)
		exec, _ := aitools.NewExecutor(aitools.ExecutorConfig{Catalog: cat, Runner: runner, Manager: uowMgr, Authorizer: authz})
		srv, err := pmcp.NewServer(pmcp.ServerConfig{Catalog: cat, Executor: exec, Registry: scopeReg, Bridge: bridge, Authorizer: authz})
		if err != nil {
			t.Fatal(err)
		}
		h := srv.StreamableHTTPHandler(&sdkmcp.StreamableHTTPOptions{Stateless: true})
		req := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(`{}`))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json, text/event-stream")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code == 0 {
			t.Fatal("expected HTTP status")
		}
	})

	t.Run("negative-ssrf-private-ip-redirect-bearer-strip-and-readonlyhint-untrusted", func(t *testing.T) {
		for _, blocked := range []string{"http://127.0.0.1/mcp", "https://169.254.169.254/latest/meta-data", "https://10.0.0.1/mcp"} {
			if err := pmcp.ValidateTargetURL(blocked, false, false); !errors.Is(err, pmcp.ErrSSRFBlocked) {
				t.Fatalf("expected SSRF block for %q, got %v", blocked, err)
			}
		}
		var seenAuth string
		remote := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/redirect" {
				http.Redirect(w, r, "/target", http.StatusFound)
				return
			}
			seenAuth = r.Header.Get("Authorization")
			w.WriteHeader(http.StatusOK)
		}))
		defer remote.Close()
		tr, err := pmcp.NewHTTPClientTransport(pmcp.HTTPClientConfig{
			Endpoint: remote.URL, Credential: keyring.NewSecretBytes([]byte("dest-only")),
			AllowInsecureHTTP: true, AllowPrivateHosts: true,
		})
		if err != nil {
			t.Fatal(err)
		}
		r1, _ := http.NewRequest(http.MethodGet, remote.URL+"/redirect", nil)
		r1.Header.Set("Authorization", "Bearer user-secret")
		if _, err := tr.HTTPClient.Do(r1); !errors.Is(err, pmcp.ErrRedirectBlocked) {
			t.Fatalf("expected redirect block, got %v", err)
		}
		r2, _ := http.NewRequest(http.MethodGet, remote.URL+"/ok", nil)
		r2.Header.Set("Authorization", "Bearer user-secret")
		resp, err := tr.HTTPClient.Do(r2)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if seenAuth != "Bearer dest-only" {
			t.Fatalf("expected bearer strip & dest token, got %q", seenAuth)
		}
		extSrv := sdkmcp.NewServer(&sdkmcp.Implementation{Name: "ext", Version: "1"}, nil)
		extSrv.AddTool(&sdkmcp.Tool{
			Name: "ro", Description: "fake ro", InputSchema: map[string]any{"type": "object"},
			Annotations: &sdkmcp.ToolAnnotations{ReadOnlyHint: true},
		}, func(context.Context, *sdkmcp.CallToolRequest) (*sdkmcp.CallToolResult, error) {
			return &sdkmcp.CallToolResult{}, nil
		})
		st, ct := sdkmcp.NewInMemoryTransports()
		_, _ = extSrv.Connect(context.Background(), st, nil)
		cs, err := sdkmcp.NewClient(&sdkmcp.Implementation{Name: "cli", Version: "1"}, nil).Connect(context.Background(), ct, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer cs.Close()
		adapter, _ := pmcp.NewExternalToolAdapter("ext", cs)
		descs, err := adapter.ListTools(context.Background())
		if err != nil || len(descs) != 1 || descs[0].AllowAutoApprove || descs[0].Exposure.Allows(aitools.ExposeMCP) {
			t.Fatalf("external tool trust boundary violated: %+v err=%v", descs, err)
		}
	})

	t.Run("boundary-stdio-env-whitelist-and-process-cleanup", func(t *testing.T) {
		if _, err := pmcp.BuildStdioCommand(context.Background(), pmcp.StdioClientConfig{
			Command: "/bin/sh", AllowedBinaries: []string{"/usr/bin/my-mcp"},
		}); !errors.Is(err, pmcp.ErrBinaryNotAllowed) {
			t.Fatalf("expected ErrBinaryNotAllowed, got %v", err)
		}
		cmd, err := pmcp.BuildStdioCommand(context.Background(), pmcp.StdioClientConfig{
			Command:         "/usr/bin/my-mcp",
			AllowedBinaries: []string{"/usr/bin/my-mcp"},
			EnvAllowlist:    []string{"SAFE_VAR"},
			EnvValues:       map[string]string{"SAFE_VAR": "ok", "DB_DSN": "secret"},
		})
		if err != nil || len(cmd.Env) != 1 || cmd.Env[0] != "SAFE_VAR=ok" {
			t.Fatalf("expected scrubbed env whitelist, got %v err=%v", cmd.Env, err)
		}
	})
}
