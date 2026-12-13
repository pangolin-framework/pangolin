package ucharness

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestBarrierMissingParticipantTimesOut(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
	defer cancel()
	b := NewBarrierContext(ctx, 2)
	b.Go(0, func(int) error { t.Error("released incomplete rendezvous"); return nil })
	failures := b.Wait()
	if len(failures) == 0 || !errors.Is(failures[len(failures)-1], context.DeadlineExceeded) {
		t.Fatalf("failures=%v", failures)
	}
}

func TestBarrierWaitIncludesCallbackFailure(t *testing.T) {
	cause := errors.New("callback failed")
	errs := RunBarrier(2, func(i int) error {
		if i == 1 {
			return cause
		}
		return nil
	})
	if len(errs) != 1 || !errors.Is(errs[0], cause) {
		t.Fatalf("errors=%v", errs)
	}
}
