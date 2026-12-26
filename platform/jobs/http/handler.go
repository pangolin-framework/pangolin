// Package http exposes authorized HTTP control-plane endpoints for durable
// background jobs (stats, dead-letter batch replay, cancel) and optional Cron
// schedule controls (list, pause, resume, manual trigger).
package http

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/platform/jobs"
	jobsdb "github.com/pangolin-framework/pangolin/platform/jobs/database"
	"github.com/pangolin-framework/pangolin/security/policy"
	"github.com/pangolin-framework/pangolin/security/scope"
	transport "github.com/pangolin-framework/pangolin/transport/http"
)

const (
	PermissionRead             = "jobs.read"
	PermissionReplay           = "jobs.replay"
	PermissionCancel           = "jobs.cancel"
	PermissionCronRead         = "jobs.cron.read"
	PermissionCronManage       = "jobs.cron.manage"
	PermissionCronReadGlobal   = "jobs.cron.read.global"
	PermissionCronManageGlobal = "jobs.cron.manage.global"

	maxJSONBodyBytes = 64 << 10
	maxReplayBatch   = 200
)

// Handler serves jobs and Cron operational control-plane HTTP routes.
type Handler struct {
	store      *jobsdb.Store
	cron       *jobsdb.CronStore
	uow        uow.UnitOfWorkManager
	authorizer policy.Authorizer
	isHost     func(context.Context) bool
	clock      clock.Clock
	mux        *http.ServeMux
	handler    http.Handler
}

// HandlerOption customizes jobs HTTP control-plane behavior.
type HandlerOption func(*Handler)

// WithHostChecker enables ?scope=global Cron operations for verified Host callers
// holding jobs.cron.read.global / jobs.cron.manage.global.
func WithHostChecker(fn func(context.Context) bool) HandlerOption {
	return func(h *Handler) { h.isHost = fn }
}

// NewHandler creates a jobs HTTP control-plane handler wrapped with admin
// security headers. cron is optional; when nil, /jobs/cron* routes return 501.
// clk is optional and defaults to clock.Effective(nil).
func NewHandler(store *jobsdb.Store, cron *jobsdb.CronStore, mgr uow.UnitOfWorkManager, auth policy.Authorizer, clk clock.Clock, opts ...HandlerOption) (*Handler, error) {
	if store == nil || mgr == nil || auth == nil {
		return nil, jobs.ErrInvalid
	}
	h := &Handler{
		store:      store,
		cron:       cron,
		uow:        mgr,
		authorizer: auth,
		clock:      clock.Effective(clk),
		mux:        http.NewServeMux(),
	}
	for _, opt := range opts {
		if opt != nil {
			opt(h)
		}
	}
	h.mux.HandleFunc("GET /jobs/stats", h.stats)
	h.mux.HandleFunc("POST /jobs/dead/replay", h.replayDead)
	h.mux.HandleFunc("POST /jobs/{id}/cancel", h.cancel)
	h.mux.HandleFunc("GET /jobs/cron", h.listCron)
	h.mux.HandleFunc("POST /jobs/cron/{name}/pause", h.pauseCron)
	h.mux.HandleFunc("POST /jobs/cron/{name}/resume", h.resumeCron)
	h.mux.HandleFunc("POST /jobs/cron/{name}/trigger", h.triggerCron)
	h.handler = transport.SecurityHeaders(transport.AdminSecurityHeadersConfig())(h.mux)
	return h, nil
}

func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) { h.handler.ServeHTTP(w, r) }

func (h *Handler) now() time.Time { return clock.Effective(h.clock).Now().UTC() }

func (h *Handler) auth(w http.ResponseWriter, r *http.Request, perm string) bool {
	if err := policy.Require(r.Context(), h.authorizer, perm, nil); err != nil {
		writeErr(w, http.StatusForbidden, "ACCESS_DENIED", "Forbidden.")
		return false
	}
	return true
}

func decodeJSON(w http.ResponseWriter, r *http.Request, dst any, allowEmpty bool) bool {
	if r.Body == nil {
		if allowEmpty {
			return true
		}
		writeErr(w, http.StatusBadRequest, "INVALID_REQUEST", "Invalid JSON.")
		return false
	}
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

func (h *Handler) stats(w http.ResponseWriter, r *http.Request) {
	if !h.auth(w, r, PermissionRead) {
		return
	}
	st, err := h.store.Stats(r.Context())
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "INTERNAL_ERROR", "Failed to load job stats.")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"pending":    st.Pending,
		"processing": st.Processing,
		"dead":       st.Dead,
		"oldest_age": st.Oldest,
	})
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

func resolveTrace(r *http.Request, provided, fallback string) string {
	if t := strings.TrimSpace(provided); t != "" {
		return t
	}
	if t := strings.TrimSpace(r.Header.Get("X-Trace-Id")); t != "" {
		return t
	}
	return fallback
}

func (h *Handler) replayDead(w http.ResponseWriter, r *http.Request) {
	if !h.auth(w, r, PermissionReplay) {
		return
	}
	var body struct {
		IDs   []string `json:"ids"`
		Trace string   `json:"trace"`
	}
	if !decodeJSON(w, r, &body, false) {
		return
	}
	if len(body.IDs) == 0 || len(body.IDs) > maxReplayBatch {
		writeErr(w, http.StatusBadRequest, "INVALID_REQUEST", "ids must contain 1 to 200 IDs.")
		return
	}
	trace := resolveTrace(r, body.Trace, "http.jobs.replay")
	if !validTrace(trace) {
		writeErr(w, http.StatusBadRequest, "INVALID_REQUEST", "Invalid trace identifier.")
		return
	}
	var replayed int64
	err := h.uow.Within(r.Context(), uow.Options{Mode: uow.ReadWrite}, func(ctx context.Context) error {
		var rErr error
		replayed, rErr = h.store.ReplayDeadBatch(ctx, body.IDs, trace)
		return rErr
	})
	if err != nil {
		writeJobErr(w, err, "Failed to replay dead jobs.")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"replayed": replayed})
}

func (h *Handler) cancel(w http.ResponseWriter, r *http.Request) {
	if !h.auth(w, r, PermissionCancel) {
		return
	}
	id := strings.TrimSpace(r.PathValue("id"))
	if id == "" {
		writeErr(w, http.StatusBadRequest, "JOB_INVALID", "Invalid job id.")
		return
	}
	var body struct {
		Trace string `json:"trace"`
	}
	if !decodeJSON(w, r, &body, true) {
		return
	}
	trace := resolveTrace(r, body.Trace, "http.jobs.cancel")
	if !validTrace(trace) {
		writeErr(w, http.StatusBadRequest, "INVALID_REQUEST", "Invalid trace identifier.")
		return
	}
	err := h.uow.Within(r.Context(), uow.Options{Mode: uow.ReadWrite}, func(ctx context.Context) error {
		return h.store.Cancel(ctx, id, trace)
	})
	if err != nil {
		writeJobErr(w, err, "Failed to cancel job.")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *Handler) requireCron(w http.ResponseWriter) bool {
	if h.cron == nil {
		writeErr(w, http.StatusNotImplemented, "NOT_IMPLEMENTED", "Cron control store is not configured.")
		return false
	}
	return true
}

func actorID(ctx context.Context) string {
	b, ok := scope.Current(ctx)
	if !ok {
		return ""
	}
	return b.Principal.ID
}

func (h *Handler) resolveCronScope(w http.ResponseWriter, r *http.Request, ownerPerm, globalPerm string) (owner scope.ScopeRef, global bool, ok bool) {
	switch strings.TrimSpace(r.URL.Query().Get("scope")) {
	case "", "owner":
		if !h.auth(w, r, ownerPerm) {
			return scope.ScopeRef{}, false, false
		}
		b, bound := scope.Current(r.Context())
		if !bound {
			writeErr(w, http.StatusForbidden, "ACCESS_DENIED", "Forbidden.")
			return scope.ScopeRef{}, false, false
		}
		return b.Ref, false, true
	case "global":
		if h.isHost == nil || !h.isHost(r.Context()) {
			writeErr(w, http.StatusForbidden, "ACCESS_DENIED", "Forbidden.")
			return scope.ScopeRef{}, false, false
		}
		if !h.auth(w, r, globalPerm) {
			return scope.ScopeRef{}, false, false
		}
		return scope.ScopeRef{}, true, true
	default:
		writeErr(w, http.StatusBadRequest, "INVALID_FILTER", "scope must be owner or global.")
		return scope.ScopeRef{}, false, false
	}
}

func (h *Handler) listCron(w http.ResponseWriter, r *http.Request) {
	owner, global, ok := h.resolveCronScope(w, r, PermissionCronRead, PermissionCronReadGlobal)
	if !ok || !h.requireCron(w) {
		return
	}
	var (
		controls []jobsdb.CronControl
		err      error
	)
	if global {
		controls, err = h.cron.ListCronControls(r.Context())
	} else {
		controls, err = h.cron.ListOwnerCronControls(r.Context(), owner)
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "INTERNAL_ERROR", "Failed to list cron controls.")
		return
	}
	if controls == nil {
		controls = []jobsdb.CronControl{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"controls": controls})
}

func (h *Handler) pauseCron(w http.ResponseWriter, r *http.Request) {
	h.setCronPaused(w, r, true)
}

func (h *Handler) resumeCron(w http.ResponseWriter, r *http.Request) {
	h.setCronPaused(w, r, false)
}

func (h *Handler) setCronPaused(w http.ResponseWriter, r *http.Request, paused bool) {
	owner, global, ok := h.resolveCronScope(w, r, PermissionCronManage, PermissionCronManageGlobal)
	if !ok || !h.requireCron(w) {
		return
	}
	name := strings.TrimSpace(r.PathValue("name"))
	if name == "" {
		writeErr(w, http.StatusBadRequest, "JOB_INVALID", "Invalid schedule name.")
		return
	}
	var err error
	if global {
		err = h.cron.SetPaused(r.Context(), name, paused, actorID(r.Context()), h.now())
	} else {
		err = h.cron.SetOwnerPaused(r.Context(), name, owner, paused, actorID(r.Context()), h.now())
	}
	if err != nil {
		writeJobErr(w, err, "Failed to update cron control.")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *Handler) triggerCron(w http.ResponseWriter, r *http.Request) {
	owner, global, ok := h.resolveCronScope(w, r, PermissionCronManage, PermissionCronManageGlobal)
	if !ok || !h.requireCron(w) {
		return
	}
	name := strings.TrimSpace(r.PathValue("name"))
	if name == "" {
		writeErr(w, http.StatusBadRequest, "JOB_INVALID", "Invalid schedule name.")
		return
	}
	var err error
	if global {
		err = h.cron.TriggerNow(r.Context(), name, actorID(r.Context()), h.now())
	} else {
		err = h.cron.TriggerOwnerNow(r.Context(), name, owner, actorID(r.Context()), h.now())
	}
	if err != nil {
		writeJobErr(w, err, "Failed to trigger cron schedule.")
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]any{
		"schedule_name": name,
		"status":        "triggered",
	})
}

func writeJobErr(w http.ResponseWriter, err error, fallback string) {
	switch {
	case errors.Is(err, scope.ErrDenied):
		writeErr(w, http.StatusForbidden, "ACCESS_DENIED", "Forbidden.")
	case errors.Is(err, jobs.ErrInvalid):
		writeErr(w, http.StatusBadRequest, "JOB_INVALID", "Invalid job request.")
	default:
		writeErr(w, http.StatusInternalServerError, "INTERNAL_ERROR", fallback)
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
