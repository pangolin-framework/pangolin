package http_test

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/config"
	"github.com/pangolin-framework/pangolin/kernel/module"
	rt "github.com/pangolin-framework/pangolin/kernel/runtime"
	pghttp "github.com/pangolin-framework/pangolin/transport/http"
)

const concurrentRequests = 32

type bindOp struct {
	id     int32
	host   *bindServer
	calls  int
	closed atomic.Bool
}

func (o *bindOp) Wrap(next http.Handler) http.Handler {
	if o.host != nil && o.host.wrapNil {
		return nil
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		o.calls++
		if o.closed.Load() {
			panic("operation already closed")
		}
		w.Header().Add("X-Op-ID", fmt.Sprint(o.id))
		switch r.URL.Path {
		case "/short":
			w.WriteHeader(http.StatusTooManyRequests)
			return
		case "/panic":
			panic("probe-panic")
		}
		next.ServeHTTP(w, r)
	})
}

type bindHandler struct{ o *bindOp }

func (h *bindHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if h.o.calls != 2 || h.o.closed.Load() {
		panic("operation not shared")
	}
	w.Header().Add("X-Op-ID", fmt.Sprint(h.o.id))
	h.o.host.arrived <- h.o.id
	select {
	case <-h.o.host.release:
	case <-r.Context().Done():
		w.WriteHeader(http.StatusRequestTimeout)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

type quiesceWatcher struct{ quiesced chan struct{} }

func (q quiesceWatcher) Quiesce(context.Context) error { close(q.quiesced); return nil }
func (q quiesceWatcher) Drain(context.Context) error   { return nil }
func (q quiesceWatcher) Cancel()                       {}

type bindServer struct {
	use       func(*pghttp.Application) error
	handle    func(*pghttp.Application, string, ...pghttp.Middleware) error
	made      atomic.Int32
	closed    atomic.Int32
	stopped   atomic.Int32
	arrived   chan int32
	release   chan struct{}
	quiesced  chan struct{}
	handler   http.Handler
	failStart bool
	closeErr  error
	runtime   module.Runtime
	wrapNil   bool
}

func (s *bindServer) Configure(b module.RootBuilder) error {
	if err := module.AddOperation(b.Services(), func() (*bindOp, func(context.Context) error, error) {
		o := &bindOp{id: s.made.Add(1), host: s}
		return o, func(ctx context.Context) error {
			if o.closed.Swap(true) || ctx.Err() != nil {
				panic("invalid cleanup")
			}
			s.closed.Add(1)
			return s.closeErr
		}, nil
	}); err != nil {
		return err
	}
	if err := module.AddOperation(b.Services(), func(o *bindOp) *bindHandler {
		return &bindHandler{o: o}
	}); err != nil {
		return err
	}
	var err error
	s.use, err = pghttp.BindService[bindServer, *bindOp](b)
	if err != nil {
		return err
	}
	s.handle, err = pghttp.BindHandler[bindServer, *bindHandler](b)
	return err
}

func (s *bindServer) Start(ctx context.Context, r module.Runtime) error {
	s.runtime = r
	if _, err := module.Resolve[*bindOp](ctx, r.Services()); err == nil {
		return errors.New("operation leaked into Start")
	}
	p := pghttp.NewServerParticipant(nil, quiesceWatcher{quiesced: s.quiesced})
	if err := rt.RegisterParticipant(r, p); err != nil {
		return err
	}
	a, err := pghttp.NewApplicationWithRuntime(r)
	if err != nil {
		return err
	}
	if err := s.use(a); err != nil {
		return err
	}
	g := a.Group()
	if err := s.use(g); err != nil {
		return err
	}
	if err := s.handle(g, "GET /"); err != nil {
		return err
	}
	if err := s.handle(g, "GET /short"); err != nil {
		return err
	}
	if err := s.handle(g, "GET /panic"); err != nil {
		return err
	}
	h, err := a.Build()
	if err != nil {
		return err
	}
	s.handler = p.Wrap(h)
	if s.failStart {
		return errors.New("abort-start")
	}
	return nil
}

func (s *bindServer) Stop(context.Context, module.Runtime) error {
	s.stopped.Add(1)
	if s.made.Load() != s.closed.Load() {
		return errors.New("stop ran before scope cleanup")
	}
	return nil
}

func newTestHost(t *testing.T) (*bindServer, rt.Host) {
	t.Helper()
	s := &bindServer{
		arrived:  make(chan int32, concurrentRequests),
		release:  make(chan struct{}),
		quiesced: make(chan struct{}),
	}
	h, err := rt.New(rt.Options{
		DrainTimeout:   5 * time.Second,
		CleanupTimeout: time.Second,
	}, []config.Source{{
		Name: "defaults",
		Values: map[string]string{
			"uow.default_timeout":        "5s",
			"uow.cleanup_timeout":        "1s",
			"uow.hook_timeout":           "1s",
			"uow.max_requires_new_depth": "2",
		},
	}})
	if err != nil {
		t.Fatal(err)
	}
	return s, h
}

func sendReq(ctx context.Context, h http.Handler, path string) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequestWithContext(ctx, "GET", path, nil))
	return w
}

func TestBindServiceAndHandlerConcurrencyAndDrain(t *testing.T) {
	s, h := newTestHost(t)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	if err := rt.StartRoot(ctx, h, s); err != nil {
		t.Fatal(err)
	}
	if !h.Ready() {
		t.Fatal("host not ready")
	}

	// Short-circuit
	if w := sendReq(ctx, s.handler, "/short"); w.Code != http.StatusTooManyRequests {
		t.Fatalf("short code=%d", w.Code)
	}

	// Panic cleans up scope once and rethrows.
	func() {
		defer func() {
			if recover() != "probe-panic" {
				t.Error("expected probe-panic")
			}
		}()
		sendReq(ctx, s.handler, "/panic")
	}()

	// Client cancel cleans up with WithoutCancel context.
	reqCtx, reqCancel := context.WithCancel(ctx)
	done := make(chan int, 1)
	go func() { done <- sendReq(reqCtx, s.handler, "/").Code }()
	select {
	case <-s.arrived:
		reqCancel()
	case <-ctx.Done():
		reqCancel()
		t.Fatal("timed out waiting for canceled request")
	}
	if code := <-done; code != http.StatusRequestTimeout {
		t.Fatalf("cancel code=%d", code)
	}
	if s.made.Load() != 3 || s.closed.Load() != 3 {
		t.Fatalf("made=%d closed=%d", s.made.Load(), s.closed.Load())
	}

	// 32 concurrent requests with barrier: each shares one Operation ID across 2 mw + handler.
	var wg sync.WaitGroup
	for range concurrentRequests {
		wg.Go(func() {
			w := sendReq(ctx, s.handler, "/")
			ids := w.Header().Values("X-Op-ID")
			if w.Code != http.StatusNoContent || len(ids) != 3 || ids[0] != ids[1] || ids[1] != ids[2] {
				t.Errorf("code=%d ids=%v", w.Code, ids)
			}
		})
	}
	seen := make(map[int32]bool, concurrentRequests)
	for range concurrentRequests {
		select {
		case id := <-s.arrived:
			seen[id] = true
		case <-ctx.Done():
			t.Fatal("timed out waiting for barrier")
		}
	}
	if len(seen) != concurrentRequests || s.closed.Load() != 3 {
		t.Fatalf("unique=%d closed=%d", len(seen), s.closed.Load())
	}

	// Graceful Stop rejects new requests with 503 SERVICE_DRAINING and drains active ones.
	stopErr := make(chan error, 1)
	go func() { stopErr <- h.Stop(ctx) }()
	select {
	case <-s.quiesced:
	case <-ctx.Done():
		t.Fatal("quiesce timeout")
	}
	w := sendReq(ctx, s.handler, "/short")
	if w.Code != http.StatusServiceUnavailable || !strings.Contains(w.Body.String(), "SERVICE_DRAINING") || w.Header().Get("Retry-After") != "1" || h.Ready() || s.stopped.Load() != 0 {
		t.Fatalf("draining response code=%d body=%s ready=%v stopped=%d", w.Code, w.Body.String(), h.Ready(), s.stopped.Load())
	}
	close(s.release)
	wg.Wait()
	if err := <-stopErr; err != nil {
		t.Fatal(err)
	}
	if s.stopped.Load() != 1 || s.closed.Load() != concurrentRequests+3 {
		t.Fatalf("stopped=%d closed=%d", s.stopped.Load(), s.closed.Load())
	}
}

func TestBindStartFailureClosesAdmission(t *testing.T) {
	s, h := newTestHost(t)
	s.failStart = true
	err := rt.StartRoot(t.Context(), h, s)
	if err == nil || !strings.Contains(err.Error(), "abort-start") || h.Ready() {
		t.Fatalf("err=%v ready=%v", err, h.Ready())
	}
	if w := sendReq(t.Context(), s.handler, "/"); w.Code != http.StatusServiceUnavailable || s.made.Load() != 0 {
		t.Fatalf("code=%d made=%d", w.Code, s.made.Load())
	}
}

type missingDep struct{ *bindOp }

type brokenBindModule struct{ started bool }

func (m *brokenBindModule) Configure(b module.RootBuilder) error {
	_, err := pghttp.BindService[brokenBindModule, *missingDep](b)
	return err
}
func (m *brokenBindModule) Start(context.Context, module.Runtime) error {
	m.started = true
	return nil
}

func TestBindMissingDependencyCaughtAtSeal(t *testing.T) {
	_, h := newTestHost(t)
	m := &brokenBindModule{}
	err := rt.StartRoot(t.Context(), h, m)
	if err == nil || m.started || h.Ready() || !strings.Contains(err.Error(), "missing") {
		t.Fatalf("err=%v started=%v ready=%v", err, m.started, h.Ready())
	}
}

type dupBindModule struct{}

func (m *dupBindModule) Configure(b module.RootBuilder) error {
	_ = module.AddOperation(b.Services(), func() *bindOp { return &bindOp{} })
	if _, err := pghttp.BindService[dupBindModule, *bindOp](b); err != nil {
		return err
	}
	_, err := pghttp.BindService[dupBindModule, *bindOp](b)
	return err
}

func TestBindDuplicateAndCrossHostRejected(t *testing.T) {
	_, h := newTestHost(t)
	if err := rt.StartRoot(t.Context(), h, &dupBindModule{}); err == nil {
		t.Fatal("expected duplicate BindService error")
	}

	if _, err := pghttp.NewApplicationWithRuntime(nil); !errors.Is(err, pghttp.ErrInvalidApplication) {
		t.Fatalf("nil runtime: %v", err)
	}
	if _, err := pghttp.BindService[bindServer, *bindOp](nil); !errors.Is(err, pghttp.ErrInvalidApplication) {
		t.Fatalf("nil builder service: %v", err)
	}
	if _, err := pghttp.BindHandler[bindServer, *bindHandler](nil); !errors.Is(err, pghttp.ErrInvalidApplication) {
		t.Fatalf("nil builder handler: %v", err)
	}

	// Cross-host closure reuse fails closed with HTTP 500 Problem Details.
	s1, h1 := newTestHost(t)
	s2, h2 := newTestHost(t)
	s2.closeErr = errors.New("cleanup-boom")
	if err := rt.StartRoot(t.Context(), h1, s1); err != nil {
		t.Fatal(err)
	}
	defer h1.Stop(t.Context())
	if err := rt.StartRoot(t.Context(), h2, s2); err != nil {
		t.Fatal(err)
	}
	defer h2.Stop(t.Context())

	// Using s1's closure on a plain NewApplication fails at Build.
	plain := pghttp.NewApplication()
	if err := s1.use(plain); err != nil {
		t.Fatal(err)
	}
	if _, err := plain.BuildAround(http.NotFoundHandler()); !errors.Is(err, pghttp.ErrInvalidApplication) {
		t.Fatalf("expected runtime error on Build: %v", err)
	}

	// Binding s1's closures against nil/sealed app fails cleanly.
	if err := s1.use(nil); !errors.Is(err, pghttp.ErrInvalidApplication) {
		t.Fatalf("use nil app: %v", err)
	}
	if err := s1.handle(nil, "GET /"); !errors.Is(err, pghttp.ErrInvalidApplication) {
		t.Fatalf("handle nil app: %v", err)
	}
	sealedApp := pghttp.NewApplication()
	_, _ = sealedApp.BuildAround(http.NotFoundHandler())
	if err := s1.use(sealedApp); !errors.Is(err, pghttp.ErrApplicationSealed) {
		t.Fatalf("use sealed app: %v", err)
	}
	if err := s1.handle(sealedApp, "GET /"); !errors.Is(err, pghttp.ErrApplicationSealed) {
		t.Fatalf("handle sealed app: %v", err)
	}
	if err := s1.handle(pghttp.NewApplication(), ""); !errors.Is(err, pghttp.ErrInvalidRoute) {
		t.Fatalf("empty pattern: %v", err)
	}
	if err := s1.handle(pghttp.NewApplication(), "GET /x", nil); !errors.Is(err, pghttp.ErrInvalidMiddleware) {
		t.Fatalf("nil local mw: %v", err)
	}

	// Cross-host closure reuse on a real ApplicationWithRuntime fails closed with 500 INTERNAL.
	app2, err := pghttp.NewApplicationWithRuntime(s2.runtime)
	if err != nil {
		t.Fatal(err)
	}
	if err := s1.use(app2); err != nil {
		t.Fatal(err)
	}
	if err := s1.handle(app2, "GET /cross"); err != nil {
		t.Fatal(err)
	}
	crossH, err := app2.Build()
	if err != nil {
		t.Fatal(err)
	}
	crossW := sendReq(t.Context(), crossH, "/cross")
	if crossW.Code != http.StatusInternalServerError || !strings.Contains(crossW.Body.String(), `"INTERNAL"`) {
		t.Fatalf("cross-host mw expected 500 INTERNAL, got %d %s", crossW.Code, crossW.Body.String())
	}

	app2h, err := pghttp.NewApplicationWithRuntime(s2.runtime)
	if err != nil {
		t.Fatal(err)
	}
	if err := s1.handle(app2h, "GET /cross-h"); err != nil {
		t.Fatal(err)
	}
	crossHandler, err := app2h.Build()
	if err != nil {
		t.Fatal(err)
	}
	crossHW := sendReq(t.Context(), crossHandler, "/cross-h")
	if crossHW.Code != http.StatusInternalServerError || !strings.Contains(crossHW.Body.String(), `"INTERNAL"`) {
		t.Fatalf("cross-host handler expected 500 INTERNAL, got %d %s", crossHW.Code, crossHW.Body.String())
	}

	// Middleware service whose Wrap returns nil fails closed with 500 INTERNAL.
	s2.wrapNil = true
	wrapNilW := sendReq(t.Context(), s2.handler, "/")
	s2.wrapNil = false
	if wrapNilW.Code != http.StatusInternalServerError || !strings.Contains(wrapNilW.Body.String(), `"INTERNAL"`) {
		t.Fatalf("wrap nil expected 500 INTERNAL, got %d %s", wrapNilW.Code, wrapNilW.Body.String())
	}

	// Cleanup error logs safely and does not corrupt the 429 response.
	if w := sendReq(t.Context(), s2.handler, "/short"); w.Code != http.StatusTooManyRequests {
		t.Fatalf("cleanup err altered response: %d", w.Code)
	}
}

type nilBoundModule struct {
	use     func(*pghttp.Application) error
	handle  func(*pghttp.Application, string, ...pghttp.Middleware) error
	handler http.Handler
}

func (m *nilBoundModule) Configure(b module.RootBuilder) error {
	if err := module.AddOperation(b.Services(), func() *bindOp { return nil }); err != nil {
		return err
	}
	if err := module.AddOperation(b.Services(), func() *bindHandler { return nil }); err != nil {
		return err
	}
	var err error
	m.use, err = pghttp.BindService[nilBoundModule, *bindOp](b)
	if err != nil {
		return err
	}
	m.handle, err = pghttp.BindHandler[nilBoundModule, *bindHandler](b)
	return err
}

func (m *nilBoundModule) Start(_ context.Context, r module.Runtime) error {
	a1, err := pghttp.NewApplicationWithRuntime(r)
	if err != nil {
		return err
	}
	if err := m.use(a1); err != nil {
		return err
	}
	h1, err := a1.BuildAround(http.NotFoundHandler())
	if err != nil {
		return err
	}
	a2, err := pghttp.NewApplicationWithRuntime(r)
	if err != nil {
		return err
	}
	if err := m.handle(a2, "GET /nil"); err != nil {
		return err
	}
	h2, err := a2.Build()
	if err != nil {
		return err
	}
	mux := http.NewServeMux()
	mux.Handle("/svc", h1)
	mux.Handle("/nil", h2)
	m.handler = mux
	return nil
}

func TestBindNilResolvedTargetsFailClosed(t *testing.T) {
	_, h := newTestHost(t)
	m := &nilBoundModule{}
	if err := rt.StartRoot(t.Context(), h, m); err != nil {
		t.Fatal(err)
	}
	defer h.Stop(t.Context())
	for _, p := range []string{"/svc", "/nil"} {
		w := sendReq(t.Context(), m.handler, p)
		if w.Code != http.StatusInternalServerError || !strings.Contains(w.Body.String(), `"INTERNAL"`) {
			t.Fatalf("path %s expected 500 INTERNAL, got %d %s", p, w.Code, w.Body.String())
		}
	}
}
