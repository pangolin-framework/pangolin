package http

import (
	"fmt"
	"net/http"
	"strings"

	"github.com/pangolin-framework/pangolin/kernel/module"
)

type boundService[Owner any, T MiddlewareService] struct {
	svc   T
	token *byte
}

// BindService prepares an Operation-scoped MiddlewareService binding for Owner
// during module Configure. Missing dependencies are detected during DI Seal.
//
// Calling the returned function attaches the middleware explicitly at that
// point in the target Application or group chain; BindService never calls Use
// implicitly. The returned function must only be used with the owning Host.
func BindService[Owner any, T MiddlewareService](b module.RootBuilder) (func(*Application) error, error) {
	if isNilInterface(b) || isNilInterface(b.Services()) {
		return nil, &ApplicationError{
			Kind:   ErrInvalidApplication,
			Action: "bind_service",
			Detail: "root builder with non-nil services is required",
		}
	}
	token := new(byte)
	if err := module.AddOperation(b.Services(), func(svc T) boundService[Owner, T] {
		return boundService[Owner, T]{svc: svc, token: token}
	}); err != nil {
		return nil, err
	}
	return func(a *Application) error {
		if a == nil || a.state == nil {
			return &ApplicationError{Kind: ErrInvalidApplication, Action: "use_bound_service", Detail: "nil application"}
		}
		if a.state.sealed {
			return &ApplicationError{Kind: ErrApplicationSealed, Action: "use_bound_service", Location: a.label, Detail: "application is already sealed"}
		}
		slot := a.state.slot
		a.state.scoped = true
		return a.Use(func(next http.Handler) http.Handler {
			return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				sc, ok := slot.Current(r.Context())
				if !ok || isNilInterface(sc) {
					WriteError(w, r, ErrApplicationScope)
					return
				}
				bound, err := module.Resolve[boundService[Owner, T]](r.Context(), sc)
				if err != nil || bound.token != token || isNilInterface(bound.svc) {
					WriteError(w, r, ErrApplicationScope)
					return
				}
				wrapped := bound.svc.Wrap(next)
				if isNilHandler(wrapped) {
					WriteError(w, r, ErrApplicationScope)
					return
				}
				wrapped.ServeHTTP(w, r)
			})
		})
	}, nil
}

type boundHandler[Owner any, T http.Handler] struct {
	handler T
	token   *byte
}

// BindHandler prepares an Operation-scoped http.Handler binding for Owner
// during module Configure. Missing dependencies are detected during DI Seal.
//
// Calling the returned function registers the handler at pattern on the target
// Application or group with zero or more route-local middlewares. The returned
// function must only be used with the owning Host.
func BindHandler[Owner any, T http.Handler](b module.RootBuilder) (func(*Application, string, ...Middleware) error, error) {
	if isNilInterface(b) || isNilInterface(b.Services()) {
		return nil, &ApplicationError{
			Kind:   ErrInvalidApplication,
			Action: "bind_handler",
			Detail: "root builder with non-nil services is required",
		}
	}
	token := new(byte)
	if err := module.AddOperation(b.Services(), func(h T) boundHandler[Owner, T] {
		return boundHandler[Owner, T]{handler: h, token: token}
	}); err != nil {
		return nil, err
	}
	return func(a *Application, pattern string, local ...Middleware) error {
		if a == nil || a.state == nil {
			return &ApplicationError{Kind: ErrInvalidApplication, Action: "handle_bound", Detail: "nil application"}
		}
		if a.state.sealed {
			return &ApplicationError{Kind: ErrApplicationSealed, Action: "handle_bound", Location: a.label, Detail: "application is already sealed"}
		}
		loc := fmt.Sprintf("route#%d", len(a.state.routes)+1)
		if strings.TrimSpace(pattern) == "" {
			return &ApplicationError{Kind: ErrInvalidRoute, Action: "handle_bound", Location: loc, Detail: "route pattern is empty"}
		}
		for i, mw := range local {
			if mw == nil {
				return &ApplicationError{
					Kind:     ErrInvalidMiddleware,
					Action:   "handle_bound",
					Location: fmt.Sprintf("%s.local#%d", loc, i+1),
					Detail:   "route middleware is nil",
				}
			}
		}
		slot := a.state.slot
		a.state.scoped = true
		return a.Handle(pattern, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			sc, ok := slot.Current(r.Context())
			if !ok || isNilInterface(sc) {
				WriteError(w, r, ErrApplicationScope)
				return
			}
			bound, err := module.Resolve[boundHandler[Owner, T]](r.Context(), sc)
			if err != nil || bound.token != token || isNilHandler(bound.handler) {
				WriteError(w, r, ErrApplicationScope)
				return
			}
			bound.handler.ServeHTTP(w, r)
		}), local...)
	}, nil
}
