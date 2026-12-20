// Package nats provides the M1 JetStream file-stream transport slice.
package nats

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/nats-io/nats.go"
	"github.com/pangolin-framework/pangolin/events/distributed"
)

type Broker struct {
	connection      *nats.Conn
	js              nats.JetStreamContext
	stream, subject string
}

func Connect(url, stream, subject string) (*Broker, error) {
	return connect(url, stream, subject, nats.NoReconnect())
}

// ConnectLive allows bounded reconnects for a live fan-out deployment.
func ConnectLive(url, stream, subject string) (*Broker, error) {
	return connect(url, stream, subject, nats.MaxReconnects(10), nats.ReconnectWait(time.Second))
}

func connect(url, stream, subject string, options ...nats.Option) (*Broker, error) {
	if stream == "" || subject == "" {
		return nil, fmt.Errorf("NATS stream and subject required")
	}
	connection, e := nats.Connect(url, append(options, nats.Timeout(3*time.Second))...)
	if e != nil {
		return nil, e
	}
	js, e := connection.JetStream()
	if e != nil {
		connection.Close()
		return nil, e
	}
	return &Broker{connection, js, stream, subject}, nil
}

// Provision is an explicit deployment/fixture operation, never API startup.
func (b *Broker) Provision(ctx context.Context) error {
	_, e := b.js.AddStream(&nats.StreamConfig{Name: b.stream, Subjects: []string{b.subject}, Storage: nats.FileStorage, MaxBytes: 64 << 20, MaxMsgSize: 1 << 20, MaxAge: 168 * time.Hour}, nats.Context(ctx))
	return e
}
func (b *Broker) Send(ctx context.Context, e distributed.Envelope) error {
	raw, err := distributed.Encode(e)
	if err != nil {
		return err
	}
	if err = b.CheckPayload(e.ID, len(raw)); err != nil {
		return err
	}
	info, err := b.js.StreamInfo(b.stream, nats.Context(ctx))
	if err != nil {
		return err
	}
	if info == nil || info.Config.Storage != nats.FileStorage {
		return fmt.Errorf("JetStream file persistence required")
	}
	if limit := info.Config.MaxMsgSize; limit > 0 {
		if err := checkPayload(b.stream, int64(limit), e.ID, len(raw)); err != nil {
			return err
		}
	}
	message := nats.NewMsg(b.subject)
	message.Data = raw
	message.Header.Set(nats.MsgIdHdr, e.ID)
	ack, err := b.js.PublishMsg(message, nats.Context(ctx), nats.ExpectStream(b.stream))
	if err != nil {
		return err
	}
	if ack == nil || ack.Stream != b.stream || ack.Sequence == 0 {
		return fmt.Errorf("JetStream durable acknowledgement missing")
	}
	return nil
}

type Delivery struct {
	Envelope distributed.Envelope
	message  *nats.Msg
}

func (d *Delivery) Ack(ctx context.Context) error {
	if d == nil || d.message == nil {
		return errors.New("delivery unavailable")
	}
	if ctx == nil {
		return errors.New("context required")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return d.message.AckSync(nats.Context(ctx))
}

// Reject permanently terminates broker redelivery for an unrecoverable
// delivery (such as an authenticated inbox content conflict). Its signature
// matches Ack so callers can pass del.Reject directly to inbox.ReceiveWithReject.
func (d *Delivery) Reject(ctx context.Context) error {
	if d == nil || d.message == nil {
		return errors.New("delivery unavailable")
	}
	if ctx == nil {
		return errors.New("context required")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return d.message.Term()
}
func (b *Broker) Subscribe(durable string) (*Subscription, error) {
	if durable == "" {
		return nil, fmt.Errorf("durable consumer required")
	}
	s, e := b.js.PullSubscribe(b.subject, durable, nats.BindStream(b.stream), nats.ManualAck(), nats.AckExplicit(), nats.MaxDeliver(8), nats.AckWait(5*time.Second))
	if e != nil {
		return nil, e
	}
	return &Subscription{s}, nil
}

type pullSub interface {
	Fetch(batch int, opts ...nats.PullOpt) ([]*nats.Msg, error)
	Unsubscribe() error
}

type Subscription struct{ subscription pullSub }

func (s *Subscription) Next(ctx context.Context) (*Delivery, error) {
	if ctx == nil {
		return nil, errors.New("context required")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if s == nil || s.subscription == nil {
		return nil, errors.New("subscription closed")
	}
	messages, e := s.subscription.Fetch(1, nats.Context(ctx))
	if e != nil {
		return nil, e
	}
	if len(messages) != 1 || messages[0] == nil {
		return nil, errors.New("empty JetStream delivery")
	}
	msg := messages[0]
	event, e := distributed.Decode(msg.Data)
	if e != nil {
		return nil, errors.Join(e, msg.Term())
	}
	return &Delivery{event, msg}, nil
}

// Close releases the underlying pull subscription.
func (s *Subscription) Close() error {
	if s == nil || s.subscription == nil {
		return nil
	}
	return s.subscription.Unsubscribe()
}
func (b *Broker) Close() { b.connection.Close() }

// CheckPayload includes both headers added by Send. The stream provisioned
// by this adapter is bounded by 1 MiB and the active server's payload limit.
func (b *Broker) CheckPayload(id string, size int) error {
	limit := int64(1 << 20)
	if b.connection != nil {
		limit = min(limit, b.connection.MaxPayload())
	}
	return checkPayload(b.stream, limit, id, size)
}

// PayloadAdmission builds a preflight check for an offline Outbox producer.
// Configure the lower of the server and stream limits, including headers.
func PayloadAdmission(stream string, limit int64) (func(string, int) error, error) {
	if stream == "" || limit <= 0 {
		return nil, errors.New("NATS stream and positive payload limit required")
	}
	return func(id string, size int) error { return checkPayload(stream, min(limit, 1<<20), id, size) }, nil
}

func checkPayload(stream string, limit int64, id string, size int) error {
	msg := nats.NewMsg("")
	msg.Header.Set(nats.MsgIdHdr, id)
	msg.Header.Set(nats.ExpectedStreamHdr, stream)
	if size < 0 || int64(size) > limit-int64(msg.Size()) {
		return nats.ErrMaxPayload
	}
	return nil
}
