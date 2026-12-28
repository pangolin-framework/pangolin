// Package ai bridges modules/decisions with modules/ai and modules/aiworkspace
// under strict AI_MODULE_ISOLATION (no OpenAI SDK or transport/http imports).
package ai

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/pangolin-framework/pangolin/internal/jsonschema"
	modai "github.com/pangolin-framework/pangolin/modules/ai"
	"github.com/pangolin-framework/pangolin/modules/aiworkspace"
	"github.com/pangolin-framework/pangolin/modules/decisions"
)

// ProviderName is the registered decisions.Provider name for LLM decisions.
const ProviderName = "ai"

// QuestionKind identifies one typed sub-question inside a QuestionSet.
type QuestionKind string

const (
	KindBinary QuestionKind = "binary"
	KindChoice QuestionKind = "choice"
	KindScore  QuestionKind = "score"
)

// Question declares one structured sub-question batched into a single LLM request.
type Question struct {
	ID      string       `json:"id"`
	Kind    QuestionKind `json:"kind"`
	Prompt  string       `json:"prompt"`
	Options []string     `json:"options,omitempty"`
	Multi   bool         `json:"multi,omitempty"`
	Min     float64      `json:"min,omitempty"`
	Max     float64      `json:"max,omitempty"`
}

// QuestionSet binds a decision to a pinned model version and question batch.
type QuestionSet struct {
	Model        string     `json:"model"`
	WorkspaceID  string     `json:"workspace_id,omitempty"`
	Instructions string     `json:"instructions,omitempty"`
	Questions    []Question `json:"questions"`
}

// ValidatePinnedModel rejects floating aliases to ensure reproducible decisions.
func ValidatePinnedModel(model string) error {
	m := strings.TrimSpace(model)
	lower := strings.ToLower(m)
	if m == "" || lower == "latest" || lower == "auto" || lower == "default" || strings.HasSuffix(lower, ":latest") || strings.HasSuffix(lower, "-latest") {
		return fmt.Errorf("%w: model version must be pinned (got %q)", decisions.ErrInvalid, model)
	}
	return nil
}

// Validate checks a QuestionSet for pinned model version and well-formed sub-questions.
func (qs QuestionSet) Validate() error {
	if err := ValidatePinnedModel(qs.Model); err != nil {
		return err
	}
	if len(qs.Questions) == 0 {
		return fmt.Errorf("%w: question set requires at least one question", decisions.ErrInvalid)
	}
	seen := map[string]bool{}
	for _, q := range qs.Questions {
		id := strings.TrimSpace(q.ID)
		if id == "" || seen[id] || strings.TrimSpace(q.Prompt) == "" {
			return fmt.Errorf("%w: invalid or duplicate question %q", decisions.ErrInvalid, q.ID)
		}
		seen[id] = true
		switch q.Kind {
		case KindBinary:
		case KindChoice:
			if len(q.Options) < 2 {
				return fmt.Errorf("%w: choice question %q requires >= 2 options", decisions.ErrInvalid, q.ID)
			}
		case KindScore:
			if q.Max <= q.Min {
				return fmt.Errorf("%w: score question %q requires max > min", decisions.ErrInvalid, q.ID)
			}
		default:
			return fmt.Errorf("%w: unknown question kind %q", decisions.ErrInvalid, q.Kind)
		}
	}
	return nil
}

// WorkspaceLookup optionally verifies that a bound Workspace is enabled.
type WorkspaceLookup interface {
	GetWorkspace(ctx context.Context, id string) (aiworkspace.Workspace, error)
}

// Provider adapts modules/ai.StructuredGenerator to decisions.Provider.
type Provider struct {
	Generator    modai.StructuredGenerator
	Workspaces   WorkspaceLookup
	QuestionSets map[string]QuestionSet
}

var _ decisions.Provider = (*Provider)(nil)

func NewProvider(gen modai.StructuredGenerator, ws WorkspaceLookup, sets map[string]QuestionSet) (*Provider, error) {
	if gen == nil {
		return nil, decisions.ErrInvalid
	}
	cloned := make(map[string]QuestionSet, len(sets))
	for name, qs := range sets {
		if err := qs.Validate(); err != nil {
			return nil, fmt.Errorf("decision %q: %w", name, err)
		}
		cloned[name] = qs
	}
	return &Provider{Generator: gen, Workspaces: ws, QuestionSets: cloned}, nil
}

func (p *Provider) Name() string { return ProviderName }

func (p *Provider) Capabilities() decisions.ProviderCapabilities {
	return decisions.ProviderCapabilities{
		SupportsConfidence: true,
		SupportsBinary:     true,
		SupportsDynamic:    true,
	}
}

func (p *Provider) ValidateDeclaration(decl decisions.Declaration) error {
	qs, ok := p.QuestionSets[decl.Name]
	if !ok {
		return nil
	}
	return qs.Validate()
}

// Evaluate batches all questions in the resolved QuestionSet into ONE structured
// LLM request and forwards binary attachments as multimodal image content parts.
func (p *Provider) Evaluate(ctx context.Context, req decisions.EvalRequest) decisions.EvalResponse {
	qs, ok := p.QuestionSets[req.DecisionName]
	if len(req.VersionPayload) > 0 {
		var dynamicQS QuestionSet
		if err := json.Unmarshal(req.VersionPayload, &dynamicQS); err != nil {
			return decisions.EvalResponse{Undetermined: &decisions.UndeterminedReason{Code: decisions.CodeParseError, Message: err.Error(), Cause: err}}
		}
		qs = dynamicQS
		ok = true
	}
	if !ok {
		return decisions.EvalResponse{Undetermined: &decisions.UndeterminedReason{Code: decisions.CodeModelNotFound, Message: "no question set for " + req.DecisionName}}
	}
	if err := qs.Validate(); err != nil {
		return decisions.EvalResponse{Undetermined: &decisions.UndeterminedReason{Code: decisions.CodeInvalidInput, Message: err.Error(), Cause: err}}
	}
	if qs.WorkspaceID != "" && p.Workspaces != nil {
		ws, err := p.Workspaces.GetWorkspace(ctx, qs.WorkspaceID)
		if err != nil {
			return decisions.EvalResponse{Undetermined: &decisions.UndeterminedReason{Code: decisions.CodeProviderUnavailable, Message: err.Error(), Cause: err}}
		}
		if !ws.Enabled {
			return decisions.EvalResponse{Undetermined: &decisions.UndeterminedReason{Code: decisions.CodeProviderUnavailable, Message: "workspace disabled"}}
		}
	}

	schema := buildQuestionSetSchema(qs)
	parts := []modai.ContentPart{
		{Type: "text", Text: buildPrompt(qs, req.InputJSON)},
	}
	for _, att := range req.Attachments {
		raw, _ := json.Marshal(map[string]any{
			"name":         att.Name,
			"content_type": att.ContentType,
			"data":         att.Data,
		})
		parts = append(parts, modai.ContentPart{Type: "image", Raw: raw})
	}
	resp, err := p.Generator.GenerateStructured(ctx, modai.GenerateRequest{
		Model:        qs.Model,
		Instructions: qs.Instructions,
		Messages:     []modai.Message{{Role: modai.RoleUser, Parts: parts}},
		OutputFormat: &modai.OutputFormat{
			Name:   strings.ReplaceAll(req.DecisionName, ".", "_"),
			Schema: schema,
			Strict: true,
		},
	})
	if err != nil {
		code := decisions.CodeProviderUnavailable
		if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
			code = decisions.CodeTimeout
		}
		return decisions.EvalResponse{Undetermined: &decisions.UndeterminedReason{Code: code, Message: err.Error(), Cause: err}}
	}
	switch resp.FinishReason {
	case modai.FinishStop:
	case modai.FinishRefusal:
		return decisions.EvalResponse{Undetermined: &decisions.UndeterminedReason{Code: decisions.CodeProviderFatal, Message: "model refused request"}}
	case modai.FinishLength:
		return decisions.EvalResponse{Undetermined: &decisions.UndeterminedReason{Code: decisions.CodeParseError, Message: "model output truncated"}}
	case modai.FinishCancelled:
		return decisions.EvalResponse{Undetermined: &decisions.UndeterminedReason{Code: decisions.CodeTimeout, Message: "model request canceled"}}
	default:
		return decisions.EvalResponse{Undetermined: &decisions.UndeterminedReason{Code: decisions.CodeProviderUnavailable, Message: "incomplete model output"}}
	}
	raw := []byte(resp.Text)
	if err := jsonschema.ValidateOutput(jsonschema.Compiled{MCP: schema}, raw); err != nil {
		return decisions.EvalResponse{Undetermined: &decisions.UndeterminedReason{Code: decisions.CodeParseError, Message: err.Error(), Cause: err}}
	}
	var envelope struct {
		Answers    map[string]json.RawMessage `json:"answers"`
		Confidence *float64                   `json:"confidence"`
	}
	if err := json.Unmarshal(raw, &envelope); err != nil {
		return decisions.EvalResponse{Undetermined: &decisions.UndeterminedReason{Code: decisions.CodeParseError, Message: err.Error(), Cause: err}}
	}
	answersJSON, err := json.Marshal(envelope.Answers)
	if err != nil {
		return decisions.EvalResponse{Undetermined: &decisions.UndeterminedReason{Code: decisions.CodeParseError, Message: err.Error(), Cause: err}}
	}
	return decisions.EvalResponse{
		ValueJSON:    answersJSON,
		Confidence:   envelope.Confidence,
		ModelVersion: qs.Model,
	}
}

func buildQuestionSetSchema(qs QuestionSet) map[string]any {
	answerProps := make(map[string]any, len(qs.Questions))
	answerReq := make([]string, 0, len(qs.Questions))
	for _, q := range qs.Questions {
		answerReq = append(answerReq, q.ID)
		switch q.Kind {
		case KindBinary:
			answerProps[q.ID] = map[string]any{"type": "boolean"}
		case KindChoice:
			enums := make([]any, len(q.Options))
			for i, o := range q.Options {
				enums[i] = o
			}
			if q.Multi {
				answerProps[q.ID] = map[string]any{"type": "array", "items": map[string]any{"type": "string", "enum": enums}}
			} else {
				answerProps[q.ID] = map[string]any{"type": "string", "enum": enums}
			}
		case KindScore:
			answerProps[q.ID] = map[string]any{"type": "number", "minimum": q.Min, "maximum": q.Max}
		}
	}
	return map[string]any{
		"type":                 "object",
		"additionalProperties": false,
		"required":             []string{"answers", "confidence"},
		"properties": map[string]any{
			"answers": map[string]any{
				"type":                 "object",
				"additionalProperties": false,
				"required":             answerReq,
				"properties":           answerProps,
			},
			"confidence": map[string]any{"type": "number", "minimum": 0, "maximum": 1},
		},
	}
}

func buildPrompt(qs QuestionSet, inputJSON json.RawMessage) string {
	var b strings.Builder
	b.WriteString("Evaluate the following questions for the JSON input.\nQuestions:\n")
	for _, q := range qs.Questions {
		fmt.Fprintf(&b, "- %s (%s): %s\n", q.ID, q.Kind, q.Prompt)
	}
	b.WriteString("\nInput:\n")
	b.Write(inputJSON)
	return b.String()
}
