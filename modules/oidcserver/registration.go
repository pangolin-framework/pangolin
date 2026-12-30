package oidcserver

import (
	"context"
	"encoding/json"
	"io"
	"mime"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"github.com/pangolin-framework/pangolin/persistence/uow"
	"golang.org/x/oauth2"
)

// DCRConfig enables registration of public authorization-code clients only.
// Admit must enforce host admission and rate limits. MaxClients is a durable
// per-tenant budget for dynamic registrations, independent of admin clients.
type DCRConfig struct {
	Admit      func(context.Context, *http.Request) error
	MaxClients int
	Scopes     []string
	Resource   string
}

func subset(requested, allowed []string) bool {
	for _, v := range requested {
		if !slices.Contains(allowed, v) {
			return false
		}
	}
	return true
}

func (c *Config) extensions() error {
	if c.MCP != nil {
		m := *c.MCP
		u, err := url.Parse(m.Resource)
		if err != nil || !validIssuer(m.Resource) || u.Path == "" || u.Path == "/" || u.Path != u.EscapedPath() || strings.HasSuffix(u.Path, "/") || m.Resource == c.UserAudience || m.Resource == c.ServiceAudience || !validScopes(m.Scopes) || !subset(m.Scopes, c.Scopes) {
			return invalid
		}
		m.Scopes = slices.Clone(m.Scopes)
		c.MCP = &m
	}
	if c.DCR != nil {
		d := *c.DCR
		if d.Admit == nil || d.MaxClients < 1 || !validScopes(d.Scopes) {
			return invalid
		}
		if d.Resource != "" {
			if c.MCP == nil || c.MCP.Resource != d.Resource || !subset(d.Scopes, c.MCP.Scopes) {
				return invalid
			}
		} else if !slices.Contains(d.Scopes, "openid") || !subset(d.Scopes, append(slices.Clone(c.Scopes), "openid")) {
			return invalid
		}
		d.Scopes = slices.Clone(d.Scopes)
		c.DCR = &d
	}
	return nil
}

func loopback(raw string) bool {
	u, e := url.Parse(raw)
	return e == nil && u.Scheme == "http" && u.User == nil && u.Port() != "" && (u.Hostname() == "127.0.0.1" || u.Hostname() == "::1" || u.Hostname() == "localhost") && !strings.ContainsAny(raw, "# *\\\r\n\t")
}

func protocolError(w http.ResponseWriter, status int, code string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": code})
}

type registration struct {
	Redirect []string `json:"redirect_uris"`
	Name     string   `json:"client_name"`
	Grant    []string `json:"grant_types"`
	Response []string `json:"response_types"`
	Auth     string   `json:"token_endpoint_auth_method"`
	Scope    string   `json:"scope"`
}

func (s *Server) register(ctx context.Context, w http.ResponseWriter, r *http.Request) {
	d := s.cfg.DCR
	if d == nil {
		http.NotFound(w, r)
		return
	}
	if r.Method != "POST" {
		w.WriteHeader(405)
		return
	}
	media, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if media != "application/json" || r.URL.RawQuery != "" {
		protocolError(w, 400, "invalid_client_metadata")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
	if d.Admit(ctx, r) != nil {
		protocolError(w, 403, "access_denied")
		return
	}
	var reg registration
	dec := json.NewDecoder(r.Body)
	// Ignore unsupported descriptive metadata. No submitted URL is fetched.
	if dec.Decode(&reg) != nil || dec.Decode(new(any)) != io.EOF || reg.Auth != "" && reg.Auth != "none" || len(reg.Name) > 160 {
		protocolError(w, 400, "invalid_client_metadata")
		return
	}
	if reg.Grant == nil {
		reg.Grant = []string{"authorization_code"}
	}
	if reg.Response == nil {
		reg.Response = []string{"code"}
	}
	if !slices.Equal(reg.Response, []string{"code"}) || !validScopes(reg.Grant) || !slices.Contains(reg.Grant, "authorization_code") || !subset(reg.Grant, []string{"authorization_code", "refresh_token"}) {
		protocolError(w, 400, "invalid_client_metadata")
		return
	}
	if len(reg.Redirect) < 1 || len(reg.Redirect) > 10 {
		protocolError(w, 400, "invalid_redirect_uri")
		return
	}
	for _, v := range reg.Redirect {
		if !validRedirect(v) && !loopback(v) {
			protocolError(w, 400, "invalid_redirect_uri")
			return
		}
	}
	scopes := strings.Fields(reg.Scope)
	if reg.Scope == "" {
		scopes = slices.Clone(d.Scopes)
	}
	if strings.TrimSpace(reg.Name) == "" {
		reg.Name = "OAuth client"
	}
	c := Client{ID: "dcr_" + oauth2.GenerateVerifier(), Name: reg.Name, Kind: "public", RedirectURIs: reg.Redirect, Scopes: scopes, Revision: 1, Resource: d.Resource, CodeOnly: !slices.Contains(reg.Grant, "refresh_token")}
	if !subset(scopes, d.Scopes) || !s.validClient(c) {
		protocolError(w, 400, "invalid_client_metadata")
		return
	}
	e := s.cfg.UOW.Within(ctx, uow.Options{Mode: uow.ReadWrite}, func(tx context.Context) error {
		if s.cfg.Authorize(tx, Access{Action: "client.register", ClientID: c.ID, Resource: c.Resource, Scopes: strings.Join(scopes, " ")}) != nil {
			return denied
		}
		db := s.cfg.Store
		if e := db.Lock(tx, "quota", "dcr"); e != nil {
			return e
		}
		n, v, e := load[int](tx, db, "quota", "dcr")
		if e != nil {
			return e
		}
		if n >= d.MaxClients {
			return invalid
		}
		if e = save(tx, db, "quota", "dcr", v, n+1); e != nil {
			return e
		}
		if n == 0 {
			if e = s.ensureEmptyTenantSubjectIndex(tx, db); e != nil {
				return e
			}
		}
		if e = save(tx, db, "client", c.ID, 0, clientRecord{Client: c}); e != nil {
			return e
		}
		return s.record(tx, "client.register", c.ID)
	})
	if e != nil {
		unavailable(w)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(201)
	reg.Scope, reg.Auth = strings.Join(scopes, " "), "none"
	_ = json.NewEncoder(w).Encode(struct {
		registration
		ID     string `json:"client_id"`
		Issued int64  `json:"client_id_issued_at"`
	}{reg, c.ID, s.cfg.Clock.Now().Unix()})
}

func (s *Server) discovery(w *response) error {
	var doc map[string]any
	if err := json.Unmarshal(w.body.Bytes(), &doc); err != nil {
		return err
	}
	if s.cfg.DCR != nil {
		doc["registration_endpoint"] = s.cfg.Issuer + "/register"
	}
	doc["authorization_response_iss_parameter_supported"] = true
	// go-oidc copies all token methods to both endpoints. Neither accepts
	// public clients or form secrets under our endpoint policies.
	doc["introspection_endpoint_auth_methods_supported"] = []string{"client_secret_basic"}
	doc["revocation_endpoint_auth_methods_supported"] = []string{"client_secret_basic"}
	w.body.Reset()
	w.header.Del("Content-Length")
	return json.NewEncoder(w).Encode(doc)
}
