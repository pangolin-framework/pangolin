package openai_test

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/modules/ai"
	"github.com/pangolin-framework/pangolin/modules/ai/openai"
	"github.com/pangolin-framework/pangolin/security/keyring"
)

func TestUC_OPENAI_01_ResponsesStrictDecisionAndCompact(t *testing.T) {
	t.Run("happy-strict-decide-and-compact-roundtrip", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			if r.URL.Path == "/v1/responses/compact" {
				_, _ = io.WriteString(w, `{"id":"cmp_uc","created_at":1700000000,"object":"response.compaction","output":[{"id":"m1","type":"message","role":"assistant","status":"completed","content":[{"type":"output_text","text":"sum"}]}],"usage":{"input_tokens":10,"output_tokens":2,"total_tokens":12}}`)
				return
			}
			_, _ = io.WriteString(w, `{"id":"r_uc","object":"response","status":"completed","model":"gpt-test","output":[{"id":"m1","type":"message","role":"assistant","status":"completed","content":[{"type":"output_text","text":"{\"action\":\"allow\"}"}]}],"usage":{"input_tokens":5,"output_tokens":3,"total_tokens":8}}`)
		}))
		defer srv.Close()
		client, err := openai.New(openai.Config{
			APIKey:               keyring.NewSecretBytes([]byte("sk-uc")),
			BaseURL:              srv.URL + "/v1",
			AllowInsecureBaseURL: true,
			DefaultModel:         "gpt-test",
			Timeout:              5 * time.Second,
			HTTPClient:           srv.Client(),
			Clock:                clock.NewFake(time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)),
		})
		if err != nil {
			t.Fatal(err)
		}
		ds, err := ai.NewDecisionSchema[decisionPayload]("guard", "Decision")
		if err != nil {
			t.Fatal(err)
		}
		res, err := ai.Decide(context.Background(), client, ds, ai.DecisionRequest{Messages: []ai.Message{ai.TextMessage(ai.RoleUser, "check")}})
		if err != nil || res.Value.Action != "allow" {
			t.Fatalf("Decide failed: %+v err=%v", res, err)
		}
		cmp, err := client.Compact(context.Background(), ai.CompactRequest{Messages: []ai.Message{ai.TextMessage(ai.RoleUser, "long")}})
		if err != nil || len(cmp.OpaqueContext) == 0 {
			t.Fatalf("Compact failed: %+v err=%v", cmp, err)
		}
	})

	t.Run("negative-refusal-truncation-and-incomplete-never-return-zero-t", func(t *testing.T) {
		for _, respJSON := range []string{
			`{"id":"r1","object":"response","status":"incomplete","model":"gpt-test","output":[],"usage":{"input_tokens":1,"output_tokens":1,"total_tokens":2}}`,
			`{"id":"r2","object":"response","status":"completed","model":"gpt-test","output":[{"id":"m1","type":"message","role":"assistant","status":"completed","content":[{"type":"refusal","refusal":"nope"}]}],"usage":{"input_tokens":1,"output_tokens":1,"total_tokens":2}}`,
		} {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				_, _ = io.WriteString(w, respJSON)
			}))
			client, err := openai.New(openai.Config{
				APIKey:               keyring.NewSecretBytes([]byte("sk-uc")),
				BaseURL:              srv.URL + "/v1",
				AllowInsecureBaseURL: true,
				DefaultModel:         "gpt-test",
				HTTPClient:           srv.Client(),
				Clock:                clock.NewFake(time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)),
			})
			if err != nil {
				srv.Close()
				t.Fatal(err)
			}
			ds, _ := ai.NewDecisionSchema[decisionPayload]("guard", "Decision")
			if _, err := ai.Decide(context.Background(), client, ds, ai.DecisionRequest{Messages: []ai.Message{ai.TextMessage(ai.RoleUser, "x")}}); err == nil {
				srv.Close()
				t.Fatalf("expected error for %s", respJSON)
			}
			srv.Close()
		}
	})

	t.Run("boundary-insecure-http-blocked-unless-explicitly-allowed", func(t *testing.T) {
		if _, err := openai.New(openai.Config{
			APIKey:  keyring.NewSecretBytes([]byte("sk-uc")),
			BaseURL: "http://example.invalid/v1",
		}); !errors.Is(err, ai.ErrInvalid) {
			t.Fatalf("expected ErrInvalid for http base URL, got %v", err)
		}
	})
}
