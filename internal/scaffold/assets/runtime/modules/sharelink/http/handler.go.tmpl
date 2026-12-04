// Package http exposes HTTP endpoints for creating, listing, revoking, and
// redeeming scoped share links.
package http

import (
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/pangolin-framework/pangolin/modules/sharelink"
	"github.com/pangolin-framework/pangolin/security/policy"
)

type Handler struct {
	service    *sharelink.Service
	authorizer policy.Authorizer
	mux        *http.ServeMux
}

func NewHandler(svc *sharelink.Service, auth policy.Authorizer) (*Handler, error) {
	if svc == nil || auth == nil {
		return nil, sharelink.ErrInvalid
	}
	h := &Handler{service: svc, authorizer: auth, mux: http.NewServeMux()}
	h.mux.HandleFunc("POST /share-links", h.create)
	h.mux.HandleFunc("GET /share-links", h.list)
	h.mux.HandleFunc("DELETE /share-links/{id}", h.revoke)
	h.mux.HandleFunc("POST /share-links/redeem", h.redeem)
	return h, nil
}

func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) { h.mux.ServeHTTP(w, r) }

func (h *Handler) auth(w http.ResponseWriter, r *http.Request, perm string) bool {
	if err := policy.Require(r.Context(), h.authorizer, perm, nil); err != nil {
		writeErr(w, http.StatusForbidden, "ACCESS_DENIED", "Forbidden.")
		return false
	}
	return true
}

func (h *Handler) create(w http.ResponseWriter, r *http.Request) {
	if !h.auth(w, r, sharelink.PermissionManage) {
		return
	}
	var body struct {
		ResourceType   string   `json:"resource_type"`
		ResourceID     string   `json:"resource_id"`
		AllowedActions []string `json:"allowed_actions"`
		AllowAnonymous bool     `json:"allow_anonymous"`
		MaxUses        int64    `json:"max_uses"`
		TTLSeconds     int64    `json:"ttl_seconds"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeErr(w, http.StatusBadRequest, "INVALID_REQUEST", "Invalid JSON.")
		return
	}
	link, token, err := h.service.Create(r.Context(), sharelink.CreateRequest{
		ResourceType:   body.ResourceType,
		ResourceID:     body.ResourceID,
		AllowedActions: body.AllowedActions,
		AllowAnonymous: body.AllowAnonymous,
		MaxUses:        body.MaxUses,
		TTL:            time.Duration(body.TTLSeconds) * time.Second,
	})
	if err != nil {
		writeErr(w, http.StatusBadRequest, "SHARELINK_INVALID", err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"link": link, "token": token})
}

func (h *Handler) list(w http.ResponseWriter, r *http.Request) {
	if !h.auth(w, r, sharelink.PermissionRead) {
		return
	}
	q := r.URL.Query()
	links, err := h.service.List(r.Context(), q.Get("resource_type"), q.Get("resource_id"))
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "INTERNAL_ERROR", "Failed to list share links.")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"links": links})
}

func (h *Handler) revoke(w http.ResponseWriter, r *http.Request) {
	if !h.auth(w, r, sharelink.PermissionManage) {
		return
	}
	if err := h.service.Revoke(r.Context(), r.PathValue("id")); err != nil {
		if errors.Is(err, sharelink.ErrNotFound) {
			writeErr(w, http.StatusNotFound, "SHARELINK_NOT_FOUND", "Share link not found.")
			return
		}
		writeErr(w, http.StatusBadRequest, "SHARELINK_INVALID", err.Error())
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *Handler) redeem(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Token  string `json:"token"`
		Action string `json:"action"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeErr(w, http.StatusBadRequest, "INVALID_REQUEST", "Invalid JSON.")
		return
	}
	grant, err := h.service.Redeem(r.Context(), body.Token, body.Action)
	if err != nil {
		switch {
		case errors.Is(err, sharelink.ErrNotFound):
			writeErr(w, http.StatusNotFound, "SHARELINK_NOT_FOUND", "Invalid share token.")
		case errors.Is(err, sharelink.ErrAuthRequired):
			writeErr(w, http.StatusUnauthorized, "SHARELINK_AUTH_REQUIRED", "Authentication required.")
		case errors.Is(err, sharelink.ErrRevoked), errors.Is(err, sharelink.ErrExpired),
			errors.Is(err, sharelink.ErrUsageExhausted), errors.Is(err, sharelink.ErrActionDenied):
			writeErr(w, http.StatusForbidden, err.Error(), "Share link cannot be redeemed.")
		default:
			writeErr(w, http.StatusBadRequest, "SHARELINK_INVALID", err.Error())
		}
		return
	}
	writeJSON(w, http.StatusOK, grant)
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
