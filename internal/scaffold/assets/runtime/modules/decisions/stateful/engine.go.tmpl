package stateful

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/pangolin-framework/pangolin/events/local"
	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/modules/decisions"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/platform/lock"
	"github.com/pangolin-framework/pangolin/security/scope"
)

// Config wires Engine dependencies.
type Config struct {
	Store     Store
	Decisions *decisions.Service
	Locker    lock.Locker
	UOW       uow.UnitOfWorkManager
	Outbox    OutboxEmitter
	LocalBus  local.LocalEventBus
	Clock     clock.Clock
	LockTTL   time.Duration
}

// Engine executes cross-time stateful condition rules with two-stage
// partition-locked recomputation (subject lock -> local event -> group lock
// + SELECT COUNT(*)) and zero-drift Outbox emission.
type Engine struct {
	cfg    Config
	mu     sync.RWMutex
	rules  map[string]RuleSpec
	leases sync.Map // leaseKey -> *heldLease
}

func NewEngine(cfg Config) (*Engine, error) {
	if cfg.Store == nil {
		return nil, ErrInvalid
	}
	if cfg.Locker == nil {
		cfg.Locker = lock.NewMemory()
	}
	if cfg.LockTTL <= 0 {
		cfg.LockTTL = 15 * time.Second
	}
	cfg.Clock = clock.Effective(cfg.Clock)
	return &Engine{cfg: cfg, rules: map[string]RuleSpec{}}, nil
}

func (e *Engine) RegisterRule(spec RuleSpec) error {
	if err := spec.Validate(); err != nil {
		return err
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if _, dup := e.rules[spec.ID]; dup {
		return ErrConflict
	}
	e.rules[spec.ID] = spec
	return nil
}

// SetLocalBus attaches an events/local bus after Engine construction so
// Engine.LocalHandler() can be passed into local.NewBus without a cycle.
func (e *Engine) SetLocalBus(bus local.LocalEventBus) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.cfg.LocalBus = bus
}

func (e *Engine) localBus() local.LocalEventBus {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.cfg.LocalBus
}

// LocalHandler returns an events/local.Handler that routes SubjectActiveChanged
// events into Stage 2 group recomputation.
func (e *Engine) LocalHandler() local.Handler {
	return local.Handler{
		Event:  SubjectActiveChanged{},
		Handle: e.HandleLocalEvent,
	}
}

// HandleLocalEvent executes Stage 2 RecomputeGroup when ev is a
// SubjectActiveChanged event.
func (e *Engine) HandleLocalEvent(ctx context.Context, ev any) error {
	chg, ok := ev.(SubjectActiveChanged)
	if !ok {
		return nil
	}
	_, err := e.RecomputeGroup(ctx, chg)
	return err
}

func (e *Engine) getRule(id string) (RuleSpec, bool) {
	e.mu.RLock()
	defer e.mu.RUnlock()
	r, ok := e.rules[id]
	return r, ok
}

func (e *Engine) now() time.Time { return clock.Effective(e.cfg.Clock).Now().UTC() }

// Acquire inside the actual write scope, including when the engine opens it.
// Local handlers can then reuse this exact lease during BeforeCommit.
func (e *Engine) withSubject(ctx context.Context, key string, fn func(context.Context) error) error {
	run := func(txCtx context.Context) error {
		release, err := e.acquire(txCtx, key)
		if err != nil {
			return err
		}
		defer release()
		return fn(txCtx)
	}
	if sc, ok := uow.Current(ctx); e.cfg.UOW == nil || (ok && sc.Options().Mode == uow.ReadWrite) {
		return run(ctx)
	}
	return e.cfg.UOW.Within(ctx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, run)
}

func escKeyPart(s string) string {
	return strings.ReplaceAll(url.PathEscape(s), ":", "%3A")
}

func subjLockKey(ref scope.ScopeRef, ruleID, subject string) string {
	return fmt.Sprintf("stf:subj:%s:%s:%s:%s:%s", escKeyPart(ref.TenantID), escKeyPart(ref.Kind), escKeyPart(ref.ID), escKeyPart(ruleID), escKeyPart(subject))
}

func grpLockKey(ref scope.ScopeRef, ruleID, group string) string {
	return fmt.Sprintf("stf:grp:%s:%s:%s:%s:%s", escKeyPart(ref.TenantID), escKeyPart(ref.Kind), escKeyPart(ref.ID), escKeyPart(ruleID), escKeyPart(group))
}

func subjIdempotencyKey(ref scope.ScopeRef, ruleID, subject string, seq int64) string {
	return fmt.Sprintf("stf:subj:%s:%s:%s:%s:%s:%d", escKeyPart(ref.TenantID), escKeyPart(ref.Kind), escKeyPart(ref.ID), escKeyPart(ruleID), escKeyPart(subject), seq)
}

func grpIdempotencyKey(ref scope.ScopeRef, ruleID, group string, seq int64) string {
	return fmt.Sprintf("stf:grp:%s:%s:%s:%s:%s:%d", escKeyPart(ref.TenantID), escKeyPart(ref.Kind), escKeyPart(ref.ID), escKeyPart(ruleID), escKeyPart(group), seq)
}

type leaseKey struct{ root, key string }
type heldLease struct {
	ready chan struct{}
	lease lock.Lease
	err   error
}

// Scope.ID identifies the same root across Required/Nested views and local
// dispatch. Never share a lease with an independent transaction.
func (e *Engine) acquire(ctx context.Context, key string) (func(), error) {
	sc, ok := uow.Current(ctx)
	if !ok {
		l, err := lock.AcquireWait(ctx, e.cfg.Locker, key, e.cfg.LockTTL)
		if err != nil {
			return nil, err
		}
		return func() { _ = l.Release(context.WithoutCancel(ctx)) }, nil
	}
	k := leaseKey{sc.ID(), key}
	h := &heldLease{ready: make(chan struct{})}
	if existing, loaded := e.leases.LoadOrStore(k, h); loaded {
		prev := existing.(*heldLease)
		select {
		case <-prev.ready:
			if prev.err != nil {
				return nil, prev.err
			}
			// Revalidate ownership before reuse, including after long-running callbacks.
			if err := prev.lease.Renew(ctx, e.cfg.LockTTL); err != nil {
				return nil, uow.Fail(ctx, err)
			}
			return func() {}, nil
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	defer close(h.ready)
	h.lease, h.err = lock.AcquireWait(ctx, e.cfg.Locker, key, e.cfg.LockTTL)
	if h.err == nil {
		h.err = uow.OnRootDisposed(ctx, func(c context.Context, _ uow.Completion) error {
			defer e.leases.Delete(k)
			return h.lease.Release(c)
		})
		if h.err != nil {
			_ = h.lease.Release(context.WithoutCancel(ctx))
		}
	}
	if h.err != nil {
		e.leases.Delete(k)
		return nil, h.err
	}
	return func() {}, nil
}

// IngestResult summarizes one observation or timer evaluation.
type IngestResult struct {
	State                 State
	EventsEmitted         []ConditionEvent
	IgnoredOutOfOrder     bool
	PreservedUndetermined bool
}

// Ingest evaluates one observation against its rule inside the subject lock
// and writable UOW, preserving state on Undetermined or late EventTime inputs.
func (e *Engine) Ingest(ctx context.Context, obs Observation) (IngestResult, error) {
	b, ok := scope.Current(ctx)
	if !ok {
		return IngestResult{}, scope.ErrDenied
	}
	rule, found := e.getRule(obs.RuleID)
	if !found {
		return IngestResult{}, ErrNotFound
	}
	if obs.SubjectKey == "" {
		return IngestResult{}, ErrInvalid
	}
	ts := e.now()
	if rule.effectiveTimeMode() == TimeModeEvent && !obs.EventTime.IsZero() {
		ts = obs.EventTime.UTC()
	}

	var matched, cleared bool
	var decID string
	var undCode decisions.UndeterminedCode
	if rule.AbsentFor > 0 && rule.DecisionName == "" {
		// Pure heartbeat rule: any observation resets the absence timer (not active).
		cleared = true
	} else {
		if e.cfg.Decisions == nil {
			return IngestResult{}, ErrInvalid
		}
		res := e.cfg.Decisions.EvaluateDynamic(ctx, rule.DecisionName, obs.Input)
		decID = res.DecisionID
		if !res.Determined {
			if res.Undetermined != nil {
				undCode = res.Undetermined.Code
			} else {
				undCode = decisions.CodeGeneral
			}
		} else {
			if err := json.Unmarshal(res.ValueJSON, &matched); err != nil {
				undCode = decisions.CodeTypeMismatch
			}
		}
		if undCode == "" && !matched && rule.ClearDecisionName != "" {
			cRes := e.cfg.Decisions.EvaluateDynamic(ctx, rule.ClearDecisionName, obs.Input)
			if !cRes.Determined {
				if cRes.Undetermined != nil {
					undCode = cRes.Undetermined.Code
				} else {
					undCode = decisions.CodeGeneral
				}
			} else {
				if err := json.Unmarshal(cRes.ValueJSON, &cleared); err != nil {
					undCode = decisions.CodeTypeMismatch
				}
			}
		} else if undCode == "" && !matched {
			cleared = true
		}
	}

	var out IngestResult
	err := e.withSubject(ctx, subjLockKey(b.Ref, rule.ID, obs.SubjectKey), func(txCtx context.Context) error {
		st, exists, err := e.cfg.Store.GetSubjectState(txCtx, rule.ID, obs.SubjectKey)
		if err != nil {
			return err
		}
		expectedVer := int64(0)
		if exists {
			expectedVer = st.Version
		} else {
			st = SubjectState{
				TenantID:   b.Ref.TenantID,
				ScopeKind:  b.Ref.Kind,
				ScopeID:    b.Ref.ID,
				RuleID:     rule.ID,
				SubjectKey: obs.SubjectKey,
				GroupKey:   obs.GroupKey,
				State:      StateInactive,
			}
		}

		// Watermarked EventTime out-of-order guard.
		if rule.effectiveTimeMode() == TimeModeEvent && st.LastEventTime != nil {
			if ts.Before(st.LastEventTime.Add(-rule.WatermarkLag)) {
				out.State = st.State
				out.IgnoredOutOfOrder = true
				return nil
			}
		}

		// Undetermined preserves existing state without firing or clearing.
		evalAt := ts
		if undCode != "" {
			st.LastUndeterminedCode = undCode
			st.LastDecisionID = decID
			st.LastEvaluatedAt = &evalAt
			if err := e.cfg.Store.UpsertSubjectState(txCtx, st, expectedVer); err != nil {
				return err
			}
			out.State = st.State
			out.PreservedUndetermined = true
			return nil
		}

		prevActive := st.State == StateActive
		oldGroup := st.GroupKey
		if obs.GroupKey != "" {
			st.GroupKey = obs.GroupKey
		}
		st.LastUndeterminedCode = ""
		st.LastDecisionID = decID
		st.LastEvaluatedAt = &evalAt
		st.LastObservedAt = &evalAt
		if rule.effectiveTimeMode() == TimeModeEvent && (st.LastEventTime == nil || ts.After(*st.LastEventTime)) {
			st.LastEventTime = &evalAt
		}
		evTypes := advanceSubject(&st, rule, evalAt, matched, cleared, false)
		if err := e.cfg.Store.UpsertSubjectState(txCtx, st, expectedVer); err != nil {
			return err
		}
		out.State = st.State

		if rule.isGrouped() {
			// Recompute every group whose active membership changed, in stable lock order.
			var changed []string
			active := st.State == StateActive
			if prevActive && oldGroup != "" && (!active || oldGroup != st.GroupKey) {
				changed = append(changed, oldGroup)
			}
			if active && st.GroupKey != "" && (!prevActive || oldGroup != st.GroupKey) {
				changed = append(changed, st.GroupKey)
			}
			slices.Sort(changed)
			for _, group := range changed {
				chg := SubjectActiveChanged{
					TenantID:   b.Ref.TenantID,
					Scope:      b.Ref,
					RuleID:     rule.ID,
					GroupKey:   group,
					OccurredAt: evalAt,
					DecisionID: decID,
				}
				if bus := e.localBus(); bus != nil {
					if err := bus.Enqueue(txCtx, chg); err != nil {
						return err
					}
				} else {
					grpEvs, err := e.RecomputeGroup(txCtx, chg)
					if err != nil {
						return err
					}
					out.EventsEmitted = append(out.EventsEmitted, grpEvs...)
				}
			}
			return nil
		}
		for _, et := range evTypes {
			ev := ConditionEvent{
				EventType:      et,
				IdempotencyKey: subjIdempotencyKey(b.Ref, rule.ID, st.SubjectKey, st.TransitionSeq),
				TenantID:       b.Ref.TenantID,
				Scope:          b.Ref,
				RuleID:         rule.ID,
				ScopeKey:       st.SubjectKey,
				IsGroup:        false,
				TransitionSeq:  st.TransitionSeq,
				OccurredAt:     evalAt,
				DecisionID:     decID,
			}
			if e.cfg.Outbox != nil {
				if err := e.cfg.Outbox.EmitConditionEvent(txCtx, ev); err != nil {
					return err
				}
			}
			out.EventsEmitted = append(out.EventsEmitted, ev)
		}
		return nil
	})
	return out, err
}

// RecomputeGroup executes Stage 2 inside the group lock (strict subj -> grp
// lock order), querying SELECT COUNT(*) from Store instead of += 1 / -= 1.
func (e *Engine) RecomputeGroup(ctx context.Context, chg SubjectActiveChanged) ([]ConditionEvent, error) {
	b, ok := scope.Current(ctx)
	if !ok {
		return nil, scope.ErrDenied
	}
	rule, found := e.getRule(chg.RuleID)
	if !found {
		return nil, ErrNotFound
	}
	release, err := e.acquire(ctx, grpLockKey(b.Ref, rule.ID, chg.GroupKey))
	if err != nil {
		return nil, err
	}
	defer release()
	count, err := e.cfg.Store.CountActiveSubjects(ctx, rule.ID, chg.GroupKey)
	if err != nil {
		return nil, err
	}
	gs, exists, err := e.cfg.Store.GetGroupState(ctx, rule.ID, chg.GroupKey)
	if err != nil {
		return nil, err
	}
	expectedVer := int64(0)
	if exists {
		expectedVer = gs.Version
	} else {
		gs = GroupState{
			TenantID:  b.Ref.TenantID,
			ScopeKind: b.Ref.Kind,
			ScopeID:   b.Ref.ID,
			RuleID:    rule.ID,
			GroupKey:  chg.GroupKey,
			State:     StateInactive,
		}
	}
	now := chg.OccurredAt.UTC()
	gs.ActiveCount = count
	gs.LastEvaluatedAt = &now
	var emitted []ConditionEvent
	met := count >= int64(rule.MinSubjects)
	if met && gs.State != StateActive {
		gs.State = StateActive
		gs.ClearSince = nil
		gs.DueAt = nil
		gs.TransitionSeq++
		emitted = append(emitted, ConditionEvent{
			EventType:      EventConditionStarted,
			IdempotencyKey: grpIdempotencyKey(b.Ref, rule.ID, chg.GroupKey, gs.TransitionSeq),
			TenantID:       b.Ref.TenantID,
			Scope:          b.Ref,
			RuleID:         rule.ID,
			ScopeKey:       chg.GroupKey,
			IsGroup:        true,
			ActiveCount:    count,
			TransitionSeq:  gs.TransitionSeq,
			OccurredAt:     now,
			DecisionID:     chg.DecisionID,
		})
	} else if !met && gs.State == StateActive {
		gs.State = StateInactive
		gs.ClearSince = nil
		gs.DueAt = nil
		gs.TransitionSeq++
		emitted = append(emitted, ConditionEvent{
			EventType:      EventConditionEnded,
			IdempotencyKey: grpIdempotencyKey(b.Ref, rule.ID, chg.GroupKey, gs.TransitionSeq),
			TenantID:       b.Ref.TenantID,
			Scope:          b.Ref,
			RuleID:         rule.ID,
			ScopeKey:       chg.GroupKey,
			IsGroup:        true,
			ActiveCount:    count,
			TransitionSeq:  gs.TransitionSeq,
			OccurredAt:     now,
			DecisionID:     chg.DecisionID,
		})
	}
	if err := e.cfg.Store.UpsertGroupState(ctx, gs, expectedVer); err != nil {
		return nil, err
	}
	for _, ev := range emitted {
		if e.cfg.Outbox != nil {
			if err := e.cfg.Outbox.EmitConditionEvent(ctx, ev); err != nil {
				return nil, err
			}
		}
	}
	return emitted, nil
}

// ScanDue advances subjects whose DueAt deadline (for, clearFor, absentFor)
// has expired at e.now().
func (e *Engine) ScanDue(ctx context.Context, limit int) (int, error) {
	b, ok := scope.Current(ctx)
	if !ok {
		return 0, scope.ErrDenied
	}
	now := e.now()
	var due []SubjectState
	listDue := func(rCtx context.Context) error {
		var lerr error
		due, lerr = e.cfg.Store.ListDueSubjects(rCtx, now, limit)
		return lerr
	}
	var err error
	if _, inUOW := uow.Current(ctx); !inUOW && e.cfg.UOW != nil {
		err = e.cfg.UOW.Within(ctx, uow.Options{Mode: uow.ReadOnly}, listDue)
	} else {
		err = listDue(ctx)
	}
	if err != nil {
		return 0, err
	}
	processed := 0
	for _, item := range due {
		rule, found := e.getRule(item.RuleID)
		if !found {
			continue
		}
		err := e.withSubject(ctx, subjLockKey(b.Ref, rule.ID, item.SubjectKey), func(txCtx context.Context) error {
			st, exists, err := e.cfg.Store.GetSubjectState(txCtx, rule.ID, item.SubjectKey)
			if err != nil || !exists || st.DueAt == nil || st.DueAt.After(now) {
				return err
			}
			prevActive := st.State == StateActive
			evTypes := advanceSubject(&st, rule, now, false, false, true)
			if err := e.cfg.Store.UpsertSubjectState(txCtx, st, st.Version); err != nil {
				return err
			}
			if rule.isGrouped() {
				if prevActive != (st.State == StateActive) && st.GroupKey != "" {
					chg := SubjectActiveChanged{
						TenantID: b.Ref.TenantID, Scope: b.Ref, RuleID: rule.ID, GroupKey: st.GroupKey, OccurredAt: now,
					}
					if bus := e.localBus(); bus != nil {
						return bus.Enqueue(txCtx, chg)
					}
					_, err := e.RecomputeGroup(txCtx, chg)
					return err
				}
				return nil
			}
			for _, et := range evTypes {
				ev := ConditionEvent{
					EventType:      et,
					IdempotencyKey: subjIdempotencyKey(b.Ref, rule.ID, st.SubjectKey, st.TransitionSeq),
					TenantID:       b.Ref.TenantID, Scope: b.Ref, RuleID: rule.ID, ScopeKey: st.SubjectKey,
					TransitionSeq: st.TransitionSeq, OccurredAt: now,
				}
				if e.cfg.Outbox != nil {
					if err := e.cfg.Outbox.EmitConditionEvent(txCtx, ev); err != nil {
						return err
					}
				}
			}
			return nil
		})
		if err != nil {
			return processed, err
		}
		processed++
	}
	return processed, nil
}

// RunScanner periodically executes ScanDue using an injected clock.TimerClock.
func (e *Engine) RunScanner(ctx context.Context, interval time.Duration, limit int) error {
	tc, ok := e.cfg.Clock.(clock.TimerClock)
	if !ok || interval <= 0 {
		return ErrInvalid
	}
	for {
		if err := tc.Sleep(ctx, interval); err != nil {
			return err
		}
		if _, err := e.ScanDue(ctx, limit); err != nil {
			return err
		}
	}
}

// advanceSubject is the single pure state-transition kernel shared by Ingest,
// ScanDue, and in-memory Simulate.
func advanceSubject(st *SubjectState, rule RuleSpec, now time.Time, matched, cleared, timerTick bool) []string {
	var events []string
	if timerTick {
		// Absence expiration.
		if rule.AbsentFor > 0 && st.LastObservedAt != nil && st.State != StateActive && !now.Before(st.LastObservedAt.Add(rule.AbsentFor)) {
			st.State = StateActive
			st.ActiveSince = &now
			st.PendingSince = nil
			st.ClearSince = nil
			st.DueAt = nil
			st.TransitionSeq++
			return []string{EventConditionStarted}
		}
		// Duration `for` expiration.
		if st.State == StatePending && st.PendingSince != nil && rule.For > 0 && !now.Before(st.PendingSince.Add(rule.For)) {
			st.State = StateActive
			st.ActiveSince = &now
			st.PendingSince = nil
			st.ClearSince = nil
			st.DueAt = nil
			st.TransitionSeq++
			return []string{EventConditionStarted}
		}
		// Hysteresis `clearFor` expiration.
		if st.State == StateActive && st.ClearSince != nil && rule.ClearFor > 0 && !now.Before(st.ClearSince.Add(rule.ClearFor)) {
			st.State = StateInactive
			st.ActiveSince = nil
			st.ClearSince = nil
			st.DueAt = nil
			st.TransitionSeq++
			return []string{EventConditionEnded}
		}
		return nil
	}

	// Absence rule reset upon valid observation.
	if rule.AbsentFor > 0 && rule.DecisionName == "" {
		nextDue := now.Add(rule.AbsentFor)
		if st.State == StateActive {
			st.State = StateInactive
			st.ActiveSince = nil
			st.TransitionSeq++
			events = append(events, EventConditionEnded)
		}
		st.DueAt = &nextDue
		return events
	}

	// Event-based rule emits discrete ConditionStarted per hit (or window threshold).
	if rule.effectiveMode() == RuleModeEvent {
		if matched {
			if rule.Window > 0 {
				hits := pruneWindow(append(st.WindowHits, now), now, rule.Window, rule.effectiveWindowKind())
				st.WindowHits = hits
				if len(hits) >= rule.MinOccurrences {
					st.TransitionSeq++
					st.WindowHits = nil
					events = append(events, EventConditionStarted)
				}
			} else {
				st.TransitionSeq++
				events = append(events, EventConditionStarted)
			}
		}
		return events
	}

	// Window count rule (state-based).
	if rule.Window > 0 {
		if matched {
			st.WindowHits = pruneWindow(append(st.WindowHits, now), now, rule.Window, rule.effectiveWindowKind())
		} else {
			st.WindowHits = pruneWindow(st.WindowHits, now, rule.Window, rule.effectiveWindowKind())
		}
		if len(st.WindowHits) >= rule.MinOccurrences {
			if st.State != StateActive {
				st.State = StateActive
				st.ActiveSince = &now
				st.ClearSince = nil
				st.DueAt = nil
				st.TransitionSeq++
				events = append(events, EventConditionStarted)
			}
			return events
		}
		if st.State == StateActive && cleared {
			return beginOrFinishClear(st, rule, now)
		}
		if st.State == StateActive && !cleared {
			st.ClearSince = nil
			st.DueAt = nil
		}
		return events
	}

	// Standard state-based / duration `for` / clear hysteresis.
	if matched {
		st.ClearSince = nil
		if st.State == StateActive {
			st.DueAt = nil
			return events
		}
		if rule.For <= 0 {
			st.State = StateActive
			st.ActiveSince = &now
			st.PendingSince = nil
			st.DueAt = nil
			st.TransitionSeq++
			return append(events, EventConditionStarted)
		}
		if st.State != StatePending {
			st.State = StatePending
			st.PendingSince = &now
			due := now.Add(rule.For)
			st.DueAt = &due
		} else if st.PendingSince != nil && !now.Before(st.PendingSince.Add(rule.For)) {
			st.State = StateActive
			st.ActiveSince = &now
			st.PendingSince = nil
			st.DueAt = nil
			st.TransitionSeq++
			events = append(events, EventConditionStarted)
		}
		return events
	}

	// Not matched.
	if st.State == StatePending {
		st.State = StateInactive
		st.PendingSince = nil
		st.DueAt = nil
		return events
	}
	if st.State == StateActive && cleared {
		return beginOrFinishClear(st, rule, now)
	}
	if st.State == StateActive && !cleared {
		st.ClearSince = nil
		st.DueAt = nil
	}
	return events
}

func beginOrFinishClear(st *SubjectState, rule RuleSpec, now time.Time) []string {
	if rule.ClearFor <= 0 {
		st.State = StateInactive
		st.ActiveSince = nil
		st.ClearSince = nil
		st.DueAt = nil
		st.TransitionSeq++
		return []string{EventConditionEnded}
	}
	if st.ClearSince == nil {
		st.ClearSince = &now
		due := now.Add(rule.ClearFor)
		st.DueAt = &due
		return nil
	}
	if !now.Before(st.ClearSince.Add(rule.ClearFor)) {
		st.State = StateInactive
		st.ActiveSince = nil
		st.ClearSince = nil
		st.DueAt = nil
		st.TransitionSeq++
		return []string{EventConditionEnded}
	}
	return nil
}

func pruneWindow(hits []time.Time, now time.Time, window time.Duration, kind WindowKind) []time.Time {
	var cutoff time.Time
	if kind == WindowFixed {
		cutoff = now.Truncate(window)
	} else {
		cutoff = now.Add(-window)
	}
	kept := hits[:0]
	for _, t := range hits {
		if !t.Before(cutoff) {
			kept = append(kept, t)
		}
	}
	return kept
}

// SimulatedEvent records one event emitted during pure in-memory Simulate.
type SimulatedEvent struct {
	EventType  string
	SubjectKey string
	OccurredAt time.Time
	Seq        int64
}

// SimulationResult returns all transitions produced by Simulate with zero side effects.
type SimulationResult struct {
	Events      []SimulatedEvent
	FinalStates map[string]State
}

// Simulate replays a timeline of observations strictly in memory (zero DB,
// zero locks, zero Outbox) including intermediate DueAt timer expirations.
func Simulate(rule RuleSpec, timeline []Observation, horizon time.Time, evalFn func(obs Observation) (matched, cleared bool, undetermined bool)) (SimulationResult, error) {
	if err := rule.Validate(); err != nil {
		return SimulationResult{}, err
	}
	states := map[string]*SubjectState{}
	var res SimulationResult
	fireDue := func(subj string, upTo time.Time) {
		st := states[subj]
		if st == nil {
			return
		}
		for st.DueAt != nil && !st.DueAt.After(upTo) {
			due := *st.DueAt
			for _, et := range advanceSubject(st, rule, due, false, false, true) {
				res.Events = append(res.Events, SimulatedEvent{EventType: et, SubjectKey: subj, OccurredAt: due, Seq: st.TransitionSeq})
			}
		}
	}
	for _, obs := range timeline {
		ts := obs.EventTime.UTC()
		fireDue(obs.SubjectKey, ts)
		st, ok := states[obs.SubjectKey]
		if !ok {
			st = &SubjectState{RuleID: rule.ID, SubjectKey: obs.SubjectKey, GroupKey: obs.GroupKey, State: StateInactive}
			states[obs.SubjectKey] = st
		}
		var matched, cleared, und bool
		if rule.AbsentFor > 0 && rule.DecisionName == "" {
			cleared = true
		} else if evalFn != nil {
			matched, cleared, und = evalFn(obs)
		}
		if und {
			continue
		}
		st.LastObservedAt = &ts
		for _, et := range advanceSubject(st, rule, ts, matched, cleared, false) {
			res.Events = append(res.Events, SimulatedEvent{EventType: et, SubjectKey: obs.SubjectKey, OccurredAt: ts, Seq: st.TransitionSeq})
		}
	}
	if !horizon.IsZero() {
		for subj := range states {
			fireDue(subj, horizon.UTC())
		}
	}
	res.FinalStates = make(map[string]State, len(states))
	for subj, st := range states {
		res.FinalStates[subj] = st.State
	}
	return res, nil
}
