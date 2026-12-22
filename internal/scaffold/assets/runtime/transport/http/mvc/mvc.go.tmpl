// Package mvc organizes explicit controller actions into ServeMux routes built
// strictly on top of transport/http HTML endpoints and Application. It never
// reflects over methods, scans filenames, or constructs its own middleware
// stack, UOW manager, or HTTP server.
package mvc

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
	// ErrInvalidRoute reports missing owner/pattern/handler, unsupported method,
	// invalid reserved prefix, or nil middleware.
	ErrInvalidRoute = errors.New("MVC_INVALID_ROUTE")
	// ErrReservedPrefix reports a route colliding with a host-reserved prefix.
	ErrReservedPrefix = errors.New("MVC_RESERVED_PREFIX")
	// ErrDuplicateRoute reports duplicate or ambiguous ServeMux route registration.
	ErrDuplicateRoute = errors.New("MVC_DUPLICATE_ROUTE")
)

// RouteError carries owner, method, pattern, source, and wrapped cause for an
// MVC route registration failure.
type RouteError struct {
	Kind    error
	Owner   string
	Method  string
	Pattern string
	Source  string
	Detail  string
	Cause   error
}

func (e *RouteError) Error() string {
	if e == nil {
		return "mvc route error"
	}
	parts := make([]string, 0, 6)
	if e.Kind != nil {
		parts = append(parts, e.Kind.Error())
	}
	if e.Owner != "" {
		parts = append(parts, "owner="+e.Owner)
	}
	if e.Method != "" || e.Pattern != "" {
		parts = append(parts, strings.TrimSpace(e.Method+" "+e.Pattern))
	}
	if e.Source != "" {
		parts = append(parts, "source="+e.Source)
	}
	if e.Detail != "" {
		parts = append(parts, e.Detail)
	}
	return strings.Join(parts, ": ")
}

func (e *RouteError) Unwrap() []error {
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

// Query constructs a read-only HTML controller action via transport/http.HTMLQueryEndpoint.
func Query[Res any](
	ep *pghttp.Endpoints,
	action func(context.Context, pghttp.QueryInput) (Res, error),
	render pghttp.HTMLRenderer[Res],
	opts ...pghttp.EndpointOption,
) (http.Handler, error) {
	return pghttp.HTMLQueryEndpoint(ep, action, render, opts...)
}

// Command constructs a write HTML controller action via transport/http.HTMLCommandEndpoint.
func Command[Req, Res any](
	ep *pghttp.Endpoints,
	action func(context.Context, pghttp.Input[Req]) (Res, error),
	render pghttp.HTMLRenderer[Res],
	opts ...pghttp.EndpointOption,
) (http.Handler, error) {
	return pghttp.HTMLCommandEndpoint(ep, action, render, opts...)
}

// ScopedQuery constructs a read-only HTML controller action resolved from a
// per-request Operation DI scope via transport/http.ScopedHTMLQueryEndpoint.
func ScopedQuery[Controller, Res any](
	ep *pghttp.Endpoints,
	openScope func(context.Context) (di.Scope, error),
	call func(context.Context, Controller, pghttp.QueryInput) (Res, error),
	render pghttp.HTMLRenderer[Res],
	opts ...pghttp.EndpointOption,
) (http.Handler, error) {
	return pghttp.ScopedHTMLQueryEndpoint(ep, openScope, call, render, opts...)
}

// ScopedCommand constructs a write HTML controller action resolved from a
// per-request Operation DI scope via transport/http.ScopedHTMLCommandEndpoint.
func ScopedCommand[Controller, Req, Res any](
	ep *pghttp.Endpoints,
	openScope func(context.Context) (di.Scope, error),
	call func(context.Context, Controller, pghttp.Input[Req]) (Res, error),
	render pghttp.HTMLRenderer[Res],
	opts ...pghttp.EndpointOption,
) (http.Handler, error) {
	return pghttp.ScopedHTMLCommandEndpoint(ep, openScope, call, render, opts...)
}

// Route describes one explicitly registered MVC controller action route.
type Route struct {
	Owner   string
	Method  string
	Pattern string
	Source  string
	Handler http.Handler
	Local   []pghttp.Middleware
}

// Router collects MVC routes, checks reserved prefixes and duplicates, and
// mounts them onto a transport/http.Application or builds a standalone Handler.
type Router struct {
	reserved []string
	routes   []Route
	seen     map[string]Route
}

// NewRouter creates a Router that rejects routes overlapping reservedPrefixes
// on exact or segment boundaries (for example "/api" reserves "/api" and "/api/..."
// without blocking "/apiv2").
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
		seen:     map[string]Route{},
	}, nil
}

// Add validates and records route without mutating any live ServeMux.
func (r *Router) Add(route Route) error {
	if r == nil {
		return &RouteError{Kind: ErrInvalidRoute, Detail: "router is nil"}
	}
	owner := strings.TrimSpace(route.Owner)
	if owner == "" {
		return &RouteError{Kind: ErrInvalidRoute, Method: route.Method, Pattern: route.Pattern, Source: route.Source, Detail: "owner is required"}
	}
	method := strings.ToUpper(strings.TrimSpace(route.Method))
	if !allowedMethod(method) {
		return &RouteError{Kind: ErrInvalidRoute, Owner: owner, Method: route.Method, Pattern: route.Pattern, Source: route.Source, Detail: "unsupported HTTP method"}
	}
	pattern, err := validatePattern(route.Pattern)
	if err != nil {
		return &RouteError{Kind: ErrInvalidRoute, Owner: owner, Method: method, Pattern: route.Pattern, Source: route.Source, Detail: err.Error()}
	}
	if isNilInterface(route.Handler) {
		return &RouteError{Kind: ErrInvalidRoute, Owner: owner, Method: method, Pattern: pattern, Source: route.Source, Detail: "handler is nil"}
	}
	localCopy := make([]pghttp.Middleware, len(route.Local))
	for i, mw := range route.Local {
		if mw == nil {
			return &RouteError{Kind: ErrInvalidRoute, Owner: owner, Method: method, Pattern: pattern, Source: route.Source, Detail: fmt.Sprintf("local middleware[%d] is nil", i)}
		}
		localCopy[i] = mw
	}
	for _, res := range r.reserved {
		if overlapsReserved(pattern, res) {
			return &RouteError{
				Kind:    ErrReservedPrefix,
				Owner:   owner,
				Method:  method,
				Pattern: pattern,
				Source:  route.Source,
				Detail:  fmt.Sprintf("pattern overlaps reserved prefix %q", res),
			}
		}
	}
	key := method + " " + pattern
	if prev, dup := r.seen[key]; dup {
		return &RouteError{
			Kind:    ErrDuplicateRoute,
			Owner:   owner,
			Method:  method,
			Pattern: pattern,
			Source:  route.Source,
			Detail:  fmt.Sprintf("conflicts with route owned by %s", prev.Owner),
		}
	}
	copied := Route{
		Owner:   owner,
		Method:  method,
		Pattern: pattern,
		Source:  strings.TrimSpace(route.Source),
		Handler: route.Handler,
		Local:   localCopy,
	}
	r.seen[key] = copied
	r.routes = append(r.routes, copied)
	return nil
}

// Routes returns a defensive copy of registered routes in registration order.
func (r *Router) Routes() []Route {
	if r == nil || len(r.routes) == 0 {
		return nil
	}
	out := make([]Route, len(r.routes))
	for i, rt := range r.routes {
		rt.Local = append([]pghttp.Middleware(nil), rt.Local...)
		out[i] = rt
	}
	return out
}

// Mount registers every route onto target (typically a child Group on the
// host's transport/http.Application carrying SecurityHeaders, i18n, or DI
// BindService middlewares). groupLocal middlewares precede each route's Local slice.
func (r *Router) Mount(target *pghttp.Application, groupLocal ...pghttp.Middleware) error {
	if r == nil {
		return &RouteError{Kind: ErrInvalidRoute, Detail: "router is nil"}
	}
	if target == nil {
		return &RouteError{Kind: ErrInvalidRoute, Detail: "target application is nil"}
	}
	for i, mw := range groupLocal {
		if mw == nil {
			return &RouteError{Kind: ErrInvalidRoute, Detail: fmt.Sprintf("group middleware[%d] is nil", i)}
		}
	}
	for _, rt := range r.routes {
		combined := make([]pghttp.Middleware, 0, len(groupLocal)+len(rt.Local))
		combined = append(combined, groupLocal...)
		combined = append(combined, rt.Local...)
		if err := target.Handle(rt.Method+" "+rt.Pattern, rt.Handler, combined...); err != nil {
			return &RouteError{
				Kind:    ErrInvalidRoute,
				Owner:   rt.Owner,
				Method:  rt.Method,
				Pattern: rt.Pattern,
				Source:  rt.Source,
				Detail:  "failed to mount route onto application",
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
		return nil, &RouteError{Kind: ErrInvalidRoute, Detail: "router is nil"}
	}
	app := pghttp.NewApplication()
	if err := r.Mount(app); err != nil {
		return nil, err
	}
	h, err := app.Build()
	if err != nil {
		kind := ErrInvalidRoute
		if errors.Is(err, pghttp.ErrDuplicateRoute) {
			kind = ErrDuplicateRoute
		}
		return nil, &RouteError{Kind: kind, Detail: "ServeMux validation failed", Cause: err}
	}
	return h, nil
}

func allowedMethod(m string) bool {
	switch m {
	case http.MethodGet, http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete, http.MethodHead, http.MethodOptions:
		return true
	default:
		return false
	}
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
		return "", &RouteError{Kind: ErrInvalidRoute, Pattern: raw, Detail: "invalid reserved prefix"}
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

func isNilInterface(v any) bool {
	if v == nil {
		return true
	}
	rv := reflect.ValueOf(v)
	switch rv.Kind() {
	case reflect.Chan, reflect.Func, reflect.Interface, reflect.Map, reflect.Pointer, reflect.Slice:
		return rv.IsNil()
	default:
		return false
	}
}
