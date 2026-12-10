package nats

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/nats-io/nats.go"
	"github.com/pangolin-framework/pangolin/events/distributed"
	"testing"
	"time"
)

func TestBrokerRejectsInvalidConfigurationAndEnvelope(t *testing.T) {
	if _, e := Connect("nats://127.0.0.1:1", "", "subject"); e == nil {
		t.Fatal("missing stream")
	}
	if _, e := Connect("nats://127.0.0.1:1", "stream", ""); e == nil {
		t.Fatal("missing subject")
	}
	if _, e := Connect(":invalid", "stream", "subject"); e == nil {
		t.Fatal("invalid address")
	}
	b := &Broker{}
	if e := b.Send(context.Background(), distributed.Envelope{}); e == nil {
		t.Fatal("invalid event")
	}
}

type jetStreamStub struct {
	nats.JetStreamContext
	info                              *nats.StreamInfo
	infoErr, publishErr, subscribeErr error
	ack                               *nats.PubAck
}

func (s jetStreamStub) StreamInfo(string, ...nats.JSOpt) (*nats.StreamInfo, error) {
	return s.info, s.infoErr
}
func (s jetStreamStub) PublishMsg(*nats.Msg, ...nats.PubOpt) (*nats.PubAck, error) {
	return s.ack, s.publishErr
}
func (s jetStreamStub) AddStream(*nats.StreamConfig, ...nats.JSOpt) (*nats.StreamInfo, error) {
	return s.info, s.infoErr
}
func (s jetStreamStub) PullSubscribe(string, string, ...nats.SubOpt) (*nats.Subscription, error) {
	return nil, s.subscribeErr
}
func TestNATSDurableAcknowledgementGuards(t *testing.T) {
	event := distributed.Envelope{ID: "event", Type: "fact", SchemaVersion: 1, OccurredAt: time.Now(), TenantID: "t", ScopeKind: "tenant", ScopeID: "t", CorrelationID: "op", Producer: "producer", Payload: json.RawMessage(`{}`)}
	file := &nats.StreamInfo{Config: nats.StreamConfig{Storage: nats.FileStorage}}
	cause := errors.New("broker response lost")
	for _, stub := range []jetStreamStub{{infoErr: cause}, {}, {info: &nats.StreamInfo{Config: nats.StreamConfig{Storage: nats.MemoryStorage}}}, {info: file, publishErr: cause}, {info: file}, {info: file, ack: &nats.PubAck{Stream: "other", Sequence: 1}}, {info: file, ack: &nats.PubAck{Stream: "stream"}}} {
		b := &Broker{js: stub, stream: "stream", subject: "fact"}
		if e := b.Send(context.Background(), event); e == nil {
			t.Fatal("invalid durability confirmation accepted")
		}
	}
	b := &Broker{js: jetStreamStub{info: file, ack: &nats.PubAck{Stream: "stream", Sequence: 1}, subscribeErr: cause}, stream: "stream", subject: "fact"}
	if e := b.Send(context.Background(), event); e != nil {
		t.Fatal(e)
	}
	if e := b.Provision(context.Background()); e != nil {
		t.Fatal(e)
	}
	if _, e := b.Subscribe(""); e == nil {
		t.Fatal("ephemeral consumer")
	}
	if _, e := b.Subscribe("durable"); !errors.Is(e, cause) {
		t.Fatal(e)
	}
	// ConnectLive rejects invalid args / unreachable address cleanly.
	if _, e := ConnectLive(":invalid", "stream", "subject"); e == nil {
		t.Fatal("ConnectLive accepted invalid URL")
	}
}

type stubPullSub struct {
	msgs     []*nats.Msg
	fetchErr error
	unsubErr error
	unsubbed bool
}

func (s *stubPullSub) Fetch(int, ...nats.PullOpt) ([]*nats.Msg, error) {
	return s.msgs, s.fetchErr
}
func (s *stubPullSub) Unsubscribe() error {
	s.unsubbed = true
	return s.unsubErr
}

func TestSubscriptionNextPoisonPillEmptyAndClose(t *testing.T) {
	ctx := context.Background()

	// Nil receiver / nil sub safety.
	var nilSub *Subscription
	if err := nilSub.Close(); err != nil {
		t.Fatalf("nil Close: %v", err)
	}
	if _, err := nilSub.Next(ctx); err == nil {
		t.Fatal("nil Next must fail")
	}

	// Fetch error propagation.
	fetchErr := errors.New("fetch failed")
	sub := &Subscription{subscription: &stubPullSub{fetchErr: fetchErr}}
	if _, err := sub.Next(ctx); !errors.Is(err, fetchErr) {
		t.Fatalf("expected fetchErr, got %v", err)
	}

	// M5: len(messages) != 1 (0 or 2 messages) rejected cleanly without panic.
	subEmpty := &Subscription{subscription: &stubPullSub{msgs: nil}}
	if _, err := subEmpty.Next(ctx); err == nil {
		t.Fatal("empty delivery must fail")
	}
	subTooMany := &Subscription{subscription: &stubPullSub{msgs: []*nats.Msg{{}, {}}}}
	if _, err := subTooMany.Next(ctx); err == nil {
		t.Fatal("multi-message delivery must fail")
	}

	// M5: Corrupt poison-pill payload calls msg.Term() and returns combined error.
	corruptMsg := &nats.Msg{Subject: "fact", Data: []byte("not-valid-json")}
	subCorrupt := &Subscription{subscription: &stubPullSub{msgs: []*nats.Msg{corruptMsg}}}
	if _, err := subCorrupt.Next(ctx); err == nil {
		t.Fatal("corrupt poison-pill must fail")
	}

	// Valid envelope decodes cleanly and Close calls Unsubscribe.
	ev := distributed.Envelope{
		ID: "ev-1", Type: "fact", SchemaVersion: 1, OccurredAt: time.Now().UTC(),
		TenantID: "t", ScopeKind: "tenant", ScopeID: "t", CorrelationID: "op",
		Producer: "producer", Payload: json.RawMessage(`{"ok":true}`),
	}
	raw, err := distributed.Encode(ev)
	if err != nil {
		t.Fatal(err)
	}
	ps := &stubPullSub{msgs: []*nats.Msg{{Subject: "fact", Data: raw}}}
	subOK := &Subscription{subscription: ps}
	del, err := subOK.Next(ctx)
	if err != nil || del == nil || del.Envelope.ID != "ev-1" {
		t.Fatalf("valid Next failed: %+v err=%v", del, err)
	}
	// Ack/Reject guards and unbound msg handling (covers Delivery.Ack and Delivery.Reject).
	var nilDel *Delivery
	if err := nilDel.Ack(ctx); err == nil {
		t.Fatal("expected error for nil Delivery.Ack")
	}
	if err := nilDel.Reject(ctx); err == nil {
		t.Fatal("expected error for nil Delivery.Reject")
	}
	if err := del.Ack(nil); err == nil {
		t.Fatal("expected error for nil ctx on Delivery.Ack")
	}
	if err := del.Reject(nil); err == nil {
		t.Fatal("expected error for nil ctx on Delivery.Reject")
	}
	canceledCtx, cancelNow := context.WithCancel(ctx)
	cancelNow()
	if err := del.Ack(canceledCtx); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled on Delivery.Ack, got %v", err)
	}
	if err := del.Reject(canceledCtx); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled on Delivery.Reject, got %v", err)
	}
	_ = del.Ack(ctx)
	_ = del.Reject(ctx)
	if err := subOK.Close(); err != nil || !ps.unsubbed {
		t.Fatalf("Close failed: err=%v unsubbed=%v", err, ps.unsubbed)
	}

	// LiveSubscription Next & Close offline coverage (empty, valid, invalid subject, corrupt payload, ErrConsumerNotFound).
	liveB := &Broker{js: &liveStub{delErr: nats.ErrConsumerNotFound}, stream: "stream", subject: "events.facts"}
	livePS := &stubPullSub{msgs: []*nats.Msg{{Subject: "events.facts", Data: raw}}}
	lsub := &LiveSubscription{broker: liveB, name: "c1", sub: livePS}
	ld, err := lsub.Next(ctx)
	if err != nil || ld.Invalid || ld.Envelope.ID != "ev-1" {
		t.Fatalf("LiveSubscription.Next valid: %+v err=%v", ld, err)
	}
	_ = ld.Ack(ctx)
	_ = ld.Reject()

	livePS.msgs = []*nats.Msg{{Subject: "wrong.subject", Data: raw}}
	ldWrong, err := lsub.Next(ctx)
	if err != nil || !ldWrong.Invalid {
		t.Fatalf("expected Invalid on wrong subject: %+v err=%v", ldWrong, err)
	}
	livePS.msgs = nil
	if _, err := lsub.Next(ctx); err == nil {
		t.Fatal("expected error on empty live delivery")
	}
	livePS.fetchErr = fetchErr
	if _, err := lsub.Next(ctx); !errors.Is(err, fetchErr) {
		t.Fatalf("expected fetchErr on live Next, got %v", err)
	}
	if err := lsub.Close(ctx); err != nil || !livePS.unsubbed {
		t.Fatalf("LiveSubscription.Close with ErrConsumerNotFound: err=%v unsub=%v", err, livePS.unsubbed)
	}
}
