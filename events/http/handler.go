// Package http exposes authorized HTTP control-plane endpoints for inspecting
// outbox/inbox queue statistics, listing dead-letter entries, and replaying
// bounded batches inside a writable Unit of Work with mandatory audit logging.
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

	eventsdb "github.com/pangolin-framework/pangolin/events/database"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/security/policy"
	"github.com/pangolin-framework/pangolin/security/scope"
	transport "github.com/pangolin-framework/pangolin/transport/http"
)

const (
	maxJSONBodyBytes = 64 << 10
	maxReplayBatch   = 200
)

// Handler serves outbox/inbox operational control-plane HTTP routes.
type Handler struct {
	store      *eventsdb.Store
	uow        uow.UnitOfWorkManager
	authorizer policy.Authorizer
	isHost     func(context.Context) bool
	mux        *http.ServeMux
	handler    http.Handler
}

// HandlerOption customizes events HTTP control-plane behavior.
type HandlerOption func(*Handler)

// WithHostChecker enables ?scope=global observability for verified Host callers
// holding events.queue.read.global.
func WithHostChecker(fn func(context.Context) bool) HandlerOption {
	return func(h *Handler) { h.isHost = fn }
}

// NewHandler creates an events HTTP control-plane handler wrapped with admin security headers.
func NewHandler(store *eventsdb.Store, mgr uow.UnitOfWorkManager, auth policy.Authorizer, opts ...HandlerOption) (*Handler, error) {
	if store == nil || mgr == nil || auth == nil {
		return nil, scope.ErrInvalid
	}
	h := &Handler{
		store:      store,
		uow:        mgr,
		authorizer: auth,
		mux:        http.NewServeMux(),
	}
	for _, opt := range opts {
		if opt != nil {
			opt(h)
		}
	}
	h.mux.HandleFunc("GET /events/queues/{queue}/stats", h.stats)
	h.mux.HandleFunc("GET /events/queues/{queue}/dead", h.listDead)
	h.mux.HandleFunc("POST /events/queues/{queue}/dead/replay", h.replayDead)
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

func validQueue(queue string) bool {
	return queue == "outbox" || queue == "inbox"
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

func (h *Handler) resolveReadScope(w http.ResponseWriter, r *http.Request) (global bool, ok bool) {
	switch strings.TrimSpace(r.URL.Query().Get("scope")) {
	case "", "owner":
		if !h.auth(w, r, eventsdb.PermissionQueueRead) {
			return false, false
		}
		return false, true
	case "global":
		if h.isHost == nil || !h.isHost(r.Context()) {
			writeErr(w, http.StatusForbidden, "ACCESS_DENIED", "Forbidden.")
			return false, false
		}
		if !h.auth(w, r, eventsdb.PermissionQueueReadGlobal) {
			return false, false
		}
		return true, true
	default:
		writeErr(w, http.StatusBadRequest, "INVALID_FILTER", "scope must be owner or global.")
		return false, false
	}
}

func (h *Handler) stats(w http.ResponseWriter, r *http.Request) {
	global, ok := h.resolveReadScope(w, r)
	if !ok {
		return
	}
	queue := r.PathValue("queue")
	if !validQueue(queue) {
		writeErr(w, http.StatusBadRequest, "INVALID_QUEUE", "queue must be outbox or inbox.")
		return
	}
	var (
		st  eventsdb.QueueStats
		err error
	)
	if global {
		st, err = h.store.AdminStatsGlobal(r.Context(), queue)
	} else {
		st, err = h.store.AdminStats(r.Context(), queue)
	}
	if err != nil {
		if errors.Is(err, scope.ErrDenied) {
			writeErr(w, http.StatusForbidden, "ACCESS_DENIED", "Forbidden.")
			return
		}
		writeErr(w, http.StatusInternalServerError, "INTERNAL_ERROR", "Failed to load queue stats.")
		return
	}
	writeJSON(w, http.StatusOK, st)
}

func (h *Handler) listDead(w http.ResponseWriter, r *http.Request) {
	global, ok := h.resolveReadScope(w, r)
	if !ok {
		return
	}
	queue := r.PathValue("queue")
	if !validQueue(queue) {
		writeErr(w, http.StatusBadRequest, "INVALID_QUEUE", "queue must be outbox or inbox.")
		return
	}
	q := r.URL.Query()
	limit := 50
	if raw := q.Get("limit"); raw != "" {
		v, err := strconv.Atoi(raw)
		if err != nil || v <= 0 || v > maxReplayBatch {
			writeErr(w, http.StatusBadRequest, "INVALID_FILTER", "limit must be between 1 and 200.")
			return
		}
		limit = v
	}
	offset := 0
	if raw := q.Get("offset"); raw != "" {
		v, err := strconv.Atoi(raw)
		if err != nil || v < 0 {
			writeErr(w, http.StatusBadRequest, "INVALID_FILTER", "offset must be non-negative.")
			return
		}
		offset = v
	}
	var (
		entries []eventsdb.DeadEntry
		err     error
	)
	if global {
		entries, err = h.store.ListDeadGlobal(r.Context(), queue, limit, offset)
	} else {
		entries, err = h.store.ListDead(r.Context(), queue, limit, offset)
	}
	if err != nil {
		if errors.Is(err, scope.ErrDenied) {
			writeErr(w, http.StatusForbidden, "ACCESS_DENIED", "Forbidden.")
			return
		}
		writeErr(w, http.StatusInternalServerError, "INTERNAL_ERROR", "Failed to list dead-letter entries.")
		return
	}
	if entries == nil {
		entries = []eventsdb.DeadEntry{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"entries": entries})
}

func validTrace(s string) bool {
	if len(s) == 0 || len(s) > 160 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '_' || c == '.' || c == ':' || c == '-') {
			return false
		}
	}
	return true
}

func (h *Handler) replayDead(w http.ResponseWriter, r *http.Request) {
	if !h.auth(w, r, eventsdb.PermissionQueueReplay) {
		return
	}
	queue := r.PathValue("queue")
	if !validQueue(queue) {
		writeErr(w, http.StatusBadRequest, "INVALID_QUEUE", "queue must be outbox or inbox.")
		return
	}
	var body struct {
		EventIDs []string `json:"event_ids"`
		Trace    string   `json:"trace"`
	}
	if !decodeJSON(w, r, &body) {
		return
	}
	if len(body.EventIDs) == 0 || len(body.EventIDs) > maxReplayBatch {
		writeErr(w, http.StatusBadRequest, "INVALID_REQUEST", "event_ids must contain 1 to 200 IDs.")
		return
	}
	trace := strings.TrimSpace(body.Trace)
	if trace == "" {
		trace = strings.TrimSpace(r.Header.Get("X-Trace-Id"))
	}
	if trace == "" {
		trace = "http.events.replay"
	}
	if !validTrace(trace) {
		writeErr(w, http.StatusBadRequest, "INVALID_REQUEST", "Invalid trace identifier.")
		return
	}
	var replayed int64
	err := h.uow.Within(r.Context(), uow.Options{Mode: uow.ReadWrite}, func(ctx context.Context) error {
		var rErr error
		replayed, rErr = h.store.ReplayDeadBatch(ctx, h.authorizer, queue, body.EventIDs, trace)
		return rErr
	})
	if err != nil {
		switch {
		case errors.Is(err, scope.ErrDenied):
			writeErr(w, http.StatusForbidden, "ACCESS_DENIED", "Forbidden.")
		case errors.Is(err, scope.ErrInvalid):
			writeErr(w, http.StatusBadRequest, "INVALID_REQUEST", "Invalid replay request.")
		default:
			writeErr(w, http.StatusInternalServerError, "INTERNAL_ERROR", "Failed to replay dead-letter entries.")
		}
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"replayed": replayed})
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
