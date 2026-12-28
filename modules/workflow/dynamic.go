package workflow

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"time"
)

// ActivityFunc is a compiled Go step handler bound by name from DefinitionSpec.
// No arbitrary script execution is permitted.
type ActivityFunc func(context.Context, *StepContext) error

// ActivityRegistry holds compiled Go handlers referenced by dynamic DefinitionSpecs.
type ActivityRegistry struct {
	mu          sync.RWMutex
	activities  map[string]ActivityFunc
	compensates map[string]ActivityFunc
}

func NewActivityRegistry() *ActivityRegistry {
	return &ActivityRegistry{
		activities:  map[string]ActivityFunc{},
		compensates: map[string]ActivityFunc{},
	}
}

func (r *ActivityRegistry) Register(name string, fn ActivityFunc) error {
	name = strings.TrimSpace(name)
	if r == nil || name == "" || fn == nil {
		return ErrInvalid
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, dup := r.activities[name]; dup {
		return ErrConflict
	}
	r.activities[name] = fn
	return nil
}

func (r *ActivityRegistry) RegisterCompensate(name string, fn ActivityFunc) error {
	name = strings.TrimSpace(name)
	if r == nil || name == "" || fn == nil {
		return ErrInvalid
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, dup := r.compensates[name]; dup {
		return ErrConflict
	}
	r.compensates[name] = fn
	return nil
}

func (r *ActivityRegistry) getActivity(name string) (ActivityFunc, bool) {
	r.mu.RLock()
	fn, ok := r.activities[name]
	r.mu.RUnlock()
	return fn, ok
}

func (r *ActivityRegistry) getCompensate(name string) (ActivityFunc, bool) {
	r.mu.RLock()
	fn, ok := r.compensates[name]
	r.mu.RUnlock()
	return fn, ok
}

// BranchCase maps a compiled boolean condition expression to a target step.
type BranchCase struct {
	Condition string `json:"condition"`
	NextStep  string `json:"next_step"`
}

// ConditionEvaluator compiles declarative branch expressions (for example via
// the independent modules/workflow/cel bridge) into deterministic predicates.
type ConditionEvaluator interface {
	CompileCondition(expr string) (func(context.Context, *StepContext) (bool, error), error)
}

// StepSpec describes one declarative node in a runtime-published workflow definition.
type StepSpec struct {
	Name           string `json:"name"`
	Kind           string `json:"kind"` // "task", "wait_event", "wait_until"
	Activity       string `json:"activity,omitempty"`
	Compensate     string `json:"compensate,omitempty"`
	EventName      string `json:"event_name,omitempty"`
	EventKeyField  string `json:"event_key_field,omitempty"`
	TimeoutSeconds int64  `json:"timeout_seconds,omitempty"`
	OnTimeoutStep  string `json:"on_timeout_step,omitempty"`
	DelaySeconds   int64  `json:"delay_seconds,omitempty"`
	NextStep       string `json:"next_step,omitempty"`
}

// ConditionalStepSpec adds declarative routing to an ordinary step.
type ConditionalStepSpec struct {
	StepSpec
	Cases           []BranchCase `json:"cases,omitempty"`
	DefaultNextStep string       `json:"default_next_step,omitempty"`
}

// DefinitionSpec is a versioned JSON-serializable workflow graph.
type DefinitionSpec struct {
	Name      string     `json:"name"`
	Version   int64      `json:"version"`
	FirstStep string     `json:"first_step"`
	Steps     []StepSpec `json:"steps"`
}

// DefinitionStore persists immutable published DefinitionSpecs.
type DefinitionStore interface {
	PublishDefinition(ctx context.Context, spec DefinitionSpec, publishedBy string, publishedAt time.Time) error
	GetDefinition(ctx context.Context, workflowName string, version int64) (DefinitionSpec, bool, error)
	GetLatestDefinition(ctx context.Context, workflowName string) (DefinitionSpec, bool, error)
}

// ConditionalDefinitionSpec is a versioned JSON-serializable workflow graph.
type ConditionalDefinitionSpec struct {
	Name      string                `json:"name"`
	Version   int64                 `json:"version"`
	FirstStep string                `json:"first_step"`
	Steps     []ConditionalStepSpec `json:"steps"`
}

// ConditionalDefinitionStore persists immutable published ConditionalDefinitionSpecs.
type ConditionalDefinitionStore interface {
	PublishConditionalDefinition(ctx context.Context, spec ConditionalDefinitionSpec, publishedBy string, publishedAt time.Time) error
	GetConditionalDefinition(ctx context.Context, workflowName string, version int64) (ConditionalDefinitionSpec, bool, error)
	GetLatestConditionalDefinition(ctx context.Context, workflowName string) (ConditionalDefinitionSpec, bool, error)
}

// CompileDefinitionSpec validates registered activities, reachability (no orphan
// nodes), and absence of synchronous cycles containing no Wait* pause node.
func CompileDefinitionSpec(spec DefinitionSpec, reg *ActivityRegistry) (*Definition, error) {
	steps := make([]ConditionalStepSpec, len(spec.Steps))
	for i, step := range spec.Steps {
		steps[i].StepSpec = step
	}
	return CompileDefinitionSpecWithConditions(ConditionalDefinitionSpec{Name: spec.Name, Version: spec.Version, FirstStep: spec.FirstStep, Steps: steps}, reg, nil)
}

// CompileDefinitionSpecWithConditions compiles spec while enabling declarative
// "branch" nodes evaluated via condEval (e.g. modules/workflow/cel).
func CompileDefinitionSpecWithConditions(spec ConditionalDefinitionSpec, reg *ActivityRegistry, condEval ConditionEvaluator) (*Definition, error) {
	if reg == nil || strings.TrimSpace(spec.Name) == "" || len(spec.Steps) == 0 || spec.Version < 0 {
		return nil, ErrInvalid
	}
	byName := make(map[string]ConditionalStepSpec, len(spec.Steps))
	for _, st := range spec.Steps {
		if st.Kind != "branch" && (len(st.Cases) > 0 || st.DefaultNextStep != "") {
			return nil, fmt.Errorf("%w: conditions require a branch step", ErrInvalid)
		}
		name := strings.TrimSpace(st.Name)
		if name == "" {
			return nil, fmt.Errorf("%w: empty step name", ErrInvalid)
		}
		if _, dup := byName[name]; dup {
			return nil, fmt.Errorf("%w: duplicate step %q", ErrInvalid, name)
		}
		byName[name] = st
	}
	first := strings.TrimSpace(spec.FirstStep)
	if first == "" {
		first = strings.TrimSpace(spec.Steps[0].Name)
	}
	if _, ok := byName[first]; !ok {
		return nil, fmt.Errorf("%w: first step %q missing", ErrInvalid, first)
	}

	type compiledCase struct {
		pred func(context.Context, *StepContext) (bool, error)
		next string
	}
	compiledBranches := map[string][]compiledCase{}

	// Validate edges, registered activities, and branch conditions.
	for _, st := range spec.Steps {
		if st.NextStep != "" {
			if _, ok := byName[st.NextStep]; !ok {
				return nil, fmt.Errorf("%w: step %q points to unknown next step %q", ErrInvalid, st.Name, st.NextStep)
			}
		}
		if st.OnTimeoutStep != "" {
			if _, ok := byName[st.OnTimeoutStep]; !ok {
				return nil, fmt.Errorf("%w: step %q points to unknown timeout step %q", ErrInvalid, st.Name, st.OnTimeoutStep)
			}
		}
		switch st.Kind {
		case "task":
			if _, ok := reg.getActivity(st.Activity); !ok {
				return nil, fmt.Errorf("%w: unregistered activity %q", ErrInvalid, st.Activity)
			}
			if st.Compensate != "" {
				if _, ok := reg.getCompensate(st.Compensate); !ok {
					return nil, fmt.Errorf("%w: unregistered compensate %q", ErrInvalid, st.Compensate)
				}
			}
		case "branch":
			if st.NextStep != "" || st.OnTimeoutStep != "" {
				return nil, fmt.Errorf("%w: branch %q must use cases and default_next_step", ErrInvalid, st.Name)
			}
			if condEval == nil {
				return nil, fmt.Errorf("%w: branch step %q requires a ConditionEvaluator", ErrInvalid, st.Name)
			}
			if len(st.Cases) == 0 {
				return nil, fmt.Errorf("%w: branch step %q requires at least one case", ErrInvalid, st.Name)
			}
			if st.DefaultNextStep != "" {
				if _, ok := byName[st.DefaultNextStep]; !ok {
					return nil, fmt.Errorf("%w: branch %q points to unknown default_next_step %q", ErrInvalid, st.Name, st.DefaultNextStep)
				}
			}
			cases := make([]compiledCase, 0, len(st.Cases))
			for i, bc := range st.Cases {
				if bc.NextStep != "" {
					if _, ok := byName[bc.NextStep]; !ok {
						return nil, fmt.Errorf("%w: branch %q case %d points to unknown next_step %q", ErrInvalid, st.Name, i, bc.NextStep)
					}
				}
				pred, err := condEval.CompileCondition(bc.Condition)
				if err != nil {
					return nil, fmt.Errorf("%w: branch %q case %d condition invalid: %w", ErrInvalid, st.Name, i, err)
				}
				if pred == nil {
					return nil, fmt.Errorf("%w: branch %q case %d compiled nil predicate", ErrInvalid, st.Name, i)
				}
				cases = append(cases, compiledCase{pred: pred, next: bc.NextStep})
			}
			compiledBranches[st.Name] = cases
		case "wait_event":
			if strings.TrimSpace(st.EventName) == "" {
				return nil, fmt.Errorf("%w: wait_event %q missing event_name", ErrInvalid, st.Name)
			}
		case "wait_until":
			if st.DelaySeconds <= 0 {
				return nil, fmt.Errorf("%w: wait_until %q requires positive delay_seconds", ErrInvalid, st.Name)
			}
		default:
			return nil, fmt.Errorf("%w: unknown step kind %q", ErrInvalid, st.Kind)
		}
	}

	// Reachability check from first step (reject orphan nodes).
	reachable := map[string]bool{}
	var mark func(string)
	mark = func(name string) {
		if name == "" || reachable[name] {
			return
		}
		reachable[name] = true
		st := byName[name]
		mark(st.NextStep)
		mark(st.OnTimeoutStep)
		if st.Kind == "branch" {
			for _, bc := range st.Cases {
				mark(bc.NextStep)
			}
			mark(st.DefaultNextStep)
		}
	}
	mark(first)
	if len(reachable) != len(byName) {
		return nil, fmt.Errorf("%w: workflow contains unreachable orphan step", ErrInvalid)
	}

	// Reject synchronous cycles containing NO Wait* pause step (including through branch nodes).
	state := map[string]int{} // 0=unvisited, 1=visiting, 2=done
	var hasSyncCycle func(string) bool
	hasSyncCycle = func(name string) bool {
		if name == "" {
			return false
		}
		st := byName[name]
		if st.Kind == "wait_event" || st.Kind == "wait_until" {
			return false
		}
		switch state[name] {
		case 1:
			return true
		case 2:
			return false
		}
		state[name] = 1
		if st.Kind == "branch" {
			for _, bc := range st.Cases {
				if hasSyncCycle(bc.NextStep) {
					return true
				}
			}
			if hasSyncCycle(st.DefaultNextStep) {
				return true
			}
		} else if hasSyncCycle(st.NextStep) {
			return true
		}
		state[name] = 2
		return false
	}
	for _, st := range spec.Steps {
		if (st.Kind == "task" || st.Kind == "branch") && hasSyncCycle(st.Name) {
			return nil, fmt.Errorf("%w: synchronous cycle detected involving %q", ErrInvalid, st.Name)
		}
	}

	// Build executable Definition.
	def := NewDefinition(spec.Name)
	def.Version = spec.Version
	def.firstStep = first
	for _, st := range spec.Steps {
		stCopy := st
		switch stCopy.Kind {
		case "task":
			fn, _ := reg.getActivity(stCopy.Activity)
			sd := &stepDef{name: stCopy.Name, kind: kindTask, taskFn: fn, nextStep: stCopy.NextStep}
			if stCopy.Compensate != "" {
				sd.compensate, _ = reg.getCompensate(stCopy.Compensate)
			}
			def.steps[stCopy.Name] = sd
			def.order = append(def.order, stCopy.Name)
		case "branch":
			cases := compiledBranches[stCopy.Name]
			defNext := stCopy.DefaultNextStep
			sd := &stepDef{
				name: stCopy.Name,
				kind: kindBranch,
				branchFn: func(ctx context.Context, sc *StepContext) (string, error) {
					for _, bc := range cases {
						ok, err := bc.pred(ctx, sc)
						if err != nil {
							return "", err
						}
						if ok {
							return bc.next, nil
						}
					}
					return defNext, nil
				},
			}
			def.steps[stCopy.Name] = sd
			def.order = append(def.order, stCopy.Name)
		case "wait_event":
			keyField := strings.TrimSpace(stCopy.EventKeyField)
			keyFn := func(sc *StepContext) string {
				if keyField == "" {
					return sc.InstanceID
				}
				var m map[string]any
				if err := json.Unmarshal(sc.Data, &m); err != nil {
					return ""
				}
				v, _ := m[keyField]
				return fmt.Sprint(v)
			}
			sd := &stepDef{
				name:          stCopy.Name,
				kind:          kindWaitEvent,
				eventName:     stCopy.EventName,
				eventKeyFn:    keyFn,
				nextStep:      stCopy.NextStep,
				onTimeoutStep: stCopy.OnTimeoutStep,
			}
			if stCopy.TimeoutSeconds > 0 {
				dur := time.Duration(stCopy.TimeoutSeconds) * time.Second
				sd.timeoutFn = func(*StepContext) time.Duration { return dur }
			}
			def.steps[stCopy.Name] = sd
			def.order = append(def.order, stCopy.Name)
		case "wait_until":
			dur := time.Duration(stCopy.DelaySeconds) * time.Second
			sd := &stepDef{
				name:     stCopy.Name,
				kind:     kindWaitUntil,
				delayFn:  func(*StepContext) time.Duration { return dur },
				nextStep: stCopy.NextStep,
			}
			def.steps[stCopy.Name] = sd
			def.order = append(def.order, stCopy.Name)
		}
	}
	if err := def.Validate(); err != nil {
		return nil, err
	}
	return def, nil
}
