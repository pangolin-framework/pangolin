// Package http exposes RFC 7644 SCIM 2.0 HTTP endpoints under /scim/v2 guarded
// by scim.provision permission, optional rate limiting, strict body size caps,
// UOW wrapping, and AdminSecurityHeadersConfig.
package http

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"

	"github.com/pangolin-framework/pangolin/modules/scim"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/platform/ratelimit"
	"github.com/pangolin-framework/pangolin/security/policy"
	"github.com/pangolin-framework/pangolin/security/scope"
	transport "github.com/pangolin-framework/pangolin/transport/http"
)

// RateLimiter matches *ratelimit.Engine.
type RateLimiter interface {
	Allow(ctx context.Context, sub ratelimit.Subject) (ratelimit.Decision, error)
}

// Options configures the SCIM 2.0 HTTP handler.
type Options struct {
	Service        *scim.Service
	Authorizer     policy.Authorizer
	UOW            uow.UnitOfWorkManager
	RateLimiter    RateLimiter
	BasePath       string
	MaxBodyBytes   int64
	ResolveContext func(*http.Request) (context.Context, error)
}

// NewHandler constructs an HTTP handler exposing RFC 7644 SCIM 2.0 endpoints.
// Both Service and Authorizer are required (fail closed).
func NewHandler(opts Options) (http.Handler, error) {
	if opts.Service == nil || opts.Authorizer == nil {
		return nil, scim.ErrInvalid
	}
	base := strings.TrimRight(strings.TrimSpace(opts.BasePath), "/")
	if base == "" {
		base = "/scim/v2"
	}
	maxBody := opts.MaxBodyBytes
	if maxBody <= 0 {
		maxBody = 1 << 20 // 1 MiB
	}
	mux := http.NewServeMux()

	guard := func(write bool, fn func(http.ResponseWriter, *http.Request)) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			ctx := r.Context()
			if opts.ResolveContext != nil {
				resolved, err := opts.ResolveContext(r)
				if err != nil {
					writeSCIMError(w, http.StatusUnauthorized, "", "authentication failed")
					return
				}
				ctx = resolved
			}
			b, ok := scope.Current(ctx)
			if !ok || b.Ref.TenantID == "" {
				writeSCIMError(w, http.StatusForbidden, "", "tenant scope required")
				return
			}
			if opts.RateLimiter != nil {
				dec, err := opts.RateLimiter.Allow(ctx, ratelimit.Subject{
					Endpoint: base,
					TenantID: b.Ref.TenantID,
					UserID:   b.Principal.ID,
					ClientIP: clientIP(r),
				})
				if err != nil {
					writeSCIMError(w, http.StatusServiceUnavailable, "", "rate limiter unavailable")
					return
				}
				if !dec.Allowed {
					writeSCIMError(w, http.StatusTooManyRequests, "", "rate limit exceeded")
					return
				}
			}
			exec := func(runCtx context.Context) error {
				if err := policy.Require(runCtx, opts.Authorizer, scim.PermissionProvision, nil); err != nil {
					return err
				}
				fn(w, r.WithContext(runCtx))
				return nil
			}
			var err error
			if opts.UOW != nil {
				mode := uow.ReadOnly
				if write {
					mode = uow.ReadWrite
				}
				err = opts.UOW.Within(ctx, uow.Options{Mode: mode, Transaction: uow.Transactional}, exec)
			} else {
				err = exec(ctx)
			}
			if err != nil {
				writeErr(w, err)
			}
		}
	}

	decode := func(w http.ResponseWriter, r *http.Request, dst any) bool {
		defer func() { _ = r.Body.Close() }()
		raw, err := io.ReadAll(io.LimitReader(r.Body, maxBody+1))
		if err != nil {
			writeSCIMError(w, http.StatusBadRequest, "invalidSyntax", "failed to read body")
			return false
		}
		if int64(len(raw)) > maxBody {
			writeSCIMError(w, http.StatusRequestEntityTooLarge, "tooMany", "request payload exceeds max size")
			return false
		}
		if len(bytes.TrimSpace(raw)) == 0 {
			writeSCIMError(w, http.StatusBadRequest, "invalidSyntax", "empty request body")
			return false
		}
		if err := json.Unmarshal(raw, dst); err != nil {
			writeSCIMError(w, http.StatusBadRequest, "invalidSyntax", "invalid JSON payload")
			return false
		}
		return true
	}

	mux.HandleFunc("GET "+base+"/ServiceProviderConfig", guard(false, func(w http.ResponseWriter, _ *http.Request) {
		writeSCIM(w, http.StatusOK, opts.Service.ServiceProviderConfig())
	}))
	mux.HandleFunc("GET "+base+"/ResourceTypes", guard(false, func(w http.ResponseWriter, _ *http.Request) {
		writeSCIM(w, http.StatusOK, opts.Service.ResourceTypes())
	}))
	mux.HandleFunc("GET "+base+"/Schemas", guard(false, func(w http.ResponseWriter, _ *http.Request) {
		writeSCIM(w, http.StatusOK, opts.Service.Schemas())
	}))

	mux.HandleFunc("GET "+base+"/Users", guard(false, func(w http.ResponseWriter, r *http.Request) {
		start, count := parsePage(r)
		resp, err := opts.Service.ListUsers(r.Context(), r.URL.Query().Get("filter"), start, count)
		if err != nil {
			writeErr(w, err)
			return
		}
		writeSCIM(w, http.StatusOK, resp)
	}))
	mux.HandleFunc("POST "+base+"/Users", guard(true, func(w http.ResponseWriter, r *http.Request) {
		var req scim.UserResource
		if !decode(w, r, &req) {
			return
		}
		u, err := opts.Service.CreateUser(r.Context(), req)
		if err != nil {
			writeErr(w, err)
			return
		}
		writeSCIM(w, http.StatusCreated, u)
	}))
	mux.HandleFunc("GET "+base+"/Users/{id}", guard(false, func(w http.ResponseWriter, r *http.Request) {
		u, err := opts.Service.GetUser(r.Context(), r.PathValue("id"))
		if err != nil {
			writeErr(w, err)
			return
		}
		writeSCIM(w, http.StatusOK, u)
	}))
	mux.HandleFunc("PUT "+base+"/Users/{id}", guard(true, func(w http.ResponseWriter, r *http.Request) {
		var req scim.UserResource
		if !decode(w, r, &req) {
			return
		}
		u, err := opts.Service.ReplaceUser(r.Context(), r.PathValue("id"), req)
		if err != nil {
			writeErr(w, err)
			return
		}
		writeSCIM(w, http.StatusOK, u)
	}))
	mux.HandleFunc("PATCH "+base+"/Users/{id}", guard(true, func(w http.ResponseWriter, r *http.Request) {
		var req scim.PatchOp
		if !decode(w, r, &req) {
			return
		}
		u, err := opts.Service.PatchUser(r.Context(), r.PathValue("id"), req.Operations)
		if err != nil {
			writeErr(w, err)
			return
		}
		writeSCIM(w, http.StatusOK, u)
	}))
	mux.HandleFunc("DELETE "+base+"/Users/{id}", guard(true, func(w http.ResponseWriter, r *http.Request) {
		if err := opts.Service.DeleteUser(r.Context(), r.PathValue("id")); err != nil {
			writeErr(w, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}))

	mux.HandleFunc("GET "+base+"/Groups", guard(false, func(w http.ResponseWriter, r *http.Request) {
		start, count := parsePage(r)
		resp, err := opts.Service.ListGroups(r.Context(), r.URL.Query().Get("filter"), start, count)
		if err != nil {
			writeErr(w, err)
			return
		}
		writeSCIM(w, http.StatusOK, resp)
	}))
	mux.HandleFunc("POST "+base+"/Groups", guard(true, func(w http.ResponseWriter, r *http.Request) {
		var req scim.GroupResource
		if !decode(w, r, &req) {
			return
		}
		g, err := opts.Service.CreateGroup(r.Context(), req)
		if err != nil {
			writeErr(w, err)
			return
		}
		writeSCIM(w, http.StatusCreated, g)
	}))
	mux.HandleFunc("GET "+base+"/Groups/{id}", guard(false, func(w http.ResponseWriter, r *http.Request) {
		g, err := opts.Service.GetGroup(r.Context(), r.PathValue("id"))
		if err != nil {
			writeErr(w, err)
			return
		}
		writeSCIM(w, http.StatusOK, g)
	}))
	mux.HandleFunc("PUT "+base+"/Groups/{id}", guard(true, func(w http.ResponseWriter, r *http.Request) {
		var req scim.GroupResource
		if !decode(w, r, &req) {
			return
		}
		g, err := opts.Service.ReplaceGroup(r.Context(), r.PathValue("id"), req)
		if err != nil {
			writeErr(w, err)
			return
		}
		writeSCIM(w, http.StatusOK, g)
	}))
	mux.HandleFunc("PATCH "+base+"/Groups/{id}", guard(true, func(w http.ResponseWriter, r *http.Request) {
		var req scim.PatchOp
		if !decode(w, r, &req) {
			return
		}
		g, err := opts.Service.PatchGroup(r.Context(), r.PathValue("id"), req.Operations)
		if err != nil {
			writeErr(w, err)
			return
		}
		writeSCIM(w, http.StatusOK, g)
	}))
	mux.HandleFunc("DELETE "+base+"/Groups/{id}", guard(true, func(w http.ResponseWriter, r *http.Request) {
		if err := opts.Service.DeleteGroup(r.Context(), r.PathValue("id")); err != nil {
			writeErr(w, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}))

	return transport.SecurityHeaders(transport.AdminSecurityHeadersConfig())(mux), nil
}

func clientIP(r *http.Request) string {
	if ci, ok := transport.ClientFromContext(r.Context()); ok && ci.IP.IsValid() {
		return ci.IP.String()
	}
	return r.RemoteAddr
}

func parsePage(r *http.Request) (startIndex, count int) {
	startIndex = 1
	if raw := strings.TrimSpace(r.URL.Query().Get("startIndex")); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n >= 1 {
			startIndex = n
		}
	}
	if raw := strings.TrimSpace(r.URL.Query().Get("count")); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n > 0 {
			count = n
		}
	}
	return startIndex, count
}

func writeSCIM(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", scim.MediaTypeSCIM)
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func writeSCIMError(w http.ResponseWriter, status int, scimType, detail string) {
	writeSCIM(w, status, scim.ErrorResponse{
		Schemas:  []string{scim.SchemaError},
		Status:   strconv.Itoa(status),
		SCIMType: scimType,
		Detail:   detail,
	})
}

func writeErr(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, scim.ErrInvalidFilter):
		writeSCIMError(w, http.StatusBadRequest, "invalidFilter", err.Error())
	case errors.Is(err, scim.ErrInvalidSyntax):
		writeSCIMError(w, http.StatusBadRequest, "invalidSyntax", err.Error())
	case errors.Is(err, scim.ErrMutability):
		writeSCIMError(w, http.StatusBadRequest, "mutability", err.Error())
	case errors.Is(err, scim.ErrInvalid):
		writeSCIMError(w, http.StatusBadRequest, "invalidValue", err.Error())
	case errors.Is(err, scope.ErrDenied):
		writeSCIMError(w, http.StatusForbidden, "", "forbidden")
	case errors.Is(err, scim.ErrNotFound):
		writeSCIMError(w, http.StatusNotFound, "", "resource not found")
	case errors.Is(err, scim.ErrConflict):
		writeSCIMError(w, http.StatusConflict, "uniqueness", err.Error())
	case errors.Is(err, scim.ErrTooMany):
		writeSCIMError(w, http.StatusBadRequest, "tooMany", err.Error())
	default:
		writeSCIMError(w, http.StatusInternalServerError, "", "internal error")
	}
}
