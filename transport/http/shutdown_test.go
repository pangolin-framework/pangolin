package http

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/pangolin-framework/pangolin/kernel/runtime"
)

func TestWebsocketShutdown(t *testing.T) {
	p := NewServerParticipant(nil)
	ready := make(chan struct{})
	done := make(chan struct{})
	s := httptest.NewServer(p.Wrap(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, e := websocket.Accept(w, r, nil)
		if e != nil {
			t.Error(e)
			return
		}
		defer close(done)
		defer c.CloseNow()
		if e = runtime.BeforeCancel(r.Context(), func(ctx context.Context) {
			if r.Context().Err() != nil {
				t.Error("late notification")
			}
			_ = c.Close(websocket.StatusGoingAway, "server shutdown")
		}); e != nil {
			t.Error(e)
			return
		}
		close(ready)
		<-r.Context().Done()
	})))
	defer s.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
	defer cancel()
	url := "ws" + s.URL[4:]
	c, _, err := websocket.Dial(ctx, url, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer c.CloseNow()
	defer p.Cancel()
	select {
	case <-ready:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if e := p.Quiesce(ctx); e != nil {
		t.Fatal(e)
	}
	_, resp, err := websocket.Dial(ctx, url, nil)
	if err == nil || resp == nil || resp.StatusCode != 503 || resp.Header.Get("Retry-After") == "" {
		t.Fatal(resp, err)
	}
	defer resp.Body.Close()
	var problem Problem
	if err = json.NewDecoder(resp.Body).Decode(&problem); err != nil || problem.Code != "SERVICE_DRAINING" || problem.Status != 503 || resp.Header.Get("Content-Type") != "application/problem+json" {
		t.Fatal(problem, err)
	}
	short, stop := context.WithTimeout(ctx, time.Millisecond)
	defer stop()
	if p.Drain(short) == nil {
		t.Fatal("drain finished early")
	}
	go p.Cancel()
	_, _, err = c.Read(ctx)
	var closeErr websocket.CloseError
	if !errors.As(err, &closeErr) || closeErr.Reason != "server shutdown" || websocket.CloseStatus(err) != websocket.StatusGoingAway {
		t.Fatal(err)
	}
	select {
	case <-done:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if e := p.Drain(ctx); e != nil {
		t.Fatal(e)
	}
}
