package oidcserver

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"slices"
	"strings"

	jose "github.com/go-jose/go-jose/v4"
	"github.com/go-jose/go-jose/v4/jwt"
	"github.com/modelcontextprotocol/go-sdk/auth"
	"github.com/pangolin-framework/pangolin/persistence/uow"
)

// MCPGrantChecker performs a read-only liveness check on an OAuth grant issued
// for this tenant's MCP resource.
type MCPGrantChecker interface {
	CheckMCPGrant(ctx context.Context, tenant, clientID, grantID, subject, resource string) error
}

// CheckMCPGrant verifies in a detached read-only UOW that grantID remains
// active (not revoked), matches subject/resource, and belongs to an enabled
// client bound to this server's MCP resource.
func (s *Server) CheckMCPGrant(ctx context.Context, tenant, clientID, grantID, subject, resource string) error {
	if s == nil || s.cfg.MCP == nil || ctx == nil {
		return denied
	}
	if tenant != s.cfg.Tenant || resource != s.cfg.MCP.Resource ||
		strings.TrimSpace(clientID) == "" || strings.TrimSpace(grantID) == "" || strings.TrimSpace(subject) == "" {
		return denied
	}
	boundCtx, err := s.bind(uow.Detach(ctx))
	if err != nil {
		return err
	}
	return s.cfg.UOW.Within(boundCtx, uow.Options{Mode: uow.ReadOnly}, func(c context.Context) error {
		cl, v, e := load[clientRecord](c, s.cfg.Store, "client", clientID)
		if e != nil || v == 0 || cl.Client.Revision != v || cl.Client.Disabled || cl.Client.Resource != resource || !s.validClient(cl.Client) {
			return denied
		}
		a := adapter{Server: s, versions: map[string]int64{}, clients: map[string]Client{clientID: cl.Client}}
		grant, e := a.Grant(c, grantID)
		if e != nil || grant.Subject != subject || grant.RevokedAt != 0 || !slices.Equal([]string(grant.Resources), []string{resource}) {
			return denied
		}
		return nil
	})
}

var _ MCPGrantChecker = (*Server)(nil)

// MCPConfig describes one canonical HTTPS resource controlled by this tenant.
type MCPConfig struct {
	Resource string
	Scopes   []string
}

// ProtectMCP wraps the host's MCP HTTP handler and serves its RFC 9728
// metadata. Other paths are delegated to the tenant's OP. The host is still
// responsible for authorizing each tool invocation and its resource owner.
func (s *Server) ProtectMCP(next http.Handler, required ...string) (http.Handler, error) {
	m := s.cfg.MCP
	if m == nil || next == nil || !validScopes(required) || !subset(required, m.Scopes) {
		return nil, invalid
	}
	u, _ := url.Parse(m.Resource)
	meta := "/.well-known/oauth-protected-resource" + u.Path
	protected := auth.RequireBearerToken(s.verifyMCP, &auth.RequireBearerTokenOptions{ResourceMetadataURL: "https://" + u.Host + meta, Scopes: slices.Clone(required)})(next)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Host != u.Host || r.URL.Path != u.Path && r.URL.Path != meta {
			s.ServeHTTP(w, r)
			return
		}
		if r.TLS == nil || r.URL.Path != r.URL.EscapedPath() {
			http.NotFound(w, r)
			return
		}
		if r.URL.Path == meta {
			if r.Method != "GET" {
				w.WriteHeader(405)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{"resource": m.Resource, "authorization_servers": []string{s.cfg.Issuer}, "bearer_methods_supported": []string{"header"}, "scopes_supported": m.Scopes})
			return
		}
		if len(r.Header.Values("Authorization")) > 1 || r.URL.Query().Has("access_token") {
			w.WriteHeader(400)
			return
		}
		protected.ServeHTTP(w, r)
	}), nil
}

func (s *Server) verifyMCP(ctx context.Context, raw string, _ *http.Request) (*auth.TokenInfo, error) {
	if _, ok := uow.Current(ctx); ok || len(raw) > 16384 {
		return nil, auth.ErrInvalidToken
	}
	parsed, e := jwt.ParseSigned(raw, []jose.SignatureAlgorithm{jose.RS256})
	if e != nil || len(parsed.Headers) != 1 || parsed.Headers[0].ExtraHeaders["typ"] != "at+jwt" {
		return nil, auth.ErrInvalidToken
	}
	ctx, e = s.bind(ctx)
	if e != nil {
		return nil, auth.ErrInvalidToken
	}
	var info auth.TokenInfo
	e = s.cfg.UOW.Within(ctx, uow.Options{Mode: uow.ReadOnly}, func(c context.Context) error {
		keys, e := s.keys(c)
		if e != nil {
			return e
		}
		var claims struct {
			jwt.Claims
			Tenant string `json:"tenant_id"`
			Kind   string `json:"principal_kind"`
			Client string `json:"client_id"`
			Grant  string `json:"grant_id"`
			Scope  string `json:"scope"`
		}
		verified := false
		for _, key := range keys.Keys {
			if key.KeyID == parsed.Headers[0].KeyID && parsed.Claims(key.Public().Key, &claims) == nil {
				verified = true
				break
			}
		}
		resource := s.cfg.MCP.Resource
		if !verified || claims.Expiry == nil || claims.Subject == "" || claims.Tenant != s.cfg.Tenant || claims.Kind != "user" || len(claims.Audience) != 1 || claims.Audience[0] != resource || claims.ValidateWithLeeway(jwt.Expected{Issuer: s.cfg.Issuer, Time: s.cfg.Clock.Now()}, 0) != nil {
			return denied
		}
		cl, v, e := load[clientRecord](c, s.cfg.Store, "client", claims.Client)
		if e != nil || v == 0 || cl.Client.Revision != v || cl.Client.Disabled || cl.Client.Resource != resource || !s.validClient(cl.Client) {
			return denied
		}
		a := adapter{Server: s, versions: map[string]int64{}, clients: map[string]Client{claims.Client: cl.Client}}
		grant, e := a.Grant(c, claims.Grant)
		scopes := strings.Fields(claims.Scope)
		if e != nil || grant.Subject != claims.Subject || grant.RevokedAt != 0 || !slices.Equal([]string(grant.Resources), []string{resource}) || !subset(scopes, strings.Fields(grant.Scopes)) {
			return denied
		}
		if s.cfg.Authorize(c, Access{Action: "mcp.access", Owner: s.cfg.Owners[claims.Client].Ref, Resource: resource, Subject: claims.Subject, ClientID: claims.Client, Scopes: claims.Scope}) != nil {
			// A valid token with no effective scope produces the SDK's 403.
			scopes = nil
		}
		info = auth.TokenInfo{UserID: claims.Subject, Scopes: scopes, Expiration: claims.Expiry.Time(), Extra: map[string]any{"tenant": claims.Tenant, "client_id": claims.Client, "grant_id": claims.Grant, "owner": s.cfg.Owners[claims.Client].Ref}}
		return nil
	})
	if e != nil {
		return nil, auth.ErrInvalidToken
	}
	return &info, nil
}
