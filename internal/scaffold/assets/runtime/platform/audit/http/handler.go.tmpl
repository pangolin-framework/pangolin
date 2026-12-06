// Package http exposes authorized HTTP endpoints for querying, exporting
// (JSONL/CSV), and hash-chain verifying audit logs.
package http

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"time"

	"github.com/pangolin-framework/pangolin/platform/audit"
	"github.com/pangolin-framework/pangolin/security/policy"
	"github.com/pangolin-framework/pangolin/security/scope"
)

// Handler serves authorized audit query, export, and chain verification routes.
type Handler struct {
	manager    *audit.Manager
	authorizer policy.Authorizer
	mux        *http.ServeMux
}

func NewHandler(mgr *audit.Manager, auth policy.Authorizer) (*Handler, error) {
	if mgr == nil || auth == nil {
		return nil, audit.ErrInvalid
	}
	h := &Handler{manager: mgr, authorizer: auth, mux: http.NewServeMux()}
	h.mux.HandleFunc("GET /audit/records", h.queryRecords)
	h.mux.HandleFunc("GET /audit/export", h.exportRecords)
	h.mux.HandleFunc("POST /audit/verify", h.verifyChain)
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

func parseFilter(r *http.Request) (audit.QueryFilter, error) {
	q := r.URL.Query()
	f := audit.QueryFilter{
		Action:      q.Get("action"),
		Resource:    q.Get("resource"),
		Result:      q.Get("result"),
		PrincipalID: q.Get("principal_id"),
	}
	if raw := q.Get("limit"); raw != "" {
		v, err := strconv.Atoi(raw)
		if err != nil || v <= 0 {
			return audit.QueryFilter{}, fmt.Errorf("limit must be a positive integer")
		}
		f.Limit = v
	}
	if raw := q.Get("offset"); raw != "" {
		v, err := strconv.Atoi(raw)
		if err != nil || v < 0 {
			return audit.QueryFilter{}, fmt.Errorf("offset must be a non-negative integer")
		}
		f.Offset = v
	}
	if raw := q.Get("from"); raw != "" {
		t, err := time.Parse(time.RFC3339Nano, raw)
		if err != nil {
			return audit.QueryFilter{}, fmt.Errorf("from must be an RFC3339 timestamp")
		}
		f.From = &t
	}
	if raw := q.Get("to"); raw != "" {
		t, err := time.Parse(time.RFC3339Nano, raw)
		if err != nil {
			return audit.QueryFilter{}, fmt.Errorf("to must be an RFC3339 timestamp")
		}
		f.To = &t
	}
	if f.From != nil && f.To != nil && f.From.After(*f.To) {
		return audit.QueryFilter{}, fmt.Errorf("from must not be after to")
	}
	return f, nil
}

func (h *Handler) queryRecords(w http.ResponseWriter, r *http.Request) {
	if !h.authorize(w, r, audit.PermissionRecordsRead) {
		return
	}
	filter, err := parseFilter(r)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "INVALID_FILTER", err.Error())
		return
	}
	page, err := h.manager.Query(r.Context(), filter)
	if err != nil {
		if errors.Is(err, scope.ErrDenied) {
			writeErr(w, http.StatusForbidden, "ACCESS_DENIED", "Forbidden.")
			return
		}
		writeErr(w, http.StatusInternalServerError, "INTERNAL_ERROR", "Audit query failed.")
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_ = json.NewEncoder(w).Encode(page)
}

func (h *Handler) exportRecords(w http.ResponseWriter, r *http.Request) {
	if !h.authorize(w, r, audit.PermissionRecordsExport) {
		return
	}
	format := r.URL.Query().Get("format")
	if format == "" {
		format = "jsonl"
	}
	if format != "jsonl" && format != "csv" {
		writeErr(w, http.StatusBadRequest, "INVALID_FORMAT", "format must be jsonl or csv")
		return
	}
	filter, err := parseFilter(r)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "INVALID_FILTER", err.Error())
		return
	}
	var buf bytes.Buffer
	if _, err := h.manager.Export(r.Context(), filter, format, &buf); err != nil {
		if errors.Is(err, scope.ErrDenied) {
			writeErr(w, http.StatusForbidden, "ACCESS_DENIED", "Forbidden.")
			return
		}
		writeErr(w, http.StatusInternalServerError, "INTERNAL_ERROR", "Audit export failed.")
		return
	}
	w.Header().Set("X-Content-Type-Options", "nosniff")
	if format == "csv" {
		w.Header().Set("Content-Type", "text/csv; charset=utf-8")
		w.Header().Set("Content-Disposition", `attachment; filename="audit-export.csv"`)
	} else {
		w.Header().Set("Content-Type", "application/x-ndjson; charset=utf-8")
		w.Header().Set("Content-Disposition", `attachment; filename="audit-export.jsonl"`)
	}
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(buf.Bytes())
}

func (h *Handler) verifyChain(w http.ResponseWriter, r *http.Request) {
	if !h.authorize(w, r, audit.PermissionChainVerify) {
		return
	}
	b, ok := scope.Current(r.Context())
	if !ok || b.Ref.Kind != "tenant" || b.Ref.ID != b.Ref.TenantID {
		writeErr(w, http.StatusForbidden, "ACCESS_DENIED", "Chain verification requires tenant scope.")
		return
	}
	rep, err := h.manager.VerifyChain(r.Context(), b.Ref.TenantID)
	if err != nil && !errors.Is(err, audit.ErrTampered) {
		writeErr(w, http.StatusInternalServerError, "INTERNAL_ERROR", "Chain verification failed.")
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_ = json.NewEncoder(w).Encode(rep)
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
