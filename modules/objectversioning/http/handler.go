// Package http exposes HTTP endpoints for modules/objectversioning with strict
// objectversioning.read / objectversioning.manage permission checks.
package http

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/pangolin-framework/pangolin/application/paging"
	"github.com/pangolin-framework/pangolin/modules/objectversioning"
	"github.com/pangolin-framework/pangolin/security/policy"
	"github.com/pangolin-framework/pangolin/security/scope"
)

const (
	maxBodyBytes     = 1 << 20
	defaultListLimit = 100
	maxListLimit     = 500
)

// Handler serves object version listing, commit, publish, restore, diff, as-of,
// labels, and pins endpoints.
type Handler struct {
	service    *objectversioning.Service
	authorizer policy.Authorizer
	mux        *http.ServeMux
}

// NewHandler creates an HTTP Handler for objectversioning.
func NewHandler(svc *objectversioning.Service, auth policy.Authorizer) (*Handler, error) {
	if svc == nil || auth == nil {
		return nil, objectversioning.ErrInvalid
	}
	h := &Handler{service: svc, authorizer: auth, mux: http.NewServeMux()}
	h.mux.HandleFunc("GET /object-versions/{type}/{id}", h.list)
	h.mux.HandleFunc("POST /object-versions/{type}/{id}/commit", h.commit)
	h.mux.HandleFunc("POST /object-versions/{type}/{id}/publish", h.publish)
	h.mux.HandleFunc("POST /object-versions/{type}/{id}/restore", h.restore)
	h.mux.HandleFunc("GET /object-versions/{type}/{id}/diff", h.diff)
	h.mux.HandleFunc("GET /object-versions/{type}/{id}/as-of", h.asOf)
	h.mux.HandleFunc("PUT /object-versions/{type}/{id}/labels/{label}", h.setLabel)
	h.mux.HandleFunc("GET /object-versions/{type}/{id}/labels/{label}", h.getByLabel)
	h.mux.HandleFunc("POST /object-versions/versions/{versionId}/pins/{holder}", h.pin)
	h.mux.HandleFunc("DELETE /object-versions/versions/{versionId}/pins/{holder}", h.unpin)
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

func isNullOrEmptyRaw(raw json.RawMessage) bool {
	trimmed := bytes.TrimSpace(raw)
	return len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null"))
}

func (h *Handler) list(w http.ResponseWriter, r *http.Request) {
	if !h.auth(w, r, objectversioning.PermissionRead) {
		return
	}
	q := r.URL.Query()
	limit := defaultListLimit
	if rawLimit := strings.TrimSpace(q.Get("limit")); rawLimit != "" {
		v, err := strconv.Atoi(rawLimit)
		if err != nil || v <= 0 {
			writeErr(w, http.StatusBadRequest, "INVALID_REQUEST", "Invalid limit.")
			return
		}
		if v > maxListLimit {
			v = maxListLimit
		}
		limit = v
	}
	offset := 0
	if rawOffset := strings.TrimSpace(q.Get("offset")); rawOffset != "" {
		v, err := strconv.Atoi(rawOffset)
		if err != nil || v < 0 {
			writeErr(w, http.StatusBadRequest, "INVALID_REQUEST", "Invalid offset.")
			return
		}
		offset = v
	}
	cursor := q.Get("cursor")
	if offset > 0 && cursor != "" {
		writeErr(w, http.StatusBadRequest, "INVALID_REQUEST", "Cursor and offset are mutually exclusive.")
		return
	}
	page, err := h.service.ListPage(r.Context(), r.PathValue("type"), r.PathValue("id"), paging.PageRequest{
		Limit:  limit,
		Offset: offset,
		Cursor: cursor,
	})
	if err != nil {
		mapVerErr(w, err)
		return
	}
	resp := map[string]any{
		"versions": page.Items,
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

func (h *Handler) commit(w http.ResponseWriter, r *http.Request) {
	if !h.auth(w, r, objectversioning.PermissionManage) {
		return
	}
	var body struct {
		State         json.RawMessage `json:"state"`
		EffectiveFrom *time.Time      `json:"effective_from"`
		Note          string          `json:"note"`
	}
	if !decodeJSON(w, r, &body) {
		return
	}
	var state any
	if !isNullOrEmptyRaw(body.State) {
		state = body.State
	}
	v, created, err := h.service.Commit(r.Context(), objectversioning.CommitRequest{
		ObjectType:    r.PathValue("type"),
		ObjectID:      r.PathValue("id"),
		State:         state,
		EffectiveFrom: body.EffectiveFrom,
		Note:          body.Note,
	})
	if err != nil {
		mapVerErr(w, err)
		return
	}
	status := http.StatusOK
	if created {
		status = http.StatusCreated
	}
	writeJSON(w, status, map[string]any{"version": v, "created": created})
}

func (h *Handler) publish(w http.ResponseWriter, r *http.Request) {
	if !h.auth(w, r, objectversioning.PermissionManage) {
		return
	}
	var body struct {
		State         json.RawMessage `json:"state"`
		Label         string          `json:"label"`
		EffectiveFrom *time.Time      `json:"effective_from"`
		Note          string          `json:"note"`
	}
	if !decodeJSON(w, r, &body) {
		return
	}
	var state any
	if !isNullOrEmptyRaw(body.State) {
		state = body.State
	}
	v, err := h.service.Publish(r.Context(), objectversioning.PublishRequest{
		ObjectType:    r.PathValue("type"),
		ObjectID:      r.PathValue("id"),
		State:         state,
		Label:         body.Label,
		EffectiveFrom: body.EffectiveFrom,
		Note:          body.Note,
	})
	if err != nil {
		mapVerErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, v)
}

func (h *Handler) restore(w http.ResponseWriter, r *http.Request) {
	if !h.auth(w, r, objectversioning.PermissionManage) {
		return
	}
	var body struct {
		TargetVersionID string          `json:"target_version_id"`
		CurrentState    json.RawMessage `json:"current_state"`
		Note            string          `json:"note"`
	}
	if !decodeJSON(w, r, &body) {
		return
	}
	var cur any
	if !isNullOrEmptyRaw(body.CurrentState) {
		cur = body.CurrentState
	}
	v, err := h.service.Restore(r.Context(), objectversioning.RestoreRequest{
		ObjectType:      r.PathValue("type"),
		ObjectID:        r.PathValue("id"),
		TargetVersionID: body.TargetVersionID,
		CurrentState:    cur,
		Note:            body.Note,
	})
	if err != nil {
		mapVerErr(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, v)
}

func (h *Handler) diff(w http.ResponseWriter, r *http.Request) {
	if !h.auth(w, r, objectversioning.PermissionRead) {
		return
	}
	ot := strings.TrimSpace(r.PathValue("type"))
	oid := strings.TrimSpace(r.PathValue("id"))
	if ot == "" || oid == "" {
		mapVerErr(w, objectversioning.ErrInvalid)
		return
	}
	q := r.URL.Query()
	fromV, err := h.service.GetByID(r.Context(), q.Get("from"))
	if err != nil {
		mapVerErr(w, err)
		return
	}
	toV, err := h.service.GetByID(r.Context(), q.Get("to"))
	if err != nil {
		mapVerErr(w, err)
		return
	}
	if fromV.ObjectType != ot || fromV.ObjectID != oid || toV.ObjectType != ot || toV.ObjectID != oid {
		mapVerErr(w, objectversioning.ErrNotFound)
		return
	}
	ops, err := objectversioning.Diff(fromV.Content, toV.Content)
	if err != nil {
		mapVerErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ops": ops})
}

func (h *Handler) asOf(w http.ResponseWriter, r *http.Request) {
	if !h.auth(w, r, objectversioning.PermissionRead) {
		return
	}
	at, err := time.Parse(time.RFC3339, r.URL.Query().Get("at"))
	if err != nil {
		writeErr(w, http.StatusBadRequest, "INVALID_REQUEST", "Invalid RFC3339 'at' timestamp.")
		return
	}
	v, err := h.service.GetAsOf(r.Context(), r.PathValue("type"), r.PathValue("id"), at)
	if err != nil {
		mapVerErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, v)
}

func (h *Handler) setLabel(w http.ResponseWriter, r *http.Request) {
	if !h.auth(w, r, objectversioning.PermissionManage) {
		return
	}
	var body struct {
		VersionID string `json:"version_id"`
	}
	if !decodeJSON(w, r, &body) {
		return
	}
	if err := h.service.SetLabel(r.Context(), r.PathValue("type"), r.PathValue("id"), r.PathValue("label"), body.VersionID); err != nil {
		mapVerErr(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *Handler) getByLabel(w http.ResponseWriter, r *http.Request) {
	if !h.auth(w, r, objectversioning.PermissionRead) {
		return
	}
	v, err := h.service.GetByLabel(r.Context(), r.PathValue("type"), r.PathValue("id"), r.PathValue("label"))
	if err != nil {
		mapVerErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, v)
}

func (h *Handler) pin(w http.ResponseWriter, r *http.Request) {
	if !h.auth(w, r, objectversioning.PermissionManage) {
		return
	}
	if err := h.service.Pin(r.Context(), r.PathValue("versionId"), r.PathValue("holder")); err != nil {
		mapVerErr(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *Handler) unpin(w http.ResponseWriter, r *http.Request) {
	if !h.auth(w, r, objectversioning.PermissionManage) {
		return
	}
	if err := h.service.Unpin(r.Context(), r.PathValue("versionId"), r.PathValue("holder")); err != nil {
		mapVerErr(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func mapVerErr(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, scope.ErrDenied):
		writeErr(w, http.StatusForbidden, "ACCESS_DENIED", "Forbidden.")
	case errors.Is(err, objectversioning.ErrInvalid):
		writeErr(w, http.StatusBadRequest, "OBJECTVERSIONING_INVALID", "Invalid request.")
	case errors.Is(err, objectversioning.ErrNotFound):
		writeErr(w, http.StatusNotFound, "OBJECTVERSIONING_NOT_FOUND", "Not found.")
	case errors.Is(err, objectversioning.ErrVersionConflict):
		writeErr(w, http.StatusConflict, "OBJECTVERSIONING_CONFLICT", "Version conflict.")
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
