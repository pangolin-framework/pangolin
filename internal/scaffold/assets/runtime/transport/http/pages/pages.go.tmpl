// Package pages binds explicit multi-method Page handlers onto ServeMux paths
// strictly on top of transport/http HTML endpoints and Application. Each page
// registers a method-agnostic path pattern that dispatches GET/HEAD/POST/PUT/
// PATCH/DELETE and returns 405 Method Not Allowed with an Allow header for
// unsupported methods so requests never fall through to a root catch-all.
package pages

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"strings"

	"github.com/pangolin-framework/pangolin/kernel/di"
	pghttp "github.com/pangolin-framework/pangolin/transport/http"
)

var (
	// ErrInvalidPage reports missing owner/pattern/handlers, invalid reserved
	// prefix, or nil middleware.
	ErrInvalidPage = errors.New("PAGES_INVALID_PAGE")
	// ErrReservedPrefix reports a page path overlapping a host-reserved prefix.
	ErrReservedPrefix = errors.New("PAGES_RESERVED_PREFIX")
	// ErrDuplicatePage reports duplicate or ambiguous ServeMux page registration.
	ErrDuplicatePage = errors.New("PAGES_DUPLICATE_PAGE")
)

// PageError carries owner, pattern, source, and wrapped cause for a Page failure.
type PageError struct {
	Kind    error
	Owner   string
	Pattern string
	Source  string
	Detail  string
	Cause   error
}

func (e *PageError) Error() string {
	if e == nil {
		return "pages error"
	}
	parts := make([]string, 0, 5)
	if e.Kind != nil {
		parts = append(parts, e.Kind.Error())
	}
	if e.Owner != "" {
		parts = append(parts, "owner="+e.Owner)
	}
	if e.Pattern != "" {
		parts = append(parts, e.Pattern)
	}
	if e.Source != "" {
		parts = append(parts, "source="+e.Source)
	}
	if e.Detail != "" {
		parts = append(parts, e.Detail)
	}
	return strings.Join(parts, ": ")
}

func (e *PageError) Unwrap() []error {
	if e == nil {
		return nil
	}
	if e.Cause != nil {
		return []error{e.Kind, e.Cause}
	}
	if e.Kind != nil {
		return []error{e.Kind}
	}
	return nil
}

// Get builds a read-only page handler via transport/http.HTMLQueryEndpoint.
func Get[Res any](
	ep *pghttp.Endpoints,
	action func(context.Context, pghttp.QueryInput) (Res, error),
	render pghttp.HTMLRenderer[Res],
	opts ...pghttp.EndpointOption,
) (http.Handler, error) {
	return pghttp.HTMLQueryEndpoint(ep, action, render, opts...)
}

// Post builds a write page handler via transport/http.HTMLCommandEndpoint.
func Post[Req, Res any](
	ep *pghttp.Endpoints,
	action func(context.Context, pghttp.Input[Req]) (Res, error),
	render pghttp.HTMLRenderer[Res],
	opts ...pghttp.EndpointOption,
) (http.Handler, error) {
	return pghttp.HTMLCommandEndpoint(ep, action, render, opts...)
}

// ScopedGet builds a read-only page handler resolved from a per-request
// Operation DI scope via transport/http.ScopedHTMLQueryEndpoint.
func ScopedGet[PageType, Res any](
	ep *pghttp.Endpoints,
	openScope func(context.Context) (di.Scope, error),
	call func(context.Context, PageType, pghttp.QueryInput) (Res, error),
	render pghttp.HTMLRenderer[Res],
	opts ...pghttp.EndpointOption,
) (http.Handler, error) {
	return pghttp.ScopedHTMLQueryEndpoint(ep, openScope, call, render, opts...)
}

// ScopedPost builds a write page handler resolved from a per-request Operation
// DI scope via transport/http.ScopedHTMLCommandEndpoint.
func ScopedPost[PageType, Req, Res any](
	ep *pghttp.Endpoints,
	openScope func(context.Context) (di.Scope, error),
	call func(context.Context, PageType, pghttp.Input[Req]) (Res, error),
	render pghttp.HTMLRenderer[Res],
	opts ...pghttp.EndpointOption,
) (http.Handler, error) {
	return pghttp.ScopedHTMLCommandEndpoint(ep, openScope, call, render, opts...)
}

// Page binds explicit HTTP method handlers to a single path pattern.
type Page struct {
	Owner   string
	Pattern string
	Source  string
	Get     http.Handler
	Post    http.Handler
	Put     http.Handler
	Patch   http.Handler
	Delete  http.Handler
	Local   []pghttp.Middleware
}

// RouteInfo describes one registered page without exposing mutable slices.
type RouteInfo struct {
	Owner   string
	Pattern string
	Source  string
	Allow   string
}

// New wraps p into a single method-dispatching http.Handler returning 405 with
// a deterministic Allow header for unsupported methods.
func New(p Page) (http.Handler, error) {
	getH := nonNilHandler(p.Get)
	postH := nonNilHandler(p.Post)
	putH := nonNilHandler(p.Put)
	patchH := nonNilHandler(p.Patch)
	deleteH := nonNilHandler(p.Delete)

	var allow []string
	if getH != nil {
		allow = append(allow, http.MethodGet, http.MethodHead)
	}
	if postH != nil {
		allow = append(allow, http.MethodPost)
	}
	if putH != nil {
		allow = append(allow, http.MethodPut)
	}
	if patchH != nil {
		allow = append(allow, http.MethodPatch)
	}
	if deleteH != nil {
		allow = append(allow, http.MethodDelete)
	}
	if len(allow) == 0 {
		return nil, &PageError{Kind: ErrInvalidPage, Owner: p.Owner, Pattern: p.Pattern, Source: p.Source, Detail: "at least one method handler is required"}
	}
	allowHeader := strings.Join(allow, ", ")

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var target http.Handler
		switch r.Method {
		case http.MethodGet, http.MethodHead:
			target = getH
		case http.MethodPost:
			target = postH
		case http.MethodPut:
			target = putH
		case http.MethodPatch:
			target = patchH
		case http.MethodDelete:
			target = deleteH
		}
		if target == nil {
			w.Header().Set("Allow", allowHeader)
			http.Error(w, http.StatusText(http.StatusMethodNotAllowed), http.StatusMethodNotAllowed)
			return
		}
		target.ServeHTTP(w, r)
	}), nil
}

type registeredPage struct {
	info    RouteInfo
	handler http.Handler
	local   []pghttp.Middleware
}

// Router collects multi-method Pages, enforces reserved prefixes and duplicate
// detection, and mounts them onto a transport/http.Application or builds a
// standalone http.Handler.
type Router struct {
	reserved []string
	pages    []registeredPage
	seen     map[string]RouteInfo
}

// NewRouter creates a Router protecting reservedPrefixes on exact or segment boundaries.
func NewRouter(reservedPrefixes ...string) (*Router, error) {
	reserved := make([]string, 0, len(reservedPrefixes))
	for _, raw := range reservedPrefixes {
		clean, err := normalizeReserved(raw)
		if err != nil {
			return nil, err
		}
		reserved = append(reserved, clean)
	}
	return &Router{
		reserved: reserved,
		seen:     map[string]RouteInfo{},
	}, nil
}

// Add validates and registers p.
func (r *Router) Add(p Page) error {
	if r == nil {
		return &PageError{Kind: ErrInvalidPage, Detail: "router is nil"}
	}
	owner := strings.TrimSpace(p.Owner)
	if owner == "" {
		return &PageError{Kind: ErrInvalidPage, Pattern: p.Pattern, Source: p.Source, Detail: "owner is required"}
	}
	pattern, err := validatePattern(p.Pattern)
	if err != nil {
		return &PageError{Kind: ErrInvalidPage, Owner: owner, Pattern: p.Pattern, Source: p.Source, Detail: err.Error()}
	}
	localCopy := make([]pghttp.Middleware, len(p.Local))
	for i, mw := range p.Local {
		if mw == nil {
			return &PageError{Kind: ErrInvalidPage, Owner: owner, Pattern: pattern, Source: p.Source, Detail: fmt.Sprintf("local middleware[%d] is nil", i)}
		}
		localCopy[i] = mw
	}
	for _, res := range r.reserved {
		if overlapsReserved(pattern, res) {
			return &PageError{
				Kind:    ErrReservedPrefix,
				Owner:   owner,
				Pattern: pattern,
				Source:  p.Source,
				Detail:  fmt.Sprintf("pattern overlaps reserved prefix %q", res),
			}
		}
	}
	if prev, dup := r.seen[pattern]; dup {
		return &PageError{
			Kind:    ErrDuplicatePage,
			Owner:   owner,
			Pattern: pattern,
			Source:  p.Source,
			Detail:  fmt.Sprintf("conflicts with page owned by %s", prev.Owner),
		}
	}
	h, err := New(Page{
		Owner:   owner,
		Pattern: pattern,
		Source:  p.Source,
		Get:     p.Get,
		Post:    p.Post,
		Put:     p.Put,
		Patch:   p.Patch,
		Delete:  p.Delete,
	})
	if err != nil {
		return err
	}
	info := RouteInfo{
		Owner:   owner,
		Pattern: pattern,
		Source:  strings.TrimSpace(p.Source),
		Allow:   allowString(p),
	}
	r.seen[pattern] = info
	r.pages = append(r.pages, registeredPage{
		info:    info,
		handler: h,
		local:   localCopy,
	})
	return nil
}

// Routes returns a defensive copy of registered page descriptors.
func (r *Router) Routes() []RouteInfo {
	if r == nil || len(r.pages) == 0 {
		return nil
	}
	out := make([]RouteInfo, len(r.pages))
	for i, pg := range r.pages {
		out[i] = pg.info
	}
	return out
}

// Mount registers every page onto target using method-agnostic path patterns so
// unsupported HTTP methods return 405 instead of falling through to "/".
func (r *Router) Mount(target *pghttp.Application, groupLocal ...pghttp.Middleware) error {
	if r == nil {
		return &PageError{Kind: ErrInvalidPage, Detail: "router is nil"}
	}
	if target == nil {
		return &PageError{Kind: ErrInvalidPage, Detail: "target application is nil"}
	}
	for i, mw := range groupLocal {
		if mw == nil {
			return &PageError{Kind: ErrInvalidPage, Detail: fmt.Sprintf("group middleware[%d] is nil", i)}
		}
	}
	for _, pg := range r.pages {
		combined := make([]pghttp.Middleware, 0, len(groupLocal)+len(pg.local))
		combined = append(combined, groupLocal...)
		combined = append(combined, pg.local...)
		if err := target.Handle(pg.info.Pattern, pg.handler, combined...); err != nil {
			return &PageError{
				Kind:    ErrInvalidPage,
				Owner:   pg.info.Owner,
				Pattern: pg.info.Pattern,
				Source:  pg.info.Source,
				Detail:  "failed to mount page onto application",
				Cause:   err,
			}
		}
	}
	return nil
}

// Build validates all ServeMux patterns and conflicts using a fresh
// transport/http.Application and returns a standalone http.Handler.
func (r *Router) Build() (http.Handler, error) {
	if r == nil {
		return nil, &PageError{Kind: ErrInvalidPage, Detail: "router is nil"}
	}
	app := pghttp.NewApplication()
	if err := r.Mount(app); err != nil {
		return nil, err
	}
	h, err := app.Build()
	if err != nil {
		kind := ErrInvalidPage
		if errors.Is(err, pghttp.ErrDuplicateRoute) {
			kind = ErrDuplicatePage
		}
		return nil, &PageError{Kind: kind, Detail: "ServeMux validation failed", Cause: err}
	}
	return h, nil
}

func allowString(p Page) string {
	var allow []string
	if nonNilHandler(p.Get) != nil {
		allow = append(allow, http.MethodGet, http.MethodHead)
	}
	if nonNilHandler(p.Post) != nil {
		allow = append(allow, http.MethodPost)
	}
	if nonNilHandler(p.Put) != nil {
		allow = append(allow, http.MethodPut)
	}
	if nonNilHandler(p.Patch) != nil {
		allow = append(allow, http.MethodPatch)
	}
	if nonNilHandler(p.Delete) != nil {
		allow = append(allow, http.MethodDelete)
	}
	return strings.Join(allow, ", ")
}

func validatePattern(raw string) (string, error) {
	p := strings.TrimSpace(raw)
	if p == "" {
		return "", errors.New("pattern is empty")
	}
	if !strings.HasPrefix(p, "/") {
		return "", errors.New("pattern must start with '/'")
	}
	if strings.ContainsAny(p, " \t\r\n?#\\\x00") {
		return "", errors.New("pattern contains forbidden characters")
	}
	return p, nil
}

func normalizeReserved(raw string) (string, error) {
	p := strings.TrimSpace(raw)
	if p == "" || !strings.HasPrefix(p, "/") || strings.ContainsAny(p, " \t\r\n?#\\\x00") {
		return "", &PageError{Kind: ErrInvalidPage, Pattern: raw, Detail: "invalid reserved prefix"}
	}
	if p != "/" {
		p = strings.TrimRight(p, "/")
	}
	return p, nil
}

func overlapsReserved(pattern, reserved string) bool {
	if reserved == "/" {
		return true
	}
	return pattern == reserved || strings.HasPrefix(pattern, reserved+"/")
}

func nonNilHandler(h http.Handler) http.Handler {
	if h == nil {
		return nil
	}
	rv := reflect.ValueOf(h)
	switch rv.Kind() {
	case reflect.Chan, reflect.Func, reflect.Interface, reflect.Map, reflect.Pointer, reflect.Slice:
		if rv.IsNil() {
			return nil
		}
	}
	return h
}
