// Package workflow defines neutral long-running workflow contracts (Runtime,
// Store, Definition) plus a lightweight, pure-Go DB-backed execution engine
// supporting durable steps, conditional branching, WaitForEvent, WaitUntil,
// reverse Compensate chains, StepBack checkpoints, distributed locking,
// optimistic concurrency, tenant isolation, and suspended-tenant deferral.
package workflow

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/platform/lock"
	"github.com/pangolin-framework/pangolin/security/scope"
)

const StateFormatV1 = "pangolin/v1"

// Status represents a workflow instance's lifecycle state.
type Status string

const (
	StatusRunning     Status = "running"
	StatusWaiting     Status = "waiting"
	StatusSuspended   Status = "suspended"
	StatusCompleted   Status = "completed"
	StatusFailed      Status = "failed"
	StatusTerminated  Status = "terminated"
	StatusCompensated Status = "compensated"
)

var (
	ErrInvalid         = wfErr{code: "WORKFLOW_INVALID", status: http.StatusBadRequest}
	ErrNotFound        = wfErr{code: "WORKFLOW_NOT_FOUND", status: http.StatusNotFound}
	ErrConflict        = wfErr{code: "WORKFLOW_CONFLICT", status: http.StatusConflict}
	ErrStateTransition = wfErr{code: "WORKFLOW_INVALID_STATE", status: http.StatusConflict}
	ErrNoCheckpoint    = wfErr{code: "WORKFLOW_NO_CHECKPOINT", status: http.StatusConflict}
)

type wfErr struct {
	code   string
	status int
}

func (e wfErr) Error() string   { return e.code }
func (e wfErr) Code() string    { return e.code }
func (e wfErr) HTTPStatus() int { return e.status }

// Instance is a persisted workflow execution record. StateJSON is opaque to
// external adapters (such as a future Temporal bridge) and tagged by StateFormat.
type Instance struct {
	ID            string     `json:"id"`
	TenantID      string     `json:"tenant_id"`
	ScopeKind     string     `json:"scope_kind"`
	ScopeID       string     `json:"scope_id"`
	WorkflowName      string     `json:"workflow_name"`
	DefinitionVersion int64      `json:"definition_version,omitempty"`
	Status            Status     `json:"status"`
	CurrentStep   string     `json:"current_step"`
	StateJSON     string     `json:"state_json"`
	StateFormat   string     `json:"state_format"`
	Version       int64      `json:"version"`
	WaitEventName string     `json:"wait_event_name,omitempty"`
	WaitEventKey  string     `json:"wait_event_key,omitempty"`
	NextWakeAt    *time.Time `json:"next_wake_at,omitempty"`
	RetryCount    int        `json:"retry_count"`
	CreatedAt     time.Time  `json:"created_at"`
	UpdatedAt     time.Time  `json:"updated_at"`
	CompletedAt   *time.Time `json:"completed_at,omitempty"`
}

// EventRecord is a durable external event published for waiting workflow instances.
type EventRecord struct {
	ID          string     `json:"id"`
	TenantID    string     `json:"tenant_id"`
	EventName   string     `json:"event_name"`
	EventKey    string     `json:"event_key"`
	PayloadJSON string     `json:"payload_json"`
	PublishedAt time.Time  `json:"published_at"`
	ConsumedAt  *time.Time `json:"consumed_at,omitempty"`
}

// Subscription tracks an active instance waiting on (tenant_id, event_name, event_key).
type Subscription struct {
	ID         string    `json:"id"`
	TenantID   string    `json:"tenant_id"`
	InstanceID string    `json:"instance_id"`
	EventName  string    `json:"event_name"`
	EventKey   string    `json:"event_key"`
	CreatedAt  time.Time `json:"created_at"`
}

// ErrorRecord stores a durable step failure independently of rolled-back step UOWs.
type ErrorRecord struct {
	ID         string    `json:"id"`
	TenantID   string    `json:"tenant_id"`
	InstanceID string    `json:"instance_id"`
	StepName   string    `json:"step_name"`
	Message    string    `json:"message"`
	Attempt    int       `json:"attempt"`
	OccurredAt time.Time `json:"occurred_at"`
}

// ListFilter filters workflow instances within the active tenant.
type ListFilter struct {
	WorkflowName string
	Status       Status
	Limit        int
	Offset       int
}

// Runtime is the neutral workflow orchestration contract (implemented by the
// built-in DB Engine and implementable by external bridges such as Temporal).
type Runtime interface {
	Start(ctx context.Context, workflowName string, initialData any) (Instance, error)
	PublishEvent(ctx context.Context, eventName, eventKey string, payload any) (int, error)
	Suspend(ctx context.Context, instanceID string) error
	Resume(ctx context.Context, instanceID string) error
	Terminate(ctx context.Context, instanceID, reason string) error
	StepBack(ctx context.Context, instanceID string) (Instance, error)
	Get(ctx context.Context, instanceID string) (Instance, error)
	List(ctx context.Context, filter ListFilter) ([]Instance, error)
}

// Store is the persistence contract implemented by modules/workflow/database.
type Store interface {
	InsertInstance(ctx context.Context, inst Instance) error
	GetInstance(ctx context.Context, tenantID, instanceID string) (Instance, bool, error)
	UpdateInstance(ctx context.Context, inst Instance, expectedVersion int64) error
	ListInstances(ctx context.Context, tenantID string, filter ListFilter) ([]Instance, error)
	ListDueInstances(ctx context.Context, now time.Time, limit int) ([]Instance, error)

	InsertEvent(ctx context.Context, ev EventRecord) error
	ConsumeUnconsumedEvent(ctx context.Context, tenantID, eventName, eventKey string, consumedAt time.Time) (EventRecord, bool, error)

	UpsertSubscription(ctx context.Context, sub Subscription) error
	FindSubscriptions(ctx context.Context, tenantID, eventName, eventKey string) ([]Subscription, error)
	DeleteSubscriptionsForInstance(ctx context.Context, tenantID, instanceID string) error

	InsertError(ctx context.Context, rec ErrorRecord) error
	ListErrors(ctx context.Context, tenantID, instanceID string) ([]ErrorRecord, error)
}

// OutboxPublisher is an optional publisher wired into StepContext (satisfied by events/outbox.Publisher).
type OutboxPublisher interface {
	Publish(ctx context.Context, event any) error
}

// TenantActiveChecker reports whether tenantID is currently active. Suspended
// tenants defer workflow advancement instead of running business steps.
type TenantActiveChecker func(ctx context.Context, tenantID string) (bool, error)

// ScopeBinder re-establishes a trusted scope context for background worker execution.
type ScopeBinder func(ctx context.Context, ref scope.ScopeRef) (context.Context, error)

type checkpoint struct {
	Step string          `json:"step"`
	Data json.RawMessage `json:"data"`
}

type engineState struct {
	Data              json.RawMessage `json:"data"`
	EventPayload      json.RawMessage `json:"event_payload,omitempty"`
	CompletedSteps    []string        `json:"completed_steps,omitempty"`
	CompensatedSteps  []string        `json:"compensated_steps,omitempty"`
	Checkpoints       []checkpoint    `json:"checkpoints,omitempty"`
	WaitingTimerStep  string          `json:"waiting_timer_step,omitempty"`
	WaitingEventStep  string          `json:"waiting_event_step,omitempty"`
	SuspendedFrom     Status          `json:"suspended_from,omitempty"`
	EventReceivedStep string          `json:"event_received_step,omitempty"`
	TimerFireAt       *time.Time      `json:"timer_fire_at,omitempty"`
}

func cloneEngineState(es engineState) engineState {
	out := es
	if es.Data != nil {
		out.Data = append(json.RawMessage(nil), es.Data...)
	}
	if es.EventPayload != nil {
		out.EventPayload = append(json.RawMessage(nil), es.EventPayload...)
	}
	if es.CompletedSteps != nil {
		out.CompletedSteps = append([]string(nil), es.CompletedSteps...)
	}
	if es.CompensatedSteps != nil {
		out.CompensatedSteps = append([]string(nil), es.CompensatedSteps...)
	}
	if es.Checkpoints != nil {
		out.Checkpoints = make([]checkpoint, len(es.Checkpoints))
		for i, cp := range es.Checkpoints {
			out.Checkpoints[i] = checkpoint{
				Step: cp.Step,
				Data: append(json.RawMessage(nil), cp.Data...),
			}
		}
	}
	if es.TimerFireAt != nil {
		t := *es.TimerFireAt
		out.TimerFireAt = &t
	}
	return out
}

func cloneInstance(inst Instance) Instance {
	out := inst
	if inst.NextWakeAt != nil {
		t := *inst.NextWakeAt
		out.NextWakeAt = &t
	}
	if inst.CompletedAt != nil {
		t := *inst.CompletedAt
		out.CompletedAt = &t
	}
	return out
}

func eventLockKey(tenantID, scopeKind, scopeID, eventName, eventKey string) string {
	return fmt.Sprintf("wf:ev:%s:%s:%s:%s:%s", tenantID, scopeKind, scopeID, eventName, eventKey)
}

func matchesOwner(inst Instance, ref scope.ScopeRef) bool {
	return inst.TenantID == ref.TenantID && inst.ScopeKind == ref.Kind && inst.ScopeID == ref.ID
}

const maxRetryBackoff = time.Hour

func calcRetryBackoff(base time.Duration, attempt int) time.Duration {
	if base <= 0 {
		return 0
	}
	if base >= maxRetryBackoff {
		return maxRetryBackoff
	}
	backoff := base
	for i := 1; i < attempt; i++ {
		if backoff >= maxRetryBackoff/2 {
			return maxRetryBackoff
		}
		backoff *= 2
	}
	if backoff > maxRetryBackoff {
		return maxRetryBackoff
	}
	return backoff
}

// StepContext exposes workflow instance data, incoming event payload, and
// transactional Outbox publishing to step functions.
type StepContext struct {
	InstanceID   string
	TenantID     string
	Scope        scope.ScopeRef
	StepName     string
	Data         json.RawMessage
	EventPayload json.RawMessage
	outbox       OutboxPublisher
}

// DecodeData unmarshals workflow data into dest.
func (sc *StepContext) DecodeData(dest any) error {
	if len(sc.Data) == 0 {
		return nil
	}
	return json.Unmarshal(sc.Data, dest)
}

// SetData marshals v as the updated workflow data.
func (sc *StepContext) SetData(v any) error {
	raw, err := json.Marshal(v)
	if err != nil {
		return err
	}
	sc.Data = raw
	return nil
}

// Publish stages an integration event via the wired OutboxPublisher inside the step's UOW.
func (sc *StepContext) Publish(ctx context.Context, event any) error {
	if sc.outbox == nil {
		return fmt.Errorf("%w: outbox publisher not configured", ErrInvalid)
	}
	return sc.outbox.Publish(ctx, event)
}

type stepKind uint8

const (
	kindTask stepKind = iota + 1
	kindBranch
	kindWaitEvent
	kindWaitUntil
)

type stepDef struct {
	name       string
	kind       stepKind
	taskFn     func(context.Context, *StepContext) error
	branchFn   func(context.Context, *StepContext) (string, error)
	eventName     string
	eventKeyFn    func(*StepContext) string
	timeoutFn     func(*StepContext) time.Duration
	onTimeoutStep string
	delayFn       func(*StepContext) time.Duration
	nextStep      string
	compensate    func(context.Context, *StepContext) error
}

// Definition is a code-declared workflow graph.
type Definition struct {
	Name      string
	Version   int64
	firstStep string
	steps     map[string]*stepDef
	order     []string
}

// NewDefinition starts declaring a workflow named name.
func NewDefinition(name string) *Definition {
	return &Definition{
		Name:  strings.TrimSpace(name),
		steps: make(map[string]*stepDef),
	}
}

func (d *Definition) appendStep(s *stepDef) *Definition {
	if d.firstStep == "" {
		d.firstStep = s.name
	}
	if len(d.order) > 0 {
		prev := d.steps[d.order[len(d.order)-1]]
		if prev != nil && prev.kind != kindBranch && prev.nextStep == "" {
			prev.nextStep = s.name
		}
	}
	d.steps[s.name] = s
	d.order = append(d.order, s.name)
	return d
}

// Step adds a durable business task step.
func (d *Definition) Step(name string, fn func(context.Context, *StepContext) error) *Definition {
	return d.appendStep(&stepDef{name: strings.TrimSpace(name), kind: kindTask, taskFn: fn})
}

// Branch adds a conditional routing step returning the next step name (or "" to complete).
func (d *Definition) Branch(name string, fn func(context.Context, *StepContext) (string, error)) *Definition {
	return d.appendStep(&stepDef{name: strings.TrimSpace(name), kind: kindBranch, branchFn: fn})
}

// WaitForEvent pauses the instance until PublishEvent matches (tenant_id, eventName, keyFn(sc)).
func (d *Definition) WaitForEvent(name, eventName string, keyFn func(*StepContext) string) *Definition {
	return d.appendStep(&stepDef{name: strings.TrimSpace(name), kind: kindWaitEvent, eventName: strings.TrimSpace(eventName), eventKeyFn: keyFn})
}

// WaitForEventWithTimeout races external event arrival against an SLA deadline.
// Whichever wins under the wf:inst -> wf:ev lock order and Version CAS clears
// the other side and transitions deterministically.
func (d *Definition) WaitForEventWithTimeout(name, eventName string, keyFn func(*StepContext) string, timeout time.Duration, onTimeoutStep string) *Definition {
	var tfn func(*StepContext) time.Duration
	if timeout > 0 {
		tfn = func(*StepContext) time.Duration { return timeout }
	}
	return d.appendStep(&stepDef{
		name:          strings.TrimSpace(name),
		kind:          kindWaitEvent,
		eventName:     strings.TrimSpace(eventName),
		eventKeyFn:    keyFn,
		timeoutFn:     tfn,
		onTimeoutStep: strings.TrimSpace(onTimeoutStep),
	})
}

// WaitUntil pauses the instance until delayFn(sc) has elapsed.
func (d *Definition) WaitUntil(name string, delayFn func(*StepContext) time.Duration) *Definition {
	return d.appendStep(&stepDef{name: strings.TrimSpace(name), kind: kindWaitUntil, delayFn: delayFn})
}

// Next overrides the successor of stepName (useful to terminate a branch or jump).
func (d *Definition) Next(stepName, nextStep string) *Definition {
	if s, ok := d.steps[strings.TrimSpace(stepName)]; ok {
		s.nextStep = strings.TrimSpace(nextStep)
	}
	return d
}

// Compensate attaches a compensation action for stepName executed in reverse order on failure.
func (d *Definition) Compensate(stepName string, fn func(context.Context, *StepContext) error) *Definition {
	if s, ok := d.steps[strings.TrimSpace(stepName)]; ok {
		s.compensate = fn
	}
	return d
}

// Validate checks that the workflow definition is well-formed.
func (d *Definition) Validate() error {
	if d == nil || d.Name == "" || len(d.order) == 0 {
		return fmt.Errorf("%w: workflow name and at least one step required", ErrInvalid)
	}
	seen := make(map[string]bool, len(d.order))
	for _, name := range d.order {
		if name == "" {
			return fmt.Errorf("%w: empty step name", ErrInvalid)
		}
		if seen[name] {
			return fmt.Errorf("%w: duplicate step name %q", ErrInvalid, name)
		}
		seen[name] = true
		s := d.steps[name]
		if s.nextStep != "" {
			if _, ok := d.steps[s.nextStep]; !ok {
				return fmt.Errorf("%w: step %q points to unknown step %q", ErrInvalid, s.name, s.nextStep)
			}
		}
		switch s.kind {
		case kindTask:
			if s.taskFn == nil {
				return fmt.Errorf("%w: step %q missing task func", ErrInvalid, s.name)
			}
		case kindBranch:
			if s.branchFn == nil {
				return fmt.Errorf("%w: branch %q missing decide func", ErrInvalid, s.name)
			}
		case kindWaitEvent:
			if s.eventName == "" || s.eventKeyFn == nil {
				return fmt.Errorf("%w: wait-event %q missing eventName or keyFn", ErrInvalid, s.name)
			}
		case kindWaitUntil:
			if s.delayFn == nil {
				return fmt.Errorf("%w: wait-until %q missing delayFn", ErrInvalid, s.name)
			}
		}
	}
	return nil
}

type defKey struct {
	name    string
	version int64
}

// Engine is the pure-Go DB-backed implementation of Runtime.
type Engine struct {
	store        Store
	uowMgr       uow.UnitOfWorkManager
	locker       lock.Locker
	outbox       OutboxPublisher
	tenantActive TenantActiveChecker
	scopeBinder  ScopeBinder
	clock        clock.Clock
	lockTTL      time.Duration
	maxRetries   int
	retryBackoff time.Duration
	deferDelay   time.Duration

	mu     sync.RWMutex
	defs   map[defKey]*Definition
	latest map[string]*Definition
}

func (e *Engine) now() time.Time { return clock.Effective(e.clock).Now().UTC() }

// EngineOption customizes Engine.
type EngineOption func(*Engine)

func WithUOWManager(m uow.UnitOfWorkManager) EngineOption {
	return func(e *Engine) { e.uowMgr = m }
}
func WithLocker(l lock.Locker) EngineOption {
	return func(e *Engine) {
		if l != nil {
			e.locker = l
		}
	}
}
func WithOutbox(pub OutboxPublisher) EngineOption {
	return func(e *Engine) { e.outbox = pub }
}
func WithTenantActiveChecker(fn TenantActiveChecker) EngineOption {
	return func(e *Engine) { e.tenantActive = fn }
}
func WithScopeBinder(fn ScopeBinder) EngineOption {
	return func(e *Engine) { e.scopeBinder = fn }
}
func WithClock(c clock.Clock) EngineOption {
	return func(e *Engine) {
		if c != nil {
			e.clock = c
		}
	}
}
func WithRetryPolicy(maxRetries int, backoff time.Duration) EngineOption {
	return func(e *Engine) {
		if maxRetries >= 0 {
			e.maxRetries = maxRetries
		}
		if backoff > 0 {
			e.retryBackoff = backoff
		}
	}
}

// NewEngine constructs a DB-backed workflow Engine.
func NewEngine(store Store, opts ...EngineOption) (*Engine, error) {
	if store == nil {
		return nil, ErrInvalid
	}
	e := &Engine{
		store:        store,
		locker:       lock.NewMemory(),
		lockTTL:      30 * time.Second,
		maxRetries:   3,
		retryBackoff: 5 * time.Second,
		deferDelay:   30 * time.Second,
		defs:         make(map[defKey]*Definition),
		latest:       make(map[string]*Definition),
	}
	for _, opt := range opts {
		if opt != nil {
			opt(e)
		}
	}
	e.clock = clock.Effective(e.clock)
	return e, nil
}

// Register validates and registers a workflow Definition.
func (e *Engine) Register(def *Definition) error {
	if err := def.Validate(); err != nil {
		return err
	}
	if def.Version < 0 {
		return fmt.Errorf("%w: workflow %q version must not be negative", ErrInvalid, def.Name)
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	k := defKey{name: def.Name, version: def.Version}
	if _, dup := e.defs[k]; dup {
		return fmt.Errorf("%w: duplicate workflow %q version %d", ErrConflict, def.Name, def.Version)
	}
	e.defs[k] = def
	if cur := e.latest[def.Name]; cur == nil || def.Version >= cur.Version {
		e.latest[def.Name] = def
	}
	return nil
}

func (e *Engine) getLatestDef(name string) (*Definition, error) {
	e.mu.RLock()
	d, ok := e.latest[name]
	e.mu.RUnlock()
	if !ok {
		return nil, fmt.Errorf("%w: workflow %q not registered", ErrNotFound, name)
	}
	return d, nil
}

func (e *Engine) getDefVersion(name string, version int64) (*Definition, error) {
	e.mu.RLock()
	d, ok := e.defs[defKey{name: name, version: version}]
	if !ok && version == 0 {
		d, ok = e.latest[name]
	}
	e.mu.RUnlock()
	if !ok {
		return nil, fmt.Errorf("%w: workflow %q version %d not registered", ErrNotFound, name, version)
	}
	return d, nil
}

func (e *Engine) withinTx(ctx context.Context, fn func(context.Context) error) error {
	if e.uowMgr == nil {
		return fn(ctx)
	}
	return e.uowMgr.Within(ctx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, fn)
}

func (e *Engine) withinReadOnly(ctx context.Context, fn func(context.Context) error) error {
	if e.uowMgr == nil {
		return fn(ctx)
	}
	return e.uowMgr.Within(ctx, uow.Options{Mode: uow.ReadOnly}, fn)
}

func (e *Engine) acquireEventLock(ctx context.Context, ref scope.ScopeRef, eventName, eventKey string) (lock.Lease, error) {
	key := eventLockKey(ref.TenantID, ref.Kind, ref.ID, eventName, eventKey)
	return lock.AcquireWait(ctx, e.locker, key, e.lockTTL,
		lock.WithRetryInterval(2*time.Millisecond),
		lock.WithMaxRetryInterval(50*time.Millisecond),
	)
}

// Start creates and persists a new workflow instance in StatusRunning.
func (e *Engine) Start(ctx context.Context, workflowName string, initialData any) (Instance, error) {
	if ctx == nil {
		return Instance{}, ErrInvalid
	}
	b, ok := scope.Current(ctx)
	if !ok {
		return Instance{}, scope.ErrDenied
	}
	def, err := e.getLatestDef(strings.TrimSpace(workflowName))
	if err != nil {
		return Instance{}, err
	}
	rawData := json.RawMessage(`{}`)
	if initialData != nil {
		m, err := json.Marshal(initialData)
		if err != nil {
			return Instance{}, fmt.Errorf("%w: %v", ErrInvalid, err)
		}
		rawData = m
	}
	stBytes, err := json.Marshal(engineState{Data: rawData})
	if err != nil {
		return Instance{}, err
	}
	now := e.now().UTC()
	inst := Instance{
		ID:                "wfi_" + rand.Text(),
		TenantID:          b.Ref.TenantID,
		ScopeKind:         b.Ref.Kind,
		ScopeID:           b.Ref.ID,
		WorkflowName:      def.Name,
		DefinitionVersion: def.Version,
		Status:            StatusRunning,
		CurrentStep:  def.firstStep,
		StateJSON:    string(stBytes),
		StateFormat:  StateFormatV1,
		Version:      1,
		NextWakeAt:   &now,
		CreatedAt:    now,
		UpdatedAt:    now,
	}
	if err := e.withinTx(ctx, func(txCtx context.Context) error {
		return e.store.InsertInstance(txCtx, inst)
	}); err != nil {
		return Instance{}, err
	}
	return inst, nil
}

// PublishEvent records an external event scoped to the active tenant and wakes
// any waiting workflow instances subscribed to (tenant_id, eventName, eventKey).
func (e *Engine) PublishEvent(ctx context.Context, eventName, eventKey string, payload any) (int, error) {
	if ctx == nil {
		return 0, ErrInvalid
	}
	eventName = strings.TrimSpace(eventName)
	eventKey = strings.TrimSpace(eventKey)
	if eventName == "" || eventKey == "" {
		return 0, ErrInvalid
	}
	b, ok := scope.Current(ctx)
	if !ok {
		return 0, scope.ErrDenied
	}
	rawPayload := json.RawMessage(`{}`)
	if payload != nil {
		m, err := json.Marshal(payload)
		if err != nil {
			return 0, fmt.Errorf("%w: %v", ErrInvalid, err)
		}
		rawPayload = m
	}
	evLease, err := e.acquireEventLock(ctx, b.Ref, eventName, eventKey)
	if err != nil {
		return 0, err
	}
	defer func() { _ = evLease.Release(context.WithoutCancel(ctx)) }()

	now := e.now().UTC()
	woken := 0
	if err := e.withinTx(ctx, func(txCtx context.Context) error {
		woken = 0
		ev := EventRecord{
			ID:          "wfe_" + rand.Text(),
			TenantID:    b.Ref.TenantID,
			EventName:   eventName,
			EventKey:    eventKey,
			PayloadJSON: string(rawPayload),
			PublishedAt: now,
		}
		subs, err := e.store.FindSubscriptions(txCtx, b.Ref.TenantID, ev.EventName, ev.EventKey)
		if err != nil {
			return err
		}
		for _, sub := range subs {
			inst, found, err := e.store.GetInstance(txCtx, b.Ref.TenantID, sub.InstanceID)
			if err != nil {
				return err
			}
			if !found || !matchesOwner(inst, b.Ref) || inst.Status != StatusWaiting {
				continue
			}
			if inst.WaitEventName != ev.EventName || inst.WaitEventKey != ev.EventKey {
				continue
			}
			var es engineState
			if err := json.Unmarshal([]byte(inst.StateJSON), &es); err != nil {
				return err
			}
			es.EventPayload = rawPayload
			es.EventReceivedStep = inst.CurrentStep
			es.TimerFireAt = nil
			stBytes, err := json.Marshal(es)
			if err != nil {
				return err
			}

			prevVer := inst.Version
			inst.StateJSON = string(stBytes)
			inst.Status = StatusRunning
			inst.WaitEventName = ""
			inst.WaitEventKey = ""
			inst.NextWakeAt = &now
			inst.UpdatedAt = now
			inst.Version++
			if err := e.store.UpdateInstance(txCtx, inst, prevVer); err != nil {
				return err
			}
			if err := e.store.DeleteSubscriptionsForInstance(txCtx, b.Ref.TenantID, inst.ID); err != nil {
				return err
			}
			woken++
		}
		if woken > 0 {
			ev.ConsumedAt = &now
		}
		return e.store.InsertEvent(txCtx, ev)
	}); err != nil {
		return 0, err
	}
	return woken, nil
}

// Suspend pauses a running or waiting instance.
func (e *Engine) Suspend(ctx context.Context, instanceID string) error {
	if ctx == nil {
		return ErrInvalid
	}
	id := strings.TrimSpace(instanceID)
	if id == "" {
		return ErrInvalid
	}
	b, ok := scope.Current(ctx)
	if !ok {
		return scope.ErrDenied
	}
	return e.withinTx(ctx, func(txCtx context.Context) error {
		inst, found, err := e.store.GetInstance(txCtx, b.Ref.TenantID, id)
		if err != nil {
			return err
		}
		if !found || !matchesOwner(inst, b.Ref) {
			return ErrNotFound
		}
		if inst.Status != StatusRunning && inst.Status != StatusWaiting {
			return ErrStateTransition
		}
		var es engineState
		if err := json.Unmarshal([]byte(inst.StateJSON), &es); err != nil {
			return err
		}
		es.SuspendedFrom = inst.Status
		if inst.Status == StatusWaiting && es.TimerFireAt == nil && inst.NextWakeAt != nil {
			t := *inst.NextWakeAt
			es.TimerFireAt = &t
		}
		stBytes, err := json.Marshal(es)
		if err != nil {
			return err
		}
		now := e.now().UTC()
		prevVer := inst.Version
		inst.Status = StatusSuspended
		inst.StateJSON = string(stBytes)
		inst.UpdatedAt = now
		inst.Version++
		return e.store.UpdateInstance(txCtx, inst, prevVer)
	})
}

// Resume resumes a suspended instance back to StatusRunning.
func (e *Engine) Resume(ctx context.Context, instanceID string) error {
	if ctx == nil {
		return ErrInvalid
	}
	id := strings.TrimSpace(instanceID)
	if id == "" {
		return ErrInvalid
	}
	b, ok := scope.Current(ctx)
	if !ok {
		return scope.ErrDenied
	}

	// Pre-check whether the suspended instance is waiting on an event so we can
	// serialize Resume with concurrent PublishEvent on the same (owner, event, key).
	var preInst Instance
	if err := e.withinReadOnly(ctx, func(roCtx context.Context) error {
		got, found, err := e.store.GetInstance(roCtx, b.Ref.TenantID, id)
		if err != nil {
			return err
		}
		if !found || !matchesOwner(got, b.Ref) {
			return ErrNotFound
		}
		preInst = got
		return nil
	}); err != nil {
		return err
	}
	if preInst.Status != StatusSuspended {
		return ErrStateTransition
	}
	if preInst.WaitEventName != "" && preInst.WaitEventKey != "" {
		evLease, err := e.acquireEventLock(ctx, b.Ref, preInst.WaitEventName, preInst.WaitEventKey)
		if err != nil {
			return err
		}
		defer func() { _ = evLease.Release(context.WithoutCancel(ctx)) }()
	}

	return e.withinTx(ctx, func(txCtx context.Context) error {
		inst, found, err := e.store.GetInstance(txCtx, b.Ref.TenantID, id)
		if err != nil {
			return err
		}
		if !found || !matchesOwner(inst, b.Ref) {
			return ErrNotFound
		}
		if inst.Status != StatusSuspended {
			return ErrStateTransition
		}
		var es engineState
		if err := json.Unmarshal([]byte(inst.StateJSON), &es); err != nil {
			return err
		}
		now := e.now().UTC()
		if es.SuspendedFrom == StatusWaiting && es.EventReceivedStep == "" &&
			es.WaitingEventStep != "" && inst.WaitEventName != "" && inst.WaitEventKey != "" {
			ev, foundEv, err := e.store.ConsumeUnconsumedEvent(txCtx, b.Ref.TenantID, inst.WaitEventName, inst.WaitEventKey, now)
			if err != nil {
				return err
			}
			if foundEv {
				es.EventPayload = json.RawMessage(ev.PayloadJSON)
				es.EventReceivedStep = es.WaitingEventStep
				es.TimerFireAt = nil
				inst.WaitEventName = ""
				inst.WaitEventKey = ""
				if err := e.store.DeleteSubscriptionsForInstance(txCtx, b.Ref.TenantID, inst.ID); err != nil {
					return err
				}
			}
		}
		if es.SuspendedFrom == StatusWaiting && es.EventReceivedStep == "" {
			inst.Status = StatusWaiting
			if es.TimerFireAt != nil {
				t := *es.TimerFireAt
				inst.NextWakeAt = &t
			} else {
				inst.NextWakeAt = nil
			}
		} else {
			inst.Status = StatusRunning
			inst.NextWakeAt = &now
		}
		es.SuspendedFrom = ""
		stBytes, err := json.Marshal(es)
		if err != nil {
			return err
		}
		prevVer := inst.Version
		inst.StateJSON = string(stBytes)
		inst.UpdatedAt = now
		inst.Version++
		return e.store.UpdateInstance(txCtx, inst, prevVer)
	})
}

// Terminate permanently terminates a non-terminal instance.
func (e *Engine) Terminate(ctx context.Context, instanceID, _ string) error {
	if ctx == nil {
		return ErrInvalid
	}
	id := strings.TrimSpace(instanceID)
	if id == "" {
		return ErrInvalid
	}
	b, ok := scope.Current(ctx)
	if !ok {
		return scope.ErrDenied
	}
	return e.withinTx(ctx, func(txCtx context.Context) error {
		inst, found, err := e.store.GetInstance(txCtx, b.Ref.TenantID, id)
		if err != nil {
			return err
		}
		if !found || !matchesOwner(inst, b.Ref) {
			return ErrNotFound
		}
		if inst.Status != StatusRunning && inst.Status != StatusWaiting && inst.Status != StatusSuspended {
			return ErrStateTransition
		}
		var es engineState
		if err := json.Unmarshal([]byte(inst.StateJSON), &es); err != nil {
			return err
		}
		es.SuspendedFrom = ""
		es.WaitingEventStep = ""
		es.WaitingTimerStep = ""
		es.EventReceivedStep = ""
		es.TimerFireAt = nil
		stBytes, err := json.Marshal(es)
		if err != nil {
			return err
		}
		now := e.now().UTC()
		prevVer := inst.Version
		inst.Status = StatusTerminated
		inst.StateJSON = string(stBytes)
		inst.WaitEventName = ""
		inst.WaitEventKey = ""
		inst.NextWakeAt = nil
		inst.CompletedAt = &now
		inst.UpdatedAt = now
		inst.Version++
		if err := e.store.DeleteSubscriptionsForInstance(txCtx, b.Ref.TenantID, inst.ID); err != nil {
			return err
		}
		return e.store.UpdateInstance(txCtx, inst, prevVer)
	})
}

// StepBack rewinds the workflow instance by one completed step using its
// persisted checkpoint snapshot and sets Status back to StatusRunning.
func (e *Engine) StepBack(ctx context.Context, instanceID string) (Instance, error) {
	if ctx == nil {
		return Instance{}, ErrInvalid
	}
	id := strings.TrimSpace(instanceID)
	if id == "" {
		return Instance{}, ErrInvalid
	}
	b, ok := scope.Current(ctx)
	if !ok {
		return Instance{}, scope.ErrDenied
	}
	var updated Instance
	err := e.withinTx(ctx, func(txCtx context.Context) error {
		inst, found, err := e.store.GetInstance(txCtx, b.Ref.TenantID, id)
		if err != nil {
			return err
		}
		if !found || !matchesOwner(inst, b.Ref) {
			return ErrNotFound
		}
		if inst.Status == StatusCompleted || inst.Status == StatusTerminated || inst.Status == StatusCompensated {
			return ErrStateTransition
		}
		var es engineState
		if err := json.Unmarshal([]byte(inst.StateJSON), &es); err != nil {
			return err
		}
		if len(es.Checkpoints) == 0 {
			return ErrNoCheckpoint
		}
		cp := es.Checkpoints[len(es.Checkpoints)-1]
		es.Checkpoints = es.Checkpoints[:len(es.Checkpoints)-1]
		if len(es.CompletedSteps) > 0 && es.CompletedSteps[len(es.CompletedSteps)-1] == cp.Step {
			es.CompletedSteps = es.CompletedSteps[:len(es.CompletedSteps)-1]
		}
		if len(es.CompensatedSteps) > 0 {
			filtered := es.CompensatedSteps[:0]
			for _, name := range es.CompensatedSteps {
				if name != cp.Step {
					filtered = append(filtered, name)
				}
			}
			es.CompensatedSteps = filtered
		}
		es.Data = cp.Data
		es.EventPayload = nil
		es.EventReceivedStep = ""
		es.WaitingTimerStep = ""
		es.WaitingEventStep = ""
		es.TimerFireAt = nil
		es.SuspendedFrom = ""
		stBytes, err := json.Marshal(es)
		if err != nil {
			return err
		}

		now := e.now().UTC()
		prevVer := inst.Version
		inst.CurrentStep = cp.Step
		inst.Status = StatusRunning
		inst.StateJSON = string(stBytes)
		inst.WaitEventName = ""
		inst.WaitEventKey = ""
		inst.NextWakeAt = &now
		inst.RetryCount = 0
		inst.CompletedAt = nil
		inst.UpdatedAt = now
		inst.Version++
		if err := e.store.UpdateInstance(txCtx, inst, prevVer); err != nil {
			return err
		}
		if err := e.store.DeleteSubscriptionsForInstance(txCtx, b.Ref.TenantID, inst.ID); err != nil {
			return err
		}
		updated = inst
		return nil
	})
	return updated, err
}

// Get retrieves one instance owned by the active tenant.
func (e *Engine) Get(ctx context.Context, instanceID string) (Instance, error) {
	if ctx == nil {
		return Instance{}, ErrInvalid
	}
	id := strings.TrimSpace(instanceID)
	if id == "" {
		return Instance{}, ErrInvalid
	}
	b, ok := scope.Current(ctx)
	if !ok {
		return Instance{}, scope.ErrDenied
	}
	var inst Instance
	err := e.withinReadOnly(ctx, func(roCtx context.Context) error {
		got, found, err := e.store.GetInstance(roCtx, b.Ref.TenantID, id)
		if err != nil {
			return err
		}
		if !found || !matchesOwner(got, b.Ref) {
			return ErrNotFound
		}
		inst = got
		return nil
	})
	if err != nil {
		return Instance{}, err
	}
	return inst, nil
}

// List returns workflow instances owned by the active tenant matching filter.
func (e *Engine) List(ctx context.Context, filter ListFilter) ([]Instance, error) {
	if ctx == nil {
		return nil, ErrInvalid
	}
	b, ok := scope.Current(ctx)
	if !ok {
		return nil, scope.ErrDenied
	}
	var out []Instance
	err := e.withinReadOnly(ctx, func(roCtx context.Context) error {
		list, err := e.store.ListInstances(roCtx, b.Ref.TenantID, filter)
		if err != nil {
			return err
		}
		filtered := make([]Instance, 0, len(list))
		for _, inst := range list {
			if matchesOwner(inst, b.Ref) {
				filtered = append(filtered, inst)
			}
		}
		out = filtered
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// StepOnce advances instanceID by exactly one step under a distributed lock and
// transactional UOW with optimistic version checking.
func (e *Engine) StepOnce(ctx context.Context, tenantID, instanceID string) (Instance, error) {
	if ctx == nil {
		return Instance{}, ErrInvalid
	}
	tenantID = strings.TrimSpace(tenantID)
	instanceID = strings.TrimSpace(instanceID)
	if tenantID == "" || instanceID == "" {
		return Instance{}, ErrInvalid
	}
	if b, hasScope := scope.Current(ctx); hasScope && b.Ref.TenantID != tenantID {
		return Instance{}, scope.ErrDenied
	}

	lease, err := e.locker.Acquire(ctx, "wf:inst:"+instanceID, e.lockTTL)
	if err != nil {
		return Instance{}, err
	}
	defer func() { _ = lease.Release(context.WithoutCancel(ctx)) }()

	var inst Instance
	var found bool
	if _, hasScope := scope.Current(ctx); hasScope {
		err = e.withinReadOnly(ctx, func(roCtx context.Context) error {
			var gErr error
			inst, found, gErr = e.store.GetInstance(roCtx, tenantID, instanceID)
			return gErr
		})
	} else {
		inst, found, err = e.store.GetInstance(ctx, tenantID, instanceID)
	}
	if err != nil {
		return Instance{}, err
	}
	if !found {
		return Instance{}, ErrNotFound
	}

	expectedRef := scope.ScopeRef{TenantID: inst.TenantID, Kind: inst.ScopeKind, ID: inst.ScopeID}
	workCtx := ctx
	if b, hasScope := scope.Current(workCtx); hasScope {
		if b.Ref != expectedRef {
			return Instance{}, scope.ErrDenied
		}
	} else {
		if e.scopeBinder == nil {
			return Instance{}, scope.ErrDenied
		}
		workCtx, err = e.scopeBinder(workCtx, expectedRef)
		if err != nil {
			return Instance{}, err
		}
		bound, ok := scope.Current(workCtx)
		if !ok || bound.Ref != expectedRef {
			return Instance{}, scope.ErrDenied
		}
	}

	if inst.Status != StatusRunning && inst.Status != StatusWaiting {
		return inst, nil
	}

	def, err := e.getDefVersion(inst.WorkflowName, inst.DefinitionVersion)
	if err != nil {
		return Instance{}, err
	}
	step, ok := def.steps[inst.CurrentStep]
	if !ok {
		return Instance{}, fmt.Errorf("%w: unknown step %q", ErrInvalid, inst.CurrentStep)
	}

	var es engineState
	if err := json.Unmarshal([]byte(inst.StateJSON), &es); err != nil {
		return Instance{}, err
	}

	now := e.now().UTC()

	// Check WaitUntil not-yet-due and WaitForEvent waiting guards BEFORE tenantActive
	// deferral so suspended tenants never overwrite timer deadlines or spin event waits.
	if step.kind == kindWaitUntil && es.WaitingTimerStep == step.name {
		fireAt := es.TimerFireAt
		if fireAt == nil && inst.Status == StatusWaiting && inst.NextWakeAt != nil {
			t := *inst.NextWakeAt
			fireAt = &t
		}
		if fireAt != nil && now.Before(*fireAt) {
			if inst.Status == StatusWaiting && inst.NextWakeAt != nil && inst.NextWakeAt.Equal(*fireAt) {
				return inst, nil
			}
			var repaired Instance
			if err := e.withinTx(workCtx, func(txCtx context.Context) error {
				instCopy := cloneInstance(inst)
				prevVer := instCopy.Version
				t := *fireAt
				instCopy.Status = StatusWaiting
				instCopy.NextWakeAt = &t
				instCopy.UpdatedAt = now
				instCopy.Version++
				if err := e.store.UpdateInstance(txCtx, instCopy, prevVer); err != nil {
					return err
				}
				repaired = instCopy
				return nil
			}); err != nil {
				return Instance{}, err
			}
			return repaired, nil
		}
	}
	if step.kind == kindWaitEvent && es.WaitingEventStep == step.name && es.EventReceivedStep != step.name {
		// Check SLA timeout race cleanly under wf:inst -> wf:ev lock order.
		deadline := inst.NextWakeAt
		if deadline == nil {
			deadline = es.TimerFireAt
		}
		if step.timeoutFn != nil && deadline != nil && !now.Before(*deadline) {
			evLease, lErr := e.acquireEventLock(workCtx, expectedRef, inst.WaitEventName, inst.WaitEventKey)
			if lErr != nil {
				return Instance{}, lErr
			}
			defer func() { _ = evLease.Release(context.WithoutCancel(workCtx)) }()
			var timedOut Instance
			if err := e.withinTx(workCtx, func(txCtx context.Context) error {
				cur, f, gErr := e.store.GetInstance(txCtx, inst.TenantID, inst.ID)
				if gErr != nil || !f || cur.Version != inst.Version || cur.Status != StatusWaiting || cur.CurrentStep != step.name {
					timedOut = cur
					return gErr
				}
				var curES engineState
				if uErr := json.Unmarshal([]byte(cur.StateJSON), &curES); uErr != nil {
					return uErr
				}
				if curES.EventReceivedStep == step.name {
					timedOut = cur
					return nil
				}
				curES.WaitingEventStep = ""
				curES.EventReceivedStep = ""
				curES.TimerFireAt = nil
				stBytes, mErr := json.Marshal(curES)
				if mErr != nil {
					return mErr
				}
				prevVer := cur.Version
				cur.StateJSON = string(stBytes)
				cur.WaitEventName = ""
				cur.WaitEventKey = ""
				cur.UpdatedAt = now
				cur.Version++
				if step.onTimeoutStep == "" {
					cur.CurrentStep = ""
					cur.Status = StatusFailed
					cur.NextWakeAt = nil
					cur.CompletedAt = &now
				} else {
					cur.CurrentStep = step.onTimeoutStep
					cur.Status = StatusRunning
					cur.NextWakeAt = &now
				}
				if uErr := e.store.UpdateInstance(txCtx, cur, prevVer); uErr != nil {
					return uErr
				}
				if dErr := e.store.DeleteSubscriptionsForInstance(txCtx, cur.TenantID, cur.ID); dErr != nil {
					return dErr
				}
				timedOut = cur
				return nil
			}); err != nil {
				return Instance{}, err
			}
			return timedOut, nil
		}
		if inst.Status == StatusWaiting && ((step.timeoutFn == nil && inst.NextWakeAt == nil) || (step.timeoutFn != nil && inst.NextWakeAt != nil)) {
			return inst, nil
		}
		var repaired Instance
		if err := e.withinTx(workCtx, func(txCtx context.Context) error {
			instCopy := cloneInstance(inst)
			prevVer := instCopy.Version
			instCopy.Status = StatusWaiting
			if step.timeoutFn == nil {
				instCopy.NextWakeAt = nil
			} else if instCopy.NextWakeAt == nil && es.TimerFireAt != nil {
				t := *es.TimerFireAt
				instCopy.NextWakeAt = &t
			}
			instCopy.UpdatedAt = now
			instCopy.Version++
			if err := e.store.UpdateInstance(txCtx, instCopy, prevVer); err != nil {
				return err
			}
			repaired = instCopy
			return nil
		}); err != nil {
			return Instance{}, err
		}
		return repaired, nil
	}

	// Defer execution if tenant is suspended/inactive.
	if e.tenantActive != nil {
		active, err := e.tenantActive(workCtx, inst.TenantID)
		if err != nil {
			return Instance{}, err
		}
		if !active {
			deferred := now.Add(e.deferDelay)
			wake := deferred
			if inst.NextWakeAt != nil && inst.NextWakeAt.After(deferred) {
				wake = *inst.NextWakeAt
			}
			var deferredInst Instance
			if err := e.withinTx(workCtx, func(txCtx context.Context) error {
				instCopy := cloneInstance(inst)
				prevVer := instCopy.Version
				instCopy.NextWakeAt = &wake
				instCopy.UpdatedAt = now
				instCopy.Version++
				if err := e.store.UpdateInstance(txCtx, instCopy, prevVer); err != nil {
					return err
				}
				deferredInst = instCopy
				return nil
			}); err != nil {
				return Instance{}, err
			}
			return deferredInst, nil
		}
	}

	// For a fresh WaitForEvent entry, resolve eventKey and serialize against
	// PublishEvent on the per-(owner, eventName, eventKey) lock (consistent order:
	// wf:inst -> wf:ev) so neither side can miss the other under MVCC.
	var waitEventKey string
	if step.kind == kindWaitEvent && es.EventReceivedStep != step.name && es.WaitingEventStep != step.name {
		preSC := &StepContext{
			InstanceID:   inst.ID,
			TenantID:     inst.TenantID,
			Scope:        expectedRef,
			StepName:     step.name,
			Data:         append(json.RawMessage(nil), es.Data...),
			EventPayload: append(json.RawMessage(nil), es.EventPayload...),
			outbox:       e.outbox,
		}
		waitEventKey = strings.TrimSpace(step.eventKeyFn(preSC))
		if waitEventKey == "" {
			return Instance{}, fmt.Errorf("%w: empty event key for step %q", ErrInvalid, step.name)
		}
		evLease, err := e.acquireEventLock(workCtx, expectedRef, step.eventName, waitEventKey)
		if err != nil {
			return Instance{}, err
		}
		defer func() { _ = evLease.Release(context.WithoutCancel(workCtx)) }()
	}

	var updated Instance
	stepErr := e.withinTx(workCtx, func(txCtx context.Context) error {
		instCopy := cloneInstance(inst)
		esCopy := cloneEngineState(es)
		sc := &StepContext{
			InstanceID:   instCopy.ID,
			TenantID:     instCopy.TenantID,
			Scope:        expectedRef,
			StepName:     step.name,
			Data:         append(json.RawMessage(nil), esCopy.Data...),
			EventPayload: append(json.RawMessage(nil), esCopy.EventPayload...),
			outbox:       e.outbox,
		}
		prevVer := instCopy.Version
		preData := append(json.RawMessage(nil), esCopy.Data...)
		nextStep := step.nextStep

		switch step.kind {
		case kindTask:
			if err := step.taskFn(txCtx, sc); err != nil {
				return err
			}
			esCopy.Data = sc.Data
			esCopy.EventPayload = nil
			esCopy.Checkpoints = append(esCopy.Checkpoints, checkpoint{Step: step.name, Data: preData})
			esCopy.CompletedSteps = append(esCopy.CompletedSteps, step.name)

		case kindBranch:
			target, err := step.branchFn(txCtx, sc)
			if err != nil {
				return err
			}
			if target != "" {
				if _, exists := def.steps[target]; !exists {
					return fmt.Errorf("%w: branch %q returned unknown step %q", ErrInvalid, step.name, target)
				}
			}
			esCopy.Data = sc.Data
			esCopy.Checkpoints = append(esCopy.Checkpoints, checkpoint{Step: step.name, Data: preData})
			nextStep = target

		case kindWaitEvent:
			if esCopy.EventReceivedStep == step.name {
				esCopy.WaitingEventStep = ""
				esCopy.EventReceivedStep = ""
				esCopy.TimerFireAt = nil
				esCopy.Checkpoints = append(esCopy.Checkpoints, checkpoint{Step: step.name, Data: preData})
			} else {
				ev, foundEv, err := e.store.ConsumeUnconsumedEvent(txCtx, instCopy.TenantID, step.eventName, waitEventKey, now)
				if err != nil {
					return err
				}
				if foundEv {
					esCopy.EventPayload = json.RawMessage(ev.PayloadJSON)
					esCopy.WaitingEventStep = ""
					esCopy.EventReceivedStep = ""
					esCopy.TimerFireAt = nil
					esCopy.Checkpoints = append(esCopy.Checkpoints, checkpoint{Step: step.name, Data: preData})
				} else {
					esCopy.WaitingEventStep = step.name
					esCopy.EventReceivedStep = ""
					esCopy.TimerFireAt = nil
					instCopy.NextWakeAt = nil
					if step.timeoutFn != nil {
						if td := step.timeoutFn(sc); td > 0 {
							wake := now.Add(td)
							wakeCopy := wake
							esCopy.TimerFireAt = &wake
							instCopy.NextWakeAt = &wakeCopy
						}
					}
					stBytes, err := json.Marshal(esCopy)
					if err != nil {
						return err
					}
					instCopy.Status = StatusWaiting
					instCopy.StateJSON = string(stBytes)
					instCopy.WaitEventName = step.eventName
					instCopy.WaitEventKey = waitEventKey
					instCopy.UpdatedAt = now
					instCopy.Version++
					if err := e.store.UpdateInstance(txCtx, instCopy, prevVer); err != nil {
						return err
					}
					if err := e.store.UpsertSubscription(txCtx, Subscription{
						ID:         "wfs_" + rand.Text(),
						TenantID:   instCopy.TenantID,
						InstanceID: instCopy.ID,
						EventName:  step.eventName,
						EventKey:   waitEventKey,
						CreatedAt:  now,
					}); err != nil {
						return err
					}
					updated = instCopy
					return nil
				}
			}

		case kindWaitUntil:
			if esCopy.WaitingTimerStep == step.name {
				esCopy.WaitingTimerStep = ""
				esCopy.TimerFireAt = nil
				esCopy.Checkpoints = append(esCopy.Checkpoints, checkpoint{Step: step.name, Data: preData})
			} else {
				delay := step.delayFn(sc)
				if delay > 0 {
					wake := now.Add(delay)
					esCopy.WaitingTimerStep = step.name
					esCopy.TimerFireAt = &wake
					stBytes, err := json.Marshal(esCopy)
					if err != nil {
						return err
					}
					instCopy.Status = StatusWaiting
					instCopy.StateJSON = string(stBytes)
					instCopy.NextWakeAt = &wake
					instCopy.UpdatedAt = now
					instCopy.Version++
					if err := e.store.UpdateInstance(txCtx, instCopy, prevVer); err != nil {
						return err
					}
					updated = instCopy
					return nil
				}
				esCopy.Checkpoints = append(esCopy.Checkpoints, checkpoint{Step: step.name, Data: preData})
			}
		}

		stBytes, err := json.Marshal(esCopy)
		if err != nil {
			return err
		}
		instCopy.StateJSON = string(stBytes)
		instCopy.RetryCount = 0
		instCopy.UpdatedAt = now
		instCopy.Version++
		if nextStep == "" {
			instCopy.CurrentStep = ""
			instCopy.Status = StatusCompleted
			instCopy.NextWakeAt = nil
			instCopy.CompletedAt = &now
		} else {
			instCopy.CurrentStep = nextStep
			instCopy.Status = StatusRunning
			instCopy.NextWakeAt = &now
		}
		if err := e.store.UpdateInstance(txCtx, instCopy, prevVer); err != nil {
			return err
		}
		updated = instCopy
		return nil
	})

	if stepErr != nil {
		if errors.Is(stepErr, ErrConflict) {
			return Instance{}, stepErr
		}
		return e.handleStepFailure(workCtx, def, inst, es, step.name, stepErr)
	}
	return updated, nil
}

func (e *Engine) handleStepFailure(ctx context.Context, def *Definition, inst Instance, es engineState, stepName string, stepErr error) (Instance, error) {
	now := e.now().UTC()
	attempt := inst.RetryCount + 1

	if attempt <= e.maxRetries {
		var updated Instance
		if err := e.withinTx(ctx, func(txCtx context.Context) error {
			if err := e.store.InsertError(txCtx, ErrorRecord{
				ID:         "wferr_" + rand.Text(),
				TenantID:   inst.TenantID,
				InstanceID: inst.ID,
				StepName:   stepName,
				Message:    stepErr.Error(),
				Attempt:    attempt,
				OccurredAt: now,
			}); err != nil {
				return err
			}
			instCopy := cloneInstance(inst)
			prevVer := instCopy.Version
			wake := now.Add(calcRetryBackoff(e.retryBackoff, attempt))
			instCopy.RetryCount = attempt
			instCopy.NextWakeAt = &wake
			instCopy.UpdatedAt = now
			instCopy.Version++
			if err := e.store.UpdateInstance(txCtx, instCopy, prevVer); err != nil {
				return err
			}
			updated = instCopy
			return nil
		}); err != nil {
			return Instance{}, err
		}
		return updated, stepErr
	}

	// Retries exhausted -> run reverse Compensate chain across completed steps!
	curInst := cloneInstance(inst)
	curState := cloneEngineState(es)
	compensatedSet := make(map[string]bool, len(curState.CompensatedSteps))
	for _, name := range curState.CompensatedSteps {
		compensatedSet[name] = true
	}

	requiredComps := 0
	failedComps := 0
	var compErrors []ErrorRecord
	ref := scope.ScopeRef{TenantID: curInst.TenantID, Kind: curInst.ScopeKind, ID: curInst.ScopeID}

	for i := len(curState.CompletedSteps) - 1; i >= 0; i-- {
		sName := curState.CompletedSteps[i]
		sDef, ok := def.steps[sName]
		if !ok || sDef.compensate == nil {
			continue
		}
		requiredComps++
		if compensatedSet[sName] {
			continue
		}
		var nextInst Instance
		var nextState engineState
		cErr := e.withinTx(ctx, func(txCtx context.Context) error {
			sc := &StepContext{
				InstanceID: curInst.ID,
				TenantID:   curInst.TenantID,
				Scope:      ref,
				StepName:   sName,
				Data:       append(json.RawMessage(nil), curState.Data...),
				outbox:     e.outbox,
			}
			if err := sDef.compensate(txCtx, sc); err != nil {
				return err
			}
			esNext := cloneEngineState(curState)
			esNext.Data = sc.Data
			esNext.CompensatedSteps = append(esNext.CompensatedSteps, sName)
			stBytes, err := json.Marshal(esNext)
			if err != nil {
				return err
			}
			instNext := cloneInstance(curInst)
			prevVer := instNext.Version
			instNext.StateJSON = string(stBytes)
			instNext.UpdatedAt = now
			instNext.Version++
			if err := e.store.UpdateInstance(txCtx, instNext, prevVer); err != nil {
				return err
			}
			nextInst = instNext
			nextState = esNext
			return nil
		})
		if cErr != nil {
			failedComps++
			compErrors = append(compErrors, ErrorRecord{
				ID:         "wferr_" + rand.Text(),
				TenantID:   curInst.TenantID,
				InstanceID: curInst.ID,
				StepName:   sName + ":compensate",
				Message:    cErr.Error(),
				Attempt:    attempt,
				OccurredAt: now,
			})
			continue
		}
		curInst = nextInst
		curState = nextState
		compensatedSet[sName] = true
	}

	var finalInst Instance
	if err := e.withinTx(ctx, func(txCtx context.Context) error {
		if err := e.store.InsertError(txCtx, ErrorRecord{
			ID:         "wferr_" + rand.Text(),
			TenantID:   curInst.TenantID,
			InstanceID: curInst.ID,
			StepName:   stepName,
			Message:    stepErr.Error(),
			Attempt:    attempt,
			OccurredAt: now,
		}); err != nil {
			return err
		}
		for _, rec := range compErrors {
			if err := e.store.InsertError(txCtx, rec); err != nil {
				return err
			}
		}
		stBytes, err := json.Marshal(curState)
		if err != nil {
			return err
		}
		instNext := cloneInstance(curInst)
		prevVer := instNext.Version
		instNext.RetryCount = attempt
		instNext.StateJSON = string(stBytes)
		instNext.NextWakeAt = nil
		instNext.CompletedAt = &now
		instNext.UpdatedAt = now
		instNext.Version++
		if requiredComps > 0 && failedComps == 0 {
			instNext.Status = StatusCompensated
		} else {
			instNext.Status = StatusFailed
		}
		if err := e.store.UpdateInstance(txCtx, instNext, prevVer); err != nil {
			return err
		}
		finalInst = instNext
		return nil
	}); err != nil {
		return Instance{}, err
	}
	return finalInst, stepErr
}

// PollDue advances up to limit due workflow instances.
func (e *Engine) PollDue(ctx context.Context, limit int) (int, error) {
	if limit <= 0 {
		limit = 20
	}
	due, err := e.store.ListDueInstances(ctx, e.now().UTC(), limit)
	if err != nil {
		return 0, err
	}
	advanced := 0
	for _, inst := range due {
		if _, err := e.StepOnce(ctx, inst.TenantID, inst.ID); err == nil {
			advanced++
		} else if errors.Is(err, lock.ErrNotAcquired) {
			continue
		}
	}
	return advanced, nil
}

var _ Runtime = (*Engine)(nil)
