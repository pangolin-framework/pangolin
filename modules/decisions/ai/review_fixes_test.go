package ai_test

import (
	"context"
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
