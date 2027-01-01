package externalcred

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/platform/httpclient"
	"github.com/pangolin-framework/pangolin/security/keyring"
	"github.com/pangolin-framework/pangolin/security/scope"
)

const maxTokenResponseBytes = 64 * 1024

// OAuthRevision identifies a connection incarnation, configuration and
// principal revocation boundary. Generations survive deletion and recreation.
type OAuthRevision struct {
	ConnectionVersion    int64 `json:"v"`
	ConnectionGeneration int64 `json:"c"`
	PrincipalGeneration  int64 `json:"p"`
}

// OAuthFlowStore is required for PKCE. The final conditional write must
// serialize with connection changes and principal revocation across replicas.
type OAuthFlowStore interface {
	OAuthRevision(ctx context.Context, tenantID, connectionID string, principal scope.PrincipalRef) (OAuthRevision, error)
	BindOAuthToken(ctx context.Context, token PrincipalToken, expected OAuthRevision) (PrincipalToken, error)
}

// OAuthStatePayload carries the HMAC-signed PKCE state bound to one tenant,
// connection, and principal. It deliberately omits secrets and id_token.
type OAuthStatePayload struct {
	TenantID     string             `json:"t"`
	ConnectionID string             `json:"c"`
	Principal    scope.PrincipalRef `json:"p"`
	Revision     OAuthRevision      `json:"r"`
	// Deprecated: verifiers live only in the server-side OAuthStateStore.
	Verifier    string `json:"-"`
	Nonce       string `json:"n"`
	ExpiresUnix int64  `json:"e"`
}

// OAuthStateStore holds secret PKCE verifiers until expiry. Put must reject
// duplicate nonces. Take must atomically consume a live nonce exactly once,
// returning ErrOAuthState if it is missing or expired.
type OAuthStateStore interface {
	Put(ctx context.Context, nonce, verifier string, expiresAt time.Time) error
	Take(ctx context.Context, nonce string) (string, error)
}

type pendingAuthorization struct {
	verifier  string
	expiresAt time.Time
}

type memoryOAuthStates struct {
	mu      sync.Mutex
	clk     clock.Clock
	pending map[string]pendingAuthorization
}

const maxPendingAuthorizations = 4096

func (m *memoryOAuthStates) Put(ctx context.Context, nonce, verifier string, expiresAt time.Time) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	now := m.clk.Now()
	for k, entry := range m.pending {
		if !now.Before(entry.expiresAt) {
			delete(m.pending, k)
		}
	}
	if _, exists := m.pending[nonce]; exists || len(m.pending) >= maxPendingAuthorizations || !now.Before(expiresAt) {
		return ErrOAuthState
	}
	m.pending[nonce] = pendingAuthorization{verifier, expiresAt}
	return nil
}

func (m *memoryOAuthStates) Take(ctx context.Context, nonce string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	entry, ok := m.pending[nonce]
	delete(m.pending, nonce)
	if !ok || !m.clk.Now().Before(entry.expiresAt) {
		return "", ErrOAuthState
	}
	return entry.verifier, nil
}

func generatePKCEVerifier() (verifier, challenge string, err error) {
	var raw [32]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", "", err
	}
	verifier = base64.RawURLEncoding.EncodeToString(raw[:])
	sum := sha256.Sum256([]byte(verifier))
	challenge = base64.RawURLEncoding.EncodeToString(sum[:])
	return verifier, challenge, nil
}

func signOAuthState(key [32]byte, p OAuthStatePayload) (string, error) {
	raw, err := json.Marshal(p)
	if err != nil {
		return "", err
	}
	mac := hmac.New(sha256.New, key[:])
	_, _ = mac.Write(raw)
	return base64.RawURLEncoding.EncodeToString(raw) + "." + base64.RawURLEncoding.EncodeToString(mac.Sum(nil)), nil
}

// VerifyOAuthState verifies HMAC signature, format, and expiry of an OAuth2 state token.
func VerifyOAuthState(key [32]byte, clk clock.Clock, state string) (OAuthStatePayload, error) {
	parts := strings.Split(state, ".")
	if len(parts) != 2 {
		return OAuthStatePayload{}, ErrOAuthState
	}
	raw, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil || len(raw) == 0 || len(raw) > 4096 {
		return OAuthStatePayload{}, ErrOAuthState
	}
	sig, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return OAuthStatePayload{}, ErrOAuthState
	}
	mac := hmac.New(sha256.New, key[:])
	_, _ = mac.Write(raw)
	if !hmac.Equal(sig, mac.Sum(nil)) {
		return OAuthStatePayload{}, ErrOAuthState
	}
	var p OAuthStatePayload
	if err := json.Unmarshal(raw, &p); err != nil {
		return OAuthStatePayload{}, ErrOAuthState
	}
	if !validID(p.TenantID) || !validID(p.ConnectionID) || !validPrincipal(p.Principal) || p.Nonce == "" || p.ExpiresUnix <= 0 || p.Revision.ConnectionVersion <= 0 {
		return OAuthStatePayload{}, ErrOAuthState
	}
	if !clock.Effective(clk).Now().UTC().Before(time.Unix(p.ExpiresUnix, 0).UTC()) {
		return OAuthStatePayload{}, ErrOAuthState
	}
	return p, nil
}

func buildAuthorizeURL(conn Connection, state, challenge string, scopes string) (string, error) {
	u, err := url.Parse(conn.AuthorizeURL)
	if err != nil || u.Host == "" {
		return "", ErrInvalid
	}
	q := u.Query()
	q.Set("response_type", "code")
	q.Set("client_id", conn.ClientID)
	q.Set("state", state)
	q.Set("code_challenge", challenge)
	q.Set("code_challenge_method", "S256")
	if conn.RedirectURL != "" {
		q.Set("redirect_uri", conn.RedirectURL)
	}
	if strings.TrimSpace(scopes) != "" {
		q.Set("scope", strings.TrimSpace(scopes))
	}
	u.RawQuery = q.Encode()
	return u.String(), nil
}

func defaultHTTPClient(allowPrivate bool, caPEM string) (*http.Client, error) {
	cfg := httpclient.Config{
		Timeout:        15 * time.Second,
		AllowHTTP:      allowPrivate,
		AllowPrivate:   allowPrivate,
		MaxRedirects:   0,
		DisableRetries: true,
	}
	if strings.TrimSpace(caPEM) != "" {
		pool := x509.NewCertPool()
		if !pool.AppendCertsFromPEM([]byte(caPEM)) {
			return nil, fmt.Errorf("%w: invalid ca_pem", ErrInvalid)
		}
		cfg.BaseTransport = &http.Transport{
			TLSClientConfig: &tls.Config{
				RootCAs:    pool,
				MinVersion: tls.VersionTLS12,
			},
		}
	}
	return httpclient.New(cfg)
}

func postTokenForm(ctx context.Context, client *http.Client, tokenURL string, form url.Values, now time.Time) (ExchangedToken, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, tokenURL, strings.NewReader(form.Encode()))
	if err != nil {
		return ExchangedToken{}, errors.Join(ErrRefreshFail, err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return ExchangedToken{}, errors.Join(ErrRefreshFail, err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxTokenResponseBytes+1))
	if err != nil {
		return ExchangedToken{}, errors.Join(ErrRefreshFail, err)
	}
	if len(body) > maxTokenResponseBytes {
		return ExchangedToken{}, fmt.Errorf("%w: token response exceeded limit", ErrRefreshFail)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return ExchangedToken{}, fmt.Errorf("%w: upstream status %d", ErrRefreshFail, resp.StatusCode)
	}
	return parseTokenResponse(resp.Header.Get("Content-Type"), body, now)
}

func parseTokenResponse(contentType string, body []byte, now time.Time) (ExchangedToken, error) {
	var (
		accessToken  string
		refreshToken string
		tokenType    string
		scopeStr     string
		expiresIn    *int64
	)
	body = bytes.TrimSpace(body)
	ct := strings.ToLower(contentType)
	if strings.Contains(ct, "application/x-www-form-urlencoded") || (!strings.Contains(ct, "json") && len(body) > 0 && body[0] != '{') {
		vals, err := url.ParseQuery(strings.TrimSpace(string(body)))
		if err != nil {
			return ExchangedToken{}, fmt.Errorf("%w: malformed form token response", ErrRefreshFail)
		}
		if errCode := vals.Get("error"); errCode != "" {
			return ExchangedToken{}, fmt.Errorf("%w: oauth error %s", ErrRefreshFail, errCode)
		}
		accessToken = vals.Get("access_token")
		refreshToken = vals.Get("refresh_token")
		tokenType = vals.Get("token_type")
		scopeStr = vals.Get("scope")
		if vals.Has("expires_in") {
			n, err := strconv.ParseInt(vals.Get("expires_in"), 10, 64)
			if err != nil || len(vals["expires_in"]) != 1 {
				return ExchangedToken{}, fmt.Errorf("%w: invalid expires_in", ErrRefreshFail)
			}
			expiresIn = &n
		}
	} else {
		var parsed struct {
			Error        string          `json:"error"`
			AccessToken  string          `json:"access_token"`
			RefreshToken string          `json:"refresh_token"`
			TokenType    string          `json:"token_type"`
			Scope        string          `json:"scope"`
			ExpiresIn    json.RawMessage `json:"expires_in"`
		}
		if err := json.Unmarshal(body, &parsed); err != nil {
			return ExchangedToken{}, fmt.Errorf("%w: malformed json token response", ErrRefreshFail)
		}
		if parsed.Error != "" {
			return ExchangedToken{}, fmt.Errorf("%w: oauth error %s", ErrRefreshFail, parsed.Error)
		}
		accessToken = parsed.AccessToken
		refreshToken = parsed.RefreshToken
		tokenType = parsed.TokenType
		scopeStr = parsed.Scope
		if parsed.ExpiresIn != nil {
			n, err := strconv.ParseInt(string(parsed.ExpiresIn), 10, 64)
			if err != nil {
				return ExchangedToken{}, fmt.Errorf("%w: invalid expires_in", ErrRefreshFail)
			}
			expiresIn = &n
		}
	}
	if strings.TrimSpace(accessToken) == "" {
		return ExchangedToken{}, fmt.Errorf("%w: empty access_token in response", ErrRefreshFail)
	}
	if tokenType == "" {
		tokenType = "Bearer"
	}
	var exp *time.Time
	if expiresIn != nil {
		if *expiresIn <= 0 || *expiresIn > math.MaxInt64/int64(time.Second) {
			return ExchangedToken{}, fmt.Errorf("%w: invalid expires_in", ErrRefreshFail)
		}
		t := now.UTC().Add(time.Duration(*expiresIn) * time.Second)
		exp = &t
	}
	out := ExchangedToken{
		AccessToken:  keyring.NewSecretBytes([]byte(accessToken)),
		RefreshToken: keyring.NewSecretBytes([]byte(refreshToken)),
		TokenType:    tokenType,
		Scopes:       scopeStr,
		ExpiresAt:    exp,
	}
	return out, nil
}
