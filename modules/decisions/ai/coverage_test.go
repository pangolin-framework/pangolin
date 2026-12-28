package ai_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	modai "github.com/pangolin-framework/pangolin/modules/ai"
	"github.com/pangolin-framework/pangolin/modules/aiworkspace"
	"github.com/pangolin-framework/pangolin/modules/decisions"
	decai "github.com/pangolin-framework/pangolin/modules/decisions/ai"
	"github.com/pangolin-framework/pangolin/platform/httpclient"
)

type stubWS struct {
	ws  aiworkspace.Workspace
	err error
}

func (s stubWS) GetWorkspace(context.Context, string) (aiworkspace.Workspace, error) {
	return s.ws, s.err
}

func TestAIDecisionProviderCoveragePaths(t *testing.T) {
	ctx := context.Background()
	qs := decai.QuestionSet{
		Model:        "gpt-4o-2024-11-20",
		WorkspaceID:  "ws-1",
		Instructions: "classify",
		Questions: []decai.Question{
			{ID: "ok", Kind: decai.KindBinary, Prompt: "is valid?"},
			{ID: "tags", Kind: decai.KindChoice, Prompt: "tags", Options: []string{"a", "b"}, Multi: true},
			{ID: "score", Kind: decai.KindScore, Prompt: "score", Min: 0, Max: 10},
		},
	}
	if _, err := decai.NewProvider(nil, nil, nil); !errors.Is(err, decisions.ErrInvalid) {
		t.Fatalf("nil generator err = %v", err)
	}
	for _, bad := range []decai.QuestionSet{
		{Model: "gpt-4o-2024-11-20"},
		{Model: "gpt-4o-2024-11-20", Questions: []decai.Question{{ID: "q", Kind: decai.KindBinary, Prompt: "p"}, {ID: "q", Kind: decai.KindBinary, Prompt: "p"}}},
		{Model: "gpt-4o-2024-11-20", Questions: []decai.Question{{ID: "c", Kind: decai.KindChoice, Prompt: "p", Options: []string{"only1"}}}},
		{Model: "gpt-4o-2024-11-20", Questions: []decai.Question{{ID: "s", Kind: decai.KindScore, Prompt: "p", Min: 5, Max: 2}}},
		{Model: "gpt-4o-2024-11-20", Questions: []decai.Question{{ID: "u", Kind: "weird", Prompt: "p"}}},
		{Model: "gpt-4o:latest", Questions: []decai.Question{{ID: "b", Kind: decai.KindBinary, Prompt: "p"}}},
	} {
		if _, err := decai.NewProvider(&stubGen{}, nil, map[string]decai.QuestionSet{"d": bad}); !errors.Is(err, decisions.ErrInvalid) {
			t.Fatalf("expected ErrInvalid for %+v, got %v", bad, err)
		}
	}

	p, err := decai.NewProvider(&stubGen{resp: modai.GenerateResponse{
		Text:         `{"answers":{"ok":true,"tags":["a"],"score":7},"confidence":0.95}`,
		FinishReason: modai.FinishStop,
	}}, stubWS{ws: aiworkspace.Workspace{ID: "ws-1", Enabled: true}}, map[string]decai.QuestionSet{"d.multi": qs})
	if err != nil {
		t.Fatal(err)
	}
	if p.Name() != decai.ProviderName || !p.Capabilities().SupportsConfidence || p.ValidateDeclaration(decisions.Declaration{Name: "d.multi"}) != nil || p.ValidateDeclaration(decisions.Declaration{Name: "missing"}) != nil {
		t.Fatal("unexpected provider metadata")
	}
	vp, _ := json.Marshal(qs)
	res := p.Evaluate(ctx, decisions.EvalRequest{
		DecisionName: "d.multi", InputJSON: json.RawMessage(`{"x":1}`), VersionPayload: vp,
		Attachments: []decisions.BinaryAttachment{{Name: "img.png", ContentType: "image/png", Data: []byte("PNG")}},
	})
	if res.Undetermined != nil || res.ModelVersion != qs.Model {
		t.Fatalf("unexpected success eval: %+v", res)
	}
	if r := p.Evaluate(ctx, decisions.EvalRequest{DecisionName: "d.multi", VersionPayload: json.RawMessage(`{bad`)}); r.Undetermined == nil || r.Undetermined.Code != decisions.CodeParseError {
		t.Fatalf("bad VersionPayload: %+v", r)
	}
	if r := p.Evaluate(ctx, decisions.EvalRequest{DecisionName: "unknown"}); r.Undetermined == nil || r.Undetermined.Code != decisions.CodeModelNotFound {
		t.Fatalf("missing qs: %+v", r)
	}
	pBadWS, _ := decai.NewProvider(&stubGen{}, stubWS{err: errors.New("boom")}, map[string]decai.QuestionSet{"d.multi": qs})
	if r := pBadWS.Evaluate(ctx, decisions.EvalRequest{DecisionName: "d.multi"}); r.Undetermined == nil || r.Undetermined.Code != decisions.CodeProviderUnavailable {
		t.Fatalf("ws err: %+v", r)
	}
	pDisWS, _ := decai.NewProvider(&stubGen{}, stubWS{ws: aiworkspace.Workspace{ID: "ws-1", Enabled: false}}, map[string]decai.QuestionSet{"d.multi": qs})
	if r := pDisWS.Evaluate(ctx, decisions.EvalRequest{DecisionName: "d.multi"}); r.Undetermined == nil || r.Undetermined.Code != decisions.CodeProviderUnavailable {
		t.Fatalf("disabled ws: %+v", r)
	}
	for _, tc := range []struct {
		gen  *stubGen
		code decisions.UndeterminedCode
	}{
		{&stubGen{err: context.DeadlineExceeded}, decisions.CodeTimeout},
		{&stubGen{err: errors.New("down")}, decisions.CodeProviderUnavailable},
		{&stubGen{resp: modai.GenerateResponse{FinishReason: modai.FinishRefusal}}, decisions.CodeProviderFatal},
		{&stubGen{resp: modai.GenerateResponse{FinishReason: modai.FinishLength}}, decisions.CodeParseError},
		{&stubGen{resp: modai.GenerateResponse{FinishReason: modai.FinishCancelled}}, decisions.CodeTimeout},
		{&stubGen{resp: modai.GenerateResponse{FinishReason: "other"}}, decisions.CodeProviderUnavailable},
		{&stubGen{resp: modai.GenerateResponse{FinishReason: modai.FinishStop, Text: `{"answers":{}}`}}, decisions.CodeParseError},
	} {
		px, _ := decai.NewProvider(tc.gen, nil, map[string]decai.QuestionSet{"d.multi": qs})
		r := px.Evaluate(ctx, decisions.EvalRequest{DecisionName: "d.multi"})
		if r.Undetermined == nil || r.Undetermined.Code != tc.code {
			t.Fatalf("want %s, got %+v", tc.code, r)
		}
	}
}

func TestAIHTTPProviderErrorPaths(t *testing.T) {
	ctx := context.Background()
	status := http.StatusOK
	body := `{"value":true,"confidence":0.8,"model_version":"v1.2.3"}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Key") != "k" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	defer srv.Close()

	if _, err := decai.NewHTTPProvider(decai.HTTPProviderConfig{EndpointURL: srv.URL, ModelVersion: "latest"}); err == nil {
		t.Fatal("expected floating model rejected")
	}
	if _, err := decai.NewHTTPProvider(decai.HTTPProviderConfig{EndpointURL: srv.URL, ModelVersion: "v1.0.0"}); err == nil {
		t.Fatal("expected http/private rejected without opts")
	}
	p, err := decai.NewHTTPProvider(decai.HTTPProviderConfig{
		EndpointURL:  srv.URL,
		ModelVersion: "v1.0.0",
		Headers:      map[string]string{"X-Key": "k"},
		ClientConfig: httpclient.Config{AllowHTTP: true, AllowPrivate: true},
		MaxRespBytes: 128,
	})
	if err != nil {
		t.Fatal(err)
	}
	if p.Name() != "ai-http" || !p.Capabilities().SupportsDynamic || p.ValidateDeclaration(decisions.Declaration{}) != nil {
		t.Fatal("unexpected HTTPProvider metadata")
	}
	okRes := p.Evaluate(ctx, decisions.EvalRequest{DecisionName: "x", InputJSON: json.RawMessage(`{"a":1}`)})
	if okRes.Undetermined != nil || okRes.ModelVersion != "v1.2.3" {
		t.Fatalf("HTTP ok = %+v", okRes)
	}
	status = http.StatusBadGateway
	if r := p.Evaluate(ctx, decisions.EvalRequest{DecisionName: "x", InputJSON: json.RawMessage(`{}`)}); r.Undetermined == nil || r.Undetermined.Code != decisions.CodeProviderUnavailable {
		t.Fatalf("502 = %+v", r)
	}
	status = http.StatusOK
	body = `{bad`
	if r := p.Evaluate(ctx, decisions.EvalRequest{DecisionName: "x", InputJSON: json.RawMessage(`{}`)}); r.Undetermined == nil || r.Undetermined.Code != decisions.CodeParseError {
		t.Fatalf("bad json = %+v", r)
	}
	body = strings.Repeat("a", 500)
	if r := p.Evaluate(ctx, decisions.EvalRequest{DecisionName: "x", InputJSON: json.RawMessage(`{}`)}); r.Undetermined == nil || r.Undetermined.Code != decisions.CodeParseError {
		t.Fatalf("oversize = %+v", r)
	}
	cctx, cancel := context.WithCancel(ctx)
	cancel()
	if r := p.Evaluate(cctx, decisions.EvalRequest{DecisionName: "x", InputJSON: json.RawMessage(`{}`)}); r.Undetermined == nil || r.Undetermined.Code != decisions.CodeTimeout {
		t.Fatalf("canceled = %+v", r)
	}
}
