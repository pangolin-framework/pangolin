// Package http exposes authorized tenant webhook management endpoints.
package http

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"time"

	"github.com/pangolin-framework/pangolin/modules/webhook"
	"github.com/pangolin-framework/pangolin/security/policy"
	"github.com/pangolin-framework/pangolin/security/scope"
	transport "github.com/pangolin-framework/pangolin/transport/http"
)

const (
	maxJSONBodyBytes = 64 << 10
	maxGraceSeconds  = 30 * 24 * 3600 // 30 days; avoids time.Duration overflow
)

type Handler struct {
	service    *webhook.Service
	authorizer policy.Authorizer
	mux        *http.ServeMux
	handler    http.Handler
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
	h.handler = transport.SecurityHeaders(transport.AdminSecurityHeadersConfig())(h.mux)
	return h, nil
}

func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) { h.handler.ServeHTTP(w, r) }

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

func decodeJSON(w http.ResponseWriter, r *http.Request, dst any, allowEmpty bool) bool {
	r.Body = http.MaxBytesReader(w, r.Body, maxJSONBodyBytes)
	defer r.Body.Close()
	raw, err := io.ReadAll(r.Body)
	if err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			writeErr(w, http.StatusRequestEntityTooLarge, "PAYLOAD_TOO_LARGE", "Request body too large.")
			return false
		}
		writeErr(w, http.StatusBadRequest, "INVALID_REQUEST", "Invalid JSON.")
		return false
	}
	if len(bytes.TrimSpace(raw)) == 0 {
		if allowEmpty {
			return true
		}
		writeErr(w, http.StatusBadRequest, "INVALID_REQUEST", "Invalid JSON.")
		return false
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	if err := dec.Decode(dst); err != nil {
		writeErr(w, http.StatusBadRequest, "INVALID_REQUEST", "Invalid JSON.")
		return false
	}
	if err := dec.Decode(&struct{}{}); err != io.EOF {
		writeErr(w, http.StatusBadRequest, "INVALID_REQUEST", "Invalid JSON.")
		return false
	}
	return true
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
	if !decodeJSON(w, r, &body, false) {
		return
	}
	sub, secret, err := h.service.CreateSubscription(r.Context(), body.TargetURL, body.Events)
	if err != nil {
		switch {
		case errors.Is(err, webhook.ErrSSRFBlocked):
			writeErr(w, http.StatusBadRequest, "WEBHOOK_SSRF_BLOCKED", "Target URL is blocked by SSRF policy.")
		case errors.Is(err, webhook.ErrInvalid):
			writeErr(w, http.StatusBadRequest, "WEBHOOK_INVALID", "Invalid webhook subscription.")
		case errors.Is(err, scope.ErrDenied):
			writeErr(w, http.StatusForbidden, "ACCESS_DENIED", "Forbidden.")
		default:
			writeErr(w, http.StatusInternalServerError, "INTERNAL_ERROR", "Failed to create subscription.")
		}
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
	subs, err := h.service.Store().ListSubscriptions(r.Context(), b.Ref.TenantID, b.Ref.Kind, b.Ref.ID)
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
	if !decodeJSON(w, r, &body, true) {
		return
	}
	if body.GraceSeconds < 0 || body.GraceSeconds > maxGraceSeconds {
		writeErr(w, http.StatusBadRequest, "WEBHOOK_INVALID", "Invalid grace_seconds.")
		return
	}
	grace := 24 * time.Hour
	if body.GraceSeconds > 0 {
		grace = time.Duration(body.GraceSeconds) * time.Second
	}
	sub, secret, err := h.service.RotateSecret(r.Context(), r.PathValue("id"), grace)
	if err != nil {
		switch {
		case errors.Is(err, webhook.ErrNotFound):
			writeErr(w, http.StatusNotFound, "WEBHOOK_NOT_FOUND", "Subscription not found.")
		case errors.Is(err, webhook.ErrInvalid):
			writeErr(w, http.StatusBadRequest, "WEBHOOK_INVALID", "Invalid rotation request.")
		case errors.Is(err, scope.ErrDenied):
			writeErr(w, http.StatusForbidden, "ACCESS_DENIED", "Forbidden.")
		default:
			writeErr(w, http.StatusInternalServerError, "INTERNAL_ERROR", "Failed to rotate subscription secret.")
		}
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
	if err := h.service.Store().DeleteSubscription(r.Context(), b.Ref.TenantID, b.Ref.Kind, b.Ref.ID, r.PathValue("id")); err != nil {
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
	list, err := h.service.Store().ListSubscriptionDeliveries(r.Context(), b.Ref.TenantID, b.Ref.Kind, b.Ref.ID, r.PathValue("id"), 50)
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
