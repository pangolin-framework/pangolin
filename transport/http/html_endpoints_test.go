package http

import (
	"context"
	"crypto/rand"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/di"
	"github.com/pangolin-framework/pangolin/kernel/module"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/security/identity"
)

type htmlAction interface {
	Run(context.Context, string) (string, error)
}

type htmlActionImpl struct {
	label string
}

func (a *htmlActionImpl) Run(ctx context.Context, v string) (string, error) {
	return a.label + ":" + v, nil
}

type htmlTestScope struct {
	di.Scope
	resolved any
	resolveE error
	closeE   error
	closed   int
	mu       sync.Mutex
}

func (s *htmlTestScope) Resolve(context.Context, di.Token) (any, error) {
	return s.resolved, s.resolveE
}

func (s *htmlTestScope) Close(context.Context) error {
	s.mu.Lock()
	s.closed++
	s.mu.Unlock()
	return s.closeE
}

type htmlReq struct {
	Title string `json:"title"`
}

func (r htmlReq) Validate() error {
	if strings.TrimSpace(r.Title) == "" {
		return errors.New("title required")
	}
	return nil
}

type errWriter struct {
	hdr        http.Header
	status     int
	writeErr   error
	writePanic bool
}

func (w *errWriter) Header() http.Header  { return w.hdr }
func (w *errWriter) WriteHeader(code int) { w.status = code }
func (w *errWriter) Write(p []byte) (int, error) {
	if w.writePanic {
		panic("writer-panic")
	}
	return 0, w.writeErr
}

func newHTMLEndpointFixture(t *testing.T, tx *transaction) *Endpoints {
	t.Helper()
	var steps []string
	var mu sync.Mutex
	ep := testEndpointFactory(t, true, &steps, &mu)
	ep.config.Manager = newManager(t, tx)
	return ep
}

func TestHTMLEndpointsConstructionGuards(t *testing.T) {
	ep := newHTMLEndpointFixture(t, &transaction{})
	noopQ := func(context.Context, QueryInput) (string, error) { return "ok", nil }
	noopC := func(context.Context, Input[htmlReq]) (string, error) { return "ok", nil }
	noopR := func(context.Context, string) ([]byte, error) { return []byte("ok"), nil }
	openS := func(context.Context) (di.Scope, error) { return &htmlTestScope{}, nil }

	// HTML-only options rejected on JSON endpoints.
	if _, err := QueryEndpoint(ep, noopQ, WithPermission("read"), WithMaxHTMLBytes(1024)); !errors.Is(err, uow.ErrOptionsInvalid) {
		t.Fatalf("expected ErrOptionsInvalid for WithMaxHTMLBytes on QueryEndpoint, got %v", err)
	}
	if _, err := CommandEndpoint(ep, noopC, WithPermission("write"), WithScopeCleanupTimeout(time.Second)); !errors.Is(err, uow.ErrOptionsInvalid) {
		t.Fatalf("expected ErrOptionsInvalid for WithScopeCleanupTimeout on CommandEndpoint, got %v", err)
	}
	if _, err := HTMLQueryEndpoint(ep, nil, noopR, WithPermission("read")); !errors.Is(err, uow.ErrOptionsInvalid) {
		t.Fatalf("expected nil handler error, got %v", err)
	}
	if _, err := HTMLQueryEndpoint(ep, noopQ, nil, WithPermission("read")); !errors.Is(err, uow.ErrOptionsInvalid) {
		t.Fatalf("expected nil render error, got %v", err)
	}
	if _, err := HTMLQueryEndpoint(ep, noopQ, nil, WithPermission("read"), WithStatus(http.StatusNoContent)); err != nil {
		t.Fatalf("204 should permit nil render, got %v", err)
	}
	if _, err := HTMLCommandEndpoint[htmlReq, string](ep, nil, noopR, WithPermission("write")); !errors.Is(err, uow.ErrOptionsInvalid) {
		t.Fatalf("expected nil command handler error, got %v", err)
	}
	if _, err := HTMLCommandEndpoint(ep, noopC, nil, WithPermission("write")); !errors.Is(err, uow.ErrOptionsInvalid) {
		t.Fatalf("expected nil command render error, got %v", err)
	}
	if _, err := HTMLCommandEndpoint(ep, noopC, noopR, WithPermission("write"), WithMaxHTMLBytes(0)); !errors.Is(err, uow.ErrOptionsInvalid) {
		t.Fatalf("expected invalid max html bytes, got %v", err)
	}
	if _, err := HTMLCommandEndpoint(ep, noopC, noopR, WithPermission("write"), WithScopeCleanupTimeout(0)); !errors.Is(err, uow.ErrOptionsInvalid) {
		t.Fatalf("expected invalid cleanup timeout, got %v", err)
	}
	if _, err := ScopedHTMLQueryEndpoint[htmlAction, string](ep, nil, func(context.Context, htmlAction, QueryInput) (string, error) { return "", nil }, noopR, WithPermission("read")); !errors.Is(err, uow.ErrOptionsInvalid) {
		t.Fatalf("expected nil openScope error, got %v", err)
	}
	if _, err := ScopedHTMLQueryEndpoint[htmlAction, string](ep, openS, func(context.Context, htmlAction, QueryInput) (string, error) { return "", nil }, nil, WithPermission("read")); !errors.Is(err, uow.ErrOptionsInvalid) {
		t.Fatalf("expected nil render error, got %v", err)
	}
	if _, err := ScopedHTMLCommandEndpoint[htmlAction, htmlReq, string](ep, nil, func(context.Context, htmlAction, Input[htmlReq]) (string, error) { return "", nil }, noopR, WithPermission("write")); !errors.Is(err, uow.ErrOptionsInvalid) {
		t.Fatalf("expected nil openScope error, got %v", err)
	}
	if _, err := ScopedHTMLCommandEndpoint[htmlAction, htmlReq, string](ep, openS, func(context.Context, htmlAction, Input[htmlReq]) (string, error) { return "", nil }, nil, WithPermission("write")); !errors.Is(err, uow.ErrOptionsInvalid) {
		t.Fatalf("expected nil render error, got %v", err)
	}
	// Verify module.Resolve helper compiles with ScopedHTML* contracts.
	_ = module.Contract[htmlAction]()
}

func TestHTMLQueryAndCommandLifecycleSemantics(t *testing.T) {
	tx := &transaction{}
	ep := newHTMLEndpointFixture(t, tx)
	var renderMode string
	render := func(_ context.Context, v string) ([]byte, error) {
		switch renderMode {
		case "error":
			return nil, errors.New("secret template leak")
		case "panic":
			panic("secret panic")
		case "big":
			return []byte(strings.Repeat("x", 64)), nil
		default:
			return []byte("<p>" + v + "</p>"), nil
		}
	}

	// Query: normal GET, HEAD, 204 skip render, render error NOT committed.
	q, err := HTMLQueryEndpoint(ep, func(c context.Context, _ QueryInput) (string, error) {
		s, ok := ep.config.Manager.Current(c)
		if !ok || s.Options().Mode != uow.ReadOnly {
			return "", errors.New("expected ReadOnly UOW")
		}
		return "hello", nil
	}, render, WithPermission("read"), WithMaxHTMLBytes(32))
	if err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest("GET", "/page", nil)
	r.Header.Set("Authorization", "Bearer good")
	w := httptest.NewRecorder()
	q.ServeHTTP(w, r)
	if w.Code != 200 || w.Header().Get("Content-Type") != "text/html; charset=utf-8" || w.Body.String() != "<p>hello</p>" {
		t.Fatalf("GET query got %d hdr=%v body=%q", w.Code, w.Header(), w.Body.String())
	}
	rh := httptest.NewRequest("HEAD", "/page", nil)
	rh.Header.Set("Authorization", "Bearer good")
	wh := httptest.NewRecorder()
	q.ServeHTTP(wh, rh)
	if wh.Code != 200 || wh.Body.Len() != 0 {
		t.Fatalf("HEAD query got %d len=%d", wh.Code, wh.Body.Len())
	}
	renderMode = "error"
	wErr := httptest.NewRecorder()
	q.ServeHTTP(wErr, httptest.NewRequest("GET", "/page", nil))
	// Missing auth -> 401
	if wErr.Code != 401 {
		t.Fatalf("expected 401, got %d", wErr.Code)
	}
	rq := httptest.NewRequest("GET", "/page", nil)
	rq.Header.Set("Authorization", "Bearer good")
	wq := httptest.NewRecorder()
	q.ServeHTTP(wq, rq)
	if wq.Code != 500 || strings.Contains(wq.Body.String(), "committed") || strings.Contains(wq.Body.String(), "secret") {
		t.Fatalf("query render error must not mark committed or leak: %d %s", wq.Code, wq.Body.String())
	}
	renderMode = "panic"
	wq = httptest.NewRecorder()
	q.ServeHTTP(wq, rq)
	if wq.Code != 500 || strings.Contains(wq.Body.String(), "committed") {
		t.Fatalf("query render panic must not mark committed: %d %s", wq.Code, wq.Body.String())
	}
	renderMode = "big"
	wq = httptest.NewRecorder()
	q.ServeHTTP(wq, rq)
	if wq.Code != 500 || strings.Contains(wq.Body.String(), "committed") {
		t.Fatalf("query render overflow must not mark committed: %d %s", wq.Code, wq.Body.String())
	}
	renderMode = ""

	q204, err := HTMLQueryEndpoint(ep, func(context.Context, QueryInput) (string, error) {
		return "ignored", nil
	}, func(context.Context, string) ([]byte, error) {
		t.Fatal("render must be skipped for 204")
		return nil, nil
	}, WithPermission("read"), WithStatus(http.StatusNoContent))
	if err != nil {
		t.Fatal(err)
	}
	w204 := httptest.NewRecorder()
	q204.ServeHTTP(w204, rq)
	if w204.Code != 204 || w204.Body.Len() != 0 {
		t.Fatalf("expected 204, got %d", w204.Code)
	}

	// Command: 201 Created, post-commit render err/panic/big -> 500 committed, UOW_COMMIT_UNKNOWN -> 503 unknown (no render).
	renderCalls := 0
	cmd, err := HTMLCommandEndpoint(ep, func(c context.Context, in Input[htmlReq]) (string, error) {
		s, ok := ep.config.Manager.Current(c)
		if !ok || s.Options().Mode != uow.ReadWrite {
			return "", errors.New("expected ReadWrite UOW")
		}
		return in.Body.Title, nil
	}, func(ctx context.Context, v string) ([]byte, error) {
		renderCalls++
		return render(ctx, v)
	}, WithPermission("write"), WithStatus(http.StatusCreated), WithMaxHTMLBytes(32))
	if err != nil {
		t.Fatal(err)
	}

	sendCmd := func(body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest("POST", "/page", strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer good")
		rw := httptest.NewRecorder()
		cmd.ServeHTTP(rw, req)
		return rw
	}
	if w := sendCmd(`{"title":"ok"}`); w.Code != 201 || w.Body.String() != "<p>ok</p>" {
		t.Fatalf("201 cmd got %d %q", w.Code, w.Body.String())
	}
	if w := sendCmd(`{"title":"   "}`); w.Code != 422 {
		t.Fatalf("expected 422 validation error, got %d", w.Code)
	}
	if w := sendCmd(`{bad}`); w.Code != 400 {
		t.Fatalf("expected 400 malformed JSON, got %d", w.Code)
	}

	for _, mode := range []string{"error", "panic", "big"} {
		*tx = transaction{}
		renderMode = mode
		w := sendCmd(`{"title":"ok"}`)
		if w.Code != 500 || !strings.Contains(w.Body.String(), `"outcome":"committed"`) || !strings.Contains(w.Body.String(), `"operationId":`) || strings.Contains(w.Body.String(), "secret") {
			t.Fatalf("post-commit %s got %d %s", mode, w.Code, w.Body.String())
		}
	}
	renderMode = ""

	// Commit unknown -> 503 unknown and renderer NOT called.
	*tx = transaction{commitErr: errors.New("lost-ack")}
	renderCalls = 0
	wUnk := sendCmd(`{"title":"ok"}`)
	if wUnk.Code != 503 || !strings.Contains(wUnk.Body.String(), `"outcome":"unknown"`) || renderCalls != 0 {
		t.Fatalf("commit unknown got %d calls=%d body=%s", wUnk.Code, renderCalls, wUnk.Body.String())
	}

	// Post-header write error and panic do not emit a second response.
	*tx = transaction{}
	ew := &errWriter{hdr: http.Header{}, writeErr: errors.New("broken pipe")}
	req := httptest.NewRequest("POST", "/page", strings.NewReader(`{"title":"ok"}`))
	req.Header.Set("Authorization", "Bearer good")
	cmd.ServeHTTP(ew, req)
	if ew.status != 201 {
		t.Fatalf("expected 201 preserved on write err, got %d", ew.status)
	}
	pw := &errWriter{hdr: http.Header{}, writePanic: true}
	req2 := httptest.NewRequest("POST", "/page", strings.NewReader(`{"title":"ok"}`))
	req2.Header.Set("Authorization", "Bearer good")
	cmd.ServeHTTP(pw, req2)
	if pw.status != 201 {
		t.Fatalf("expected 201 preserved on write panic, got %d", pw.status)
	}

	// 204 command skips render.
	cmd204, err := HTMLCommandEndpoint(ep, func(context.Context, Input[htmlReq]) (string, error) {
		return "done", nil
	}, nil, WithPermission("write"), WithStatus(http.StatusNoContent))
	if err != nil {
		t.Fatal(err)
	}
	w204c := httptest.NewRecorder()
	req204 := httptest.NewRequest("POST", "/page", strings.NewReader(`{"title":"ok"}`))
	req204.Header.Set("Authorization", "Bearer good")
	cmd204.ServeHTTP(w204c, req204)
	if w204c.Code != 204 {
		t.Fatalf("expected 204, got %d", w204c.Code)
	}
}

func TestScopedHTMLEndpointsAndCSRFBoundary(t *testing.T) {
	tx := &transaction{}
	ep := newHTMLEndpointFixture(t, tx)

	var opens int
	var lastScope *htmlTestScope
	openScope := func(context.Context) (di.Scope, error) {
		opens++
		sc := &htmlTestScope{resolved: &htmlActionImpl{label: "act"}}
		lastScope = sc
		return sc, nil
	}
	render := func(_ context.Context, s string) ([]byte, error) {
		return []byte("<b>" + s + "</b>"), nil
	}

	sq, err := ScopedHTMLQueryEndpoint(ep, openScope, func(ctx context.Context, act htmlAction, in QueryInput) (string, error) {
		return act.Run(ctx, in.Request.URL.Query().Get("v"))
	}, render, WithPermission("read"), WithScopeCleanupTimeout(time.Second))
	if err != nil {
		t.Fatal(err)
	}

	// Rejected auth opens ZERO DI scopes.
	w := httptest.NewRecorder()
	sq.ServeHTTP(w, httptest.NewRequest("GET", "/q?v=1", nil))
	if w.Code != 401 || opens != 0 {
		t.Fatalf("expected 401 and 0 scopes, got %d opens=%d", w.Code, opens)
	}

	// Valid request opens 1 scope and closes it after rendering.
	rq := httptest.NewRequest("GET", "/q?v=hi", nil)
	rq.Header.Set("Authorization", "Bearer good")
	wq := httptest.NewRecorder()
	sq.ServeHTTP(wq, rq)
	if wq.Code != 200 || wq.Body.String() != "<b>act:hi</b>" || opens != 1 || lastScope.closed != 1 {
		t.Fatalf("scoped query got %d %q opens=%d closed=%d", wq.Code, wq.Body.String(), opens, lastScope.closed)
	}

	// Scoped command rejects invalid body before opening DI scope.
	scmd, err := ScopedHTMLCommandEndpoint(ep, openScope, func(ctx context.Context, act htmlAction, in Input[htmlReq]) (string, error) {
		return act.Run(ctx, in.Body.Title)
	}, render, WithPermission("write"), WithScopeCleanupTimeout(time.Second))
	if err != nil {
		t.Fatal(err)
	}
	opens = 0
	badReq := httptest.NewRequest("POST", "/c", strings.NewReader(`{"title":""}`))
	badReq.Header.Set("Authorization", "Bearer good")
	wBad := httptest.NewRecorder()
	scmd.ServeHTTP(wBad, badReq)
	if wBad.Code != 422 || opens != 0 {
		t.Fatalf("expected 422 and 0 scopes, got %d opens=%d", wBad.Code, opens)
	}
	okReq := httptest.NewRequest("POST", "/c", strings.NewReader(`{"title":"save"}`))
	okReq.Header.Set("Authorization", "Bearer good")
	wOk := httptest.NewRecorder()
	scmd.ServeHTTP(wOk, okReq)
	if wOk.Code != 200 || wOk.Body.String() != "<b>act:save</b>" || opens != 1 || lastScope.closed != 1 {
		t.Fatalf("scoped cmd got %d %q opens=%d closed=%d", wOk.Code, wOk.Body.String(), opens, lastScope.closed)
	}

	// Scope open failure and resolve failure return 500 safely.
	failOpen, _ := ScopedHTMLQueryEndpoint(ep, func(context.Context) (di.Scope, error) {
		return nil, errors.New("scope-boom")
	}, func(ctx context.Context, act htmlAction, in QueryInput) (string, error) {
		return act.Run(ctx, "x")
	}, render, WithPermission("read"))
	wf := httptest.NewRecorder()
	failOpen.ServeHTTP(wf, rq)
	if wf.Code != 500 {
		t.Fatalf("expected 500 on openScope error, got %d", wf.Code)
	}
	failResolve, _ := ScopedHTMLCommandEndpoint(ep, func(context.Context) (di.Scope, error) {
		return &htmlTestScope{resolveE: errors.New("resolve-boom")}, nil
	}, func(ctx context.Context, act htmlAction, in Input[htmlReq]) (string, error) {
		return act.Run(ctx, in.Body.Title)
	}, render, WithPermission("write"))
	wfr := httptest.NewRecorder()
	failResolve.ServeHTTP(wfr, httptest.NewRequest("POST", "/c", strings.NewReader(`{"title":"x"}`)))
	if wfr.Code != 401 {
		t.Fatalf("expected 401 without auth, got %d", wfr.Code)
	}
	wfr = httptest.NewRecorder()
	reqAuth := httptest.NewRequest("POST", "/c", strings.NewReader(`{"title":"x"}`))
	reqAuth.Header.Set("Authorization", "Bearer good")
	failResolve.ServeHTTP(wfr, reqAuth)
	if wfr.Code != 500 {
		t.Fatalf("expected 500 on resolve error, got %d", wfr.Code)
	}

	// Close error is logged without corrupting the 200 response.
	closeErrCmd, _ := ScopedHTMLQueryEndpoint(ep, func(context.Context) (di.Scope, error) {
		return &htmlTestScope{resolved: &htmlActionImpl{label: "ok"}, closeE: errors.New("close-boom")}, nil
	}, func(ctx context.Context, act htmlAction, in QueryInput) (string, error) {
		return act.Run(ctx, "x")
	}, render, WithPermission("read"))
	wc := httptest.NewRecorder()
	closeErrCmd.ServeHTTP(wc, rq)
	if wc.Code != 200 {
		t.Fatalf("close error must not overwrite 200, got %d", wc.Code)
	}

	// Default CookieCredentials still rejects unsafe cookie POST; custom CSRF extractor allows only valid same-origin+token.
	rUnsafe := httptest.NewRequest("POST", "/c", nil)
	rUnsafe.AddCookie(&http.Cookie{Name: "session", Value: "s1"})
	if _, _, err := CookieCredentials("session")(rUnsafe); !errors.Is(err, ErrCookieUnsafeMethod) {
		t.Fatalf("expected ErrCookieUnsafeMethod, got %v", err)
	}

	csrfTokens := map[string]string{"good": rand.Text(), "other": rand.Text()}
	cop := http.NewCrossOriginProtection()
	csrfEp := newHTMLEndpointFixture(t, &transaction{})
	csrfEp.config.Credentials = OneCredential(BearerCredentials(), func(r *http.Request) (identity.Credential, bool, error) {
		sessions := r.CookiesNamed("session")
		if len(sessions) == 0 {
			return identity.Credential{}, false, nil
		}
		if len(sessions) != 1 || cop.Check(r) != nil {
			return identity.Credential{}, false, ErrCookieUnsafeMethod
		}
		sid := sessions[0].Value
		if csrfTokens[sid] == "" || len(r.Header.Values("X-CSRF-Token")) != 1 || r.Header.Get("X-CSRF-Token") != csrfTokens[sid] {
			return identity.Credential{}, false, ErrCookieUnsafeMethod
		}
		return identity.Credential{Kind: identity.SessionKind, Value: sid}, true, nil
	})
	csrfEp.config.Authenticate = nil
	csrfEp.config.AuthenticateCredential = func(ctx context.Context, c identity.Credential) (context.Context, error) {
		if c.Kind == identity.SessionKind && c.Value == "good" {
			return ctx, nil
		}
		return nil, identity.ErrUnauthenticated
	}
	called := 0
	csrfCmd, err := HTMLCommandEndpoint(csrfEp, func(context.Context, Input[htmlReq]) (string, error) {
		called++
		return "saved", nil
	}, render, WithPermission("write"))
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name  string
		site  string
		token string
		want  int
	}{
		{"same-origin-valid", "same-origin", csrfTokens["good"], 200},
		{"cross-site", "cross-site", csrfTokens["good"], 403},
		{"other-session-token", "same-origin", csrfTokens["other"], 403},
		{"missing-token", "same-origin", "", 403},
	} {
		called = 0
		r := httptest.NewRequest("POST", "https://example.test/c", strings.NewReader(`{"title":"ok"}`))
		r.AddCookie(&http.Cookie{Name: "session", Value: "good"})
		if tc.site != "" {
			r.Header.Set("Sec-Fetch-Site", tc.site)
		}
		if tc.token != "" {
			r.Header.Set("X-CSRF-Token", tc.token)
		}
		rw := httptest.NewRecorder()
		csrfCmd.ServeHTTP(rw, r)
		if rw.Code != tc.want || (called == 1) != (tc.want == 200) {
			t.Fatalf("%s: got %d called=%d body=%s", tc.name, rw.Code, called, rw.Body.String())
		}
	}
}
