package http

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/security/identity"
	"github.com/pangolin-framework/pangolin/security/scope"
	"github.com/pangolin-framework/pangolin/tenancy"
)

type validatingDTO struct {
	Name string `json:"name"`
	Opt  *int   `json:"opt,omitempty"`
}

func (d *validatingDTO) Validate() error {
	if strings.TrimSpace(d.Name) == "" {
		return errors.New("name required")
	}
	return nil
}

type nestedDTO struct {
	Items []map[string]any `json:"items"`
	Meta  map[string]any   `json:"meta"`
}

type nilReturningDTO struct {
	Value string
}

func (n *nilReturningDTO) UnmarshalJSON(_ []byte) error { return nil }

type stubManager struct {
	active bool
	modes  []uow.AccessMode
	mu     sync.Mutex
}

func (m *stubManager) Within(ctx context.Context, opts uow.Options, cb func(context.Context) error) error {
	m.mu.Lock()
	m.modes = append(m.modes, opts.Mode)
	m.mu.Unlock()
	return cb(ctx)
}

func (m *stubManager) Current(context.Context) (uow.Scope, bool) {
	if m.active {
		return nil, true
	}
	return nil, false
}

type staticSingleTenantVerifier struct{ tenant string }

func (staticSingleTenantVerifier) Kind() string { return identity.BearerKind }
func (v staticSingleTenantVerifier) Verify(_ context.Context, c identity.Credential) (identity.Result, error) {
	if c.Value != "good" {
		return identity.Result{}, identity.ErrUnauthenticated
	}
	return identity.Result{
		Status:    identity.StatusAuthenticated,
		Principal: scope.PrincipalRef{Kind: identity.PrincipalUser, ID: "u1"},
		Tenant:    v.tenant,
		Method:    identity.MethodJWT,
	}, nil
}

func TestClientResolverHardeningAndAdversarialHeaders(t *testing.T) {
	// Reject zone IDs in trusted proxy config (single IP and CIDR).
	for _, bad := range []string{"fe80::1%eth0", "fe80::1%eth0/64"} {
		if _, err := NewClientResolver([]string{bad}); !errors.Is(err, ErrInvalidProxyConfig) {
			t.Fatalf("expected ErrInvalidProxyConfig for %q, got %v", bad, err)
		}
	}

	// Unmap IPv4-mapped IPv6 CIDRs and single IPs, plus link-local IPv6.
	resolver, err := NewClientResolver(
		[]string{"::ffff:10.0.0.0/104", "::ffff:127.0.0.1", "fe80::1"},
		WithTrustForwardedHost(true),
		WithTrustForwardedProto(true),
		WithTrustXRealIP(true),
	)
	if err != nil {
		t.Fatalf("NewClientResolver: %v", err)
	}

	// 1. IPv4-mapped IPv6 CIDR matches both IPv4 and IPv4-mapped IPv6 RemoteAddr.
	for _, ra := range []string{"10.42.1.2:443", "[::ffff:10.42.1.2]:443", "127.0.0.1:8080"} {
		req := httptest.NewRequest(http.MethodGet, "http://internal/", nil)
		req.RemoteAddr = ra
		req.Header.Set("X-Forwarded-For", "::ffff:203.0.113.5")
		info := resolver.Resolve(req)
		if !info.Trusted || info.IP.String() != "203.0.113.5" {
			t.Fatalf("RemoteAddr=%q -> %+v", ra, info)
		}
	}

	// 2. RemoteAddr with IPv6 zone ID strips zone cleanly; forwarded headers with zone IDs are rejected.
	for _, ra := range []string{"[fe80::1%eth0]:8443", "[fe80::1%eth0]", "fe80::1%eth0"} {
		req := httptest.NewRequest(http.MethodGet, "http://internal/", nil)
		req.RemoteAddr = ra
		req.Header.Set("X-Forwarded-For", "[2001:db8::9]:12345")
		info := resolver.Resolve(req)
		if !info.Trusted || info.DirectIP.String() != "fe80::1" || info.IP.String() != "2001:db8::9" {
			t.Fatalf("zone RemoteAddr=%q -> %+v", ra, info)
		}
	}
	for _, zoned := range []string{"fe80::2%eth0", "[fe80::2%eth0]", "[fe80::2%eth0]:443"} {
		req := httptest.NewRequest(http.MethodGet, "http://internal/", nil)
		req.RemoteAddr = "10.1.2.3:443"
		req.Header.Set("X-Forwarded-For", zoned)
		req.Header.Set("X-Forwarded-Proto", "https")
		req.Header.Set("X-Forwarded-Host", "api.example.com")
		info := resolver.Resolve(req)
		if info.Trusted || info.IP.String() != "10.1.2.3" || info.Scheme != "http" || info.Host != "internal" {
			t.Fatalf("zoned XFF %q must fail closed without applying proto/host: %+v", zoned, info)
		}
	}

	// 3. Blank / comma-only / empty-segment XFF must fail closed and NEVER fall back to X-Real-IP or apply Scheme/Host.
	for _, xff := range []string{"", "   ", ",", " , ", "203.0.113.1, ", ", 203.0.113.1", "203.0.113.1,,10.0.0.1"} {
		req := httptest.NewRequest(http.MethodGet, "http://internal/", nil)
		req.RemoteAddr = "10.1.2.3:443"
		req.Header.Add("X-Forwarded-For", xff)
		req.Header.Set("X-Real-IP", "203.0.113.77")
		req.Header.Set("X-Forwarded-Proto", "https")
		req.Header.Set("X-Forwarded-Host", "api.example.com")
		info := resolver.Resolve(req)
		if info.Trusted || info.IP.String() != "10.1.2.3" || info.Scheme != "http" || info.Host != "internal" {
			t.Fatalf("blank/malformed XFF %q leaked fallback or proto/host: %+v", xff, info)
		}
	}

	// 4. Conflicting duplicate X-Real-IP fails closed; identical duplicate X-Real-IP succeeds.
	reqConflictXReal := httptest.NewRequest(http.MethodGet, "http://internal/", nil)
	reqConflictXReal.RemoteAddr = "10.1.2.3:443"
	reqConflictXReal.Header.Add("X-Real-IP", "203.0.113.1")
	reqConflictXReal.Header.Add("X-Real-IP", "203.0.113.2")
	reqConflictXReal.Header.Set("X-Forwarded-Proto", "https")
	reqConflictXReal.Header.Set("X-Forwarded-Host", "api.example.com")
	if info := resolver.Resolve(reqConflictXReal); info.Trusted || info.IP.String() != "10.1.2.3" || info.Scheme != "http" || info.Host != "internal" {
		t.Fatalf("conflicting X-Real-IP must fail closed: %+v", info)
	}

	reqDupXReal := httptest.NewRequest(http.MethodGet, "http://internal/", nil)
	reqDupXReal.RemoteAddr = "10.1.2.3:443"
	reqDupXReal.Header.Add("X-Real-IP", "203.0.113.1")
	reqDupXReal.Header.Add("X-Real-IP", "203.0.113.1:9000")
	if info := resolver.Resolve(reqDupXReal); !info.Trusted || info.IP.String() != "203.0.113.1" {
		t.Fatalf("consistent duplicate X-Real-IP failed: %+v", info)
	}

	reqBadXReal := httptest.NewRequest(http.MethodGet, "http://internal/", nil)
	reqBadXReal.RemoteAddr = "10.1.2.3:443"
	reqBadXReal.Header.Add("X-Real-IP", "203.0.113.1")
	reqBadXReal.Header.Add("X-Real-IP", "")
	if info := resolver.Resolve(reqBadXReal); info.Trusted || info.IP.String() != "10.1.2.3" {
		t.Fatalf("blank second X-Real-IP must fail closed: %+v", info)
	}

	// 5. parseIPToken balanced brackets and optional :port cases.
	for _, valid := range []string{"[2001:db8::1]", "[2001:db8::1]:443", "203.0.113.5:8080", "2001:db8::1", "203.0.113.5"} {
		if _, err := parseIPToken(valid); err != nil {
			t.Fatalf("parseIPToken(%q) unexpected error: %v", valid, err)
		}
	}
	for _, invalid := range []string{
		"", "[[::1]]", "[::1", "::1]", "[127.0.0.1]", "[::1]:0", "[::1]:080", "[::1]:65536",
		"[::1]:abc", "[::1]:", "203.0.113.5:0", "203.0.113.5:080", "203.0.113.5:70000",
		"203.0.113.5:abc", "203.0.113.5:", "fe80::1%eth0", "203.0.113.1, 203.0.113.2",
	} {
		if _, err := parseIPToken(invalid); err == nil {
			t.Fatalf("parseIPToken(%q) expected error", invalid)
		}
	}

	// 6. X-Forwarded-Proto multi-header consistency & validation.
	reqProtoOK := httptest.NewRequest(http.MethodGet, "http://internal/", nil)
	reqProtoOK.RemoteAddr = "10.1.2.3:443"
	reqProtoOK.Header.Set("X-Forwarded-For", "203.0.113.10")
	reqProtoOK.Header.Add("X-Forwarded-Proto", "HTTPS")
	reqProtoOK.Header.Add("X-Forwarded-Proto", "https")
	if info := resolver.Resolve(reqProtoOK); info.Scheme != "https" {
		t.Fatalf("consistent duplicate X-Forwarded-Proto failed: %+v", info)
	}
	for _, protos := range [][]string{{"https", "http"}, {"ftp"}, {"https, bogus"}, {""}} {
		req := httptest.NewRequest(http.MethodGet, "http://internal/", nil)
		req.RemoteAddr = "10.1.2.3:443"
		req.Header.Set("X-Forwarded-For", "203.0.113.10")
		for _, p := range protos {
			req.Header.Add("X-Forwarded-Proto", p)
		}
		if info := resolver.Resolve(req); info.Scheme != "http" {
			t.Fatalf("invalid/conflicting X-Forwarded-Proto %v honored: %+v", protos, info)
		}
	}

	// 7. X-Forwarded-Host RFC 3986 validation & multi-header conflict rejection.
	for _, validHost := range []string{
		"api.example.com", "API.Example.COM:8443", "localhost:3000", "127.0.0.1:8080",
		"127.0.0.1", "[2001:db8::1]", "[2001:db8::1]:8443", "sub.123.example.com",
	} {
		req := httptest.NewRequest(http.MethodGet, "http://internal/", nil)
		req.RemoteAddr = "10.1.2.3:443"
		req.Header.Set("X-Forwarded-For", "203.0.113.10")
		req.Header.Add("X-Forwarded-Host", validHost)
		req.Header.Add("X-Forwarded-Host", strings.ToLower(validHost))
		if info := resolver.Resolve(req); info.Host != strings.ToLower(validHost) {
			t.Fatalf("valid X-Forwarded-Host %q rejected: %+v", validHost, info)
		}
	}
	invalidHosts := []string{
		"", "user@evil.com", "evil.com/path", "evil.com?q=1", "evil.com#frag",
		"evil.com\\x", "bad host.com", "evil\t.com", "evil.com\x00", "evil.com:0", "evil.com:080",
		"evil.com:65536", "evil.com:", ":443", "[127.0.0.1]", "[::1%eth0]",
		"[::1", "::1]", "[[::1]]", "[::1]:0", "[::1]:abc", "a:b:c",
		".example.com", "example.com.", "a..b.com", "-bad.com", "bad-.com",
		"a_b.example.com", "123.456.789.012", "example.123",
		strings.Repeat("a", 64) + ".com",
		strings.Repeat("a.", 135) + "com",
	}
	for _, badHost := range invalidHosts {
		req := httptest.NewRequest(http.MethodGet, "http://internal/", nil)
		req.RemoteAddr = "10.1.2.3:443"
		req.Header.Set("X-Forwarded-For", "203.0.113.10")
		req.Header.Set("X-Forwarded-Host", badHost)
		if info := resolver.Resolve(req); info.Host != "internal" {
			t.Fatalf("invalid X-Forwarded-Host %q honored: %+v", badHost, info)
		}
	}
	// Conflicting X-Forwarded-Host header lines fail closed.
	reqConflictHost := httptest.NewRequest(http.MethodGet, "http://internal/", nil)
	reqConflictHost.RemoteAddr = "10.1.2.3:443"
	reqConflictHost.Header.Set("X-Forwarded-For", "203.0.113.10")
	reqConflictHost.Header.Add("X-Forwarded-Host", "a.example.com")
	reqConflictHost.Header.Add("X-Forwarded-Host", "b.example.com")
	if info := resolver.Resolve(reqConflictHost); info.Host != "internal" {
		t.Fatalf("conflicting X-Forwarded-Host honored: %+v", info)
	}

	// 8. SecurityHeaders typed-nil next & HSTS must not be emitted when ClientInfo.Trusted is false.
	var typedNilHandler *http.ServeMux
	rrTypedNil := httptest.NewRecorder()
	SecurityHeaders(DefaultSecurityHeadersConfig())(typedNilHandler).ServeHTTP(rrTypedNil, httptest.NewRequest(http.MethodGet, "/", nil))
	if rrTypedNil.Code != http.StatusNotFound {
		t.Fatalf("SecurityHeaders(typedNil) = %d, want 404", rrTypedNil.Code)
	}
	if isHTTPSRequest(nil) {
		t.Fatal("isHTTPSRequest(nil) must be false")
	}
	// Trusted proxy with NO XFF/X-Real-IP has Trusted=false, so HSTS is not emitted even with X-Forwarded-Proto=https.
	secWithProxy := ClientMiddleware(resolver)(SecurityHeaders(DefaultSecurityHeadersConfig())(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})))
	reqNoClientIP := httptest.NewRequest(http.MethodGet, "http://internal/", nil)
	reqNoClientIP.RemoteAddr = "10.1.2.3:443"
	reqNoClientIP.Header.Set("X-Forwarded-Proto", "https")
	rrNoClientIP := httptest.NewRecorder()
	secWithProxy.ServeHTTP(rrNoClientIP, reqNoClientIP)
	if rrNoClientIP.Header().Get("Strict-Transport-Security") != "" {
		t.Fatalf("HSTS emitted without trusted client IP: %q", rrNoClientIP.Header().Get("Strict-Transport-Security"))
	}
}

func TestEndpointsPipelineAndResponseHardening(t *testing.T) {
	// 1. decodeStrictJSON rejects null (including pointer DTOs that would bypass Validate) and duplicate/case-colliding keys.
	for _, raw := range []string{"null", "  null  ", "", "   ", `{"name":"a"}{"name":"b"}`, `{"name":"a","name":"b"}`, `{"name":"a","NAME":"b"}`} {
		if _, err := decodeStrictJSON[*validatingDTO]([]byte(raw)); err == nil {
			t.Fatalf("decodeStrictJSON[*validatingDTO](%q) expected error", raw)
		}
		if _, err := decodeStrictJSON[validatingDTO]([]byte(raw)); err == nil {
			t.Fatalf("decodeStrictJSON[validatingDTO](%q) expected error", raw)
		}
	}
	// Unicode SimpleFold collision: 'k' (U+006B) and Kelvin sign 'K' (U+212A).
	if _, err := decodeStrictJSON[map[string]int]([]byte("{\"k\":1,\"\u212A\":2}")); err == nil {
		t.Fatal("expected Unicode SimpleFold key collision error")
	}
	// Nested object duplicate key rejected; distinct array objects with same keys accepted.
	if _, err := decodeStrictJSON[nestedDTO]([]byte(`{"meta":{"a":1,"A":2}}`)); err == nil {
		t.Fatal("expected nested case-colliding key error")
	}
	if _, err := decodeStrictJSON[nestedDTO]([]byte(`{"items":[{"id":1,"sub":[1,2]},{"id":2,"sub":null}],"meta":{"ok":true}}`)); err != nil {
		t.Fatalf("valid nested JSON rejected: %v", err)
	}
	// Pointer DTO runs Validate() and rejects empty name with 422.
	if _, err := decodeStrictJSON[*validatingDTO]([]byte(`{"name":"   "}`)); err == nil {
		t.Fatal("expected Validate() failure for pointer DTO")
	}
	if got, err := decodeStrictJSON[*validatingDTO]([]byte(`{"name":"ok","opt":null}`)); err != nil || got == nil || got.Name != "ok" {
		t.Fatalf("valid pointer DTO failed: got=%+v err=%v", got, err)
	}
	// Rejects nil pointer even when UnmarshalJSON succeeds without allocating.
	if _, err := decodeStrictJSON[*nilReturningDTO]([]byte(`null`)); err == nil {
		t.Fatal("expected error for null nilReturningDTO")
	}

	// 2. Typed-nil Manager / ctx guards across NewEndpoints, NewPipeline, Command, StreamOperation.
	var typedNilMgr *stubManager
	var typedNilCtx *context.Context
	_ = typedNilCtx
	if _, err := NewEndpoints(EndpointConfig{
		Timeout:       time.Second,
		MaxBodyBytes:  1024,
		Manager:       typedNilMgr,
		Authenticate:  func(ctx context.Context, _ string) (context.Context, error) { return ctx, nil },
		ResolveTenant: func(ctx context.Context, _ *http.Request) (context.Context, error) { return ctx, nil },
		ResolveScope:  func(ctx context.Context, _ *http.Request) (context.Context, error) { return ctx, nil },
	}); !errors.Is(err, uow.ErrOptionsInvalid) {
		t.Fatalf("NewEndpoints(typedNilMgr) = %v", err)
	}
	if _, err := NewPipeline(PipelineOptions{
		Timeout:       time.Second,
		MaxBodyBytes:  1024,
		Manager:       typedNilMgr,
		Authenticate:  func(ctx context.Context, _ string) (context.Context, error) { return ctx, nil },
		ResolveTenant: func(ctx context.Context, _ *http.Request) (context.Context, error) { return ctx, nil },
		ResolveScope:  func(ctx context.Context, _ *http.Request) (context.Context, error) { return ctx, nil },
		Entry:         func(context.Context) error { return nil },
		Decode:        func([]byte) (any, error) { return nil, nil },
		Work:          func(context.Context, any) (any, error) { return nil, nil },
	}); !errors.Is(err, uow.ErrOptionsInvalid) {
		t.Fatalf("NewPipeline(typedNilMgr) = %v", err)
	}
	rrCmdNil := httptest.NewRecorder()
	Command(typedNilMgr, func(context.Context) (any, error) { return "ok", nil }).ServeHTTP(rrCmdNil, httptest.NewRequest(http.MethodPost, "/", nil))
	if rrCmdNil.Code != http.StatusInternalServerError {
		t.Fatalf("Command(typedNilMgr) status = %d", rrCmdNil.Code)
	}
	if err := StreamOperation(context.Background(), typedNilMgr, func(context.Context) error { return nil }); !errors.Is(err, uow.ErrOptionsInvalid) {
		t.Fatalf("StreamOperation(typedNilMgr) = %v", err)
	}
	type nilCtxType struct{ context.Context }
	var typedNilContext *nilCtxType
	if err := StreamOperation(typedNilContext, &stubManager{}, func(context.Context) error { return nil }); !errors.Is(err, uow.ErrOptionsInvalid) {
		t.Fatalf("StreamOperation(typedNilCtx) = %v", err)
	}

	// 3. WithIdempotencyHeader duplicate rejection + whitespace trimming + QueryEndpoint/Pipeline active UOW & nil body.
	mgr := &stubManager{}
	var lastRejected error
	ep, err := NewEndpoints(EndpointConfig{
		Timeout:       time.Second,
		MaxBodyBytes:  1024,
		Manager:       mgr,
		Authenticate:  func(ctx context.Context, _ string) (context.Context, error) { return ctx, nil },
		ResolveTenant: func(ctx context.Context, _ *http.Request) (context.Context, error) { return ctx, nil },
		ResolveScope:  func(ctx context.Context, _ *http.Request) (context.Context, error) { return ctx, nil },
		Authorize:     func(context.Context, string) error { return nil },
		Rejected:      func(_ context.Context, err error) { lastRejected = err },
	})
	if err != nil {
		t.Fatal(err)
	}
	var gotKey string
	cmdHandler, err := CommandEndpoint(ep, func(_ context.Context, in Input[validatingDTO]) (map[string]string, error) {
		gotKey = in.IdempotencyKey
		return map[string]string{"name": in.Body.Name, "key": in.IdempotencyKey}, nil
	}, WithPermission("items.write"), WithIdempotencyHeader("  Idempotency-Key  ", false))
	if err != nil {
		t.Fatal(err)
	}
	// Duplicate optional Idempotency-Key rejected with 400.
	reqDupIdem := httptest.NewRequest(http.MethodPost, "/items", bytes.NewBufferString(`{"name":"book"}`))
	reqDupIdem.Header.Set("Authorization", "Bearer tok")
	reqDupIdem.Header.Add("Idempotency-Key", "k1")
	reqDupIdem.Header.Add("Idempotency-Key", "k2")
	rrDupIdem := httptest.NewRecorder()
	cmdHandler.ServeHTTP(rrDupIdem, reqDupIdem)
	if rrDupIdem.Code != http.StatusBadRequest {
		t.Fatalf("duplicate Idempotency-Key = %d, want 400", rrDupIdem.Code)
	}
	// Trimmed Idempotency-Key accepted.
	reqTrimIdem := httptest.NewRequest(http.MethodPost, "/items", bytes.NewBufferString(`{"name":"book"}`))
	reqTrimIdem.Header.Set("Authorization", "Bearer tok")
	reqTrimIdem.Header.Set("Idempotency-Key", "  key-42  ")
	rrTrimIdem := httptest.NewRecorder()
	cmdHandler.ServeHTTP(rrTrimIdem, reqTrimIdem)
	if rrTrimIdem.Code != http.StatusOK || gotKey != "key-42" {
		t.Fatalf("trimmed Idempotency-Key: code=%d key=%q", rrTrimIdem.Code, gotKey)
	}

	// QueryEndpoint uses application.Query (ReadOnly) and rejects surrounding active UOW.
	queryHandler, err := QueryEndpoint(ep, func(_ context.Context, _ QueryInput) (map[string]string, error) {
		return map[string]string{"ok": "yes"}, nil
	}, WithPermission("items.read"))
	if err != nil {
		t.Fatal(err)
	}
	reqQ := httptest.NewRequest(http.MethodGet, "/items", nil)
	reqQ.Body = nil
	reqQ.Header.Set("Authorization", "Bearer tok")
	rrQ := httptest.NewRecorder()
	queryHandler.ServeHTTP(rrQ, reqQ)
	if rrQ.Code != http.StatusOK {
		t.Fatalf("QueryEndpoint nil body = %d", rrQ.Code)
	}
	if len(mgr.modes) < 2 || mgr.modes[len(mgr.modes)-1] != uow.ReadOnly {
		t.Fatalf("expected ReadOnly mode for QueryEndpoint, got %v", mgr.modes)
	}

	// Active UOW rejected by QueryEndpoint, CommandEndpoint, and ReadOnly Pipeline with uow.ErrBusy.
	mgr.active = true
	modesBefore := len(mgr.modes)
	lastRejected = nil
	rrQBusy := httptest.NewRecorder()
	queryHandler.ServeHTTP(rrQBusy, reqQ)
	if rrQBusy.Code != http.StatusInternalServerError || !errors.Is(lastRejected, uow.ErrBusy) || len(mgr.modes) != modesBefore {
		t.Fatalf("QueryEndpoint active UOW: code=%d err=%v modes=%d", rrQBusy.Code, lastRejected, len(mgr.modes))
	}
	lastRejected = nil
	reqCmdBusy := httptest.NewRequest(http.MethodPost, "/items", bytes.NewBufferString(`{"name":"book"}`))
	reqCmdBusy.Header.Set("Authorization", "Bearer tok")
	rrCBusy := httptest.NewRecorder()
	cmdHandler.ServeHTTP(rrCBusy, reqCmdBusy)
	if rrCBusy.Code != http.StatusInternalServerError || !errors.Is(lastRejected, uow.ErrBusy) || len(mgr.modes) != modesBefore {
		t.Fatalf("CommandEndpoint active UOW: code=%d err=%v modes=%d", rrCBusy.Code, lastRejected, len(mgr.modes))
	}

	// Pipeline.ServeHTTP with r.Body == nil and active UOW check.
	pipe, err := NewPipeline(PipelineOptions{
		Timeout:       time.Second,
		MaxBodyBytes:  1024,
		Manager:       mgr,
		ReadOnly:      true,
		Authenticate:  func(ctx context.Context, _ string) (context.Context, error) { return ctx, nil },
		ResolveTenant: func(ctx context.Context, _ *http.Request) (context.Context, error) { return ctx, nil },
		ResolveScope:  func(ctx context.Context, _ *http.Request) (context.Context, error) { return ctx, nil },
		Entry:         func(context.Context) error { return nil },
		Decode:        func(raw []byte) (any, error) { return len(raw), nil },
		Work:          func(_ context.Context, dto any) (any, error) { return map[string]any{"len": dto}, nil },
		Rejected:      func(_ context.Context, err error) { lastRejected = err },
	})
	if err != nil {
		t.Fatal(err)
	}
	reqPipe := httptest.NewRequest(http.MethodGet, "/p", nil)
	reqPipe.Body = nil
	reqPipe.Header.Set("Authorization", "Bearer tok")
	lastRejected = nil
	rrPipeBusy := httptest.NewRecorder()
	pipe.ServeHTTP(rrPipeBusy, reqPipe)
	if rrPipeBusy.Code != http.StatusInternalServerError || !errors.Is(lastRejected, uow.ErrBusy) || len(mgr.modes) != modesBefore {
		t.Fatalf("Pipeline active UOW: code=%d err=%v modes=%d", rrPipeBusy.Code, lastRejected, len(mgr.modes))
	}
	mgr.active = false
	rrPipeOK := httptest.NewRecorder()
	pipe.ServeHTTP(rrPipeOK, reqPipe)
	if rrPipeOK.Code != http.StatusOK {
		t.Fatalf("Pipeline nil body = %d body=%s", rrPipeOK.Code, rrPipeOK.Body.String())
	}
}

func TestSingleTenantDuplicateHeadersFailClosed(t *testing.T) {
	authPipe, err := identity.NewPipeline(staticSingleTenantVerifier{tenant: tenancy.DefaultHostTenantID})
	if err != nil {
		t.Fatal(err)
	}
	st, err := tenancy.NewSingleTenant(tenancy.SingleTenantOptions{
		Identity:   identity.Identity,
		Permission: func(context.Context, scope.ScopeBinding, string) error { return nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	rt, rs := SingleTenantResolvers(st)
	authedCtx, err := authPipe.AuthenticateCredential(context.Background(), identity.Credential{Kind: identity.BearerKind, Value: "good"})
	if err != nil {
		t.Fatal(err)
	}

	// Duplicate X-Tenant-ID (even matching values) fails closed.
	reqDupTenant := httptest.NewRequest(http.MethodGet, "/", nil)
	reqDupTenant.Header.Add("X-Tenant-ID", tenancy.DefaultHostTenantID)
	reqDupTenant.Header.Add("X-Tenant-ID", tenancy.DefaultHostTenantID)
	if _, err := rt(authedCtx, reqDupTenant); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("duplicate X-Tenant-ID = %v, want ErrDenied", err)
	}

	// Duplicate X-Scope-Kind fails closed.
	reqDupKind := httptest.NewRequest(http.MethodGet, "/", nil)
	reqDupKind.Header.Add("X-Scope-Kind", "tenant")
	reqDupKind.Header.Add("X-Scope-Kind", "tenant")
	if _, err := rs(authedCtx, reqDupKind); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("duplicate X-Scope-Kind = %v, want ErrDenied", err)
	}

	// Duplicate X-Scope-ID fails closed.
	reqDupID := httptest.NewRequest(http.MethodGet, "/", nil)
	reqDupID.Header.Add("X-Scope-ID", tenancy.DefaultHostTenantID)
	reqDupID.Header.Add("X-Scope-ID", tenancy.DefaultHostTenantID)
	if _, err := rs(authedCtx, reqDupID); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("duplicate X-Scope-ID = %v, want ErrDenied", err)
	}

	// Single whitespace-padded valid headers succeed.
	reqValid := httptest.NewRequest(http.MethodGet, "/", nil)
	reqValid.Header.Set("X-Tenant-ID", "  "+tenancy.DefaultHostTenantID+"  ")
	reqValid.Header.Set("X-Scope-Kind", " tenant ")
	reqValid.Header.Set("X-Scope-ID", " "+tenancy.DefaultHostTenantID+" ")
	tCtx, err := rt(authedCtx, reqValid)
	if err != nil {
		t.Fatalf("valid single X-Tenant-ID failed: %v", err)
	}
	if _, err := rs(tCtx, reqValid); err != nil {
		t.Fatalf("valid single X-Scope headers failed: %v", err)
	}
}

func TestVersionedRouterHardeningAndDefensiveCloning(t *testing.T) {
	router := NewVersionedRouter()
	okHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusOK) })

	// Invalid pattern characters in prefix rejected.
	for _, badPrefix := range []string{"/api/v1?x=1", "/api/v1#frag", "/api/v1 bad", "/api/v1\x00", `/api/v1\x`} {
		if _, err := router.Group(APIVersion{Name: "v1", Prefix: badPrefix}); !errors.Is(err, ErrInvalidVersion) {
			t.Fatalf("bad prefix %q = %v, want ErrInvalidVersion", badPrefix, err)
		}
	}

	depAt := time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)
	sunsetAt := time.Date(2026, 12, 31, 0, 0, 0, 0, time.UTC)
	v1, err := router.Group(APIVersion{Name: "v1", DeprecatedAt: &depAt, SunsetAt: &sunsetAt})
	if err != nil {
		t.Fatal(err)
	}
	// Mutating caller's timestamps after Group must not affect stored APIVersion.
	depAt = time.Date(1999, 1, 1, 0, 0, 0, 0, time.UTC)
	sunsetAt = time.Date(1999, 1, 2, 0, 0, 0, 0, time.UTC)
	if got := v1.Version(); got.DeprecatedAt.Year() != 2026 || got.SunsetAt.Year() != 2026 {
		t.Fatalf("APIVersion timestamps mutated via caller pointer: %+v", got)
	}
	// Mutating returned pointer from Version() / Versions() must not mutate router state.
	gotVer := v1.Version()
	*gotVer.DeprecatedAt = time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC)
	if v1.Version().DeprecatedAt.Year() != 2026 {
		t.Fatal("Version() leaked internal DeprecatedAt pointer")
	}
	versions := router.Versions()
	*versions[0].SunsetAt = time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC)
	if router.Versions()[0].SunsetAt.Year() != 2026 {
		t.Fatal("Versions() leaked internal SunsetAt pointer")
	}
	var nilGroup *VersionGroup
	if nilGroup.Version().Name != "" {
		t.Fatal("nil VersionGroup.Version() must return zero value")
	}

	// Typed-nil handler rejected by Handle and safely ignored by HandleUnversioned.
	var typedNilHandler *http.ServeMux
	if err := v1.Handle(http.MethodGet, "/typed-nil", typedNilHandler); !errors.Is(err, ErrInvalidVersion) {
		t.Fatalf("typed-nil handler = %v, want ErrInvalidVersion", err)
	}
	router.HandleUnversioned("GET /typed-nil-unv", typedNilHandler)
	// HandleUnversioned recovers ServeMux syntax panics without crashing.
	router.HandleUnversioned("GET /{bad", okHandler)

	// Invalid route path chars and ServeMux syntax/conflict panics convert into ErrInvalidVersion.
	if err := v1.Handle(http.MethodGet, "/items?q=1", okHandler); !errors.Is(err, ErrInvalidVersion) {
		t.Fatalf("invalid route path = %v", err)
	}
	if err := v1.Handle(http.MethodGet, "/items/{bad", okHandler); !errors.Is(err, ErrInvalidVersion) {
		t.Fatalf("mux syntax panic = %v, want ErrInvalidVersion", err)
	}
	tags := []string{"books"}
	routeDep := time.Date(2026, 7, 1, 0, 0, 0, 0, time.UTC)
	if err := v1.Handle(http.MethodGet, "/items/{id}", okHandler, RouteMeta{Tags: tags, DeprecatedAt: &routeDep}); err != nil {
		t.Fatalf("Handle /items/{id}: %v", err)
	}
	// Wildcard conflict with /items/{id} must return ErrInvalidVersion without polluting Routes().
	if err := v1.Handle(http.MethodGet, "/items/{other}", okHandler); !errors.Is(err, ErrInvalidVersion) {
		t.Fatalf("mux conflict panic = %v, want ErrInvalidVersion", err)
	}
	// Defensive cloning of RouteMeta.Tags and *time.Time on input and Routes() output.
	tags[0] = "mutated"
	routeDep = time.Date(1990, 1, 1, 0, 0, 0, 0, time.UTC)
	routes := router.Routes("v1")
	if len(routes) != 1 || routes[0].Meta.Tags[0] != "books" || routes[0].Meta.DeprecatedAt.Year() != 2026 {
		t.Fatalf("RouteMeta mutated through caller slice/pointer: %+v", routes)
	}
	routes[0].Meta.Tags[0] = "mutated-out"
	*routes[0].Meta.DeprecatedAt = time.Date(1991, 1, 1, 0, 0, 0, 0, time.UTC)
	routes2 := router.Routes("v1")
	if routes2[0].Meta.Tags[0] != "books" || routes2[0].Meta.DeprecatedAt.Year() != 2026 {
		t.Fatalf("Routes() leaked internal slice/pointer: %+v", routes2)
	}
}

func TestSPAHandlerHardeningAndPrefixValidation(t *testing.T) {
	// Typed-nil FS rejected by NewSPAHandler.
	var typedNilFS *fstest.MapFS
	if _, err := NewSPAHandler(SPAConfig{FS: typedNilFS}); !errors.Is(err, ErrInvalidSPAConfig) {
		t.Fatalf("typed-nil FS = %v, want ErrInvalidSPAConfig", err)
	}

	baseFS := fstest.MapFS{
		"index.html": {Data: []byte("<html>spa</html>")},
	}
	// IndexFile with backslash or NUL rejected.
	for _, badIdx := range []string{`sub\index.html`, "index.html\x00"} {
		if _, err := NewSPAHandler(SPAConfig{FS: baseFS, IndexFile: badIdx}); !errors.Is(err, ErrInvalidSPAConfig) {
			t.Fatalf("bad IndexFile %q = %v, want ErrInvalidSPAConfig", badIdx, err)
		}
	}
	// APIPrefixes / ImmutablePrefixes validation errors.
	for _, badPrefix := range []string{"/", ".", "/..", "/api/../secret", `/api\x`, "/api\x00x"} {
		if _, err := NewSPAHandler(SPAConfig{FS: baseFS, APIPrefixes: []string{badPrefix}}); !errors.Is(err, ErrInvalidSPAConfig) {
			t.Fatalf("bad APIPrefix %q = %v, want ErrInvalidSPAConfig", badPrefix, err)
		}
		if _, err := NewSPAHandler(SPAConfig{FS: baseFS, ImmutablePrefixes: []string{badPrefix}}); !errors.Is(err, ErrInvalidSPAConfig) {
			t.Fatalf("bad ImmutablePrefix %q = %v, want ErrInvalidSPAConfig", badPrefix, err)
		}
	}

	// Normalized prefixes without leading slash and with redundant slashes work accurately.
	spa, err := NewSPAHandler(SPAConfig{
		FS:                baseFS,
		APIPrefixes:       []string{"api//v1/", "health"},
		ImmutablePrefixes: []string{"assets/"},
	})
	if err != nil {
		t.Fatalf("NewSPAHandler: %v", err)
	}
	for _, p := range []string{"/api/v1", "/api/v1/users", "/health", "/health/live", "/assets/missing.js"} {
		rr := httptest.NewRecorder()
		spa.ServeHTTP(rr, httptest.NewRequest(http.MethodGet, p, nil))
		if rr.Code != http.StatusNotFound {
			t.Fatalf("path %q = %d, want 404", p, rr.Code)
		}
	}
	// Backslash and NUL in request path fail closed with 404.
	for _, badPath := range []string{`/assets\app.js`, "/index.html\x00", "/a/../b"} {
		req := httptest.NewRequest(http.MethodGet, "/", nil)
		req.URL.Path = badPath
		rr := httptest.NewRecorder()
		spa.ServeHTTP(rr, req)
		if rr.Code != http.StatusNotFound {
			t.Fatalf("bad path %q = %d, want 404", badPath, rr.Code)
		}
	}
	// Nil handler and nil request return 404 without panic.
	var nilSPA *SPAHandler
	rrNil := httptest.NewRecorder()
	nilSPA.ServeHTTP(rrNil, httptest.NewRequest(http.MethodGet, "/", nil))
	if rrNil.Code != http.StatusNotFound {
		t.Fatalf("nil SPAHandler = %d, want 404", rrNil.Code)
	}
	rrNilReq := httptest.NewRecorder()
	spa.ServeHTTP(rrNilReq, nil)
	if rrNilReq.Code != http.StatusNotFound {
		t.Fatalf("nil request = %d, want 404", rrNilReq.Code)
	}
}

func TestTransportHTTPConcurrency(t *testing.T) {
	resolver, err := NewClientResolver([]string{"10.0.0.0/8"}, WithTrustForwardedHost(true))
	if err != nil {
		t.Fatal(err)
	}
	spa, err := NewSPAHandler(SPAConfig{
		FS: fstest.MapFS{
			"index.html":             {Data: []byte("<html>ok</html>")},
			"assets/app.deadbeef.js": {Data: []byte("console.log(1)")},
		},
		APIPrefixes: []string{"/api/"},
	})
	if err != nil {
		t.Fatal(err)
	}
	router := NewVersionedRouter()
	v1, err := router.Group(APIVersion{Name: "v1"})
	if err != nil {
		t.Fatal(err)
	}
	if err := v1.Handle(http.MethodGet, "/ping", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"ok":true}`))
	}), RouteMeta{Tags: []string{"health"}}); err != nil {
		t.Fatal(err)
	}

	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 25; j++ {
				req := httptest.NewRequest(http.MethodGet, "http://internal/", nil)
				req.RemoteAddr = "10.0.0.5:443"
				req.Header.Set("X-Forwarded-For", "203.0.113.10")
				req.Header.Set("X-Forwarded-Proto", "https")
				req.Header.Set("X-Forwarded-Host", "api.example.com:8443")
				info := resolver.Resolve(req)
				if !info.Trusted || info.IP.String() != "203.0.113.10" || info.Scheme != "https" || info.Host != "api.example.com:8443" {
					t.Errorf("concurrent Resolve mismatch: %+v", info)
				}

				if got, err := decodeStrictJSON[*validatingDTO]([]byte(`{"name":"ok"}`)); err != nil || got.Name != "ok" {
					t.Errorf("concurrent decodeStrictJSON: %+v %v", got, err)
				}

				rrSPA := httptest.NewRecorder()
				spa.ServeHTTP(rrSPA, httptest.NewRequest(http.MethodGet, "/assets/app.deadbeef.js", nil))
				if rrSPA.Code != http.StatusOK {
					t.Errorf("concurrent SPA code=%d", rrSPA.Code)
				}

				rrAPI := httptest.NewRecorder()
				router.ServeHTTP(rrAPI, httptest.NewRequest(http.MethodGet, "/api/v1/ping", nil))
				if rrAPI.Code != http.StatusOK {
					t.Errorf("concurrent router code=%d", rrAPI.Code)
				}
				var parsed map[string]bool
				if err := json.Unmarshal(rrAPI.Body.Bytes(), &parsed); err != nil || !parsed["ok"] {
					t.Errorf("concurrent router body=%q err=%v", rrAPI.Body.String(), err)
				}
			}
		}()
	}
	wg.Wait()
}
