// Package stateful implements a cross-time stateful condition engine on top
// of modules/decisions supporting all 8 enterprise rule classes: state-based,
// event-based, duration (for), absence (absentFor), window count, group
// correlation (groupBy + minSubjects with lock-serialized SELECT COUNT(*)
// recomputation), clear hysteresis (clear / clearFor), and composite rules.
package stateful

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/pangolin-framework/pangolin/domain"
	"github.com/pangolin-framework/pangolin/modules/decisions"
	"github.com/pangolin-framework/pangolin/security/scope"
)

var (
	ErrInvalid  = errors.New("STATEFUL_INVALID")
	ErrNotFound = errors.New("STATEFUL_NOT_FOUND")
	ErrConflict = errors.New("STATEFUL_CONFLICT")
)

const (
	EventConditionStarted = "decisions.condition.started"
	EventConditionEnded   = "decisions.condition.ended"
)

// State is the fixed three-state lifecycle of every subject or group monitor.
type State string

const (
	StateInactive State = "inactive"
	StatePending  State = "pending"
	StateActive   State = "active"
)

// TimeMode chooses processing-time (injected clock) or watermarked event-time.
type TimeMode string

const (
	TimeModeProcessing TimeMode = "processing"
	TimeModeEvent      TimeMode = "event"
)

// RuleMode distinguishes continuous state tracking from discrete event hits.
type RuleMode string

const (
	RuleModeState RuleMode = "state"
	RuleModeEvent RuleMode = "event"
)

// WindowKind selects sliding or fixed tumbling occurrence windows.
type WindowKind string

const (
	WindowSliding WindowKind = "sliding"
	WindowFixed   WindowKind = "fixed"
)

// RuleSpec configures one orthogonal stateful condition rule.
type RuleSpec struct {
	ID                string
	DecisionName      string
	Mode              RuleMode
	For               time.Duration
	AbsentFor         time.Duration
	Window            time.Duration
	WindowKind        WindowKind
	MinOccurrences    int
	GroupBy           string
	MinSubjects       int
	ClearDecisionName string
	ClearFor          time.Duration
	TimeMode          TimeMode
	WatermarkLag      time.Duration
}

// Validate verifies rule configuration bounds.
func (r RuleSpec) Validate() error {
	if strings.TrimSpace(r.ID) == "" {
		return ErrInvalid
	}
	if r.AbsentFor <= 0 && !decisions.ValidDottedName(r.DecisionName) {
		return ErrInvalid
	}
	if r.ClearDecisionName != "" && !decisions.ValidDottedName(r.ClearDecisionName) {
		return ErrInvalid
	}
	if r.For < 0 || r.AbsentFor < 0 || r.Window < 0 || r.ClearFor < 0 || r.WatermarkLag < 0 {
		return ErrInvalid
	}
	if r.MinOccurrences < 0 || r.MinSubjects < 0 {
		return ErrInvalid
	}
	if r.Window > 0 && r.MinOccurrences == 0 {
		return ErrInvalid
	}
	if r.GroupBy != "" && r.MinSubjects <= 0 {
		return ErrInvalid
	}
	switch r.effectiveMode() {
	case RuleModeState, RuleModeEvent:
	default:
		return ErrInvalid
	}
	switch r.effectiveTimeMode() {
	case TimeModeProcessing, TimeModeEvent:
	default:
		return ErrInvalid
	}
	switch r.effectiveWindowKind() {
	case WindowSliding, WindowFixed:
	default:
		return ErrInvalid
	}
	return nil
}

func (r RuleSpec) effectiveMode() RuleMode {
	if r.Mode == "" {
		return RuleModeState
	}
	return r.Mode
}

func (r RuleSpec) effectiveTimeMode() TimeMode {
	if r.TimeMode == "" {
		return TimeModeProcessing
	}
	return r.TimeMode
}

func (r RuleSpec) effectiveWindowKind() WindowKind {
	if r.WindowKind == "" {
		return WindowSliding
	}
	return r.WindowKind
}

func (r RuleSpec) isGrouped() bool {
	return strings.TrimSpace(r.GroupBy) != "" && r.MinSubjects > 0
}

// Observation carries one timestamped input event for a rule + subject.
type Observation struct {
	RuleID     string
	SubjectKey string
	GroupKey   string
	Input      json.RawMessage
	EventTime  time.Time
}

// ConditionEvent is written to Outbox atomically inside the updating UOW with
// a deterministic IdempotencyKey derived from transition_seq.
type ConditionEvent struct {
	EventType      string         `json:"event_type"`
	IdempotencyKey string         `json:"idempotency_key"`
	TenantID       string         `json:"tenant_id"`
	Scope          scope.ScopeRef `json:"scope"`
	RuleID         string         `json:"rule_id"`
	ScopeKey       string         `json:"scope_key"`
	IsGroup        bool           `json:"is_group"`
	ActiveCount    int64          `json:"active_count,omitempty"`
	TransitionSeq  int64          `json:"transition_seq"`
	OccurredAt     time.Time      `json:"occurred_at"`
	DecisionID     string         `json:"decision_id,omitempty"`
}

// SubjectActiveChanged is emitted via events/local inside Stage 1's root UOW
// so Stage 2 recomputes group COUNT(*) inside the group lock.
type SubjectActiveChanged struct {
	TenantID   string
	Scope      scope.ScopeRef
	RuleID     string
	GroupKey   string
	OccurredAt time.Time
	DecisionID string
}

// SubjectState persists one monitored subject's state machine snapshot.
type SubjectState struct {
	TenantID             string
	ScopeKind            string
	ScopeID              string
	RuleID               string
	SubjectKey           string
	GroupKey             string
	State                State
	PendingSince         *time.Time
	ClearSince           *time.Time
	ActiveSince          *time.Time
	LastObservedAt       *time.Time
	LastEventTime        *time.Time
	WindowHits           []time.Time
	DueAt                *time.Time
	TransitionSeq        int64
	LastDecisionID       string
	LastUndeterminedCode decisions.UndeterminedCode
	LastEvaluatedAt      *time.Time
	domain.Versioned
}

// GroupState persists one group correlation aggregate computed from SELECT COUNT(*).
type GroupState struct {
	TenantID        string
	ScopeKind       string
	ScopeID         string
	RuleID          string
	GroupKey        string
	State           State
	ClearSince      *time.Time
	ActiveCount     int64
	DueAt           *time.Time
	TransitionSeq   int64
	LastEvaluatedAt *time.Time
	domain.Versioned
}

// Store persists SubjectState and GroupState isolated by tenant and scope.
type Store interface {
	GetSubjectState(ctx context.Context, ruleID, subjectKey string) (SubjectState, bool, error)
	UpsertSubjectState(ctx context.Context, st SubjectState, expectedVersion int64) error
	CountActiveSubjects(ctx context.Context, ruleID, groupKey string) (int64, error)
	ListDueSubjects(ctx context.Context, now time.Time, limit int) ([]SubjectState, error)

	GetGroupState(ctx context.Context, ruleID, groupKey string) (GroupState, bool, error)
	UpsertGroupState(ctx context.Context, gs GroupState, expectedVersion int64) error
}

// OutboxEmitter publishes ConditionEvents atomically inside the active UOW.
type OutboxEmitter interface {
	EmitConditionEvent(ctx context.Context, ev ConditionEvent) error
}

// MemoryStore is a concurrency-safe in-memory Store implementing Store.
type MemoryStore struct {
	mu       sync.RWMutex
	subjects map[string]SubjectState
	groups   map[string]GroupState
}

func NewMemoryStore() *MemoryStore {
	return &MemoryStore{
		subjects: map[string]SubjectState{},
		groups:   map[string]GroupState{},
	}
}

func subjKey(ref scope.ScopeRef, ruleID, subjectKey string) string {
	return ref.TenantID + "\x00" + ref.Kind + "\x00" + ref.ID + "\x00" + ruleID + "\x00" + subjectKey
}

func grpKey(ref scope.ScopeRef, ruleID, groupKey string) string {
	return ref.TenantID + "\x00" + ref.Kind + "\x00" + ref.ID + "\x00" + ruleID + "\x00" + groupKey
}

func cloneTimePtr(t *time.Time) *time.Time {
	if t == nil {
		return nil
	}
	v := *t
	return &v
}

func cloneSubject(st SubjectState) SubjectState {
	st.PendingSince = cloneTimePtr(st.PendingSince)
	st.ClearSince = cloneTimePtr(st.ClearSince)
	st.ActiveSince = cloneTimePtr(st.ActiveSince)
	st.LastObservedAt = cloneTimePtr(st.LastObservedAt)
	st.LastEventTime = cloneTimePtr(st.LastEventTime)
	st.DueAt = cloneTimePtr(st.DueAt)
	st.LastEvaluatedAt = cloneTimePtr(st.LastEvaluatedAt)
	st.WindowHits = slices.Clone(st.WindowHits)
	return st
}

func cloneGroup(gs GroupState) GroupState {
	gs.ClearSince = cloneTimePtr(gs.ClearSince)
	gs.DueAt = cloneTimePtr(gs.DueAt)
	gs.LastEvaluatedAt = cloneTimePtr(gs.LastEvaluatedAt)
	return gs
}

func (m *MemoryStore) GetSubjectState(ctx context.Context, ruleID, subjectKey string) (SubjectState, bool, error) {
	b, ok := scope.Current(ctx)
	if !ok {
		return SubjectState{}, false, scope.ErrDenied
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	st, exists := m.subjects[subjKey(b.Ref, ruleID, subjectKey)]
	if !exists {
		return SubjectState{}, false, nil
	}
	return cloneSubject(st), true, nil
}

func (m *MemoryStore) UpsertSubjectState(ctx context.Context, st SubjectState, expectedVersion int64) error {
	b, ok := scope.Current(ctx)
	if !ok {
		return scope.ErrDenied
	}
	k := subjKey(b.Ref, st.RuleID, st.SubjectKey)
	m.mu.Lock()
	defer m.mu.Unlock()
	cur, exists := m.subjects[k]
	if expectedVersion == 0 {
		if exists {
			return ErrConflict
		}
		st.Version = domain.InitialVersion
	} else {
		if !exists || cur.Version != expectedVersion {
			return ErrConflict
		}
		st.Version = expectedVersion + 1
	}
	st.TenantID = b.Ref.TenantID
	st.ScopeKind = b.Ref.Kind
	st.ScopeID = b.Ref.ID
	m.subjects[k] = cloneSubject(st)
	return nil
}

func (m *MemoryStore) CountActiveSubjects(ctx context.Context, ruleID, groupKey string) (int64, error) {
	b, ok := scope.Current(ctx)
	if !ok {
		return 0, scope.ErrDenied
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	var count int64
	for _, st := range m.subjects {
		if st.TenantID == b.Ref.TenantID && st.ScopeKind == b.Ref.Kind && st.ScopeID == b.Ref.ID &&
			st.RuleID == ruleID && st.GroupKey == groupKey && st.State == StateActive {
			count++
		}
	}
	return count, nil
}

func (m *MemoryStore) ListDueSubjects(ctx context.Context, now time.Time, limit int) ([]SubjectState, error) {
	b, ok := scope.Current(ctx)
	if !ok {
		return nil, scope.ErrDenied
	}
	if limit <= 0 {
		limit = 100
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	var out []SubjectState
	for _, st := range m.subjects {
		if st.TenantID != b.Ref.TenantID || st.ScopeKind != b.Ref.Kind || st.ScopeID != b.Ref.ID {
			continue
		}
		if st.DueAt != nil && !st.DueAt.After(now) {
			out = append(out, cloneSubject(st))
		}
	}
	slices.SortFunc(out, func(a, b SubjectState) int {
		return a.DueAt.Compare(*b.DueAt)
	})
	if len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

func (m *MemoryStore) GetGroupState(ctx context.Context, ruleID, groupKey string) (GroupState, bool, error) {
	b, ok := scope.Current(ctx)
	if !ok {
		return GroupState{}, false, scope.ErrDenied
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	gs, exists := m.groups[grpKey(b.Ref, ruleID, groupKey)]
	if !exists {
		return GroupState{}, false, nil
	}
	return cloneGroup(gs), true, nil
}

func (m *MemoryStore) UpsertGroupState(ctx context.Context, gs GroupState, expectedVersion int64) error {
	b, ok := scope.Current(ctx)
	if !ok {
		return scope.ErrDenied
	}
	k := grpKey(b.Ref, gs.RuleID, gs.GroupKey)
	m.mu.Lock()
	defer m.mu.Unlock()
	cur, exists := m.groups[k]
	if expectedVersion == 0 {
		if exists {
			return ErrConflict
		}
		gs.Version = domain.InitialVersion
	} else {
		if !exists || cur.Version != expectedVersion {
			return ErrConflict
		}
		gs.Version = expectedVersion + 1
	}
	gs.TenantID = b.Ref.TenantID
	gs.ScopeKind = b.Ref.Kind
	gs.ScopeID = b.Ref.ID
	m.groups[k] = cloneGroup(gs)
	return nil
}

var _ Store = (*MemoryStore)(nil)
