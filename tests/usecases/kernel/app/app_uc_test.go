package app_test

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/app"
	"github.com/pangolin-framework/pangolin/kernel/config"
	"github.com/pangolin-framework/pangolin/kernel/module"
	"github.com/pangolin-framework/pangolin/kernel/runtime"
	phttp "github.com/pangolin-framework/pangolin/transport/http"
)

type httpRootDep struct{ module.Base }

func (m *httpRootDep) ModuleMetadata() module.Metadata {
	return module.Metadata{Name: "app-dep", Version: "0.1.0"}
}

type miniHTTPApp struct {
	module.Base
	addrCh   chan<- string
	wg       *runtime.WorkGroup
	started  *atomic.Bool
	stopped  *atomic.Bool
	ln       net.Listener
	srv      *http.Server
	serveErr chan error
}

func (m *miniHTTPApp) ModuleMetadata() module.Metadata {
	return module.Metadata{Name: "mini-http", Version: "0.1.0"}
}
func (m *miniHTTPApp) DependsOn() []module.Ref { return []module.Ref{module.Of[httpRootDep]()} }

func (m *miniHTTPApp) Start(_ context.Context, _ module.Runtime) error {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return err
	}
	m.ln = ln
	mux := http.NewServeMux()
	mux.HandleFunc("GET /ping", func(w http.ResponseWriter, r *http.Request) {
		ctx, done, err := m.wg.Enter(r.Context())
		if err != nil {
			http.Error(w, "draining", http.StatusServiceUnavailable)
			return
		}
		defer done()
		_ = ctx
		_, _ = w.Write([]byte("pong"))
	})
	m.srv = &http.Server{Handler: mux, ReadHeaderTimeout: time.Second}
	m.serveErr = make(chan error, 1)
	go func() {
		m.serveErr <- m.srv.Serve(ln)
	}()
	m.started.Store(true)
	m.addrCh <- ln.Addr().String()
	return nil
}

func (m *miniHTTPApp) Stop(ctx context.Context, _ module.Runtime) error {
	m.stopped.Store(true)
	if m.srv != nil {
		return m.srv.Shutdown(ctx)
	}
	return nil
}

func TestUC_APP_01_RunServesHTTPAndStopsCleanly(t *testing.T) {
	t.Run("happy-run-serves-http-and-exits-nil-on-cancel", func(t *testing.T) {
		wg := runtime.NewWorkGroup()
		addrCh := make(chan string, 1)
		var started, stopped atomic.Bool

		root := &miniHTTPApp{
			addrCh:  addrCh,
			wg:      wg,
			started: &started,
			stopped: &stopped,
		}
		dep := &httpRootDep{}

		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()

		runDone := make(chan error, 1)
		go func() {
			runDone <- app.Run(
				ctx,
				root,
				app.Sources(config.Source{
					Name:   "defaults",
					Values: map[string]string{"app.name": "uc-mini-app"},
				}),
				app.Roots(dep),
				app.Participants(phttp.NewServerParticipant(wg)),
			)
		}()

		var addr string
		select {
		case addr = <-addrCh:
		case err := <-runDone:
			t.Fatalf("app.Run exited prematurely: %v", err)
		case <-time.After(5 * time.Second):
			t.Fatal("timed out waiting for HTTP server start")
		}

		resp, err := http.Get("http://" + addr + "/ping")
		if err != nil {
			t.Fatalf("GET /ping: %v", err)
		}
		body, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusOK || string(body) != "pong" {
			t.Fatalf("GET /ping = (%d, %q), want (200, pong)", resp.StatusCode, string(body))
		}

		// addrCh is signaled inside miniHTTPApp.Start before host.Start
		// finishes its trailing ctx.Err() check and ready.Store(true); allow
		// app.Run to transition past StartRoot into <-ctx.Done() before cancel.
		time.Sleep(150 * time.Millisecond)

		cancel()
		select {
		case err := <-runDone:
			if err != nil {
				t.Fatalf("app.Run returned error after cancel: %v", err)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("timed out waiting for app.Run shutdown")
		}
		if !started.Load() || !stopped.Load() {
			t.Fatalf("expected started=%v stopped=%v", started.Load(), stopped.Load())
		}
	})

	t.Run("negative-nil-root-module-rejected", func(t *testing.T) {
		if err := app.Run(context.Background(), nil); err == nil {
			t.Fatal("expected app.Run(nil) to fail")
		}
	})

	t.Run("boundary-startup-check-failure-aborts-before-start", func(t *testing.T) {
		var started atomic.Bool
		err := app.Run(
			context.Background(),
			&failingConfigApp{started: &started},
			app.StartupChecks(func(context.Context, module.Runtime) error {
				return io.ErrUnexpectedEOF
			}),
		)
		if err == nil || started.Load() {
			t.Fatalf("expected StartupCheck failure before Start (err=%v, started=%v)", err, started.Load())
		}
	})
}

type failingConfigApp struct {
	module.Base
	started   *atomic.Bool
	startedCh chan struct{}
}

func (m *failingConfigApp) Start(context.Context, module.Runtime) error {
	m.started.Store(true)
	if m.startedCh != nil {
		close(m.startedCh)
	}
	return nil
}

func TestUC_APP_02_InvalidConfigFailsBeforeModuleStart(t *testing.T) {
	t.Run("negative-empty-mandatory-config-fails-before-start", func(t *testing.T) {
		var started atomic.Bool
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		err := app.Run(
			ctx,
			&failingConfigApp{started: &started},
			app.Sources(config.Source{
				Name:   "environment",
				Values: map[string]string{"uow.default_timeout": ""},
			}),
		)
		if err == nil {
			t.Fatal("expected app.Run to fail with empty uow.default_timeout")
		}
		if started.Load() {
			t.Fatal("Start must not be called when config validation fails")
		}
	})

	t.Run("boundary-invalid-uow-timeout-config-fails-before-start", func(t *testing.T) {
		var started atomic.Bool
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		err := app.Run(
			ctx,
			&failingConfigApp{started: &started},
			app.Sources(config.Source{
				Name:   "environment",
				Values: map[string]string{"uow.default_timeout": "not-a-duration"},
			}),
		)
		if err == nil {
			t.Fatal("expected app.Run to fail with invalid uow.default_timeout")
		}
		if started.Load() {
			t.Fatal("Start must not be called when uow.default_timeout is invalid")
		}
	})

	t.Run("happy-valid-config-starts-and-stops-cleanly", func(t *testing.T) {
		var started atomic.Bool
		startedCh := make(chan struct{})
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		go func() {
			select {
			case <-startedCh:
				time.Sleep(100 * time.Millisecond)
				cancel()
			case <-ctx.Done():
			}
		}()
		err := app.Run(
			ctx,
			&failingConfigApp{started: &started, startedCh: startedCh},
			app.Sources(config.Source{
				Name:   "environment",
				Values: map[string]string{"uow.default_timeout": "3s"},
			}),
		)
		if err != nil || !started.Load() {
			t.Fatalf("valid config Run = (err=%v, started=%v)", err, started.Load())
		}
	})
}

func TestUC_APP_03_StartupChecksErrorWrappedWithCause(t *testing.T) {
	errCause := errors.New("db-migration-out-of-date")

	t.Run("negative-startup-check-failure-returns-wrapped-cause-without-starting-root", func(t *testing.T) {
		var started atomic.Bool
		err := app.Run(
			context.Background(),
			&failingConfigApp{started: &started},
			app.StartupChecks(func(context.Context, module.Runtime) error {
				return errCause
			}),
		)
		if !errors.Is(err, errCause) || started.Load() {
			t.Fatalf("Run = (err=%v, started=%v), want errors.Is(errCause) and started=false", err, started.Load())
		}
	})

	t.Run("happy-passing-startup-check-starts-and-stops-on-cancel", func(t *testing.T) {
		var started, checked atomic.Bool
		startedCh := make(chan struct{})
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		go func() {
			select {
			case <-startedCh:
				time.Sleep(100 * time.Millisecond)
				cancel()
			case <-ctx.Done():
			}
		}()
		err := app.Run(
			ctx,
			&failingConfigApp{started: &started, startedCh: startedCh},
			app.StartupChecks(func(context.Context, module.Runtime) error {
				checked.Store(true)
				return nil
			}),
		)
		if err != nil || !checked.Load() || !started.Load() {
			t.Fatalf("Run = (err=%v, checked=%v, started=%v)", err, checked.Load(), started.Load())
		}
	})

	t.Run("boundary-second-startup-check-short-circuits-on-first-failure", func(t *testing.T) {
		var started, secondCalled atomic.Bool
		err := app.Run(
			context.Background(),
			&failingConfigApp{started: &started},
			app.StartupChecks(
				func(context.Context, module.Runtime) error { return errCause },
				func(context.Context, module.Runtime) error { secondCalled.Store(true); return nil },
			),
		)
		if !errors.Is(err, errCause) || secondCalled.Load() {
			t.Fatalf("err=%v secondCalled=%v", err, secondCalled.Load())
		}
	})
}
