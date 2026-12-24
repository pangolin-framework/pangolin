// Package tokenexchange implements a zero-dependency RFC 8693 OAuth 2.0 Token
// Exchange http.RoundTripper with HTTPS enforcement, redirect refusal,
// hashed-token caching, singleflight coalescing, fail-closed error handling,
// and secret masking.
package tokenexchange

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/clock"
)

const (
	grantTypeTokenExchange = "urn:ietf:params:oauth:grant-type:token-exchange"
	defaultTokenType       = "urn:ietf:params:oauth:token-type:access_token"
	defaultExchangeTimeout = 10 * time.Second
	defaultExpirySkew      = 30 * time.Second
	defaultMaxCacheEntries = 1024
	maxResponseBytes       = 64 * 1024
)

var (
	ErrInvalidConfig       = errors.New("TOKENEXCHANGE_INVALID_CONFIG")
	ErrMissingSubjectToken = errors.New("TOKENEXCHANGE_MISSING_SUBJECT_TOKEN")
	ErrExchangeFailed      = errors.New("TOKENEXCHANGE_EXCHANGE_FAILED")
	errRedirectBlocked     = errors.New("redirect blocked")
)

// Config configures an RFC 8693 Token Exchange RoundTripper.
type Config struct {
	TokenEndpoint      string
	AllowInsecureHTTP  bool
	ClientID           string
	ClientSecret       string
	Audience           string
	Scopes             []string
	Resource           string
	SubjectTokenType   string
	RequestedTokenType string
	SubjectToken       func(*http.Request) (string, error)
	Base               http.RoundTripper
	ExchangeTimeout    time.Duration
	ExpirySkew         time.Duration
	MaxCacheEntries    int
	Clock              clock.Clock
}

type cachedToken struct {
	accessToken string
	expiresAt   time.Time
}

type inflightCall struct {
	done  chan struct{}
	token string
	err   error
}

// RoundTripper exchanges incoming subject tokens via RFC 8693 before calling Base.
type RoundTripper struct {
	cfg            Config
	base           http.RoundTripper
	exchangeClient *http.Client
	scopesJoined   string
	cacheKeySuffix string

	mu       sync.Mutex
	cache    map[string]cachedToken
	inflight map[string]*inflightCall
}

// New validates cfg and returns a concurrency-safe RoundTripper.
func New(cfg Config) (*RoundTripper, error) {
	u, err := url.Parse(strings.TrimSpace(cfg.TokenEndpoint))
	if err != nil || u.Host == "" || u.User != nil {
		return nil, fmt.Errorf("%w: invalid TokenEndpoint", ErrInvalidConfig)
	}
	switch strings.ToLower(u.Scheme) {
	case "https":
	case "http":
		if !cfg.AllowInsecureHTTP {
			return nil, fmt.Errorf("%w: https required", ErrInvalidConfig)
		}
	default:
		return nil, fmt.Errorf("%w: unsupported scheme %q", ErrInvalidConfig, u.Scheme)
	}
	cfg.TokenEndpoint = u.String()
	if strings.TrimSpace(cfg.SubjectTokenType) == "" {
		cfg.SubjectTokenType = defaultTokenType
	}
	if strings.TrimSpace(cfg.RequestedTokenType) == "" {
		cfg.RequestedTokenType = defaultTokenType
	}
	if cfg.ExchangeTimeout <= 0 {
		cfg.ExchangeTimeout = defaultExchangeTimeout
	}
	if cfg.ExpirySkew < 0 {
		cfg.ExpirySkew = defaultExpirySkew
	}
	if cfg.MaxCacheEntries <= 0 {
		cfg.MaxCacheEntries = defaultMaxCacheEntries
	}
	if cfg.SubjectToken == nil {
		cfg.SubjectToken = bearerSubjectToken
	}

	var scopeList []string
	for _, s := range cfg.Scopes {
		if trimmed := strings.TrimSpace(s); trimmed != "" && !slices.Contains(scopeList, trimmed) {
			scopeList = append(scopeList, trimmed)
		}
	}
	slices.Sort(scopeList)
	scopesJoined := strings.Join(scopeList, " ")

	base := cfg.Base
	if base == nil {
		base = &http.Transport{
			MaxIdleConns:          32,
			IdleConnTimeout:       60 * time.Second,
			TLSHandshakeTimeout:   cfg.ExchangeTimeout,
			ResponseHeaderTimeout: cfg.ExchangeTimeout,
		}
	}
	client := &http.Client{
		Timeout:   cfg.ExchangeTimeout,
		Transport: base,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return errRedirectBlocked
		},
	}
	return &RoundTripper{
		cfg:            cfg,
		base:           base,
		exchangeClient: client,
		scopesJoined:   scopesJoined,
		cacheKeySuffix: "\x00" + strings.TrimSpace(cfg.Audience) + "\x00" + scopesJoined,
		cache:          map[string]cachedToken{},
		inflight:       map[string]*inflightCall{},
	}, nil
}

func bearerSubjectToken(r *http.Request) (string, error) {
	if r == nil {
		return "", ErrMissingSubjectToken
	}
	auth := r.Header.Get("Authorization")
	scheme, tok, ok := strings.Cut(auth, " ")
	if !ok || !strings.EqualFold(scheme, "Bearer") || strings.TrimSpace(tok) == "" {
		return "", ErrMissingSubjectToken
	}
	return strings.TrimSpace(tok), nil
}

func (rt *RoundTripper) cacheKey(subjectToken string) string {
	sum := sha256.Sum256([]byte(subjectToken))
	return hex.EncodeToString(sum[:]) + rt.cacheKeySuffix
}

func (rt *RoundTripper) sanitizeError(err error, secrets ...string) error {
	if err == nil {
		return nil
	}
	msg := err.Error()
	for _, s := range secrets {
		if s != "" {
			msg = strings.ReplaceAll(msg, s, "[REDACTED]")
		}
	}
	return fmt.Errorf("%w: %s", ErrExchangeFailed, msg)
}

func (rt *RoundTripper) exchange(ctx context.Context, subjectToken string) (string, error) {
	key := rt.cacheKey(subjectToken)
	now := clock.Effective(rt.cfg.Clock).Now()

	rt.mu.Lock()
	if entry, ok := rt.cache[key]; ok {
		if now.Before(entry.expiresAt) {
			tok := entry.accessToken
			rt.mu.Unlock()
			return tok, nil
		}
		delete(rt.cache, key)
	}
	if call, ok := rt.inflight[key]; ok {
		rt.mu.Unlock()
		select {
		case <-call.done:
			return call.token, call.err
		case <-ctx.Done():
			return "", ctx.Err()
		}
	}
	call := &inflightCall{done: make(chan struct{})}
	rt.inflight[key] = call
	rt.mu.Unlock()

	tok, ttl, err := rt.doExchange(ctx, subjectToken)
	if err == nil {
		exp := clock.Effective(rt.cfg.Clock).Now().Add(ttl - rt.cfg.ExpirySkew)
		rt.mu.Lock()
		if len(rt.cache) >= rt.cfg.MaxCacheEntries {
			for k := range rt.cache {
				delete(rt.cache, k)
				break
			}
		}
		rt.cache[key] = cachedToken{accessToken: tok, expiresAt: exp}
		call.token = tok
		delete(rt.inflight, key)
		close(call.done)
		rt.mu.Unlock()
		return tok, nil
	}
	rt.mu.Lock()
	call.err = err
	delete(rt.inflight, key)
	close(call.done)
	rt.mu.Unlock()
	return "", err
}

func (rt *RoundTripper) doExchange(ctx context.Context, subjectToken string) (string, time.Duration, error) {
	form := url.Values{}
	form.Set("grant_type", grantTypeTokenExchange)
	form.Set("subject_token", subjectToken)
	form.Set("subject_token_type", rt.cfg.SubjectTokenType)
	form.Set("requested_token_type", rt.cfg.RequestedTokenType)
	if rt.cfg.Audience != "" {
		form.Set("audience", rt.cfg.Audience)
	}
	if rt.scopesJoined != "" {
		form.Set("scope", rt.scopesJoined)
	}
	if rt.cfg.Resource != "" {
		form.Set("resource", rt.cfg.Resource)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, rt.cfg.TokenEndpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return "", 0, rt.sanitizeError(err, subjectToken, rt.cfg.ClientSecret)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	if rt.cfg.ClientID != "" {
		req.SetBasicAuth(rt.cfg.ClientID, rt.cfg.ClientSecret)
	}

	resp, err := rt.exchangeClient.Do(req)
	if err != nil {
		return "", 0, rt.sanitizeError(err, subjectToken, rt.cfg.ClientSecret)
	}
	defer func() { _ = resp.Body.Close() }()

	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes+1))
	if err != nil || len(raw) > maxResponseBytes {
		return "", 0, fmt.Errorf("%w: unreadable exchange response", ErrExchangeFailed)
	}
	if resp.StatusCode != http.StatusOK {
		return "", 0, fmt.Errorf("%w: token endpoint returned status %d", ErrExchangeFailed, resp.StatusCode)
	}
	var payload struct {
		AccessToken string `json:"access_token"`
		ExpiresIn   int64  `json:"expires_in"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil {
		return "", 0, rt.sanitizeError(err, subjectToken, rt.cfg.ClientSecret)
	}
	if strings.TrimSpace(payload.AccessToken) == "" || payload.ExpiresIn <= 0 {
		return "", 0, fmt.Errorf("%w: missing access_token or expires_in", ErrExchangeFailed)
	}
	return payload.AccessToken, time.Duration(payload.ExpiresIn) * time.Second, nil
}

// RoundTrip replaces the outbound Authorization header with an exchanged token.
// Failures are strictly fail-closed: the original subject token is never forwarded.
func (rt *RoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	if rt == nil || req == nil {
		return nil, ErrInvalidConfig
	}
	subjectToken, err := rt.cfg.SubjectToken(req)
	if err != nil || strings.TrimSpace(subjectToken) == "" {
		return nil, ErrMissingSubjectToken
	}
	exchanged, err := rt.exchange(req.Context(), subjectToken)
	if err != nil {
		return nil, err
	}
	outReq := req.Clone(req.Context())
	outReq.Header.Set("Authorization", "Bearer "+exchanged)
	return rt.base.RoundTrip(outReq)
}
