// Package toolhttp unidirectionally projects Operation-First aitools
// definitions onto transport/http handlers without modifying transport/http.
package toolhttp

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/pangolin-framework/pangolin/modules/aitools"
	"github.com/pangolin-framework/pangolin/modules/aitools/schema"
	"github.com/pangolin-framework/pangolin/security/identity"
	web "github.com/pangolin-framework/pangolin/transport/http"
)

// SelfManagedConfig configures HTTP admission for ExecutionSelfManaged tool
// definitions that manage their own unit of work without wrapping an outer UOW.
type SelfManagedConfig struct {
	Timeout                time.Duration
	MaxBodyBytes           int64
	Authenticate           func(context.Context, string) (context.Context, error)
	AuthenticateCredential func(context.Context, identity.Credential) (context.Context, error)
	Credentials            web.CredentialExtractor
	ResolveTenant          func(context.Context, *http.Request) (context.Context, error)
	ResolveScope           func(context.Context, *http.Request) (context.Context, error)
	Authorize              func(context.Context, string) error
	Rejected               func(context.Context, error)
}

func (c SelfManagedConfig) valid() bool {
	return c.Timeout > 0 && c.MaxBodyBytes > 0 &&
		(c.Authenticate == nil) != (c.AuthenticateCredential == nil) &&
		c.ResolveTenant != nil && c.ResolveScope != nil && c.Authorize != nil
}

// QueryHandler projects an ExecutionManaged QueryDef onto the existing
// transport/http.QueryEndpoint factory without altering transport/http.
func QueryHandler[In, Out any](
	ep *web.Endpoints,
	def aitools.QueryDef[In, Out],
	decode func(context.Context, web.QueryInput) (In, error),
	extraOpts ...web.EndpointOption,
) (http.Handler, error) {
	if ep == nil || decode == nil || def.Handler == nil || strings.TrimSpace(def.Permission) == "" {
		return nil, aitools.ErrInvalid
	}
	if def.ExecutionMode != aitools.ExecutionManaged {
		return nil, aitools.ErrInvalid
	}
	opts := make([]web.EndpointOption, 0, len(extraOpts)+2)
	opts = append(opts, web.WithPermission(def.Permission))
	if def.EntryCheck != nil {
		opts = append(opts, web.WithEntry(def.EntryCheck))
	}
	opts = append(opts, extraOpts...)
	return web.QueryEndpoint(ep, func(ctx context.Context, in web.QueryInput) (Out, error) {
		var zero Out
		dto, err := decode(ctx, in)
		if err != nil {
			return zero, err
		}
		if err := callValidate(dto); err != nil {
			return zero, web.NewProblemError(http.StatusUnprocessableEntity, "VALIDATION_FAILED", err)
		}
		if def.ResourcePolicy != nil {
			if err := def.ResourcePolicy(ctx, dto); err != nil {
				return zero, err
			}
		}
		return def.Handler(ctx, dto)
	}, opts...)
}

// CommandHandler projects an ExecutionManaged CommandDef onto the existing
// transport/http.CommandEndpoint factory without altering transport/http.
func CommandHandler[In, Out any](
	ep *web.Endpoints,
	def aitools.CommandDef[In, Out],
	extraOpts ...web.EndpointOption,
) (http.Handler, error) {
	if ep == nil || def.Handler == nil || strings.TrimSpace(def.Permission) == "" {
		return nil, aitools.ErrInvalid
	}
	if def.ExecutionMode != aitools.ExecutionManaged {
		return nil, aitools.ErrInvalid
	}
	opts := make([]web.EndpointOption, 0, len(extraOpts)+4)
	opts = append(opts, web.WithPermission(def.Permission))
	if def.EntryCheck != nil {
		opts = append(opts, web.WithEntry(def.EntryCheck))
	}
	if def.ResourcePolicy != nil {
		opts = append(opts, web.WithResourcePolicy(def.ResourcePolicy))
	}
	if strings.TrimSpace(def.IdempotencyOp) != "" {
		opts = append(opts, web.WithIdempotencyHeader("Idempotency-Key", false))
	}
	opts = append(opts, extraOpts...)
	return web.CommandEndpoint(ep, func(ctx context.Context, in web.Input[In]) (Out, error) {
		return def.Handler(ctx, in.Body)
	}, opts...)
}

// SelfManagedQueryHandler exposes an ExecutionSelfManaged QueryDef as an
// http.Handler without opening an outer UOW.
func SelfManagedQueryHandler[In, Out any](
	cfg SelfManagedConfig,
	def aitools.QueryDef[In, Out],
	decode func(context.Context, web.QueryInput) (In, error),
) (http.Handler, error) {
	if !cfg.valid() || decode == nil || def.Handler == nil || strings.TrimSpace(def.Permission) == "" {
		return nil, aitools.ErrInvalid
	}
	if def.ExecutionMode != aitools.ExecutionSelfManaged {
		return nil, aitools.ErrInvalid
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel, cloned, ok := admitSelfManaged(w, r, cfg, def.Permission, def.EntryCheck)
		if !ok {
			if cancel != nil {
				cancel()
			}
			return
		}
		defer cancel()
		if r.Body != nil {
			buf := make([]byte, 1)
			n, _ := r.Body.Read(buf)
			if n > 0 {
				web.WriteError(w, cloned, web.NewProblemError(http.StatusBadRequest, "MALFORMED_REQUEST", schema.ErrMalformedJSON))
				return
			}
		}
		dto, err := decode(ctx, web.QueryInput{Request: cloned})
		if err != nil {
			web.WriteError(w, cloned, err)
			return
		}
		if err := callValidate(dto); err != nil {
			web.WriteError(w, cloned, web.NewProblemError(http.StatusUnprocessableEntity, "VALIDATION_FAILED", err))
			return
		}
		if def.ResourcePolicy != nil {
			if err := def.ResourcePolicy(ctx, dto); err != nil {
				web.WriteError(w, cloned, err)
				return
			}
		}
		out, err := def.Handler(ctx, dto)
		if err != nil {
			web.WriteError(w, cloned, err)
			return
		}
		writeJSON(w, cloned, http.StatusOK, out)
	}), nil
}

// SelfManagedCommandHandler exposes an ExecutionSelfManaged CommandDef as an
// http.Handler without opening an outer UOW.
func SelfManagedCommandHandler[In, Out any](
	cfg SelfManagedConfig,
	def aitools.CommandDef[In, Out],
) (http.Handler, error) {
	if !cfg.valid() || def.Handler == nil || strings.TrimSpace(def.Permission) == "" {
		return nil, aitools.ErrInvalid
	}
	if def.ExecutionMode != aitools.ExecutionSelfManaged {
		return nil, aitools.ErrInvalid
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel, cloned, ok := admitSelfManaged(w, r, cfg, def.Permission, def.EntryCheck)
		if !ok {
			if cancel != nil {
				cancel()
			}
			return
		}
		defer cancel()
		if r.Body == nil {
			web.WriteError(w, cloned, web.NewProblemError(http.StatusBadRequest, "MALFORMED_REQUEST", schema.ErrMalformedJSON))
			return
		}
		raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, cfg.MaxBodyBytes))
		if err != nil {
			var maxErr *http.MaxBytesError
			if errors.As(err, &maxErr) {
				web.WriteError(w, cloned, web.ErrBodyTooLarge)
				return
			}
			web.WriteError(w, cloned, web.NewProblemError(http.StatusBadRequest, "MALFORMED_REQUEST", err))
			return
		}
		dto, err := schema.DecodeStrict[In](raw, cfg.MaxBodyBytes)
		if err != nil {
			status := http.StatusBadRequest
			code := "MALFORMED_REQUEST"
			if errors.Is(err, schema.ErrValidation) {
				status = http.StatusUnprocessableEntity
				code = "VALIDATION_FAILED"
			} else if errors.Is(err, schema.ErrBodyTooLarge) {
				web.WriteError(w, cloned, web.ErrBodyTooLarge)
				return
			}
			web.WriteError(w, cloned, web.NewProblemError(status, code, err))
			return
		}
		if def.ResourcePolicy != nil {
			if err := def.ResourcePolicy(ctx, dto); err != nil {
				web.WriteError(w, cloned, err)
				return
			}
		}
		out, err := def.Handler(ctx, dto)
		if err != nil {
			web.WriteError(w, cloned, err)
			return
		}
		writeJSON(w, cloned, http.StatusOK, out)
	}), nil
}

func admitSelfManaged(w http.ResponseWriter, r *http.Request, cfg SelfManagedConfig, perm string, entry func(context.Context) error) (context.Context, context.CancelFunc, *http.Request, bool) {
	ctx, cancel := context.WithTimeout(r.Context(), cfg.Timeout)
	cloned := r.Clone(ctx)
	fail := func(err error) {
		if cfg.Rejected != nil {
			cfg.Rejected(ctx, err)
		}
		web.WriteError(w, cloned, err)
	}
	extractor := cfg.Credentials
	if extractor == nil {
		extractor = web.BearerCredentials()
	}
	cred, ok, err := extractor(cloned)
	if err != nil || !ok {
		if err == nil {
			err = identity.ErrUnauthenticated
		}
		fail(err)
		return nil, cancel, cloned, false
	}
	if cfg.AuthenticateCredential != nil {
		ctx, err = cfg.AuthenticateCredential(ctx, cred)
	} else {
		ctx, err = cfg.Authenticate(ctx, cred.Value)
	}
	if err != nil {
		fail(err)
		return nil, cancel, cloned, false
	}
	cloned = cloned.WithContext(ctx)
	ctx, err = cfg.ResolveTenant(ctx, cloned)
	if err != nil {
		fail(err)
		return nil, cancel, cloned, false
	}
	cloned = cloned.WithContext(ctx)
	ctx, err = cfg.ResolveScope(ctx, cloned)
	if err != nil {
		fail(err)
		return nil, cancel, cloned, false
	}
	cloned = cloned.WithContext(ctx)
	if err := cfg.Authorize(ctx, perm); err != nil {
		fail(err)
		return nil, cancel, cloned, false
	}
	if entry != nil {
		if err := entry(ctx); err != nil {
			fail(err)
			return nil, cancel, cloned, false
		}
	}
	return ctx, cancel, cloned, true
}

func callValidate[T any](v T) error {
	if val, ok := any(v).(interface{ Validate() error }); ok {
		return val.Validate()
	}
	if val, ok := any(&v).(interface{ Validate() error }); ok {
		return val.Validate()
	}
	return nil
}

func writeJSON(w http.ResponseWriter, r *http.Request, status int, v any) {
	raw, err := json.Marshal(v)
	if err != nil {
		web.WriteError(w, r, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write(raw)
}
