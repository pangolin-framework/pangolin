package runtime

import (
	"context"
	"errors"
	"reflect"
	"sync"

	"github.com/pangolin-framework/pangolin/kernel/module"
)

// RegisterParticipant transfers shutdown responsibility to this host during
// Start. The participant must have comparable identity, normally a pointer.
// The host also drains it when this or any subsequent Start fails.
func RegisterParticipant(rt module.Runtime, p Participant) error {
	s, ok := rt.(*startView)
	if !ok || s == nil || isNilInterface(p) || !reflect.ValueOf(p).Comparable() || p != p {
		return errors.New("invalid shutdown registration")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.host == nil {
		return errors.New("module Start has ended")
	}
	for _, old := range s.host.participants {
		if old == p {
			return errors.New("participant already registered")
		}
	}
	s.host.participants = append(s.host.participants, p)
	return nil
}

// startView exists only while the host owns its lifecycle lock. A separate
// lock serializes concurrent registrations with the end of this callback.
type startView struct {
	view
	mu   sync.Mutex
	host *host
}

func (h *host) startModule(ctx context.Context, v view, start func(context.Context, module.Runtime) error) error {
	s := &startView{view: v, host: h}
	defer func() { s.mu.Lock(); s.host = nil; s.mu.Unlock() }()
	return start(ctx, s)
}
