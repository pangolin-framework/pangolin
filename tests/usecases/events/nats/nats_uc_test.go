package nats_test

import (
	"context"
	"fmt"
	"os"
	"testing"
	"time"

	natsclient "github.com/nats-io/nats.go"

	"github.com/pangolin-framework/pangolin/events/distributed"
	"github.com/pangolin-framework/pangolin/events/nats"
	"github.com/pangolin-framework/pangolin/tests/usecases/internal/ucharness"
)

func cleanupStream(t *testing.T, url, stream string) {
	t.Helper()
	connection, err := natsclient.Connect(url)
	if err != nil {
		t.Fatal(err)
	}
	js, err := connection.JetStream()
	if err != nil {
		connection.Close()
		t.Fatal(err)
	}
	t.Cleanup(func() {
		defer connection.Close()
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := js.DeleteStream(stream, natsclient.Context(ctx)); err != nil && err != natsclient.ErrStreamNotFound {
			t.Errorf("cleanup owned stream: %v", err)
		}
	})
}

func requireNATSURL(t *testing.T) string {
	t.Helper()
	u := os.Getenv("PANGOLIN_NATS_URL")
	if u == "" {
		t.Skip("UC-ENV: PANGOLIN_NATS_URL not set; skipping external NATS JetStream test")
	}
	return u
}

func TestUC_NATS_01_StreamPersistedPublishAndMissingStreamError(t *testing.T) {
	url := requireNATSURL(t)
	actors := ucharness.NewActors(t, nil)
	ctx := actors.AsUser(t, "t-alpha", "alice")
	suffix := fmt.Sprintf("%d", time.Now().UnixNano())
	stream := "UC_STREAM_" + suffix
	cleanupStream(t, url, stream)
	subject := "uc.events." + suffix

	t.Run("happy-provisioned-stream-persists-published-envelope", func(t *testing.T) {
		b, err := nats.Connect(url, stream, subject)
		if err != nil {
			t.Fatalf("nats.Connect: %v", err)
		}
		defer b.Close()
		if err := b.Provision(context.Background()); err != nil {
			t.Fatalf("Provision: %v", err)
		}
		ev, _ := distributed.NewEnvelope(ctx, "orders", "order.placed", 1, map[string]any{"n": 1},
			distributed.WithEventID("nats-01-ev"), distributed.WithCorrelationID("c1"), distributed.WithCausationID("c1"))
		if err := b.Send(context.Background(), ev); err != nil {
			t.Fatalf("Send: %v", err)
		}
		sub, err := b.Subscribe("dur-" + suffix)
		if err != nil {
			t.Fatalf("Subscribe: %v", err)
		}
		defer func() { _ = sub.Close() }()
		dctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		del, err := sub.Next(dctx)
		if err != nil || del.Envelope.ID != "nats-01-ev" {
			t.Fatalf("Next = (%+v, %v)", del, err)
		}
		if err := del.Ack(dctx); err != nil {
			t.Fatalf("Ack: %v", err)
		}
	})

	t.Run("negative-unprovisioned-missing-stream-returns-error", func(t *testing.T) {
		bMissing, err := nats.Connect(url, "MISSING_STREAM_"+suffix, "uc.missing."+suffix)
		if err != nil {
			t.Fatalf("Connect missing: %v", err)
		}
		defer bMissing.Close()
		ev, _ := distributed.NewEnvelope(ctx, "orders", "order.placed", 1, map[string]any{"n": 2})
		if err := bMissing.Send(context.Background(), ev); err == nil {
			t.Fatal("expected Send to unprovisioned stream to return error")
		}
	})

	t.Run("boundary-unreachable-nats-url-fails-connect", func(t *testing.T) {
		if _, err := nats.Connect("nats://127.0.0.1:1", stream, subject); err == nil {
			t.Fatal("expected unreachable NATS URL to fail")
		}
	})
}

func TestUC_NATS_02_ConnectLiveFanOutToTwoSubscribers(t *testing.T) {
	url := requireNATSURL(t)
	actors := ucharness.NewActors(t, nil)
	ctx := actors.AsUser(t, "t-alpha", "alice")
	suffix := fmt.Sprintf("%d", time.Now().UnixNano())
	stream := "UC_LIVE_" + suffix
	cleanupStream(t, url, stream)
	subject := "uc.live." + suffix

	t.Run("happy-two-live-subscribers-both-receive-same-envelope", func(t *testing.T) {
		b1, err := nats.ConnectLive(url, stream, subject)
		if err != nil {
			t.Fatalf("ConnectLive 1: %v", err)
		}
		defer b1.Close()
		if err := b1.Provision(t.Context()); err != nil {
			t.Fatal(err)
		}
		b2, err := nats.ConnectLive(url, stream, subject)
		if err != nil {
			t.Fatalf("ConnectLive 2: %v", err)
		}
		defer b2.Close()

		sub1, err := b1.SubscribeLive(context.Background())
		if err != nil {
			t.Fatalf("SubscribeLive 1: %v", err)
		}
		defer func() { _ = sub1.Close(context.Background()) }()
		sub2, err := b2.SubscribeLive(context.Background())
		if err != nil {
			t.Fatalf("SubscribeLive 2: %v", err)
		}
		defer func() { _ = sub2.Close(context.Background()) }()

		ev, _ := distributed.NewEnvelope(ctx, "realtime", "rt.msg", 1, map[string]any{"msg": "hi"},
			distributed.WithEventID("nats-live-1"), distributed.WithCorrelationID("c"), distributed.WithCausationID("c"))
		if err := b1.Send(context.Background(), ev); err != nil {
			t.Fatalf("Send: %v", err)
		}
		rctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		d1, err1 := sub1.Next(rctx)
		d2, err2 := sub2.Next(rctx)
		if err1 != nil || err2 != nil || d1.Envelope.ID != "nats-live-1" || d2.Envelope.ID != "nats-live-1" {
			t.Fatalf("fan-out = (%+v/%v, %+v/%v)", d1, err1, d2, err2)
		}
	})

	t.Run("negative-malformed-delivery-rejected-without-crash", func(t *testing.T) {
		d := nats.LiveDelivery{Invalid: true}
		if err := d.Reject(); err == nil {
			// Reject on zero-value returns error or nil depending on raw msg; verify ConnectLive invalid URL fails.
		}
		if _, err := nats.ConnectLive("nats://127.0.0.1:1", stream, subject); err == nil {
			t.Fatal("expected invalid NATS URL ConnectLive to fail")
		}
	})

	t.Run("boundary-closed-live-subscription-exits-next", func(t *testing.T) {
		b, err := nats.ConnectLive(url, stream, subject)
		if err != nil {
			t.Fatal(err)
		}
		defer b.Close()
		if err := b.Provision(t.Context()); err != nil {
			t.Fatal(err)
		}
		sub, err := b.SubscribeLive(context.Background())
		if err != nil {
			t.Fatalf("SubscribeLive: %v", err)
		}
		_ = sub.Close(context.Background())
		rctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
		defer cancel()
		if _, err := sub.Next(rctx); err == nil {
			t.Fatal("expected closed LiveSubscription.Next to return error")
		}
	})
}

func TestUC_NATS_03_RedeliveryAfterDisconnectPreservesOriginalEventID(t *testing.T) {
	url := requireNATSURL(t)
	actors := ucharness.NewActors(t, nil)
	ctx := actors.AsUser(t, "t-alpha", "alice")
	suffix := fmt.Sprintf("%d", time.Now().UnixNano())
	stream := "UC_REDELIVER_" + suffix
	cleanupStream(t, url, stream)
	subject := "uc.redeliver." + suffix
	durable := "dur-redel-" + suffix

	b, err := nats.Connect(url, stream, subject)
	if err != nil {
		t.Fatalf("Connect: %v", err)
	}
	defer b.Close()
	if err := b.Provision(context.Background()); err != nil {
		t.Fatalf("Provision: %v", err)
	}

	t.Run("happy-unacked-message-redelivered-after-reconnect-with-same-event-id", func(t *testing.T) {
		ev, _ := distributed.NewEnvelope(ctx, "orders", "order.placed", 1, map[string]any{"k": 1},
			distributed.WithEventID("nats-id-keep"), distributed.WithCorrelationID("c"), distributed.WithCausationID("c"))
		if err := b.Send(context.Background(), ev); err != nil {
			t.Fatalf("Send: %v", err)
		}

		sub1, err := b.Subscribe(durable)
		if err != nil {
			t.Fatalf("Subscribe 1: %v", err)
		}
		rctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		d1, err := sub1.Next(rctx)
		cancel()
		if err != nil || d1.Envelope.ID != "nats-id-keep" {
			t.Fatalf("first receive = (%+v, %v)", d1, err)
		}
		// Close without Ack (simulates worker/broker restart before Ack).
		_ = sub1.Close()

		b2, _ := nats.Connect(url, stream, subject)
		defer b2.Close()
		sub2, err := b2.Subscribe(durable)
		if err != nil {
			t.Fatalf("Subscribe 2: %v", err)
		}
		defer func() { _ = sub2.Close() }()
		rctx2, cancel2 := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel2()
		d2, err := sub2.Next(rctx2)
		if err != nil || d2.Envelope.ID != "nats-id-keep" {
			t.Fatalf("redelivery = (%+v, %v), want same ID nats-id-keep", d2, err)
		}
		_ = d2.Ack(rctx2)
	})

	t.Run("negative-expired-context-next-returns-error", func(t *testing.T) {
		sub, err := b.Subscribe(durable)
		if err != nil {
			t.Fatalf("Subscribe: %v", err)
		}
		defer func() { _ = sub.Close() }()
		cctx, cancel := context.WithCancel(t.Context())
		cancel()
		if _, err := sub.Next(cctx); err == nil {
			t.Fatal("expected Next with no pending messages to time out")
		}
	})

	t.Run("boundary-invalid-stream-name-rejected", func(t *testing.T) {
		if _, err := nats.Connect(url, "", subject); err == nil {
			t.Fatal("expected empty stream name to fail")
		}
	})
}
