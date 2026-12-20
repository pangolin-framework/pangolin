// Package processmanager implements event-driven cross-service Sagas
// advancing atomically inside a single writable transactional UOW alongside
// events/inbox deduplication, events/outbox publishing, and effectively-once
// platform/jobs timeout tokens with reverse compensation chains.
package processmanager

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

	"github.com/pangolin-framework/pangolin/events/distributed"
	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/platform/jobs"
	"github.com/pangolin-framework/pangolin/security/scope"
)

const TimeoutJobType = "processmanager.timeout"

var (
	ErrInvalid        = pmErr{code: "PROCESSMANAGER_INVALID", status: http.StatusBadRequest}
	ErrNotFound       = pmErr{code: "PROCESSMANAGER_NOT_FOUND", status: http.StatusNotFound}
	ErrConflict       = pmErr{code: "PROCESSMANAGER_CONFLICT", status: http.StatusConflict}
	ErrBoundary       = pmErr{code: "PROCESSMANAGER_UOW_REQUIRED", status: http.StatusInternalServerError}
	ErrTenantMismatch = pmErr{code: "PROCESSMANAGER_TENANT_MISMATCH", status: http.StatusForbidden}
)

type pmErr struct {
	code   string
	status int
}

func (e pmErr) Error() string   { return e.code }
func (e pmErr) Code() string    { return e.code }
func (e pmErr) HTTPStatus() int { return e.status }

// Instance is one persisted Saga state row uniquely keyed by
// (TenantID, ProcessType, CorrelationID) with optimistic Version concurrency.
type Instance struct {
	ID            string          `json:"id"`
	TenantID      string          `json:"tenant_id"`
	ScopeKind     string          `json:"scope_kind"`
	ScopeID       string          `json:"scope_id"`
	ProcessType   string          `json:"process_type"`
	CorrelationID string          `json:"correlation_id"`
	State         string          `json:"state"`
	Version       int64           `json:"version"`
	TimeoutToken  string          `json:"timeout_token,omitempty"`
	Data          json.RawMessage `json:"data"`
	Completed     bool            `json:"completed"`
	Failed        bool            `json:"failed"`
	CreatedAt     time.Time       `json:"created_at"`
	UpdatedAt     time.Time       `json:"updated_at"`
}

// TimeoutPayload is the versioned job payload scheduled for Saga timeouts.
type TimeoutPayload struct {
	ProcessType   string `json:"process_type"`
	CorrelationID string `json:"correlation_id"`
	JobID         string `json:"job_id"`
}

// Store is the persistence contract implemented by modules/processmanager/database.
type Store interface {
	Insert(ctx context.Context, inst Instance) error
	GetByCorrelation(ctx context.Context, tenantID, processType, correlationID string) (Instance, bool, error)
	Update(ctx context.Context, inst Instance, expectedVersion int64) error
	List(ctx context.Context, tenantID, processType, state string) ([]Instance, error)
}

// OutboxPublisher publishes outgoing commands/events inside the active UOW
// (satisfied by events/outbox.Publisher).
type OutboxPublisher interface {
	Publish(ctx context.Context, event any) error
}

// TimeoutScheduler enqueues or cancels Saga timeout jobs inside the active UOW
// (adaptable directly to platform/jobs/database.Store).
type TimeoutScheduler interface {
	ScheduleTimeout(ctx context.Context, job jobs.Job) error
	CancelTimeout(ctx context.Context, jobID string) error
}

type sagaEnvelope struct {
	Payload        json.RawMessage `json:"payload"`
	CompletedSteps []string        `json:"completed_steps,omitempty"`
}

// SagaContext exposes state, data, Outbox publishing, timeout scheduling,
// completion, and compensation triggers to Saga event/timeout handlers.
type SagaContext struct {
	ctx            context.Context
	inst           *Instance
	env            *sagaEnvelope
	outbox         OutboxPublisher
	timeouts       TimeoutScheduler
	now            time.Time
	compensate     bool
	compReason     string
	pendingCancels []string
}

func (sc *SagaContext) State() string         { return sc.inst.State }
func (sc *SagaContext) SetState(s string)     { sc.inst.State = strings.TrimSpace(s) }
func (sc *SagaContext) CorrelationID() string { return sc.inst.CorrelationID }
func (sc *SagaContext) TenantID() string      { return sc.inst.TenantID }
func (sc *SagaContext) TimeoutToken() string  { return sc.inst.TimeoutToken }
func (sc *SagaContext) RecordStep(name string) {
	trimmed := strings.TrimSpace(name)
	if trimmed != "" {
		sc.env.CompletedSteps = append(sc.env.CompletedSteps, trimmed)
	}
}
func (sc *SagaContext) Data() json.RawMessage { return sc.env.Payload }
func (sc *SagaContext) DecodeData(dest any) error {
	if len(sc.env.Payload) == 0 {
		return nil
	}
	return json.Unmarshal(sc.env.Payload, dest)
}
func (sc *SagaContext) SetData(v any) error {
	raw, err := json.Marshal(v)
	if err != nil {
		return err
	}
	sc.env.Payload = raw
	return nil
}

// Publish stages an outgoing integration event/command in the same UOW transaction.
func (sc *SagaContext) Publish(event any) error {
	if sc.outbox == nil {
		return fmt.Errorf("%w: outbox publisher not configured", ErrInvalid)
	}
	return sc.outbox.Publish(sc.ctx, event)
}

func (sc *SagaContext) queueCancel(jobID string) {
	if jobID == "" || sc.timeouts == nil {
		return
	}
	for _, existing := range sc.pendingCancels {
		if existing == jobID {
			return
		}
	}
	sc.pendingCancels = append(sc.pendingCancels, jobID)
}

func detachedHookContext(base, hookCtx context.Context) (context.Context, context.CancelFunc) {
	detached := uow.Detach(context.WithoutCancel(base))
	if deadline, ok := hookCtx.Deadline(); ok {
		return context.WithDeadline(detached, deadline)
	}
	return context.WithCancel(detached)
}

func (sc *SagaContext) registerPendingCancels() error {
	if len(sc.pendingCancels) == 0 || sc.timeouts == nil {
		return nil
	}
	ids := append([]string(nil), sc.pendingCancels...)
	timeouts := sc.timeouts
	baseCtx := sc.ctx
	if active, ok := uow.Current(baseCtx); ok {
		return active.OnCompleted(func(hookCtx context.Context, _ uow.Completion) error {
			cancelCtx, stop := detachedHookContext(baseCtx, hookCtx)
			defer stop()
			for _, id := range ids {
				_ = timeouts.CancelTimeout(cancelCtx, id)
			}
			return nil
		})
	}
	cancelCtx := uow.Detach(context.WithoutCancel(baseCtx))
	for _, id := range ids {
		_ = timeouts.CancelTimeout(cancelCtx, id)
	}
	return nil
}

// ScheduleTimeout creates a fresh unique timeout_token (job_id), schedules the
// timeout job via TimeoutScheduler, and stores the token on the Instance so
// any earlier pending timeouts become stale and safely ignored.
func (sc *SagaContext) ScheduleTimeout(delay time.Duration) (string, error) {
	if delay <= 0 {
		return "", ErrInvalid
	}
	if sc.timeouts == nil {
		return "", fmt.Errorf("%w: timeout scheduler not configured", ErrInvalid)
	}
	b, ok := scope.Current(sc.ctx)
	if !ok {
		return "", scope.ErrDenied
	}
	expectedRef := scope.ScopeRef{TenantID: sc.inst.TenantID, Kind: sc.inst.ScopeKind, ID: sc.inst.ScopeID}
	if b.Ref != expectedRef {
		return "", scope.ErrDenied
	}
	// Clear TimeoutToken before scheduling and queue best-effort post-commit cancel
	// so cancelling an already-terminal job can never poison the active business UOW.
	prev := sc.inst.TimeoutToken
	sc.inst.TimeoutToken = ""
	if prev != "" {
		sc.queueCancel(prev)
	}
	jobID := "pmto_" + rand.Text()
	payloadBytes, err := json.Marshal(TimeoutPayload{
		ProcessType:   sc.inst.ProcessType,
		CorrelationID: sc.inst.CorrelationID,
		JobID:         jobID,
	})
	if err != nil {
		return "", err
	}
	due := sc.now.Add(delay)
	j := jobs.Job{
		ID:       jobID,
		Type:     TimeoutJobType,
		Version:  1,
		Owner:    b.Ref,
		Actor:    b.Principal,
		Payload:  payloadBytes,
		DueAt:    due,
		Deadline: due.Add(5 * time.Minute),
	}
	if err := sc.timeouts.ScheduleTimeout(sc.ctx, j); err != nil {
		return "", err
	}
	sc.inst.TimeoutToken = jobID
	return jobID, nil
}

// CancelTimeout clears TimeoutToken on the Instance and cancels the pending job.
func (sc *SagaContext) CancelTimeout() error {
	prev := sc.inst.TimeoutToken
	sc.inst.TimeoutToken = ""
	if prev != "" && sc.timeouts != nil {
		sc.queueCancel(prev)
	}
	return nil
}

// Complete marks the Saga completed and clears any pending timeout token.
func (sc *SagaContext) Complete() {
	sc.inst.Completed = true
	_ = sc.CancelTimeout()
}

// TriggerCompensation runs registered Compensate handlers in reverse order of
// recorded steps, marks Failed = true, and clears any pending timeout token.
func (sc *SagaContext) TriggerCompensation(reason string) {
	sc.compensate = true
	sc.compReason = strings.TrimSpace(reason)
	_ = sc.CancelTimeout()
}

// Correlator extracts the same-tenant correlation ID for an incoming Envelope.
type Correlator func(distributed.Envelope) (string, error)

// EventHandler advances the Saga upon receiving a matched distributed.Envelope.
type EventHandler func(ctx context.Context, sc *SagaContext, env distributed.Envelope) error

// TimeoutHandler runs when a valid active timeout fires.
type TimeoutHandler func(ctx context.Context, sc *SagaContext) error

// CompensateHandler undoes a previously completed Saga step.
type CompensateHandler func(ctx context.Context, sc *SagaContext) error

// Definition declares one Saga type's event correlation, handlers, timeout, and compensations.
type Definition struct {
	ProcessType   string
	InitialState  string
	correlators   map[string]Correlator
	handlers      map[string]EventHandler
	startEvents   map[string]bool
	onTimeout     TimeoutHandler
	compensations map[string]CompensateHandler
}

// NewDefinition creates a Saga Definition.
func NewDefinition(processType, initialState string) *Definition {
	return &Definition{
		ProcessType:   strings.TrimSpace(processType),
		InitialState:  strings.TrimSpace(initialState),
		correlators:   make(map[string]Correlator),
		handlers:      make(map[string]EventHandler),
		startEvents:   make(map[string]bool),
		compensations: make(map[string]CompensateHandler),
	}
}

// CorrelateBy registers how correlation ID is extracted for eventType.
func (d *Definition) CorrelateBy(eventType string, fn Correlator) *Definition {
	d.correlators[strings.TrimSpace(eventType)] = fn
	return d
}

// OnStartEvent registers an event handler that may create a new Saga instance
// when one does not yet exist for (tenant_id, process_type, correlation_id).
func (d *Definition) OnStartEvent(eventType string, fn EventHandler) *Definition {
	et := strings.TrimSpace(eventType)
	d.startEvents[et] = true
	d.handlers[et] = fn
	return d
}

// OnEvent registers an event handler for an existing Saga instance.
func (d *Definition) OnEvent(eventType string, fn EventHandler) *Definition {
	d.handlers[strings.TrimSpace(eventType)] = fn
	return d
}

// OnTimeout registers the handler invoked when an active timeout job fires.
func (d *Definition) OnTimeout(fn TimeoutHandler) *Definition {
	d.onTimeout = fn
	return d
}

// Compensate registers a reverse-order compensation handler for stepName.
func (d *Definition) Compensate(stepName string, fn CompensateHandler) *Definition {
	d.compensations[strings.TrimSpace(stepName)] = fn
	return d
}

// Validate checks that Definition is well-formed.
func (d *Definition) Validate() error {
	if d == nil || d.ProcessType == "" || d.InitialState == "" || len(d.handlers) == 0 {
		return fmt.Errorf("%w: process type, initial state, and at least one handler required", ErrInvalid)
	}
	for et, fn := range d.handlers {
		if et == "" || fn == nil {
			return fmt.Errorf("%w: nil handler for event %q", ErrInvalid, et)
		}
	}
	return nil
}

// Runner dispatches incoming Inbox envelopes and Timeout jobs to registered
// Saga Definitions inside the caller's single writable transactional UOW.
type Runner struct {
	store    Store
	outbox   OutboxPublisher
	timeouts TimeoutScheduler
	clock    clock.Clock

	mu   sync.RWMutex
	defs map[string]*Definition
}

func (r *Runner) now() time.Time { return clock.Effective(r.clock).Now().UTC() }

// RunnerOption customizes Runner.
type RunnerOption func(*Runner)

func WithOutbox(pub OutboxPublisher) RunnerOption {
	return func(r *Runner) { r.outbox = pub }
}
func WithTimeoutScheduler(s TimeoutScheduler) RunnerOption {
	return func(r *Runner) { r.timeouts = s }
}
func WithClock(c clock.Clock) RunnerOption {
	return func(r *Runner) {
		if c != nil {
			r.clock = c
		}
	}
}

// NewRunner constructs a ProcessManager Runner.
func NewRunner(store Store, opts ...RunnerOption) (*Runner, error) {
	if store == nil {
		return nil, ErrInvalid
	}
	r := &Runner{
		store: store,
		defs:  make(map[string]*Definition),
	}
	for _, opt := range opts {
		if opt != nil {
			opt(r)
		}
	}
	r.clock = clock.Effective(r.clock)
	return r, nil
}

// Register validates and registers a Saga Definition.
func (r *Runner) Register(def *Definition) error {
	if err := def.Validate(); err != nil {
		return err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, dup := r.defs[def.ProcessType]; dup {
		return fmt.Errorf("%w: duplicate process type %q", ErrConflict, def.ProcessType)
	}
	r.defs[def.ProcessType] = def
	return nil
}

func requireWritableTx(ctx context.Context) (scope.ScopeBinding, error) {
	if ctx == nil {
		return scope.ScopeBinding{}, ErrBoundary
	}
	if err := uow.Check(ctx, true); err != nil {
		return scope.ScopeBinding{}, fmt.Errorf("%w: %v", ErrBoundary, err)
	}
	active, ok := uow.Current(ctx)
	if !ok || !active.Options().Transactional {
		return scope.ScopeBinding{}, ErrBoundary
	}
	b, ok := scope.Current(ctx)
	if !ok {
		return scope.ScopeBinding{}, scope.ErrDenied
	}
	return b, nil
}

func matchesOwner(inst Instance, ref scope.ScopeRef) bool {
	return inst.TenantID == ref.TenantID && inst.ScopeKind == ref.Kind && inst.ScopeID == ref.ID
}

// HandleInboxEvent advances every registered Saga subscribed to env.Type inside
// the caller's active writable transactional UOW (matching events/inbox.Worker).
func (r *Runner) HandleInboxEvent(ctx context.Context, env distributed.Envelope) error {
	b, err := requireWritableTx(ctx)
	if err != nil {
		return err
	}
	envTenant := strings.TrimSpace(env.TenantID)
	if envTenant == "" {
		return fmt.Errorf("%w: missing envelope tenant_id", scope.ErrDenied)
	}
	if envTenant != b.Ref.TenantID {
		return errors.Join(ErrTenantMismatch, scope.ErrDenied)
	}
	envScopeKind := strings.TrimSpace(env.ScopeKind)
	envScopeID := strings.TrimSpace(env.ScopeID)
	if envScopeKind != "" || envScopeID != "" {
		if envScopeKind != b.Ref.Kind || envScopeID != b.Ref.ID {
			return fmt.Errorf("%w: envelope scope mismatch", scope.ErrDenied)
		}
	}

	r.mu.RLock()
	var matched []*Definition
	for _, def := range r.defs {
		if _, ok := def.handlers[env.Type]; ok {
			matched = append(matched, def)
		}
	}
	r.mu.RUnlock()

	for _, def := range matched {
		if err := r.advanceWithEvent(ctx, b, def, env); err != nil {
			return err
		}
	}
	return nil
}

func (r *Runner) advanceWithEvent(ctx context.Context, b scope.ScopeBinding, def *Definition, env distributed.Envelope) error {
	corrID := strings.TrimSpace(env.CorrelationID)
	if fn, ok := def.correlators[env.Type]; ok && fn != nil {
		var err error
		corrID, err = fn(env)
		if err != nil {
			return err
		}
		corrID = strings.TrimSpace(corrID)
	}
	if corrID == "" {
		return fmt.Errorf("%w: missing correlation ID for event %q", ErrInvalid, env.Type)
	}

	now := r.now().UTC()
	inst, found, err := r.store.GetByCorrelation(ctx, b.Ref.TenantID, def.ProcessType, corrID)
	if err != nil {
		return err
	}
	isNew := !found
	if isNew {
		if !def.startEvents[env.Type] {
			return nil // ignore non-start event for non-existent instance
		}
		seBytes, err := json.Marshal(sagaEnvelope{Payload: json.RawMessage(`{}`)})
		if err != nil {
			return err
		}
		inst = Instance{
			ID:            "pmi_" + rand.Text(),
			TenantID:      b.Ref.TenantID,
			ScopeKind:     b.Ref.Kind,
			ScopeID:       b.Ref.ID,
			ProcessType:   def.ProcessType,
			CorrelationID: corrID,
			State:         def.InitialState,
			Version:       1,
			Data:          seBytes,
			CreatedAt:     now,
			UpdatedAt:     now,
		}
	} else if !matchesOwner(inst, b.Ref) {
		return scope.ErrDenied
	}
	if inst.Completed {
		return nil
	}

	var se sagaEnvelope
	if len(inst.Data) > 0 {
		if err := json.Unmarshal(inst.Data, &se); err != nil {
			return err
		}
	}
	if len(se.Payload) == 0 {
		se.Payload = json.RawMessage(`{}`)
	}

	sc := &SagaContext{
		ctx:      ctx,
		inst:     &inst,
		env:      &se,
		outbox:   r.outbox,
		timeouts: r.timeouts,
		now:      now,
	}

	prevVer := inst.Version
	if err := def.handlers[env.Type](ctx, sc, env); err != nil {
		return err
	}
	if sc.compensate {
		if err := runCompensations(ctx, def, sc); err != nil {
			return err
		}
	}

	rawEnv, err := json.Marshal(se)
	if err != nil {
		return err
	}
	inst.Data = rawEnv
	inst.UpdatedAt = now
	if isNew {
		if err := r.store.Insert(ctx, inst); err != nil {
			return err
		}
	} else {
		inst.Version++
		if err := r.store.Update(ctx, inst, prevVer); err != nil {
			return err
		}
	}
	return sc.registerPendingCancels()
}

func runCompensations(ctx context.Context, def *Definition, sc *SagaContext) error {
	for i := len(sc.env.CompletedSteps) - 1; i >= 0; i-- {
		stepName := sc.env.CompletedSteps[i]
		if fn, ok := def.compensations[stepName]; ok && fn != nil {
			if err := fn(ctx, sc); err != nil {
				return err
			}
		}
	}
	sc.inst.Failed = true
	sc.inst.Completed = true
	_ = sc.CancelTimeout()
	return nil
}

// HandleTimeout fires OnTimeout ONLY when the instance is still active and
// inst.TimeoutToken == jobID, atomically clearing TimeoutToken. Stale,
// cancelled, or rescheduled timeout deliveries are ignored safely (effectively-once).
func (r *Runner) HandleTimeout(ctx context.Context, processType, correlationID, jobID string) (bool, error) {
	b, err := requireWritableTx(ctx)
	if err != nil {
		return false, err
	}
	pt := strings.TrimSpace(processType)
	cid := strings.TrimSpace(correlationID)
	jid := strings.TrimSpace(jobID)
	if pt == "" || cid == "" || jid == "" {
		return false, ErrInvalid
	}

	r.mu.RLock()
	def, ok := r.defs[pt]
	r.mu.RUnlock()
	if !ok {
		return false, ErrNotFound
	}

	inst, found, err := r.store.GetByCorrelation(ctx, b.Ref.TenantID, pt, cid)
	if err != nil {
		return false, err
	}
	if found && !matchesOwner(inst, b.Ref) {
		return false, scope.ErrDenied
	}
	// Stale / already completed / rescheduled timeout token => effectively-once no-op!
	if !found || inst.Completed || inst.TimeoutToken != jid {
		return false, nil
	}

	var se sagaEnvelope
	if len(inst.Data) > 0 {
		if err := json.Unmarshal(inst.Data, &se); err != nil {
			return false, err
		}
	}
	if len(se.Payload) == 0 {
		se.Payload = json.RawMessage(`{}`)
	}
	now := r.now().UTC()
	prevVer := inst.Version
	inst.TimeoutToken = ""

	sc := &SagaContext{
		ctx:      ctx,
		inst:     &inst,
		env:      &se,
		outbox:   r.outbox,
		timeouts: r.timeouts,
		now:      now,
	}
	if def.onTimeout != nil {
		if err := def.onTimeout(ctx, sc); err != nil {
			return false, err
		}
	}
	if sc.compensate {
		if err := runCompensations(ctx, def, sc); err != nil {
			return false, err
		}
	}
	rawEnv, err := json.Marshal(se)
	if err != nil {
		return false, err
	}
	inst.Data = rawEnv
	inst.UpdatedAt = now
	inst.Version++
	if err := r.store.Update(ctx, inst, prevVer); err != nil {
		return false, err
	}
	if err := sc.registerPendingCancels(); err != nil {
		return false, err
	}
	return true, nil
}

// TimeoutJobDefinition returns a platform/jobs.Definition that executes
// HandleTimeout inside a transactional UOW managed by mgr.
func (r *Runner) TimeoutJobDefinition(mgr uow.UnitOfWorkManager) jobs.Definition {
	return jobs.Definition{
		Type:    TimeoutJobType,
		Version: 1,
		Validate: func(raw json.RawMessage) error {
			var p TimeoutPayload
			if err := json.Unmarshal(raw, &p); err != nil {
				return err
			}
			if strings.TrimSpace(p.ProcessType) == "" || strings.TrimSpace(p.CorrelationID) == "" || strings.TrimSpace(p.JobID) == "" {
				return fmt.Errorf("%w: invalid timeout payload", ErrInvalid)
			}
			return nil
		},
		Handle: func(ctx context.Context, j jobs.Job) error {
			var p TimeoutPayload
			if err := json.Unmarshal(j.Payload, &p); err != nil {
				return err
			}
			pt := strings.TrimSpace(p.ProcessType)
			cid := strings.TrimSpace(p.CorrelationID)
			pJobID := strings.TrimSpace(p.JobID)
			if pt == "" || cid == "" || pJobID == "" {
				return fmt.Errorf("%w: invalid timeout payload", ErrInvalid)
			}
			if strings.TrimSpace(j.ID) == "" || pJobID != strings.TrimSpace(j.ID) {
				return fmt.Errorf("%w: timeout job_id mismatch", scope.ErrDenied)
			}
			if mgr == nil {
				_, err := r.HandleTimeout(ctx, pt, cid, pJobID)
				return err
			}
			return mgr.Within(ctx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
				_, err := r.HandleTimeout(txCtx, pt, cid, pJobID)
				return err
			})
		},
	}
}

// Get retrieves one Saga instance strictly scoped to the active tenant.
func (r *Runner) Get(ctx context.Context, processType, correlationID string) (Instance, error) {
	if ctx == nil {
		return Instance{}, ErrInvalid
	}
	b, ok := scope.Current(ctx)
	if !ok {
		return Instance{}, scope.ErrDenied
	}
	inst, found, err := r.store.GetByCorrelation(ctx, b.Ref.TenantID, strings.TrimSpace(processType), strings.TrimSpace(correlationID))
	if err != nil {
		return Instance{}, err
	}
	if !found || !matchesOwner(inst, b.Ref) {
		return Instance{}, ErrNotFound
	}
	return inst, nil
}
