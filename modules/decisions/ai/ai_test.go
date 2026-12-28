package ai_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	modai "github.com/pangolin-framework/pangolin/modules/ai"
	"github.com/pangolin-framework/pangolin/modules/decisions"
	decai "github.com/pangolin-framework/pangolin/modules/decisions/ai"
	"github.com/pangolin-framework/pangolin/platform/httpclient"
)

type stubGen struct {
	gotReq modai.GenerateRequest
	resp   modai.GenerateResponse
	err    error
}

func (g *stubGen) GenerateStructured(_ context.Context, req modai.GenerateRequest) (modai.GenerateResponse, error) {
	g.gotReq = req
	return g.resp, g.err
}

func TestAIDecisionRejectsFloatingModelAndBatchesQuestions(t *testing.T) {
	gen := &stubGen{
		resp: modai.GenerateResponse{
			FinishReason: modai.FinishStop,
			Text:         `{"answers":{"urgent":true,"category":"billing","score":8.5},"confidence":0.91}`,
		},
	}
	for _, floating := range []string{"", "latest", "gpt-4o:latest", "my-model-latest", "auto", "default"} {
		if _, err := decai.NewProvider(gen, nil, map[string]decai.QuestionSet{
			"ticket.triage": {Model: floating, Questions: []decai.Question{{ID: "urgent", Kind: decai.KindBinary, Prompt: "urgent?"}}},
		}); !errors.Is(err, decisions.ErrInvalid) {
			t.Fatalf("floating model %q err = %v, want ErrInvalid", floating, err)
		}
	}
	prov, err := decai.NewProvider(gen, nil, map[string]decai.QuestionSet{
		"ticket.triage": {
			Model: "gpt-4o-2026-08-01",
			Questions: []decai.Question{
				{ID: "urgent", Kind: decai.KindBinary, Prompt: "Is urgent?"},
				{ID: "category", Kind: decai.KindChoice, Prompt: "Category?", Options: []string{"billing", "tech"}},
				{ID: "score", Kind: decai.KindScore, Prompt: "Severity 0..10", Min: 0, Max: 10},
			},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	resp := prov.Evaluate(context.Background(), decisions.EvalRequest{
		DecisionID:   "d-1",
		DecisionName: "ticket.triage",
		InputJSON:    json.RawMessage(`{"text":"charged twice"}`),
		Attachments:  []decisions.BinaryAttachment{{Name: "receipt.png", ContentType: "image/png", Data: []byte("PNG")}},
	})
	if resp.Undetermined != nil || resp.Confidence == nil || *resp.Confidence != 0.91 {
		t.Fatalf("unexpected response: %+v", resp)
	}
	if len(gen.gotReq.Messages[0].Parts) != 2 || gen.gotReq.Messages[0].Parts[1].Type != "image" {
		t.Fatalf("expected multimodal image part: %+v", gen.gotReq.Messages[0].Parts)
	}

	// Refusal maps to Undetermined(CodeProviderFatal).
	gen.resp.FinishReason = modai.FinishRefusal
	ref := prov.Evaluate(context.Background(), decisions.EvalRequest{DecisionName: "ticket.triage", InputJSON: json.RawMessage(`{}`)})
	if ref.Undetermined == nil || ref.Undetermined.Code != decisions.CodeProviderFatal {
		t.Fatalf("refusal = %+v", ref)
	}
}

func TestAIHTTPProviderPinnedAndSSRFGuarded(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"value":{"ok":true},"confidence":0.88,"model_version":"clf-2026-01"}`))
	}))
	defer ts.Close()

	// Production defaults block plain HTTP loopback (SSRF guard).
	if _, err := decai.NewHTTPProvider(decai.HTTPProviderConfig{
		EndpointURL:  ts.URL,
		ModelVersion: "clf-2026-01",
	}); err == nil {
		t.Fatal("expected SSRF block for plain HTTP loopback without AllowHTTP/AllowPrivate")
	}

	hp, err := decai.NewHTTPProvider(decai.HTTPProviderConfig{
		EndpointURL:  ts.URL,
		ModelVersion: "clf-2026-01",
		ClientConfig: httpclient.Config{AllowHTTP: true, AllowPrivate: true},
	})
	if err != nil {
		t.Fatal(err)
	}
	resp := hp.Evaluate(context.Background(), decisions.EvalRequest{
		DecisionID: "d-2", DecisionName: "fraud.score", InputJSON: json.RawMessage(`{"x":1}`),
	})
	if resp.Undetermined != nil || resp.ModelVersion != "clf-2026-01" || resp.Confidence == nil || *resp.Confidence != 0.88 {
		t.Fatalf("HTTPProvider = %+v", resp)
	}
}
