package ai_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/modules/decisions"
	"github.com/pangolin-framework/pangolin/modules/decisions/ai"
	"github.com/pangolin-framework/pangolin/platform/httpclient"
)

func TestHTTPProviderReadErrorAndOversized(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/big":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"value":"` + strings.Repeat("x", 2048) + `"}`))
		case "/slow":
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusOK)
			if fl, ok := w.(http.Flusher); ok {
				fl.Flush()
			}
			select {
			case <-time.After(2 * time.Second):
			case <-r.Context().Done():
			}
		}
	}))
	defer srv.Close()

	mk := func(path string) *ai.HTTPProvider {
		p, err := ai.NewHTTPProvider(ai.HTTPProviderConfig{
			EndpointURL:  srv.URL + path,
			ModelVersion: "v1.0.0",
			MaxRespBytes: 128,
			ClientConfig: httpclient.Config{AllowHTTP: true, AllowPrivate: true, Timeout: 5 * time.Second},
		})
		if err != nil {
			t.Fatal(err)
		}
		return p
	}

	bigResp := mk("/big").Evaluate(context.Background(), decisions.EvalRequest{InputJSON: []byte(`{}`)})
	if bigResp.Undetermined == nil || bigResp.Undetermined.Code != decisions.CodeParseError {
		t.Fatalf("oversized resp = %+v, want CodeParseError", bigResp.Undetermined)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 80*time.Millisecond)
	defer cancel()
	slowResp := mk("/slow").Evaluate(ctx, decisions.EvalRequest{InputJSON: []byte(`{}`)})
	if slowResp.Undetermined == nil || slowResp.Undetermined.Code != decisions.CodeTimeout {
		t.Fatalf("slow body resp = %+v, want CodeTimeout", slowResp.Undetermined)
	}
	_ = errors.New
}

func TestHTTPProviderHonorsAndValidatesModelVersionOverridesAndResponses(t *testing.T) {
	var (
		hits        int
		gotModel    string
		respBody    = `{"value":{"ok":true}}`
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		var body struct {
			ModelVersion string `json:"model_version"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("decode request body: %v", err)
		}
		gotModel = body.ModelVersion
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(respBody))
	}))
	defer srv.Close()

	p, err := ai.NewHTTPProvider(ai.HTTPProviderConfig{
		EndpointURL:  srv.URL,
		ModelVersion: "v1.0.0",
		ClientConfig: httpclient.Config{AllowHTTP: true, AllowPrivate: true, Timeout: 5 * time.Second},
	})
	if err != nil {
		t.Fatal(err)
	}

	// 1. Valid req.ModelVersion overrides default in outbound body and returned ModelVersion.
	resp := p.Evaluate(context.Background(), decisions.EvalRequest{
		ModelVersion: "clf-2026-02",
		InputJSON:    []byte(`{}`),
	})
	if resp.Undetermined != nil || gotModel != "clf-2026-02" || resp.ModelVersion != "clf-2026-02" {
		t.Fatalf("override resp = %+v, sent=%q, want clf-2026-02", resp, gotModel)
	}

	// 2. Floating req.ModelVersion is rejected before hitting upstream HTTP endpoint.
	for _, floating := range []string{"latest", "gpt-4o-latest", "auto", "default", "m:latest", "   "} {
		hits = 0
		r := p.Evaluate(context.Background(), decisions.EvalRequest{
			ModelVersion: floating,
			InputJSON:    []byte(`{}`),
		})
		if hits != 0 || r.Undetermined == nil || r.Undetermined.Code != decisions.CodeInvalidInput {
			t.Fatalf("floating req.ModelVersion %q: hits=%d resp=%+v, want hits=0 CodeInvalidInput", floating, hits, r.Undetermined)
		}
	}

	// 3. Floating upstream response model_version is rejected with CodeParseError.
	for _, floating := range []string{"latest", "clf-latest", "auto"} {
		respBody = `{"value":{"ok":true},"model_version":"` + floating + `"}`
		r := p.Evaluate(context.Background(), decisions.EvalRequest{InputJSON: []byte(`{}`)})
		if r.Undetermined == nil || r.Undetermined.Code != decisions.CodeParseError {
			t.Fatalf("floating resp model_version %q: resp=%+v, want CodeParseError", floating, r.Undetermined)
		}
	}
}
