package observability_test

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/pangolin-framework/pangolin/observability"
	"go.opentelemetry.io/otel/attribute"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace"
)

// DEFECT(UC-OBS-01): observability.Start records operation_id in JSON logs only and omits attribute "operation_id" on the OpenTelemetry span.
func TestUC_OBS_01_SpanCarriesOperationIDAndTraceParentRestore(t *testing.T) {
	sr := tracetest.NewSpanRecorder()
	tp := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(sr))
	defer func() { _ = tp.Shutdown(context.Background()) }()

	reader := sdkmetric.NewManualReader()
	mp := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	defer func() { _ = mp.Shutdown(context.Background()) }()

	t.Run("happy-span-carries-operation-id-and-traceparent-restores-across-hops", func(t *testing.T) {
		var buf bytes.Buffer
		tel, err := observability.New(tp, mp, &buf, "orders")
		if err != nil {
			t.Fatalf("observability.New: %v", err)
		}
		ctx := tel.Context(context.Background())
		ctx = observability.WithOperation(ctx, "op-uc-obs-01")
		if got := observability.OperationID(ctx); got != "op-uc-obs-01" {
			t.Fatalf("OperationID = %q, want op-uc-obs-01", got)
		}

		opCtx, finish := observability.Start(ctx, "use_case")
		tpHeader := observability.TraceParent(opCtx)
		if !strings.HasPrefix(tpHeader, "00-") {
			t.Fatalf("expected W3C traceparent, got %q", tpHeader)
		}
		rootTraceID := trace.SpanContextFromContext(opCtx).TraceID()
		finish(nil)

		// Propagate traceparent into a fresh background context via Restore.
		restored := observability.Restore(tel.Context(context.Background()), tpHeader)
		restored = observability.WithOperation(restored, "op-uc-obs-01-child")
		childCtx, finishChild := observability.Start(restored, "consumer")
		childTraceID := trace.SpanContextFromContext(childCtx).TraceID()
		finishChild(nil)

		if childTraceID != rootTraceID {
			t.Fatalf("restored child TraceID = %s, want %s", childTraceID, rootTraceID)
		}

		// Verify structured log carries operation_id and matching trace_id.
		lines := strings.Split(strings.TrimSpace(buf.String()), "\n")
		if len(lines) != 2 {
			t.Fatalf("expected 2 log lines, got %d: %s", len(lines), buf.String())
		}
		var firstLog map[string]any
		if err := json.Unmarshal([]byte(lines[0]), &firstLog); err != nil {
			t.Fatalf("unmarshal log: %v", err)
		}
		if firstLog["operation_id"] != "op-uc-obs-01" || firstLog["trace_id"] != rootTraceID.String() {
			t.Fatalf("unexpected log fields: %+v", firstLog)
		}

		// Verify the OTel span itself carries operation_id attribute.
		spans := sr.Ended()
		if len(spans) < 2 {
			t.Fatalf("expected >= 2 ended spans, got %d", len(spans))
		}
		var hasOpAttr bool
		for _, kv := range spans[0].Attributes() {
			if kv.Key == attribute.Key("operation_id") && kv.Value.AsString() == "op-uc-obs-01" {
				hasOpAttr = true
				break
			}
		}
		if !hasOpAttr {
			t.Fatalf("span %q missing operation_id attribute; got attrs=%+v", spans[0].Name(), spans[0].Attributes())
		}
	})

	t.Run("negative-invalid-traceparent-ignored-and-unsafe-operation-id-sanitized", func(t *testing.T) {
		var buf bytes.Buffer
		tel, _ := observability.New(tp, mp, &buf, "orders")

		// Invalid traceparent does not install a valid remote span context.
		badCtx := observability.Restore(tel.Context(context.Background()), "not-a-valid-traceparent")
		if sc := trace.SpanContextFromContext(badCtx); sc.IsValid() {
			t.Fatalf("invalid traceparent must not yield valid SpanContext: %+v", sc)
		}

		// Unsafe operation ID containing spaces/newlines is replaced with a safe random token.
		safeCtx := observability.WithOperation(badCtx, "bad op\nid with spaces")
		got := observability.OperationID(safeCtx)
		if got == "" || strings.ContainsAny(got, " \n") {
			t.Fatalf("unsafe operation ID was not sanitized: %q", got)
		}
	})

	t.Run("boundary-start-without-telemetry-is-safe-noop-and-empty-restore-preserves-empty", func(t *testing.T) {
		ctx, finish := observability.Start(context.Background(), "unknown_op")
		finish(nil)
		if tpHeader := observability.TraceParent(ctx); tpHeader != "" {
			t.Fatalf("expected empty traceparent when no span active, got %q", tpHeader)
		}
		restored := observability.Restore(context.Background(), "")
		if sc := trace.SpanContextFromContext(restored); sc.IsValid() {
			t.Fatalf("empty traceparent must not yield valid SpanContext: %+v", sc)
		}
	})
}
