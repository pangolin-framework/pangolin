// Package oidcserver mounts one tenant's OpenID Provider. The host owns TLS,
// tenant registration, access policy, shared services and rate limiting.
package oidcserver

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"mime"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"

	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/modules/oidcserver/interactionui"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/platform/audit"
	"github.com/pangolin-framework/pangolin/security/keyring"
	"github.com/pangolin-framework/pangolin/security/scope"
)

type Store interface {
	Delete(context.Context, string, string, int64) (bool, error)
	Lock(context.Context, string, string) error
	Read(context.Context, string, string) ([]byte, int64, error)
	Write(context.Context, string, string, int64, []byte) error
	IDs(context.Context, string, string, int) ([]string, error)
}

type Auditor interface {
	Record(context.Context, audit.Record) error
}

// Access is evaluated in the admitted tenant. For management operations the
// caller comes from scope.Current, never from form or JSON fields.
type Access struct {
	Action, Resource, ClientID, Subject, Scopes string
	Owner                                       scope.ScopeRef
}

// Mapping supplies a namespaced ID Token claim from a trusted host policy.
// Resolve must recheck current owner membership and never return credentials.
type Mapping struct {
	Scope   string
	Resolve func(context.Context, Access) ([]string, error)
}

type Config struct {
	ACR                                                    ACRProvider
	UserInfo                                               UserInfoClaimsProvider
	Owners                                                 map[string]OwnerPolicy
	Brand                                                  interactionui.Brand
	Lifetimes                                              Lifetimes
	AuditReader                                            AuditReader
	DCR                                                    *DCRConfig
	MCP                                                    *MCPConfig
	Sessions                                               SessionResolver
	Authentication                                         AuthenticationProvider
	RequireMFA                                             bool
	Mappings                                               map[string]Mapping
	Tenant, Issuer, Product, UserAudience, ServiceAudience string
	Scopes                                                 []string
	Clock                                                  clock.Clock
	Keys                                                   keyring.KeyRing
	Identity                                               Identity
	UOW                                                    uow.UnitOfWorkManager
	Store                                                  Store
	Audit                                                  Auditor
	// SecurityLog receives redacted rejections outside the request UOW.
	// A failed sink never rolls back a committed refresh-family revocation.
	SecurityLog interface {
		Write(context.Context, audit.Record) error
	}
	UI        interactionui.InteractionUI
	Authorize func(context.Context, Access) error
	// Append must enqueue, never publish directly. It runs in the same UOW.
	Append func(context.Context, audit.Record) error
}

type Server struct {
	acrs               []string
	nameEnabled        bool
	cfg                Config
	host, path, origin string
}

var identifier = regexp.MustCompile(`^[A-Za-z0-9_-]{1,80}$`)
var invalid = errors.New("oidc: invalid configuration or input")

func digest(v string) string { return fmt.Sprintf("%x", sha256.Sum256([]byte(v))) }

func New(ctx context.Context, c Config) (*Server, error) {
	if c.Sessions == nil {
		c.Sessions = OPSession{}
	}
	if c.Authentication == nil {
		c.Authentication = LocalAuthentication{}
	}
	u, e := url.Parse(c.Issuer)
	if e != nil || !identifier.MatchString(c.Tenant) || !validIssuer(c.Issuer) || c.Issuer != "https://"+u.Host+"/t/"+c.Tenant || c.Product == "" || c.Clock == nil || c.Keys == nil || c.Identity == nil || c.UOW == nil || c.Store == nil || c.Audit == nil || c.Authorize == nil || !validAudiences(c.UserAudience, c.ServiceAudience) {
		return nil, invalid
	}
	c.Brand, e = c.Brand.Normalize()
	if e != nil {
		return nil, e
	}
	if e := c.Lifetimes.normalize(); e != nil {
		return nil, e
	}
	if e := c.extensions(); e != nil {
		return nil, e
	}
	c.Scopes = slices.Clone(c.Scopes)
	c.Mappings = maps.Clone(c.Mappings)
	c.Owners = maps.Clone(c.Owners)
	for client, p := range c.Owners {
		if !validClientID(client) || scope.Validate(p.Ref) != nil || p.Ref.TenantID != c.Tenant || p.Ref.Kind == "tenant" || p.Membership == nil || p.Permissions == nil || strings.TrimSpace(p.Permission) == "" {
			return nil, invalid
		}
	}
	for name, m := range c.Mappings {
		if !strings.HasPrefix(name, "pg_") || !identifier.MatchString(name) || !slices.Contains(c.Scopes, m.Scope) || m.Resolve == nil {
			return nil, invalid
		}
	}
	if len(c.Scopes) > 0 && !validScopes(c.Scopes) || slices.Contains(c.Scopes, "openid") {
		return nil, invalid
	}
	s := &Server{cfg: c, host: u.Host, path: u.Path, origin: "https://" + u.Host}
	if err := s.initClaims(); err != nil {
		return nil, err
	}
	if _, e = s.keys(ctx); e != nil {
		return nil, e
	}
	return s, nil
}

func (s *Server) record(ctx context.Context, action, id string) error {
	sc, ok := uow.Current(ctx)
	if !ok {
		return uow.ErrRequired
	}
	r := audit.Record{Action: "oidc." + action, Resource: digest(id), Trace: sc.ID(), Result: "recorded"}
	if e := s.cfg.Audit.Record(ctx, r); e != nil {
		return e
	}
	if s.cfg.Append != nil {
		return s.cfg.Append(ctx, r)
	}
	return nil
}

func load[T any](ctx context.Context, db Store, kind, id string) (T, int64, error) {
	var v T
	raw, rev, e := db.Read(ctx, kind, id)
	if e == nil && rev != 0 {
		e = json.Unmarshal(raw, &v)
	}
	return v, rev, e
}

func save(ctx context.Context, db Store, kind, id string, rev int64, v any) error {
	data, e := json.Marshal(v)
	if e != nil {
		return e
	}
	return db.Write(ctx, kind, id, rev, data)
}

const maxResponse = 1 << 20

type response struct {
	logoutError interactionui.LogoutError
	header      http.Header
	status      int
	body        bytes.Buffer
	failed      error
}

func (w *response) Header() http.Header { return w.header }

func (w *response) WriteHeader(code int) {
	if w.status == 0 {
		w.status = code
	}
}

func (w *response) Write(b []byte) (int, error) {
	w.WriteHeader(200)
	if len(b) > maxResponse-w.body.Len() {
		w.failed = errors.New("oidc: response too large")
		return 0, w.failed
	}
	return w.body.Write(b)
}

func (w *response) flush(out http.ResponseWriter) {
	for k, v := range w.header {
		out.Header()[k] = v
	}
	if w.status != 0 {
		out.WriteHeader(w.status)
	}
	_, _ = out.Write(w.body.Bytes())
}

func unavailable(w http.ResponseWriter) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(503)
	_, _ = io.WriteString(w, `{"error":"temporarily_unavailable"}`)
}

var routes = map[string]string{
	"/external/callback":                "GET",
	"/.well-known/openid-configuration": "GET",
	"/jwks":                             "GET",
	"/authorize":                        "GET POST",
	"/authorize/":                       "POST",
	"/token":                            "POST",
	"/introspect":                       "POST",
	"/revoke":                           "POST",
	"/userinfo":                         "GET POST",
	"/logout":                           "GET POST",
	"/logout/":                          "POST",
}

func (s *Server) bind(ctx context.Context) (context.Context, error) {
	return scope.NewTenantResolver(func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{Kind: "service", ID: "oidcserver"}, s.cfg.Tenant, true
	}).Bind(ctx, scope.ScopeRef{TenantID: s.cfg.Tenant, Kind: "tenant", ID: s.cfg.Tenant})
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Referrer-Policy", "no-referrer")
	if r.TLS == nil || r.Host != s.host || r.URL.EscapedPath() != r.URL.Path {
		http.NotFound(w, r)
		return
	}
	if r.URL.Path == "/.well-known/oauth-authorization-server"+s.path {
		r = r.Clone(r.Context())
		r.URL.Path = s.path + "/.well-known/openid-configuration"
	}
	if !strings.HasPrefix(r.URL.Path, s.path+"/") {
		http.NotFound(w, r)
		return
	}
	path := strings.TrimPrefix(r.URL.Path, s.path)
	if path == "/login.css" && r.Method == "GET" {
		style, ok := s.cfg.UI.(interactionui.StylesheetProvider)
		if !ok {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/css; charset=utf-8")
		_, _ = io.WriteString(w, style.Stylesheet())
		return
	}
	if path == "/register" {
		if _, ok := uow.Current(r.Context()); ok {
			unavailable(w)
			return
		}
		ctx, err := s.bind(r.Context())
		if err != nil {
			unavailable(w)
			return
		}
		s.register(ctx, w, r)
		return
	}
	// Keep the provider's continuation path while binding the public form
	// endpoint to the pending second-factor step.
	factorEndpoint := strings.HasPrefix(path, "/authorize/") && strings.HasSuffix(path, "/mfa")
	if factorEndpoint {
		path = strings.TrimSuffix(path, "/mfa")
		if !identifier.MatchString(strings.TrimPrefix(path, "/authorize/")) {
			http.NotFound(w, r)
			return
		}
	}
	route := path
	for _, prefix := range []string{"/authorize/", "/logout/"} {
		if strings.HasPrefix(path, prefix) && identifier.MatchString(strings.TrimPrefix(path, prefix)) {
			route = prefix
		}
	}
	methods, ok := routes[route]
	if !ok || route == path && strings.HasSuffix(route, "/") {
		http.NotFound(w, r)
		return
	}
	if !slices.Contains(strings.Fields(methods), r.Method) {
		w.Header().Set("Allow", methods)
		w.WriteHeader(405)
		return
	}
	if _, ok := uow.Current(r.Context()); ok {
		unavailable(w)
		return
	}
	if len(r.URL.RawQuery) > 16384 {
		w.WriteHeader(414)
		return
	}
	r = r.Clone(r.Context())
	if r.Method == "POST" {
		if (route == "/authorize/" || strings.HasPrefix(route, "/logout")) && (len(r.Header.Values("Origin")) != 1 || r.Header.Get("Origin") != s.origin) {
			w.WriteHeader(403)
			return
		}
		kind, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
		if kind != "application/x-www-form-urlencoded" && route != "/userinfo" {
			w.WriteHeader(415)
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
	}
	if e := r.ParseForm(); e != nil {
		w.WriteHeader(400)
		return
	}
	for _, values := range r.Form {
		if len(values) != 1 {
			w.WriteHeader(400)
			return
		}
	}
	if r.Method == "POST" && r.URL.RawQuery != "" || len(r.Header.Values("Authorization")) > 1 {
		w.WriteHeader(400)
		return
	}
	if route == "/userinfo" {
		if r.Form.Has("access_token") {
			// ParseForm populates PostForm only for form-encoded POSTs here.
			// Normalize a single RFC 6750 §2.2 credential on the cloned request.
			token := r.PostForm.Get("access_token")
			if token == "" || len(r.Header.Values("Authorization")) != 0 || strings.IndexFunc(token, func(r rune) bool { return r <= ' ' || r > '~' }) >= 0 {
				protocolError(w, 400, "invalid_request")
				return
			}
			r.Header.Set("Authorization", "Bearer "+token)
			r.PostForm.Del("access_token")
			r.Form.Del("access_token")
		}
		fields := strings.Fields(r.Header.Get("Authorization"))
		if len(fields) != 2 || !strings.EqualFold(fields[0], "Bearer") {
			w.Header().Set("WWW-Authenticate", "Bearer")
			protocolError(w, 401, "invalid_token")
			return
		}
	}
	if route == "/token" || route == "/introspect" || route == "/revoke" {
		// Reject unsupported assertions and ambiguous authentication before
		// touching a code, token, or grant. Public clients have no secret.
		if r.PostForm.Has("client_assertion") || r.PostForm.Has("client_assertion_type") || r.PostForm.Has("client_secret") && (len(r.Header.Values("Authorization")) != 0 || route != "/token" || r.PostForm.Get("client_secret") == "" || r.PostForm.Get("client_id") == "") {
			protocolError(w, 400, "invalid_request")
			return
		}
	}
	r.URL.Path = path
	if path == "/.well-known/openid-configuration" {
		r.URL.Path += s.path
	}
	ctx, e := s.bind(r.Context())
	if e != nil {
		unavailable(w)
		return
	}
	var resume continuation
	if route == "/authorize/" && r.PostForm.Has("provider") {
		if factorEndpoint {
			w.WriteHeader(400)
			return
		}
		s.beginExternal(ctx, w, r)
		return
	}
	if route == "/external/callback" {
		resume, e = s.completeExternal(ctx, r)
		if e != nil {
			w.WriteHeader(403)
			return
		}
		// Only the verified local session reaches the continuation. Drop
		// the upstream callback parameters before invoking the provider.
		route = "/authorize/"
		r.URL.Path, r.URL.RawQuery = route+resume.id, ""
		r.Method, r.RequestURI, r.Body, r.ContentLength = "POST", r.URL.Path, http.NoBody, 0
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		r.Form, r.PostForm = url.Values{}, url.Values{}
	}
	mode := uow.ReadWrite
	if route == "/jwks" || route == "/.well-known/openid-configuration" || route == "/userinfo" || route == "/introspect" {
		mode = uow.ReadOnly
	}
	out := &response{header: make(http.Header)}
	var incident audit.Record
	e = s.cfg.UOW.Within(ctx, uow.Options{Mode: mode}, func(c context.Context) error {
		a := &adapter{Server: s, versions: map[string]int64{}, route: route, resume: resume, factorEndpoint: factorEndpoint}
		defer func() {
			if a.incident != "" {
				sc, _ := uow.Current(c)
				incident = audit.Record{Action: "oidc." + a.incident, Resource: digest(a.caller), Trace: sc.ID(), Result: "denied"}
			}
		}()
		if err := a.handle(c, out, r.WithContext(c)); err != nil {
			return err
		}
		if a.failure != nil {
			return a.failure
		}
		if out.failed != nil {
			return out.failed
		}
		if out.status >= 500 || out.status == 0 {
			return errors.New("oidc: provider failed")
		}
		return nil
	})
	if incident.Action != "" && s.cfg.SecurityLog != nil {
		e = errors.Join(e, s.cfg.SecurityLog.Write(ctx, incident))
	}
	if e != nil {
		unavailable(w)
		return
	}
	if route == "/.well-known/openid-configuration" && out.status == 200 {
		if e = s.discovery(out); e != nil {
			unavailable(w)
			return
		}
	}
	if (route == "/authorize" || route == "/authorize/" || route == "/logout/" || route == "/logout") && (out.status == http.StatusBadRequest || out.status == http.StatusForbidden) && s.cfg.UI != nil && strings.Contains(r.Header.Get("Accept"), "text/html") {
		body, err := s.cfg.UI.Render(r.Context(), interactionui.View{Product: s.cfg.Product, Brand: s.cfg.Brand, Step: "error", LogoutError: out.logoutError, Action: s.path + "/", Style: s.path + "/login.css"})
		if err != nil || len(body) == 0 || len(body) > maxResponse {
			unavailable(w)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Content-Security-Policy", "default-src 'none'; img-src 'self'; style-src 'self'; form-action 'none'; frame-ancestors 'none'; base-uri 'none'")
		w.WriteHeader(out.status)
		_, _ = w.Write(body)
		return
	}
	if _, hasNav := s.cfg.UI.(interactionui.Navigator); hasNav && (route == "/authorize/" || route == "/logout/") && out.status == http.StatusSeeOther && out.header.Get("Location") != "" && r.Header.Get("Sec-Fetch-Mode") == "navigate" {
		for _, v := range out.header.Values("Set-Cookie") {
			w.Header().Add("Set-Cookie", v)
		}
		if browserReturn(w, r, s.cfg.UI, out.header.Get("Location")) {
			return
		}
	}
	if route == "/jwks" {
		out.header.Set("Cache-Control", "no-store")
	}
	out.flush(w)
}
