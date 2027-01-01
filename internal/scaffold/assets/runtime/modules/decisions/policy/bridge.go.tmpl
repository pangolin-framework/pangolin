// Package policybridge bridges modules/decisions (CEL/DMN/AI decision graphs)
// to security/policy.RuleEvaluator and BatchRuleEvaluator while preserving
// V012_MODULE_ISOLATION (security/* never imports modules/decisions).
package policybridge

import (
	"context"
	"fmt"
	"strings"

	"github.com/pangolin-framework/pangolin/modules/decisions"
	"github.com/pangolin-framework/pangolin/security/policy"
	"github.com/pangolin-framework/pangolin/security/scope"
)

// Attributes is a JSON-object map that implements jsonschema.Provider so
// internal/jsonschema accepts dynamic attribute bags inside EvalInput.
type Attributes map[string]any

// JSONSchema returns the open JSON object schema for Attributes.
func (Attributes) JSONSchema() map[string]any {
	return map[string]any{
		"type":                 "object",
		"additionalProperties": true,
	}
}

// EvalInput is the canonical typed input schema passed to authorization decisions.
type EvalInput struct {
	TenantID      string     `json:"tenant_id"`
	ScopeKind     string     `json:"scope_kind"`
	ScopeID       string     `json:"scope_id"`
	PrincipalKind string     `json:"principal_kind"`
	PrincipalID   string     `json:"principal_id"`
	Permission    string     `json:"permission"`
	Attributes    Attributes `json:"attributes,omitempty"`
}

// OutputDecision is the canonical typed output schema returned by authorization decisions.
type OutputDecision struct {
	Effect string `json:"effect"` // "allow" | "deny" | "abstain"
	Reason string `json:"reason,omitempty"`
}

// DefineSpec compiles a typed decisions.Spec[EvalInput, OutputDecision].
func DefineSpec(name string, opts ...decisions.DeclareOption) (decisions.Spec[EvalInput, OutputDecision], error) {
	return decisions.Define[EvalInput, OutputDecision](name, opts...)
}

// AttrExtractor extracts request/resource attributes for decision evaluation.
type AttrExtractor func(ctx context.Context, target scope.ScopeRef, principal scope.PrincipalRef, permission string) (map[string]any, error)

// Config configures an Evaluator bridging decisions.Service to policy.RuleEvaluator.
type Config struct {
	Service       *decisions.Service
	Spec          decisions.Spec[EvalInput, OutputDecision]
	AttrExtractor AttrExtractor
	// RestrictOnly suppresses positive "allow" results (returning Abstain),
	// letting decisions strictly narrow permissions (e.g. maintenance windows).
	RestrictOnly bool
	EvalOptions  decisions.EvalOptions
}

// Evaluator adapts a decisions.Service into policy.RuleEvaluator and
// policy.BatchRuleEvaluator with strict three-state fail-closed mapping.
type Evaluator struct {
	cfg Config
}

var (
	_ policy.RuleEvaluator      = (*Evaluator)(nil)
	_ policy.BatchRuleEvaluator = (*Evaluator)(nil)
)

// NewEvaluator validates cfg and constructs an Evaluator.
func NewEvaluator(cfg Config) (*Evaluator, error) {
	if cfg.Service == nil {
		return nil, fmt.Errorf("%w: decisions Service is required", policy.ErrInvalid)
	}
	if cfg.Spec.Declaration().Name == "" {
		return nil, fmt.Errorf("%w: decisions Spec is required", policy.ErrInvalid)
	}
	return &Evaluator{cfg: cfg}, nil
}

func (e *Evaluator) buildInput(ctx context.Context, target scope.ScopeRef, principal scope.PrincipalRef, permission string) (EvalInput, error) {
	var attrs map[string]any
	if e.cfg.AttrExtractor != nil {
		var err error
		attrs, err = e.cfg.AttrExtractor(ctx, target, principal, permission)
		if err != nil {
			return EvalInput{}, err
		}
	}
	return EvalInput{
		TenantID:      target.TenantID,
		ScopeKind:     target.Kind,
		ScopeID:       target.ID,
		PrincipalKind: principal.Kind,
		PrincipalID:   principal.ID,
		Permission:    permission,
		Attributes:    attrs,
	}, nil
}

func (e *Evaluator) mapResult(res decisions.Result[OutputDecision]) (policy.Decision, error) {
	if res.IsUndetermined() {
		return policy.Abstain, fmt.Errorf("%w: %w", scope.ErrAuthorityUnavailable, res.Err())
	}
	switch strings.ToLower(strings.TrimSpace(res.Value.Effect)) {
	case "allow":
		if e.cfg.RestrictOnly {
			return policy.Abstain, nil
		}
		return policy.Allow, nil
	case "deny":
		return policy.Deny, nil
	case "abstain":
		return policy.Abstain, nil
	default:
		return policy.Abstain, fmt.Errorf("%w: unknown decision effect %q", policy.ErrInvalid, res.Value.Effect)
	}
}

// Evaluate implements policy.RuleEvaluator.
func (e *Evaluator) Evaluate(ctx context.Context, target scope.ScopeRef, principal scope.PrincipalRef, permission string) (policy.Decision, error) {
	if e == nil || e.cfg.Service == nil || ctx == nil {
		return policy.Abstain, policy.ErrInvalid
	}
	in, err := e.buildInput(ctx, target, principal, permission)
	if err != nil {
		return policy.Abstain, err
	}
	res := decisions.Evaluate[EvalInput, OutputDecision](ctx, e.cfg.Service, e.cfg.Spec, in, e.cfg.EvalOptions)
	return e.mapResult(res)
}

// EvaluateBatch implements policy.BatchRuleEvaluator using decisions.EvaluateBatch
// so EffectivePermissions evaluates an entire catalog in one batch pass.
func (e *Evaluator) EvaluateBatch(ctx context.Context, target scope.ScopeRef, principal scope.PrincipalRef, permissions []string) (map[string]policy.Decision, error) {
	if e == nil || e.cfg.Service == nil || ctx == nil {
		return nil, policy.ErrInvalid
	}
	if len(permissions) == 0 {
		return map[string]policy.Decision{}, nil
	}
	inputs := make([]EvalInput, len(permissions))
	for i, perm := range permissions {
		in, err := e.buildInput(ctx, target, principal, perm)
		if err != nil {
			return nil, err
		}
		inputs[i] = in
	}
	results := decisions.EvaluateBatch[EvalInput, OutputDecision](ctx, e.cfg.Service, e.cfg.Spec, inputs, e.cfg.EvalOptions)
	out := make(map[string]policy.Decision, len(permissions))
	for i, res := range results {
		d, err := e.mapResult(res)
		if err != nil {
			return nil, err
		}
		if d != policy.Abstain {
			out[permissions[i]] = d
		}
	}
	return out, nil
}
