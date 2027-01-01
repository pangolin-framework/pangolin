// Package http exposes authorized HTTP management endpoints for SaaS editions,
// tenant plan assignment, and per-tenant feature overrides.
package http

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"

	"github.com/pangolin-framework/pangolin/application/paging"
	"github.com/pangolin-framework/pangolin/platform/features"
	"github.com/pangolin-framework/pangolin/security/policy"
	"github.com/pangolin-framework/pangolin/security/scope"
	"github.com/pangolin-framework/pangolin/tenancy"
	transport "github.com/pangolin-framework/pangolin/transport/http"
)

const (
	maxJSONBodyBytes = 64 << 10
	defaultPageLimit = 100
	maxPageLimit     = 500
)

// Handler serves edition and feature management routes behind policy.Authorizer.
type Handler struct {
	registry   *features.Registry
	store      features.EditionStore
	evaluator  *features.PlanEvaluator
	authorizer policy.Authorizer
	mux        *http.ServeMux
	handler    http.Handler
}

// NewHandler creates an authorized editions/features HTTP handler.
func NewHandler(reg *features.Registry, store features.EditionStore, eval *features.PlanEvaluator, auth policy.Authorizer) (*Handler, error) {
	if reg == nil || store == nil || eval == nil || auth == nil {
		return nil, features.ErrInvalid
	}
	h := &Handler{
		registry:   reg,
		store:      store,
		evaluator:  eval,
		authorizer: auth,
		mux:        http.NewServeMux(),
	}
	h.mux.HandleFunc("GET /editions/definitions", h.getDefinitions)
	h.mux.HandleFunc("GET /editions", h.listEditions)
	h.mux.HandleFunc("PUT /editions/{id}", h.upsertEdition)
	h.mux.HandleFunc("DELETE /editions/{id}", h.deleteEdition)
	h.mux.HandleFunc("PUT /tenants/{tenantID}/edition", h.assignTenantEdition)
	h.mux.HandleFunc("GET /tenants/{tenantID}/features", h.resolveTenantFeatures)
	h.mux.HandleFunc("PUT /tenants/{tenantID}/features/{name}", h.setTenantOverride)
	h.mux.HandleFunc("DELETE /tenants/{tenantID}/features/{name}", h.deleteTenantOverride)
	h.handler = transport.SecurityHeaders(transport.AdminSecurityHeadersConfig())(h.mux)
	return h, nil
}

func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) { h.handler.ServeHTTP(w, r) }

func isHostAdminScope(b scope.ScopeBinding) bool {
	return b.Ref.TenantID == tenancy.DefaultHostTenantID &&
		b.Ref.Kind == "tenant" &&
		b.Ref.ID == tenancy.DefaultHostTenantID
}

func (h *Handler) authorize(w http.ResponseWriter, r *http.Request, perm string) (scope.ScopeBinding, bool) {
	b, ok := scope.Current(r.Context())
	if !ok {
		writeErr(w, http.StatusForbidden, "ACCESS_DENIED", "Forbidden.")
		return scope.ScopeBinding{}, false
	}
	if err := policy.Require(r.Context(), h.authorizer, perm, nil); err != nil {
		writeErr(w, http.StatusForbidden, "ACCESS_DENIED", "Forbidden.")
		return scope.ScopeBinding{}, false
	}
	return b, true
}

func (h *Handler) authorizeHost(w http.ResponseWriter, r *http.Request, perm string) bool {
	b, ok := h.authorize(w, r, perm)
	if !ok {
		return false
	}
	if !isHostAdminScope(b) {
		writeErr(w, http.StatusForbidden, "ACCESS_DENIED", "Forbidden.")
		return false
	}
	return true
}

func (h *Handler) authorizeTenant(w http.ResponseWriter, r *http.Request, perm string) (string, bool) {
	b, ok := h.authorize(w, r, perm)
	if !ok {
		return "", false
	}
	rawTenant := r.PathValue("tenantID")
	tenantID := strings.TrimSpace(rawTenant)
	if tenantID == "" || tenantID != rawTenant {
		writeErr(w, http.StatusBadRequest, "INVALID_REQUEST", "Invalid tenant identifier.")
		return "", false
	}
	if !isHostAdminScope(b) && b.Ref.TenantID != tenantID {
		writeErr(w, http.StatusForbidden, "ACCESS_DENIED", "Forbidden.")
		return "", false
	}
	return tenantID, true
}

func decodeJSON(w http.ResponseWriter, r *http.Request, dst any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, maxJSONBodyBytes)
	defer r.Body.Close()
	dec := json.NewDecoder(r.Body)
	if err := dec.Decode(dst); err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			writeErr(w, http.StatusRequestEntityTooLarge, "PAYLOAD_TOO_LARGE", "Request body too large.")
			return false
		}
		writeErr(w, http.StatusBadRequest, "INVALID_REQUEST", "Invalid JSON payload.")
		return false
	}
	if err := dec.Decode(&struct{}{}); err != io.EOF {
		writeErr(w, http.StatusBadRequest, "INVALID_REQUEST", "Invalid JSON payload.")
		return false
	}
	return true
}

func parsePageRequest(r *http.Request) (paging.PageRequest, bool) {
	req := paging.PageRequest{Limit: defaultPageLimit}
	q := r.URL.Query()
	if raw := strings.TrimSpace(q.Get("limit")); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n <= 0 {
			return paging.PageRequest{}, false
		}
		if n > maxPageLimit {
			n = maxPageLimit
		}
		req.Limit = n
	}
	if raw := strings.TrimSpace(q.Get("offset")); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 0 {
			return paging.PageRequest{}, false
		}
		req.Offset = n
	}
	if raw := q.Get("cursor"); raw != "" {
		req.Cursor = raw
	}
	if req.Offset > 0 && req.Cursor != "" {
		return paging.PageRequest{}, false
	}
	return req, true
}

func (h *Handler) getDefinitions(w http.ResponseWriter, r *http.Request) {
	if _, ok := h.authorize(w, r, features.PermissionEditionsRead); !ok {
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"groups":      h.registry.Groups(),
		"definitions": h.registry.Definitions(),
	})
}

func (h *Handler) listEditions(w http.ResponseWriter, r *http.Request) {
	if _, ok := h.authorize(w, r, features.PermissionEditionsRead); !ok {
		return
	}
	req, ok := parsePageRequest(r)
	if !ok {
		writeErr(w, http.StatusBadRequest, "INVALID_REQUEST", "Invalid pagination parameters.")
		return
	}
	page, err := features.ListEditionsPage(r.Context(), h.store, req)
	if err != nil {
		if errors.Is(err, features.ErrInvalid) {
			writeErr(w, http.StatusBadRequest, "INVALID_REQUEST", "Invalid pagination parameters.")
			return
		}
		writeErr(w, http.StatusInternalServerError, "INTERNAL_ERROR", "Failed to list editions.")
		return
	}
	resp := map[string]any{
		"editions": page.Items,
		"total":    page.Total,
		"limit":    page.Limit,
		"offset":   page.Offset,
		"has_more": page.HasMore,
	}
	if page.NextCursor != "" {
		resp["next_cursor"] = page.NextCursor
	}
	writeJSON(w, http.StatusOK, resp)
}

func (h *Handler) upsertEdition(w http.ResponseWriter, r *http.Request) {
	if !h.authorizeHost(w, r, features.PermissionEditionsManage) {
		return
	}
	var ed features.Edition
	if !decodeJSON(w, r, &ed) {
		return
	}
	ed.ID = strings.TrimSpace(r.PathValue("id"))
	ed.Code = strings.TrimSpace(ed.Code)
	if ed.ID == "" || ed.Code == "" {
		writeErr(w, http.StatusBadRequest, "EDITION_INVALID", "Edition id and code are required.")
		return
	}
	for name, val := range ed.Features {
		def, ok := h.registry.Get(name)
		if !ok {
			writeErr(w, http.StatusBadRequest, "FEATURE_INVALID", "Unknown feature.")
			return
		}
		if err := def.ValidateValue(val); err != nil {
			writeErr(w, http.StatusBadRequest, "FEATURE_INVALID", "Invalid feature value.")
			return
		}
	}
	if err := h.store.UpsertEdition(r.Context(), ed); err != nil {
		if errors.Is(err, features.ErrInvalid) {
			writeErr(w, http.StatusBadRequest, "EDITION_INVALID", "Invalid edition payload.")
			return
		}
		writeErr(w, http.StatusInternalServerError, "INTERNAL_ERROR", "Failed to save edition.")
		return
	}
	writeJSON(w, http.StatusOK, ed)
}

func (h *Handler) deleteEdition(w http.ResponseWriter, r *http.Request) {
	if !h.authorizeHost(w, r, features.PermissionEditionsManage) {
		return
	}
	if err := h.store.DeleteEdition(r.Context(), strings.TrimSpace(r.PathValue("id"))); err != nil {
		if errors.Is(err, features.ErrInvalid) {
			writeErr(w, http.StatusBadRequest, "EDITION_INVALID", "Invalid edition identifier.")
			return
		}
		writeErr(w, http.StatusInternalServerError, "INTERNAL_ERROR", "Failed to delete edition.")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *Handler) assignTenantEdition(w http.ResponseWriter, r *http.Request) {
	tenantID, ok := h.authorizeTenant(w, r, features.PermissionEditionsManage)
	if !ok {
		return
	}
	var body struct {
		EditionID string `json:"edition_id"`
	}
	if !decodeJSON(w, r, &body) {
		return
	}
	body.EditionID = strings.TrimSpace(body.EditionID)
	if body.EditionID == "" {
		writeErr(w, http.StatusBadRequest, "INVALID_REQUEST", "edition_id is required.")
		return
	}
	if err := h.store.AssignTenantEdition(r.Context(), tenantID, body.EditionID); err != nil {
		if errors.Is(err, features.ErrNotFound) {
			writeErr(w, http.StatusNotFound, "EDITION_NOT_FOUND", "Edition not found.")
			return
		}
		if errors.Is(err, features.ErrInvalid) {
			writeErr(w, http.StatusBadRequest, "EDITION_INVALID", "Invalid edition assignment.")
			return
		}
		writeErr(w, http.StatusInternalServerError, "INTERNAL_ERROR", "Failed to assign edition.")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *Handler) resolveTenantFeatures(w http.ResponseWriter, r *http.Request) {
	tenantID, ok := h.authorizeTenant(w, r, features.PermissionEditionsRead)
	if !ok {
		return
	}
	defs := h.registry.Definitions()
	resolved := make([]features.ResolvedFeature, 0, len(defs))
	for _, d := range defs {
		rf, err := h.evaluator.ResolveForTenant(r.Context(), tenantID, d.Name)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, "INTERNAL_ERROR", "Failed to resolve features.")
			return
		}
		resolved = append(resolved, rf)
	}
	writeJSON(w, http.StatusOK, map[string]any{"tenant_id": tenantID, "features": resolved})
}

func (h *Handler) setTenantOverride(w http.ResponseWriter, r *http.Request) {
	tenantID, ok := h.authorizeTenant(w, r, features.PermissionEditionsManage)
	if !ok {
		return
	}
	name := r.PathValue("name")
	def, ok := h.registry.Get(name)
	if !ok {
		writeErr(w, http.StatusBadRequest, "FEATURE_INVALID", "Unknown feature.")
		return
	}
	var body struct {
		Value string `json:"value"`
	}
	if !decodeJSON(w, r, &body) {
		return
	}
	if err := def.ValidateValue(body.Value); err != nil {
		writeErr(w, http.StatusBadRequest, "FEATURE_INVALID", "Invalid feature value.")
		return
	}
	if err := h.store.SetTenantOverride(r.Context(), tenantID, name, body.Value); err != nil {
		if errors.Is(err, features.ErrInvalid) {
			writeErr(w, http.StatusBadRequest, "FEATURE_INVALID", "Invalid tenant override.")
			return
		}
		writeErr(w, http.StatusInternalServerError, "INTERNAL_ERROR", "Failed to save override.")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *Handler) deleteTenantOverride(w http.ResponseWriter, r *http.Request) {
	tenantID, ok := h.authorizeTenant(w, r, features.PermissionEditionsManage)
	if !ok {
		return
	}
	if err := h.store.DeleteTenantOverride(r.Context(), tenantID, r.PathValue("name")); err != nil {
		writeErr(w, http.StatusInternalServerError, "INTERNAL_ERROR", "Failed to delete override.")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func writeErr(w http.ResponseWriter, status int, code, detail string) {
	w.Header().Set("Content-Type", "application/problem+json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"type":   "about:blank",
		"title":  http.StatusText(status),
		"status": status,
		"code":   code,
		"detail": detail,
	})
}
