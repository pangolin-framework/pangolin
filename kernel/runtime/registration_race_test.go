package runtime

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/module"
)

type observedParticipant struct {
	quiesced, drained, cancelled atomic.Int32
	all                          []*observedParticipant
}

func (p *observedParticipant) Quiesce(context.Context) error { p.quiesced.Add(1); return nil }
func (p *observedParticipant) Drain(context.Context) error {
	for _, peer := range p.all {
		if peer.quiesced.Load() != 1 {
			return errors.New("drain before quiesce")
		}
	}
	p.drained.Add(1)
	return nil
}
func (p *observedParticipant) Cancel() { p.cancelled.Add(1) }

// Race duplicate registration and Stop while the host still owns Start.
// A task that returns success must appear exactly once in the drain.
func TestConcurrentRegistrationAndStop(t *testing.T) {
	const n = 64
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	all := make([]*observedParticipant, n)
	for i := range all {
		all[i] = &observedParticipant{all: all}
	}
	h, err := New(Options{DrainTimeout: time.Second, CleanupTimeout: time.Second}, settings(), all[0])
	if err != nil {
		t.Fatal(err)
	}
	gate := make(chan struct{})
	ready := make(chan struct{})
	started := make(chan error, 1)
	stopped := make(chan error, n)
	var captured module.Runtime
	go func() {
		started <- h.Start(ctx, []module.Module{{Name: "concurrent", Version: "0.1.0", Start: func(_ context.Context, rt module.Runtime) error {
			captured = rt
			var wg sync.WaitGroup
			var accepted [n]atomic.Int32
			for i := range all {
				for range 3 {
					wg.Go(func() {
						<-gate
						if RegisterParticipant(rt, all[i]) == nil {
							accepted[i].Add(1)
						}
					})
				}
			}
			close(ready)
			wg.Wait()
			for i := range all {
				if (i == 0 && accepted[i].Load() != 0) || (i != 0 && accepted[i].Load() != 1) {
					return errors.New("duplicate or missing registration")
				}
			}
			return nil
		}}})
	}()
	select {
	case <-ready:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	for range n {
		go func() { <-gate; stopped <- h.Stop(ctx) }()
	}
	close(gate)
	select {
	case err = <-started:
		if err != nil {
			t.Fatal(err)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if RegisterParticipant(captured, NewWorkGroup()) == nil {
		t.Fatal("late registration")
	}
	for range n {
		select {
		case err = <-stopped:
			if err != nil {
				t.Fatal(err)
			}
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
	for _, p := range all {
		if p.quiesced.Load() != 1 || p.drained.Load() != 1 || p.cancelled.Load() != 0 {
			t.Fatal("participant lifetime")
		}
	}
}
