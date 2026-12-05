// Package http exposes HTTP management endpoints for the serialnumber module.
package http

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"

	"github.com/pangolin-framework/pangolin/modules/serialnumber"
	"github.com/pangolin-framework/pangolin/security/policy"
)

// Handler serves serial number catalog, source value search, rule validation,
// and dispenser CRUD endpoints.
type Handler struct {
	service    *serialnumber.Service
	authorizer policy.Authorizer
	mux        *http.ServeMux
}

// NewHandler constructs a Handler wired with svc and authorizer.
func NewHandler(svc *serialnumber.Service, auth policy.Authorizer) (*Handler, error) {
	if svc == nil || auth == nil {
		return nil, serialnumber.ErrInvalid
	}
	h := &Handler{service: svc, authorizer: auth, mux: http.NewServeMux()}
	h.mux.HandleFunc("GET /serial-numbers/catalog", h.catalog)
	h.mux.HandleFunc("GET /serial-numbers/sources/{source}/values", h.sourceValues)
	h.mux.HandleFunc("POST /serial-numbers/validate", h.validate)
	h.mux.HandleFunc("GET /serial-numbers/dispensers", h.listDispensers)
	h.mux.HandleFunc("GET /serial-numbers/dispensers/{name}", h.getDispenser)
	h.mux.HandleFunc("PUT /serial-numbers/dispensers/{name}", h.putDispenser)
	h.mux.HandleFunc("DELETE /serial-numbers/dispensers/{name}", h.deleteDispenser)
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

func (h *Handler) catalog(w http.ResponseWriter, r *http.Request) {
	if !h.auth(w, r, serialnumber.PermissionRead) {
		return
	}
	writeJSON(w, http.StatusOK, h.service.Catalog())
}

func (h *Handler) sourceValues(w http.ResponseWriter, r *http.Request) {
	if !h.auth(w, r, serialnumber.PermissionRead) {
		return
	}
	q := r.URL.Query()
	page, _ := strconv.Atoi(q.Get("page"))
	pageSize, _ := strconv.Atoi(q.Get("page_size"))
	res, err := h.service.ListSourceValues(r.Context(), r.PathValue("source"), q.Get("q"), page, pageSize)
	if err != nil {
		if errors.Is(err, serialnumber.ErrUnknownSource) {
			writeErr(w, http.StatusNotFound, "SERIALNUMBER_UNKNOWN_SOURCE", err.Error())
			return
		}
		writeErr(w, http.StatusBadRequest, "SERIALNUMBER_INVALID", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (h *Handler) validate(w http.ResponseWriter, r *http.Request) {
	if !h.auth(w, r, serialnumber.PermissionRead) {
		return
	}
	var def serialnumber.Definition
	if err := json.NewDecoder(r.Body).Decode(&def); err != nil {
		writeErr(w, http.StatusBadRequest, "INVALID_REQUEST", "Invalid JSON.")
		return
	}
	writeJSON(w, http.StatusOK, h.service.Validate(def))
}

func (h *Handler) listDispensers(w http.ResponseWriter, r *http.Request) {
	if !h.auth(w, r, serialnumber.PermissionRead) {
		return
	}
	items, err := h.service.ListDispensers(r.Context())
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "INTERNAL_ERROR", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"dispensers": items})
}

func (h *Handler) getDispenser(w http.ResponseWriter, r *http.Request) {
	if !h.auth(w, r, serialnumber.PermissionRead) {
		return
	}
	item, err := h.service.GetDispenser(r.Context(), r.PathValue("name"))
	if err != nil {
		if errors.Is(err, serialnumber.ErrNotFound) {
			writeErr(w, http.StatusNotFound, "SERIALNUMBER_NOT_FOUND", "Dispenser not found.")
			return
		}
		writeErr(w, http.StatusBadRequest, "SERIALNUMBER_INVALID", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, item)
}

func (h *Handler) putDispenser(w http.ResponseWriter, r *http.Request) {
	if !h.auth(w, r, serialnumber.PermissionManage) {
		return
	}
	var def serialnumber.Definition
	if err := json.NewDecoder(r.Body).Decode(&def); err != nil {
		writeErr(w, http.StatusBadRequest, "INVALID_REQUEST", "Invalid JSON.")
		return
	}
	def.Name = r.PathValue("name")
	hostLayer := r.URL.Query().Get("layer") == "global"
	view, err := h.service.SaveDispenser(r.Context(), def, hostLayer)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "SERIALNUMBER_INVALID", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, view)
}

func (h *Handler) deleteDispenser(w http.ResponseWriter, r *http.Request) {
	if !h.auth(w, r, serialnumber.PermissionManage) {
		return
	}
	hostLayer := r.URL.Query().Get("layer") == "global"
	if err := h.service.DeleteDispenser(r.Context(), r.PathValue("name"), hostLayer); err != nil {
		if errors.Is(err, serialnumber.ErrNotFound) {
			writeErr(w, http.StatusNotFound, "SERIALNUMBER_NOT_FOUND", "Dispenser not found.")
			return
		}
		writeErr(w, http.StatusBadRequest, "SERIALNUMBER_INVALID", err.Error())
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
