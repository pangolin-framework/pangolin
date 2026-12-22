package ai_test

import (
	"context"
	"testing"

	"github.com/pangolin-framework/pangolin/kernel/app"
	"github.com/pangolin-framework/pangolin/modules/ai"
)

type cfgMap map[string]string

func (m cfgMap) Lookup(k string) (string, bool) {
	v, ok := m[k]
	return v, ok
}

func TestAIModuleSettingsAndOptions(t *testing.T) {
	s := ai.DefaultSettings()
	if s.Clone() != s {
		t.Fatal("Clone mismatch")
	}
	if err := s.Validate(); err != nil {
		t.Fatal(err)
	}
	s.MaxOutputBytes = 0
	if err := s.Validate(); err == nil {
		t.Fatal("expected error for zero MaxOutputBytes")
	}
	s = ai.DefaultSettings()
	if err := ai.BindSettings(nil, nil); err != nil {
		t.Fatal(err)
	}
	if err := ai.BindSettings(cfgMap{"ai.default_model": " gpt-5 ", "ai.max_output_bytes": "2048"}, &s); err != nil {
		t.Fatal(err)
	}
	if s.DefaultModel != "gpt-5" || s.MaxOutputBytes != 2048 {
		t.Fatalf("unexpected settings: %+v", s)
	}
	if err := ai.BindSettings(cfgMap{"ai.max_output_bytes": "bad"}, &s); err == nil {
		t.Fatal("expected invalid integer error")
	}
	m := ai.NewModule()
	if m.Name != "ai" {
		t.Fatalf("unexpected module name: %s", m.Name)
	}
	// Configure through a real Root builder and stop immediately on ready.
	ctx, cancel := context.WithCancel(context.Background())
	if err := app.Run(ctx, m, app.OnReady(cancel)); err != nil {
		t.Fatalf("Configure via app.Run failed: %v", err)
	}
	ds, err := ai.NewDecisionSchema[struct {
		OK bool `json:"ok" jsonschema:"required"`
	}]("check", "desc")
	if err != nil || ds.SchemaHash() == "" {
		t.Fatalf("expected non-empty SchemaHash, err=%v", err)
	}
	if _, err := ai.NewDecisionSchema[struct{ OK bool }]("", "desc"); err == nil {
		t.Fatal("expected empty name error")
	}
	type decT struct {
		OK bool `json:"ok" jsonschema:"required"`
	}
	dt, err := ai.NewDecisionSchema[decT]("dec", "d")
	if err != nil {
		t.Fatal(err)
	}
	// Decide error branches.
	if _, err := ai.Decide(context.Background(), nil, dt, ai.DecisionRequest{}); err == nil {
		t.Fatal("expected nil gen error")
	}
	cctx, ccancel := context.WithCancel(context.Background())
	ccancel()
	if _, err := ai.Decide(cctx, stubStructGen{}, dt, ai.DecisionRequest{Messages: []ai.Message{ai.TextMessage(ai.RoleUser, "x")}}); err == nil {
		t.Fatal("expected cancelled error")
	}
	if _, err := ai.Decide(context.Background(), stubStructGen{}, ai.DecisionSchema[decT]{}, ai.DecisionRequest{Messages: []ai.Message{ai.TextMessage(ai.RoleUser, "x")}}); err == nil {
		t.Fatal("expected uncompiled schema error")
	}
	if _, err := ai.Decide(context.Background(), stubStructGen{}, dt, ai.DecisionRequest{}); err == nil {
		t.Fatal("expected empty messages error")
	}
	for _, resp := range []ai.GenerateResponse{
		{Text: `{"ok":true}`, FinishReason: ai.FinishRefusal},
		{Text: `{"ok":true}`, FinishReason: ai.FinishLength},
		{Text: `{"ok":true}`, FinishReason: ai.FinishIncomplete},
		{Text: `{"ok":true}`, FinishReason: ai.FinishCancelled},
		{Text: `not-json`, FinishReason: ai.FinishStop},
		{Text: `{"ok":"bad"}`, FinishReason: ai.FinishStop},
		{Text: `{"ok":true,"extra":1}`, FinishReason: ai.FinishStop},
	} {
		if _, err := ai.Decide(context.Background(), stubStructGen{resp: resp}, dt, ai.DecisionRequest{Messages: []ai.Message{ai.TextMessage(ai.RoleUser, "x")}}); err == nil {
			t.Fatalf("expected error for resp %+v", resp)
		}
	}
}

type stubStructGen struct {
	resp ai.GenerateResponse
}

func (s stubStructGen) GenerateStructured(context.Context, ai.GenerateRequest) (ai.GenerateResponse, error) {
	return s.resp, nil
}
