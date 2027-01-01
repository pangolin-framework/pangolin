package http

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"reflect"
	"strings"
	"time"
	"unicode"

	"github.com/pangolin-framework/pangolin/application"
	kcache "github.com/pangolin-framework/pangolin/kernel/cache"
	"github.com/pangolin-framework/pangolin/kernel/di"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/security/identity"
)

const defaultMaxHTMLBytes int64 = 2 << 20

// EndpointConfig holds shared transport dependencies configured once at startup
// and reused across every CommandEndpoint and QueryEndpoint without rebuilding
// pipelines per request.
type EndpointConfig struct {
	Timeout      time.Duration
	MaxBodyBytes int64
	Manager      uow.UnitOfWorkManager
	// Authenticate verifies a Bearer credential string. Exactly one of
	// Authenticate or AuthenticateCredential must be configured.
	Authenticate func(context.Context, string) (context.Context, error)
	// AuthenticateCredential verifies a full extracted credential.
	AuthenticateCredential func(context.Context, identity.Credential) (context.Context, error)
	// Credentials extracts a credential from the request (nil defaults to Bearer).
	Credentials   CredentialExtractor
	ResolveTenant func(context.Context, *http.Request) (context.Context, error)
	ResolveScope  func(context.Context, *http.Request) (context.Context, error)
	// Authorize checks permission strings configured via WithPermission.
	Authorize func(context.Context, string) error
	// Rejected records a safe, independent security event without altering outcome.
	Rejected func(context.Context, error)
}

// Endpoints is an immutable factory holder for typed HTTP command and query handlers.
type Endpoints struct {
	config EndpointConfig
}

// NewEndpoints validates cfg and returns a reusable endpoint factory.
func NewEndpoints(cfg EndpointConfig) (*Endpoints, error) {
	if cfg.Timeout <= 0 || cfg.MaxBodyBytes <= 0 || isNilInterface(cfg.Manager) ||
		(cfg.Authenticate == nil) == (cfg.AuthenticateCredential == nil) ||
		cfg.ResolveTenant == nil || cfg.ResolveScope == nil {
		return nil, uow.ErrOptionsInvalid
	}
	return &Endpoints{config: cfg}, nil
}

// Input delivers the strictly decoded JSON body, cloned request and optional
// extracted idempotency key to a CommandEndpoint handler.
type Input[Req any] struct {
	Body           Req
	Request        *http.Request
	IdempotencyKey string
}

// QueryInput delivers the cloned request to a QueryEndpoint handler.
type QueryInput struct {
	Request *http.Request
}

// EndpointOption configures an individual CommandEndpoint or QueryEndpoint.
type EndpointOption func(*endpointOptions) error

type endpointOptions struct {
	timeout             time.Duration
	maxBodyBytes        int64
	maxHTMLBytes        int64
	maxHTMLBytesSet     bool
	scopeCleanupTimeout time.Duration
	scopeCleanupSet     bool
	status              int
	permission          string
	entry               func(context.Context) error
	idempotencyHeader   string
	idempotencyRequired bool
	resourcePolicy      func(context.Context, any) error
	resourceCheck       func(context.Context, *http.Request) error
	queryOpts           []QueryDecodeOption
	allowAnonymous      bool
	anonymousTenant     func(*http.Request) (string, error)
}

// WithQueryDecodeOptions configures strict query/path decoding on TypedQueryEndpoint.
func WithQueryDecodeOptions(opts ...QueryDecodeOption) EndpointOption {
	return func(o *endpointOptions) error {
		for _, opt := range opts {
			if opt == nil {
				return uow.ErrOptionsInvalid
			}
		}
		o.queryOpts = append(o.queryOpts, opts...)
		return nil
	}
}

// TypedQueryInput delivers the strictly decoded query/path DTO and cloned request
// to a TypedQueryEndpoint handler.
type TypedQueryInput[Req any] struct {
	Query   Req
	Request *http.Request
}

// WithAnonymousAllowed opts a strictly read-only endpoint into unauthenticated
// access for Public scopes when no credential is supplied. It is rejected at
// construction on command endpoints, and if a request carries a credential that
// fails authentication, it never falls back to anonymous.
func WithAnonymousAllowed(tenantResolver func(*http.Request) (string, error)) EndpointOption {
	return func(o *endpointOptions) error {
		if tenantResolver == nil {
			return uow.ErrOptionsInvalid
		}
		o.allowAnonymous = true
		o.anonymousTenant = tenantResolver
		return nil
	}
}

// WithPermission requires Authorize(ctx, permission) at entry before body
// decoding or UOW admission.
func WithPermission(permission string) EndpointOption {
	return func(o *endpointOptions) error {
		if strings.TrimSpace(permission) == "" {
			return uow.ErrOptionsInvalid
		}
		o.permission = permission
		return nil
	}
}

// WithEntry registers an explicit entry policy check run before decoding or UOW
// admission. When combined with WithPermission, both checks must pass.
func WithEntry(fn func(context.Context) error) EndpointOption {
	return func(o *endpointOptions) error {
		if fn == nil {
			return uow.ErrOptionsInvalid
		}
		o.entry = fn
		return nil
	}
}

// WithPublicEntry declares an intentional non-permission entry policy (such as
// a public or custom-guarded endpoint) with a required non-empty reason so
// static authorization checks distinguish deliberate choices from omissions.
func WithPublicEntry(reason string, fn func(context.Context) error) EndpointOption {
	return func(o *endpointOptions) error {
		if strings.TrimSpace(reason) == "" || fn == nil {
			return uow.ErrOptionsInvalid
		}
		o.entry = fn
		return nil
	}
}

// WithStatus overrides the default 200 OK success HTTP status code (must be 2xx).
func WithStatus(code int) EndpointOption {
	return func(o *endpointOptions) error {
		if code < 200 || code > 299 {
			return uow.ErrOptionsInvalid
		}
		o.status = code
		return nil
	}
}

// WithIdempotencyHeader reads header into Input.IdempotencyKey. When required is
// true, a missing or blank header fails with 400 MALFORMED_REQUEST before UOW admission.
func WithIdempotencyHeader(header string, required bool) EndpointOption {
	return func(o *endpointOptions) error {
		trimmed := strings.TrimSpace(header)
		if trimmed == "" {
			return uow.ErrOptionsInvalid
		}
		o.idempotencyHeader = trimmed
		o.idempotencyRequired = required
		return nil
	}
}

// WithResourcePolicy registers a typed resource policy executed inside the
// admitted command transaction with the decoded request body before the handler.
func WithResourcePolicy[Req any](fn func(context.Context, Req) error) EndpointOption {
	return func(o *endpointOptions) error {
		if fn == nil {
			return uow.ErrOptionsInvalid
		}
		o.resourcePolicy = func(ctx context.Context, raw any) error {
			req, ok := raw.(Req)
			if !ok {
				return uow.ErrOptionsInvalid
			}
			return fn(ctx, req)
		}
		return nil
	}
}

// WithResourceCheck registers a request-aware resource check executed inside
// the admitted unit of work before the handler runs.
func WithResourceCheck(fn func(context.Context, *http.Request) error) EndpointOption {
	return func(o *endpointOptions) error {
		if fn == nil {
			return uow.ErrOptionsInvalid
		}
		o.resourceCheck = fn
		return nil
	}
}

// WithTimeout overrides the base request timeout for one endpoint.
func WithTimeout(d time.Duration) EndpointOption {
	return func(o *endpointOptions) error {
		if d <= 0 {
			return uow.ErrOptionsInvalid
		}
		o.timeout = d
		return nil
	}
}

// WithMaxBodyBytes overrides the base maximum request body size for one endpoint.
func WithMaxBodyBytes(n int64) EndpointOption {
	return func(o *endpointOptions) error {
		if n <= 0 {
			return uow.ErrOptionsInvalid
		}
		o.maxBodyBytes = n
		return nil
	}
}

func (ep *Endpoints) buildOptions(query bool, opts []EndpointOption) (endpointOptions, error) {
	return ep.buildOptionsFor(query, false, opts)
}

func (ep *Endpoints) buildOptionsFor(query, html bool, opts []EndpointOption) (endpointOptions, error) {
	return ep.buildOptionsForMode(query, false, html, opts)
}

func (ep *Endpoints) buildOptionsForMode(query, typedQuery, html bool, opts []EndpointOption) (endpointOptions, error) {
	if ep == nil {
		return endpointOptions{}, uow.ErrOptionsInvalid
	}
	resolved := endpointOptions{
		timeout:             ep.config.Timeout,
		maxBodyBytes:        ep.config.MaxBodyBytes,
		maxHTMLBytes:        defaultMaxHTMLBytes,
		scopeCleanupTimeout: ep.config.Timeout,
		status:              http.StatusOK,
	}
	for _, opt := range opts {
		if opt == nil {
			return endpointOptions{}, uow.ErrOptionsInvalid
		}
		if err := opt(&resolved); err != nil {
			return endpointOptions{}, err
		}
	}
	if !resolved.scopeCleanupSet {
		resolved.scopeCleanupTimeout = resolved.timeout
	}
	if resolved.permission == "" && resolved.entry == nil {
		return endpointOptions{}, uow.ErrOptionsInvalid
	}
	if resolved.permission != "" && ep.config.Authorize == nil {
		return endpointOptions{}, uow.ErrOptionsInvalid
	}
	if query && resolved.idempotencyHeader != "" {
		return endpointOptions{}, uow.ErrOptionsInvalid
	}
	if query && !typedQuery && (resolved.resourcePolicy != nil || len(resolved.queryOpts) > 0) {
		return endpointOptions{}, uow.ErrOptionsInvalid
	}
	if !query && len(resolved.queryOpts) > 0 {
		return endpointOptions{}, uow.ErrOptionsInvalid
	}
	if !query && resolved.allowAnonymous {
		return endpointOptions{}, uow.ErrOptionsInvalid
	}
	if !html && (resolved.maxHTMLBytesSet || resolved.scopeCleanupSet) {
		return endpointOptions{}, uow.ErrOptionsInvalid
	}
	return resolved, nil
}

// CommandEndpoint builds a startup-initialized, type-safe HTTP handler for a
// write command. It enforces the full security and transaction sequence:
// Trace/Timeout -> Auth -> Tenant -> Scope -> Entry Policy -> MaxBytes/Strict
// JSON Decode/Validate -> ReadWrite UOW -> Resource Policy -> Handler ->
// Confirmed Commit -> Serialize & 2xx response.
func CommandEndpoint[Req, Res any](ep *Endpoints, handler func(context.Context, Input[Req]) (Res, error), opts ...EndpointOption) (http.Handler, error) {
	if handler == nil {
		return nil, uow.ErrOptionsInvalid
	}
	resolved, err := ep.buildOptionsFor(false, false, opts)
	if err != nil {
		return nil, err
	}
	h := ep.newCommandHandler(resolved, nil, func(c context.Context, _ di.Scope, in Input[Req]) (Res, error) {
		return handler(c, in)
	}, func(w http.ResponseWriter, cloned *http.Request, _ context.Context, wroteHeader *bool, opID string, result Res) {
		encoded, marshalErr := marshalResponse(result)
		if marshalErr != nil {
			*wroteHeader = true
			writeProblem(w, cloned, http.StatusInternalServerError, "INTERNAL", opID, "committed")
			return
		}
		w.Header().Set("Content-Type", "application/json")
		*wroteHeader = true
		w.WriteHeader(resolved.status)
		if _, writeErr := w.Write(encoded); writeErr != nil {
			slog.Error("HTTP response failed after commit", "operation_id", opID, "outcome", "committed")
		}
	})
	return wrapEndpointSchema(h, endpointSchemaMeta{
		reqType:       reflect.TypeFor[Req](),
		resType:       reflect.TypeFor[Res](),
		successStatus: resolved.status,
	}), nil
}

func (ep *Endpoints) newCommandHandler[Req, Res any](
	resolved endpointOptions,
	openScope func(context.Context) (di.Scope, error),
	run func(context.Context, di.Scope, Input[Req]) (Res, error),
	writeSuccess func(http.ResponseWriter, *http.Request, context.Context, *bool, string, Res),
) http.Handler {
	cfg := ep.config
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel, cloned, fail, ok := ep.admit(w, r, resolved)
		if !ok {
			if cancel != nil {
				cancel()
			}
			return
		}
		defer cancel()
		wroteHeader := false
		var opID string
		defer func() {
			if recover() != nil {
				if wroteHeader {
					slog.Error("HTTP response panicked after header write", "operation_id", opID, "outcome", "committed")
					return
				}
				fail(errors.New("INTERNAL"))
			}
		}()

		raw, err := readBoundedBody(w, cloned, resolved.maxBodyBytes)
		if err != nil {
			fail(err)
			return
		}
		idemKey := ""
		if resolved.idempotencyHeader != "" {
			values := cloned.Header.Values(resolved.idempotencyHeader)
			if len(values) > 1 {
				fail(NewProblemError(http.StatusBadRequest, "MALFORMED_REQUEST", ErrValidation))
				return
			}
			if len(values) == 1 {
				idemKey = strings.TrimSpace(values[0])
			}
			if resolved.idempotencyRequired && idemKey == "" {
				fail(NewProblemError(http.StatusBadRequest, "MALFORMED_REQUEST", ErrValidation))
				return
			}
		}
		body, err := decodeStrictJSON[Req](raw)
		if err != nil {
			fail(err)
			return
		}
		if _, exists := cfg.Manager.Current(ctx); exists {
			fail(uow.ErrBusy)
			return
		}

		var sc di.Scope
		if openScope != nil {
			var scopeErr error
			sc, scopeErr = openScope(ctx)
			if scopeErr != nil || isNilInterface(sc) {
				fail(ErrApplicationScope)
				return
			}
			defer func() {
				closeCtx, closeCancel := context.WithTimeout(context.WithoutCancel(ctx), resolved.scopeCleanupTimeout)
				defer closeCancel()
				if closeErr := sc.Close(closeCtx); closeErr != nil {
					slog.Error("HTTP endpoint DI scope cleanup failed",
						"code", ErrApplicationScope.Error(),
						"operation_id", opID,
						"trace_id", cloned.Header.Get("X-Request-ID"),
					)
				}
			}()
		}

		var result Res
		err = application.Command(ctx, cfg.Manager, func(c context.Context) error {
			if s, hasScope := cfg.Manager.Current(c); hasScope {
				opID = s.ID()
			}
			if resolved.resourcePolicy != nil {
				if err := resolved.resourcePolicy(c, body); err != nil {
					return err
				}
			}
			if resolved.resourceCheck != nil {
				if err := resolved.resourceCheck(c, cloned); err != nil {
					return err
				}
			}
			var workErr error
			result, workErr = run(c, sc, Input[Req]{Body: body, Request: cloned, IdempotencyKey: idemKey})
			return workErr
		})
		if err != nil {
			fail(err)
			return
		}
		if resolved.status == http.StatusNoContent {
			wroteHeader = true
			w.WriteHeader(http.StatusNoContent)
			return
		}
		writeSuccess(w, cloned, ctx, &wroteHeader, opID, result)
	})
}

// QueryEndpoint builds a startup-initialized, type-safe HTTP handler for a
// read-only query. Request bodies are rejected as 400 MALFORMED_REQUEST; the
// handler runs inside a ReadOnly unit of work and encodes its result only after
// the short read transaction finishes cleanly.
func QueryEndpoint[Res any](ep *Endpoints, handler func(context.Context, QueryInput) (Res, error), opts ...EndpointOption) (http.Handler, error) {
	if handler == nil {
		return nil, uow.ErrOptionsInvalid
	}
	resolved, err := ep.buildOptionsFor(true, false, opts)
	if err != nil {
		return nil, err
	}
	h := ep.newQueryHandler(resolved, nil, func(c context.Context, _ di.Scope, in QueryInput) (Res, error) {
		return handler(c, in)
	}, func(w http.ResponseWriter, cloned *http.Request, _ context.Context, wroteHeader *bool, _ func(error), result Res) {
		*wroteHeader = true
		writeResultWithStatus(w, cloned, resolved.status, result)
	})
	return wrapEndpointSchema(h, endpointSchemaMeta{
		resType:       reflect.TypeFor[Res](),
		successStatus: resolved.status,
	}), nil
}

// TypedQueryEndpoint builds a startup-initialized, type-safe HTTP handler for a
// read-only query that strictly decodes query and path parameters into Req
// (including optional paging.PageRequest), invokes Req.Validate() before opening
// a ReadOnly unit of work, supports WithResourcePolicy[Req], and advertises
// OpenAPI 3.1 parameter and response schemas automatically via VersionedRouter.
func TypedQueryEndpoint[Req, Res any](ep *Endpoints, handler func(context.Context, TypedQueryInput[Req]) (Res, error), opts ...EndpointOption) (http.Handler, error) {
	if handler == nil {
		return nil, uow.ErrOptionsInvalid
	}
	if _, err := compileQueryStruct(reflect.TypeFor[Req]()); err != nil {
		return nil, errors.Join(uow.ErrOptionsInvalid, err)
	}
	resolved, err := ep.buildOptionsForMode(true, true, false, opts)
	if err != nil {
		return nil, err
	}
	if _, err := resolveQueryDecodeConfig(resolved.queryOpts); err != nil {
		return nil, errors.Join(uow.ErrOptionsInvalid, err)
	}
	queryOpts := append([]QueryDecodeOption(nil), resolved.queryOpts...)
	cfg := ep.config
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel, cloned, fail, ok := ep.admit(w, r, resolved)
		if !ok {
			if cancel != nil {
				cancel()
			}
			return
		}
		defer cancel()
		wroteHeader := false
		defer func() {
			if recover() != nil {
				if wroteHeader {
					slog.Error("HTTP query response panicked after header write", "trace_id", cloned.Header.Get("X-Request-ID"))
					return
				}
				fail(errors.New("INTERNAL"))
			}
		}()

		raw, err := readBoundedBody(w, cloned, resolved.maxBodyBytes)
		if err != nil {
			fail(err)
			return
		}
		if len(raw) != 0 {
			fail(NewProblemError(http.StatusBadRequest, "MALFORMED_REQUEST", ErrValidation))
			return
		}
		reqDTO, err := DecodeQuery[Req](cloned, queryOpts...)
		if err != nil {
			fail(err)
			return
		}
		if _, exists := cfg.Manager.Current(ctx); exists {
			fail(uow.ErrBusy)
			return
		}
		var result Res
		err = application.Query(ctx, cfg.Manager, func(c context.Context) error {
			if resolved.resourcePolicy != nil {
				if err := resolved.resourcePolicy(c, reqDTO); err != nil {
					return err
				}
			}
			if resolved.resourceCheck != nil {
				if err := resolved.resourceCheck(c, cloned); err != nil {
					return err
				}
			}
			var workErr error
			result, workErr = handler(c, TypedQueryInput[Req]{Query: reqDTO, Request: cloned})
			return workErr
		})
		if err != nil {
			fail(err)
			return
		}
		if resolved.status == http.StatusNoContent {
			wroteHeader = true
			w.WriteHeader(http.StatusNoContent)
			return
		}
		wroteHeader = true
		writeResultWithStatus(w, cloned, resolved.status, result)
	})
	return wrapEndpointSchema(h, endpointSchemaMeta{
		queryType:     reflect.TypeFor[Req](),
		resType:       reflect.TypeFor[Res](),
		successStatus: resolved.status,
	}), nil
}

func (ep *Endpoints) newQueryHandler[Res any](
	resolved endpointOptions,
	openScope func(context.Context) (di.Scope, error),
	run func(context.Context, di.Scope, QueryInput) (Res, error),
	writeSuccess func(http.ResponseWriter, *http.Request, context.Context, *bool, func(error), Res),
) http.Handler {
	cfg := ep.config
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel, cloned, fail, ok := ep.admit(w, r, resolved)
		if !ok {
			if cancel != nil {
				cancel()
			}
			return
		}
		defer cancel()
		wroteHeader := false
		defer func() {
			if recover() != nil {
				if wroteHeader {
					slog.Error("HTTP query response panicked after header write", "trace_id", cloned.Header.Get("X-Request-ID"))
					return
				}
				fail(errors.New("INTERNAL"))
			}
		}()

		raw, err := readBoundedBody(w, cloned, resolved.maxBodyBytes)
		if err != nil {
			fail(err)
			return
		}
		if len(raw) != 0 {
			fail(NewProblemError(http.StatusBadRequest, "MALFORMED_REQUEST", ErrValidation))
			return
		}

		if _, exists := cfg.Manager.Current(ctx); exists {
			fail(uow.ErrBusy)
			return
		}

		var sc di.Scope
		if openScope != nil {
			var scopeErr error
			sc, scopeErr = openScope(ctx)
			if scopeErr != nil || isNilInterface(sc) {
				fail(ErrApplicationScope)
				return
			}
			defer func() {
				closeCtx, closeCancel := context.WithTimeout(context.WithoutCancel(ctx), resolved.scopeCleanupTimeout)
				defer closeCancel()
				if closeErr := sc.Close(closeCtx); closeErr != nil {
					slog.Error("HTTP endpoint DI scope cleanup failed",
						"code", ErrApplicationScope.Error(),
						"trace_id", cloned.Header.Get("X-Request-ID"),
					)
				}
			}()
		}

		var result Res
		err = application.Query(ctx, cfg.Manager, func(c context.Context) error {
			if resolved.resourceCheck != nil {
				if err := resolved.resourceCheck(c, cloned); err != nil {
					return err
				}
			}
			var workErr error
			result, workErr = run(c, sc, QueryInput{Request: cloned})
			return workErr
		})
		if err != nil {
			fail(err)
			return
		}
		if resolved.status == http.StatusNoContent {
			wroteHeader = true
			w.WriteHeader(http.StatusNoContent)
			return
		}
		writeSuccess(w, cloned, ctx, &wroteHeader, fail, result)
	})
}

func (ep *Endpoints) admit(w http.ResponseWriter, r *http.Request, resolved endpointOptions) (ctx context.Context, cancel context.CancelFunc, cloned *http.Request, fail func(error), ok bool) {
	cfg := ep.config
	ctx, cancel = context.WithTimeout(r.Context(), resolved.timeout)
	ctx = kcache.WithRequestMemo(ctx)
	cloned = r.Clone(ctx)
	cloned.Header.Set("X-Request-ID", rand.Text())
	fail = func(err error) {
		notifyRejected(cfg.Rejected, cloned.Context(), err)
		WriteError(w, cloned, err)
	}
	defer func() {
		if recover() != nil {
			ok = false
			fail(errors.New("INTERNAL"))
		}
	}()

	extract := cfg.Credentials
	if extract == nil {
		extract = BearerCredentials()
	}
	credential, present, extractErr := extract(cloned)
	if extractErr != nil {
		fail(extractErr)
		return nil, cancel, cloned, fail, false
	}
	if !present || credential.Value == "" {
		if !present && resolved.allowAnonymous && resolved.anonymousTenant != nil {
			tenantID, tenantErr := resolved.anonymousTenant(cloned)
			if tenantErr != nil || strings.TrimSpace(tenantID) == "" || tenantID == "*" {
				fail(identity.ErrUnauthenticated)
				return nil, cancel, cloned, fail, false
			}
			anonCtx, anonErr := identity.WithAnonymous(ctx, tenantID)
			if anonErr != nil {
				fail(anonErr)
				return nil, cancel, cloned, fail, false
			}
			ctx = anonCtx
		} else {
			fail(identity.ErrUnauthenticated)
			return nil, cancel, cloned, fail, false
		}
	} else if cfg.AuthenticateCredential != nil {
		authenticated, err := cfg.AuthenticateCredential(ctx, credential)
		if err != nil {
			fail(err)
			return nil, cancel, cloned, fail, false
		}
		ctx = authenticated
	} else {
		if credential.Kind != identity.BearerKind {
			fail(identity.ErrUnauthenticated)
			return nil, cancel, cloned, fail, false
		}
		authenticated, err := cfg.Authenticate(ctx, credential.Value)
		if err != nil {
			fail(err)
			return nil, cancel, cloned, fail, false
		}
		ctx = authenticated
	}
	cloned = cloned.WithContext(ctx)
	var err error
	ctx, err = cfg.ResolveTenant(ctx, cloned)
	if err != nil {
		fail(err)
		return nil, cancel, cloned, fail, false
	}
	cloned = cloned.WithContext(ctx)
	ctx, err = cfg.ResolveScope(ctx, cloned)
	if err != nil {
		fail(err)
		return nil, cancel, cloned, fail, false
	}
	cloned = cloned.WithContext(ctx)
	if resolved.permission != "" {
		if err = cfg.Authorize(ctx, resolved.permission); err != nil {
			fail(err)
			return nil, cancel, cloned, fail, false
		}
	}
	if resolved.entry != nil {
		if err = resolved.entry(ctx); err != nil {
			fail(err)
			return nil, cancel, cloned, fail, false
		}
	}
	return ctx, cancel, cloned, fail, true
}

func readBoundedBody(w http.ResponseWriter, r *http.Request, limit int64) ([]byte, error) {
	if r.Body == nil {
		return nil, nil
	}
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, limit))
	if err != nil {
		var large *http.MaxBytesError
		if errors.As(err, &large) {
			return nil, ErrBodyTooLarge
		}
		return nil, ErrValidation
	}
	return raw, nil
}

func decodeStrictJSON[Req any](raw []byte) (Req, error) {
	var body Req
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) || !json.Valid(trimmed) {
		return body, NewProblemError(http.StatusBadRequest, "MALFORMED_REQUEST", ErrValidation)
	}
	if err := rejectDuplicateJSONKeys(trimmed); err != nil {
		return body, NewProblemError(http.StatusBadRequest, "MALFORMED_REQUEST", errors.Join(ErrValidation, err))
	}
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&body); err != nil {
		return body, NewProblemError(http.StatusBadRequest, "MALFORMED_REQUEST", errors.Join(ErrValidation, err))
	}
	var trailing any
	if err := dec.Decode(&trailing); !errors.Is(err, io.EOF) {
		return body, NewProblemError(http.StatusBadRequest, "MALFORMED_REQUEST", ErrValidation)
	}
	if isNilInterface(body) {
		return body, NewProblemError(http.StatusBadRequest, "MALFORMED_REQUEST", ErrValidation)
	}
	if v, ok := any(body).(interface{ Validate() error }); ok {
		if !isNilInterface(v) {
			if err := v.Validate(); err != nil {
				return body, NewProblemError(http.StatusUnprocessableEntity, "VALIDATION_FAILED", errors.Join(ErrValidation, err))
			}
		}
	} else if v, ok := any(&body).(interface{ Validate() error }); ok {
		if err := v.Validate(); err != nil {
			return body, NewProblemError(http.StatusUnprocessableEntity, "VALIDATION_FAILED", errors.Join(ErrValidation, err))
		}
	}
	return body, nil
}

func rejectDuplicateJSONKeys(raw []byte) error {
	dec := json.NewDecoder(bytes.NewReader(raw))
	type frame struct {
		isObj     bool
		expectKey bool
		seen      map[string]struct{}
	}
	var stack []frame
	for {
		tok, err := dec.Token()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		if d, ok := tok.(json.Delim); ok {
			switch d {
			case '{':
				if len(stack) > 0 && stack[len(stack)-1].isObj {
					stack[len(stack)-1].expectKey = true
				}
				stack = append(stack, frame{isObj: true, expectKey: true, seen: map[string]struct{}{}})
			case '[':
				if len(stack) > 0 && stack[len(stack)-1].isObj {
					stack[len(stack)-1].expectKey = true
				}
				stack = append(stack, frame{isObj: false})
			case '}', ']':
				if len(stack) == 0 {
					return ErrValidation
				}
				stack = stack[:len(stack)-1]
			}
			continue
		}
		if len(stack) > 0 && stack[len(stack)-1].isObj {
			top := &stack[len(stack)-1]
			if top.expectKey {
				key, ok := tok.(string)
				if !ok {
					return ErrValidation
				}
				folded := canonicalFold(key)
				if _, dup := top.seen[folded]; dup {
					return ErrValidation
				}
				top.seen[folded] = struct{}{}
				top.expectKey = false
			} else {
				top.expectKey = true
			}
		}
	}
}

func canonicalFold(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		minR := r
		for next := unicode.SimpleFold(r); next != r; next = unicode.SimpleFold(next) {
			if next < minR {
				minR = next
			}
		}
		b.WriteRune(minR)
	}
	return b.String()
}

func writeResultWithStatus(w http.ResponseWriter, r *http.Request, status int, result any) {
	raw, err := marshalResponse(result)
	if err != nil {
		WriteError(w, r, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write(raw)
}

func isNilInterface(value any) bool {
	if value == nil {
		return true
	}
	v := reflect.ValueOf(value)
	switch v.Kind() {
	case reflect.Chan, reflect.Func, reflect.Interface, reflect.Map, reflect.Ptr, reflect.Slice:
		return v.IsNil()
	default:
		return false
	}
}
