package http

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"

	"github.com/pangolin-framework/pangolin/security/identity"
	"github.com/pangolin-framework/pangolin/security/keyring"
)

// ErrCSRFRejected reports a failed CSRF origin, fetch-site, or token check.
var ErrCSRFRejected = errors.New("CSRF_REJECTED")

const (
	defaultCSRFHeaderName   = "X-CSRF-Token"
	defaultCSRFFormField    = "_csrf"
	defaultCSRFMaxFormBytes = 1 << 20
	csrfDomainPrefix        = "pangolin-csrf-v1\x00"
)

// CSRFConfig configures KeyRing-backed session-bound HMAC CSRF protection.
type CSRFConfig struct {
	KeyRing        keyring.KeyRing
	Purpose        string
	HeaderName     string
	FormField      string
	AllowedOrigins []string
	MaxFormBytes   int64
}

// CSRFProtector generates and verifies rotating-key HMAC CSRF tokens bound to a
// session identifier and enforces Origin/Referer/Sec-Fetch-Site checks.
type CSRFProtector struct {
	ring           keyring.KeyRing
	purpose        string
	headerName     string
	formField      string
	allowedOrigins map[string]struct{}
	maxFormBytes   int64
}

func csrfRejected() error {
	return NewProblemError(http.StatusForbidden, "CSRF_REJECTED", ErrCSRFRejected)
}

// NewCSRFProtector validates cfg and returns a reusable CSRFProtector.
func NewCSRFProtector(cfg CSRFConfig) (*CSRFProtector, error) {
	if isNilInterface(cfg.KeyRing) {
		return nil, ErrInvalidCORSConfig
	}
	purpose := strings.TrimSpace(cfg.Purpose)
	if purpose == "" {
		purpose = keyring.PurposeRequestSigning
	}
	headerName := strings.TrimSpace(cfg.HeaderName)
	if headerName == "" {
		headerName = defaultCSRFHeaderName
	}
	formField := strings.TrimSpace(cfg.FormField)
	if formField == "" {
		formField = defaultCSRFFormField
	}
	maxForm := cfg.MaxFormBytes
	if maxForm <= 0 {
		maxForm = defaultCSRFMaxFormBytes
	}
	origins := make(map[string]struct{}, len(cfg.AllowedOrigins))
	for _, raw := range cfg.AllowedOrigins {
		canon, err := validateOrigin(raw)
		if err != nil {
			return nil, err
		}
		origins[canon] = struct{}{}
	}
	return &CSRFProtector{
		ring:           cfg.KeyRing,
		purpose:        purpose,
		headerName:     headerName,
		formField:      formField,
		allowedOrigins: origins,
		maxFormBytes:   maxForm,
	}, nil
}

func computeCSRFTAG(symKey []byte, sessionID string) []byte {
	mac := hmac.New(sha256.New, symKey)
	_, _ = mac.Write([]byte(csrfDomainPrefix))
	_, _ = mac.Write([]byte(sessionID))
	return mac.Sum(nil)
}

// Token issues a session-bound CSRF token formatted as "<kid>.<base64url-hmac>".
func (p *CSRFProtector) Token(ctx context.Context, sessionID string) (string, error) {
	if p == nil || ctx == nil || strings.TrimSpace(sessionID) == "" {
		return "", csrfRejected()
	}
	key, err := p.ring.Active(ctx, p.purpose)
	if err != nil {
		return "", csrfRejected()
	}
	symKey, err := key.SymmetricKey()
	if err != nil {
		return "", csrfRejected()
	}
	defer clear(symKey)
	tag := computeCSRFTAG(symKey, sessionID)
	return key.ID + "." + base64.RawURLEncoding.EncodeToString(tag), nil
}

func (p *CSRFProtector) checkOriginMatches(r *http.Request, originURL string) bool {
	canon, err := validateOrigin(originURL)
	if err != nil {
		return false
	}
	if len(p.allowedOrigins) > 0 {
		_, ok := p.allowedOrigins[canon]
		return ok
	}
	u, err := url.Parse(canon)
	if err != nil {
		return false
	}
	return strings.EqualFold(u.Host, r.Host)
}

func (p *CSRFProtector) verifySourceHeaders(r *http.Request) bool {
	if sfs := strings.ToLower(strings.TrimSpace(r.Header.Get("Sec-Fetch-Site"))); sfs != "" {
		switch sfs {
		case "same-origin", "none":
		case "cross-site":
			return false
		case "same-site":
			if len(p.allowedOrigins) == 0 {
				return false
			}
		default:
			return false
		}
	}
	if origin := r.Header.Get("Origin"); origin != "" {
		return p.checkOriginMatches(r, origin)
	}
	if referer := r.Header.Get("Referer"); referer != "" {
		u, err := url.Parse(referer)
		if err != nil || u.Scheme == "" || u.Host == "" {
			return false
		}
		return p.checkOriginMatches(r, u.Scheme+"://"+u.Host)
	}
	return true
}

func (p *CSRFProtector) extractToken(r *http.Request) (string, error) {
	if tok := strings.TrimSpace(r.Header.Get(p.headerName)); tok != "" {
		return tok, nil
	}
	ct := strings.ToLower(r.Header.Get("Content-Type"))
	if !strings.HasPrefix(ct, "application/x-www-form-urlencoded") || r.Body == nil {
		return "", nil
	}
	raw, err := io.ReadAll(io.LimitReader(r.Body, p.maxFormBytes+1))
	if err != nil || int64(len(raw)) > p.maxFormBytes {
		return "", csrfRejected()
	}
	r.Body = io.NopCloser(bytes.NewReader(raw))
	vals, err := url.ParseQuery(string(raw))
	if err != nil {
		return "", csrfRejected()
	}
	return strings.TrimSpace(vals.Get(p.formField)), nil
}

// Verify checks Sec-Fetch-Site, Origin/Referer, and the constant-time HMAC
// token against the KeyRing key identified by the token prefix. When reading a
// form field, r.Body is restored unchanged for downstream handlers.
func (p *CSRFProtector) Verify(r *http.Request, sessionID string) error {
	if p == nil || r == nil || strings.TrimSpace(sessionID) == "" {
		return csrfRejected()
	}
	if !p.verifySourceHeaders(r) {
		return csrfRejected()
	}
	token, err := p.extractToken(r)
	if err != nil || token == "" {
		return csrfRejected()
	}
	kid, sigEncoded, ok := strings.Cut(token, ".")
	if !ok || kid == "" || sigEncoded == "" {
		return csrfRejected()
	}
	gotTag, err := base64.RawURLEncoding.DecodeString(sigEncoded)
	if err != nil {
		return csrfRejected()
	}
	key, err := p.ring.Get(r.Context(), p.purpose, kid)
	if err != nil {
		return csrfRejected()
	}
	symKey, err := key.SymmetricKey()
	if err != nil {
		return csrfRejected()
	}
	defer clear(symKey)
	wantTag := computeCSRFTAG(symKey, sessionID)
	if !hmac.Equal(gotTag, wantTag) {
		return csrfRejected()
	}
	return nil
}

// SessionCSRFCredentials extracts the named session cookie. Safe methods
// (GET/HEAD/OPTIONS) pass through without a token; unsafe methods fail closed
// unless protector.Verify succeeds for the session cookie value.
func SessionCSRFCredentials(cookieName string, protector *CSRFProtector) CredentialExtractor {
	return func(r *http.Request) (identity.Credential, bool, error) {
		if r == nil || cookieName == "" {
			return identity.Credential{}, false, identity.ErrUnauthenticated
		}
		count, value := 0, ""
		for _, cookie := range r.Cookies() {
			if cookie.Name != cookieName {
				continue
			}
			count++
			value = cookie.Value
		}
		if count == 0 {
			return identity.Credential{}, false, nil
		}
		if count > 1 {
			return identity.Credential{}, false, ErrAmbiguousCredential
		}
		if value == "" || strings.ContainsAny(value, " \t\r\n,;") {
			return identity.Credential{}, false, identity.ErrUnauthenticated
		}
		switch r.Method {
		case http.MethodGet, http.MethodHead, http.MethodOptions:
		default:
			if protector == nil {
				return identity.Credential{}, false, ErrCookieUnsafeMethod
			}
			if err := protector.Verify(r, value); err != nil {
				return identity.Credential{}, false, err
			}
		}
		return identity.Credential{Kind: identity.SessionKind, Value: value}, true, nil
	}
}
