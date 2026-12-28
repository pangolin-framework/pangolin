// Package http exposes RFC 7644 SCIM 2.0 HTTP endpoints under /scim/v2 guarded
// by scim.provision permission, optional rate limiting, strict body size caps,
// UOW wrapping, and AdminSecurityHeadersConfig.
package http

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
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

	guard := func(write bool, fn func(*http.Request) (int, any, error)) http.HandlerFunc {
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
					ClientIP: clientIP(ctx, r),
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
			var status int
			var payload any
			exec := func(runCtx context.Context) error {
				if err := policy.Require(runCtx, opts.Authorizer, scim.PermissionProvision, nil); err != nil {
					return err
				}
				var err error
				status, payload, err = fn(r.WithContext(runCtx))
				return err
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
				return
			}
			if status == http.StatusNoContent {
				w.WriteHeader(status)
				return
			}
			writeSCIM(w, status, payload)
		}
	}

	decode := func(r *http.Request, dst any) error {
		defer r.Body.Close()
		raw, err := io.ReadAll(io.LimitReader(r.Body, maxBody+1))
		if err != nil {
			return fmt.Errorf("%w: failed to read body", scim.ErrInvalidSyntax)
		}
		if int64(len(raw)) > maxBody {
			return errBodyTooLarge
		}
		if len(bytes.TrimSpace(raw)) == 0 {
			return fmt.Errorf("%w: empty request body", scim.ErrInvalidSyntax)
		}
		if json.Unmarshal(raw, dst) != nil {
			return fmt.Errorf("%w: invalid JSON payload", scim.ErrInvalidSyntax)
		}
		return nil
	}

	mux.HandleFunc("GET "+base+"/ServiceProviderConfig", guard(false, func(_ *http.Request) (int, any, error) {
		return http.StatusOK, opts.Service.ServiceProviderConfig(), nil
	}))
	mux.HandleFunc("GET "+base+"/ResourceTypes", guard(false, func(_ *http.Request) (int, any, error) {
		return http.StatusOK, opts.Service.ResourceTypes(), nil
	}))
	mux.HandleFunc("GET "+base+"/Schemas", guard(false, func(_ *http.Request) (int, any, error) {
		return http.StatusOK, opts.Service.Schemas(), nil
	}))

	mux.HandleFunc("GET "+base+"/Users", guard(false, func(r *http.Request) (int, any, error) {
		start, count, countSet := parsePage(r)
		if countSet && count == 0 {
			resp, err := opts.Service.ListUsers(r.Context(), r.URL.Query().Get("filter"), start, 1)
			resp.ItemsPerPage = 0
			resp.Resources = []scim.UserResource{}
			return http.StatusOK, resp, err
		}
		resp, err := opts.Service.ListUsers(r.Context(), r.URL.Query().Get("filter"), start, count)
		return http.StatusOK, resp, err
	}))
	mux.HandleFunc("POST "+base+"/Users", guard(true, func(r *http.Request) (int, any, error) {
		var req scim.UserResource
		if err := decode(r, &req); err != nil {
			return 0, nil, err
		}
		u, err := opts.Service.CreateUser(r.Context(), req)
		return http.StatusCreated, u, err
	}))
	mux.HandleFunc("GET "+base+"/Users/{id}", guard(false, func(r *http.Request) (int, any, error) {
		u, err := opts.Service.GetUser(r.Context(), r.PathValue("id"))
		return http.StatusOK, u, err
	}))
	mux.HandleFunc("PUT "+base+"/Users/{id}", guard(true, func(r *http.Request) (int, any, error) {
		id := r.PathValue("id")
		if err := checkUserIfMatch(r, opts.Service, id); err != nil {
			return 0, nil, err
		}
		var req scim.UserResource
		if err := decode(r, &req); err != nil {
			return 0, nil, err
		}
		u, err := opts.Service.ReplaceUser(r.Context(), id, req)
		return http.StatusOK, u, err
	}))
	mux.HandleFunc("PATCH "+base+"/Users/{id}", guard(true, func(r *http.Request) (int, any, error) {
		id := r.PathValue("id")
		if err := checkUserIfMatch(r, opts.Service, id); err != nil {
			return 0, nil, err
		}
		var req scim.PatchOp
		if err := decode(r, &req); err != nil {
			return 0, nil, err
		}
		u, err := opts.Service.PatchUser(r.Context(), id, req.Operations)
		return http.StatusOK, u, err
	}))
	mux.HandleFunc("DELETE "+base+"/Users/{id}", guard(true, func(r *http.Request) (int, any, error) {
		id := r.PathValue("id")
		if err := checkUserIfMatch(r, opts.Service, id); err != nil {
			return 0, nil, err
		}
		return http.StatusNoContent, nil, opts.Service.DeleteUser(r.Context(), id)
	}))

	mux.HandleFunc("GET "+base+"/Groups", guard(false, func(r *http.Request) (int, any, error) {
		start, count, countSet := parsePage(r)
		if countSet && count == 0 {
			resp, err := opts.Service.ListGroups(r.Context(), r.URL.Query().Get("filter"), start, 1)
			resp.ItemsPerPage = 0
			resp.Resources = []scim.GroupResource{}
			return http.StatusOK, resp, err
		}
		resp, err := opts.Service.ListGroups(r.Context(), r.URL.Query().Get("filter"), start, count)
		return http.StatusOK, resp, err
	}))
	mux.HandleFunc("POST "+base+"/Groups", guard(true, func(r *http.Request) (int, any, error) {
		var req scim.GroupResource
		if err := decode(r, &req); err != nil {
			return 0, nil, err
		}
		g, err := opts.Service.CreateGroup(r.Context(), req)
		return http.StatusCreated, g, err
	}))
	mux.HandleFunc("GET "+base+"/Groups/{id}", guard(false, func(r *http.Request) (int, any, error) {
		g, err := opts.Service.GetGroup(r.Context(), r.PathValue("id"))
		return http.StatusOK, g, err
	}))
	mux.HandleFunc("PUT "+base+"/Groups/{id}", guard(true, func(r *http.Request) (int, any, error) {
		id := r.PathValue("id")
		if err := checkGroupIfMatch(r, opts.Service, id); err != nil {
			return 0, nil, err
		}
		var req scim.GroupResource
		if err := decode(r, &req); err != nil {
			return 0, nil, err
		}
		g, err := opts.Service.ReplaceGroup(r.Context(), id, req)
		return http.StatusOK, g, err
	}))
	mux.HandleFunc("PATCH "+base+"/Groups/{id}", guard(true, func(r *http.Request) (int, any, error) {
		id := r.PathValue("id")
		if err := checkGroupIfMatch(r, opts.Service, id); err != nil {
			return 0, nil, err
		}
		var req scim.PatchOp
		if err := decode(r, &req); err != nil {
			return 0, nil, err
		}
		g, err := opts.Service.PatchGroup(r.Context(), id, req.Operations)
		return http.StatusOK, g, err
	}))
	mux.HandleFunc("DELETE "+base+"/Groups/{id}", guard(true, func(r *http.Request) (int, any, error) {
		id := r.PathValue("id")
		if err := checkGroupIfMatch(r, opts.Service, id); err != nil {
			return 0, nil, err
		}
		return http.StatusNoContent, nil, opts.Service.DeleteGroup(r.Context(), id)
	}))

	return transport.SecurityHeaders(transport.AdminSecurityHeadersConfig())(mux), nil
}

func clientIP(ctx context.Context, r *http.Request) string {
	if ci, ok := transport.ClientFromContext(ctx); ok && ci.IP.IsValid() {
		return ci.IP.String()
	}
	return r.RemoteAddr
}

func parsePage(r *http.Request) (startIndex, count int, countSet bool) {
	startIndex = 1
	if raw := strings.TrimSpace(r.URL.Query().Get("startIndex")); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n >= 1 {
			startIndex = n
		}
	}
	if raw := strings.TrimSpace(r.URL.Query().Get("count")); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n >= 0 {
			return startIndex, n, true
		}
	}
	return startIndex, 0, false
}

func checkIfMatch(r *http.Request, currentVersion string) error {
	ifMatch := strings.TrimSpace(r.Header.Get("If-Match"))
	if ifMatch == "" || ifMatch == "*" {
		return nil
	}
	for _, part := range strings.Split(ifMatch, ",") {
		if strings.TrimSpace(part) == currentVersion {
			return nil
		}
	}
	return errPreconditionFailed
}

func checkUserIfMatch(r *http.Request, svc *scim.Service, id string) error {
	ifMatch := strings.TrimSpace(r.Header.Get("If-Match"))
	if ifMatch == "" || ifMatch == "*" {
		return nil
	}
	cur, err := svc.GetUser(r.Context(), id)
	if err != nil {
		return err
	}
	return checkIfMatch(r, cur.Meta.Version)
}

func checkGroupIfMatch(r *http.Request, svc *scim.Service, id string) error {
	ifMatch := strings.TrimSpace(r.Header.Get("If-Match"))
	if ifMatch == "" || ifMatch == "*" {
		return nil
	}
	cur, err := svc.GetGroup(r.Context(), id)
	if err != nil {
		return err
	}
	return checkIfMatch(r, cur.Meta.Version)
}

func writeSCIM(w http.ResponseWriter, status int, payload any) {
	switch v := payload.(type) {
	case scim.UserResource:
		if v.Meta.Version != "" {
			w.Header().Set("ETag", v.Meta.Version)
		}
	case scim.GroupResource:
		if v.Meta.Version != "" {
			w.Header().Set("ETag", v.Meta.Version)
		}
	}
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

var errBodyTooLarge = errors.New("request payload exceeds max size")
var errPreconditionFailed = errors.New("precondition failed: ETag mismatch")

func writeErr(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, errPreconditionFailed):
		writeSCIMError(w, http.StatusPreconditionFailed, "", errPreconditionFailed.Error())
	case errors.Is(err, errBodyTooLarge):
		writeSCIMError(w, http.StatusRequestEntityTooLarge, "tooMany", errBodyTooLarge.Error())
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
