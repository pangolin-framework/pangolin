package oidcserver_test

import (
	"context"
	"encoding/json"
	"encoding/pem"
	"errors"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/auth"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/modelcontextprotocol/go-sdk/oauthex"
	op "github.com/pangolin-framework/pangolin/modules/oidcserver"
)

func exerciseMCP(t *testing.T, ctx context.Context, cfg op.Config) {
	t.Helper()
	mux := http.NewServeMux()
	srv := httptest.NewTLSServer(mux)
	defer srv.Close()
	hc := srv.Client()
	browser := &http.Client{Transport: hc.Transport, Jar: must(cookiejar.New(nil)), CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	cfg.Issuer = srv.URL + "/t/" + cfg.Tenant
	resource := srv.URL + "/mcp"
	var reject, deny atomic.Bool
	access := cfg.Authorize
	cfg.Authorize = func(c context.Context, a op.Access) error {
		if deny.Load() && a.Action == "mcp.access" {
			return errors.New("revoked")
		}
		return access(c, a)
	}
	cfg.MCP = &op.MCPConfig{Resource: resource, Scopes: []string{"api.read"}}
	cfg.DCR = &op.DCRConfig{Scopes: []string{"api.read"}, Resource: resource, MaxClients: 3, Admit: func(ctx context.Context, r *http.Request) error {
		if reject.Load() {
			return errors.New("denied")
		}
		return nil
	}}
	server := must(op.New(ctx, cfg))
	tools := mcp.NewServer(&mcp.Implementation{Name: "reports", Version: "1"}, nil)
	type args struct{}
	type result struct {
		User string `json:"user"`
	}
	var capturedGrant, capturedUser string
	mcp.AddTool(tools, &mcp.Tool{Name: "whoami"}, func(c context.Context, r *mcp.CallToolRequest, a args) (*mcp.CallToolResult, result, error) {
		info := auth.TokenInfoFromContext(c)
		if info == nil || info.UserID == "" {
			return nil, result{}, errors.New("no principal")
		}
		capturedUser = info.UserID
		capturedGrant, _ = info.Extra["grant_id"].(string)
		return nil, result{User: info.UserID}, nil
	})
	stream := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return tools }, &mcp.StreamableHTTPOptions{Stateless: true})
	mux.Handle("/", must(server.ProtectMCP(stream, "api.read")))
	check := func(method, target, body, kind, bearer string, want int) []byte {
		t.Helper()
		r := must(http.NewRequestWithContext(ctx, method, target, strings.NewReader(body)))
		if bearer != "" {
			r.Header.Set("Authorization", "Bearer "+bearer)
		}
		r.Header.Set("Content-Type", kind)
		res := must(hc.Do(r))
		defer res.Body.Close()
		data := must(io.ReadAll(res.Body))
		if res.StatusCode != want {
			t.Fatalf("MCP %s status %d want %d", r.URL.Path, res.StatusCode, want)
		}
		return data
	}
	register := cfg.Issuer + "/register"
	const j = "application/json"
	const form = "application/x-www-form-urlencoded"
	const good = `{"redirect_uris":["https://rp.example.org/cb"],"token_endpoint_auth_method":"none"}`
	{
		independent := cfg
		independent.MCP = nil
		if _, e := op.New(ctx, independent); e == nil {
			t.Fatal("MCP-bound DCR without MCP")
		}
		policy := *cfg.DCR
		policy.Resource = ""
		independent.DCR = &policy
		if _, e := op.New(ctx, independent); e == nil {
			t.Fatal("no openid scope")
		}
		policy.Scopes = []string{"openid"}
		policy.MaxClients = 0
		if _, e := op.New(ctx, independent); e == nil {
			t.Fatal("unbounded registration")
		}
		policy.MaxClients = 3
		only := must(op.New(ctx, independent))
		if _, e := only.ProtectMCP(stream, "api.read"); e == nil {
			t.Fatal("MCP unexpectedly enabled")
		}
		req := httptest.NewRequest("POST", register, strings.NewReader(good))
		req.Header.Set("Content-Type", j)
		out := httptest.NewRecorder()
		only.ServeHTTP(out, req)
		var v map[string]any
		ok(json.Unmarshal(out.Body.Bytes(), &v))
		if out.Code != 201 || v["client_id"] == nil || v["client_secret"] != nil || v["scope"] != "openid" {
			t.Fatal("DCR-only response")
		}
		independent = cfg
		independent.DCR = nil
		only = must(op.New(ctx, independent))
		out = httptest.NewRecorder()
		only.ServeHTTP(out, httptest.NewRequest("POST", register, nil))
		if out.Code != 404 {
			t.Fatal("DCR unexpectedly enabled")
		}
		out = httptest.NewRecorder()
		only.ServeHTTP(out, httptest.NewRequest("GET", cfg.Issuer+"/.well-known/openid-configuration", nil))
		if out.Code != 200 || strings.Contains(out.Body.String(), "registration_endpoint") {
			t.Fatal("advertised disabled registration")
		}
		independent.MCP = &op.MCPConfig{Resource: "http://wrong.test/mcp", Scopes: []string{"api.read"}}
		if _, e := op.New(ctx, independent); e == nil {
			t.Fatal("insecure MCP resource")
		}
	}
	check("GET", register, "", "", "", 405)
	check("POST", register, good, form, "", 400)
	check("POST", srv.URL+"/.well-known/oauth-protected-resource/mcp", "", "", "", 405)
	check("GET", resource+"?access_token=invalid", "", "", "", 400)
	reject.Store(true)
	check("POST", register, good, j, "", 403)
	reject.Store(false)
	for _, body := range []string{`{}`, `{"redirect_uris":["http://public.test/cb"]}`, `{"redirect_uris":["https://rp.test/#x"]}`, `{"redirect_uris":["https://rp.test/"],"grant_types":["client_credentials"]}`, `{"redirect_uris":["https://rp.test/"],"scope":"admin"}`, strings.Replace(good, "none", "client_secret_basic", 1)} {
		check("POST", register, body, j, "", 400)
	}
	check("GET", resource, "", "", "", 401)
	check("GET", resource, "", "", "bogus", 401)
	var clientID string
	fetch := func(ctx context.Context, in *auth.AuthorizationArgs) (*auth.AuthorizationResult, error) {
		u := must(url.Parse(in.URL))
		clientID = u.Query().Get("client_id")
		if u.Query().Get("resource") != resource || clientID == "" {
			return nil, errors.New("missing resource or client id")
		}
		wrong := u.Query()
		wrong.Set("resource", srv.URL+"/other")
		check("GET", cfg.Issuer+"/authorize?"+wrong.Encode(), "", "", "", 400)
		target := in.URL
		var fields url.Values
		for i := 0; i < 3; i++ {
			method := "GET"
			if fields != nil {
				method = "POST"
			}
			r := must(http.NewRequestWithContext(ctx, method, target, strings.NewReader(fields.Encode())))
			r.Header.Set("Accept", "application/json")
			r.Header.Set("Origin", srv.URL)
			r.Header.Set("Content-Type", form)
			res := must(browser.Do(r))
			data := must(io.ReadAll(res.Body))
			res.Body.Close()
			if res.StatusCode == 303 {
				q := must(res.Location()).Query()
				if q.Get("error") != "" {
					return nil, errors.New(q.Get("error"))
				}
				return &auth.AuthorizationResult{State: q.Get("state"), Code: q.Get("code"), Iss: q.Get("iss")}, nil
			}
			var view op.Interaction
			if json.Unmarshal(data, &view) != nil || view.Action == "" {
				return nil, errors.New("missing browser interaction")
			}
			target = srv.URL + view.Action
			fields = url.Values{"csrf": {view.CSRF}}
			if view.Step == "login" {
				fields.Set("username", "demo")
				fields.Set("password", "Test-only-3xy!")
			} else if view.Step == "consent" {
				fields.Set("decision", "allow")
			}
		}
		return nil, errors.New("no consent")
	}
	handler := must(auth.NewAuthorizationCodeHandler(&auth.AuthorizationCodeHandlerConfig{
		Client: hc, AuthorizationCodeFetcher: fetch, RequestRefreshToken: true,
		DynamicClientRegistrationConfig: &auth.DynamicClientRegistrationConfig{Metadata: &oauthex.ClientRegistrationMetadata{RedirectURIs: []string{"http://127.0.0.1:47231/cb"}, ClientName: "report-cli", TokenEndpointAuthMethod: "none", GrantTypes: []string{"authorization_code", "refresh_token"}}},
	}))
	session, err := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil).Connect(ctx, &mcp.StreamableClientTransport{Endpoint: resource, HTTPClient: hc, OAuthHandler: handler}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	reply := must(session.CallTool(ctx, &mcp.CallToolParams{Name: "whoami", Arguments: args{}}))
	if reply.IsError || reply.StructuredContent == nil {
		t.Fatal("missing MCP identity")
	}
	if capturedGrant == "" || capturedUser == "" {
		t.Fatalf("expected grant_id in TokenInfo.Extra, got grant=%q user=%q", capturedGrant, capturedUser)
	}
	if err := server.CheckMCPGrant(ctx, cfg.Tenant, clientID, capturedGrant, capturedUser, resource); err != nil {
		t.Fatalf("expected active grant to pass CheckMCPGrant, got %v", err)
	}
	if err := server.CheckMCPGrant(ctx, "wrong-tenant", clientID, capturedGrant, capturedUser, resource); err == nil {
		t.Fatal("wrong tenant must fail CheckMCPGrant")
	}
	if err := server.CheckMCPGrant(ctx, cfg.Tenant, clientID, capturedGrant, "wrong-user", resource); err == nil {
		t.Fatal("wrong subject must fail CheckMCPGrant")
	}
	token := must(must(handler.TokenSource(ctx)).Token())
	if token.RefreshToken == "" || token.Extra("id_token") != nil {
		t.Fatal("MCP grant")
	}
	if sdk := os.Getenv("OIDC_TEST_MCP_SDK"); sdk != "" {
		// Pass a short-lived bearer only through stdin. Trust only the added
		// fixture certificate, without disabling TLS verification.
		ca := filepath.Join(t.TempDir(), "mcp.pem")
		ok(os.WriteFile(ca, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw}), 0600))
		child, cancel := context.WithTimeout(ctx, 20*time.Second)
		defer cancel()
		cmd := exec.CommandContext(child, "node", "testdata/mcp-client.mjs", sdk, resource)
		cmd.Env = append(os.Environ(), "NODE_EXTRA_CA_CERTS="+ca)
		cmd.Stdin = strings.NewReader(token.AccessToken)
		out, err := cmd.Output()
		if err != nil || string(out) != "verified" {
			t.Fatalf("external MCP client failed: %v", err)
		}
		t.Log("external MCP client verified")
	}
	deny.Store(true)
	check("GET", resource, "", "", token.AccessToken, 403)
	deny.Store(false)
	refresh := url.Values{"grant_type": {"refresh_token"}, "client_id": {clientID}, "refresh_token": {token.RefreshToken}, "resource": {srv.URL + "/other"}}
	check("POST", cfg.Issuer+"/token", refresh.Encode(), form, "", 400)
	refresh.Set("resource", resource)
	var pair struct {
		Access string `json:"access_token"`
	}
	ok(json.Unmarshal(check("POST", cfg.Issuer+"/token", refresh.Encode(), form, "", 200), &pair))
	if pair.Access == "" {
		t.Fatal("missing rotated token")
	}
	check("POST", cfg.Issuer+"/token", refresh.Encode(), form, "", 400)
	check("GET", resource, "", "", pair.Access, 401)
	if err := server.CheckMCPGrant(ctx, cfg.Tenant, clientID, capturedGrant, capturedUser, resource); err == nil {
		t.Fatal("revoked grant after refresh replay must fail CheckMCPGrant")
	}
	check("POST", register, good, j, "", 201)
	check("POST", register, good, j, "", 503)
}
