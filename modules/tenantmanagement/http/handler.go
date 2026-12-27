// Package http exposes authorized Host-only HTTP endpoints for tenant
// lifecycle management (create, lookup, rename, suspend, soft-delete, and
// encrypted DSN rotation) without ever leaking DSN secrets.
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

	"github.com/pangolin-framework/pangolin/domain"
	"github.com/pangolin-framework/pangolin/modules/tenantmanagement"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/security/policy"
	"github.com/pangolin-framework/pangolin/security/scope"
	transport "github.com/pangolin-framework/pangolin/transport/http"
)

const (
	PermissionRead   = "tenantmanagement.read"
	PermissionWrite  = "tenantmanagement.write"
	maxJSONBodyBytes = 64 << 10
)

// Handler serves Host-only tenant management HTTP routes.
type Handler struct {
	service    *tenantmanagement.Service
	uow        uow.UnitOfWorkManager
	authorizer policy.Authorizer
	mux        *http.ServeMux
	handler    http.Handler
}

// NewHandler creates a tenantmanagement HTTP handler wrapped with admin security headers.
func NewHandler(svc *tenantmanagement.Service, mgr uow.UnitOfWorkManager, auth policy.Authorizer) (*Handler, error) {
	if svc == nil || mgr == nil || auth == nil {
		return nil, tenantmanagement.ErrInvalid
	}
	h := &Handler{
		service:    svc,
		uow:        mgr,
		authorizer: auth,
		mux:        http.NewServeMux(),
	}
	h.mux.HandleFunc("POST /tenants", h.create)
	h.mux.HandleFunc("GET /tenants/{idOrName}", h.lookup)
	h.mux.HandleFunc("PATCH /tenants/{id}/name", h.rename)
	h.mux.HandleFunc("POST /tenants/{id}/suspend", h.suspend)
	h.mux.HandleFunc("DELETE /tenants/{id}", h.softDelete)
	h.mux.HandleFunc("POST /tenants/{id}/dsn", h.rotateDSN)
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
	dec.DisallowUnknownFields()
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
	if !h.auth(w, r, PermissionWrite) {
		return
	}
	var body struct {
		ID           string                 `json:"id"`
		Name         string                 `json:"name"`
		DedicatedDSN string                 `json:"dedicated_dsn"`
		Extra        domain.ExtraProperties `json:"extra_properties"`
	}
	if !decodeJSON(w, r, &body) {
		return
	}
	var created tenantmanagement.Tenant
	err := h.uow.Within(r.Context(), uow.Options{Mode: uow.ReadWrite}, func(ctx context.Context) error {
		var cErr error
		created, cErr = h.service.Create(ctx, body.ID, body.Name, body.DedicatedDSN, body.Extra)
		return cErr
	})
	if err != nil {
		writeServiceErr(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"tenant": created})
}

func (h *Handler) lookup(w http.ResponseWriter, r *http.Request) {
	if !h.auth(w, r, PermissionRead) {
		return
	}
	if !h.service.IsHost(r.Context()) {
		writeErr(w, http.StatusForbidden, "HOST_ONLY", "Host control-plane access required.")
		return
	}
	t, found, err := h.service.FindByIDOrName(r.Context(), r.PathValue("idOrName"))
	if err != nil {
		writeServiceErr(w, err)
		return
	}
	if !found {
		writeErr(w, http.StatusNotFound, "TENANT_NOT_FOUND", "Tenant not found.")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"tenant": t})
}

func (h *Handler) rename(w http.ResponseWriter, r *http.Request) {
	if !h.auth(w, r, PermissionWrite) {
		return
	}
	var body struct {
		Name            string `json:"name"`
		ExpectedVersion int64  `json:"expected_version"`
	}
	if !decodeJSON(w, r, &body) {
		return
	}
	if body.ExpectedVersion <= 0 {
		writeErr(w, http.StatusBadRequest, "TENANT_INVALID", "expected_version must be positive.")
		return
	}
	id := strings.TrimSpace(r.PathValue("id"))
	err := h.uow.Within(r.Context(), uow.Options{Mode: uow.ReadWrite}, func(ctx context.Context) error {
		return h.service.Rename(ctx, id, body.Name, body.ExpectedVersion)
	})
	if err != nil {
		writeServiceErr(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *Handler) suspend(w http.ResponseWriter, r *http.Request) {
	if !h.auth(w, r, PermissionWrite) {
		return
	}
	var body struct {
		ExpectedVersion int64 `json:"expected_version"`
	}
	if !decodeJSON(w, r, &body) {
		return
	}
	if body.ExpectedVersion <= 0 {
		writeErr(w, http.StatusBadRequest, "TENANT_INVALID", "expected_version must be positive.")
		return
	}
	id := strings.TrimSpace(r.PathValue("id"))
	err := h.uow.Within(r.Context(), uow.Options{Mode: uow.ReadWrite}, func(ctx context.Context) error {
		return h.service.Suspend(ctx, id, body.ExpectedVersion)
	})
	if err != nil {
		writeServiceErr(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *Handler) softDelete(w http.ResponseWriter, r *http.Request) {
	if !h.auth(w, r, PermissionWrite) {
		return
	}
	expectedVersion, ok := parseExpectedVersion(w, r)
	if !ok {
		return
	}
	id := strings.TrimSpace(r.PathValue("id"))
	err := h.uow.Within(r.Context(), uow.Options{Mode: uow.ReadWrite}, func(ctx context.Context) error {
		return h.service.SoftDelete(ctx, id, expectedVersion)
	})
	if err != nil {
		writeServiceErr(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func parseExpectedVersion(w http.ResponseWriter, r *http.Request) (int64, bool) {
	qRaw := strings.TrimSpace(r.URL.Query().Get("expected_version"))
	if qRaw != "" {
		v, err := strconv.ParseInt(qRaw, 10, 64)
		if err != nil || v <= 0 {
			writeErr(w, http.StatusBadRequest, "TENANT_INVALID", "expected_version must be positive.")
			return 0, false
		}
		return v, true
	}
	var body struct {
		ExpectedVersion int64 `json:"expected_version"`
	}
	if !decodeJSON(w, r, &body) {
		return 0, false
	}
	if body.ExpectedVersion <= 0 {
		writeErr(w, http.StatusBadRequest, "TENANT_INVALID", "expected_version must be positive.")
		return 0, false
	}
	return body.ExpectedVersion, true
}

func (h *Handler) rotateDSN(w http.ResponseWriter, r *http.Request) {
	if !h.auth(w, r, PermissionWrite) {
		return
	}
	var body struct {
		DSN             string `json:"dsn"`
		ExpectedVersion int64  `json:"expected_version"`
	}
	if !decodeJSON(w, r, &body) {
		return
	}
	if body.ExpectedVersion <= 0 {
		writeErr(w, http.StatusBadRequest, "TENANT_INVALID", "expected_version must be positive.")
		return
	}
	id := strings.TrimSpace(r.PathValue("id"))
	var ver int64
	err := h.uow.Within(r.Context(), uow.Options{Mode: uow.ReadWrite}, func(ctx context.Context) error {
		var rErr error
		ver, rErr = h.service.RotateDSN(ctx, id, body.DSN, body.ExpectedVersion)
		return rErr
	})
	if err != nil {
		writeServiceErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"dsn_version": ver})
}

func writeServiceErr(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, tenantmanagement.ErrHostOnly):
		writeErr(w, http.StatusForbidden, "HOST_ONLY", "Host control-plane access required.")
	case errors.Is(err, scope.ErrDenied):
		writeErr(w, http.StatusForbidden, "ACCESS_DENIED", "Forbidden.")
	case errors.Is(err, tenantmanagement.ErrInvalid):
		writeErr(w, http.StatusBadRequest, "TENANT_INVALID", "Invalid tenant request.")
	case errors.Is(err, tenantmanagement.ErrNotFound):
		writeErr(w, http.StatusNotFound, "TENANT_NOT_FOUND", "Tenant not found.")
	case errors.Is(err, tenantmanagement.ErrConflict):
		writeErr(w, http.StatusConflict, "TENANT_CONFLICT", "Tenant conflict.")
	default:
		writeErr(w, http.StatusInternalServerError, "INTERNAL_ERROR", "Tenant operation failed.")
	}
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
