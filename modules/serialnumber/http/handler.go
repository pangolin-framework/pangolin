// Package http exposes HTTP management endpoints for the serialnumber module.
package http

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"

	"github.com/pangolin-framework/pangolin/modules/serialnumber"
	"github.com/pangolin-framework/pangolin/security/policy"
	"github.com/pangolin-framework/pangolin/security/scope"
)

const maxRequestBodyBytes int64 = 64 << 10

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

func parsePositiveIntParam(raw string) (int, error) {
	if raw == "" {
		return 0, nil
	}
	v, err := strconv.Atoi(raw)
	if err != nil || v <= 0 {
		return 0, serialnumber.ErrInvalid
	}
	return v, nil
}

func parseLayerParam(raw string) (hostLayer bool, ok bool) {
	switch raw {
	case "", "tenant":
		return false, true
	case "global":
		return true, true
	default:
		return false, false
	}
}

func (h *Handler) sourceValues(w http.ResponseWriter, r *http.Request) {
	if !h.auth(w, r, serialnumber.PermissionRead) {
		return
	}
	q := r.URL.Query()
	page, err := parsePositiveIntParam(q.Get("page"))
	if err != nil {
		writeErr(w, http.StatusBadRequest, "SERIALNUMBER_INVALID", "Invalid page parameter.")
		return
	}
	pageSize, err := parsePositiveIntParam(q.Get("page_size"))
	if err != nil {
		writeErr(w, http.StatusBadRequest, "SERIALNUMBER_INVALID", "Invalid page_size parameter.")
		return
	}
	res, err := h.service.ListSourceValues(r.Context(), r.PathValue("source"), q.Get("q"), page, pageSize)
	if err != nil {
		if errors.Is(err, serialnumber.ErrUnknownSource) {
			writeErr(w, http.StatusNotFound, "SERIALNUMBER_UNKNOWN_SOURCE", "Unknown source.")
			return
		}
		writeServiceErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func decodeDefinitionBody(w http.ResponseWriter, r *http.Request) (serialnumber.Definition, bool) {
	if r.Body == nil {
		writeErr(w, http.StatusBadRequest, "INVALID_REQUEST", "Invalid JSON.")
		return serialnumber.Definition{}, false
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxRequestBodyBytes)
	raw, err := io.ReadAll(r.Body)
	if err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			writeErr(w, http.StatusRequestEntityTooLarge, "REQUEST_TOO_LARGE", "Request body too large.")
			return serialnumber.Definition{}, false
		}
		writeErr(w, http.StatusBadRequest, "INVALID_REQUEST", "Invalid JSON.")
		return serialnumber.Definition{}, false
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		writeErr(w, http.StatusBadRequest, "INVALID_REQUEST", "Invalid JSON.")
		return serialnumber.Definition{}, false
	}
	var def serialnumber.Definition
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&def); err != nil {
		writeErr(w, http.StatusBadRequest, "INVALID_REQUEST", "Invalid JSON.")
		return serialnumber.Definition{}, false
	}
	var trailing any
	if err := dec.Decode(&trailing); !errors.Is(err, io.EOF) {
		writeErr(w, http.StatusBadRequest, "INVALID_REQUEST", "Invalid JSON.")
		return serialnumber.Definition{}, false
	}
	return def, true
}

func (h *Handler) validate(w http.ResponseWriter, r *http.Request) {
	if !h.auth(w, r, serialnumber.PermissionRead) {
		return
	}
	def, ok := decodeDefinitionBody(w, r)
	if !ok {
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
		writeServiceErr(w, err)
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
		writeServiceErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, item)
}

func (h *Handler) authorizeLayerMutation(w http.ResponseWriter, r *http.Request) (hostLayer bool, ok bool) {
	hostLayer, valid := parseLayerParam(r.URL.Query().Get("layer"))
	if !valid {
		if !h.auth(w, r, serialnumber.PermissionManage) {
			return false, false
		}
		writeErr(w, http.StatusBadRequest, "SERIALNUMBER_INVALID", "Invalid layer parameter.")
		return false, false
	}
	perm := serialnumber.PermissionManage
	if hostLayer {
		perm = serialnumber.PermissionManageGlobal
	}
	if !h.auth(w, r, perm) {
		return false, false
	}
	return hostLayer, true
}

func (h *Handler) putDispenser(w http.ResponseWriter, r *http.Request) {
	hostLayer, ok := h.authorizeLayerMutation(w, r)
	if !ok {
		return
	}
	def, ok := decodeDefinitionBody(w, r)
	if !ok {
		return
	}
	def.Name = r.PathValue("name")
	view, err := h.service.SaveDispenser(r.Context(), def, hostLayer)
	if err != nil {
		writeServiceErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, view)
}

func (h *Handler) deleteDispenser(w http.ResponseWriter, r *http.Request) {
	hostLayer, ok := h.authorizeLayerMutation(w, r)
	if !ok {
		return
	}
	if err := h.service.DeleteDispenser(r.Context(), r.PathValue("name"), hostLayer); err != nil {
		writeServiceErr(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func writeServiceErr(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, scope.ErrDenied):
		writeErr(w, http.StatusForbidden, "ACCESS_DENIED", "Forbidden.")
	case errors.Is(err, serialnumber.ErrNotFound):
		writeErr(w, http.StatusNotFound, "SERIALNUMBER_NOT_FOUND", "Dispenser not found.")
	case errors.Is(err, serialnumber.ErrOverflow):
		writeErr(w, http.StatusConflict, "SERIALNUMBER_OVERFLOW", "Serial number capacity exhausted.")
	case errors.Is(err, serialnumber.ErrConcurrentModification):
		writeErr(w, http.StatusConflict, "SERIALNUMBER_CONCURRENT_MODIFICATION", "Concurrent dispenser update detected; please retry.")
	case errors.Is(err, serialnumber.ErrCorruptDefinition):
		writeErr(w, http.StatusInternalServerError, "SERIALNUMBER_CORRUPT_DEFINITION", "Stored dispenser definition is invalid.")
	case errors.Is(err, serialnumber.ErrUnknownSource):
		writeErr(w, http.StatusBadRequest, "SERIALNUMBER_UNKNOWN_SOURCE", "Unknown value source.")
	case errors.Is(err, serialnumber.ErrInvalidValue):
		writeErr(w, http.StatusBadRequest, "SERIALNUMBER_INVALID_VALUE", "Invalid field value.")
	case errors.Is(err, serialnumber.ErrInvalid):
		writeErr(w, http.StatusBadRequest, "SERIALNUMBER_INVALID", "Invalid serial number request.")
	default:
		writeErr(w, http.StatusInternalServerError, "INTERNAL_ERROR", "Internal server error.")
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
