package aiagent

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/pangolin-framework/pangolin/security/scope"
)

// EventKind classifies incremental agent lifecycle events.
type EventKind string

const (
	EventRunStarted       EventKind = "run_started"
	EventTextDelta        EventKind = "text_delta"
	EventToolSelected     EventKind = "tool_selected"
	EventToolResult       EventKind = "tool_result"
	EventWaitingApproval  EventKind = "waiting_approval"
	EventRunResumed       EventKind = "run_resumed"
	EventCompacted        EventKind = "compacted"
	EventRunCompleted     EventKind = "run_completed"
	EventRunFailed        EventKind = "run_failed"
	EventRunCancelled     EventKind = "run_cancelled"
)

// Event represents one owner-tagged, sequenced agent event.
type Event struct {
	RunID          string         `json:"run_id"`
	ConversationID string         `json:"conversation_id"`
	Owner          scope.ScopeRef `json:"owner"`
	Seq            int64          `json:"seq"`
	Kind           EventKind      `json:"kind"`
	TextDelta      string         `json:"text_delta,omitempty"`
	ToolName       string         `json:"tool_name,omitempty"`
	CallID         string         `json:"call_id,omitempty"`
	ApprovalID     string         `json:"approval_id,omitempty"`
	ErrorCode      string         `json:"error_code,omitempty"`
	At             time.Time      `json:"at"`
}

// EventSink receives streaming agent events.
type EventSink interface {
	Emit(ctx context.Context, ev Event) error
}

// EventSinkFunc adapts a function into an EventSink.
type EventSinkFunc func(ctx context.Context, ev Event) error

func (f EventSinkFunc) Emit(ctx context.Context, ev Event) error {
	if f == nil {
		return nil
	}
	return f(ctx, ev)
}

// ErrSinkFull indicates a bounded event sink reached capacity.
var ErrSinkFull = errors.New("AIAGENT_EVENT_SINK_FULL")

// BoundedSink buffers at most capacity events without blocking or leaking goroutines.
type BoundedSink struct {
	mu       sync.Mutex
	capacity int
	events   []Event
}

// NewBoundedSink creates a BoundedSink retaining up to capacity events.
func NewBoundedSink(capacity int) *BoundedSink {
	if capacity <= 0 {
		capacity = 64
	}
	return &BoundedSink{capacity: capacity}
}

func (s *BoundedSink) Emit(ctx context.Context, ev Event) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.events) >= s.capacity {
		return ErrSinkFull
	}
	s.events = append(s.events, ev)
	return nil
}

// Events returns a snapshot copy of buffered events.
func (s *BoundedSink) Events() []Event {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]Event(nil), s.events...)
}

// FilterEventsByOwner keeps only events belonging strictly to owner, preventing
// delayed A-scope streams from appearing when a user switches to B-scope.
func FilterEventsByOwner(events []Event, owner scope.ScopeRef) []Event {
	out := make([]Event, 0, len(events))
	for _, ev := range events {
		if ev.Owner == owner {
			out = append(out, ev)
		}
	}
	return out
}
