// Package http exposes authorized HTTP management endpoints for modules/mail
// under /mail/* guarded by AdminSecurityHeadersConfig, strict body limits,
// DisallowUnknownFields, and optional UOW wrapping.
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

	"github.com/pangolin-framework/pangolin/application/paging"
	mmail "github.com/pangolin-framework/pangolin/modules/mail"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	pmail "github.com/pangolin-framework/pangolin/platform/mail"
	"github.com/pangolin-framework/pangolin/security/policy"
	"github.com/pangolin-framework/pangolin/security/scope"
	transport "github.com/pangolin-framework/pangolin/transport/http"
)

const maxJSONBodyBytes = 64 << 10

// Options configures the mail management HTTP handler.
type Options struct {
	Service        *mmail.Service
	Authorizer     policy.Authorizer
	UOW            uow.UnitOfWorkManager
	BasePath       string
	MaxBodyBytes   int64
	ResolveContext func(*http.Request) (context.Context, error)
}

// NewHandler constructs an HTTP handler exposing /mail/* management routes.
func NewHandler(opts Options) (http.Handler, error) {
	if opts.Service == nil || opts.Authorizer == nil {
		return nil, mmail.ErrInvalid
	}
	base := strings.TrimRight(strings.TrimSpace(opts.BasePath), "/")
	if base == "" {
		base = "/mail"
	}
	maxBody := opts.MaxBodyBytes
	if maxBody <= 0 {
		maxBody = maxJSONBodyBytes
	}
	mux := http.NewServeMux()

	guard := func(write bool, fn func(*http.Request) (int, any, error)) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			ctx := r.Context()
			if opts.ResolveContext != nil {
				resolved, err := opts.ResolveContext(r)
				if err != nil {
					writeErr(w, http.StatusUnauthorized, "UNAUTHENTICATED", "Authentication failed.")
					return
				}
				ctx = resolved
			}
			if _, ok := scope.Current(ctx); !ok {
				writeErr(w, http.StatusForbidden, "ACCESS_DENIED", "Scope required.")
				return
			}
			var (
				status  int
				payload any
				err     error
			)
			exec := func(runCtx context.Context) error {
				status, payload, err = fn(r.WithContext(runCtx))
				return err
			}
			if opts.UOW != nil {
				mode := uow.ReadOnly
				tx := uow.TransactionAuto
				if write {
					mode = uow.ReadWrite
					tx = uow.Transactional
				}
				err = opts.UOW.Within(ctx, uow.Options{Mode: mode, Transaction: tx}, exec)
			} else {
				err = exec(ctx)
			}
			if err != nil {
				mapError(w, err)
				return
			}
			writeJSON(w, status, payload)
		}
	}

	decode := func(r *http.Request, dst any) error {
		defer r.Body.Close()
		raw, err := io.ReadAll(io.LimitReader(r.Body, maxBody+1))
		if err != nil {
			return mmail.ErrInvalid
		}
		if int64(len(raw)) > maxBody {
			return mmail.ErrPayloadTooLarge
		}
		if len(bytes.TrimSpace(raw)) == 0 {
			return mmail.ErrInvalid
		}
		dec := json.NewDecoder(bytes.NewReader(raw))
		dec.DisallowUnknownFields()
		if err := dec.Decode(dst); err != nil {
			return mmail.ErrInvalid
		}
		if err := dec.Decode(&struct{}{}); err != io.EOF {
			return mmail.ErrInvalid
		}
		return nil
	}

	mux.HandleFunc("GET "+base+"/settings", guard(false, func(r *http.Request) (int, any, error) {
		view, err := opts.Service.GetSettings(r.Context(), opts.Authorizer)
		return http.StatusOK, view, err
	}))
	mux.HandleFunc("PUT "+base+"/settings", guard(true, func(r *http.Request) (int, any, error) {
		var in mmail.UpdateSettingsInput
		if err := decode(r, &in); err != nil {
			return 0, nil, err
		}
		view, err := opts.Service.UpdateSettings(r.Context(), opts.Authorizer, in)
		return http.StatusOK, view, err
	}))
	mux.HandleFunc("POST "+base+"/test", guard(false, func(r *http.Request) (int, any, error) {
		var req mmail.TestSendRequest
		if err := decode(r, &req); err != nil {
			return 0, nil, err
		}
		rec, err := opts.Service.SendTest(r.Context(), opts.Authorizer, req)
		return http.StatusOK, rec, err
	}))
	mux.HandleFunc("GET "+base+"/deliveries", guard(false, func(r *http.Request) (int, any, error) {
		q := r.URL.Query()
		req := mmail.ListDeliveriesRequest{
			Status: mmail.DeliveryStatus(strings.TrimSpace(q.Get("status"))),
			Page: paging.PageRequest{
				Cursor: q.Get("cursor"),
			},
		}
		if rawLimit := q.Get("limit"); rawLimit != "" {
			n, err := strconv.Atoi(rawLimit)
			if err != nil {
				return 0, nil, mmail.ErrInvalid
			}
			req.Page.Limit = n
		}
		if rawOffset := q.Get("offset"); rawOffset != "" {
			n, err := strconv.Atoi(rawOffset)
			if err != nil {
				return 0, nil, mmail.ErrInvalid
			}
			req.Page.Offset = n
		}
		page, err := opts.Service.ListDeliveries(r.Context(), opts.Authorizer, req)
		return http.StatusOK, page, err
	}))
	mux.HandleFunc("GET "+base+"/deliveries/{id}", guard(false, func(r *http.Request) (int, any, error) {
		rec, err := opts.Service.GetDelivery(r.Context(), opts.Authorizer, r.PathValue("id"))
		return http.StatusOK, rec, err
	}))

	return transport.SecurityHeaders(transport.AdminSecurityHeadersConfig())(mux), nil
}

func mapError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, scope.ErrDenied):
		writeErr(w, http.StatusForbidden, "ACCESS_DENIED", "Forbidden.")
	case errors.Is(err, mmail.ErrNotFound):
		writeErr(w, http.StatusNotFound, "MAIL_DELIVERY_NOT_FOUND", "Delivery record not found.")
	case errors.Is(err, mmail.ErrConflict):
		writeErr(w, http.StatusConflict, "MAIL_DELIVERY_CONFLICT", "Delivery version conflict.")
	case errors.Is(err, mmail.ErrPayloadTooLarge), errors.Is(err, pmail.ErrTooLarge):
		writeErr(w, http.StatusRequestEntityTooLarge, "PAYLOAD_TOO_LARGE", "Payload or attachment exceeds limit.")
	case errors.Is(err, pmail.ErrTransportUnavailable):
		writeErr(w, http.StatusServiceUnavailable, "MAIL_TRANSPORT_UNAVAILABLE", "SMTP transport is not configured.")
	case errors.Is(err, pmail.ErrHeaderInjection), errors.Is(err, pmail.ErrInvalid), errors.Is(err, mmail.ErrInvalid), errors.Is(err, paging.ErrInvalid):
		writeErr(w, http.StatusBadRequest, "INVALID_REQUEST", "Invalid mail request.")
	case errors.Is(err, pmail.ErrSendFailed):
		writeErr(w, http.StatusBadGateway, "MAIL_SEND_FAILED", "SMTP delivery failed.")
	default:
		writeErr(w, http.StatusInternalServerError, "INTERNAL_ERROR", "Internal mail error.")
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
		"status": status,
		"code":   code,
		"detail": detail,
	})
}
