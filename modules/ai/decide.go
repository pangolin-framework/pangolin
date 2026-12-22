package ai

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/pangolin-framework/pangolin/internal/jsonschema"
)

// DecisionSchema holds a startup-compiled strict JSON Schema for T.
type DecisionSchema[T any] struct {
	Name        string
	Description string
	compiled    jsonschema.Compiled
}

// NewDecisionSchema compiles and validates T's strict schema at startup so
// unsupported types (any, map, cycles, opaque unmarshalers) fail immediately.
func NewDecisionSchema[T any](name, description string) (DecisionSchema[T], error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return DecisionSchema[T]{}, fmt.Errorf("%w: decision schema name required", ErrInvalid)
	}
	compiled, err := jsonschema.Compile[T]()
	if err != nil {
		return DecisionSchema[T]{}, fmt.Errorf("%w: %w", ErrInvalid, err)
	}
	return DecisionSchema[T]{
		Name:        name,
		Description: strings.TrimSpace(description),
		compiled:    compiled,
	}, nil
}

// SchemaHash returns the deterministic SHA-256 hash of the compiled schema.
func (s DecisionSchema[T]) SchemaHash() string {
	return s.compiled.Hash
}

// StrictSchema returns an isolated copy of the LLM strict JSON Schema.
func (s DecisionSchema[T]) StrictSchema() map[string]any {
	return s.compiled.Clone().Strict
}

// DecisionRequest supplies prompt inputs for ai.Decide[T].
type DecisionRequest struct {
	Model           string
	Instructions    string
	Messages        []Message
	MaxOutputTokens int64
	Temperature     *float64
	MaxOutputBytes  int64
}

// DecisionResult returns a validated typed decision alongside usage metadata.
type DecisionResult[T any] struct {
	Value        T
	Usage        Usage
	FinishReason FinishReason
	ResponseID   string
}

// Decide executes a strict structured decision against gen. Refusals,
// truncations, incomplete responses, cancellations, schema mismatches, and
// strict decoding failures all return explicit errors and never expose a zero
// T as a valid decision.
func Decide[T any](ctx context.Context, gen StructuredGenerator, schema DecisionSchema[T], req DecisionRequest) (DecisionResult[T], error) {
	var zero DecisionResult[T]
	if ctx == nil || gen == nil {
		return zero, ErrCapabilityMissing
	}
	if err := ctx.Err(); err != nil {
		return zero, err
	}
	if schema.Name == "" || schema.compiled.Hash == "" {
		return zero, fmt.Errorf("%w: uncompiled decision schema", ErrInvalid)
	}
	if len(req.Messages) == 0 {
		return zero, fmt.Errorf("%w: at least one message required", ErrInvalid)
	}
	maxBytes := req.MaxOutputBytes
	if maxBytes <= 0 {
		maxBytes = 1 << 20
	}
	resp, err := gen.GenerateStructured(ctx, GenerateRequest{
		Model:           req.Model,
		Instructions:    req.Instructions,
		Messages:        req.Messages,
		MaxOutputTokens: req.MaxOutputTokens,
		Temperature:     req.Temperature,
		OutputFormat: &OutputFormat{
			Name:        schema.Name,
			Description: schema.Description,
			Schema:      schema.StrictSchema(),
			Strict:      true,
		},
	})
	if err != nil {
		return zero, err
	}
	if err := ctx.Err(); err != nil {
		return zero, err
	}
	switch resp.FinishReason {
	case FinishStop:
	case FinishRefusal:
		return zero, ErrRefusal
	case FinishLength:
		return zero, ErrTruncated
	case FinishIncomplete:
		return zero, ErrIncomplete
	case FinishCancelled:
		return zero, context.Canceled
	default:
		return zero, fmt.Errorf("%w: finish reason %q", ErrIncomplete, resp.FinishReason)
	}
	raw := []byte(resp.Text)
	if err := jsonschema.ValidateOutput(schema.compiled, raw); err != nil {
		if errors.Is(err, jsonschema.ErrMalformedJSON) {
			return zero, fmt.Errorf("%w: %w", ErrSchemaMismatch, err)
		}
		return zero, fmt.Errorf("%w: %w", ErrSchemaMismatch, err)
	}
	value, err := jsonschema.DecodeStrict[T](raw, maxBytes)
	if err != nil {
		if errors.Is(err, jsonschema.ErrValidation) {
			return zero, fmt.Errorf("%w: %w", ErrValidation, err)
		}
		return zero, fmt.Errorf("%w: %w", ErrSchemaMismatch, err)
	}
	return DecisionResult[T]{
		Value:        value,
		Usage:        resp.Usage,
		FinishReason: resp.FinishReason,
		ResponseID:   resp.ResponseID,
	}, nil
}
