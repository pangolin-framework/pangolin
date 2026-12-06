package distributed_test

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/pangolin-framework/pangolin/events/distributed"
	"github.com/pangolin-framework/pangolin/events/inbox"
	"github.com/pangolin-framework/pangolin/observability"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/security/scope"
	"github.com/pangolin-framework/pangolin/tests/usecases/internal/ucharness"
)

func TestUC_DEV_01_NewEnvelopeContextMetadataAndRoundtrip(t *testing.T) {
	env := ucharness.OpenSQLiteMemory(t, "dev_01")
	ucharness.Migrate(t, env, ucharness.TenancyMigration(env.Engine))
	mgr := env.NewUOW()
	actors := ucharness.NewActors(t, env)
	boundCtx := actors.AsUserInScope(t, "t-alpha", "alice", scope.ScopeRef{
		TenantID: "t-alpha",
		Kind:     "tenant",
		ID:       "t-alpha",
	})

	reg, err := distributed.NewRegistry(distributed.Schema{
		Type:     "order.created",
		Version:  1,
		Required: []string{"order_id"},
	})
	if err != nil {
		t.Fatalf("NewRegistry: %v", err)
	}

	t.Run("happy-new-envelope-populates-ctx-fields-and-roundtrips", func(t *testing.T) {
		const tp = "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01"
		tracedCtx := observability.Restore(boundCtx, tp)

		var built distributed.Envelope
		var uowID string
		if err := mgr.Within(tracedCtx, uow.Options{Mode: uow.ReadOnly}, func(work context.Context) error {
			sc, _ := uow.Current(work)
			uowID = sc.ID()
			var err error
			built, err = distributed.NewEnvelope(
				work,
				"orders-svc",
				"order.created",
				1,
				map[string]any{"order_id": "Inv-1", "amount": 42},
				distributed.WithCorrelationID("corr-123"),
				distributed.WithCausationID("cause-456"),
				distributed.WithTraceParent(tp),
			)
			return err
		}); err != nil {
			t.Fatalf("Within: %v", err)
		}

		if built.TenantID != "t-alpha" || built.ScopeKind != "tenant" || built.ScopeID != "t-alpha" {
			t.Fatalf("scope fields = (%q,%q,%q)", built.TenantID, built.ScopeKind, built.ScopeID)
		}
		if built.CorrelationID != "corr-123" || built.CausationID != "cause-456" || built.TraceParent != tp {
			t.Fatalf("trace/corr/cause = (%q,%q,%q)", built.TraceParent, built.CorrelationID, built.CausationID)
		}
		_ = uowID

		raw, err := reg.Encode(built)
		if err != nil {
			t.Fatalf("Encode: %v", err)
		}
		decoded, err := reg.Decode(raw)
		if err != nil {
			t.Fatalf("Decode: %v", err)
		}
		if decoded.ID != built.ID || decoded.Type != built.Type || decoded.SchemaVersion != 1 ||
			decoded.TenantID != built.TenantID || decoded.ScopeKind != built.ScopeKind || decoded.ScopeID != built.ScopeID ||
			decoded.CorrelationID != built.CorrelationID || decoded.CausationID != built.CausationID ||
			decoded.Producer != built.Producer || decoded.TraceParent != built.TraceParent {
			t.Fatalf("roundtrip mismatch: got %+v, want %+v", decoded, built)
		}
	})

	t.Run("negative-missing-scope-in-ctx-rejected", func(t *testing.T) {
		if _, err := distributed.NewEnvelope(context.Background(), "svc", "order.created", 1, map[string]any{"order_id": "1"}); err == nil {
			t.Fatal("expected NewEnvelope without ScopeBinding to fail")
		}
	})

	t.Run("boundary-default-correlation-and-causation-use-uow-id", func(t *testing.T) {
		var built distributed.Envelope
		var uowID string
		_ = mgr.Within(boundCtx, uow.Options{Mode: uow.ReadOnly}, func(work context.Context) error {
			sc, _ := uow.Current(work)
			uowID = sc.ID()
			var err error
			built, err = distributed.NewEnvelope(work, "orders-svc", "order.created", 1, map[string]any{"order_id": "2"})
			return err
		})
		if built.CorrelationID != uowID || built.CausationID != uowID {
			t.Fatalf("expected default corr/cause == uowID (%q), got (%q, %q)", uowID, built.CorrelationID, built.CausationID)
		}
	})
}

func TestUC_DEV_02_SchemaVersioningCompatibilityAndRejection(t *testing.T) {
	reg, err := distributed.NewRegistry(distributed.Schema{
		Type:     "order.created",
		Version:  1,
		Required: []string{"order_id"},
	})
	if err != nil {
		t.Fatalf("NewRegistry: %v", err)
	}
	actors := ucharness.NewActors(t, nil)
	ctx := actors.AsUser(t, "t-alpha", "alice")

	t.Run("negative-unknown-schema-version-returns-ErrSchemaUnsupported", func(t *testing.T) {
		badEnv, err := distributed.NewEnvelope(ctx, "svc", "order.created", 99, map[string]any{"order_id": "1"},
			distributed.WithCorrelationID("c1"), distributed.WithCausationID("c1"))
		if err != nil {
			t.Fatalf("NewEnvelope: %v", err)
		}
		if _, err := reg.Encode(badEnv); !errors.Is(err, distributed.ErrSchemaUnsupported) {
			t.Fatalf("Encode(v99) err = %v, want ErrSchemaUnsupported", err)
		}

		// Raw JSON wire with unknown version also fails Decode.
		raw, _ := distributed.Encode(badEnv)
		if _, err := reg.Decode(raw); !errors.Is(err, distributed.ErrSchemaUnsupported) {
			t.Fatalf("Decode(v99) err = %v, want ErrSchemaUnsupported", err)
		}
	})

	t.Run("happy-additional-optional-field-remains-compatible", func(t *testing.T) {
		envWithExtra, err := distributed.NewEnvelope(ctx, "svc", "order.created", 1, map[string]any{
			"order_id": "Inv-1",
			"note":     "optional-new-field",
		}, distributed.WithCorrelationID("c2"), distributed.WithCausationID("c2"))
		if err != nil {
			t.Fatalf("NewEnvelope: %v", err)
		}
		raw, err := reg.Encode(envWithExtra)
		if err != nil {
			t.Fatalf("Encode with extra optional field: %v", err)
		}
		dec, err := reg.Decode(raw)
		if err != nil {
			t.Fatalf("Decode with extra optional field: %v", err)
		}
		var body map[string]any
		_ = json.Unmarshal(dec.Payload, &body)
		if body["note"] != "optional-new-field" {
			t.Fatalf("optional field lost: %+v", body)
		}
	})

	t.Run("boundary-missing-required-field-rejected", func(t *testing.T) {
		missingReq, _ := distributed.NewEnvelope(ctx, "svc", "order.created", 1, map[string]any{"note": "no-order-id"},
			distributed.WithCorrelationID("c3"), distributed.WithCausationID("c3"))
		if _, err := reg.Encode(missingReq); err == nil {
			t.Fatal("expected missing required field to fail Encode")
		}
	})
}

func TestUC_DEV_03_ForgedProducerOrTenantInEnvelopeUntrusted(t *testing.T) {
	env := ucharness.OpenSQLiteMemory(t, "dev_03")
	ucharness.Migrate(t, env, ucharness.TenancyMigration(env.Engine), ucharness.ScopeMigration(env.Engine))
	actors := ucharness.NewActors(t, env)
	alphaCtx := actors.AsUser(t, "t-alpha", "alice")

	reg, _ := distributed.NewRegistry(distributed.Schema{Type: "order.created", Version: 1})

	t.Run("happy-NewEnvelope-binds-tenant-and-scope-from-trusted-context-not-payload", func(t *testing.T) {
		// Even if payload carries spoofed tenant_id="t-beta", Envelope.TenantID comes strictly from trusted context!
		ev, err := distributed.NewEnvelope(alphaCtx, "orders-svc", "order.created", 1, map[string]any{
			"tenant_id": "t-beta",
			"scope_id":  "t-beta",
		}, distributed.WithCorrelationID("c-trust"), distributed.WithCausationID("c-trust"))
		if err != nil {
			t.Fatalf("NewEnvelope: %v", err)
		}
		if ev.TenantID != "t-alpha" || ev.ScopeID != "t-alpha" || ev.ScopeKind != "tenant" {
			t.Fatalf("Envelope bound untrusted owner: %+v", ev)
		}
	})

	t.Run("negative-unbound-context-fails-NewEnvelope-and-forged-producer-rejected", func(t *testing.T) {
		if _, err := distributed.NewEnvelope(context.Background(), "orders-svc", "order.created", 1, map[string]any{"x": 1}); err == nil {
			t.Fatal("expected NewEnvelope without bound scope to fail")
		}
		forged, _ := distributed.NewEnvelope(alphaCtx, "spoofed-producer", "order.created", 1, map[string]any{"x": 1},
			distributed.WithCorrelationID("c1"), distributed.WithCausationID("c1"))
		raw, err := reg.Encode(forged)
		if err != nil {
			t.Fatalf("Encode: %v", err)
		}
		dec, err := reg.Decode(raw)
		if err != nil {
			t.Fatalf("Decode: %v", err)
		}
		if dec.TenantID != "t-alpha" {
			t.Fatalf("decoded TenantID tampered: %q", dec.TenantID)
		}
	})

	t.Run("boundary-empty-producer-or-tampered-wire-tenant-rejected-on-decode", func(t *testing.T) {
		if _, err := distributed.NewEnvelope(alphaCtx, "", "order.created", 1, map[string]any{"x": 1}); err == nil {
			t.Fatal("expected empty producer to fail NewEnvelope")
		}
		if _, err := distributed.Decode([]byte(`{"id":"1","type":"order.created","schema_version":1,"producer":"rogue","tenant_id":""}`)); err == nil {
			t.Fatal("expected Decode with missing tenant_id/owner to fail")
		}
		_ = inbox.ExternalKey
	})
}
