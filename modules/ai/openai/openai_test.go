package openai_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/modules/ai"
	"github.com/pangolin-framework/pangolin/modules/ai/openai"
	"github.com/pangolin-framework/pangolin/security/keyring"
)

type decisionPayload struct {
	Action string `json:"action" jsonschema:"required,enum=allow|deny"`
}

func TestOpenAIRejectsInsecureBaseURLByDefault(t *testing.T) {
	_, err := openai.New(openai.Config{
		APIKey:  keyring.NewSecretBytes([]byte("sk-test")),
		BaseURL: "http://example.invalid/v1",
	})
	if !errors.Is(err, ai.ErrInvalid) {
		t.Fatalf("expected ErrInvalid for http base URL, got %v", err)
	}
}

func TestOpenAIGenerateDecideStreamAndCompact(t *testing.T) {
	var seenAutoCompact int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		switch r.URL.Path {
		case "/v1/responses":
			var req map[string]any
			_ = json.Unmarshal(body, &req)
			if cm, ok := req["context_management"].([]any); ok && len(cm) > 0 {
				if entry, ok := cm[0].(map[string]any); ok {
					if th, ok := entry["compact_threshold"].(float64); ok {
						seenAutoCompact = int64(th)
					}
				}
			}
			if req["stream"] == true {
				w.Header().Set("Content-Type", "text/event-stream")
				_, _ = io.WriteString(w, "event: response.created\ndata: {\"type\":\"response.created\",\"response\":{\"id\":\"r_s1\",\"status\":\"in_progress\",\"model\":\"gpt-test\"}}\n\n")
				_, _ = io.WriteString(w, "event: response.output_text.delta\ndata: {\"type\":\"response.output_text.delta\",\"delta\":\"hel\"}\n\n")
				_, _ = io.WriteString(w, "event: response.output_text.delta\ndata: {\"type\":\"response.output_text.delta\",\"delta\":\"lo\"}\n\n")
				_, _ = io.WriteString(w, "event: response.completed\ndata: {\"type\":\"response.completed\",\"response\":{\"id\":\"r_s1\",\"object\":\"response\",\"status\":\"completed\",\"model\":\"gpt-test\",\"output\":[{\"id\":\"m1\",\"type\":\"message\",\"role\":\"assistant\",\"status\":\"completed\",\"content\":[{\"type\":\"output_text\",\"text\":\"hello\"}]}],\"usage\":{\"input_tokens\":3,\"output_tokens\":2,\"total_tokens\":5}}}\n\n")
				return
			}
			w.Header().Set("Content-Type", "application/json")
			if textCfg, ok := req["text"].(map[string]any); ok && textCfg["format"] != nil {
				_, _ = io.WriteString(w, `{"id":"r_dec","object":"response","status":"completed","model":"gpt-test","output":[{"id":"m1","type":"message","role":"assistant","status":"completed","content":[{"type":"output_text","text":"{\"action\":\"allow\"}"}]}],"usage":{"input_tokens":8,"output_tokens":4,"total_tokens":12}}`)
				return
			}
			_, _ = io.WriteString(w, `{"id":"r_gen","object":"response","status":"completed","model":"gpt-test","output":[{"id":"fc1","type":"function_call","call_id":"call_1","name":"search","arguments":"{\"q\":\"go\"}"}],"usage":{"input_tokens":5,"output_tokens":5,"total_tokens":10}}`)
		case "/v1/responses/compact":
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"id":"cmp_1","created_at":1700000000,"object":"response.compaction","output":[{"id":"m_c","type":"message","role":"assistant","status":"completed","content":[{"type":"output_text","text":"summary"}]}],"usage":{"input_tokens":20,"output_tokens":4,"total_tokens":24}}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	client, err := openai.New(openai.Config{
		APIKey:               keyring.NewSecretBytes([]byte("sk-test")),
		BaseURL:              srv.URL + "/v1",
		AllowInsecureBaseURL: true,
		DefaultModel:         "gpt-test",
		Timeout:              5 * time.Second,
		HTTPClient:           srv.Client(),
		Clock:                clock.NewFake(time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)),
	})
	if err != nil {
		t.Fatalf("openai.New: %v", err)
	}

	// Generate with tool call and auto-compact threshold.
	genResp, err := client.Generate(context.Background(), ai.GenerateRequest{
		Messages:          []ai.Message{ai.TextMessage(ai.RoleUser, "find go")},
		AutoCompactTokens: 8000,
		Tools: []ai.ToolSpec{{
			Name:       "search",
			Parameters: map[string]any{"type": "object", "properties": map[string]any{"q": map[string]any{"type": "string"}}, "required": []string{"q"}, "additionalProperties": false},
			Strict:     true,
		}},
	})
	if err != nil || genResp.FinishReason != ai.FinishToolCalls || len(genResp.ToolCalls) != 1 || seenAutoCompact != 8000 {
		t.Fatalf("Generate failed: resp=%+v compact=%d err=%v", genResp, seenAutoCompact, err)
	}

	// Decide strict structured output.
	ds, err := ai.NewDecisionSchema[decisionPayload]("guard", "Decision")
	if err != nil {
		t.Fatalf("NewDecisionSchema: %v", err)
	}
	dec, err := ai.Decide(context.Background(), client, ds, ai.DecisionRequest{
		Messages: []ai.Message{ai.TextMessage(ai.RoleUser, "check")},
	})
	if err != nil || dec.Value.Action != "allow" {
		t.Fatalf("Decide failed: %+v err=%v", dec, err)
	}

	// Stream events.
	var deltas strings.Builder
	sResp, err := client.Stream(context.Background(), ai.GenerateRequest{
		Messages: []ai.Message{ai.TextMessage(ai.RoleUser, "hi")},
	}, func(ev ai.StreamEvent) error {
		if ev.Kind == ai.StreamEventTextDelta {
			deltas.WriteString(ev.TextDelta)
		}
		return nil
	})
	if err != nil || deltas.String() != "hello" || sResp.Text != "hello" {
		t.Fatalf("Stream failed: deltas=%q resp=%+v err=%v", deltas.String(), sResp, err)
	}

	// Explicit Compact round-trip.
	cmp, err := client.Compact(context.Background(), ai.CompactRequest{
		Messages: []ai.Message{ai.TextMessage(ai.RoleUser, "long history")},
	})
	if err != nil || cmp.ResponseID != "cmp_1" || len(cmp.OpaqueContext) == 0 {
		t.Fatalf("Compact failed: %+v err=%v", cmp, err)
	}
	if _, err := client.Generate(context.Background(), ai.GenerateRequest{
		OpaqueContext: cmp.OpaqueContext,
		Messages:      []ai.Message{ai.TextMessage(ai.RoleUser, "continue")},
	}); err != nil {
		t.Fatalf("Generate with compacted opaque context failed: %v", err)
	}
}
