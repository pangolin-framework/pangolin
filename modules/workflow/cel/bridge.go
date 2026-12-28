// Package cel bridges modules/workflow dynamic branch conditions with
// modules/decisions/cel without introducing any coupling in modules/workflow core.
package cel

import (
	"context"
	"fmt"

	decCEL "github.com/pangolin-framework/pangolin/modules/decisions/cel"
	"github.com/pangolin-framework/pangolin/modules/workflow"
)

// Evaluator implements workflow.ConditionEvaluator using statically validated,
// cost-bounded boolean CEL expressions evaluated against workflow StepContext.Data.
type Evaluator struct {
	Env    *decCEL.TypeEnv
	Limits decCEL.CostLimits
}

var _ workflow.ConditionEvaluator = (*Evaluator)(nil)

// NewEvaluator constructs a CEL workflow branch condition evaluator.
// Passing nil env enables dynamic JSON field lookup against StepContext.Data.
func NewEvaluator(env *decCEL.TypeEnv, limits decCEL.CostLimits) *Evaluator {
	return &Evaluator{Env: env, Limits: limits}
}

// CompileCondition compiles expr into a deterministic boolean predicate.
func (e *Evaluator) CompileCondition(expr string) (func(context.Context, *workflow.StepContext) (bool, error), error) {
	wantBool := decCEL.TypeBool
	allowDyn := e.Env == nil
	prog, err := decCEL.Compile(expr, decCEL.CompileOptions{
		Env:        e.Env,
		OutputType: &wantBool,
		Limits:     e.Limits,
		AllowDyn:   allowDyn,
	})
	if err != nil {
		return nil, err
	}
	return func(ctx context.Context, sc *workflow.StepContext) (bool, error) {
		vars := map[string]any{}
		if sc != nil && len(sc.Data) > 0 {
			decoded, err := decCEL.DecodeInputJSON(sc.Data, e.Env)
			if err != nil {
				return false, err
			}
			if decoded != nil {
				vars = decoded
			}
		}
		out, err := prog.Eval(ctx, vars)
		if err != nil {
			return false, err
		}
		b, ok := out.(bool)
		if !ok {
			return false, fmt.Errorf("%w: branch condition returned %T, want bool", decCEL.ErrEval, out)
		}
		return b, nil
	}, nil
}
