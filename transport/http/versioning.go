package http

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

// ErrInvalidVersion reports a malformed, duplicate, or conflicting API version
// or route registration.
var ErrInvalidVersion = errors.New("HTTP_INVALID_API_VERSION")

var apiVersionNamePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,31}$`)

// APIVersion declares one versioned API route group with optional RFC 9745
// Deprecation and RFC 8594 Sunset metadata.
type APIVersion struct {
	// Name is the version identifier (for example "v1" or "v2").
	Name string
	// Prefix is the URL path prefix (defaults to "/api/" + Name when empty).
	Prefix string
	// Deprecated marks every endpoint in this version as deprecated.
	Deprecated bool
	// DeprecatedAt optionally records the deprecation timestamp formatted as
	// RFC 9745 "@<unix-seconds>" in the Deprecation header.
	DeprecatedAt *time.Time
	// SunsetAt optionally records the planned retirement date formatted as
	// RFC 8594 HTTP-date (GMT) in the Sunset header.
	SunsetAt *time.Time
	// DeprecationLink optionally emits `Link: <url>; rel="deprecation"`.
	DeprecationLink string
	// SunsetLink optionally emits `Link: <url>; rel="sunset"`.
	SunsetLink string
}

// RouteMeta provides optional per-route OpenAPI documentation and deprecation
// overrides for an endpoint inside a VersionGroup.
type RouteMeta struct {
	Summary            string
	Description        string
	OperationID        string
	Tags               []string
	SuccessStatus      int               // Optional HTTP success status code (defaults to 200 when <= 0).
	Responses          map[string]string // Optional status code -> description overrides merged into OpenAPI responses.
	ExcludeFromOpenAPI bool              // When true, omits this route from OpenAPIDocuments.
	OpenAPIPath        string            // Optional explicit OpenAPI path override to disambiguate colliding ServeMux patterns.
	Deprecated         bool
	DeprecatedAt       *time.Time
	SunsetAt           *time.Time
	DeprecationLink    string
	SunsetLink         string
}

// VersionedRoute is the immutable metadata record of one registered versioned route.
type VersionedRoute struct {
	Version  string
	Method   string
	Path     string
	FullPath string
	Meta     RouteMeta
}

// OpenAPIInfo supplies document-level OpenAPI metadata for OpenAPIDocuments.
type OpenAPIInfo struct {
	Title       string
	Description string
}

// OpenAPIDocument is a minimal OpenAPI 3.1.0 document emitted per API version.
type OpenAPIDocument struct {
	OpenAPI string                    `json:"openapi"`
	Info    OpenAPIDocInfo            `json:"info"`
	Paths   map[string]map[string]any `json:"paths"`
	XSunset string                    `json:"x-sunset,omitempty"`
}

// OpenAPIDocInfo is the OpenAPI info object.
type OpenAPIDocInfo struct {
	Title       string `json:"title"`
	Version     string `json:"version"`
	Description string `json:"description,omitempty"`
}

// VersionedRouter hosts coexisting versioned API groups alongside unversioned
// framework built-in endpoints (such as /livez, /readyz, /healthz, /metrics).
// Built-in endpoints registered via HandleUnversioned are never prefixed or
// stamped with version/deprecation headers.
type VersionedRouter struct {
	mux                 *http.ServeMux
	groups              map[string]*VersionGroup
	prefixes            map[string]string // normalized prefix -> version name
	seenRoutes          map[string]bool   // "METHOD fullPath"
	seenOpenAPI         map[string]string // "version\x00METHOD\x00canonicalOpenAPIPath" -> "METHOD fullPath"
	seenOpenAPITemplate map[string]string // "version\x00canonicalOpenAPIPath" -> literal oaPath (OpenAPI 3.1.0 §4.7.9)
}

// NewVersionedRouter creates an empty VersionedRouter.
func NewVersionedRouter() *VersionedRouter {
	return &VersionedRouter{
		mux:                 http.NewServeMux(),
		groups:              map[string]*VersionGroup{},
		prefixes:            map[string]string{},
		seenRoutes:          map[string]bool{},
		seenOpenAPI:         map[string]string{},
		seenOpenAPITemplate: map[string]string{},
	}
}

// ServeHTTP dispatches incoming requests to versioned and unversioned routes.
func (r *VersionedRouter) ServeHTTP(w http.ResponseWriter, req *http.Request) {
	if r == nil || r.mux == nil {
		http.NotFound(w, req)
		return
	}
	r.mux.ServeHTTP(w, req)
}

// HandleUnversioned registers a built-in framework endpoint (such as
// "GET /livez" or "GET /readyz") directly on the router without version
// prefixes, API-Version headers, or deprecation headers.
func (r *VersionedRouter) HandleUnversioned(pattern string, handler http.Handler) {
	if r == nil || r.mux == nil || isNilInterface(handler) || strings.TrimSpace(pattern) == "" {
		return
	}
	_ = r.registerMux(pattern, handler)
}

func (r *VersionedRouter) registerMux(pattern string, handler http.Handler) (err error) {
	defer func() {
		if rec := recover(); rec != nil {
			err = fmt.Errorf("%w: %v", ErrInvalidVersion, rec)
		}
	}()
	r.mux.Handle(pattern, handler)
	return nil
}

func cloneTimePtr(t *time.Time) *time.Time {
	if t == nil {
		return nil
	}
	cp := t.UTC()
	return &cp
}

func cloneAPIVersion(ver APIVersion) APIVersion {
	ver.DeprecatedAt = cloneTimePtr(ver.DeprecatedAt)
	ver.SunsetAt = cloneTimePtr(ver.SunsetAt)
	return ver
}

func cloneRouteMeta(rm RouteMeta) RouteMeta {
	if rm.Tags != nil {
		rm.Tags = append([]string(nil), rm.Tags...)
	}
	if rm.Responses != nil {
		cp := make(map[string]string, len(rm.Responses))
		for k, v := range rm.Responses {
			cp[k] = v
		}
		rm.Responses = cp
	}
	rm.DeprecatedAt = cloneTimePtr(rm.DeprecatedAt)
	rm.SunsetAt = cloneTimePtr(rm.SunsetAt)
	return rm
}

var pathTemplateParamRE = regexp.MustCompile(`\{([^{}]+)\}`)

func openAPIPath(fullPath string) string {
	normalized := pathTemplateParamRE.ReplaceAllStringFunc(fullPath, func(tok string) string {
		inner := strings.TrimSpace(tok[1 : len(tok)-1])
		if inner == "$" {
			return ""
		}
		if strings.HasSuffix(inner, "...") {
			if name := strings.TrimSuffix(inner, "..."); name != "" {
				return "{" + name + "}"
			}
		}
		return tok
	})
	if normalized == "" {
		return "/"
	}
	if !strings.HasPrefix(normalized, "/") {
		normalized = "/" + normalized
	}
	return normalized
}

func validateOpenAPIPathTemplate(p string) error {
	inBrace := false
	start := 0
	for i := 0; i < len(p); i++ {
		switch p[i] {
		case '{':
			if inBrace {
				return fmt.Errorf("%w: nested brace in OpenAPI path %q", ErrInvalidVersion, p)
			}
			inBrace = true
			start = i + 1
		case '}':
			if !inBrace {
				return fmt.Errorf("%w: unmatched closing brace in OpenAPI path %q", ErrInvalidVersion, p)
			}
			name := p[start:i]
			if name == "" || name == "$" || strings.HasSuffix(name, "...") || strings.ContainsAny(name, " \t/") {
				return fmt.Errorf("%w: invalid OpenAPI path parameter %q in %q", ErrInvalidVersion, name, p)
			}
			inBrace = false
		}
	}
	if inBrace {
		return fmt.Errorf("%w: unclosed brace in OpenAPI path %q", ErrInvalidVersion, p)
	}
	return nil
}

func effectiveOpenAPIPath(fullPath, override string) (string, error) {
	if strings.TrimSpace(override) != "" {
		p := strings.TrimSpace(override)
		if !strings.HasPrefix(p, "/") || hasInvalidPatternChars(p) {
			return "", fmt.Errorf("%w: invalid OpenAPI path override %q", ErrInvalidVersion, override)
		}
		if err := validateOpenAPIPathTemplate(p); err != nil {
			return "", err
		}
		return p, nil
	}
	oa := openAPIPath(fullPath)
	if err := validateOpenAPIPathTemplate(oa); err != nil {
		return "", err
	}
	return oa, nil
}

// openAPICanonicalKey replaces parameter names with "{}" so OpenAPI 3.1
// template-equivalent paths (such as /files/{path} vs /files/{path...} or
// /users/{id} vs /users/{userId}) deterministically collide at registration.
func openAPICanonicalKey(oaPath string) string {
	return pathTemplateParamRE.ReplaceAllString(oaPath, "{}")
}

func extractPathParameters(fullPath string) []map[string]any {
	matches := pathTemplateParamRE.FindAllStringSubmatch(fullPath, -1)
	if len(matches) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(matches))
	params := make([]map[string]any, 0, len(matches))
	for _, m := range matches {
		name := strings.TrimSpace(m[1])
		// Go 1.22 ServeMux exact-match anchor "{$}" is not a path parameter.
		if name == "" || name == "$" {
			continue
		}
		name = strings.TrimSuffix(name, "...")
		if name == "" {
			continue
		}
		if _, dup := seen[name]; dup {
			continue
		}
		seen[name] = struct{}{}
		params = append(params, map[string]any{
			"name":     name,
			"in":       "path",
			"required": true,
			"schema":   map[string]any{"type": "string"},
		})
	}
	if len(params) == 0 {
		return nil
	}
	return params
}

func hasInvalidPatternChars(s string) bool {
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c <= 0x20 || c >= 0x7f || c == '?' || c == '#' || c == '\\' {
			return true
		}
	}
	return false
}

// Group declares a new API version group. Duplicate version names or colliding
// URL prefixes fail closed with ErrInvalidVersion.
func (r *VersionedRouter) Group(ver APIVersion) (*VersionGroup, error) {
	if r == nil {
		return nil, ErrInvalidVersion
	}
	name := strings.TrimSpace(ver.Name)
	if !apiVersionNamePattern.MatchString(name) {
		return nil, fmt.Errorf("%w: invalid version name %q", ErrInvalidVersion, ver.Name)
	}
	if _, exists := r.groups[name]; exists {
		return nil, fmt.Errorf("%w: duplicate version %q", ErrInvalidVersion, name)
	}
	prefix := strings.TrimSpace(ver.Prefix)
	if prefix == "" {
		prefix = "/api/" + name
	}
	if !strings.HasPrefix(prefix, "/") {
		prefix = "/" + prefix
	}
	prefix = strings.TrimRight(prefix, "/")
	if prefix == "" {
		return nil, fmt.Errorf("%w: prefix cannot be root", ErrInvalidVersion)
	}
	if hasInvalidPatternChars(prefix) {
		return nil, fmt.Errorf("%w: invalid prefix %q", ErrInvalidVersion, ver.Prefix)
	}
	if owner, exists := r.prefixes[prefix]; exists {
		return nil, fmt.Errorf("%w: prefix %q already owned by version %q", ErrInvalidVersion, prefix, owner)
	}
	ver = cloneAPIVersion(ver)
	ver.Name = name
	ver.Prefix = prefix
	if ver.DeprecatedAt != nil {
		ver.Deprecated = true
	}
	g := &VersionGroup{
		router:  r,
		version: ver,
	}
	r.groups[name] = g
	r.prefixes[prefix] = name
	return g, nil
}

// Versions returns all declared APIVersion descriptors sorted by name.
func (r *VersionedRouter) Versions() []APIVersion {
	if r == nil {
		return nil
	}
	names := make([]string, 0, len(r.groups))
	for name := range r.groups {
		names = append(names, name)
	}
	sort.Strings(names)
	out := make([]APIVersion, len(names))
	for i, name := range names {
		out[i] = cloneAPIVersion(r.groups[name].version)
	}
	return out
}

// Routes returns the routes registered under versionName sorted by path then method.
func (r *VersionedRouter) Routes(versionName string) []VersionedRoute {
	if r == nil {
		return nil
	}
	g, ok := r.groups[versionName]
	if !ok {
		return nil
	}
	out := make([]VersionedRoute, len(g.routes))
	for i, rt := range g.routes {
		rt.Meta = cloneRouteMeta(rt.Meta)
		out[i] = rt
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].FullPath != out[j].FullPath {
			return out[i].FullPath < out[j].FullPath
		}
		return out[i].Method < out[j].Method
	})
	return out
}

// OpenAPIDocuments generates one OpenAPI 3.1.0 document per declared API version.
// Built-in unversioned endpoints are intentionally excluded.
func (r *VersionedRouter) OpenAPIDocuments(info OpenAPIInfo) map[string]*OpenAPIDocument {
	if r == nil {
		return nil
	}
	title := strings.TrimSpace(info.Title)
	if title == "" {
		title = "panGOlin API"
	}
	docs := make(map[string]*OpenAPIDocument, len(r.groups))
	for _, ver := range r.Versions() {
		doc := &OpenAPIDocument{
			OpenAPI: "3.1.0",
			Info: OpenAPIDocInfo{
				Title:       title,
				Version:     ver.Name,
				Description: info.Description,
			},
			Paths: map[string]map[string]any{},
		}
		if ver.SunsetAt != nil {
			doc.XSunset = ver.SunsetAt.UTC().Format(http.TimeFormat)
		}
		for _, rt := range r.Routes(ver.Name) {
			if rt.Meta.ExcludeFromOpenAPI {
				continue
			}
			oaPath, err := effectiveOpenAPIPath(rt.FullPath, rt.Meta.OpenAPIPath)
			if err != nil {
				oaPath = openAPIPath(rt.FullPath)
			}
			if doc.Paths[oaPath] == nil {
				doc.Paths[oaPath] = map[string]any{}
			}
			successCode := rt.Meta.SuccessStatus
			if successCode <= 0 {
				successCode = http.StatusOK
			}
			successDesc := http.StatusText(successCode)
			if successDesc == "" {
				successDesc = "Success"
			}
			responses := map[string]any{
				strconv.Itoa(successCode): map[string]any{"description": successDesc},
				"400":                     map[string]any{"description": "Bad Request"},
				"401":                     map[string]any{"description": "Unauthorized"},
				"403":                     map[string]any{"description": "Forbidden"},
			}
			for code, desc := range rt.Meta.Responses {
				code = strings.TrimSpace(code)
				if code == "" {
					continue
				}
				if strings.TrimSpace(desc) == "" {
					desc = "Response"
				}
				responses[code] = map[string]any{"description": desc}
			}
			op := map[string]any{
				"responses": responses,
			}
			paramSource := rt.FullPath
			if strings.TrimSpace(rt.Meta.OpenAPIPath) != "" {
				paramSource = oaPath
			}
			if params := extractPathParameters(paramSource); len(params) > 0 {
				op["parameters"] = params
			}
			if oaPath != rt.FullPath {
				op["x-serve-mux-pattern"] = rt.FullPath
			}
			if rt.Meta.Summary != "" {
				op["summary"] = rt.Meta.Summary
			}
			if rt.Meta.Description != "" {
				op["description"] = rt.Meta.Description
			}
			if rt.Meta.OperationID != "" {
				op["operationId"] = rt.Meta.OperationID
			}
			if len(rt.Meta.Tags) > 0 {
				op["tags"] = append([]string(nil), rt.Meta.Tags...)
			}
			deprecated, _, sunset, _, _ := effectiveDeprecation(ver, rt.Meta)
			if deprecated {
				op["deprecated"] = true
			}
			if sunset != nil {
				op["x-sunset"] = sunset.UTC().Format(http.TimeFormat)
			}
			doc.Paths[oaPath][strings.ToLower(rt.Method)] = op
		}
		docs[ver.Name] = doc
	}
	return docs
}

// OpenAPIHandler returns an http.Handler serving version-grouped OpenAPI JSON
// documents at "/<version>.json" (or "/openapi/<version>.json"). Unknown
// versions return 404 Not Found.
func (r *VersionedRouter) OpenAPIHandler(info OpenAPIInfo) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.Method != http.MethodGet && req.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			http.Error(w, http.StatusText(http.StatusMethodNotAllowed), http.StatusMethodNotAllowed)
			return
		}
		p := strings.TrimPrefix(req.URL.Path, "/")
		p = strings.TrimPrefix(p, "openapi/")
		if !strings.HasSuffix(p, ".json") {
			http.NotFound(w, req)
			return
		}
		ver := strings.TrimSuffix(p, ".json")
		docs := r.OpenAPIDocuments(info)
		doc, ok := docs[ver]
		if !ok {
			http.NotFound(w, req)
			return
		}
		raw, err := json.MarshalIndent(doc, "", "  ")
		if err != nil {
			http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		if req.Method == http.MethodGet {
			_, _ = w.Write(append(raw, '\n'))
		}
	})
}

// WriteOpenAPIFiles exports one OpenAPI 3.1.0 JSON file ("<version>.json") per
// version actually registered on r into dir, returning the written file paths
// sorted by version name. Because routes and deprecation metadata are read
// directly from r, the exported files stay strictly in sync with live code.
func (r *VersionedRouter) WriteOpenAPIFiles(dir string, info OpenAPIInfo) ([]string, error) {
	if r == nil || strings.TrimSpace(dir) == "" {
		return nil, ErrInvalidVersion
	}
	docs := r.OpenAPIDocuments(info)
	if len(docs) == 0 {
		return nil, fmt.Errorf("%w: no API versions registered", ErrInvalidVersion)
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	versions := make([]string, 0, len(docs))
	for v := range docs {
		versions = append(versions, v)
	}
	sort.Strings(versions)
	written := make([]string, 0, len(versions))
	for _, v := range versions {
		raw, err := json.MarshalIndent(docs[v], "", "  ")
		if err != nil {
			return nil, err
		}
		target := filepath.Join(dir, v+".json")
		if err := os.WriteFile(target, append(raw, '\n'), 0o644); err != nil {
			return nil, err
		}
		written = append(written, target)
	}
	return written, nil
}

// VersionGroup mounts endpoints belonging to one declared APIVersion.
type VersionGroup struct {
	router  *VersionedRouter
	version APIVersion
	routes  []VersionedRoute
}

// Version returns the APIVersion descriptor of this group.
func (g *VersionGroup) Version() APIVersion {
	if g == nil {
		return APIVersion{}
	}
	return cloneAPIVersion(g.version)
}

// Handle registers an HTTP endpoint under this group's prefix, automatically
// emitting API-Version plus any RFC 9745 Deprecation / RFC 8594 Sunset headers.
func (g *VersionGroup) Handle(method, routePath string, handler http.Handler, meta ...RouteMeta) error {
	if g == nil || g.router == nil || g.router.mux == nil || isNilInterface(handler) {
		return ErrInvalidVersion
	}
	m := strings.ToUpper(strings.TrimSpace(method))
	switch m {
	case http.MethodGet, http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete, http.MethodHead, http.MethodOptions:
	default:
		return fmt.Errorf("%w: unsupported HTTP method %q", ErrInvalidVersion, method)
	}
	cleanPath := strings.TrimSpace(routePath)
	if cleanPath == "" {
		cleanPath = "/"
	}
	if !strings.HasPrefix(cleanPath, "/") {
		cleanPath = "/" + cleanPath
	}
	if hasInvalidPatternChars(cleanPath) {
		return fmt.Errorf("%w: invalid route path %q", ErrInvalidVersion, routePath)
	}
	fullPath := g.version.Prefix + cleanPath
	if cleanPath == "/" {
		fullPath = g.version.Prefix
	}
	key := m + " " + fullPath
	if g.router.seenRoutes[key] {
		return fmt.Errorf("%w: duplicate route %q", ErrInvalidVersion, key)
	}
	var rm RouteMeta
	if len(meta) > 0 {
		rm = cloneRouteMeta(meta[0])
		if rm.DeprecatedAt != nil {
			rm.Deprecated = true
		}
	}
	var oaKey, tplKey, oaPath string
	if !rm.ExcludeFromOpenAPI {
		var err error
		oaPath, err = effectiveOpenAPIPath(fullPath, rm.OpenAPIPath)
		if err != nil {
			return err
		}
		canonical := openAPICanonicalKey(oaPath)
		oaKey = g.version.Name + "\x00" + m + "\x00" + canonical
		if prev, exists := g.router.seenOpenAPI[oaKey]; exists {
			return fmt.Errorf("%w: OpenAPI path collision for %s %q (normalizes to %q, conflicts with %q); set RouteMeta.ExcludeFromOpenAPI or RouteMeta.OpenAPIPath", ErrInvalidVersion, m, fullPath, oaPath, prev)
		}
		tplKey = g.version.Name + "\x00" + canonical
		if prevPath, exists := g.router.seenOpenAPITemplate[tplKey]; exists && prevPath != oaPath {
			return fmt.Errorf("%w: OpenAPI path template collision for %s %q (normalizes to %q, conflicts with %q per OpenAPI 3.1.0 §4.7.9)", ErrInvalidVersion, m, fullPath, oaPath, prevPath)
		}
	}

	ver := cloneAPIVersion(g.version)
	rmForHandler := cloneRouteMeta(rm)
	wrapped := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeVersionHeaders(w.Header(), ver, rmForHandler)
		handler.ServeHTTP(w, r)
	})
	if err := g.router.registerMux(key, wrapped); err != nil {
		return err
	}
	g.router.seenRoutes[key] = true
	if oaKey != "" {
		g.router.seenOpenAPI[oaKey] = key
		g.router.seenOpenAPITemplate[tplKey] = oaPath
	}
	g.routes = append(g.routes, VersionedRoute{
		Version:  ver.Name,
		Method:   m,
		Path:     cleanPath,
		FullPath: fullPath,
		Meta:     rm,
	})
	return nil
}

func effectiveDeprecation(ver APIVersion, rm RouteMeta) (deprecated bool, depAt, sunsetAt *time.Time, depLink, sunsetLink string) {
	deprecated = ver.Deprecated || rm.Deprecated
	depAt = ver.DeprecatedAt
	if rm.DeprecatedAt != nil {
		depAt = rm.DeprecatedAt
	}
	sunsetAt = ver.SunsetAt
	if rm.SunsetAt != nil {
		sunsetAt = rm.SunsetAt
	}
	depLink = ver.DeprecationLink
	if rm.DeprecationLink != "" {
		depLink = rm.DeprecationLink
	}
	sunsetLink = ver.SunsetLink
	if rm.SunsetLink != "" {
		sunsetLink = rm.SunsetLink
	}
	return deprecated, depAt, sunsetAt, depLink, sunsetLink
}

func writeVersionHeaders(h http.Header, ver APIVersion, rm RouteMeta) {
	h.Set("API-Version", ver.Name)
	deprecated, depAt, sunsetAt, depLink, sunsetLink := effectiveDeprecation(ver, rm)
	if deprecated {
		if depAt != nil {
			h.Set("Deprecation", "@"+strconv.FormatInt(depAt.UTC().Unix(), 10))
		} else {
			h.Set("Deprecation", "true")
		}
	}
	if sunsetAt != nil {
		h.Set("Sunset", sunsetAt.UTC().Format(http.TimeFormat))
	}
	if depLink != "" {
		h.Add("Link", fmt.Sprintf("<%s>; rel=\"deprecation\"", depLink))
	}
	if sunsetLink != "" {
		h.Add("Link", fmt.Sprintf("<%s>; rel=\"sunset\"", sunsetLink))
	}
}
