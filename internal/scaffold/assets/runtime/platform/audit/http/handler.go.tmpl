// Package http exposes authorized HTTP endpoints for querying, exporting
// (JSONL/CSV), and hash-chain verifying audit logs with configurable cursor
// headers, multi-action query params, attribute filter parsers, and record
// projectors.
package http

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/pangolin-framework/pangolin/platform/audit"
	"github.com/pangolin-framework/pangolin/security/policy"
	"github.com/pangolin-framework/pangolin/security/scope"
)

// DefaultNextCursorHeader is the response header populated with the next seq
// keyset cursor whenever additional pages exist.
const DefaultNextCursorHeader = "X-Audit-Next-Cursor"

// FilterParser maps custom HTTP query parameters into audit.QueryFilter
// (typically into f.Attributes for declared indexed ExtraProperties).
type FilterParser func(r *http.Request, f *audit.QueryFilter) error

// RecordProjector optionally projects each StoredRecord into a custom API view
// object for JSON query responses and JSONL exports.
type RecordProjector func(audit.StoredRecord) any

// HandlerOption customizes an audit HTTP Handler without altering core routes.
type HandlerOption func(*Handler)

// WithNextCursorHeader overrides the response header used to advertise the next
// seq keyset cursor (e.g. "X-Qalum-Next-Cursor"). Passing "" disables the header.
func WithNextCursorHeader(name string) HandlerOption {
	return func(h *Handler) { h.nextCursorHeader = strings.TrimSpace(name) }
}

// WithActionQueryParam configures which query parameter names are parsed as
// action filters (supporting both repeated params and comma-separated lists).
func WithActionQueryParam(names ...string) HandlerOption {
	return func(h *Handler) {
		var cleaned []string
		for _, n := range names {
			if tn := strings.TrimSpace(n); tn != "" {
				cleaned = append(cleaned, tn)
			}
		}
		if len(cleaned) > 0 {
			h.actionParams = cleaned
		}
	}
}

// WithFilterParser appends a validated custom query-parameter parser.
func WithFilterParser(fn FilterParser) HandlerOption {
	return func(h *Handler) {
		if fn != nil {
			h.filterParsers = append(h.filterParsers, fn)
		}
	}
}

// WithRecordProjector configures an optional projection applied to each record
// in JSON query responses and JSONL exports.
func WithRecordProjector(fn RecordProjector) HandlerOption {
	return func(h *Handler) { h.recordProjector = fn }
}

// Handler serves authorized audit query, export, and chain verification routes.
type Handler struct {
	manager          *audit.Manager
	authorizer       policy.Authorizer
	mux              *http.ServeMux
	nextCursorHeader string
	actionParams     []string
	filterParsers    []FilterParser
	recordProjector  RecordProjector
}

func NewHandler(mgr *audit.Manager, auth policy.Authorizer, opts ...HandlerOption) (*Handler, error) {
	if mgr == nil || auth == nil {
		return nil, audit.ErrInvalid
	}
	h := &Handler{
		manager:          mgr,
		authorizer:       auth,
		mux:              http.NewServeMux(),
		nextCursorHeader: DefaultNextCursorHeader,
		actionParams:     []string{"action", "actions"},
	}
	for _, opt := range opts {
		if opt != nil {
			opt(h)
		}
	}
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

func (h *Handler) parseFilter(r *http.Request) (audit.QueryFilter, error) {
	q, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil || len(q["limit"]) > 1 || len(q["offset"]) > 1 || len(q["cursor"]) > 1 {
		return audit.QueryFilter{}, fmt.Errorf("invalid query or duplicate paging parameter")
	}
	f := audit.QueryFilter{
		Resource:    q.Get("resource"),
		Result:      q.Get("result"),
		PrincipalID: q.Get("principal_id"),
		Cursor:      strings.TrimSpace(q.Get("cursor")),
	}
	for _, param := range h.actionParams {
		for _, raw := range q[param] {
			for _, part := range strings.Split(raw, ",") {
				if tp := strings.TrimSpace(part); tp != "" {
					f.Actions = append(f.Actions, tp)
				}
			}
		}
	}
	if len(f.Actions) == 1 {
		f.Action = f.Actions[0]
		f.Actions = nil
	}
	if raw := strings.TrimSpace(q.Get("order")); raw != "" {
		switch audit.SortOrder(strings.ToLower(raw)) {
		case audit.OrderAsc:
			f.Order = audit.OrderAsc
		case audit.OrderDesc:
			f.Order = audit.OrderDesc
		default:
			return audit.QueryFilter{}, fmt.Errorf("order must be asc or desc")
		}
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
	if f.Cursor != "" && f.Offset > 0 {
		return audit.QueryFilter{}, fmt.Errorf("cursor and offset cannot be combined")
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
	for _, parse := range h.filterParsers {
		if err := parse(r, &f); err != nil {
			return audit.QueryFilter{}, err
		}
	}
	return f, nil
}

func (h *Handler) queryRecords(w http.ResponseWriter, r *http.Request) {
	if !h.authorize(w, r, audit.PermissionRecordsRead) {
		return
	}
	filter, err := h.parseFilter(r)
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
		if errors.Is(err, audit.ErrInvalid) {
			writeErr(w, http.StatusBadRequest, "INVALID_FILTER", "Invalid audit filter.")
			return
		}
		writeErr(w, http.StatusInternalServerError, "INTERNAL_ERROR", "Audit query failed.")
		return
	}
	if page.NextCursor != "" && h.nextCursorHeader != "" {
		w.Header().Set(h.nextCursorHeader, page.NextCursor)
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	if h.recordProjector != nil {
		projected := make([]any, len(page.Records))
		for i, rec := range page.Records {
			projected[i] = h.recordProjector(rec)
		}
		_ = json.NewEncoder(w).Encode(struct {
			Records    []any  `json:"records"`
			Total      int64  `json:"total"`
			Limit      int    `json:"limit"`
			Offset     int    `json:"offset"`
			NextCursor string `json:"next_cursor,omitempty"`
		}{
			Records:    projected,
			Total:      page.Total,
			Limit:      page.Limit,
			Offset:     page.Offset,
			NextCursor: page.NextCursor,
		})
		return
	}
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
	filter, err := h.parseFilter(r)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "INVALID_FILTER", err.Error())
		return
	}
	var (
		buf        bytes.Buffer
		nextCursor string
	)
	if format == "jsonl" && h.recordProjector != nil {
		if filter.Limit <= 0 {
			filter.Limit = 500
		}
		page, err := h.manager.Query(r.Context(), filter)
		if err != nil {
			if errors.Is(err, scope.ErrDenied) {
				writeErr(w, http.StatusForbidden, "ACCESS_DENIED", "Forbidden.")
				return
			}
			if errors.Is(err, audit.ErrInvalid) {
				writeErr(w, http.StatusBadRequest, "INVALID_FILTER", "Invalid audit filter.")
				return
			}
			writeErr(w, http.StatusInternalServerError, "INTERNAL_ERROR", "Audit export failed.")
			return
		}
		enc := json.NewEncoder(&buf)
		for _, rec := range page.Records {
			if err := enc.Encode(h.recordProjector(rec)); err != nil {
				writeErr(w, http.StatusInternalServerError, "INTERNAL_ERROR", "Audit export failed.")
				return
			}
		}
		nextCursor = page.NextCursor
	} else {
		_, nextCursor, err = h.manager.ExportWithCursor(r.Context(), filter, format, &buf)
		if err != nil {
			if errors.Is(err, scope.ErrDenied) {
				writeErr(w, http.StatusForbidden, "ACCESS_DENIED", "Forbidden.")
				return
			}
			if errors.Is(err, audit.ErrInvalid) {
				writeErr(w, http.StatusBadRequest, "INVALID_FILTER", "Invalid audit filter.")
				return
			}
			writeErr(w, http.StatusInternalServerError, "INTERNAL_ERROR", "Audit export failed.")
			return
		}
	}
	if nextCursor != "" && h.nextCursorHeader != "" {
		w.Header().Set(h.nextCursorHeader, nextCursor)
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
