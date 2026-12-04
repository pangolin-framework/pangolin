// Package http exposes bounded HTTP management endpoints for inspecting
// setting resolution chains, updating or resetting scoped settings, and
// triggering cross-node reload. Encrypted settings are always redacted on read.
package http

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"

	"github.com/pangolin-framework/pangolin/platform/settings"
	"github.com/pangolin-framework/pangolin/security/policy"
	"github.com/pangolin-framework/pangolin/security/scope"
	transport "github.com/pangolin-framework/pangolin/transport/http"
)

// Options configures the settings management HTTP handler.
type Options struct {
	Service        *settings.Service
	Authorizer     policy.Authorizer
	MaxBodyBytes   int64
	ResolveContext func(*http.Request) (context.Context, error)
}

type updateRequest struct {
	Layer settings.LayerName `json:"layer,omitempty"`
	Value json.RawMessage    `json:"value"`
}

type reloadRequest struct {
	Keys []string `json:"keys,omitempty"`
}

// NewHandler builds the settings management HTTP handler wrapped with
// transport/http.AdminSecurityHeadersConfig() (Cache-Control: no-store).
func NewHandler(opts Options) (http.Handler, error) {
	if opts.Service == nil || opts.Authorizer == nil {
		return nil, settings.ErrInvalid
	}
	maxBody := opts.MaxBodyBytes
	if maxBody <= 0 {
		maxBody = 64 << 10
	}

	mux := http.NewServeMux()
	wrap := func(fn func(http.ResponseWriter, *http.Request)) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			if opts.ResolveContext != nil {
				ctx, err := opts.ResolveContext(r)
				if err != nil {
					writeError(w, err)
					return
				}
				r = r.WithContext(ctx)
			}
			if _, ok := scope.Current(r.Context()); !ok {
				writeError(w, scope.ErrDenied)
				return
			}
			fn(w, r)
		}
	}

	decode := func(r *http.Request, dst any, allowEmpty bool) error {
		defer r.Body.Close()
		raw, err := io.ReadAll(io.LimitReader(r.Body, maxBody+1))
		if err != nil {
			return settings.ErrInvalid
		}
		if int64(len(raw)) > maxBody {
			return settings.ErrInvalid
		}
		if len(bytes.TrimSpace(raw)) == 0 {
			if allowEmpty {
				return nil
			}
			return settings.ErrInvalid
		}
		dec := json.NewDecoder(bytes.NewReader(raw))
		dec.DisallowUnknownFields()
		if err := dec.Decode(dst); err != nil {
			return settings.ErrInvalid
		}
		if err := dec.Decode(&struct{}{}); err != io.EOF {
			return settings.ErrInvalid
		}
		return nil
	}

	mux.HandleFunc("GET /settings", wrap(func(w http.ResponseWriter, r *http.Request) {
		if err := policy.Require(r.Context(), opts.Authorizer, settings.PermissionRead, nil); err != nil {
			writeError(w, err)
			return
		}
		list, err := opts.Service.ListInspections(r.Context())
		if err != nil {
			writeError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"settings": list})
	}))

	mux.HandleFunc("GET /settings/{key}", wrap(func(w http.ResponseWriter, r *http.Request) {
		if err := policy.Require(r.Context(), opts.Authorizer, settings.PermissionRead, nil); err != nil {
			writeError(w, err)
			return
		}
		ins, err := opts.Service.Inspect(r.Context(), r.PathValue("key"))
		if err != nil {
			writeError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, ins)
	}))

	mux.HandleFunc("PUT /settings/{key}", wrap(func(w http.ResponseWriter, r *http.Request) {
		var req updateRequest
		if err := decode(r, &req, false); err != nil {
			writeError(w, err)
			return
		}
		layer := req.Layer
		if layer == "" {
			layer = settings.LayerName(strings.TrimSpace(r.URL.Query().Get("layer")))
		}
		version, err := opts.Service.UpdateLayer(r.Context(), opts.Authorizer, layer, r.PathValue("key"), req.Value)
		if err != nil {
			writeError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"version": version})
	}))

	mux.HandleFunc("DELETE /settings/{key}", wrap(func(w http.ResponseWriter, r *http.Request) {
		layer := settings.LayerName(strings.TrimSpace(r.URL.Query().Get("layer")))
		version, err := opts.Service.DeleteLayer(r.Context(), opts.Authorizer, layer, r.PathValue("key"))
		if err != nil {
			writeError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"version": version})
	}))

	mux.HandleFunc("POST /settings/reload", wrap(func(w http.ResponseWriter, r *http.Request) {
		if err := policy.Require(r.Context(), opts.Authorizer, settings.PermissionWrite, nil); err != nil {
			writeError(w, err)
			return
		}
		var req reloadRequest
		if err := decode(r, &req, true); err != nil {
			writeError(w, err)
			return
		}
		if err := opts.Service.Reload(r.Context(), req.Keys...); err != nil {
			writeError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"status": "reloaded"})
	}))

	return transport.SecurityHeaders(transport.AdminSecurityHeadersConfig())(mux), nil
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func writeError(w http.ResponseWriter, err error) {
	status := http.StatusInternalServerError
	code := "INTERNAL_ERROR"
	switch {
	case errors.Is(err, scope.ErrDenied):
		status = http.StatusForbidden
		code = scope.ErrDenied.Error()
	case errors.Is(err, settings.ErrLocked):
		status = http.StatusLocked
		code = settings.ErrLocked.Error()
	case errors.Is(err, settings.ErrDeleteProtected):
		status = http.StatusConflict
		code = settings.ErrDeleteProtected.Error()
	case errors.Is(err, settings.ErrEncryptorRequired):
		status = http.StatusServiceUnavailable
		code = settings.ErrEncryptorRequired.Error()
	case errors.Is(err, settings.ErrInvalid):
		status = http.StatusBadRequest
		code = settings.ErrInvalid.Error()
	}
	writeJSON(w, status, map[string]string{"code": code})
}
