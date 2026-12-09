package realtime_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	natsgo "github.com/nats-io/nats.go"
	"github.com/pangolin-framework/pangolin/events/distributed"
	"github.com/pangolin-framework/pangolin/events/nats"
	"github.com/pangolin-framework/pangolin/modules/realtime"
	"github.com/pangolin-framework/pangolin/modules/realtime/jetstream"
	"github.com/pangolin-framework/pangolin/security/identity"
	"github.com/pangolin-framework/pangolin/security/scope"
	"github.com/pangolin-framework/pangolin/tests/usecases/internal/ucharness"
)

func p1NewCustomHub(t *testing.T, queueSize int, waitBlock <-chan struct{}, entered chan<- struct{}) (*realtime.Hub, *ucharness.Actors) {
	t.Helper()
	env := ucharness.OpenSQLiteMemory(t, "rtm_p1")
	ucharness.Migrate(t, env,
		ucharness.TenancyMigration(env.Engine),
		ucharness.ScopeMigration(env.Engine),
		ucharness.EventsMigration(env.Engine),
	)
	actors := ucharness.NewActors(t, env)
	actors.EnsureScope(t, scope.ScopeRef{TenantID: "t-alpha", Kind: "tenant", ID: "t-alpha"})
	actors.EnsureScope(t, scope.ScopeRef{TenantID: "t-beta", Kind: "tenant", ID: "t-beta"})
	actors.GrantTenant(t, "t-alpha", scope.PrincipalRef{ID: "alice", Kind: "user"}, 1)
	actors.GrantTenant(t, "t-beta", scope.PrincipalRef{ID: "bob", Kind: "user"}, 1)

	pipe, err := identity.NewPipeline(rtmCredVerifier{})
	if err != nil {
		t.Fatalf("identity.NewPipeline: %v", err)
	}
	var methods []realtime.Method
	if waitBlock != nil {
		methods = append(methods, realtime.Method{
			Name:   "wait",
			Access: realtime.Access{Permission: "rt.wait"},
			Invoke: func(ctx context.Context, _ []json.RawMessage) (any, error) {
				if entered != nil {
					close(entered)
				}
				select {
				case <-waitBlock:
					return "done", nil
				case <-ctx.Done():
					return nil, ctx.Err()
				}
			},
		})
	}
	hub, err := realtime.New(realtime.Options{
		Producer:         "api-node-1",
		Connect:          realtime.Access{Permission: "rt.connect"},
		MaxConnections:   16,
		MaxSubscriptions: 8,
		QueueSize:        queueSize,
		MaxPayload:       16 * 1024,
		MaxOperations:    16,
		OperationTimeout: 2 * time.Second,
		Channels: []realtime.Channel{{
			Name:      "orders",
			Target:    "orderUpdated",
			Kinds:     []string{"tenant"},
			Publish:   realtime.Access{Permission: "rt.publish"},
			Subscribe: realtime.Access{Permission: "rt.sub"},
			Receive:   realtime.Access{Permission: "rt.recv"},
		}},
		Methods: methods,
	}, pipe, actors.Resolver, actors.Registry, nil)
	if err != nil {
		t.Fatalf("realtime.New: %v", err)
	}
	return hub, actors
}

func TestUC_RTM_06_TwoNodesJetStreamRoutesToOwnClientsControlExcluded(t *testing.T) {
	t.Run("happy-two-jetstream-nodes-deliver-to-own-clients-and-exclude-control", func(t *testing.T) {
		natsURL := strings.TrimSpace(os.Getenv("PANGOLIN_REALTIME_NATS_URL"))
		if natsURL == "" {
			t.Skip("UC-ENV: PANGOLIN_REALTIME_NATS_URL not configured for multi-node JetStream test")
		}

		stream := fmt.Sprintf("PANGOLIN_UC_RTM_%d", time.Now().UnixNano())
		subject := stream + ".events"
		nc, err := natsgo.Connect(natsURL)
		if err != nil {
			t.Fatalf("natsgo.Connect: %v", err)
		}
		defer nc.Close()
		js, err := nc.JetStream()
		if err != nil {
			t.Fatalf("JetStream: %v", err)
		}
		if _, err := js.AddStream(&natsgo.StreamConfig{
			Name:       stream,
			Subjects:   []string{subject},
			Storage:    natsgo.FileStorage,
			Retention:  natsgo.LimitsPolicy,
			MaxBytes:   4 << 20,
			MaxMsgSize: 1 << 20,
			MaxAge:     time.Hour,
		}); err != nil {
			t.Fatalf("AddStream: %v", err)
		}
		defer func() { _ = js.DeleteStream(stream) }()

		broker1, err := nats.ConnectLive(natsURL, stream, subject)
		if err != nil {
			t.Fatalf("ConnectLive node1: %v", err)
		}
		defer broker1.Close()
		broker2, err := nats.ConnectLive(natsURL, stream, subject)
		if err != nil {
			t.Fatalf("ConnectLive node2: %v", err)
		}
		defer broker2.Close()

		hub1, _ := p1NewCustomHub(t, 8, nil, nil)
		hub2, _ := p1NewCustomHub(t, 8, nil, nil)
		defer hub1.Cancel()
		defer hub2.Cancel()

		rec1, err := jetstream.Start(context.Background(), broker1, hub1, 16)
		if err != nil {
			t.Fatalf("jetstream.Start node1: %v", err)
		}
		defer func() { _ = rec1.Close(context.Background()) }()
		rec2, err := jetstream.Start(context.Background(), broker2, hub2, 16)
		if err != nil {
			t.Fatalf("jetstream.Start node2: %v", err)
		}
		defer func() { _ = rec2.Close(context.Background()) }()

		aliceCred := identity.Credential{Kind: identity.BearerKind, Value: "alice-t-alpha"}
		bobCred := identity.Credential{Kind: identity.BearerKind, Value: "bob-t-beta"}
		aliceSubj1, err := hub1.Authenticate(context.Background(), aliceCred)
		if err != nil {
			t.Fatalf("alice1 Auth: %v", err)
		}
		aliceSubj2, err := hub2.Authenticate(context.Background(), aliceCred)
		if err != nil {
			t.Fatalf("alice2 Auth: %v", err)
		}
		bobSubj, err := hub2.Authenticate(context.Background(), bobCred)
		if err != nil {
			t.Fatalf("bob Auth: %v", err)
		}

		sNode1, err := hub1.Open(context.Background(), aliceCred, aliceSubj1)
		if err != nil {
			t.Fatalf("Open node1: %v", err)
		}
		defer sNode1.Close()
		sNode2, err := hub2.Open(context.Background(), aliceCred, aliceSubj2)
		if err != nil {
			t.Fatalf("Open node2: %v", err)
		}
		defer sNode2.Close()
		sControl, err := hub2.Open(context.Background(), bobCred, bobSubj)
		if err != nil {
			t.Fatalf("Open control: %v", err)
		}
		defer sControl.Close()

		subAlpha, _ := json.Marshal(map[string]string{"Tenant": "t-alpha", "Kind": "tenant", "ID": "t-alpha", "Channel": "orders"})
		subBeta, _ := json.Marshal(map[string]string{"Tenant": "t-beta", "Kind": "tenant", "ID": "t-beta", "Channel": "orders"})
		if _, err := sNode1.Invoke(sNode1.Context(), "subscribe", []json.RawMessage{subAlpha}); err != nil {
			t.Fatalf("sNode1 subscribe: %v", err)
		}
		if _, err := sNode2.Invoke(sNode2.Context(), "subscribe", []json.RawMessage{subAlpha}); err != nil {
			t.Fatalf("sNode2 subscribe: %v", err)
		}
		if _, err := sControl.Invoke(sControl.Context(), "subscribe", []json.RawMessage{subBeta}); err != nil {
			t.Fatalf("sControl subscribe: %v", err)
		}

		route := jetstream.Route{Realtime: broker1}
		ev := distributed.Envelope{
			ID: "rtm-js-1", Type: realtime.EventType, SchemaVersion: 1,
			OccurredAt: time.Now().UTC(), TenantID: "t-alpha", ScopeKind: "tenant", ScopeID: "t-alpha",
			CorrelationID: "rtm-js-1", Producer: "api-node-1",
			Payload: json.RawMessage(`{"channel":"orders","user_id":"alice","data":{"ok":true}}`),
		}
		if err := route.Send(context.Background(), ev); err != nil {
			t.Fatalf("route.Send: %v", err)
		}

		for idx, sess := range []*realtime.Session{sNode1, sNode2} {
			select {
			case d := <-sess.Pending():
				var gotID string
				if err := sess.WriteDelivery(d, func(_ context.Context, _ string, n realtime.Notification) error {
					gotID = n.ID
					return nil
				}); err != nil || gotID != "rtm-js-1" {
					t.Fatalf("node %d delivery err=%v id=%q", idx+1, err, gotID)
				}
			case <-time.After(5 * time.Second):
				t.Fatalf("node %d did not receive notification", idx+1)
			}
		}
		select {
		case d := <-sControl.Pending():
			t.Fatalf("control group unexpectedly received t-alpha delivery: %+v", d)
		//archguard:allow-test-wait reason=live NATS JetStream negative-delivery window confirming cross-tenant isolation
		case <-time.After(250 * time.Millisecond):
		}
	})

	t.Run("negative-receiver-start-and-route-reject-invalid-inputs", func(t *testing.T) {
		hub, _ := p1NewCustomHub(t, 4, nil, nil)
		defer hub.Cancel()
		if _, err := jetstream.Start(context.Background(), nil, nil, 4); !errors.Is(err, realtime.ErrInvalid) {
			t.Fatalf("nil hub Start err = %v, want ErrInvalid", err)
		}
		if _, err := jetstream.Start(context.Background(), nil, hub, 0); !errors.Is(err, realtime.ErrInvalid) {
			t.Fatalf("zero dedup Start err = %v, want ErrInvalid", err)
		}
		if err := (jetstream.Route{}).Send(context.Background(), distributed.Envelope{Type: realtime.EventType}); !errors.Is(err, realtime.ErrInvalid) {
			t.Fatalf("empty Route.Send err = %v, want ErrInvalid", err)
		}
	})

	t.Run("boundary-route-separates-realtime-vs-default-publisher", func(t *testing.T) {
		var rtCalls, defCalls int
		route := jetstream.Route{
			Realtime: p1BrokerFunc(func(_ context.Context, ev distributed.Envelope) error {
				rtCalls++
				return nil
			}),
			Default: p1BrokerFunc(func(_ context.Context, ev distributed.Envelope) error {
				defCalls++
				return nil
			}),
		}
		if err := route.Send(context.Background(), distributed.Envelope{Type: realtime.EventType, ID: "1"}); err != nil {
			t.Fatalf("realtime Send: %v", err)
		}
		if err := route.Send(context.Background(), distributed.Envelope{Type: "other.event", ID: "2"}); err != nil {
			t.Fatalf("default Send: %v", err)
		}
		if rtCalls != 1 || defCalls != 1 {
			t.Fatalf("unexpected route counts rt=%d def=%d", rtCalls, defCalls)
		}
	})
}

type p1BrokerFunc func(context.Context, distributed.Envelope) error

func (f p1BrokerFunc) Send(ctx context.Context, ev distributed.Envelope) error { return f(ctx, ev) }

func TestUC_RTM_07_SlowClientEvictedAndBoundedDrain(t *testing.T) {
	t.Run("happy-slow-session-evicted-when-queue-full-fast-session-unaffected", func(t *testing.T) {
		hub, _ := p1NewCustomHub(t, 1, nil, nil)
		defer hub.Cancel()

		cred := identity.Credential{Kind: identity.BearerKind, Value: "alice-t-alpha"}
		subj, err := hub.Authenticate(context.Background(), cred)
		if err != nil {
			t.Fatalf("Authenticate: %v", err)
		}
		slow, err := hub.Open(context.Background(), cred, subj)
		if err != nil {
			t.Fatalf("Open slow: %v", err)
		}
		fast, err := hub.Open(context.Background(), cred, subj)
		if err != nil {
			t.Fatalf("Open fast: %v", err)
		}
		defer fast.Close()

		subAlpha, _ := json.Marshal(map[string]string{"Tenant": "t-alpha", "Kind": "tenant", "ID": "t-alpha", "Channel": "orders"})
		for _, s := range []*realtime.Session{slow, fast} {
			if _, err := s.Invoke(s.Context(), "subscribe", []json.RawMessage{subAlpha}); err != nil {
				t.Fatalf("subscribe: %v", err)
			}
		}

		// Event 1 fills slow's queue (capacity 1); fast drains immediately.
		ev1 := distributed.Envelope{
			ID: "ev-1", Type: realtime.EventType, SchemaVersion: 1,
			OccurredAt: time.Now().UTC(), TenantID: "t-alpha", ScopeKind: "tenant", ScopeID: "t-alpha",
			Producer: "api-node-1", Payload: json.RawMessage(`{"channel":"orders","data":{"n":1}}`),
		}
		if err := hub.AcceptEvent(context.Background(), ev1); err != nil {
			t.Fatalf("AcceptEvent 1: %v", err)
		}
		d1 := <-fast.Pending()
		if err := fast.WriteDelivery(d1, func(context.Context, string, realtime.Notification) error { return nil }); err != nil {
			t.Fatalf("fast WriteDelivery 1: %v", err)
		}

		// Event 2 overflows slow's queue -> slow is evicted/closed; fast still gets event 2.
		ev2 := ev1
		ev2.ID = "ev-2"
		if err := hub.AcceptEvent(context.Background(), ev2); err != nil {
			t.Fatalf("AcceptEvent 2: %v", err)
		}
		if slow.Context().Err() == nil {
			t.Fatal("expected slow session to be closed on queue overflow")
		}
		select {
		case d2 := <-fast.Pending():
			if err := fast.WriteDelivery(d2, func(context.Context, string, realtime.Notification) error { return nil }); err != nil {
				t.Fatalf("fast WriteDelivery 2: %v", err)
			}
		case <-time.After(time.Second):
			t.Fatal("fast session did not receive event 2 after slow eviction")
		}
	})

	t.Run("negative-evicted-session-rejects-invoke-and-foreign-delivery", func(t *testing.T) {
		hub, _ := p1NewCustomHub(t, 1, nil, nil)
		defer hub.Cancel()
		cred := identity.Credential{Kind: identity.BearerKind, Value: "alice-t-alpha"}
		subj, _ := hub.Authenticate(context.Background(), cred)
		slow, _ := hub.Open(context.Background(), cred, subj)
		fast, _ := hub.Open(context.Background(), cred, subj)
		defer fast.Close()

		subAlpha, _ := json.Marshal(map[string]string{"Tenant": "t-alpha", "Kind": "tenant", "ID": "t-alpha", "Channel": "orders"})
		_, _ = slow.Invoke(slow.Context(), "subscribe", []json.RawMessage{subAlpha})
		_, _ = fast.Invoke(fast.Context(), "subscribe", []json.RawMessage{subAlpha})

		ev := distributed.Envelope{
			ID: "ev-a", Type: realtime.EventType, SchemaVersion: 1,
			OccurredAt: time.Now().UTC(), TenantID: "t-alpha", ScopeKind: "tenant", ScopeID: "t-alpha",
			Producer: "api-node-1", Payload: json.RawMessage(`{"channel":"orders","data":{"n":1}}`),
		}
		_ = hub.AcceptEvent(context.Background(), ev)
		ev.ID = "ev-b"
		_ = hub.AcceptEvent(context.Background(), ev)

		if _, err := slow.Invoke(slow.Context(), "subscribe", []json.RawMessage{subAlpha}); err == nil {
			t.Fatal("expected Invoke on evicted slow session to fail")
		}
		dSlow := <-slow.Pending()
		if err := fast.WriteDelivery(dSlow, func(context.Context, string, realtime.Notification) error { return nil }); !errors.Is(err, realtime.ErrInvalid) {
			t.Fatalf("foreign WriteDelivery err = %v, want ErrInvalid", err)
		}
	})

	t.Run("boundary-bounded-drain-returns-within-deadline-and-closes-sessions", func(t *testing.T) {
		waitBlock := make(chan struct{})
		entered := make(chan struct{})
		hub, _ := p1NewCustomHub(t, 2, waitBlock, entered)

		cred := identity.Credential{Kind: identity.BearerKind, Value: "alice-t-alpha"}
		subj, err := hub.Authenticate(context.Background(), cred)
		if err != nil {
			t.Fatalf("Authenticate: %v", err)
		}
		sess, err := hub.Open(context.Background(), cred, subj)
		if err != nil {
			t.Fatalf("Open: %v", err)
		}
		done := make(chan error, 1)
		go func() {
			_, err := sess.Invoke(sess.Context(), "wait", nil)
			done <- err
		}()
		select {
		case <-entered:
		case <-time.After(time.Second):
			t.Fatal("wait operation did not enter")
		}

		if err := hub.Quiesce(context.Background()); err != nil {
			t.Fatalf("Quiesce: %v", err)
		}
		if _, err := sess.Invoke(sess.Context(), "wait", nil); !errors.Is(err, realtime.ErrClosed) {
			t.Fatalf("Invoke after Quiesce err = %v, want ErrClosed", err)
		}

		drainCtx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
		defer cancel()
		start := time.Now()
		err = hub.Drain(drainCtx)
		elapsed := time.Since(start)
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("bounded Drain err = %v, want DeadlineExceeded", err)
		}
		if elapsed > time.Second {
			t.Fatalf("Drain exceeded bounded timeout: %v", elapsed)
		}
		if sess.Context().Err() == nil {
			t.Fatal("Drain did not cancel open session")
		}
		close(waitBlock)
		<-done
	})
}
