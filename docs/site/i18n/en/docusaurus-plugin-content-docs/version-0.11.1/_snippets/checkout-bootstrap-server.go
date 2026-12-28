package bootstrap

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"sync/atomic"
	"time"

	"example.com/pangolin-basics/checkout/internal/demo"
	api "example.com/pangolin-basics/checkout/transport/http"
	"github.com/pangolin-framework/pangolin/kernel/module"
	"github.com/pangolin-framework/pangolin/kernel/runtime"
	response "github.com/pangolin-framework/pangolin/transport/http"
)

type HTTPModule struct {
	port   int
	work   *runtime.WorkGroup
	cancel context.CancelFunc
	ready  atomic.Bool
	server *http.Server
	url    string
	done   chan error
}

func (*HTTPModule) ModuleMetadata() module.Metadata {
	return module.Metadata{Name: "checkout-http", Version: "1.0.0"}
}

func (*HTTPModule) DependsOn() []module.Ref {
	return []module.Ref{module.Of[CheckoutModule]()}
}

func (*HTTPModule) Configure(b module.RootBuilder) error {
	return module.Register(b.Services()).
		Singleton(func() api.Authorize { return demo.Authorize }).
		Operation(api.NewHandler).
		Err()
}

func (m *HTTPModule) Start(ctx context.Context, rt module.Runtime) error {
	if m.work == nil || m.cancel == nil {
		return errors.New("HTTPModule requires bootstrap.Run or bootstrap.Serve")
	}
	authorize, err := module.Resolve[api.Authorize](ctx, rt.Services())
	if err != nil {
		return err
	}
	routes := api.Routes(authorize, scopedHandler(rt))
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !m.ready.Load() {
			http.Error(w, "not ready", http.StatusServiceUnavailable)
			return
		}
		work, done, err := m.work.Enter(r.Context())
		if err != nil {
			http.Error(w, "draining", http.StatusServiceUnavailable)
			return
		}
		defer done()
		routes.ServeHTTP(w, r.WithContext(work))
	})
	ln, err := net.Listen("tcp4", fmt.Sprintf("127.0.0.1:%d", m.port))
	if err != nil {
		return err
	}
	m.url = "http://" + ln.Addr().String()
	m.server = &http.Server{Handler: handler, ReadHeaderTimeout: 3 * time.Second,
		ReadTimeout: 5 * time.Second, WriteTimeout: 10 * time.Second, IdleTimeout: 30 * time.Second}
	m.done = make(chan error, 1)
	go func() {
		defer m.cancel()
		m.done <- m.server.Serve(ln)
	}()
	return nil
}

func scopedHandler(rt module.Runtime) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()
		scope, err := rt.OpenScope(ctx)
		if err != nil {
			response.WriteError(w, r, err)
			return
		}
		defer func() {
			cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
			defer cancel()
			if err := scope.Close(cleanup); err != nil {
				slog.Error("checkout scope cleanup failed", "error", err)
			}
		}()
		handler, err := module.Resolve[*api.Handler](ctx, scope)
		if err != nil {
			response.WriteError(w, r, err)
			return
		}
		handler.ServeHTTP(w, r)
	})
}

func (m *HTTPModule) Stop(ctx context.Context, _ module.Runtime) error {
	m.ready.Store(false)
	err := m.server.Shutdown(ctx)
	if err != nil {
		err = errors.Join(err, m.server.Close())
	}
	if serveErr := <-m.done; !errors.Is(serveErr, http.ErrServerClosed) {
		err = errors.Join(err, serveErr)
	}
	return err
}
