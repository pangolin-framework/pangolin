package http

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"

	"github.com/pangolin-framework/pangolin/kernel/ambient"
	"github.com/pangolin-framework/pangolin/kernel/di"
	"github.com/pangolin-framework/pangolin/kernel/module"
)

// Middleware is the standard Go HTTP middleware signature accepted by Application.
type Middleware = func(http.Handler) http.Handler

// MiddlewareService is implemented by DI-managed middleware services bound via
// BindService.
type MiddlewareService interface {
	Wrap(http.Handler) http.Handler
}

// Sentinel error categories returned via ApplicationError.Unwrap.
var (
	ErrApplicationSealed  = errors.New("HTTP_APPLICATION_SEALED")
	ErrInvalidMiddleware  = errors.New("HTTP_INVALID_MIDDLEWARE")
	ErrInvalidRoute       = errors.New("HTTP_INVALID_ROUTE")
	ErrDuplicateRoute     = errors.New("HTTP_DUPLICATE_ROUTE")
	ErrInvalidApplication = errors.New("HTTP_INVALID_APPLICATION")
	ErrApplicationScope   = errors.New("HTTP_APPLICATION_SCOPE")
)

// ApplicationError describes a safe assembly-time failure with error category,
// action, logical registration location, and sanitized detail text.
type ApplicationError struct {
	Kind     error
	Action   string
	Location string
	Detail   string
}

func (e *ApplicationError) Error() string {
	if e == nil {
		return "http application error"
	}
	parts := make([]string, 0, 4)
	if e.Kind != nil {
		parts = append(parts, e.Kind.Error())
	} else {
		parts = append(parts, "http application error")
	}
	if e.Action != "" {
		parts = append(parts, "action="+e.Action)
	}
	if e.Location != "" {
		parts = append(parts, "location="+e.Location)
	}
	if e.Detail != "" {
		parts = append(parts, e.Detail)
	}
	return strings.Join(parts, ": ")
}

func (e *ApplicationError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Kind
}

type appRoute struct {
	pattern string
	handler http.Handler
	group   *Application
	local   []Middleware
	index   int
}

type appState struct {
	sealed      bool
	scoped      bool
	openScope   func(context.Context) (di.Scope, error)
	slot        *ambient.Var[di.Scope]
	routes      []appRoute
	groups      []*Application
	nextGroupID int
}

// Application builds an explicit, opt-in native HTTP middleware chain and
// optional ServeMux. Registration is single-threaded; the built http.Handler
// is safe for concurrent use.
//
// No middleware, security header, or path exemption list is installed by
// default. The host owns every Use call, layer, and execution order.
type Application struct {
	state       *appState
	parent      *Application
	label       string
	middlewares []Middleware
}

// NewApplication creates a root Application with no default middleware.
func NewApplication() *Application {
	return &Application{
		state: &appState{slot: ambient.New[di.Scope]()},
		label: "global",
	}
}

// NewApplicationWithRuntime creates a root Application that captures only
// rt.OpenScope so BindService and BindHandler can open one Operation DI scope
// per HTTP request without retaining the Runtime or any registrar.
func NewApplicationWithRuntime(rt module.Runtime) (*Application, error) {
	if isNilInterface(rt) || isNilInterface(rt.Services()) {
		return nil, &ApplicationError{
			Kind:   ErrInvalidApplication,
			Action: "new",
			Detail: "runtime with non-nil services is required",
		}
	}
	a := NewApplication()
	a.state.openScope = rt.OpenScope
	return a, nil
}

// Use appends a middleware to this application or group layer. Layers execute
// in registration order (first registered enters first, returns last).
func (a *Application) Use(mw Middleware) error {
	if a == nil || a.state == nil {
		return &ApplicationError{Kind: ErrInvalidApplication, Action: "use", Detail: "nil application"}
	}
	if a.state.sealed {
		return &ApplicationError{Kind: ErrApplicationSealed, Action: "use", Location: a.label, Detail: "application is already sealed"}
	}
	if mw == nil {
		return &ApplicationError{
			Kind:     ErrInvalidMiddleware,
			Action:   "use",
			Location: fmt.Sprintf("%s#%d", a.label, len(a.middlewares)+1),
			Detail:   "middleware is nil",
		}
	}
	a.middlewares = append(a.middlewares, mw)
	return nil
}

// Group creates a child middleware scope that inherits parent middlewares at
// Build time without concatenating URL prefixes.
func (a *Application) Group() *Application {
	if a == nil || a.state == nil {
		return nil
	}
	a.state.nextGroupID++
	child := &Application{
		state:  a.state,
		parent: a,
		label:  fmt.Sprintf("group#%d", a.state.nextGroupID),
	}
	if !a.state.sealed {
		a.state.groups = append(a.state.groups, child)
	}
	return child
}

// Handle registers a full http.ServeMux pattern, handler, and zero or more
// route-local middlewares on this application or group.
func (a *Application) Handle(pattern string, handler http.Handler, local ...Middleware) error {
	if a == nil || a.state == nil {
		return &ApplicationError{Kind: ErrInvalidApplication, Action: "handle", Detail: "nil application"}
	}
	if a.state.sealed {
		return &ApplicationError{Kind: ErrApplicationSealed, Action: "handle", Location: a.label, Detail: "application is already sealed"}
	}
	index := len(a.state.routes) + 1
	loc := fmt.Sprintf("route#%d", index)
	if strings.TrimSpace(pattern) == "" {
		return &ApplicationError{Kind: ErrInvalidRoute, Action: "handle", Location: loc, Detail: "route pattern is empty"}
	}
	if isNilHandler(handler) {
		return &ApplicationError{Kind: ErrInvalidRoute, Action: "handle", Location: loc, Detail: "route handler is nil"}
	}
	localCopy := make([]Middleware, len(local))
	for i, mw := range local {
		if mw == nil {
			return &ApplicationError{
				Kind:     ErrInvalidMiddleware,
				Action:   "handle",
				Location: fmt.Sprintf("%s.local#%d", loc, i+1),
				Detail:   "route middleware is nil",
			}
		}
		localCopy[i] = mw
	}
	a.state.routes = append(a.state.routes, appRoute{
		pattern: pattern,
		handler: handler,
		group:   a,
		local:   localCopy,
		index:   index,
	})
	return nil
}

// Build seals the root Application and compiles registered routes and middleware
// layers into a single http.Handler. Global middlewares wrap the ServeMux so
// they observe 404/405 responses; group and route middlewares run only after a
// route matches.
func (a *Application) Build() (http.Handler, error) {
	return a.build(nil, false)
}

// BuildAround seals the root Application and wraps an existing terminal
// http.Handler (such as a ServeMux, VersionedRouter, or protocol server) with
// global middlewares only, without adding a second ServeMux or path rewriting.
func (a *Application) BuildAround(existing http.Handler) (http.Handler, error) {
	return a.build(existing, true)
}

func (a *Application) build(existing http.Handler, around bool) (http.Handler, error) {
	action := "build"
	if around {
		action = "build_around"
	}
	if a == nil || a.state == nil {
		return nil, &ApplicationError{Kind: ErrInvalidApplication, Action: action, Detail: "nil application"}
	}
	if a.parent != nil {
		return nil, &ApplicationError{Kind: ErrInvalidApplication, Action: action, Location: a.label, Detail: "build must be called on root application"}
	}
	if a.state.sealed {
		return nil, &ApplicationError{Kind: ErrApplicationSealed, Action: action, Location: a.label, Detail: "application is already sealed"}
	}
	a.state.sealed = true

	if around {
		if isNilHandler(existing) {
			return nil, &ApplicationError{Kind: ErrInvalidRoute, Action: action, Location: a.label, Detail: "existing handler is nil"}
		}
		if len(a.state.routes) > 0 {
			return nil, &ApplicationError{Kind: ErrInvalidApplication, Action: action, Location: a.label, Detail: "BuildAround cannot be combined with registered routes"}
		}
		if len(a.state.groups) > 0 {
			return nil, &ApplicationError{Kind: ErrInvalidApplication, Action: action, Location: a.label, Detail: "BuildAround only permits global middleware, not groups"}
		}
	}
	if a.state.scoped && a.state.openScope == nil {
		return nil, &ApplicationError{
			Kind:     ErrInvalidApplication,
			Action:   action,
			Location: a.label,
			Detail:   "scoped DI binding requires NewApplicationWithRuntime",
		}
	}

	terminal := existing
	if !around {
		mux := http.NewServeMux()
		for _, r := range a.state.routes {
			routeLoc := fmt.Sprintf("route#%d", r.index)
			h, err := applyChain(r.handler, r.local, routeLoc+".local", action)
			if err != nil {
				return nil, err
			}
			for g := r.group; g.parent != nil; g = g.parent {
				h, err = applyChain(h, g.middlewares, g.label, action)
				if err != nil {
					return nil, err
				}
			}
			if err := registerMuxRoute(mux, r.pattern, h, routeLoc, action); err != nil {
				return nil, err
			}
		}
		terminal = mux
	}

	rootHandler, err := applyChain(terminal, a.middlewares, a.label, action)
	if err != nil {
		return nil, err
	}
	if a.state.scoped {
		rootHandler = withOperationScope(a.state.openScope, a.state.slot, rootHandler)
	}
	return rootHandler, nil
}

func applyChain(h http.Handler, list []Middleware, scopeLabel, action string) (http.Handler, error) {
	current := h
	for i := len(list) - 1; i >= 0; i-- {
		loc := fmt.Sprintf("%s#%d", scopeLabel, i+1)
		next, err := invokeMiddleware(list[i], current, loc, action)
		if err != nil {
			return nil, err
		}
		current = next
	}
	return current, nil
}

func invokeMiddleware(mw Middleware, next http.Handler, loc, action string) (out http.Handler, err error) {
	defer func() {
		if recover() != nil {
			out = nil
			err = &ApplicationError{
				Kind:     ErrInvalidMiddleware,
				Action:   action,
				Location: loc,
				Detail:   "middleware panicked during build",
			}
		}
	}()
	wrapped := mw(next)
	if isNilHandler(wrapped) {
		return nil, &ApplicationError{
			Kind:     ErrInvalidMiddleware,
			Action:   action,
			Location: loc,
			Detail:   "middleware returned nil handler",
		}
	}
	return wrapped, nil
}

func registerMuxRoute(mux *http.ServeMux, pattern string, handler http.Handler, loc, action string) (err error) {
	defer func() {
		if r := recover(); r != nil {
			msg := fmt.Sprint(r)
			kind := ErrInvalidRoute
			detail := "invalid route pattern"
			if strings.Contains(msg, "conflicts with") || strings.Contains(msg, "multiple registrations") {
				kind = ErrDuplicateRoute
				detail = "route pattern conflicts with an existing registration"
			}
			err = &ApplicationError{
				Kind:     kind,
				Action:   action,
				Location: loc,
				Detail:   detail,
			}
		}
	}()
	mux.Handle(pattern, handler)
	return nil
}

func withOperationScope(openScope func(context.Context) (di.Scope, error), slot *ambient.Var[di.Scope], next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sc, err := openScope(r.Context())
		if err != nil || isNilInterface(sc) {
			WriteError(w, r, ErrApplicationScope)
			return
		}
		defer func() {
			cleanupCtx := context.WithoutCancel(r.Context())
			if closeErr := sc.Close(cleanupCtx); closeErr != nil {
				slog.Error("HTTP operation DI scope cleanup failed",
					"code", ErrApplicationScope.Error(),
					"path", r.URL.Path,
					"trace_id", r.Header.Get("X-Request-ID"),
				)
			}
		}()
		next.ServeHTTP(w, r.WithContext(slot.With(r.Context(), sc)))
	})
}

func isNilHandler(h http.Handler) bool {
	return isNilInterface(h)
}
