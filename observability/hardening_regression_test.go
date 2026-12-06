package observability

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/security/scope"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
)

type recordingResponseWriter struct {
	header   http.Header
	statuses []int
	body     bytes.Buffer
}

func newRecordingResponseWriter() *recordingResponseWriter {
	return &recordingResponseWriter{header: make(http.Header)}
}

func (w *recordingResponseWriter) Header() http.Header { return w.header }
func (w *recordingResponseWriter) WriteHeader(statusCode int) {
	w.statuses = append(w.statuses, statusCode)
}
func (w *recordingResponseWriter) Write(p []byte) (int, error) { return w.body.Write(p) }

type panickingWriter struct{}

func (panickingWriter) Write([]byte) (int, error) { panic("logger sink exploded") }

type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func TestHTTPResponse1xxPassthroughAnd101Latching(t *testing.T) {
	tm, _, rec, _ := telemetry(t)

	// 1. 103 Early Hints passes through without latching; subsequent 200 OK latches and succeeds.
	rw1 := newRecordingResponseWriter()
	tm.HTTP(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Add("Link", "</app.css>; rel=preload; as=style")
		w.WriteHeader(http.StatusEarlyHints)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("hello"))
	})).ServeHTTP(rw1, httptest.NewRequest(http.MethodGet, "/hints", nil))
	if len(rw1.statuses) != 2 || rw1.statuses[0] != http.StatusEarlyHints || rw1.statuses[1] != http.StatusOK {
		t.Fatalf("103->200 statuses = %v, want [103 200]", rw1.statuses)
	}
	if rw1.body.String() != "hello" {
		t.Fatalf("body = %q", rw1.body.String())
	}
	spans := rec.Ended()
	if len(spans) != 1 || spans[0].Status().Code == codes.Error {
		t.Fatalf("unexpected span status for 103->200: %+v", spans)
	}

	// 2. 100 Continue followed by 503 marks span as Error because final status is >= 500.
	rw2 := newRecordingResponseWriter()
	tm.HTTP(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusContinue)
		w.WriteHeader(http.StatusServiceUnavailable)
	})).ServeHTTP(rw2, httptest.NewRequest(http.MethodPost, "/upload", nil))
	if len(rw2.statuses) != 2 || rw2.statuses[0] != http.StatusContinue || rw2.statuses[1] != http.StatusServiceUnavailable {
		t.Fatalf("100->503 statuses = %v, want [100 503]", rw2.statuses)
	}
	spans = rec.Ended()
	if len(spans) != 2 || spans[1].Status().Code != codes.Error {
		t.Fatalf("expected Error span status for 100->503, got %v", spans[1].Status().Code)
	}

	// 3. 103 Early Hints followed by Write() directly latches 200 OK.
	rw3 := newRecordingResponseWriter()
	tm.HTTP(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusEarlyHints)
		_, _ = w.Write([]byte("body"))
	})).ServeHTTP(rw3, httptest.NewRequest(http.MethodGet, "/write", nil))
	if len(rw3.statuses) != 2 || rw3.statuses[0] != http.StatusEarlyHints || rw3.statuses[1] != http.StatusOK {
		t.Fatalf("103->Write statuses = %v, want [103 200]", rw3.statuses)
	}

	// 4. 101 Switching Protocols latches w.status so subsequent WriteHeader(500) is suppressed.
	rw4 := newRecordingResponseWriter()
	tm.HTTP(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusSwitchingProtocols)
		w.WriteHeader(http.StatusInternalServerError)
	})).ServeHTTP(rw4, httptest.NewRequest(http.MethodGet, "/ws", nil))
	if len(rw4.statuses) != 1 || rw4.statuses[0] != http.StatusSwitchingProtocols {
		t.Fatalf("101->500 statuses = %v, want [101]", rw4.statuses)
	}
	spans = rec.Ended()
	if len(spans) != 4 || spans[3].Status().Code == codes.Error {
		t.Fatalf("101 should have latched and ignored stray 500: %v", spans[3].Status().Code)
	}

	// 5. Stray 103 after final 200 is ignored.
	rw5 := newRecordingResponseWriter()
	tm.HTTP(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		w.WriteHeader(http.StatusEarlyHints)
	})).ServeHTTP(rw5, httptest.NewRequest(http.MethodGet, "/stray", nil))
	if len(rw5.statuses) != 1 || rw5.statuses[0] != http.StatusOK {
		t.Fatalf("200->103 statuses = %v, want [200]", rw5.statuses)
	}
}

func TestStartEndsSpanEvenWhenLoggerPanics(t *testing.T) {
	rec := tracetest.NewSpanRecorder()
	tp := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(rec))
	reader := metric.NewManualReader()
	mp := metric.NewMeterProvider(metric.WithReader(reader))
	t.Cleanup(func() { _ = tp.Shutdown(context.Background()); _ = mp.Shutdown(context.Background()) })

	tm, err := New(tp, mp, panickingWriter{}, "panic-mod")
	if err != nil {
		t.Fatal(err)
	}
	resolver := scope.NewTenantResolver(func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{ID: "u-1", Kind: "user"}, "t-1", true
	})
	ctx, err := resolver.Bind(context.Background(), scope.ScopeRef{TenantID: "t-1", Kind: "tenant", ID: "t-1"})
	if err != nil {
		t.Fatal(err)
	}
	ctx = tm.Context(WithMessage(WithOperation(ctx, "op-panic"), "event", "evt-9"))
	_, finish := Start(ctx, "use_case")
	finish(errors.New("business err"))

	spans := rec.Ended()
	if len(spans) != 1 {
		t.Fatalf("expected span to be ended even when logger panicked; ended=%d", len(spans))
	}
	if spans[0].Status().Code != codes.Error {
		t.Fatalf("expected Error span status, got %v", spans[0].Status().Code)
	}
}

func TestHTTPDefaultsNilAndTypedNilNextToNotFound(t *testing.T) {
	tm, _, rec, _ := telemetry(t)

	// Untyped nil next.
	rrNil := httptest.NewRecorder()
	tm.HTTP(nil).ServeHTTP(rrNil, httptest.NewRequest(http.MethodGet, "/missing", nil))
	if rrNil.Code != http.StatusNotFound {
		t.Fatalf("HTTP(nil) status = %d, want 404", rrNil.Code)
	}

	// Typed-nil next (*http.ServeMux).
	var typedNilMux *http.ServeMux
	rrTypedNil := httptest.NewRecorder()
	tm.HTTP(typedNilMux).ServeHTTP(rrTypedNil, httptest.NewRequest(http.MethodGet, "/missing2", nil))
	if rrTypedNil.Code != http.StatusNotFound {
		t.Fatalf("HTTP(typedNil) status = %d, want 404", rrTypedNil.Code)
	}

	if got := len(rec.Ended()); got != 2 {
		t.Fatalf("expected 2 ended spans for nil/typed-nil next, got %d", got)
	}
}

func TestTelemetryWithMessageRecordPoolAndScopeAttributes(t *testing.T) {
	tm, out, rec, reader := telemetry(t)

	// Record with no telemetry in context is a safe no-op.
	Record(context.Background(), "inbox_duplicate")

	resolver := scope.NewTenantResolver(func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{ID: "u-42", Kind: "user"}, "tenant-1", true
	})
	ctx, err := resolver.Bind(context.Background(), scope.ScopeRef{TenantID: "tenant-1", Kind: "tenant", ID: "tenant-1"})
	if err != nil {
		t.Fatal(err)
	}
	ctx = tm.Context(WithOperation(ctx, "op-42"))
	// Invalid message kind/id ignored; valid event/job accepted.
	ctx = WithMessage(ctx, "invalid", "id-1")
	ctx = WithMessage(ctx, "event", "bad id with space")
	ctx = WithMessage(ctx, "job", "job-99")

	Record(ctx, "inbox_duplicate")
	Record(ctx, "realtime_socket_written")
	Record(ctx, "unknown_ignored")
	tm.Pool(ctx, 3, 10)

	ctx, finish := Start(ctx, "job")
	finish(nil)

	logs := out.String()
	if !strings.Contains(logs, `"job_id":"job-99"`) || !strings.Contains(logs, `"tenant_id":"tenant-1"`) || !strings.Contains(logs, `"principal_id":"u-42"`) {
		t.Fatalf("expected job and scope attributes in log: %s", logs)
	}
	if len(rec.Ended()) != 1 {
		t.Fatalf("ended spans = %d, want 1", len(rec.Ended()))
	}
	var data metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &data); err != nil || len(data.ScopeMetrics) == 0 {
		t.Fatalf("Collect metrics: %v", err)
	}
}

func TestTelemetryConcurrency(t *testing.T) {
	rec := tracetest.NewSpanRecorder()
	tp := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(rec))
	reader := metric.NewManualReader()
	mp := metric.NewMeterProvider(metric.WithReader(reader))
	t.Cleanup(func() { _ = tp.Shutdown(context.Background()); _ = mp.Shutdown(context.Background()) })

	tm, err := New(tp, mp, &syncBuffer{}, "conc-mod")
	if err != nil {
		t.Fatal(err)
	}
	handler := tm.HTTP(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusEarlyHints)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok"))
	}))

	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 20; j++ {
				rw := newRecordingResponseWriter()
				handler.ServeHTTP(rw, httptest.NewRequest(http.MethodGet, "/", nil))
				ctx := tm.Context(context.Background())
				Record(ctx, "inbox_duplicate")
				tm.Pool(ctx, 1, 5)
				tm.Job(ctx, "succeeded", time.Millisecond)
			}
		}()
	}
	wg.Wait()
	if got := len(rec.Ended()); got != 16*20 {
		t.Fatalf("ended spans = %d, want %d", got, 16*20)
	}
}
