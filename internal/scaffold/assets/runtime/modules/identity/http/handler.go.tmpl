// Package http exposes public authentication, self-service (/me), and
// administrator (/admin/accounts) HTTP endpoints for modules/identity,
// wrapped with transport/http.AdminSecurityHeadersConfig() (Cache-Control: no-store).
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
	modid "github.com/pangolin-framework/pangolin/modules/identity"
	secid "github.com/pangolin-framework/pangolin/security/identity"
	"github.com/pangolin-framework/pangolin/security/policy"
	"github.com/pangolin-framework/pangolin/security/scope"
	transport "github.com/pangolin-framework/pangolin/transport/http"
)

const (
	defaultPageLimit = 100
	maxPageLimit     = 500
)

func parsePageRequest(r *http.Request) (paging.PageRequest, error) {
	var req paging.PageRequest
	q := r.URL.Query()
	req.Limit = defaultPageLimit
	if raw := strings.TrimSpace(q.Get("limit")); raw != "" {
		n, parseErr := strconv.Atoi(raw)
		if parseErr != nil || n <= 0 {
			return req, modid.ErrInvalid
		}
		if n > maxPageLimit {
			n = maxPageLimit
		}
		req.Limit = n
	}
	if raw := strings.TrimSpace(q.Get("offset")); raw != "" {
		n, parseErr := strconv.Atoi(raw)
		if parseErr != nil || n < 0 {
			return req, modid.ErrInvalid
		}
		req.Offset = n
	}
	if raw := q.Get("cursor"); raw != "" {
		req.Cursor = raw
	}
	if req.Offset > 0 && req.Cursor != "" {
		return req, modid.ErrInvalid
	}
	return req, nil
}

// Options configures the modules/identity HTTP handler.
type Options struct {
	Service        *modid.Service
	Authorizer     policy.Authorizer
	TOTPIssuer     string
	MaxBodyBytes   int64
	ResolveContext func(*http.Request) (context.Context, error)
}

func clientIP(r *http.Request) string {
	if ci, ok := transport.ClientFromContext(r.Context()); ok && ci.IP.IsValid() {
		return ci.IP.String()
	}
	return r.RemoteAddr
}

// NewHandler builds the identity HTTP handler with AdminSecurityHeadersConfig.
func NewHandler(opts Options) (http.Handler, error) {
	return newHandler(opts, nil)
}

// NewHandlerWithMFA enables challenges on POST /auth/login and adds POST /auth/login/mfa.
// Clients that already supply both factors can still log in with one request.
func NewHandlerWithMFA(opts Options, challenges modid.MFAChallengeStore) (http.Handler, error) {
	if challenges == nil {
		return nil, modid.ErrInvalid
	}
	return newHandler(opts, challenges)
}

func newHandler(opts Options, challenges modid.MFAChallengeStore) (http.Handler, error) {
	if opts.Service == nil {
		return nil, modid.ErrInvalid
	}
	maxBody := opts.MaxBodyBytes
	if maxBody <= 0 {
		maxBody = 64 << 10
	}
	totpIssuer := strings.TrimSpace(opts.TOTPIssuer)
	if totpIssuer == "" {
		totpIssuer = "panGOlin"
	}
	mux := http.NewServeMux()

	decode := func(r *http.Request, dst any) error {
		defer r.Body.Close()
		raw, err := io.ReadAll(io.LimitReader(r.Body, maxBody+1))
		if err != nil || int64(len(raw)) > maxBody || len(bytes.TrimSpace(raw)) == 0 {
			return modid.ErrInvalid
		}
		dec := json.NewDecoder(bytes.NewReader(raw))
		dec.DisallowUnknownFields()
		if err := dec.Decode(dst); err != nil {
			return modid.ErrInvalid
		}
		if err := dec.Decode(&struct{}{}); err != io.EOF {
			return modid.ErrInvalid
		}
		return nil
	}

	withScope := func(fn func(http.ResponseWriter, *http.Request, scope.ScopeBinding)) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			if opts.ResolveContext != nil {
				ctx, err := opts.ResolveContext(r)
				if err != nil {
					writeError(w, err)
					return
				}
				r = r.WithContext(ctx)
			}
			b, ok := scope.Current(r.Context())
			if !ok {
				writeError(w, scope.ErrDenied)
				return
			}
			fn(w, r, b)
		}
	}

	// Self-service routes rely on direct ownership rather than a named
	// permission. A creator-bound key must not acquire a user's login factors.
	withSelf := func(fn func(http.ResponseWriter, *http.Request, scope.ScopeBinding)) http.HandlerFunc {
		return withScope(func(w http.ResponseWriter, r *http.Request, b scope.ScopeBinding) {
			if _, _, delegated := secid.DelegatedKey(r.Context()); delegated {
				writeError(w, scope.ErrDenied)
				return
			}
			fn(w, r, b)
		})
	}

	// --- Public Auth Endpoints ---
	mux.HandleFunc("POST /auth/register", func(w http.ResponseWriter, r *http.Request) {
		var req modid.RegisterRequest
		if err := decode(r, &req); err != nil {
			writeError(w, err)
			return
		}
		req.ClientIP = clientIP(r)
		acc, err := opts.Service.Register(r.Context(), req)
		if err != nil {
			writeError(w, err)
			return
		}
		writeJSON(w, http.StatusCreated, acc)
	})

	mux.HandleFunc("POST /auth/login", func(w http.ResponseWriter, r *http.Request) {
		var req modid.LoginRequest
		if err := decode(r, &req); err != nil {
			writeError(w, err)
			return
		}
		req.ClientIP, req.UserAgent = clientIP(r), r.UserAgent()
		var tokens modid.AuthTokens
		var err error
		if challenges != nil && req.TOTPCode == "" && req.RecoveryCode == "" {
			var challenge string
			tokens, challenge, err = opts.Service.BeginLogin(r.Context(), req, challenges)
			if err == nil && challenge != "" {
				w.Header().Set("Cache-Control", "no-store")
				writeJSON(w, http.StatusAccepted, map[string]any{"mfaRequired": true, "challenge": challenge})
				return
			}
		} else {
			tokens, err = opts.Service.Login(r.Context(), req)
		}
		if err != nil {
			writeError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, tokens)
	})

	if challenges != nil {
		mux.HandleFunc("POST /auth/login/mfa", func(w http.ResponseWriter, r *http.Request) {
			var req modid.MFARequest
			if err := decode(r, &req); err != nil {
				writeError(w, err)
				return
			}
			req.ClientIP, req.UserAgent = clientIP(r), r.UserAgent()
			tokens, err := opts.Service.CompleteLogin(r.Context(), req, challenges)
			if err != nil {
				writeError(w, err)
				return
			}
			writeJSON(w, http.StatusOK, tokens)
		})
	}
	mux.HandleFunc("POST /auth/refresh", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			RefreshToken string `json:"refresh_token"`
		}
		if err := decode(r, &req); err != nil {
			writeError(w, err)
			return
		}
		tokens, err := opts.Service.Refresh(r.Context(), req.RefreshToken, clientIP(r))
		if err != nil {
			writeError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, tokens)
	})

	mux.HandleFunc("POST /auth/logout", withSelf(func(w http.ResponseWriter, r *http.Request, b scope.ScopeBinding) {
		if secid.IsImpersonating(r.Context()) {
			writeError(w, secid.ErrImpersonationDenied)
			return
		}
		var req struct {
			SessionID string `json:"session_id"`
		}
		if err := decode(r, &req); err != nil {
			writeError(w, err)
			return
		}
		if err := opts.Service.RevokeSession(r.Context(), b.Ref.TenantID, b.Principal.ID, req.SessionID); err != nil {
			writeError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"status": "logged_out"})
	}))

	// --- Self-Service Endpoints (/me) ---
	mux.HandleFunc("GET /me", withSelf(func(w http.ResponseWriter, r *http.Request, b scope.ScopeBinding) {
		acc, err := opts.Service.GetAccount(r.Context(), b.Ref.TenantID, b.Principal.ID)
		if err != nil {
			writeError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, acc)
	}))

	mux.HandleFunc("POST /me/password", withSelf(func(w http.ResponseWriter, r *http.Request, b scope.ScopeBinding) {
		if secid.IsImpersonating(r.Context()) {
			writeError(w, secid.ErrImpersonationDenied)
			return
		}
		var req struct {
			CurrentPassword string `json:"current_password"`
			NewPassword     string `json:"new_password"`
			KeepSessionID   string `json:"keep_session_id,omitempty"`
		}
		if err := decode(r, &req); err != nil {
			writeError(w, err)
			return
		}
		acc, err := opts.Service.ChangePassword(r.Context(), b.Ref.TenantID, b.Principal.ID, req.CurrentPassword, req.NewPassword, req.KeepSessionID, clientIP(r))
		if err != nil {
			writeError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, acc)
	}))

	mux.HandleFunc("GET /me/sessions", withSelf(func(w http.ResponseWriter, r *http.Request, b scope.ScopeBinding) {
		req, err := parsePageRequest(r)
		if err != nil {
			writeError(w, err)
			return
		}
		sessions, err := opts.Service.ListSessions(r.Context(), b.Ref.TenantID, b.Principal.ID)
		if err != nil {
			writeError(w, err)
			return
		}
		norm, err := (paging.Config{DefaultLimit: defaultPageLimit, MaxLimit: maxPageLimit, MaxOffset: paging.DefaultMaxOffset}).Normalize(req)
		if err != nil {
			writeError(w, modid.ErrInvalid)
			return
		}
		page, err := paging.SlicePage(sessions, norm, nil, nil)
		if err != nil {
			writeError(w, modid.ErrInvalid)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"sessions": page.Items,
			"total":    page.Total,
			"limit":    page.Limit,
			"offset":   page.Offset,
			"has_more": page.HasMore,
		})
	}))

	mux.HandleFunc("DELETE /me/sessions/{id}", withSelf(func(w http.ResponseWriter, r *http.Request, b scope.ScopeBinding) {
		if secid.IsImpersonating(r.Context()) {
			writeError(w, secid.ErrImpersonationDenied)
			return
		}
		if err := opts.Service.RevokeSession(r.Context(), b.Ref.TenantID, b.Principal.ID, r.PathValue("id")); err != nil {
			writeError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"status": "revoked"})
	}))

	mux.HandleFunc("POST /me/totp/enroll", withSelf(func(w http.ResponseWriter, r *http.Request, b scope.ScopeBinding) {
		if secid.IsImpersonating(r.Context()) {
			writeError(w, secid.ErrImpersonationDenied)
			return
		}
		enr, err := opts.Service.EnrollTOTP(r.Context(), b.Ref.TenantID, b.Principal.ID, totpIssuer)
		if err != nil {
			writeError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, enr)
	}))

	mux.HandleFunc("POST /me/totp/confirm", withSelf(func(w http.ResponseWriter, r *http.Request, b scope.ScopeBinding) {
		if secid.IsImpersonating(r.Context()) {
			writeError(w, secid.ErrImpersonationDenied)
			return
		}
		var req struct {
			Code string `json:"code"`
		}
		if err := decode(r, &req); err != nil {
			writeError(w, err)
			return
		}
		codes, err := opts.Service.ConfirmTOTP(r.Context(), b.Ref.TenantID, b.Principal.ID, req.Code)
		if err != nil {
			writeError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"recovery_codes": codes})
	}))

	mux.HandleFunc("DELETE /me/totp", withSelf(func(w http.ResponseWriter, r *http.Request, b scope.ScopeBinding) {
		if secid.IsImpersonating(r.Context()) {
			writeError(w, secid.ErrImpersonationDenied)
			return
		}
		var req struct {
			Password string `json:"password"`
		}
		if err := decode(r, &req); err != nil {
			writeError(w, err)
			return
		}
		if err := opts.Service.DisableTOTP(r.Context(), b.Ref.TenantID, b.Principal.ID, req.Password); err != nil {
			writeError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"status": "disabled"})
	}))

	// --- Admin Management Endpoints ---
	mux.HandleFunc("GET /admin/accounts", withScope(func(w http.ResponseWriter, r *http.Request, _ scope.ScopeBinding) {
		req, err := parsePageRequest(r)
		if err != nil {
			writeError(w, err)
			return
		}
		state := modid.AccountState(strings.TrimSpace(r.URL.Query().Get("state")))
		page, err := opts.Service.ListAccountsPage(r.Context(), opts.Authorizer, state, req)
		if err != nil {
			writeError(w, err)
			return
		}
		resp := map[string]any{
			"accounts": page.Items,
			"total":    page.Total,
			"limit":    page.Limit,
			"offset":   page.Offset,
			"has_more": page.HasMore,
		}
		if page.NextCursor != "" {
			resp["next_cursor"] = page.NextCursor
		}
		writeJSON(w, http.StatusOK, resp)
	}))

	mux.HandleFunc("GET /admin/accounts/pending", withScope(func(w http.ResponseWriter, r *http.Request, _ scope.ScopeBinding) {
		req, err := parsePageRequest(r)
		if err != nil {
			writeError(w, err)
			return
		}
		page, err := opts.Service.ListAccountsPage(r.Context(), opts.Authorizer, modid.StatePending, req)
		if err != nil {
			writeError(w, err)
			return
		}
		resp := map[string]any{
			"accounts": page.Items,
			"total":    page.Total,
			"limit":    page.Limit,
			"offset":   page.Offset,
			"has_more": page.HasMore,
		}
		if page.NextCursor != "" {
			resp["next_cursor"] = page.NextCursor
		}
		writeJSON(w, http.StatusOK, resp)
	}))

	mux.HandleFunc("POST /admin/accounts/{id}/approve", withScope(func(w http.ResponseWriter, r *http.Request, _ scope.ScopeBinding) {
		acc, err := opts.Service.ApproveAccount(r.Context(), opts.Authorizer, r.PathValue("id"))
		if err != nil {
			writeError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, acc)
	}))

	mux.HandleFunc("POST /admin/accounts/{id}/reject", withScope(func(w http.ResponseWriter, r *http.Request, _ scope.ScopeBinding) {
		var req struct {
			Reason string `json:"reason"`
		}
		if err := decode(r, &req); err != nil {
			writeError(w, err)
			return
		}
		acc, err := opts.Service.RejectAccount(r.Context(), opts.Authorizer, r.PathValue("id"), req.Reason)
		if err != nil {
			writeError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, acc)
	}))

	mux.HandleFunc("POST /admin/accounts/{id}/suspend", withScope(func(w http.ResponseWriter, r *http.Request, _ scope.ScopeBinding) {
		var req struct {
			Reason string `json:"reason"`
		}
		if err := decode(r, &req); err != nil {
			writeError(w, err)
			return
		}
		acc, err := opts.Service.SuspendAccount(r.Context(), opts.Authorizer, r.PathValue("id"), req.Reason)
		if err != nil {
			writeError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, acc)
	}))

	mux.HandleFunc("POST /admin/accounts/{id}/activate", withScope(func(w http.ResponseWriter, r *http.Request, _ scope.ScopeBinding) {
		acc, err := opts.Service.ActivateAccount(r.Context(), opts.Authorizer, r.PathValue("id"))
		if err != nil {
			writeError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, acc)
	}))

	mux.HandleFunc("POST /admin/accounts/{id}/impersonate", withScope(func(w http.ResponseWriter, r *http.Request, _ scope.ScopeBinding) {
		var req struct {
			Reason string `json:"reason"`
		}
		if err := decode(r, &req); err != nil {
			writeError(w, err)
			return
		}
		tok, err := opts.Service.Impersonate(r.Context(), opts.Authorizer, r.PathValue("id"), req.Reason)
		if err != nil {
			writeError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"access_token": tok})
	}))

	mux.HandleFunc("GET /admin/security-events", withScope(func(w http.ResponseWriter, r *http.Request, b scope.ScopeBinding) {
		if err := policy.Require(r.Context(), opts.Authorizer, modid.PermissionAccountsRead, nil); err != nil {
			writeError(w, err)
			return
		}
		accountID := strings.TrimSpace(r.URL.Query().Get("account_id"))
		events, err := opts.Service.ListSecurityEvents(r.Context(), b.Ref.TenantID, accountID, 100)
		if err != nil {
			writeError(w, err)
			return
		}
		if events == nil {
			events = []modid.SecurityEvent{}
		}
		writeJSON(w, http.StatusOK, map[string]any{"events": events})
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
	case errors.Is(err, modid.ErrInvalid):
		status = http.StatusBadRequest
		code = modid.ErrInvalid.Error()
	case errors.Is(err, modid.ErrInvalidCredentials):
		status = http.StatusUnauthorized
		code = modid.ErrInvalidCredentials.Error()
	case errors.Is(err, modid.ErrSessionRevoked):
		status = http.StatusUnauthorized
		code = modid.ErrSessionRevoked.Error()
	case errors.Is(err, modid.ErrRefreshReplay):
		status = http.StatusUnauthorized
		code = modid.ErrRefreshReplay.Error()
	case errors.Is(err, modid.ErrInvalidTOTP):
		status = http.StatusUnauthorized
		code = modid.ErrInvalidTOTP.Error()
	case errors.Is(err, modid.ErrTOTPRequired):
		status = http.StatusPreconditionRequired
		code = modid.ErrTOTPRequired.Error()
	case errors.Is(err, secid.ErrImpersonationDenied):
		status = http.StatusForbidden
		code = secid.ErrImpersonationDenied.Error()
	case errors.Is(err, modid.ErrAccountPending):
		status = http.StatusForbidden
		code = modid.ErrAccountPending.Error()
	case errors.Is(err, modid.ErrAccountSuspended):
		status = http.StatusForbidden
		code = modid.ErrAccountSuspended.Error()
	case errors.Is(err, scope.ErrDenied):
		status = http.StatusForbidden
		code = scope.ErrDenied.Error()
	case errors.Is(err, modid.ErrNotFound):
		status = http.StatusNotFound
		code = modid.ErrNotFound.Error()
	case errors.Is(err, modid.ErrConflict):
		status = http.StatusConflict
		code = modid.ErrConflict.Error()
	case errors.Is(err, secid.ErrImpersonationAuditFailed):
		status = http.StatusServiceUnavailable
		code = secid.ErrImpersonationAuditFailed.Error()
	}
	writeJSON(w, status, map[string]string{"code": code})
}
