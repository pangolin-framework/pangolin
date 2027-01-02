// Package http exposes authorized HTTP management endpoints for
// modules/mailtemplate under /mail-templates/* guarded by
// AdminSecurityHeadersConfig, strict body limits, DisallowUnknownFields, and
// optional UOW wrapping.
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
	mmt "github.com/pangolin-framework/pangolin/modules/mailtemplate"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	pmail "github.com/pangolin-framework/pangolin/platform/mail"
	pmt "github.com/pangolin-framework/pangolin/platform/mailtemplate"
	"github.com/pangolin-framework/pangolin/security/policy"
	"github.com/pangolin-framework/pangolin/security/scope"
	transport "github.com/pangolin-framework/pangolin/transport/http"
)

const maxJSONBodyBytes = 1 << 20 // 1 MiB for template drafts

// Options configures the mailtemplate management HTTP handler.
type Options struct {
	Service        *mmt.Service
	Authorizer     policy.Authorizer
	UOW            uow.UnitOfWorkManager
	BasePath       string
	MaxBodyBytes   int64
	ResolveContext func(*http.Request) (context.Context, error)
}

// NewHandler constructs an HTTP handler exposing /mail-templates/* management routes.
func NewHandler(opts Options) (http.Handler, error) {
	if opts.Service == nil || opts.Authorizer == nil {
		return nil, mmt.ErrInvalid
	}
	base := strings.TrimRight(strings.TrimSpace(opts.BasePath), "/")
	if base == "" {
		base = "/mail-templates"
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
			if status == http.StatusNoContent {
				w.WriteHeader(status)
				return
			}
			writeJSON(w, status, payload)
		}
	}

	decode := func(r *http.Request, dst any) error {
		defer r.Body.Close()
		raw, err := io.ReadAll(io.LimitReader(r.Body, maxBody+1))
		if err != nil {
			return mmt.ErrInvalid
		}
		if int64(len(raw)) > maxBody {
			return pmt.ErrTemplateTooLarge
		}
		if len(bytes.TrimSpace(raw)) == 0 {
			return mmt.ErrInvalid
		}
		dec := json.NewDecoder(bytes.NewReader(raw))
		dec.DisallowUnknownFields()
		if err := dec.Decode(dst); err != nil {
			return mmt.ErrInvalid
		}
		if err := dec.Decode(&struct{}{}); err != io.EOF {
			return mmt.ErrInvalid
		}
		return nil
	}

	mux.HandleFunc("GET "+base, guard(false, func(r *http.Request) (int, any, error) {
		q := r.URL.Query()
		req := mmt.ListDefinitionsRequest{
			Search: q.Get("search"),
			Page:   paging.PageRequest{Cursor: q.Get("cursor")},
		}
		if raw := q.Get("has_override"); raw != "" {
			b, err := strconv.ParseBool(raw)
			if err != nil {
				return 0, nil, mmt.ErrInvalid
			}
			req.HasOverride = &b
		}
		if raw := q.Get("limit"); raw != "" {
			n, err := strconv.Atoi(raw)
			if err != nil {
				return 0, nil, mmt.ErrInvalid
			}
			req.Page.Limit = n
		}
		if raw := q.Get("offset"); raw != "" {
			n, err := strconv.Atoi(raw)
			if err != nil {
				return 0, nil, mmt.ErrInvalid
			}
			req.Page.Offset = n
		}
		page, err := opts.Service.ListDefinitions(r.Context(), opts.Authorizer, req)
		return http.StatusOK, page, err
	}))

	mux.HandleFunc("GET "+base+"/layouts", guard(false, func(r *http.Request) (int, any, error) {
		layouts, err := opts.Service.ListLayouts(r.Context(), opts.Authorizer)
		return http.StatusOK, map[string]any{"items": layouts}, err
	}))

	mux.HandleFunc("GET "+base+"/{name}", guard(false, func(r *http.Request) (int, any, error) {
		detail, err := opts.Service.GetTemplate(r.Context(), opts.Authorizer, r.PathValue("name"), r.URL.Query().Get("locale"))
		return http.StatusOK, detail, err
	}))

	mux.HandleFunc("PUT "+base+"/{name}/overrides/{locale}", guard(true, func(r *http.Request) (int, any, error) {
		var body struct {
			Subject         string `json:"subject"`
			HTMLBody        string `json:"html_body"`
			TextBody        string `json:"text_body"`
			ExpectedVersion int64  `json:"expected_version"`
		}
		if err := decode(r, &body); err != nil {
			return 0, nil, err
		}
		saved, err := opts.Service.UpsertOverride(r.Context(), opts.Authorizer, mmt.UpsertOverrideRequest{
			Kind:            mmt.KindTemplate,
			Name:            r.PathValue("name"),
			Locale:          r.PathValue("locale"),
			Subject:         body.Subject,
			HTMLBody:        body.HTMLBody,
			TextBody:        body.TextBody,
			ExpectedVersion: body.ExpectedVersion,
		})
		return http.StatusOK, saved, err
	}))

	mux.HandleFunc("DELETE "+base+"/{name}/overrides/{locale}", guard(true, func(r *http.Request) (int, any, error) {
		err := opts.Service.DeleteOverride(r.Context(), opts.Authorizer, mmt.KindTemplate, r.PathValue("name"), r.PathValue("locale"))
		return http.StatusNoContent, nil, err
	}))

	mux.HandleFunc("PUT "+base+"/layouts/{name}/overrides/{locale}", guard(true, func(r *http.Request) (int, any, error) {
		var body struct {
			HTMLBody        string `json:"html_body"`
			TextBody        string `json:"text_body"`
			ExpectedVersion int64  `json:"expected_version"`
		}
		if err := decode(r, &body); err != nil {
			return 0, nil, err
		}
		saved, err := opts.Service.UpsertOverride(r.Context(), opts.Authorizer, mmt.UpsertOverrideRequest{
			Kind:            mmt.KindLayout,
			Name:            r.PathValue("name"),
			Locale:          r.PathValue("locale"),
			HTMLBody:        body.HTMLBody,
			TextBody:        body.TextBody,
			ExpectedVersion: body.ExpectedVersion,
		})
		return http.StatusOK, saved, err
	}))

	mux.HandleFunc("DELETE "+base+"/layouts/{name}/overrides/{locale}", guard(true, func(r *http.Request) (int, any, error) {
		err := opts.Service.DeleteOverride(r.Context(), opts.Authorizer, mmt.KindLayout, r.PathValue("name"), r.PathValue("locale"))
		return http.StatusNoContent, nil, err
	}))

	mux.HandleFunc("POST "+base+"/{name}/preview", guard(false, func(r *http.Request) (int, any, error) {
		var body mmt.PreviewRequest
		if err := decode(r, &body); err != nil {
			return 0, nil, err
		}
		body.Name = r.PathValue("name")
		rendered, err := opts.Service.Preview(r.Context(), opts.Authorizer, body)
		return http.StatusOK, rendered, err
	}))

	mux.HandleFunc("POST "+base+"/{name}/test-send", guard(false, func(r *http.Request) (int, any, error) {
		var body mmt.SendTestRequest
		if err := decode(r, &body); err != nil {
			return 0, nil, err
		}
		body.Name = r.PathValue("name")
		rendered, err := opts.Service.SendTest(r.Context(), opts.Authorizer, body)
		return http.StatusOK, rendered, err
	}))

	return transport.SecurityHeaders(transport.AdminSecurityHeadersConfig())(mux), nil
}

func mapError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, scope.ErrDenied):
		writeErr(w, http.StatusForbidden, "ACCESS_DENIED", "Forbidden.")
	case errors.Is(err, pmt.ErrNotFound), errors.Is(err, mmt.ErrNotFound):
		writeErr(w, http.StatusNotFound, "MAILTEMPLATE_NOT_FOUND", "Template or override not found.")
	case errors.Is(err, mmt.ErrConflict):
		writeErr(w, http.StatusConflict, "MAILTEMPLATE_CONFLICT", "Override version conflict.")
	case errors.Is(err, pmt.ErrTemplateTooLarge), errors.Is(err, pmt.ErrRenderLimitExceeded):
		writeErr(w, http.StatusRequestEntityTooLarge, "PAYLOAD_TOO_LARGE", "Template or rendered output exceeds limit.")
	case errors.Is(err, pmail.ErrTransportUnavailable):
		writeErr(w, http.StatusServiceUnavailable, "MAIL_TRANSPORT_UNAVAILABLE", "Mail sender is not configured.")
	case errors.Is(err, pmt.ErrUnsafeTemplate), errors.Is(err, pmt.ErrCompileFailed), errors.Is(err, pmt.ErrRenderFailed),
		errors.Is(err, pmt.ErrInvalid), errors.Is(err, mmt.ErrInvalid), errors.Is(err, pmail.ErrHeaderInjection),
		errors.Is(err, pmail.ErrInvalid), errors.Is(err, paging.ErrInvalid):
		writeErr(w, http.StatusBadRequest, "INVALID_TEMPLATE", "Invalid mail template request.")
	case errors.Is(err, pmail.ErrSendFailed):
		writeErr(w, http.StatusBadGateway, "MAIL_SEND_FAILED", "Test send failed.")
	default:
		writeErr(w, http.StatusInternalServerError, "INTERNAL_ERROR", "Internal mail template error.")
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
