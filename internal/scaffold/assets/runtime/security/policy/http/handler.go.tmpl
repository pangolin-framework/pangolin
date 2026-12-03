// Package http exposes bounded HTTP management endpoints for permission
// definitions, custom roles, role assignments, and multi-provider grants.
// Responses are automatically wrapped with AdminSecurityHeadersConfig.
package http

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"

	"github.com/pangolin-framework/pangolin/security/policy"
	"github.com/pangolin-framework/pangolin/security/scope"
	transport "github.com/pangolin-framework/pangolin/transport/http"
)

// Options configures the permission & role management HTTP handler.
// Caller middleware (or ResolveContext) installs the trusted ScopeBinding
// before the handler runs; requests without a trusted ScopeBinding fail closed.
type Options struct {
	Manager      *policy.Manager
	MaxBodyBytes int64
	// ResolveContext optionally authenticates and binds the trusted ScopeBinding
	// for each request when the caller mounts this handler standalone.
	ResolveContext func(*http.Request) (context.Context, error)
}

type roleCreateRequest struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description"`
}

type roleUpdateRequest struct {
	Name            string `json:"name"`
	Description     string `json:"description"`
	ExpectedVersion int64  `json:"expected_version"`
}

type assignmentRequest struct {
	Principal scope.PrincipalRef `json:"principal"`
}

type grantSetRequest struct {
	Provider    policy.ProviderKind `json:"provider"`
	ProviderKey string              `json:"provider_key"`
	Permission  string              `json:"permission"`
	Decision    policy.Decision     `json:"decision"`
}

// NewHandler constructs the permission management HTTP handler with admin
// security headers (Cache-Control: no-store, strict CSP, nosniff).
func NewHandler(opts Options) (http.Handler, error) {
	if opts.Manager == nil {
		return nil, policy.ErrInvalid
	}
	maxBody := opts.MaxBodyBytes
	if maxBody <= 0 {
		maxBody = 64 << 10
	}

	mux := http.NewServeMux()
	wrap := func(fn func(http.ResponseWriter, *http.Request)) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			if opts.ResolveContext != nil {
				ctx, err := opts.ResolveContext(r)
				if err != nil {
					writeError(w, err)
					return
				}
				r = r.WithContext(ctx)
			}
			if _, ok := scope.Current(r.Context()); !ok {
				writeError(w, scope.ErrDenied)
				return
			}
			fn(w, r)
		}
	}

	decode := func(r *http.Request, dst any) error {
		defer r.Body.Close()
		raw, err := io.ReadAll(io.LimitReader(r.Body, maxBody+1))
		if err != nil {
			return policy.ErrInvalid
		}
		if int64(len(raw)) > maxBody || len(bytes.TrimSpace(raw)) == 0 {
			return policy.ErrInvalid
		}
		dec := json.NewDecoder(bytes.NewReader(raw))
		dec.DisallowUnknownFields()
		if err := dec.Decode(dst); err != nil {
			return policy.ErrInvalid
		}
		if err := dec.Decode(&struct{}{}); err != io.EOF {
			return policy.ErrInvalid
		}
		return nil
	}

	mux.HandleFunc("GET /permissions/definitions", wrap(func(w http.ResponseWriter, r *http.Request) {
		groups, defs, err := opts.Manager.ListDefinitions(r.Context())
		if err != nil {
			writeError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"groups": groups, "definitions": defs})
	}))

	mux.HandleFunc("GET /permissions/effective", wrap(func(w http.ResponseWriter, r *http.Request) {
		perms, err := opts.Manager.EffectivePermissions(r.Context())
		if err != nil {
			writeError(w, err)
			return
		}
		if perms == nil {
			perms = []string{}
		}
		writeJSON(w, http.StatusOK, map[string]any{"permissions": perms})
	}))

	mux.HandleFunc("GET /permissions/grants", wrap(func(w http.ResponseWriter, r *http.Request) {
		prov := policy.ProviderKind(strings.TrimSpace(r.URL.Query().Get("provider")))
		pkey := strings.TrimSpace(r.URL.Query().Get("provider_key"))
		grants, err := opts.Manager.ListGrants(r.Context(), prov, pkey)
		if err != nil {
			writeError(w, err)
			return
		}
		if grants == nil {
			grants = []policy.Grant{}
		}
		writeJSON(w, http.StatusOK, map[string]any{"grants": grants})
	}))

	mux.HandleFunc("PUT /permissions/grants", wrap(func(w http.ResponseWriter, r *http.Request) {
		var req grantSetRequest
		if err := decode(r, &req); err != nil {
			writeError(w, err)
			return
		}
		if err := opts.Manager.SetGrant(r.Context(), req.Provider, req.ProviderKey, req.Permission, req.Decision); err != nil {
			writeError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"status": "ok"})
	}))

	mux.HandleFunc("GET /roles", wrap(func(w http.ResponseWriter, r *http.Request) {
		roles, err := opts.Manager.ListRoles(r.Context())
		if err != nil {
			writeError(w, err)
			return
		}
		if roles == nil {
			roles = []policy.Role{}
		}
		writeJSON(w, http.StatusOK, map[string]any{"roles": roles})
	}))

	mux.HandleFunc("POST /roles", wrap(func(w http.ResponseWriter, r *http.Request) {
		var req roleCreateRequest
		if err := decode(r, &req); err != nil {
			writeError(w, err)
			return
		}
		role, err := opts.Manager.CreateRole(r.Context(), req.ID, req.Name, req.Description)
		if err != nil {
			writeError(w, err)
			return
		}
		writeJSON(w, http.StatusCreated, role)
	}))

	mux.HandleFunc("PUT /roles/{id}", wrap(func(w http.ResponseWriter, r *http.Request) {
		var req roleUpdateRequest
		if err := decode(r, &req); err != nil {
			writeError(w, err)
			return
		}
		role, err := opts.Manager.UpdateRole(r.Context(), r.PathValue("id"), req.Name, req.Description, req.ExpectedVersion)
		if err != nil {
			writeError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, role)
	}))

	mux.HandleFunc("DELETE /roles/{id}", wrap(func(w http.ResponseWriter, r *http.Request) {
		if err := opts.Manager.DeleteRole(r.Context(), r.PathValue("id")); err != nil {
			writeError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"status": "deleted"})
	}))

	mux.HandleFunc("POST /roles/{id}/assignments", wrap(func(w http.ResponseWriter, r *http.Request) {
		var req assignmentRequest
		if err := decode(r, &req); err != nil {
			writeError(w, err)
			return
		}
		if err := opts.Manager.AssignRole(r.Context(), req.Principal, r.PathValue("id")); err != nil {
			writeError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"status": "assigned"})
	}))

	mux.HandleFunc("DELETE /roles/{id}/assignments", wrap(func(w http.ResponseWriter, r *http.Request) {
		var req assignmentRequest
		if err := decode(r, &req); err != nil {
			writeError(w, err)
			return
		}
		if err := opts.Manager.UnassignRole(r.Context(), req.Principal, r.PathValue("id")); err != nil {
			writeError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"status": "unassigned"})
	}))

	return transport.SecurityHeaders(transport.AdminSecurityHeadersConfig())(mux), nil
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func writeError(w http.ResponseWriter, err error) {
	status := http.StatusInternalServerError
	code := "INTERNAL_ERROR"
	switch {
	case errors.Is(err, scope.ErrDenied):
		status = http.StatusForbidden
		code = scope.ErrDenied.Error()
	case errors.Is(err, policy.ErrUndefinedPermission):
		status = http.StatusBadRequest
		code = policy.ErrUndefinedPermission.Error()
	case errors.Is(err, policy.ErrInvalid):
		status = http.StatusBadRequest
		code = policy.ErrInvalid.Error()
	case errors.Is(err, policy.ErrNotFound):
		status = http.StatusNotFound
		code = policy.ErrNotFound.Error()
	case errors.Is(err, policy.ErrConflict):
		status = http.StatusConflict
		code = policy.ErrConflict.Error()
	case errors.Is(err, policy.ErrRoleInUse):
		status = http.StatusConflict
		code = policy.ErrRoleInUse.Error()
	case errors.Is(err, policy.ErrStaticRole):
		status = http.StatusConflict
		code = policy.ErrStaticRole.Error()
	}
	writeJSON(w, status, map[string]string{"code": code})
}
