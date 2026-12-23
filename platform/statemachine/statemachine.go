// Package statemachine provides a zero-dependency, generic declarative finite
// state machine with startup graph validation, Mermaid stateDiagram-v2 export,
// strict transactional UOW boundaries, guard/permission evaluation, and in-UOW
// local event publishing.
package statemachine

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/pangolin-framework/pangolin/domain"
	"github.com/pangolin-framework/pangolin/events/local"
	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/security/policy"
	"github.com/pangolin-framework/pangolin/security/scope"
)

var (
	// ErrInvalidGraph indicates an invalid state machine definition detected at Build time.
	ErrInvalidGraph = errors.New("STATEMACHINE_INVALID_GRAPH")
	// ErrBoundary indicates Fire was called outside an active writable transactional UOW.
	ErrBoundary = smErr{code: "STATEMACHINE_UOW_REQUIRED", status: http.StatusInternalServerError}
	// ErrTenantMismatch indicates the entity's tenant does not match the active scope binding.
	ErrTenantMismatch = smErr{code: "STATEMACHINE_TENANT_MISMATCH", status: http.StatusForbidden}
	// ErrTransitionNotPermitted indicates no configured transition matched or guards/permissions failed.
	ErrTransitionNotPermitted = smErr{code: "STATEMACHINE_TRANSITION_NOT_PERMITTED", status: http.StatusConflict}
	// ErrInvalidTarget indicates a dynamic transition resolved to an undeclared target state.
	ErrInvalidTarget = smErr{code: "STATEMACHINE_INVALID_TARGET", status: http.StatusInternalServerError}
)

type smErr struct {
	code   string
	status int
}

func (e smErr) Error() string   { return e.code }
func (e smErr) Code() string    { return e.code }
func (e smErr) HTTPStatus() int { return e.status }

// GuardResult reports whether a transition guard passed.
type GuardResult struct {
	OK     bool
	Code   string
	Reason string
}

// GuardOK returns a passing GuardResult.
func GuardOK() GuardResult { return GuardResult{OK: true} }

// GuardFail returns a failing GuardResult with structured code and reason.
func GuardFail(code, reason string) GuardResult {
	return GuardResult{OK: false, Code: code, Reason: reason}
}

// GuardFailure records one unmet guard or permission during Fire or CanFire.
type GuardFailure struct {
	Guard  string `json:"guard"`
	Code   string `json:"code"`
	Reason string `json:"reason"`
}

// TransitionError is returned when Fire cannot execute a transition. It wraps
// ErrTransitionNotPermitted and maps to HTTP 409 Conflict.
type TransitionError[S comparable, T comparable] struct {
	Machine     string         `json:"machine"`
	FromState   S              `json:"from_state"`
	Trigger     T              `json:"trigger"`
	UnmetGuards []GuardFailure `json:"unmet_guards,omitempty"`
}

func (e *TransitionError[S, T]) Error() string {
	if len(e.UnmetGuards) == 0 {
		return fmt.Sprintf("%s: machine %q cannot fire trigger %v from state %v",
			ErrTransitionNotPermitted.Code(), e.Machine, e.Trigger, e.FromState)
	}
	parts := make([]string, len(e.UnmetGuards))
	for i, g := range e.UnmetGuards {
		if g.Reason != "" {
			parts[i] = fmt.Sprintf("%s(%s: %s)", g.Guard, g.Code, g.Reason)
		} else {
			parts[i] = fmt.Sprintf("%s(%s)", g.Guard, g.Code)
		}
	}
	return fmt.Sprintf("%s: machine %q blocked firing %v from %v: %s",
		ErrTransitionNotPermitted.Code(), e.Machine, e.Trigger, e.FromState, strings.Join(parts, "; "))
}

func (e *TransitionError[S, T]) Unwrap() error { return ErrTransitionNotPermitted }
func (e *TransitionError[S, T]) Code() string  { return ErrTransitionNotPermitted.Code() }
func (e *TransitionError[S, T]) HTTPStatus() int {
	return http.StatusConflict
}

// GuardFunc evaluates a transition precondition for entity with context.
type GuardFunc[E any] func(ctx context.Context, entity E) (GuardResult, error)

// Transition describes an executed (or ignored/internal) state transition.
type Transition[E any, S comparable, T comparable] struct {
	Machine    string
	EntityType string
	EntityID   string
	Entity     E
	From       S
	To         S
	Trigger    T
	Actor      scope.PrincipalRef
	Scope      scope.ScopeRef
	Reason     string
	At         time.Time
	Changed    bool
	Internal   bool
	Ignored    bool
}

// StateChangedEvent is enqueued into events/local within the caller's UOW
// whenever Fire causes an actual state transition (Changed == true).
type StateChangedEvent[E any, S comparable, T comparable] struct {
	Transition Transition[E, S, T]
}

// TriggerInfo describes one currently permitted trigger returned by PermittedTriggers.
type TriggerInfo[S comparable, T comparable] struct {
	Trigger     T
	Target      S
	HasTarget   bool
	IsDynamic   bool
	IsInternal  bool
	IsIgnored   bool
	Description string
}

type ruleKind uint8

const (
	ruleStatic ruleKind = iota + 1
	ruleDynamic
	ruleInternal
	ruleIgnore
)

type guardSpec[E any] struct {
	name string
	fn   GuardFunc[E]
}

type transitionRule[E any, S comparable, T comparable] struct {
	kind        ruleKind
	trigger     T
	target      S
	resolver    func(context.Context, E) (S, error)
	action      func(context.Context, E) error
	transAction func(context.Context, Transition[E, S, T]) error
	guards      []guardSpec[E]
	permissions []string
	description string
}

func (r *transitionRule[E, S, T]) hasConditions() bool {
	return len(r.guards) > 0 || len(r.permissions) > 0
}

type stateSpec[E any, S comparable, T comparable] struct {
	state   S
	rules   []*transitionRule[E, S, T]
	onEntry []func(context.Context, Transition[E, S, T]) error
	onExit  []func(context.Context, Transition[E, S, T]) error
}

// TransitionOption customizes a transition rule.
type TransitionOption[E any, S comparable, T comparable] func(*transitionRule[E, S, T])

// WithGuard attaches a context-aware guard to a transition.
func WithGuard[E any, S comparable, T comparable](name string, fn GuardFunc[E]) TransitionOption[E, S, T] {
	return func(r *transitionRule[E, S, T]) {
		r.guards = append(r.guards, guardSpec[E]{name: strings.TrimSpace(name), fn: fn})
	}
}

// WithSyncGuard attaches a synchronous guard to a transition.
func WithSyncGuard[E any, S comparable, T comparable](name string, fn func(E) GuardResult) TransitionOption[E, S, T] {
	return func(r *transitionRule[E, S, T]) {
		if fn == nil {
			r.guards = append(r.guards, guardSpec[E]{name: strings.TrimSpace(name), fn: nil})
			return
		}
		r.guards = append(r.guards, guardSpec[E]{
			name: strings.TrimSpace(name),
			fn: func(_ context.Context, entity E) (GuardResult, error) {
				return fn(entity), nil
			},
		})
	}
}

// RequirePermission requires permission code via security/policy before the
// transition is permitted.
func RequirePermission[E any, S comparable, T comparable](code string) TransitionOption[E, S, T] {
	return func(r *transitionRule[E, S, T]) {
		r.permissions = append(r.permissions, strings.TrimSpace(code))
	}
}

// WithAction attaches an action invoked after SetState and before OnEntry.
func WithAction[E any, S comparable, T comparable](fn func(context.Context, Transition[E, S, T]) error) TransitionOption[E, S, T] {
	return func(r *transitionRule[E, S, T]) {
		r.transAction = fn
	}
}

// WithDescription attaches a human-readable description used in Mermaid output
// and PermittedTriggers metadata.
func WithDescription[E any, S comparable, T comparable](desc string) TransitionOption[E, S, T] {
	return func(r *transitionRule[E, S, T]) {
		r.description = strings.TrimSpace(desc)
	}
}

// Builder constructs an immutable Definition[E, S, T] with startup graph validation.
type Builder[E any, S comparable, T comparable] struct {
	name              string
	getState          func(E) S
	setState          func(E, S)
	getEntityID       func(E) string
	getTenantID       func(E) string
	hasInitial        bool
	initial           S
	rejectUnreachable bool
	states            map[S]*stateSpec[E, S, T]
	stateOrder        []S
	buildErrs         []string
}

// NewBuilder creates a new state machine builder.
func NewBuilder[E any, S comparable, T comparable](name string, getState func(E) S, setState func(E, S)) *Builder[E, S, T] {
	return &Builder[E, S, T]{
		name:     strings.TrimSpace(name),
		getState: getState,
		setState: setState,
		states:   make(map[S]*stateSpec[E, S, T]),
	}
}

// Initial declares the initial state of the machine.
func (b *Builder[E, S, T]) Initial(state S) *Builder[E, S, T] {
	if b.hasInitial {
		b.buildErrs = append(b.buildErrs, "initial state declared more than once")
	}
	b.hasInitial = true
	b.initial = state
	return b
}

// WithEntityID configures how entity IDs are extracted for events and history.
func (b *Builder[E, S, T]) WithEntityID(fn func(E) string) *Builder[E, S, T] {
	b.getEntityID = fn
	return b
}

// WithTenantID configures how an entity's tenant ID is extracted for scope
// ownership verification during Fire.
func (b *Builder[E, S, T]) WithTenantID(fn func(E) string) *Builder[E, S, T] {
	b.getTenantID = fn
	return b
}

// RejectUnreachable causes Build to fail if any declared state is unreachable
// from the initial state (note: dynamic targets cannot be proven statically,
// so use RejectUnreachable on static graphs).
func (b *Builder[E, S, T]) RejectUnreachable() *Builder[E, S, T] {
	b.rejectUnreachable = true
	return b
}

// State declares a state in the graph. Declaring the same state twice fails Build.
func (b *Builder[E, S, T]) State(s S) *StateBuilder[E, S, T] {
	if _, exists := b.states[s]; exists {
		b.buildErrs = append(b.buildErrs, fmt.Sprintf("duplicate state %v", s))
		return &StateBuilder[E, S, T]{builder: b, spec: b.states[s]}
	}
	spec := &stateSpec[E, S, T]{state: s}
	b.states[s] = spec
	b.stateOrder = append(b.stateOrder, s)
	return &StateBuilder[E, S, T]{builder: b, spec: spec}
}

// StateBuilder configures transitions and entry/exit hooks for one state.
type StateBuilder[E any, S comparable, T comparable] struct {
	builder *Builder[E, S, T]
	spec    *stateSpec[E, S, T]
}

// Permit declares a static transition from this state to target on trigger.
func (sb *StateBuilder[E, S, T]) Permit(trigger T, target S, opts ...TransitionOption[E, S, T]) *StateBuilder[E, S, T] {
	r := &transitionRule[E, S, T]{kind: ruleStatic, trigger: trigger, target: target}
	for _, opt := range opts {
		if opt != nil {
			opt(r)
		}
	}
	sb.spec.rules = append(sb.spec.rules, r)
	return sb
}

// PermitDynamic declares a transition whose target state is resolved at runtime.
func (sb *StateBuilder[E, S, T]) PermitDynamic(trigger T, resolver func(context.Context, E) (S, error), opts ...TransitionOption[E, S, T]) *StateBuilder[E, S, T] {
	r := &transitionRule[E, S, T]{kind: ruleDynamic, trigger: trigger, resolver: resolver}
	for _, opt := range opts {
		if opt != nil {
			opt(r)
		}
	}
	sb.spec.rules = append(sb.spec.rules, r)
	return sb
}

// InternalTransition runs action without leaving the current state or emitting
// OnExit/OnEntry/StateChangedEvent.
func (sb *StateBuilder[E, S, T]) InternalTransition(trigger T, action func(context.Context, E) error, opts ...TransitionOption[E, S, T]) *StateBuilder[E, S, T] {
	r := &transitionRule[E, S, T]{kind: ruleInternal, trigger: trigger, action: action}
	for _, opt := range opts {
		if opt != nil {
			opt(r)
		}
	}
	sb.spec.rules = append(sb.spec.rules, r)
	return sb
}

// Ignore explicitly accepts trigger in this state as a no-op.
func (sb *StateBuilder[E, S, T]) Ignore(trigger T) *StateBuilder[E, S, T] {
	sb.spec.rules = append(sb.spec.rules, &transitionRule[E, S, T]{kind: ruleIgnore, trigger: trigger})
	return sb
}

// OnEntry registers a hook executed after entering this state.
func (sb *StateBuilder[E, S, T]) OnEntry(fn func(context.Context, Transition[E, S, T]) error) *StateBuilder[E, S, T] {
	if fn == nil {
		sb.builder.buildErrs = append(sb.builder.buildErrs, fmt.Sprintf("state %v: nil OnEntry hook", sb.spec.state))
		return sb
	}
	sb.spec.onEntry = append(sb.spec.onEntry, fn)
	return sb
}

// OnExit registers a hook executed before leaving this state.
func (sb *StateBuilder[E, S, T]) OnExit(fn func(context.Context, Transition[E, S, T]) error) *StateBuilder[E, S, T] {
	if fn == nil {
		sb.builder.buildErrs = append(sb.builder.buildErrs, fmt.Sprintf("state %v: nil OnExit hook", sb.spec.state))
		return sb
	}
	sb.spec.onExit = append(sb.spec.onExit, fn)
	return sb
}

// State delegates back to Builder.State for fluent chaining.
func (sb *StateBuilder[E, S, T]) State(s S) *StateBuilder[E, S, T] {
	return sb.builder.State(s)
}

// Build validates and seals the immutable state machine Definition.
func (sb *StateBuilder[E, S, T]) Build() (*Definition[E, S, T], error) {
	return sb.builder.Build()
}

// Definition is an immutable, concurrency-safe compiled state graph (Singleton).
type Definition[E any, S comparable, T comparable] struct {
	name        string
	initial     S
	getState    func(E) S
	setState    func(E, S)
	getEntityID func(E) string
	getTenantID func(E) string
	states      map[S]*stateSpec[E, S, T]
	stateOrder  []S
}

// Build validates the graph statically and returns an immutable Definition.
func (b *Builder[E, S, T]) Build() (*Definition[E, S, T], error) {
	errs := append([]string(nil), b.buildErrs...)
	if b.name == "" {
		errs = append(errs, "machine name is required")
	}
	if b.getState == nil || b.setState == nil {
		errs = append(errs, "getState and setState callbacks are required")
	}
	if len(b.states) == 0 {
		errs = append(errs, "at least one state must be declared")
	}
	if !b.hasInitial {
		errs = append(errs, "initial state is required")
	} else if _, ok := b.states[b.initial]; !ok {
		errs = append(errs, fmt.Sprintf("initial state %v is not declared", b.initial))
	}

	clonedStates := make(map[S]*stateSpec[E, S, T], len(b.states))
	for _, s := range b.stateOrder {
		spec := b.states[s]
		unguardedSeen := make(map[T]bool)
		ignoreSeen := make(map[T]bool)
		rulesCopy := make([]*transitionRule[E, S, T], 0, len(spec.rules))

		for _, r := range spec.rules {
			switch r.kind {
			case ruleStatic:
				if _, ok := b.states[r.target]; !ok {
					errs = append(errs, fmt.Sprintf("state %v trigger %v targets undeclared state %v", s, r.trigger, r.target))
				}
			case ruleDynamic:
				if r.resolver == nil {
					errs = append(errs, fmt.Sprintf("state %v trigger %v has nil dynamic resolver", s, r.trigger))
				}
			case ruleInternal:
				if r.action == nil {
					errs = append(errs, fmt.Sprintf("state %v internal trigger %v has nil action", s, r.trigger))
				}
				if r.transAction != nil {
					errs = append(errs, fmt.Sprintf("state %v internal trigger %v does not support WithAction", s, r.trigger))
				}
			case ruleIgnore:
				if ignoreSeen[r.trigger] {
					errs = append(errs, fmt.Sprintf("state %v duplicate Ignore for trigger %v", s, r.trigger))
				}
				ignoreSeen[r.trigger] = true
			}

			for _, g := range r.guards {
				if g.fn == nil {
					errs = append(errs, fmt.Sprintf("state %v trigger %v has nil guard %q", s, r.trigger, g.name))
				}
			}
			for _, p := range r.permissions {
				if p == "" {
					errs = append(errs, fmt.Sprintf("state %v trigger %v has empty permission code", s, r.trigger))
				}
			}

			if unguardedSeen[r.trigger] {
				errs = append(errs, fmt.Sprintf("state %v has transition declared after unguarded transition for trigger %v", s, r.trigger))
			} else if !r.hasConditions() {
				unguardedSeen[r.trigger] = true
			}

			cp := *r
			cp.guards = append([]guardSpec[E](nil), r.guards...)
			cp.permissions = append([]string(nil), r.permissions...)
			rulesCopy = append(rulesCopy, &cp)
		}

		// Ignore cannot coexist with another transition for the same trigger on the same state.
		for trig := range ignoreSeen {
			count := 0
			for _, r := range spec.rules {
				if r.trigger == trig {
					count++
				}
			}
			if count > 1 {
				errs = append(errs, fmt.Sprintf("state %v mixes Ignore with other transitions for trigger %v", s, trig))
			}
		}

		clonedStates[s] = &stateSpec[E, S, T]{
			state:   s,
			rules:   rulesCopy,
			onEntry: append([]func(context.Context, Transition[E, S, T]) error(nil), spec.onEntry...),
			onExit:  append([]func(context.Context, Transition[E, S, T]) error(nil), spec.onExit...),
		}
	}

	def := &Definition[E, S, T]{
		name:        b.name,
		initial:     b.initial,
		getState:    b.getState,
		setState:    b.setState,
		getEntityID: b.getEntityID,
		getTenantID: b.getTenantID,
		states:      clonedStates,
		stateOrder:  append([]S(nil), b.stateOrder...),
	}

	if b.rejectUnreachable && b.hasInitial {
		if _, ok := clonedStates[b.initial]; ok {
			if unreachable := def.UnreachableStates(); len(unreachable) > 0 {
				errs = append(errs, fmt.Sprintf("unreachable states: %v", unreachable))
			}
		}
	}

	if len(errs) > 0 {
		return nil, fmt.Errorf("%w: %s", ErrInvalidGraph, strings.Join(errs, "; "))
	}
	return def, nil
}

// Name returns the state machine name.
func (d *Definition[E, S, T]) Name() string { return d.name }

// InitialState returns the declared initial state.
func (d *Definition[E, S, T]) InitialState() S { return d.initial }

// States returns all declared states in declaration order.
func (d *Definition[E, S, T]) States() []S { return append([]S(nil), d.stateOrder...) }

// UnreachableStates returns states that cannot be reached from InitialState
// through statically declared Permit edges.
func (d *Definition[E, S, T]) UnreachableStates() []S {
	visited := make(map[S]bool, len(d.states))
	queue := []S{d.initial}
	visited[d.initial] = true
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		spec, ok := d.states[cur]
		if !ok {
			continue
		}
		for _, r := range spec.rules {
			if r.kind == ruleStatic && !visited[r.target] {
				visited[r.target] = true
				queue = append(queue, r.target)
			}
		}
	}
	var unreachable []S
	for _, s := range d.stateOrder {
		if !visited[s] {
			unreachable = append(unreachable, s)
		}
	}
	return unreachable
}

// Mermaid renders the state graph as a Mermaid stateDiagram-v2 diagram.
func (d *Definition[E, S, T]) Mermaid() string {
	var sb strings.Builder
	sb.WriteString("stateDiagram-v2\n")
	fmt.Fprintf(&sb, "    [*] --> %v\n", d.initial)
	for _, s := range d.stateOrder {
		spec := d.states[s]
		for _, r := range spec.rules {
			label := fmt.Sprintf("%v", r.trigger)
			if r.description != "" {
				label = fmt.Sprintf("%s (%s)", label, r.description)
			}
			switch r.kind {
			case ruleStatic:
				fmt.Fprintf(&sb, "    %v --> %v : %s\n", s, r.target, label)
			case ruleDynamic:
				fmt.Fprintf(&sb, "    %v --> [*] : %s [dynamic]\n", s, label)
			case ruleInternal:
				fmt.Fprintf(&sb, "    %v --> %v : %s [internal]\n", s, s, label)
			case ruleIgnore:
				fmt.Fprintf(&sb, "    %v --> %v : %s [ignore]\n", s, s, label)
			}
		}
	}
	return sb.String()
}

// Runner executes transitions against a sealed Definition with UOW, scope,
// policy, and local-event enforcement.
type Runner[E any, S comparable, T comparable] struct {
	def          *Definition[E, S, T]
	entityType   string
	authorizer   policy.Authorizer
	localBus     local.LocalEventBus
	projectEvent func(Transition[E, S, T]) (any, error)
	onTransition []func(context.Context, Transition[E, S, T]) error
	clock        clock.Clock
}

func (r *Runner[E, S, T]) now() time.Time { return clock.Effective(r.clock).Now().UTC() }

// RunnerOption configures Runner.
type RunnerOption[E any, S comparable, T comparable] func(*Runner[E, S, T])

// WithEntityType sets the logical entity type recorded on transitions and history.
func WithEntityType[E any, S comparable, T comparable](entityType string) RunnerOption[E, S, T] {
	return func(r *Runner[E, S, T]) { r.entityType = strings.TrimSpace(entityType) }
}

// WithAuthorizer wires a security/policy.Authorizer for RequirePermission rules.
func WithAuthorizer[E any, S comparable, T comparable](a policy.Authorizer) RunnerOption[E, S, T] {
	return func(r *Runner[E, S, T]) { r.authorizer = a }
}

// WithLocalBus wires an events/local.LocalEventBus to enqueue StateChangedEvent.
func WithLocalBus[E any, S comparable, T comparable](bus local.LocalEventBus) RunnerOption[E, S, T] {
	return func(r *Runner[E, S, T]) { r.localBus = bus }
}

// WithEventProjection freezes the transition as a domain value before enqueue.
// Register StateChangedEvent[V,S,T] for the corresponding history handler.
func WithEventProjection[E any, S, T comparable, V domain.Value](project func(Transition[E, S, T]) (V, error)) RunnerOption[E, S, T] {
	return func(r *Runner[E, S, T]) {
		r.projectEvent = func(tr Transition[E, S, T]) (any, error) {
			if project == nil {
				return nil, ErrBoundary
			}
			v, err := project(tr)
			if err != nil {
				return nil, err
			}
			if err := domain.Check(v); err != nil {
				return nil, err
			}
			return StateChangedEvent[V, S, T]{Transition: Transition[V, S, T]{
				Machine: tr.Machine, EntityType: tr.EntityType, EntityID: tr.EntityID, Entity: v,
				From: tr.From, To: tr.To, Trigger: tr.Trigger, Actor: tr.Actor, Scope: tr.Scope,
				Reason: tr.Reason, At: tr.At, Changed: tr.Changed, Internal: tr.Internal, Ignored: tr.Ignored,
			}}, nil
		}
	}
}

// WithOnTransition registers a hook invoked after state change and OnEntry hooks (for example, persisting transition history).
func WithOnTransition[E any, S comparable, T comparable](fn func(context.Context, Transition[E, S, T]) error) RunnerOption[E, S, T] {
	return func(r *Runner[E, S, T]) {
		if fn != nil {
			r.onTransition = append(r.onTransition, fn)
		}
	}
}

// WithClock overrides the UTC clock used to stamp transitions.
func WithClock[E any, S comparable, T comparable](c clock.Clock) RunnerOption[E, S, T] {
	return func(r *Runner[E, S, T]) {
		if c != nil {
			r.clock = c
		}
	}
}

// NewRunner creates a Runner bound to def.
func NewRunner[E any, S comparable, T comparable](def *Definition[E, S, T], opts ...RunnerOption[E, S, T]) (*Runner[E, S, T], error) {
	if def == nil {
		return nil, fmt.Errorf("%w: nil definition", ErrInvalidGraph)
	}
	r := &Runner[E, S, T]{
		def:        def,
		entityType: def.name,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(r)
		}
	}
	r.clock = clock.Effective(r.clock)
	return r, nil
}

type fireConfig struct {
	reason string
}

// FireOption customizes a single Fire call.
type FireOption func(*fireConfig)

// WithReason records a human/audit reason on the transition and history entry.
func WithReason(reason string) FireOption {
	return func(c *fireConfig) { c.reason = strings.TrimSpace(reason) }
}

func (r *Runner[E, S, T]) entityTenant(entity E) string {
	if r.def.getTenantID != nil {
		return strings.TrimSpace(r.def.getTenantID(entity))
	}
	if t, ok := any(entity).(interface{ GetTenantID() string }); ok {
		return strings.TrimSpace(t.GetTenantID())
	}
	if t, ok := any(entity).(interface{ TenantID() string }); ok {
		return strings.TrimSpace(t.TenantID())
	}
	return ""
}

func (r *Runner[E, S, T]) entityID(entity E) string {
	if r.def.getEntityID != nil {
		return strings.TrimSpace(r.def.getEntityID(entity))
	}
	if id, ok := any(entity).(interface{ GetID() string }); ok {
		return strings.TrimSpace(id.GetID())
	}
	if id, ok := any(entity).(interface{ EntityID() string }); ok {
		return strings.TrimSpace(id.EntityID())
	}
	return ""
}

func (r *Runner[E, S, T]) checkTenant(ctx context.Context, entity E) (scope.ScopeBinding, error) {
	binding, hasScope := scope.Current(ctx)
	entTenant := r.entityTenant(entity)
	if r.def.getTenantID != nil {
		if entTenant == "" {
			return scope.ScopeBinding{}, fmt.Errorf("%w: entity tenant is empty", ErrTenantMismatch)
		}
		if !hasScope || binding.Ref.TenantID != entTenant {
			return scope.ScopeBinding{}, fmt.Errorf("%w: entity tenant %q does not match active scope", ErrTenantMismatch, entTenant)
		}
	} else if entTenant != "" {
		if !hasScope || binding.Ref.TenantID != entTenant {
			return scope.ScopeBinding{}, fmt.Errorf("%w: entity tenant %q does not match active scope", ErrTenantMismatch, entTenant)
		}
	}
	return binding, nil
}

func (r *Runner[E, S, T]) checkRule(ctx context.Context, entity E, rule *transitionRule[E, S, T]) ([]GuardFailure, error) {
	var unmet []GuardFailure
	for _, perm := range rule.permissions {
		if err := policy.Require(ctx, r.authorizer, perm, nil); err != nil {
			if !errors.Is(err, scope.ErrDenied) {
				return nil, err
			}
			unmet = append(unmet, GuardFailure{
				Guard:  "permission:" + perm,
				Code:   "PERMISSION_DENIED",
				Reason: "permission denied",
			})
		}
	}
	for _, g := range rule.guards {
		res, err := g.fn(ctx, entity)
		if err != nil {
			return nil, err
		}
		if !res.OK {
			code := strings.TrimSpace(res.Code)
			if code == "" {
				code = "GUARD_FAILED"
			}
			name := g.name
			if name == "" {
				name = "guard"
			}
			unmet = append(unmet, GuardFailure{
				Guard:  name,
				Code:   code,
				Reason: res.Reason,
			})
		}
	}
	return unmet, nil
}

// Fire executes trigger on entity within an active writable transactional UOW.
// The caller retains responsibility for persisting entity changes (no implicit SaveChanges).
func (r *Runner[E, S, T]) Fire(ctx context.Context, entity E, trigger T, opts ...FireOption) (Transition[E, S, T], error) {
	if ctx == nil {
		return Transition[E, S, T]{}, fmt.Errorf("%w: nil context", ErrBoundary)
	}
	if err := uow.Check(ctx, true); err != nil {
		return Transition[E, S, T]{}, fmt.Errorf("%w: %v", ErrBoundary, err)
	}
	activeUOW, ok := uow.Current(ctx)
	if !ok || !activeUOW.Options().Transactional {
		return Transition[E, S, T]{}, fmt.Errorf("%w: transactional writable unit of work required", ErrBoundary)
	}
	binding, err := r.checkTenant(ctx, entity)
	if err != nil {
		return Transition[E, S, T]{}, err
	}

	var cfg fireConfig
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}

	from := r.def.getState(entity)
	spec, ok := r.def.states[from]
	if !ok {
		return Transition[E, S, T]{}, &TransitionError[S, T]{
			Machine:   r.def.name,
			FromState: from,
			Trigger:   trigger,
		}
	}

	var matched *transitionRule[E, S, T]
	var allUnmet []GuardFailure
	foundAny := false

	for _, rule := range spec.rules {
		if rule.trigger != trigger {
			continue
		}
		foundAny = true
		if rule.kind == ruleIgnore {
			return Transition[E, S, T]{
				Machine:    r.def.name,
				EntityType: r.entityType,
				EntityID:   r.entityID(entity),
				Entity:     entity,
				From:       from,
				To:         from,
				Trigger:    trigger,
				Actor:      binding.Principal,
				Scope:      binding.Ref,
				Reason:     cfg.reason,
				At:         r.now().UTC(),
				Changed:    false,
				Ignored:    true,
			}, nil
		}
		unmet, err := r.checkRule(ctx, entity, rule)
		if err != nil {
			return Transition[E, S, T]{}, err
		}
		if len(unmet) == 0 {
			matched = rule
			break
		}
		allUnmet = append(allUnmet, unmet...)
	}

	if !foundAny || matched == nil {
		return Transition[E, S, T]{}, &TransitionError[S, T]{
			Machine:     r.def.name,
			FromState:   from,
			Trigger:     trigger,
			UnmetGuards: allUnmet,
		}
	}

	now := r.now().UTC()
	if matched.kind == ruleInternal {
		if err := matched.action(ctx, entity); err != nil {
			return Transition[E, S, T]{}, uow.Fail(ctx, err)
		}
		return Transition[E, S, T]{
			Machine:    r.def.name,
			EntityType: r.entityType,
			EntityID:   r.entityID(entity),
			Entity:     entity,
			From:       from,
			To:         from,
			Trigger:    trigger,
			Actor:      binding.Principal,
			Scope:      binding.Ref,
			Reason:     cfg.reason,
			At:         now,
			Changed:    false,
			Internal:   true,
		}, nil
	}

	target := matched.target
	if matched.kind == ruleDynamic {
		resolved, err := matched.resolver(ctx, entity)
		if err != nil {
			return Transition[E, S, T]{}, err
		}
		if _, declared := r.def.states[resolved]; !declared {
			return Transition[E, S, T]{}, fmt.Errorf("%w: dynamic target %v is not declared", ErrInvalidTarget, resolved)
		}
		target = resolved
	}

	tr := Transition[E, S, T]{
		Machine:    r.def.name,
		EntityType: r.entityType,
		EntityID:   r.entityID(entity),
		Entity:     entity,
		From:       from,
		To:         target,
		Trigger:    trigger,
		Actor:      binding.Principal,
		Scope:      binding.Ref,
		Reason:     cfg.reason,
		At:         now,
		Changed:    true,
	}

	for _, exitFn := range spec.onExit {
		if err := exitFn(ctx, tr); err != nil {
			return Transition[E, S, T]{}, uow.Fail(ctx, err)
		}
	}

	r.def.setState(entity, target)
	revert := func(err error) (Transition[E, S, T], error) {
		r.def.setState(entity, from)
		return Transition[E, S, T]{}, uow.Fail(ctx, err)
	}

	if matched.transAction != nil {
		if err := matched.transAction(ctx, tr); err != nil {
			return revert(err)
		}
	}

	targetSpec := r.def.states[target]
	for _, entryFn := range targetSpec.onEntry {
		if err := entryFn(ctx, tr); err != nil {
			return revert(err)
		}
	}

	for _, hook := range r.onTransition {
		if err := hook(ctx, tr); err != nil {
			return revert(err)
		}
	}

	if r.localBus != nil {
		var event any = StateChangedEvent[E, S, T]{Transition: tr}
		if r.projectEvent != nil {
			value, err := r.projectEvent(tr)
			if err != nil {
				return revert(err)
			}
			event = value
		}
		if err := r.localBus.Enqueue(ctx, event); err != nil {
			return revert(err)
		}
	}

	return tr, nil
}

// CanFire inspects without mutating state whether trigger is currently permitted
// on entity, returning any unmet guard/permission failures.
func (r *Runner[E, S, T]) CanFire(ctx context.Context, entity E, trigger T) (bool, []GuardFailure, error) {
	if ctx == nil {
		return false, nil, fmt.Errorf("%w: nil context", ErrBoundary)
	}
	if _, err := r.checkTenant(ctx, entity); err != nil {
		return false, nil, err
	}
	from := r.def.getState(entity)
	spec, ok := r.def.states[from]
	if !ok {
		return false, nil, nil
	}
	var allUnmet []GuardFailure
	found := false
	for _, rule := range spec.rules {
		if rule.trigger != trigger {
			continue
		}
		found = true
		if rule.kind == ruleIgnore {
			return true, nil, nil
		}
		unmet, err := r.checkRule(ctx, entity, rule)
		if err != nil {
			return false, nil, err
		}
		if len(unmet) == 0 {
			return true, nil, nil
		}
		allUnmet = append(allUnmet, unmet...)
	}
	if !found {
		return false, nil, nil
	}
	return false, allUnmet, nil
}

// PermittedTriggers returns all triggers currently executable for entity after
// evaluating permissions and guards (read-only; does not require a writable UOW).
func (r *Runner[E, S, T]) PermittedTriggers(ctx context.Context, entity E) ([]TriggerInfo[S, T], error) {
	if ctx == nil {
		return nil, fmt.Errorf("%w: nil context", ErrBoundary)
	}
	if _, err := r.checkTenant(ctx, entity); err != nil {
		return nil, err
	}
	from := r.def.getState(entity)
	spec, ok := r.def.states[from]
	if !ok {
		return nil, nil
	}
	seen := make(map[T]bool)
	var out []TriggerInfo[S, T]
	for _, rule := range spec.rules {
		if seen[rule.trigger] {
			continue
		}
		if rule.kind == ruleIgnore {
			seen[rule.trigger] = true
			out = append(out, TriggerInfo[S, T]{
				Trigger:     rule.trigger,
				IsIgnored:   true,
				Description: rule.description,
			})
			continue
		}
		unmet, err := r.checkRule(ctx, entity, rule)
		if err != nil {
			return nil, err
		}
		if len(unmet) == 0 {
			seen[rule.trigger] = true
			info := TriggerInfo[S, T]{
				Trigger:     rule.trigger,
				IsDynamic:   rule.kind == ruleDynamic,
				IsInternal:  rule.kind == ruleInternal,
				Description: rule.description,
			}
			if rule.kind == ruleStatic {
				info.Target = rule.target
				info.HasTarget = true
			}
			out = append(out, info)
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		return fmt.Sprintf("%v", out[i].Trigger) < fmt.Sprintf("%v", out[j].Trigger)
	})
	return out, nil
}
