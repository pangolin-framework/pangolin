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

	"github.com/pangolin-framework/pangolin/security/identity"
	"github.com/pangolin-framework/pangolin/security/policy"
	"github.com/pangolin-framework/pangolin/security/scope"
	"github.com/pangolin-framework/pangolin/tenancy"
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

type templateGrantSetRequest struct {
	Permission string          `json:"permission"`
	Decision   policy.Decision `json:"decision"`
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

	requireManage := func(w http.ResponseWriter, r *http.Request) bool {
		if err := policy.Require(r.Context(), opts.Manager.Authorizer(), policy.PermissionPermissionsManage, nil); err != nil {
			writeError(w, err)
			return false
		}
		return true
	}

	decode := func(w http.ResponseWriter, r *http.Request, dst any) error {
		r.Body = http.MaxBytesReader(w, r.Body, maxBody)
		defer r.Body.Close()
		raw, err := io.ReadAll(r.Body)
		if err != nil {
			var maxErr *http.MaxBytesError
			if errors.As(err, &maxErr) {
				return transport.ErrBodyTooLarge
			}
			return policy.ErrInvalid
		}
		if len(bytes.TrimSpace(raw)) == 0 {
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
		if !requireManage(w, r) {
			return
		}
		var req grantSetRequest
		if err := decode(w, r, &req); err != nil {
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
		req, err := transport.ParsePageRequestRaw(r)
		if err != nil || len(req.Sorts) > 0 {
			writeError(w, policy.ErrInvalid)
			return
		}
		q := r.URL.Query()
		if q.Has("limit") || q.Has("offset") || q.Has("cursor") {
			page, err := opts.Manager.ListRolesPage(r.Context(), req)
			if err != nil {
				writeError(w, err)
				return
			}
			resp := map[string]any{
				"roles":    page.Items,
				"total":    page.Total,
				"limit":    page.Limit,
				"offset":   page.Offset,
				"has_more": page.HasMore,
			}
			if page.NextCursor != "" {
				resp["next_cursor"] = page.NextCursor
			}
			writeJSON(w, http.StatusOK, resp)
			return
		}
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
		if !requireManage(w, r) {
			return
		}
		var req roleCreateRequest
		if err := decode(w, r, &req); err != nil {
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
		if !requireManage(w, r) {
			return
		}
		var req roleUpdateRequest
		if err := decode(w, r, &req); err != nil {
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
		if !requireManage(w, r) {
			return
		}
		var req assignmentRequest
		if err := decode(w, r, &req); err != nil {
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
		if !requireManage(w, r) {
			return
		}
		var req assignmentRequest
		if err := decode(w, r, &req); err != nil {
			writeError(w, err)
			return
		}
		if err := opts.Manager.UnassignRole(r.Context(), req.Principal, r.PathValue("id")); err != nil {
			writeError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"status": "unassigned"})
	}))

	mux.HandleFunc("GET /role-templates/{scope_kind}", wrap(func(w http.ResponseWriter, r *http.Request) {
		templates, err := opts.Manager.ListRoleTemplates(r.Context(), r.PathValue("scope_kind"))
		if err != nil {
			writeError(w, err)
			return
		}
		if templates == nil {
			templates = []policy.RoleTemplate{}
		}
		writeJSON(w, http.StatusOK, map[string]any{"role_templates": templates})
	}))

	mux.HandleFunc("POST /role-templates/{scope_kind}", wrap(func(w http.ResponseWriter, r *http.Request) {
		if !requireManage(w, r) {
			return
		}
		var req roleCreateRequest
		if err := decode(w, r, &req); err != nil {
			writeError(w, err)
			return
		}
		tpl, err := opts.Manager.CreateRoleTemplate(r.Context(), r.PathValue("scope_kind"), req.ID, req.Name, req.Description)
		if err != nil {
			writeError(w, err)
			return
		}
		writeJSON(w, http.StatusCreated, tpl)
	}))

	mux.HandleFunc("PUT /role-templates/{scope_kind}/{role_id}", wrap(func(w http.ResponseWriter, r *http.Request) {
		if !requireManage(w, r) {
			return
		}
		var req roleUpdateRequest
		if err := decode(w, r, &req); err != nil {
			writeError(w, err)
			return
		}
		tpl, err := opts.Manager.UpdateRoleTemplate(r.Context(), r.PathValue("scope_kind"), r.PathValue("role_id"), req.Name, req.Description, req.ExpectedVersion)
		if err != nil {
			writeError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, tpl)
	}))

	mux.HandleFunc("DELETE /role-templates/{scope_kind}/{role_id}", wrap(func(w http.ResponseWriter, r *http.Request) {
		if !requireManage(w, r) {
			return
		}
		if err := opts.Manager.DeleteRoleTemplate(r.Context(), r.PathValue("scope_kind"), r.PathValue("role_id")); err != nil {
			writeError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"status": "deleted"})
	}))

	mux.HandleFunc("GET /role-templates/{scope_kind}/{role_id}/grants", wrap(func(w http.ResponseWriter, r *http.Request) {
		grants, err := opts.Manager.ListTemplateGrants(r.Context(), r.PathValue("scope_kind"), r.PathValue("role_id"))
		if err != nil {
			writeError(w, err)
			return
		}
		if grants == nil {
			grants = []policy.RoleTemplateGrant{}
		}
		writeJSON(w, http.StatusOK, map[string]any{"grants": grants})
	}))

	mux.HandleFunc("PUT /role-templates/{scope_kind}/{role_id}/grants", wrap(func(w http.ResponseWriter, r *http.Request) {
		if !requireManage(w, r) {
			return
		}
		var req templateGrantSetRequest
		if err := decode(w, r, &req); err != nil {
			writeError(w, err)
			return
		}
		if err := opts.Manager.SetTemplateGrant(r.Context(), r.PathValue("scope_kind"), r.PathValue("role_id"), req.Permission, req.Decision); err != nil {
			writeError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"status": "ok"})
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
	var maxErr *http.MaxBytesError
	switch {
	case errors.Is(err, identity.ErrUnauthenticated):
		status = http.StatusUnauthorized
		code = identity.ErrUnauthenticated.Error()
	case errors.Is(err, identity.ErrChallengeRequired):
		status = http.StatusUnauthorized
		code = identity.ErrChallengeRequired.Error()
	case errors.Is(err, identity.ErrPending):
		status = http.StatusUnauthorized
		code = identity.ErrPending.Error()
	case errors.Is(err, scope.ErrDenied):
		status = http.StatusForbidden
		code = scope.ErrDenied.Error()
	case errors.Is(err, transport.ErrCookieUnsafeMethod):
		status = http.StatusForbidden
		code = transport.ErrCookieUnsafeMethod.Error()
	case errors.Is(err, scope.ErrAuthorityUnavailable):
		status = http.StatusServiceUnavailable
		code = scope.ErrAuthorityUnavailable.Error()
	case errors.Is(err, transport.ErrBodyTooLarge), errors.As(err, &maxErr):
		status = http.StatusRequestEntityTooLarge
		code = transport.ErrBodyTooLarge.Error()
	case errors.Is(err, scope.ErrInvalid):
		status = http.StatusBadRequest
		code = scope.ErrInvalid.Error()
	case errors.Is(err, scope.ErrRequired):
		status = http.StatusBadRequest
		code = scope.ErrRequired.Error()
	case errors.Is(err, scope.ErrHintConflict):
		status = http.StatusBadRequest
		code = scope.ErrHintConflict.Error()
	case errors.Is(err, scope.ErrKindUnsupported):
		status = http.StatusBadRequest
		code = scope.ErrKindUnsupported.Error()
	case errors.Is(err, tenancy.ErrHintConflict):
		status = http.StatusBadRequest
		code = tenancy.ErrHintConflict.Error()
	case errors.Is(err, transport.ErrAmbiguousCredential):
		status = http.StatusBadRequest
		code = transport.ErrAmbiguousCredential.Error()
	case errors.Is(err, transport.ErrValidation):
		status = http.StatusBadRequest
		code = transport.ErrValidation.Error()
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
