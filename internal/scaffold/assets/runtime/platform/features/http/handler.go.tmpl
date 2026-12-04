// Package http exposes authorized HTTP management endpoints for SaaS editions,
// tenant plan assignment, and per-tenant feature overrides.
package http

import (
	"encoding/json"
	"errors"
	"net/http"

	"github.com/pangolin-framework/pangolin/platform/features"
	"github.com/pangolin-framework/pangolin/security/policy"
)

// Handler serves edition and feature management routes behind policy.Authorizer.
type Handler struct {
	registry   *features.Registry
	store      features.EditionStore
	evaluator  *features.PlanEvaluator
	authorizer policy.Authorizer
	mux        *http.ServeMux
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
	return h, nil
}

func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) { h.mux.ServeHTTP(w, r) }

func (h *Handler) authorize(w http.ResponseWriter, r *http.Request, perm string) bool {
	if err := policy.Require(r.Context(), h.authorizer, perm, nil); err != nil {
		writeErr(w, http.StatusForbidden, "ACCESS_DENIED", "Forbidden.")
		return false
	}
	return true
}

func (h *Handler) getDefinitions(w http.ResponseWriter, r *http.Request) {
	if !h.authorize(w, r, features.PermissionEditionsRead) {
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"groups":      h.registry.Groups(),
		"definitions": h.registry.Definitions(),
	})
}

func (h *Handler) listEditions(w http.ResponseWriter, r *http.Request) {
	if !h.authorize(w, r, features.PermissionEditionsRead) {
		return
	}
	list, err := h.store.ListEditions(r.Context())
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "INTERNAL_ERROR", "Failed to list editions.")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"editions": list})
}

func (h *Handler) upsertEdition(w http.ResponseWriter, r *http.Request) {
	if !h.authorize(w, r, features.PermissionEditionsManage) {
		return
	}
	var ed features.Edition
	if err := json.NewDecoder(r.Body).Decode(&ed); err != nil {
		writeErr(w, http.StatusBadRequest, "INVALID_REQUEST", "Invalid JSON payload.")
		return
	}
	ed.ID = r.PathValue("id")
	for name, val := range ed.Features {
		def, ok := h.registry.Get(name)
		if !ok {
			writeErr(w, http.StatusBadRequest, "FEATURE_INVALID", "Unknown feature: "+name)
			return
		}
		if err := def.ValidateValue(val); err != nil {
			writeErr(w, http.StatusBadRequest, "FEATURE_INVALID", err.Error())
			return
		}
	}
	if err := h.store.UpsertEdition(r.Context(), ed); err != nil {
		writeErr(w, http.StatusBadRequest, "EDITION_INVALID", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, ed)
}

func (h *Handler) deleteEdition(w http.ResponseWriter, r *http.Request) {
	if !h.authorize(w, r, features.PermissionEditionsManage) {
		return
	}
	if err := h.store.DeleteEdition(r.Context(), r.PathValue("id")); err != nil {
		writeErr(w, http.StatusInternalServerError, "INTERNAL_ERROR", "Failed to delete edition.")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *Handler) assignTenantEdition(w http.ResponseWriter, r *http.Request) {
	if !h.authorize(w, r, features.PermissionEditionsManage) {
		return
	}
	var body struct {
		EditionID string `json:"edition_id"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.EditionID == "" {
		writeErr(w, http.StatusBadRequest, "INVALID_REQUEST", "edition_id is required.")
		return
	}
	if err := h.store.AssignTenantEdition(r.Context(), r.PathValue("tenantID"), body.EditionID); err != nil {
		if errors.Is(err, features.ErrNotFound) {
			writeErr(w, http.StatusNotFound, "EDITION_NOT_FOUND", "Edition not found.")
			return
		}
		writeErr(w, http.StatusBadRequest, "EDITION_INVALID", err.Error())
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *Handler) resolveTenantFeatures(w http.ResponseWriter, r *http.Request) {
	if !h.authorize(w, r, features.PermissionEditionsRead) {
		return
	}
	tenantID := r.PathValue("tenantID")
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
	if !h.authorize(w, r, features.PermissionEditionsManage) {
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
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeErr(w, http.StatusBadRequest, "INVALID_REQUEST", "Invalid JSON payload.")
		return
	}
	if err := def.ValidateValue(body.Value); err != nil {
		writeErr(w, http.StatusBadRequest, "FEATURE_INVALID", err.Error())
		return
	}
	if err := h.store.SetTenantOverride(r.Context(), r.PathValue("tenantID"), name, body.Value); err != nil {
		writeErr(w, http.StatusBadRequest, "FEATURE_INVALID", err.Error())
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *Handler) deleteTenantOverride(w http.ResponseWriter, r *http.Request) {
	if !h.authorize(w, r, features.PermissionEditionsManage) {
		return
	}
	if err := h.store.DeleteTenantOverride(r.Context(), r.PathValue("tenantID"), r.PathValue("name")); err != nil {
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
