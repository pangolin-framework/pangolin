// Package http exposes HTTP endpoints for modules/objecttags with strict
// objecttags.view / objecttags.manage permission checks.
package http

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/pangolin-framework/pangolin/modules/objecttags"
	"github.com/pangolin-framework/pangolin/security/policy"
	"github.com/pangolin-framework/pangolin/security/scope"
)

const maxBodyBytes = 1 << 20

// Handler serves tag catalog, impact, object assignment, and cross-type search endpoints.
type Handler struct {
	service    *objecttags.Service
	authorizer policy.Authorizer
	mux        *http.ServeMux
}

// NewHandler creates an HTTP Handler for objecttags.
func NewHandler(svc *objecttags.Service, auth policy.Authorizer) (*Handler, error) {
	if svc == nil || auth == nil {
		return nil, objecttags.ErrInvalid
	}
	h := &Handler{service: svc, authorizer: auth, mux: http.NewServeMux()}
	h.mux.HandleFunc("GET /object-tags", h.listTags)
	h.mux.HandleFunc("POST /object-tags", h.createTag)
	h.mux.HandleFunc("PUT /object-tags/{id}", h.updateTag)
	h.mux.HandleFunc("DELETE /object-tags/{id}", h.deleteTag)
	h.mux.HandleFunc("GET /object-tags/{id}/impact", h.impact)
	h.mux.HandleFunc("GET /object-tags/objects/{type}/{id}", h.objectTags)
	h.mux.HandleFunc("PUT /object-tags/objects/{type}/{id}", h.replaceObjectTags)
	h.mux.HandleFunc("POST /object-tags/search", h.search)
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

func decodeJSON(w http.ResponseWriter, r *http.Request, dst any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, maxBodyBytes)
	if err := json.NewDecoder(r.Body).Decode(dst); err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			writeErr(w, http.StatusRequestEntityTooLarge, "REQUEST_TOO_LARGE", "Request body too large.")
			return false
		}
		writeErr(w, http.StatusBadRequest, "INVALID_REQUEST", "Invalid JSON.")
		return false
	}
	return true
}

func (h *Handler) listTags(w http.ResponseWriter, r *http.Request) {
	if !h.auth(w, r, objecttags.PermissionView) {
		return
	}
	tags, err := h.service.ListTags(r.Context(), r.URL.Query().Get("q"))
	if err != nil {
		mapTagErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"tags": tags})
}

func (h *Handler) createTag(w http.ResponseWriter, r *http.Request) {
	if !h.auth(w, r, objecttags.PermissionManage) {
		return
	}
	var body struct {
		Name  string          `json:"name"`
		Extra json.RawMessage `json:"extra"`
	}
	if !decodeJSON(w, r, &body) {
		return
	}
	tag, err := h.service.CreateTag(r.Context(), body.Name, body.Extra)
	if err != nil {
		mapTagErr(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, tag)
}

func (h *Handler) updateTag(w http.ResponseWriter, r *http.Request) {
	if !h.auth(w, r, objecttags.PermissionManage) {
		return
	}
	var body struct {
		Name  string          `json:"name"`
		Extra json.RawMessage `json:"extra"`
	}
	if !decodeJSON(w, r, &body) {
		return
	}
	tag, err := h.service.UpdateTag(r.Context(), r.PathValue("id"), body.Name, body.Extra)
	if err != nil {
		mapTagErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, tag)
}

func (h *Handler) deleteTag(w http.ResponseWriter, r *http.Request) {
	if !h.auth(w, r, objecttags.PermissionManage) {
		return
	}
	if err := h.service.DeleteTag(r.Context(), r.PathValue("id")); err != nil {
		mapTagErr(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *Handler) impact(w http.ResponseWriter, r *http.Request) {
	if !h.auth(w, r, objecttags.PermissionView) {
		return
	}
	rep, err := h.service.Impact(r.Context(), r.PathValue("id"))
	if err != nil {
		mapTagErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, rep)
}

func (h *Handler) objectTags(w http.ResponseWriter, r *http.Request) {
	if !h.auth(w, r, objecttags.PermissionView) {
		return
	}
	ot := strings.TrimSpace(r.PathValue("type"))
	id := strings.TrimSpace(r.PathValue("id"))
	if err := h.service.CheckVisible(r.Context(), ot, id, true); err != nil {
		mapTagErr(w, err)
		return
	}
	byObj, err := h.service.BatchTagsForObjects(r.Context(), ot, []string{id})
	if err != nil {
		mapTagErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"tags": byObj[id]})
}

func (h *Handler) replaceObjectTags(w http.ResponseWriter, r *http.Request) {
	if !h.auth(w, r, objecttags.PermissionManage) {
		return
	}
	var body struct {
		TagIDs []string `json:"tag_ids"`
	}
	if !decodeJSON(w, r, &body) {
		return
	}
	ot := strings.TrimSpace(r.PathValue("type"))
	id := strings.TrimSpace(r.PathValue("id"))
	if err := h.service.CheckVisible(r.Context(), ot, id, false); err != nil {
		mapTagErr(w, err)
		return
	}
	if err := h.service.ReplaceTags(r.Context(), ot, id, body.TagIDs); err != nil {
		mapTagErr(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *Handler) search(w http.ResponseWriter, r *http.Request) {
	if !h.auth(w, r, objecttags.PermissionView) {
		return
	}
	var req objecttags.SearchRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	page, err := h.service.Search(r.Context(), req)
	if err != nil {
		mapTagErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, page)
}

func mapTagErr(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, scope.ErrDenied):
		writeErr(w, http.StatusForbidden, "ACCESS_DENIED", "Forbidden.")
	case errors.Is(err, objecttags.ErrInvalid):
		writeErr(w, http.StatusBadRequest, "OBJECTTAGS_INVALID", "Invalid request.")
	case errors.Is(err, objecttags.ErrUnregistered):
		writeErr(w, http.StatusBadRequest, "OBJECTTAGS_UNREGISTERED_TYPE", "Unregistered object type.")
	case errors.Is(err, objecttags.ErrNotFound):
		writeErr(w, http.StatusNotFound, "OBJECTTAGS_NOT_FOUND", "Not found.")
	case errors.Is(err, objecttags.ErrConflict):
		writeErr(w, http.StatusConflict, "OBJECTTAGS_CONFLICT", "Conflict.")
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
