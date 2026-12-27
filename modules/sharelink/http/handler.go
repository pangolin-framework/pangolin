// Package http exposes HTTP endpoints for creating, listing, revoking, and
// redeeming scoped share links.
package http

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"time"

	"github.com/pangolin-framework/pangolin/modules/sharelink"
	"github.com/pangolin-framework/pangolin/security/policy"
	"github.com/pangolin-framework/pangolin/security/scope"
	transport "github.com/pangolin-framework/pangolin/transport/http"
)

const (
	maxJSONBodyBytes = 64 << 10
	maxTTLSeconds    = 10 * 365 * 24 * 3600 // 10 years; prevents time.Duration overflow
)

// HandlerOption customizes a sharelink HTTP Handler.
type HandlerOption func(*Handler)

// WithFailureLimiter installs a failure-only rate limiter for short-code redemption.
func WithFailureLimiter(l sharelink.FailureLimiter) HandlerOption {
	return func(h *Handler) { h.limiter = l }
}

// SuspendMiddleware disables delegated share credentials on wrapped management
// endpoints so share holders cannot mint, reset, or revoke share links.
func SuspendMiddleware() func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			next.ServeHTTP(w, r.WithContext(sharelink.Suspend(r.Context())))
		})
	}
}

type Handler struct {
	service    *sharelink.Service
	authorizer policy.Authorizer
	limiter    sharelink.FailureLimiter
	mux        *http.ServeMux
	handler    http.Handler
}

func NewHandler(svc *sharelink.Service, auth policy.Authorizer, opts ...HandlerOption) (*Handler, error) {
	if svc == nil || auth == nil {
		return nil, sharelink.ErrInvalid
	}
	h := &Handler{service: svc, authorizer: auth, mux: http.NewServeMux()}
	for _, opt := range opts {
		if opt != nil {
			opt(h)
		}
	}
	h.mux.HandleFunc("POST /share-links", h.create)
	h.mux.HandleFunc("GET /share-links", h.list)
	h.mux.HandleFunc("DELETE /share-links/{id}", h.revoke)
	h.mux.HandleFunc("POST /share-links/{id}/short-code", h.assignShortCode)
	h.mux.HandleFunc("POST /share-links/redeem", h.redeem)
	h.mux.HandleFunc("POST /share-links/redeem-short", h.redeemShort)
	h.handler = transport.SecurityHeaders(transport.AdminSecurityHeadersConfig())(h.mux)
	return h, nil
}

func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) { h.handler.ServeHTTP(w, r) }

func (h *Handler) auth(w http.ResponseWriter, r *http.Request, perm string) bool {
	if err := policy.Require(r.Context(), h.authorizer, perm, nil); err != nil {
		writeErr(w, http.StatusForbidden, "ACCESS_DENIED", "Forbidden.")
		return false
	}
	return true
}

func decodeJSON(w http.ResponseWriter, r *http.Request, dst any) bool {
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

func (h *Handler) create(w http.ResponseWriter, r *http.Request) {
	r = r.WithContext(sharelink.Suspend(r.Context()))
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
	if !decodeJSON(w, r, &body) {
		return
	}
	if body.TTLSeconds < 0 || body.TTLSeconds > maxTTLSeconds {
		writeErr(w, http.StatusBadRequest, "SHARELINK_INVALID", "Invalid ttl_seconds.")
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
		switch {
		case errors.Is(err, sharelink.ErrInvalid):
			writeErr(w, http.StatusBadRequest, "SHARELINK_INVALID", "Invalid share link request.")
		case errors.Is(err, scope.ErrDenied):
			writeErr(w, http.StatusForbidden, "ACCESS_DENIED", "Forbidden.")
		default:
			writeErr(w, http.StatusInternalServerError, "INTERNAL_ERROR", "Failed to create share link.")
		}
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"link": link, "token": token})
}

func (h *Handler) list(w http.ResponseWriter, r *http.Request) {
	r = r.WithContext(sharelink.Suspend(r.Context()))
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
	r = r.WithContext(sharelink.Suspend(r.Context()))
	if !h.auth(w, r, sharelink.PermissionManage) {
		return
	}
	if err := h.service.Revoke(r.Context(), r.PathValue("id")); err != nil {
		switch {
		case errors.Is(err, sharelink.ErrNotFound):
			writeErr(w, http.StatusNotFound, "SHARELINK_NOT_FOUND", "Share link not found.")
		case errors.Is(err, sharelink.ErrInvalid):
			writeErr(w, http.StatusBadRequest, "SHARELINK_INVALID", "Invalid share link identifier.")
		case errors.Is(err, scope.ErrDenied):
			writeErr(w, http.StatusForbidden, "ACCESS_DENIED", "Forbidden.")
		default:
			writeErr(w, http.StatusInternalServerError, "INTERNAL_ERROR", "Failed to revoke share link.")
		}
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *Handler) redeem(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Token  string `json:"token"`
		Action string `json:"action"`
	}
	if !decodeJSON(w, r, &body) {
		return
	}
	grant, err := h.service.Redeem(r.Context(), body.Token, body.Action)
	if err != nil {
		switch {
		case errors.Is(err, sharelink.ErrNotFound):
			writeErr(w, http.StatusNotFound, "SHARELINK_NOT_FOUND", "Invalid share token.")
		case errors.Is(err, sharelink.ErrAuthRequired):
			writeErr(w, http.StatusUnauthorized, "SHARELINK_AUTH_REQUIRED", "Authentication required.")
		case errors.Is(err, sharelink.ErrRevoked):
			writeErr(w, http.StatusForbidden, "SHARELINK_REVOKED", "Share link cannot be redeemed.")
		case errors.Is(err, sharelink.ErrExpired):
			writeErr(w, http.StatusForbidden, "SHARELINK_EXPIRED", "Share link cannot be redeemed.")
		case errors.Is(err, sharelink.ErrUsageExhausted):
			writeErr(w, http.StatusForbidden, "SHARELINK_USAGE_EXHAUSTED", "Share link cannot be redeemed.")
		case errors.Is(err, sharelink.ErrActionDenied):
			writeErr(w, http.StatusForbidden, "SHARELINK_ACTION_DENIED", "Share link cannot be redeemed.")
		case errors.Is(err, sharelink.ErrInvalid):
			writeErr(w, http.StatusBadRequest, "SHARELINK_INVALID", "Invalid redeem request.")
		default:
			writeErr(w, http.StatusInternalServerError, "INTERNAL_ERROR", "Failed to redeem share link.")
		}
		return
	}
	writeJSON(w, http.StatusOK, grant)
}

func (h *Handler) assignShortCode(w http.ResponseWriter, r *http.Request) {
	r = r.WithContext(sharelink.Suspend(r.Context()))
	if !h.auth(w, r, sharelink.PermissionManage) {
		return
	}
	code, err := h.service.AssignShortCode(r.Context(), r.PathValue("id"))
	if err != nil {
		switch {
		case errors.Is(err, sharelink.ErrNotFound):
			writeErr(w, http.StatusNotFound, "SHARELINK_NOT_FOUND", "Share link not found.")
		case errors.Is(err, sharelink.ErrInvalid):
			writeErr(w, http.StatusBadRequest, "SHARELINK_INVALID", "Invalid share link identifier.")
		case errors.Is(err, scope.ErrDenied):
			writeErr(w, http.StatusForbidden, "ACCESS_DENIED", "Forbidden.")
		default:
			writeErr(w, http.StatusInternalServerError, "INTERNAL_ERROR", "Failed to assign short code.")
		}
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"short_code": code})
}

func (h *Handler) redeemShort(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Code   string `json:"code"`
		Action string `json:"action"`
	}
	if !decodeJSON(w, r, &body) {
		return
	}
	clientIP := r.RemoteAddr
	if info, ok := transport.ClientFromContext(r.Context()); ok && info.IP.IsValid() {
		clientIP = info.IP.String()
	}
	grant, err := h.service.RedeemShortCode(r.Context(), body.Code, body.Action, clientIP, h.limiter)
	if err != nil {
		switch {
		case errors.Is(err, sharelink.ErrRateLimited):
			writeErr(w, http.StatusTooManyRequests, "SHARELINK_RATE_LIMITED", "Too many failed attempts.")
		case errors.Is(err, sharelink.ErrNotFound):
			writeErr(w, http.StatusNotFound, "SHARELINK_NOT_FOUND", "Invalid share code.")
		case errors.Is(err, sharelink.ErrAuthRequired):
			writeErr(w, http.StatusUnauthorized, "SHARELINK_AUTH_REQUIRED", "Authentication required.")
		case errors.Is(err, sharelink.ErrRevoked):
			writeErr(w, http.StatusForbidden, "SHARELINK_REVOKED", "Share link cannot be redeemed.")
		case errors.Is(err, sharelink.ErrExpired):
			writeErr(w, http.StatusForbidden, "SHARELINK_EXPIRED", "Share link cannot be redeemed.")
		case errors.Is(err, sharelink.ErrUsageExhausted):
			writeErr(w, http.StatusForbidden, "SHARELINK_USAGE_EXHAUSTED", "Share link cannot be redeemed.")
		case errors.Is(err, sharelink.ErrActionDenied):
			writeErr(w, http.StatusForbidden, "SHARELINK_ACTION_DENIED", "Share link cannot be redeemed.")
		case errors.Is(err, sharelink.ErrInvalid):
			writeErr(w, http.StatusBadRequest, "SHARELINK_INVALID", "Invalid redeem request.")
		default:
			writeErr(w, http.StatusInternalServerError, "INTERNAL_ERROR", "Failed to redeem share code.")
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
