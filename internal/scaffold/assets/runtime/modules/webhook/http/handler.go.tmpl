// Package http exposes authorized tenant webhook management endpoints.
package http

import (
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/pangolin-framework/pangolin/modules/webhook"
	"github.com/pangolin-framework/pangolin/security/policy"
	"github.com/pangolin-framework/pangolin/security/scope"
)

type Handler struct {
	service    *webhook.Service
	authorizer policy.Authorizer
	mux        *http.ServeMux
}

func NewHandler(svc *webhook.Service, auth policy.Authorizer) (*Handler, error) {
	if svc == nil || auth == nil {
		return nil, webhook.ErrInvalid
	}
	h := &Handler{service: svc, authorizer: auth, mux: http.NewServeMux()}
	h.mux.HandleFunc("GET /webhooks/events", h.listEvents)
	h.mux.HandleFunc("POST /webhooks/subscriptions", h.createSub)
	h.mux.HandleFunc("GET /webhooks/subscriptions", h.listSubs)
	h.mux.HandleFunc("POST /webhooks/subscriptions/{id}/rotate", h.rotateSecret)
	h.mux.HandleFunc("DELETE /webhooks/subscriptions/{id}", h.deleteSub)
	h.mux.HandleFunc("GET /webhooks/subscriptions/{id}/deliveries", h.listDeliveries)
	return h, nil
}

func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) { h.mux.ServeHTTP(w, r) }

func (h *Handler) auth(w http.ResponseWriter, r *http.Request, perm string) (scope.ScopeBinding, bool) {
	if err := policy.Require(r.Context(), h.authorizer, perm, nil); err != nil {
		writeErr(w, http.StatusForbidden, "ACCESS_DENIED", "Forbidden.")
		return scope.ScopeBinding{}, false
	}
	b, ok := scope.Current(r.Context())
	if !ok {
		writeErr(w, http.StatusForbidden, "ACCESS_DENIED", "Missing scope.")
		return scope.ScopeBinding{}, false
	}
	return b, true
}

func (h *Handler) listEvents(w http.ResponseWriter, r *http.Request) {
	if _, ok := h.auth(w, r, webhook.PermissionRead); !ok {
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"events":  h.service.Registry().List(),
		"openapi": h.service.Registry().OpenAPIWebhooks(),
	})
}

func (h *Handler) createSub(w http.ResponseWriter, r *http.Request) {
	if _, ok := h.auth(w, r, webhook.PermissionManage); !ok {
		return
	}
	var body struct {
		TargetURL string   `json:"target_url"`
		Events    []string `json:"events"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeErr(w, http.StatusBadRequest, "INVALID_REQUEST", "Invalid JSON.")
		return
	}
	sub, secret, err := h.service.CreateSubscription(r.Context(), body.TargetURL, body.Events)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "WEBHOOK_INVALID", err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{
		"subscription": sub,
		"secret":       secret,
	})
}

func (h *Handler) listSubs(w http.ResponseWriter, r *http.Request) {
	b, ok := h.auth(w, r, webhook.PermissionRead)
	if !ok {
		return
	}
	subs, err := h.service.Store().ListSubscriptions(r.Context(), b.Ref.TenantID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "INTERNAL_ERROR", "Failed to list subscriptions.")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"subscriptions": subs})
}

func (h *Handler) rotateSecret(w http.ResponseWriter, r *http.Request) {
	if _, ok := h.auth(w, r, webhook.PermissionManage); !ok {
		return
	}
	var body struct {
		GraceSeconds int64 `json:"grace_seconds"`
	}
	_ = json.NewDecoder(r.Body).Decode(&body)
	grace := time.Duration(body.GraceSeconds) * time.Second
	if grace <= 0 {
		grace = 24 * time.Hour
	}
	sub, secret, err := h.service.RotateSecret(r.Context(), r.PathValue("id"), grace)
	if err != nil {
		if errors.Is(err, webhook.ErrNotFound) {
			writeErr(w, http.StatusNotFound, "WEBHOOK_NOT_FOUND", "Subscription not found.")
			return
		}
		writeErr(w, http.StatusBadRequest, "WEBHOOK_INVALID", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"subscription": sub,
		"secret":       secret,
	})
}

func (h *Handler) deleteSub(w http.ResponseWriter, r *http.Request) {
	b, ok := h.auth(w, r, webhook.PermissionManage)
	if !ok {
		return
	}
	if err := h.service.Store().DeleteSubscription(r.Context(), b.Ref.TenantID, r.PathValue("id")); err != nil {
		writeErr(w, http.StatusInternalServerError, "INTERNAL_ERROR", "Failed to delete subscription.")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *Handler) listDeliveries(w http.ResponseWriter, r *http.Request) {
	b, ok := h.auth(w, r, webhook.PermissionRead)
	if !ok {
		return
	}
	list, err := h.service.Store().ListSubscriptionDeliveries(r.Context(), b.Ref.TenantID, r.PathValue("id"), 50)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "INTERNAL_ERROR", "Failed to list deliveries.")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"deliveries": list})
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
