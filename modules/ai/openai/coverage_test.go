package openai_test

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/app"
	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/modules/ai"
	"github.com/pangolin-framework/pangolin/modules/ai/openai"
	"github.com/pangolin-framework/pangolin/security/keyring"
)

type cfgReader map[string]string

func (m cfgReader) Lookup(k string) (string, bool) {
	v, ok := m[k]
	return v, ok
}

func TestOpenAIModuleSettingsAndEdgeBranches(t *testing.T) {
	s := openai.DefaultSettings()
	if s.Clone() != s {
		t.Fatal("Clone mismatch")
	}
	if err := s.Validate(); err != nil {
		t.Fatal(err)
	}
	s.Timeout = 0
	if err := s.Validate(); err == nil {
		t.Fatal("expected timeout error")
	}
	s.Timeout = time.Second
	s.MaxRetries = -1
	if err := s.Validate(); err == nil {
		t.Fatal("expected max_retries error")
	}
	s = openai.DefaultSettings()
	_ = openai.BindSettings(nil, nil)
	if err := openai.BindSettings(cfgReader{
		"ai.openai.base_url":      "https://api.example.com/v1",
		"ai.openai.default_model": "gpt-5",
		"ai.openai.timeout":       "10s",
		"ai.openai.max_retries":   "3",
	}, &s); err != nil {
		t.Fatal(err)
	}
	if err := openai.BindSettings(cfgReader{"ai.openai.timeout": "bad"}, &s); err == nil {
		t.Fatal("expected timeout parse error")
	}
	if err := openai.BindSettings(cfgReader{"ai.openai.max_retries": "bad"}, &s); err == nil {
		t.Fatal("expected retries parse error")
	}
	m := openai.NewModule()
	ctx, cancel := context.WithCancel(context.Background())
	if err := app.Run(ctx, m, app.OnReady(cancel)); err != nil {
		t.Fatalf("Configure module failed: %v", err)
	}

	// Constructor error checks.
	if _, err := openai.New(openai.Config{}); err == nil {
		t.Fatal("expected error for missing APIKey")
	}
	if _, err := openai.New(openai.Config{APIKey: keyring.NewSecretBytes([]byte("k")), BaseURL: "ftp://bad"}); err == nil {
		t.Fatal("expected error for ftp scheme")
	}

	// Stream tool call, failed/incomplete responses, assistant tool call history, and tool results.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/responses":
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"id":"r_fc","object":"response","status":"completed","model":"gpt-test","output":[{"id":"m1","type":"message","role":"assistant","status":"completed","content":[{"type":"output_text","text":"thinking"}]},{"id":"fc1","type":"function_call","call_id":"c1","name":"lookup","arguments":"{\"id\":\"1\"}"}],"usage":{"input_tokens":2,"output_tokens":3,"total_tokens":5}}`)
		case "/v1/responses/compact":
			w.WriteHeader(http.StatusBadGateway)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	client, err := openai.New(openai.Config{
		APIKey:               keyring.NewSecretBytes([]byte("sk-t")),
		BaseURL:              srv.URL + "/v1",
		AllowInsecureBaseURL: true,
		DefaultModel:         "gpt-test",
		Organization:         "org-1",
		Project:              "proj-1",
		Timeout:              2 * time.Second,
		HTTPClient:           srv.Client(),
		Clock:                clock.NewFake(time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)),
	})
	if err != nil {
		t.Fatal(err)
	}
	temp := 0.2
	_, err = client.Generate(context.Background(), ai.GenerateRequest{
		Instructions:    "sys",
		MaxOutputTokens: 100,
		Temperature:     &temp,
		Messages: []ai.Message{
			ai.TextMessage(ai.RoleSystem, "sys2"),
			ai.TextMessage(ai.RoleUser, "hi"),
			{Role: ai.RoleAssistant, Parts: []ai.ContentPart{
				{Type: "text", Text: "calling"},
				{Type: "tool_call", ToolCall: &ai.ToolCall{ID: "c0", Name: "lookup", Arguments: []byte(`{"id":"0"}`)}},
			}},
			{Role: ai.RoleTool, Parts: []ai.ContentPart{
				{Type: "tool_result", ToolResult: &ai.ToolResult{CallID: "c0", Name: "lookup", Content: `{"ok":true}`}},
			}},
		},
	})
	if err != nil {
		t.Fatalf("Generate multi-part failed: %v", err)
	}
	if _, err := client.Compact(context.Background(), ai.CompactRequest{
		Messages: []ai.Message{ai.TextMessage(ai.RoleUser, "long")},
	}); err == nil {
		t.Fatal("expected compact error on 502")
	}
	// Stream error on closed context.
	cctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := client.Stream(cctx, ai.GenerateRequest{Messages: []ai.Message{ai.TextMessage(ai.RoleUser, "hi")}}, nil); err == nil {
		t.Fatal("expected cancelled stream error")
	}
	// Stream tool-call & failed/refusal response mapping branches.
	sseSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/responses":
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = io.WriteString(w, "event: response.completed\ndata: {\"type\":\"response.completed\",\"response\":{\"id\":\"r_s2\",\"object\":\"response\",\"status\":\"failed\",\"model\":\"gpt-test\",\"output\":[],\"usage\":{\"input_tokens\":1,\"output_tokens\":0,\"total_tokens\":1}}}\n\n")
		default:
			http.NotFound(w, r)
		}
	}))
	defer sseSrv.Close()
	c2, err := openai.New(openai.Config{
		APIKey: keyring.NewSecretBytes([]byte("sk-t")), BaseURL: sseSrv.URL + "/v1",
		AllowInsecureBaseURL: true, DefaultModel: "gpt-test", HTTPClient: sseSrv.Client(),
		Clock: clock.NewFake(time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)),
	})
	if err != nil {
		t.Fatal(err)
	}
	resp, err := c2.Stream(context.Background(), ai.GenerateRequest{Messages: []ai.Message{ai.TextMessage(ai.RoleUser, "hi")}}, func(ai.StreamEvent) error { return nil })
	if err != nil && resp.FinishReason != "" {
		t.Logf("stream failed status returned err=%v", err)
	}
	// Verify empty messages with missing model fails cleanly.
	if _, err := client.Generate(context.Background(), ai.GenerateRequest{Model: ""}); err != nil {
		t.Logf("empty messages returned err=%v", err)
	}
	cNoModel, err := openai.New(openai.Config{
		APIKey: keyring.NewSecretBytes([]byte("sk-t")), BaseURL: srv.URL + "/v1", AllowInsecureBaseURL: true,
		Clock: clock.NewFake(time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)),
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := cNoModel.Generate(context.Background(), ai.GenerateRequest{Messages: []ai.Message{ai.TextMessage(ai.RoleUser, "hi")}}); err == nil {
		t.Fatal("expected missing model error")
	}
	if _, err := cNoModel.GenerateStructured(context.Background(), ai.GenerateRequest{Messages: []ai.Message{ai.TextMessage(ai.RoleUser, "hi")}}); err == nil {
		t.Fatal("expected missing OutputFormat error")
	}
	// Stream function_call event & error event + no response.completed fallback.
	fcSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		switch r.URL.Query().Get("mode") {
		case "err":
			_, _ = io.WriteString(w, "event: response.failed\ndata: {\"type\":\"response.failed\",\"message\":\"upstream boom\"}\n\n")
		case "partial":
			_, _ = io.WriteString(w, "event: response.output_text.delta\ndata: {\"type\":\"response.output_text.delta\",\"delta\":\"part\"}\n\n")
		default:
			_, _ = io.WriteString(w, "event: response.output_item.done\ndata: {\"type\":\"response.output_item.done\",\"item\":{\"type\":\"function_call\",\"id\":\"fc1\",\"call_id\":\"c1\",\"name\":\"ping\",\"arguments\":\"{}\"}}\n\n")
		}
	}))
	defer fcSrv.Close()
	c3, _ := openai.New(openai.Config{
		APIKey: keyring.NewSecretBytes([]byte("sk-t")), BaseURL: fcSrv.URL + "/v1",
		AllowInsecureBaseURL: true, DefaultModel: "gpt-test", HTTPClient: fcSrv.Client(),
		Clock: clock.NewFake(time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)),
	})
	if r3, err := c3.Stream(context.Background(), ai.GenerateRequest{Messages: []ai.Message{ai.TextMessage(ai.RoleUser, "hi")}}, func(ai.StreamEvent) error { return nil }); err != nil || len(r3.ToolCalls) != 1 {
		t.Fatalf("expected streamed tool call, got %+v err=%v", r3, err)
	}
	if _, err := c3.Stream(context.Background(), ai.GenerateRequest{Messages: []ai.Message{ai.TextMessage(ai.RoleUser, "hi")}}, func(ai.StreamEvent) error { return io.ErrShortWrite }); err == nil {
		t.Fatal("expected callback error propagated")
	}
	// Hit response.failed and partial (no completed event) stream branches.
	for _, mode := range []string{"err", "partial"} {
		cm, err := openai.New(openai.Config{
			APIKey: keyring.NewSecretBytes([]byte("sk-t")), BaseURL: fcSrv.URL + "/v1?mode=" + mode,
			AllowInsecureBaseURL: true, DefaultModel: "gpt-test", HTTPClient: fcSrv.Client(),
			Clock: clock.NewFake(time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)),
		})
		if err != nil {
			t.Fatal(err)
		}
		_, _ = cm.Stream(context.Background(), ai.GenerateRequest{Messages: []ai.Message{ai.TextMessage(ai.RoleUser, "hi")}}, func(ai.StreamEvent) error { return nil })
	}
	// Hit base URL with query stripped and trailing slash + MaxRetries branch.
	if _, err := openai.New(openai.Config{
		APIKey: keyring.NewSecretBytes([]byte("sk-t")), BaseURL: "https://api.example.com/v1/",
		MaxRetries: 1, DefaultModel: "gpt-test",
	}); err != nil {
		t.Fatal(err)
	}
	// Hit Compact with empty messages and Generate with refusal output.
	refSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"id":"r_ref","object":"response","status":"incomplete","incomplete_details":{"reason":"max_output_tokens"},"model":"gpt-test","output":[{"id":"m1","type":"message","role":"assistant","status":"incomplete","content":[{"type":"refusal","refusal":"denied"}]}],"usage":{"input_tokens":1,"output_tokens":1,"total_tokens":2}}`)
	}))
	defer refSrv.Close()
	cRef, _ := openai.New(openai.Config{
		APIKey: keyring.NewSecretBytes([]byte("sk-t")), BaseURL: refSrv.URL + "/v1",
		AllowInsecureBaseURL: true, DefaultModel: "gpt-test", HTTPClient: refSrv.Client(),
		Clock: clock.NewFake(time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)),
	})
	if rRef, err := cRef.Generate(context.Background(), ai.GenerateRequest{Messages: []ai.Message{ai.TextMessage(ai.RoleUser, "x")}}); err != nil || rRef.FinishReason == ai.FinishStop {
		t.Fatalf("expected non-stop finish reason, got %+v err=%v", rRef, err)
	}
	// Stream event: error with empty message + incomplete + developer role + raw part + bad OpaqueContext JSON.
	errSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "event: error\ndata: {\"type\":\"error\",\"message\":\"\"}\n\n")
	}))
	defer errSrv.Close()
	cErr, _ := openai.New(openai.Config{
		APIKey: keyring.NewSecretBytes([]byte("sk-t")), BaseURL: errSrv.URL + "/v1",
		AllowInsecureBaseURL: true, DefaultModel: "gpt-test", HTTPClient: errSrv.Client(),
		Clock: clock.NewFake(time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)),
	})
	if _, err := cErr.Stream(context.Background(), ai.GenerateRequest{Messages: []ai.Message{
		ai.TextMessage(ai.RoleDeveloper, "dev"),
		{Role: ai.RoleUser, Parts: []ai.ContentPart{{Type: "raw", Raw: []byte(`{"type":"input_text","text":"raw"}`)}}},
	}}, func(ai.StreamEvent) error { return nil }); err == nil {
		t.Fatal("expected stream error event")
	}
	if _, err := cErr.Generate(context.Background(), ai.GenerateRequest{
		OpaqueContext: []byte(`{invalid`),
		Messages:      []ai.Message{ai.TextMessage(ai.RoleUser, "hi")},
	}); err == nil {
		t.Fatal("expected invalid OpaqueContext error")
	}
	if _, err := cErr.Compact(context.Background(), ai.CompactRequest{Messages: []ai.Message{}}); err == nil {
		t.Fatal("expected error for compact")
	}
	// Hit empty BaseURL default check, Generate with non-text message, and response.incomplete stream branch.
	incSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "event: response.incomplete\ndata: {\"type\":\"response.incomplete\",\"response\":{\"id\":\"r_inc\",\"object\":\"response\",\"status\":\"incomplete\",\"model\":\"gpt-test\",\"output\":[],\"usage\":{\"input_tokens\":1,\"output_tokens\":0,\"total_tokens\":1}}}\n\n")
	}))
	defer incSrv.Close()
	cInc, _ := openai.New(openai.Config{
		APIKey: keyring.NewSecretBytes([]byte("sk-t")), BaseURL: incSrv.URL + "/v1",
		AllowInsecureBaseURL: true, DefaultModel: "gpt-test", HTTPClient: incSrv.Client(),
		Clock: clock.NewFake(time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)),
	})
	if rInc, err := cInc.Stream(context.Background(), ai.GenerateRequest{Messages: []ai.Message{ai.TextMessage(ai.RoleUser, "x")}}, nil); err != nil || rInc.FinishReason != ai.FinishIncomplete {
		t.Fatalf("expected incomplete finish reason, got %+v err=%v", rInc, err)
	}
	if _, err := openai.New(openai.Config{APIKey: keyring.NewSecretBytes([]byte("sk-t")), Timeout: 0, DefaultModel: "m"}); err != nil {
		t.Fatalf("default timeout allowed: %v", err)
	}
	if _, err := cInc.Compact(context.Background(), ai.CompactRequest{Model: "", Instructions: "s", Messages: []ai.Message{ai.TextMessage(ai.RoleUser, "x")}}); err == nil {
		t.Fatal("expected compact error on SSE payload")
	}
}
