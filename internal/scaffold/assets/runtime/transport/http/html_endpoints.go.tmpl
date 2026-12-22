package http

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/di"
	"github.com/pangolin-framework/pangolin/kernel/module"
	"github.com/pangolin-framework/pangolin/persistence/uow"
)

// HTMLRenderer renders a typed view model into bounded HTML bytes without
// exposing http.ResponseWriter or template internals to business actions.
type HTMLRenderer[Res any] func(context.Context, Res) ([]byte, error)

// WithMaxHTMLBytes overrides the maximum rendered HTML response size for one
// HTML endpoint (default 2 MiB). Rejected on JSON endpoints.
func WithMaxHTMLBytes(n int64) EndpointOption {
	return func(o *endpointOptions) error {
		if n <= 0 {
			return uow.ErrOptionsInvalid
		}
		o.maxHTMLBytes = n
		o.maxHTMLBytesSet = true
		return nil
	}
}

// WithScopeCleanupTimeout overrides the bounded timeout used to close the
// per-request Operation DI scope opened by ScopedHTMLQueryEndpoint or
// ScopedHTMLCommandEndpoint (defaults to the endpoint request timeout).
func WithScopeCleanupTimeout(d time.Duration) EndpointOption {
	return func(o *endpointOptions) error {
		if d <= 0 {
			return uow.ErrOptionsInvalid
		}
		o.scopeCleanupTimeout = d
		o.scopeCleanupSet = true
		return nil
	}
}

// HTMLQueryEndpoint builds a read-only HTML handler sharing the exact
// admission, input rejection, ReadOnly UOW, ResourceCheck, and error handling
// pipeline of QueryEndpoint. render may be nil only when WithStatus(204) is set.
func HTMLQueryEndpoint[Res any](
	ep *Endpoints,
	handler func(context.Context, QueryInput) (Res, error),
	render HTMLRenderer[Res],
	opts ...EndpointOption,
) (http.Handler, error) {
	if handler == nil {
		return nil, uow.ErrOptionsInvalid
	}
	resolved, err := ep.buildOptionsFor(true, true, opts)
	if err != nil {
		return nil, err
	}
	if resolved.status != http.StatusNoContent && render == nil {
		return nil, uow.ErrOptionsInvalid
	}
	return ep.newQueryHandler(resolved, nil, func(c context.Context, _ di.Scope, in QueryInput) (Res, error) {
		return handler(c, in)
	}, func(w http.ResponseWriter, cloned *http.Request, ctx context.Context, wroteHeader *bool, fail func(error), result Res) {
		writeHTMLQuerySuccess(w, cloned, ctx, wroteHeader, fail, resolved.status, resolved.maxHTMLBytes, render, result)
	}), nil
}

// HTMLCommandEndpoint builds a write HTML handler sharing the exact admission,
// strict JSON decoding, ReadWrite UOW, ResourcePolicy, and error handling
// pipeline of CommandEndpoint. render runs strictly after confirmed commit;
// post-commit render errors, panics, or size overflows emit 500 with
// outcome="committed" and operationId. render may be nil only when WithStatus(204) is set.
func HTMLCommandEndpoint[Req, Res any](
	ep *Endpoints,
	handler func(context.Context, Input[Req]) (Res, error),
	render HTMLRenderer[Res],
	opts ...EndpointOption,
) (http.Handler, error) {
	if handler == nil {
		return nil, uow.ErrOptionsInvalid
	}
	resolved, err := ep.buildOptionsFor(false, true, opts)
	if err != nil {
		return nil, err
	}
	if resolved.status != http.StatusNoContent && render == nil {
		return nil, uow.ErrOptionsInvalid
	}
	return ep.newCommandHandler(resolved, nil, func(c context.Context, _ di.Scope, in Input[Req]) (Res, error) {
		return handler(c, in)
	}, func(w http.ResponseWriter, cloned *http.Request, ctx context.Context, wroteHeader *bool, opID string, result Res) {
		writeHTMLCommandSuccess(w, cloned, ctx, wroteHeader, opID, resolved.status, resolved.maxHTMLBytes, render, result)
	}), nil
}

// ScopedHTMLQueryEndpoint is identical to HTMLQueryEndpoint except that it
// opens one Operation DI scope strictly after admission and request validation,
// resolves Action inside the ReadOnly UOW callback, and closes the scope on
// every exit path using context.WithoutCancel.
func ScopedHTMLQueryEndpoint[Action, Res any](
	ep *Endpoints,
	openScope func(context.Context) (di.Scope, error),
	call func(context.Context, Action, QueryInput) (Res, error),
	render HTMLRenderer[Res],
	opts ...EndpointOption,
) (http.Handler, error) {
	if openScope == nil || call == nil {
		return nil, uow.ErrOptionsInvalid
	}
	resolved, err := ep.buildOptionsFor(true, true, opts)
	if err != nil {
		return nil, err
	}
	if resolved.status != http.StatusNoContent && render == nil {
		return nil, uow.ErrOptionsInvalid
	}
	return ep.newQueryHandler(resolved, openScope, func(c context.Context, sc di.Scope, in QueryInput) (Res, error) {
		var zero Res
		action, resolveErr := module.Resolve[Action](c, sc)
		if resolveErr != nil || isNilInterface(action) {
			return zero, ErrApplicationScope
		}
		return call(c, action, in)
	}, func(w http.ResponseWriter, cloned *http.Request, ctx context.Context, wroteHeader *bool, fail func(error), result Res) {
		writeHTMLQuerySuccess(w, cloned, ctx, wroteHeader, fail, resolved.status, resolved.maxHTMLBytes, render, result)
	}), nil
}

// ScopedHTMLCommandEndpoint is identical to HTMLCommandEndpoint except that it
// opens one Operation DI scope strictly after admission and strict JSON
// decode/validation, resolves Action inside the ReadWrite UOW callback, and
// closes the scope on every exit path using context.WithoutCancel.
func ScopedHTMLCommandEndpoint[Action, Req, Res any](
	ep *Endpoints,
	openScope func(context.Context) (di.Scope, error),
	call func(context.Context, Action, Input[Req]) (Res, error),
	render HTMLRenderer[Res],
	opts ...EndpointOption,
) (http.Handler, error) {
	if openScope == nil || call == nil {
		return nil, uow.ErrOptionsInvalid
	}
	resolved, err := ep.buildOptionsFor(false, true, opts)
	if err != nil {
		return nil, err
	}
	if resolved.status != http.StatusNoContent && render == nil {
		return nil, uow.ErrOptionsInvalid
	}
	return ep.newCommandHandler(resolved, openScope, func(c context.Context, sc di.Scope, in Input[Req]) (Res, error) {
		var zero Res
		action, resolveErr := module.Resolve[Action](c, sc)
		if resolveErr != nil || isNilInterface(action) {
			return zero, ErrApplicationScope
		}
		return call(c, action, in)
	}, func(w http.ResponseWriter, cloned *http.Request, ctx context.Context, wroteHeader *bool, opID string, result Res) {
		writeHTMLCommandSuccess(w, cloned, ctx, wroteHeader, opID, resolved.status, resolved.maxHTMLBytes, render, result)
	}), nil
}

func renderHTMLSafe[Res any](ctx context.Context, render HTMLRenderer[Res], value Res, maxBytes int64) (out []byte, err error) {
	defer func() {
		if recover() != nil {
			out = nil
			err = errors.New("html render panic")
		}
	}()
	out, err = render(ctx, value)
	if err != nil {
		return nil, err
	}
	if int64(len(out)) > maxBytes {
		return nil, errors.New("html render exceeds limit")
	}
	return out, nil
}

func writeHTMLQuerySuccess[Res any](
	w http.ResponseWriter,
	cloned *http.Request,
	ctx context.Context,
	wroteHeader *bool,
	fail func(error),
	status int,
	maxBytes int64,
	render HTMLRenderer[Res],
	result Res,
) {
	body, err := renderHTMLSafe(ctx, render, result, maxBytes)
	if err != nil {
		// Query failures must not report outcome="committed".
		fail(errors.New("INTERNAL"))
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	*wroteHeader = true
	w.WriteHeader(status)
	if cloned.Method == http.MethodHead {
		return
	}
	if _, writeErr := w.Write(body); writeErr != nil {
		slog.Error("HTML query response write failed", "trace_id", cloned.Header.Get("X-Request-ID"))
	}
}

func writeHTMLCommandSuccess[Res any](
	w http.ResponseWriter,
	cloned *http.Request,
	ctx context.Context,
	wroteHeader *bool,
	opID string,
	status int,
	maxBytes int64,
	render HTMLRenderer[Res],
	result Res,
) {
	body, err := renderHTMLSafe(ctx, render, result, maxBytes)
	if err != nil {
		*wroteHeader = true
		writeProblem(w, cloned, http.StatusInternalServerError, "INTERNAL", opID, "committed")
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	*wroteHeader = true
	w.WriteHeader(status)
	if cloned.Method == http.MethodHead {
		return
	}
	if _, writeErr := w.Write(body); writeErr != nil {
		slog.Error("HTML response failed after commit", "operation_id", opID, "outcome", "committed")
	}
}
