package bootstrap

import (
	"context"
	"errors"
	"net"
	"strings"
	"testing"
	"time"

	"example.com/pangolin-basics/checkout/application"
	"example.com/pangolin-basics/checkout/domain"
	api "example.com/pangolin-basics/checkout/transport/http"
	"github.com/pangolin-framework/pangolin/kernel/app"
	"github.com/pangolin-framework/pangolin/kernel/module"
	"github.com/pangolin-framework/pangolin/persistence/sqlite"
)

// Capture the real DB solely for independent checks after each HTTP call.
func captureDB(db **sqlite.Resource, closed *int) *CheckoutModule {
	return &CheckoutModule{Open: func() (*sqlite.Resource, func(context.Context) error, error) {
		resource, closeDB, err := openDatabase()
		if err != nil {
			return nil, nil, err
		}
		*db = resource
		return resource, func(ctx context.Context) error {
			(*closed)++
			return closeDB(ctx)
		}, nil
	}}
}

func startAPI(t *testing.T) (string, *sqlite.Resource) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	var db *sqlite.Resource
	closed := 0
	ready := make(chan string, 1)
	done := make(chan error, 1)
	go func() {
		done <- serve(ctx, 0, func(ctx context.Context, url string) error {
			ready <- url
			<-ctx.Done()
			return nil
		}, app.Roots(captureDB(&db, &closed)))
	}()
	select {
	case url := <-ready:
		t.Cleanup(func() {
			cancel()
			if err := <-done; err != nil {
				t.Error(err)
			}
			if closed != 1 || db.Pool().Ping() == nil {
				t.Error("database must close exactly once")
			}
		})
		return url, db
	case err := <-done:
		cancel()
		t.Fatalf("startup: %v", err)
	}
	return "", nil
}

func TestListenerFailureReleasesDatabase(t *testing.T) {
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	var db *sqlite.Resource
	closed := 0
	err = serve(context.Background(), ln.Addr().(*net.TCPAddr).Port, func(context.Context, string) error {
		t.Fatal("failed startup must not signal Ready")
		return nil
	}, app.Roots(captureDB(&db, &closed)))
	var op *net.OpError
	if !errors.As(err, &op) || db == nil || closed != 1 || db.Pool().Ping() == nil {
		t.Fatalf("start error=%v, closed=%d", err, closed)
	}
}

// Removing the direct module dependency must fail before opening the database.
type missingDependency struct{}

func (*missingDependency) Configure(b module.RootBuilder) error {
	return module.AddOperation(b.Services(), api.NewHandler)
}
func TestMissingModuleEdge(t *testing.T) {
	var db *sqlite.Resource
	closed := 0
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	err := app.Run(ctx, &missingDependency{}, app.Roots(captureDB(&db, &closed)), app.OnReady(cancel))
	if err == nil || !strings.Contains(err.Error(), "direct dependency") || db != nil {
		t.Fatalf("expected graph rejection before any SQL: %v", err)
	}
}

// Reuse the HTTP registration and dependency edge without binding a socket.
type scopeProbe struct{ HTTPModule }

func (*scopeProbe) Stop(context.Context, module.Runtime) error { return nil }

func (*scopeProbe) Start(ctx context.Context, rt module.Runtime) (err error) {
	first, err := rt.OpenScope(ctx)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, first.Close(ctx)) }()
	second, err := rt.OpenScope(ctx)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, second.Close(ctx)) }()
	one, err := module.Resolve[*api.Handler](ctx, first)
	if err != nil {
		return err
	}
	same, err := module.Resolve[*api.Handler](ctx, first)
	if err != nil {
		return err
	}
	other, err := module.Resolve[*api.Handler](ctx, second)
	if err != nil {
		return err
	}
	if one != same || one == other {
		return errors.New("incorrect handler lifetime")
	}
	if _, err := module.Resolve[application.Confirmation](ctx, first); err != nil {
		return err
	}
	if _, err := module.Resolve[application.Inquiry](ctx, first); err != nil {
		return err
	}
	if _, err := module.Resolve[domain.OrderRepository](ctx, first); err == nil {
		return errors.New("repository escaped its module")
	}
	if _, err := module.Resolve[*sqlite.Resource](ctx, first); err == nil {
		return errors.New("database escaped its module")
	}
	return nil
}

func TestOperationScopeAndVisibility(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := app.Run(ctx, &scopeProbe{}, app.OnReady(cancel)); err != nil {
		t.Fatal(err)
	}
}
