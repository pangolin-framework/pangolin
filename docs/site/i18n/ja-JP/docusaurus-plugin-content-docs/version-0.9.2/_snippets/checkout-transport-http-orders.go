// Package http adapts the checkout use cases to the HTTP wire contract.
package http

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"regexp"
	"time"

	"example.com/pangolin-basics/checkout/application"
	"example.com/pangolin-basics/checkout/domain"
	framework "github.com/pangolin-framework/pangolin/domain"
	"github.com/pangolin-framework/pangolin/security/identity"
	"github.com/pangolin-framework/pangolin/security/scope"
	response "github.com/pangolin-framework/pangolin/transport/http"
)

type Authorize func(ctx context.Context, token string, write bool) (context.Context, error)

type orderResponse struct {
	OrderID  string `json:"orderId"`
	Status   string `json:"status"`
	Version  int64  `json:"version"`
	Discount int64  `json:"discount"`
	Due      int64  `json:"due"`
	Receipts *int   `json:"receipts,omitempty"`
}

var orderID = regexp.MustCompile("^O-[0-9]{1,12}$")

// Handler is resolved once per authorized operation.
type Handler struct {
	command application.Confirmation
	query   application.Inquiry
}

func NewHandler(command application.Confirmation, query application.Inquiry) *Handler {
	return &Handler{command: command, query: query}
}

func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if r.Method == http.MethodPost {
		result, err := h.command.Run(r.Context(), id)
		respond(w, r, result, nil, err)
		return
	}
	view, err := h.query.Get(r.Context(), id)
	respond(w, r, view.Result, &view.Receipts, err)
}

// Routes authenticates and validates before allocating the request scope.
func Routes(authorize Authorize, next http.Handler) http.Handler {
	mux := http.NewServeMux()
	route := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if validID(w, r) {
			next.ServeHTTP(w, r)
		}
	})
	mux.Handle("POST /orders/{id}/checkout", route)
	mux.Handle("GET /orders/{id}", route)
	extract := response.BearerCredentials()
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
		defer cancel()
		cred, present, err := extract(r)
		if err != nil || !present {
			unauthorized(w, r)
			return
		}
		ctx, err = authorize(ctx, cred.Value, r.Method == http.MethodPost)
		if errors.Is(err, identity.ErrUnauthenticated) {
			unauthorized(w, r)
			return
		}
		if err != nil {
			if errors.Is(err, scope.ErrDenied) {
				err = response.NewProblemError(403, "FORBIDDEN", err)
			}
			response.WriteError(w, r, err)
			return
		}
		// The order ID is the only input. All pricing data comes from the server.
		if r.ContentLength != 0 || r.URL.RawQuery != "" {
			response.WriteError(w, r, response.NewProblemError(400, "INVALID_REQUEST", nil))
			return
		}
		mux.ServeHTTP(w, r.WithContext(ctx))
	})
}

func validID(w http.ResponseWriter, r *http.Request) bool {
	if orderID.MatchString(r.PathValue("id")) {
		return true
	}
	response.WriteError(w, r, response.NewProblemError(400, "INVALID_ORDER_ID", nil))
	return false
}

func unauthorized(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("WWW-Authenticate", "Bearer")
	response.WriteError(w, r, response.NewProblemError(401, "UNAUTHENTICATED", nil))
}

func respond(w http.ResponseWriter, r *http.Request, v application.Result, receipts *int, err error) {
	if err != nil {
		switch {
		case errors.Is(err, domain.ErrNotFound):
			err = response.NewProblemError(404, "ORDER_NOT_FOUND", err)
		case errors.Is(err, domain.ErrConfirmed):
			err = response.NewProblemError(409, "ORDER_ALREADY_CONFIRMED", err)
		case errors.Is(err, framework.ErrVersionConflict):
			err = response.NewProblemError(409, "VERSION_CONFLICT", err)
		case errors.Is(err, domain.ErrInvalid):
			err = response.NewProblemError(422, "INVALID_ORDER", err)
		case errors.Is(err, application.ErrReceiptCheck):
			err = response.NewProblemError(500, "RECEIPT_CHECK_FAILED", err)
		}
		response.WriteError(w, r, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(orderResponse{OrderID: v.OrderID, Status: v.Status, Version: v.Version, Discount: v.Discount, Due: v.Due, Receipts: receipts})
}
