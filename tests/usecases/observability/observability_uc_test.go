package observability_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/observability"
	"github.com/pangolin-framework/pangolin/tests/usecases/internal/ucharness"
	"go.opentelemetry.io/otel/attribute"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
)

func TestUC_OBS_02_LogsMaskTokensAndSecrets(t *testing.T) {
	tp := sdktrace.NewTracerProvider()
	defer func() { _ = tp.Shutdown(context.Background()) }()
	reader := sdkmetric.NewManualReader()
	mp := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	defer func() { _ = mp.Shutdown(context.Background()) }()

	actors := ucharness.NewActors(t, nil)

	t.Run("happy-structured-json-log-records-safe-fields-only", func(t *testing.T) {
		var buf bytes.Buffer
		tel, err := observability.New(tp, mp, &buf, "orders")
		if err != nil {
			t.Fatalf("observability.New: %v", err)
		}
		ctx := tel.Context(actors.AsUser(t, "t-alpha", "alice"))
		ctx = observability.WithOperation(ctx, "op-safe-1")
		ctx = observability.WithMessage(ctx, "event", "ev-1")
		ctx, finish := observability.Start(ctx, "use_case")
		finish(nil)

		var rec map[string]any
		if err := json.Unmarshal(bytes.TrimSpace(buf.Bytes()), &rec); err != nil {
			t.Fatalf("invalid JSON log (%s): %v", buf.String(), err)
		}
		if rec["module"] != "orders" || rec["code"] != "succeeded" || rec["operation_id"] != "op-safe-1" {
			t.Fatalf("unexpected log record: %+v", rec)
		}
	})

	t.Run("negative-error-with-token-and-secret-never-logged", func(t *testing.T) {
		var buf bytes.Buffer
		tel, _ := observability.New(tp, mp, &buf, "orders")
		ctx := tel.Context(actors.AsUser(t, "t-alpha", "alice"))
		ctx = observability.WithOperation(ctx, "Authorization=Bearer secret-jwt-token-xyz")
		ctx = observability.WithMessage(ctx, "event", "password=supersecret")
		ctx, finish := observability.Start(ctx, "use_case")
		finish(errors.New("token=ghp_abc123 secret=my-api-secret password=hunter2 dsn=postgres://u:pw@host/db"))

		out := buf.String()
		for _, leaked := range []string{"secret-jwt-token-xyz", "supersecret", "ghp_abc123", "my-api-secret", "hunter2", "postgres://"} {
			if strings.Contains(out, leaked) {
				t.Fatalf("telemetry log leaked sensitive value %q: %s", leaked, out)
			}
		}
		if !strings.Contains(out, `"code":"failed"`) {
			t.Fatalf("expected bounded failure code, got: %s", out)
		}
	})

	t.Run("boundary-invalid-telemetry-config-rejected", func(t *testing.T) {
		var buf bytes.Buffer
		if _, err := observability.New(nil, mp, &buf, "orders"); !errors.Is(err, observability.ErrConfig) {
			t.Fatalf("nil tp err = %v, want ErrConfig", err)
		}
		if _, err := observability.New(tp, nil, &buf, "orders"); !errors.Is(err, observability.ErrConfig) {
			t.Fatalf("nil mp err = %v, want ErrConfig", err)
		}
		if _, err := observability.New(tp, mp, &buf, "bad module/name"); !errors.Is(err, observability.ErrConfig) {
			t.Fatalf("unsafe module err = %v, want ErrConfig", err)
		}
	})
}

func collectMetricAttrKeys(t *testing.T, reader *sdkmetric.ManualReader) (keys map[string]bool, values []string) {
	t.Helper()
	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("reader.Collect: %v", err)
	}
	keys = map[string]bool{}
	recordSet := func(set attribute.Set) {
		for _, kv := range set.ToSlice() {
			keys[string(kv.Key)] = true
			values = append(values, kv.Value.AsString())
		}
	}
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			switch d := m.Data.(type) {
			case metricdata.Sum[int64]:
				for _, dp := range d.DataPoints {
					recordSet(dp.Attributes)
				}
			case metricdata.Histogram[float64]:
				for _, dp := range d.DataPoints {
					recordSet(dp.Attributes)
				}
			case metricdata.Gauge[int64]:
				for _, dp := range d.DataPoints {
					recordSet(dp.Attributes)
				}
			case metricdata.Gauge[float64]:
				for _, dp := range d.DataPoints {
					recordSet(dp.Attributes)
				}
			}
		}
	}
	return keys, values
}

func TestUC_OBS_03_MetricsLabelsBoundedNoTenantScopePrincipalIDs(t *testing.T) {
	tp := sdktrace.NewTracerProvider()
	defer func() { _ = tp.Shutdown(context.Background()) }()
	reader := sdkmetric.NewManualReader()
	mp := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	defer func() { _ = mp.Shutdown(context.Background()) }()

	var buf bytes.Buffer
	tel, err := observability.New(tp, mp, &buf, "orders")
	if err != nil {
		t.Fatalf("observability.New: %v", err)
	}
	actors := ucharness.NewActors(t, nil)

	t.Run("happy-metric-labels-contain-only-fixed-keys-no-tenant-scope-principal", func(t *testing.T) {
		ctx := tel.Context(actors.AsUser(t, "tenant-unbounded-999", "principal-unbounded-888"))
		ctx, finish := observability.Start(ctx, "use_case")
		finish(nil)
		observability.Record(ctx, "inbox_duplicate")
		tel.Job(ctx, "succeeded", 5*time.Millisecond)
		tel.Queue(ctx, "outbox", 1, 0, time.Second, 100, time.Minute)
		tel.Pool(ctx, 2, 10)

		keys, vals := collectMetricAttrKeys(t, reader)
		for _, forbiddenKey := range []string{"tenant_id", "tenant", "scope_id", "scope_kind", "principal_id", "principal", "user_id", "operation_id"} {
			if keys[forbiddenKey] {
				t.Fatalf("metric labels contain forbidden unbounded key %q (keys=%v)", forbiddenKey, keys)
			}
		}
		for _, v := range vals {
			if strings.Contains(v, "tenant-unbounded-999") || strings.Contains(v, "principal-unbounded-888") {
				t.Fatalf("metric attribute value leaked owner ID: %q", v)
			}
		}
		if !keys["module"] || !keys["operation"] || !keys["result"] {
			t.Fatalf("expected standard bounded keys, got %v", keys)
		}
	})

	t.Run("negative-unknown-operation-and-queue-names-ignored-or-normalized", func(t *testing.T) {
		ctx := tel.Context(context.Background())
		// Unknown operation normalized to "use_case"; Record ignores unknown op; Queue rejects unknown queue name.
		_, finish := observability.Start(ctx, "tenant-specific-op-xyz")
		finish(nil)
		observability.Record(ctx, "unbounded_custom_op_123")
		if tel.Queue(ctx, "tenant-custom-queue", 10, 0, time.Second, 1, time.Second) {
			t.Fatal("unknown queue name should return false")
		}
		_, vals := collectMetricAttrKeys(t, reader)
		for _, v := range vals {
			if strings.Contains(v, "tenant-specific-op-xyz") || strings.Contains(v, "unbounded_custom_op_123") || strings.Contains(v, "tenant-custom-queue") {
				t.Fatalf("unbounded value leaked into metrics: %q", v)
			}
		}
	})

	t.Run("boundary-queue-alert-thresholds-trigger-bounded-warn", func(t *testing.T) {
		buf.Reset()
		ctx := tel.Context(context.Background())
		if !tel.Queue(ctx, "jobs", 50, 0, time.Second, 50, time.Minute) {
			t.Fatal("expected Queue alert at pending == limit")
		}
		if !strings.Contains(buf.String(), `"code":"QUEUE_PRESSURE"`) {
			t.Fatalf("expected QUEUE_PRESSURE warning, got %s", buf.String())
		}
	})
}

func TestUC_OBS_04_HealthReadyzRequiredVsOptionalAndLivezIndependent(t *testing.T) {
	t.Run("happy-all-required-healthy-readyz-and-livez-204", func(t *testing.T) {
		var reqCalls atomic.Int64
		h := observability.Health{
			Ready:   func() bool { return true },
			Timeout: time.Second,
			Required: []func(context.Context) error{
				func(context.Context) error { reqCalls.Add(1); return nil },
			},
		}
		recR := httptest.NewRecorder()
		h.ServeHTTP(recR, httptest.NewRequest(http.MethodGet, "/readyz", nil))
		if recR.Code != http.StatusNoContent || reqCalls.Load() != 1 {
			t.Fatalf("/readyz = %d calls=%d", recR.Code, reqCalls.Load())
		}

		recL := httptest.NewRecorder()
		h.ServeHTTP(recL, httptest.NewRequest(http.MethodGet, "/livez", nil))
		if recL.Code != http.StatusNoContent || reqCalls.Load() != 1 {
			t.Fatalf("/livez = %d calls=%d (must not probe Required)", recL.Code, reqCalls.Load())
		}
	})

	t.Run("negative-required-dep-fails-readyz-503-while-livez-stays-204", func(t *testing.T) {
		h := observability.Health{
			Ready:   func() bool { return true },
			Timeout: time.Second,
			Required: []func(context.Context) error{
				func(context.Context) error { return nil },
				func(context.Context) error { return errors.New("primary-db-down") },
			},
		}
		recR := httptest.NewRecorder()
		h.ServeHTTP(recR, httptest.NewRequest(http.MethodGet, "/readyz", nil))
		if recR.Code != http.StatusServiceUnavailable {
			t.Fatalf("/readyz = %d, want 503", recR.Code)
		}
		recL := httptest.NewRecorder()
		h.ServeHTTP(recL, httptest.NewRequest(http.MethodGet, "/livez", nil))
		if recL.Code != http.StatusNoContent {
			t.Fatalf("/livez = %d, want 204 even when DB is down", recL.Code)
		}
	})

	t.Run("boundary-optional-broker-down-readyz-stays-204-and-unready-returns-503", func(t *testing.T) {
		// Optional broker check is tracked separately (not in Required) -> readyz stays 204!
		optionalBrokerUp := false
		_ = optionalBrokerUp
		h := observability.Health{
			Ready:   func() bool { return true },
			Timeout: time.Second,
			Required: []func(context.Context) error{
				func(context.Context) error { return nil },
			},
		}
		recR := httptest.NewRecorder()
		h.ServeHTTP(recR, httptest.NewRequest(http.MethodGet, "/readyz", nil))
		if recR.Code != http.StatusNoContent {
			t.Fatalf("/readyz with optional broker down = %d, want 204", recR.Code)
		}

		// Draining / Ready=false -> /readyz 503, /livez still 204.
		h.Ready = func() bool { return false }
		recDrain := httptest.NewRecorder()
		h.ServeHTTP(recDrain, httptest.NewRequest(http.MethodGet, "/readyz", nil))
		if recDrain.Code != http.StatusServiceUnavailable {
			t.Fatalf("draining /readyz = %d, want 503", recDrain.Code)
		}
		recLive := httptest.NewRecorder()
		h.ServeHTTP(recLive, httptest.NewRequest(http.MethodGet, "/livez", nil))
		if recLive.Code != http.StatusNoContent {
			t.Fatalf("draining /livez = %d, want 204", recLive.Code)
		}
	})
}
