package ai_test

import (
	"context"
	"errors"
	"testing"

	"github.com/pangolin-framework/pangolin/modules/ai"
)

type triageDecision struct {
	Priority string `json:"priority" jsonschema:"required,enum=low|high"`
	Summary  string `json:"summary" jsonschema:"required,minLength=1"`
}

func (d triageDecision) Validate() error {
	if d.Priority == "high" && len(d.Summary) < 3 {
		return errors.New("high priority needs summary")
	}
	return nil
}

type stubStructured struct {
	resp ai.GenerateResponse
	err  error
}

func (s stubStructured) GenerateStructured(context.Context, ai.GenerateRequest) (ai.GenerateResponse, error) {
	return s.resp, s.err
}

func TestDecideHandlesSuccessAndFailureModes(t *testing.T) {
	ds, err := ai.NewDecisionSchema[triageDecision]("triage", "Classify ticket priority")
	if err != nil {
		t.Fatalf("NewDecisionSchema: %v", err)
	}
	req := ai.DecisionRequest{
		Model:    "gpt-test",
		Messages: []ai.Message{ai.TextMessage(ai.RoleUser, "server down")},
	}
	res, err := ai.Decide(context.Background(), stubStructured{
		resp: ai.GenerateResponse{
			ResponseID:   "resp_1",
			Text:         `{"priority":"high","summary":"outage"}`,
			FinishReason: ai.FinishStop,
			Usage:        ai.Usage{InputTokens: 10, OutputTokens: 5, TotalTokens: 15},
		},
	}, ds, req)
	if err != nil || res.Value.Priority != "high" || res.ResponseID != "resp_1" {
		t.Fatalf("expected valid decision, got %+v err=%v", res, err)
	}

	for _, tc := range []struct {
		name string
		resp ai.GenerateResponse
		want error
	}{
		{"refusal", ai.GenerateResponse{FinishReason: ai.FinishRefusal}, ai.ErrRefusal},
		{"truncated", ai.GenerateResponse{FinishReason: ai.FinishLength, Text: `{"priority":"high"`}, ai.ErrTruncated},
		{"incomplete", ai.GenerateResponse{FinishReason: ai.FinishIncomplete}, ai.ErrIncomplete},
		{"bad_json", ai.GenerateResponse{FinishReason: ai.FinishStop, Text: `{"priority":"high","PRIORITY":"low","summary":"abc"}`}, ai.ErrSchemaMismatch},
		{"unknown_field", ai.GenerateResponse{FinishReason: ai.FinishStop, Text: `{"priority":"low","summary":"ok","extra":1}`}, ai.ErrSchemaMismatch},
		{"validation_fail", ai.GenerateResponse{FinishReason: ai.FinishStop, Text: `{"priority":"high","summary":"x"}`}, ai.ErrValidation},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ai.Decide(context.Background(), stubStructured{resp: tc.resp}, ds, req)
			if !errors.Is(err, tc.want) {
				t.Fatalf("want %v, got %v (value=%+v)", tc.want, err, got.Value)
			}
			if got.Value != (triageDecision{}) {
				t.Fatalf("failed decision must never return non-zero value: %+v", got.Value)
			}
		})
	}
}

func TestNewDecisionSchemaRejectsInvalidTypes(t *testing.T) {
	type bad struct {
		Any any `json:"any"`
	}
	if _, err := ai.NewDecisionSchema[bad]("bad", ""); !errors.Is(err, ai.ErrInvalid) {
		t.Fatalf("expected ErrInvalid, got %v", err)
	}
}
