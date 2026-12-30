package oidcserver

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/security/scope"
	web "github.com/pangolin-framework/pangolin/transport/http"
	"golang.org/x/oauth2"
)

type Client struct {
	IncludeTenantID bool     `json:"includeTenantID,omitempty"`
	UserInfoClaims  []string `json:"userInfoClaims,omitempty"`
	// ReuseConsent permits prompt=none for an exact, still-active local approval.
	ReuseConsent            bool     `json:"reuseConsent,omitempty"`
	TokenEndpointAuthMethod string   `json:"tokenEndpointAuthMethod,omitempty"`
	Resource                string   `json:"resource,omitempty"`
	CodeOnly                bool     `json:"codeOnly,omitempty"`
	ID                      string   `json:"id"`
	Name                    string   `json:"name"`
	Kind                    string   `json:"kind"`
	RedirectURIs            []string `json:"redirectUris,omitempty"`
	LogoutURIs              []string `json:"postLogoutRedirectUris,omitempty"`
	Scopes                  []string `json:"scopes"`
	Claims                  []string `json:"claims,omitempty"`
	Revision                int64    `json:"revision"`
	Disabled                bool     `json:"disabled"`
}

type clientRecord struct {
	Client Client
	Digest string
}

type consent struct {
	IncludeTenantID         bool
	UserInfoClaims          []string
	Binding                 string
	ExpiresAt               int64
	Owner                   scope.ScopeRef
	Client, Subject, Scopes string
	Revoked                 bool
}

type sessionLink struct {
	ExpiresAt        int64 `json:"expires_at,omitempty"`
	Subject, Session string
	Revoked          bool
}

func (s *Server) endSession(ctx context.Context, id string, rev int64) error {
	item, v, e := load[sessionLink](ctx, s.cfg.Store, "session", id)
	if e != nil {
		return e
	}
	if v == 0 {
		return missing
	}
	if rev != v || item.Revoked {
		return conflict
	}
	if e = s.cfg.Identity.RevokeSession(ctx, s.cfg.Tenant, item.Subject, item.Session); e != nil {
		return e
	}
	item.Revoked = true
	if e = save(ctx, s.cfg.Store, "session", id, v, item); e != nil {
		return e
	}
	return dropSubjectIndex(ctx, s.cfg.Store, "sub_session", item.Subject, id)
}

type receipt struct {
	ExpiresAt int64  `json:"expires_at,omitempty"`
	ID        string `json:"operationId"`
	Action    string `json:"action"`
	Resource  string `json:"resource"`
	Revision  int64  `json:"revision"`
	Actor     string `json:"actor"`
}

func (s *Server) validClient(c Client) bool {
	if len(c.UserInfoClaims) > 0 && (!s.nameEnabled || !slices.Equal(c.UserInfoClaims, []string{"name"})) {
		return false
	}
	if (c.ReuseConsent || c.IncludeTenantID || len(c.UserInfoClaims) > 0) && (c.Kind == "service" || c.Resource != "") {
		return false
	}
	if method := c.TokenEndpointAuthMethod; method != "" && !(c.Kind == "confidential" && (method == "client_secret_basic" || method == "client_secret_post")) {
		return false
	}
	if !validClientID(c.ID) || strings.TrimSpace(c.Name) == "" || len(c.Name) > 160 || !validScopes(c.Scopes) {
		return false
	}
	for _, v := range c.Scopes {
		if v != "openid" && !slices.Contains(s.cfg.Scopes, v) {
			return false
		}
	}
	if c.Resource != "" {
		if s.cfg.MCP == nil || s.cfg.MCP.Resource != c.Resource || !subset(c.Scopes, s.cfg.MCP.Scopes) || len(c.Claims) != 0 || c.Kind == "service" {
			return false
		}
	}
	if c.Kind == "service" {
		if _, owned := s.cfg.Owners[c.ID]; owned {
			return false
		}
		return len(c.Claims) == 0 && len(c.RedirectURIs) == 0 && len(c.LogoutURIs) == 0 && !slices.Contains(c.Scopes, "openid")
	}
	seenClaims := map[string]bool{}
	for _, key := range c.Claims {
		m, exists := s.cfg.Mappings[key]
		if !exists || seenClaims[key] || !slices.Contains(c.Scopes, m.Scope) {
			return false
		}
		seenClaims[key] = true
	}
	if c.Kind != "public" && c.Kind != "confidential" || len(c.RedirectURIs) == 0 || c.Resource == "" && !slices.Contains(c.Scopes, "openid") {
		return false
	}
	for i, set := range [][]string{c.RedirectURIs, c.LogoutURIs} {
		seen := map[string]bool{}
		for _, raw := range set {
			if !validRedirect(raw) && !(i == 0 && c.Kind == "public" && strings.HasPrefix(c.ID, "dcr_") && loopback(raw)) || seen[raw] {
				return false
			}
			seen[raw] = true
		}
	}
	return true
}

// AdminSession authenticates the host's separate management session and
// verifies MFA and session-bound CSRF for writes before returning a binding.
type AdminSession func(*http.Request) (context.Context, error)

func (s *Server) Admin(origin string, session AdminSession) (http.Handler, error) {
	u, e := url.Parse(origin)
	if e != nil || u.Hostname() == "" || origin != "https://"+u.Host || session == nil {
		return nil, invalid
	}
	prefix := s.path + "/api/v1/oidc-admin/"
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		if r.TLS == nil || r.Host != u.Host || r.URL.EscapedPath() != r.URL.Path || !strings.HasPrefix(r.URL.Path, prefix) {
			http.NotFound(w, r)
			return
		}
		write := r.Method != "GET"
		if write {
			if r.Method != "POST" && r.Method != "PUT" {
				w.WriteHeader(405)
				return
			}
			if len(r.Header.Values("Origin")) != 1 || r.Header.Get("Origin") != origin {
				w.WriteHeader(403)
				return
			}
			mt, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
			if mt != "application/json" {
				w.WriteHeader(415)
				return
			}
			r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
		}
		if _, ok := uow.Current(r.Context()); ok {
			unavailable(w)
			return
		}
		ctx, e := session(r)
		if e != nil || ctx == nil {
			web.WriteError(w, r, web.NewProblemError(401, "UNAUTHENTICATED", e))
			return
		}
		b, valid := scope.Current(ctx)
		if !valid || b.Principal.Kind != "user" || b.Principal.ID == "" || b.Ref.Kind != "tenant" || b.Ref.TenantID != s.cfg.Tenant || b.Ref.ID != s.cfg.Tenant {
			web.WriteError(w, r, denied)
			return
		}
		if _, ok := uow.Current(ctx); ok {
			unavailable(w)
			return
		}
		mode := uow.ReadOnly
		if write {
			mode = uow.ReadWrite
		}
		var data []byte
		status := 200
		e = s.cfg.UOW.Within(ctx, uow.Options{Mode: mode}, func(c context.Context) error {
			if s.cfg.Authorize(c, Access{Action: "admin.access", Resource: s.cfg.Tenant}) != nil {
				return denied
			}
			result, e := s.manage(c, b.Principal.ID, r, strings.TrimPrefix(r.URL.Path, prefix))
			if e != nil {
				return e
			}
			if write && r.URL.Path == prefix+"clients" {
				status = 201
			}
			data, e = json.Marshal(result)
			if len(data) > maxResponse {
				return invalid
			}
			return e
		})
		if e != nil {
			web.WriteError(w, r, e)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = w.Write(data)
	}), nil
}

var (
	denied   = web.NewProblemError(403, "FORBIDDEN", nil)
	missing  = web.NewProblemError(404, "NOT_FOUND", nil)
	conflict = web.NewProblemError(409, "REVISION_CONFLICT", nil)
	bad      = web.NewProblemError(422, "INVALID_INPUT", nil)
)

func decode(r *http.Request, v any) error {
	d := json.NewDecoder(r.Body)
	d.DisallowUnknownFields()
	if d.Decode(v) != nil || !errors.Is(d.Decode(new(any)), io.EOF) {
		return bad
	}
	return nil
}

func (s *Server) manage(ctx context.Context, actor string, r *http.Request, path string) (any, error) {
	db := s.cfg.Store
	allowed := func(action, id string) bool { return s.cfg.Authorize(ctx, Access{Action: action, Resource: id}) == nil }
	parts := strings.Split(path, "/")
	id := ""
	if len(parts) > 1 {
		id = parts[1]
		if !identifier.MatchString(id) {
			return nil, missing
		}
	}
	if r.Method == "GET" {
		switch path {
		case "capabilities":
			var ops []string
			for _, a := range []string{"client.read", "client.create", "client.policy", "client.edit", "client.disable", "client.enable", "client.rotate-secret", "grant.read", "grant.revoke", "session.read", "session.revoke", "consent.read", "consent.revoke", "issuer.read", "audit.read"} {
				if (a != "audit.read" || s.cfg.AuditReader != nil) && allowed(a, "") {
					ops = append(ops, a)
				}
			}
			return map[string]any{"operations": ops, "pageSize": 50, "maxBodyBytes": 65536, "clientKinds": []string{"public", "confidential", "service"}, "dcr": s.cfg.DCR != nil, "mcp": s.cfg.MCP != nil}, nil
		case "issuer", "keys", "scopes", "audiences", "claim-mappings":
			if !allowed("issuer.read", "") {
				return nil, denied
			}
			switch path {
			case "claim-mappings":
				mappings := map[string]string{}
				for key, m := range s.cfg.Mappings {
					mappings[key] = m.Scope
				}
				return mappings, nil
			case "keys":
				return s.cfg.Keys.List(ctx, "oidc."+s.cfg.Tenant)
			case "scopes":
				return append([]string{"openid"}, s.cfg.Scopes...), nil
			case "audiences":
				return []string{s.cfg.UserAudience, s.cfg.ServiceAudience}, nil
			}
			return map[string]string{"issuer": s.cfg.Issuer}, nil
		case "audit":
			return s.auditEvents(ctx, r, allowed)
		case "clients", "grants", "sessions", "consents":
			kind := map[string]string{"clients": "client", "grants": "grant", "sessions": "session", "consents": "consent"}[path]
			action := strings.TrimSuffix(path, "s") + ".read"
			if !allowed(action, "") {
				return nil, denied
			}
			after := r.URL.Query().Get("after")
			if after != "" && !identifier.MatchString(after) {
				return nil, bad
			}
			ids, e := db.IDs(ctx, kind, after, 51)
			if e != nil {
				return nil, e
			}
			items := []any{}
			next := ""
			if len(ids) > 50 {
				next = ids[49]
				ids = ids[:50]
			}
			for _, key := range ids {
				if !allowed(action, key) {
					continue
				}
				switch kind {
				case "session":
					link, v, e := load[sessionLink](ctx, db, kind, key)
					if e != nil {
						return nil, e
					}
					active := !link.Revoked && s.cfg.Identity.CheckSession(ctx, s.cfg.Tenant, link.Subject, link.Session) == nil
					items = append(items, map[string]any{"id": key, "revision": v, "active": active})
				case "consent":
					item, v, e := load[consent](ctx, db, kind, key)
					if e != nil {
						return nil, e
					}
					summary := map[string]any{"id": key, "revision": v, "clientId": item.Client, "scope": item.Scopes, "revoked": item.Revoked, "expiresAt": item.ExpiresAt, "includeTenantID": item.IncludeTenantID}
					if len(item.UserInfoClaims) > 0 {
						summary["userInfoClaims"] = item.UserInfoClaims
					}
					items = append(items, summary)
				case "client":
					entry, _, e := load[clientRecord](ctx, db, kind, key)
					if e != nil {
						return nil, e
					}
					items = append(items, entry.Client)
				case "grant":
					entry, e := s.grantSummary(ctx, key)
					if e != nil {
						return nil, e
					}
					items = append(items, entry)
				}
			}
			return map[string]any{"items": items, "next": next}, nil
		}
		if len(parts) != 2 {
			return nil, missing
		}
		switch parts[0] {
		case "operations":
			op, v, e := load[receipt](ctx, db, "operation", id)
			if e != nil {
				return nil, e
			}
			if v == 0 || op.Actor != actor || !allowed(op.Action, op.Resource) {
				return nil, missing
			}
			op.ExpiresAt = 0
			return op, nil
		case "clients":
			if !allowed("client.read", id) {
				return nil, denied
			}
			entry, v, e := load[clientRecord](ctx, db, "client", id)
			if e != nil {
				return nil, e
			}
			if v == 0 {
				return nil, missing
			}
			return entry.Client, nil
		}
		return nil, missing
	}
	var edit Client
	action := ""
	switch {
	case path == "clients" && r.Method == "POST":
		if decode(r, &edit) != nil || !s.validClient(edit) || edit.Revision != 0 || edit.Disabled {
			return nil, bad
		}
		id = edit.ID
		action = "client.create"
	case parts[0] == "clients" && len(parts) == 2 && r.Method == "PUT":
		if decode(r, &edit) != nil || !s.validClient(edit) || edit.ID != id {
			return nil, bad
		}
		action = "client.edit"
	case len(parts) == 3 && r.Method == "POST":
		switch parts[0] + "/" + parts[2] {
		case "clients/rotate-secret", "clients/disable", "clients/enable":
			action = "client." + parts[2]
		case "grants/revoke":
			action = "grant.revoke"
		case "sessions/revoke":
			action = "session.revoke"
		case "consents/revoke":
			action = "consent.revoke"
		default:
			return nil, missing
		}
		var input struct {
			Revision int64 `json:"revision"`
		}
		if decode(r, &input) != nil {
			return nil, bad
		}
		edit.Revision = input.Revision
	default:
		return nil, missing
	}
	if !allowed(action, id) {
		return nil, denied
	}
	sc, _ := uow.Current(ctx)
	op := receipt{s.cfg.Clock.Now().Unix() + 30*86400, sc.ID(), action, id, edit.Revision + 1, actor}
	out := map[string]any{"operationId": op.ID, "revision": op.Revision}
	if action == "grant.revoke" || action == "session.revoke" || action == "consent.revoke" {
		if e := s.revoke(ctx, id, edit.Revision, action); e != nil {
			return nil, e
		}
	} else {
		if e := db.Lock(ctx, "client", id); e != nil {
			return nil, e
		}
		entry, v, e := load[clientRecord](ctx, db, "client", id)
		if e != nil {
			return nil, e
		}
		if v != edit.Revision {
			return nil, conflict
		}
		if action != "client.create" && v == 0 {
			return nil, missing
		}
		switch action {
		case "client.edit":
			if entry.Client.Kind != edit.Kind || entry.Client.Disabled != edit.Disabled {
				return nil, bad
			}
			old := entry.Client
			if (old.IncludeTenantID != edit.IncludeTenantID || !slices.Equal(old.UserInfoClaims, edit.UserInfoClaims) || old.TokenEndpointAuthMethod != edit.TokenEndpointAuthMethod || old.ReuseConsent != edit.ReuseConsent || old.Resource != edit.Resource || old.CodeOnly != edit.CodeOnly || !slices.Equal(old.RedirectURIs, edit.RedirectURIs) || !slices.Equal(old.LogoutURIs, edit.LogoutURIs) || !slices.Equal(old.Claims, edit.Claims) || !slices.Equal(old.Scopes, edit.Scopes)) && !allowed("client.policy", id) {
				return nil, denied
			}
			entry.Client = edit
		case "client.disable", "client.enable":
			entry.Client.Disabled = action == "client.disable"
		case "client.create":
			if !allowed("client.policy", id) || edit.Kind != "public" && !allowed("client.rotate-secret", id) {
				return nil, denied
			}
			entry.Client = edit
			if entry.Client.Kind == "public" {
				break
			}
			fallthrough
		case "client.rotate-secret":
			if entry.Client.Kind == "public" {
				return nil, bad
			}
			secret := oauth2.GenerateVerifier()
			entry.Digest = digest(secret)
			out["clientSecret"] = secret
		}
		entry.Client.Revision = op.Revision
		if e := save(ctx, db, "client", id, v, entry); e != nil {
			return nil, e
		}
		if action == "client.create" {
			if e := s.ensureEmptyTenantSubjectIndex(ctx, db); e != nil {
				return nil, e
			}
		}
		out["client"] = entry.Client
	}
	if e := s.record(ctx, action, id); e != nil {
		return nil, e
	}
	if e := save(ctx, db, "operation", op.ID, 0, op); e != nil {
		return nil, e
	}
	return out, nil
}
