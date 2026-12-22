package http_test

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/modules/ai"
	"github.com/pangolin-framework/pangolin/modules/aiagent"
	ahttp "github.com/pangolin-framework/pangolin/modules/aiagent/http"
	"github.com/pangolin-framework/pangolin/security/scope"
)

type slowStreamer struct {
	ready chan struct{}
	goCh  chan struct{}
}

func (s slowStreamer) Generate(context.Context, ai.GenerateRequest) (ai.GenerateResponse, error) {
	return ai.GenerateResponse{Text: "hi", FinishReason: ai.FinishStop}, nil
}

func (s slowStreamer) Stream(ctx context.Context, _ ai.GenerateRequest, emit func(ai.StreamEvent) error) (ai.GenerateResponse, error) {
	if err := emit(ai.StreamEvent{Kind: ai.StreamEventTextDelta, TextDelta: "chunk1-"}); err != nil {
		return ai.GenerateResponse{}, err
	}
	close(s.ready)
	select {
	case <-s.goCh:
	case <-ctx.Done():
		return ai.GenerateResponse{}, ctx.Err()
	}
	if err := emit(ai.StreamEvent{Kind: ai.StreamEventTextDelta, TextDelta: "chunk2"}); err != nil {
		return ai.GenerateResponse{}, err
	}
	return ai.GenerateResponse{Text: "chunk1-chunk2", FinishReason: ai.FinishStop}, nil
}

func TestAgentSSEClearsWriteDeadlineAndRejectsUnauthenticated(t *testing.T) {
	clk := clock.NewFake(time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC))
	resolver := scope.NewTenantResolver(func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{Kind: "user", ID: "u1"}, "t1", true
	})
	mem := aiagent.NewMemoryStore()
	ss := slowStreamer{ready: make(chan struct{}), goCh: make(chan struct{})}
	runner, err := aiagent.NewRunner(aiagent.RunnerConfig{
		Generator:     ss,
		Streamer:      ss,
		Conversations: mem.ConversationStore(),
		Runs:          mem.RunStore(),
		Clock:         clk,
	})
	if err != nil {
		t.Fatalf("NewRunner: %v", err)
	}
	h, err := ahttp.StreamHandler(ahttp.HandlerConfig{
		Runner:        runner,
		Permission:    "agent.run",
		Timeout:       5 * time.Second,
		Authenticate:  func(ctx context.Context, _ string) (context.Context, error) { return ctx, nil },
		ResolveTenant: func(ctx context.Context, _ *http.Request) (context.Context, error) { return ctx, nil },
		ResolveScope: func(ctx context.Context, _ *http.Request) (context.Context, error) {
			return resolver.Bind(ctx, scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"})
		},
		Authorize: func(context.Context, string) error { return nil },
	})
	if err != nil {
		t.Fatalf("StreamHandler: %v", err)
	}

	// Unauthenticated request fails closed with 401 Problem Details.
	unauth := httptest.NewRequest(http.MethodPost, "/agent/stream", strings.NewReader(`{"conversation_id":"c1","message":"hi"}`))
	urec := httptest.NewRecorder()
	h.ServeHTTP(urec, unauth)
	if urec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401, got %d", urec.Code)
	}

	// Real http.Server with aggressive WriteTimeout: SSE must NOT be severed.
	srv := httptest.NewUnstartedServer(h)
	srv.Config.WriteTimeout = 100 * time.Millisecond
	srv.Start()
	defer srv.Close()

	// Release second chunk after a barrier wait driven by a real context deadline (no time.Sleep/After).
	go func() {
		<-ss.ready
		waitCtx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
		defer cancel()
		<-waitCtx.Done()
		close(ss.goCh)
	}()

	req, _ := http.NewRequest(http.MethodPost, srv.URL+"/agent/stream", strings.NewReader(`{"conversation_id":"c1","message":"hello"}`))
	req.Header.Set("Authorization", "Bearer tok")
	req.Header.Set("Content-Type", "application/json")
	resp, err := srv.Client().Do(req)
	if err != nil {
		t.Fatalf("SSE request failed: %v", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("SSE read failed (likely severed by WriteTimeout): %v", err)
	}
	text := string(body)
	if !strings.Contains(text, "chunk1-") || !strings.Contains(text, "chunk2") || !strings.Contains(text, "run_completed") {
		t.Fatalf("incomplete SSE stream: %s", text)
	}
}
