package http

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/pangolin-framework/pangolin/kernel/runtime"
)

func TestConcurrentQuiesceAdmission(t *testing.T) {
	const n = 512
	p := NewServerParticipant(nil)
	c := t.Context()
	gate := make(chan struct{})
	var wg sync.WaitGroup
	var ran, accepted, denied atomic.Int32
	wrapped := p.Wrap(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ran.Add(1)
		w.WriteHeader(204)
	}))
	request := func() {
		w := httptest.NewRecorder()
		wrapped.ServeHTTP(w, httptest.NewRequestWithContext(c, "GET", "/", nil))
		switch w.Code {
		case 204:
			accepted.Add(1)
		case 503:
			denied.Add(1)
			if w.Header().Get("Retry-After") != "1" || w.Header().Get("Content-Type") != "application/problem+json" {
				t.Error("missing retry metadata")
			}
		default:
			t.Errorf("unexpected admission status %d", w.Code)
		}
	}
	request()
	for range n {
		wg.Go(func() { <-gate; request() })
	}
	for range 16 {
		wg.Go(func() {
			<-gate
			if err := p.Quiesce(c); err != nil {
				t.Error(err)
			}
		})
	}
	close(gate)
	wg.Wait()
	request()
	if accepted.Load() != ran.Load() || accepted.Load()+denied.Load() != n+2 || denied.Load() == 0 || accepted.Load() == 0 {
		t.Fatal(ran.Load(), accepted.Load(), denied.Load())
	}
	if err := p.Drain(c); err != nil {
		t.Fatal(err)
	}
}

func TestWebsocketSlowAndDisconnectedPeers(t *testing.T) {
	const healthy, slow, aborted = 8, 48, 8
	const total = healthy + slow + aborted
	ctx, stop := context.WithTimeout(t.Context(), 15*time.Second)
	defer stop()
	p := NewServerParticipant(nil)
	ready := make(chan struct{}, total)
	exited := make(chan struct{}, total)
	var notified atomic.Int32
	var callbacks sync.WaitGroup
	server := httptest.NewServer(p.Wrap(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ws, e := websocket.Accept(w, r, nil)
		if e != nil {
			t.Error(e)
			return
		}
		defer func() { _ = ws.CloseNow(); exited <- struct{}{} }()
		callbacks.Add(1)
		var once atomic.Bool
		if e = runtime.BeforeCancel(r.Context(), func(deadline context.Context) {
			defer callbacks.Done()
			if !once.CompareAndSwap(false, true) {
				t.Error("duplicate notification")
				return
			}
			notified.Add(1)
			if _, ok := deadline.Deadline(); !ok {
				t.Error("missing deadline")
			}
			_ = ws.Close(websocket.StatusGoingAway, "draining")
		}); e != nil {
			callbacks.Done()
			t.Error(e)
			return
		}
		ready <- struct{}{}
		<-r.Context().Done()
	})))
	defer server.Close()
	clients := make([]*websocket.Conn, 0, total)
	defer func() {
		for _, ws := range clients {
			_ = ws.CloseNow()
		}
		p.Cancel()
	}()
	for range total {
		ws, _, err := websocket.Dial(ctx, "ws"+server.URL[4:], nil)
		if err != nil {
			t.Fatal(err)
		}
		clients = append(clients, ws)
		select {
		case <-ready:
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
	for _, ws := range clients[healthy+slow:] {
		_ = ws.CloseNow()
	}
	var readers sync.WaitGroup
	for _, ws := range clients[:healthy] {
		readers.Go(func() {
			_, _, e := ws.Read(ctx)
			var closeErr websocket.CloseError
			if !errors.As(e, &closeErr) || closeErr.Code != 1001 || closeErr.Reason != "draining" {
				t.Errorf("healthy peer: %v", e)
			}
		})
	}
	if err := p.Quiesce(ctx); err != nil {
		t.Fatal(err)
	}
	var callers sync.WaitGroup
	start := time.Now()
	for range 8 {
		callers.Go(p.Cancel)
	}
	callers.Wait()
	elapsed := time.Since(start)
	if elapsed > 2*time.Second {
		t.Fatalf("per-peer timeout accumulation: %v", elapsed)
	}
	readers.Wait()
	for _, ws := range clients[healthy : healthy+slow] {
		_ = ws.CloseNow()
	}
	for range total {
		select {
		case <-exited:
		case <-ctx.Done():
			t.Fatal("leaked handler")
		}
	}
	callbacks.Wait()
	if notified.Load() != total {
		t.Fatalf("notifications: %d", notified.Load())
	}
	if err := p.Drain(ctx); err != nil {
		t.Fatal(err)
	}
	t.Logf("%d healthy, %d stalled, %d disconnected, Cancel=%s", healthy, slow, aborted, elapsed)
}

func TestReviewServerParticipantSingleOwner(t *testing.T) {
	extra := &stubParticipant{}
	p := NewServerParticipant(nil, extra)
	p.Add(p, p.Work(), extra)
	// Inspect before shutdown so that a recursive registration fails
	// this test without overflowing the process stack.
	if _, extras := p.snapshot(); len(extras) != 1 || extras[0] != extra {
		t.Fatalf("got %d shutdown participants", len(extras))
	}
	if err := p.Quiesce(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := p.Drain(t.Context()); err != nil {
		t.Fatal(err)
	}
	p.Cancel()
	if extra.quiesced.Load() != 1 || extra.drained.Load() != 1 || extra.cancelled.Load() != 1 {
		t.Fatal("duplicate callbacks")
	}
}
