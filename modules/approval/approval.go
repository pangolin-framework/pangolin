// Package approval implements a thin human-approval governance layer resting
// on modules/workflow without duplicating workflow state machines:
//   - approval_tasks inbox index (pending / delegated / acted / submitted)
//   - Mandatory Maker != Checker penetrating delegation chains
//   - Deduplicated Any / All / Quorum (N-of-M) voting
//   - Snapshot SHA-256 tamper check before final approval
//   - Dynamic add-signer / reassign & mandatory platform/audit recording
package approval

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/modules/workflow"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/platform/audit"
	"github.com/pangolin-framework/pangolin/security/policy"
	"github.com/pangolin-framework/pangolin/security/scope"
)

const (
	// PermissionDelegationManage allows creating approval delegations on behalf
	// of another delegator within the bound scope.
	PermissionDelegationManage = "approval.delegation.manage"
	// PermissionSignerManage allows dynamically adding approvers to a pending
	// approval request within the bound scope.
	PermissionSignerManage = "approval.signer.manage"
)

type QuorumMode string

const (
	QuorumAny    QuorumMode = "any"
	QuorumAll    QuorumMode = "all"
	QuorumCustom QuorumMode = "quorum"
)

var (
	ErrInvalid          = appErr{code: "APPROVAL_INVALID", status: http.StatusBadRequest}
	ErrNotFound         = appErr{code: "APPROVAL_NOT_FOUND", status: http.StatusNotFound}
	ErrSelfApproval     = appErr{code: "APPROVAL_SELF_APPROVAL_DENIED", status: http.StatusForbidden}
	ErrSnapshotMismatch = appErr{code: "APPROVAL_SNAPSHOT_MISMATCH", status: http.StatusConflict}
	ErrDelegationCycle  = appErr{code: "APPROVAL_DELEGATION_CYCLE", status: http.StatusConflict}
	ErrConflict         = appErr{code: "APPROVAL_CONFLICT", status: http.StatusConflict}
)

type appErr struct {
	code   string
	status int
}

func (e appErr) Error() string   { return e.code }
func (e appErr) Code() string    { return e.code }
func (e appErr) HTTPStatus() int { return e.status }

// ComputeSnapshotHash deterministically SHA-256 hashes a canonical JSON snapshot.
func ComputeSnapshotHash(snapshot any) (string, error) {
	raw, err := json.Marshal(snapshot)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:]), nil
}

// Request represents one approval request bound to an immutable snapshot hash.
type Request struct {
	ID                 string             `json:"id"`
	TenantID           string             `json:"tenant_id"`
	ScopeKind          string             `json:"scope_kind"`
	ScopeID            string             `json:"scope_id"`
	WorkflowInstanceID string             `json:"workflow_instance_id,omitempty"`
	ResourceType       string             `json:"resource_type"`
	ResourceID         string             `json:"resource_id"`
	SnapshotHash       string             `json:"snapshot_hash"`
	Maker              scope.PrincipalRef `json:"maker"`
	CurrentStage       string             `json:"current_stage"`
	CurrentStageRound  int64              `json:"current_stage_round,omitempty"`
	QuorumMode         QuorumMode         `json:"quorum_mode"`
	QuorumRequired     int                `json:"quorum_required"`
	Status             string             `json:"status"`
	Version            int64              `json:"version"`
	CreatedAt          time.Time          `json:"created_at"`
	UpdatedAt          time.Time          `json:"updated_at"`
}

// Task represents one approver inbox item.
type Task struct {
	ID              string             `json:"id"`
	TenantID        string             `json:"tenant_id"`
	ScopeKind       string             `json:"scope_kind"`
	ScopeID         string             `json:"scope_id"`
	RequestID       string             `json:"request_id"`
	Stage           string             `json:"stage"`
	StageRound      int64              `json:"stage_round,omitempty"`
	Assignee        scope.PrincipalRef `json:"assignee"`
	State           string             `json:"state"`
	ActedByID       string             `json:"acted_by_id,omitempty"`
	DelegatedFromID string             `json:"delegated_from_id,omitempty"`
	Comment         string             `json:"comment,omitempty"`
	CreatedAt       time.Time          `json:"created_at"`
	ActedAt         *time.Time         `json:"acted_at,omitempty"`
}

// Delegation records a bounded vacation/proxy delegation.
type Delegation struct {
	ID          string    `json:"id"`
	TenantID    string    `json:"tenant_id"`
	ScopeKind   string    `json:"scope_kind"`
	ScopeID     string    `json:"scope_id"`
	DelegatorID string    `json:"delegator_id"`
	DelegateeID string    `json:"delegatee_id"`
	StartsAt    time.Time `json:"starts_at"`
	EndsAt      time.Time `json:"ends_at"`
	Revoked     bool      `json:"revoked"`
	CreatedAt   time.Time `json:"created_at"`
}

// Store persists approval requests, tasks, and delegations.
type Store interface {
	InsertRequest(ctx context.Context, req Request) error
	GetRequest(ctx context.Context, id string) (Request, bool, error)
	UpdateRequestStatus(ctx context.Context, id, status string, expectedVersion int64, updatedAt time.Time) error
	InsertTask(ctx context.Context, task Task) error
	GetTask(ctx context.Context, id string) (Task, bool, error)
	ListTasksByRequestStage(ctx context.Context, requestID, stage string) ([]Task, error)
	ListPendingTasksForAssignee(ctx context.Context, assignee scope.PrincipalRef, limit int) ([]Task, error)
	CompleteTask(ctx context.Context, id, state, actedByID, delegatedFromID, comment string, actedAt time.Time) error
	CancelPendingTasks(ctx context.Context, requestID, stage string, actedAt time.Time) error
	InsertDelegation(ctx context.Context, d Delegation) error
	ListActiveDelegations(ctx context.Context, at time.Time) ([]Delegation, error)
}

// SubmitRequest opens an approval request and assigns stage approver tasks.
type SubmitRequest struct {
	WorkflowInstanceID string
	ResourceType       string
	ResourceID         string
	Snapshot           any
	Stage              string
	Assignees          []scope.PrincipalRef
	QuorumMode         QuorumMode
	QuorumRequired     int
}

// TaskAdminStore is optionally implemented by stores supporting task reassignment
// and returning an approval request to a prior stage.
type TaskAdminStore interface {
	ReassignTask(ctx context.Context, id string, newAssignee scope.PrincipalRef, comment string) error
	UpdateRequestStage(ctx context.Context, id, stage string, expectedVersion int64, updatedAt time.Time) error
}

// StageRoundStore is optionally implemented by stores supporting per-round
// stage task isolation and atomic quorum threshold updates.
type StageRoundStore interface {
	UpdateRequestStageRound(ctx context.Context, id, stage string, stageRound int64, quorumRequired int, expectedVersion int64, updatedAt time.Time) error
	UpdateRequestQuorum(ctx context.Context, id string, quorumRequired int, expectedVersion int64, updatedAt time.Time) error
	ListTasksByRequestStageRound(ctx context.Context, requestID, stage string, stageRound int64) ([]Task, error)
}

// Service coordinates approval submission, anti-self-approval, quorum tallying,
// delegation cycle checks, snapshot tamper checks, and workflow event emission.
type Service struct {
	store    Store
	wf       workflow.Runtime
	auditRec audit.Recorder
	hasAudit bool
	authz    policy.Authorizer
	clock    clock.Clock
}

type Option func(*Service)

func WithClock(c clock.Clock) Option {
	return func(s *Service) {
		if c != nil {
			s.clock = c
		}
	}
}

func WithWorkflowRuntime(rt workflow.Runtime) Option {
	return func(s *Service) { s.wf = rt }
}

func WithAuditRecorder(rec audit.Recorder) Option {
	return func(s *Service) {
		s.auditRec = rec
		s.hasAudit = true
	}
}

// WithAuthorizer wires the policy.Authorizer used for approval governance
// operations (PermissionDelegationManage and PermissionSignerManage).
func WithAuthorizer(auth policy.Authorizer) Option {
	return func(s *Service) { s.authz = auth }
}

// WithDelegationAuthorizer allows principals holding PermissionDelegationManage
// to create delegations on behalf of another delegator within the bound scope.
func WithDelegationAuthorizer(auth policy.Authorizer) Option {
	return func(s *Service) { s.authz = auth }
}

func NewService(store Store, opts ...Option) (*Service, error) {
	if store == nil {
		return nil, ErrInvalid
	}
	s := &Service{store: store}
	for _, opt := range opts {
		if opt != nil {
			opt(s)
		}
	}
	s.clock = clock.Effective(s.clock)
	return s, nil
}

func (s *Service) now() time.Time { return clock.Effective(s.clock).Now().UTC() }

// CreateDelegation creates a bounded delegation after verifying zero cycles.
func (s *Service) CreateDelegation(ctx context.Context, delegatorID, delegateeID string, startsAt, endsAt time.Time) (Delegation, error) {
	delegatorID = strings.TrimSpace(delegatorID)
	delegateeID = strings.TrimSpace(delegateeID)
	if delegatorID == "" || delegateeID == "" || delegatorID == delegateeID || !endsAt.After(startsAt) {
		return Delegation{}, ErrInvalid
	}
	b, ok := scope.Current(ctx)
	if !ok {
		return Delegation{}, scope.ErrDenied
	}
	if err := uow.Check(ctx, true); err != nil {
		return Delegation{}, err
	}
	authorized := b.Principal.ID == delegatorID
	if !authorized && s.authz != nil {
		authorized = policy.Require(ctx, s.authz, PermissionDelegationManage, nil) == nil
	}
	// Fail closed before reading active delegations for unrelated third parties (prevents graph probing).
	if !authorized && b.Principal.ID != delegateeID {
		return Delegation{}, scope.ErrDenied
	}
	active, err := s.store.ListActiveDelegations(ctx, startsAt)
	if err != nil {
		return Delegation{}, err
	}
	// Cycle check: ensure delegatee does not transitively delegate back to delegator.
	visited := map[string]bool{}
	queue := []string{delegateeID}
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		if cur == delegatorID {
			return Delegation{}, ErrDelegationCycle
		}
		if visited[cur] {
			continue
		}
		visited[cur] = true
		for _, d := range active {
			if d.DelegatorID == cur {
				queue = append(queue, d.DelegateeID)
			}
		}
	}
	if !authorized {
		return Delegation{}, scope.ErrDenied
	}
	del := Delegation{
		ID:          "del_" + rand.Text(),
		TenantID:    b.Ref.TenantID,
		ScopeKind:   b.Ref.Kind,
		ScopeID:     b.Ref.ID,
		DelegatorID: delegatorID,
		DelegateeID: delegateeID,
		StartsAt:    startsAt.UTC(),
		EndsAt:      endsAt.UTC(),
		CreatedAt:   s.now(),
	}
	if err := s.store.InsertDelegation(ctx, del); err != nil {
		return Delegation{}, err
	}
	return del, nil
}

// Submit opens a pending approval request and creates deduplicated assignee tasks.
func (s *Service) Submit(ctx context.Context, req SubmitRequest) (Request, []Task, error) {
	if strings.TrimSpace(req.ResourceType) == "" || strings.TrimSpace(req.ResourceID) == "" || len(req.Assignees) == 0 {
		return Request{}, nil, ErrInvalid
	}
	b, ok := scope.Current(ctx)
	if !ok {
		return Request{}, nil, scope.ErrDenied
	}
	if err := uow.Check(ctx, true); err != nil {
		return Request{}, nil, err
	}
	hash, err := ComputeSnapshotHash(req.Snapshot)
	if err != nil {
		return Request{}, nil, err
	}
	seen := map[scope.PrincipalRef]bool{}
	validAssignees := make([]scope.PrincipalRef, 0, len(req.Assignees))
	for _, a := range req.Assignees {
		if a.ID == "" || seen[a] {
			continue
		}
		seen[a] = true
		validAssignees = append(validAssignees, a)
	}
	if len(validAssignees) == 0 {
		return Request{}, nil, ErrInvalid
	}
	mode := req.QuorumMode
	if mode == "" {
		mode = QuorumAny
	}
	reqCount := req.QuorumRequired
	switch mode {
	case QuorumAny:
		reqCount = 1
	case QuorumAll:
		reqCount = len(validAssignees)
	case QuorumCustom:
		if reqCount < 1 || reqCount > len(validAssignees) {
			return Request{}, nil, ErrInvalid
		}
	default:
		return Request{}, nil, ErrInvalid
	}
	stage := strings.TrimSpace(req.Stage)
	if stage == "" {
		stage = "default"
	}
	now := s.now()
	ar := Request{
		ID:                 "apr_" + rand.Text(),
		TenantID:           b.Ref.TenantID,
		ScopeKind:          b.Ref.Kind,
		ScopeID:            b.Ref.ID,
		WorkflowInstanceID: strings.TrimSpace(req.WorkflowInstanceID),
		ResourceType:       strings.TrimSpace(req.ResourceType),
		ResourceID:         strings.TrimSpace(req.ResourceID),
		SnapshotHash:       hash,
		Maker:              b.Principal,
		CurrentStage:       stage,
		CurrentStageRound:  1,
		QuorumMode:         mode,
		QuorumRequired:     reqCount,
		Status:             "pending",
		Version:            1,
		CreatedAt:          now,
		UpdatedAt:          now,
	}
	if err := s.store.InsertRequest(ctx, ar); err != nil {
		return Request{}, nil, err
	}
	tasks := make([]Task, 0, len(validAssignees))
	for _, a := range validAssignees {
		t := Task{
			ID:         "apt_" + rand.Text(),
			TenantID:   b.Ref.TenantID,
			ScopeKind:  b.Ref.Kind,
			ScopeID:    b.Ref.ID,
			RequestID:  ar.ID,
			Stage:      stage,
			StageRound: 1,
			Assignee:   a,
			State:      "pending",
			CreatedAt:  now,
		}
		if err := s.store.InsertTask(ctx, t); err != nil {
			return Request{}, nil, err
		}
		tasks = append(tasks, t)
	}
	return ar, tasks, nil
}

func (s *Service) listCurrentRoundTasks(ctx context.Context, req Request) ([]Task, error) {
	if srs, ok := s.store.(StageRoundStore); ok && req.CurrentStageRound > 0 {
		return srs.ListTasksByRequestStageRound(ctx, req.ID, req.CurrentStage, req.CurrentStageRound)
	}
	all, err := s.store.ListTasksByRequestStage(ctx, req.ID, req.CurrentStage)
	if err != nil || req.CurrentStageRound <= 0 {
		return all, err
	}
	filtered := make([]Task, 0, len(all))
	for _, t := range all {
		if t.StageRound == 0 || t.StageRound == req.CurrentStageRound {
			filtered = append(filtered, t)
		}
	}
	return filtered, nil
}

// Decide records an approve/reject vote, enforcing Maker != Checker even
// through proxy delegation chains, checking snapshot hash integrity, tallying
// deduplicated quorum votes, writing mandatory audit, and signaling workflow.
func (s *Service) Decide(ctx context.Context, taskID string, approve bool, currentSnapshot any, comment string) (Request, error) {
	b, ok := scope.Current(ctx)
	if !ok {
		return Request{}, scope.ErrDenied
	}
	if err := uow.Check(ctx, true); err != nil {
		return Request{}, err
	}
	task, found, err := s.store.GetTask(ctx, taskID)
	if err != nil || !found {
		return Request{}, ErrNotFound
	}
	if task.State != "pending" {
		return Request{}, ErrConflict
	}
	req, found, err := s.store.GetRequest(ctx, task.RequestID)
	if err != nil || !found {
		return Request{}, ErrNotFound
	}
	if req.Status != "pending" {
		return Request{}, ErrConflict
	}
	if task.Stage != req.CurrentStage || (req.CurrentStageRound > 0 && task.StageRound > 0 && task.StageRound != req.CurrentStageRound) {
		return Request{}, ErrConflict
	}

	// Verify caller is assignee or an active delegatee of assignee.
	delegatedFrom := ""
	if b.Principal != task.Assignee {
		active, err := s.store.ListActiveDelegations(ctx, s.now())
		if err != nil {
			return Request{}, err
		}
		if !isDelegatedFor(active, task.Assignee.ID, b.Principal.ID) {
			return Request{}, scope.ErrDenied
		}
		delegatedFrom = task.Assignee.ID
	}

	// Mandatory Maker != Checker penetrating delegation chain!
	if b.Principal.ID == req.Maker.ID || task.Assignee.ID == req.Maker.ID {
		return Request{}, ErrSelfApproval
	}

	// Verify snapshot hash integrity before approving (nil snapshot rejected).
	if approve {
		if currentSnapshot == nil {
			return Request{}, ErrSnapshotMismatch
		}
		curHash, err := ComputeSnapshotHash(currentSnapshot)
		if err != nil {
			return Request{}, err
		}
		if curHash != req.SnapshotHash {
			return Request{}, ErrSnapshotMismatch
		}
	}

	now := s.now()
	state := "rejected"
	if approve {
		state = "approved"
	}
	if err := s.store.CompleteTask(ctx, task.ID, state, b.Principal.ID, delegatedFrom, comment, now); err != nil {
		return Request{}, err
	}

	// Tally deduplicated votes across the current stage round only.
	stageTasks, err := s.listCurrentRoundTasks(ctx, req)
	if err != nil {
		return Request{}, err
	}
	approvedBy := map[string]bool{}
	rejectedBy := map[string]bool{}
	pendingCount := 0
	// A Store wrapper need not expose StageRoundStore. The active task set
	// remains authoritative even when AddSigner cannot persist a new threshold.
	if req.QuorumMode == QuorumAll {
		req.QuorumRequired = 0
		for _, st := range stageTasks {
			if st.State != "cancelled" {
				req.QuorumRequired++
			}
		}
		if req.QuorumRequired == 0 {
			return Request{}, ErrConflict
		}
	}
	for _, st := range stageTasks {
		switch st.State {
		case "approved":
			voter := st.ActedByID
			if voter == "" {
				voter = st.Assignee.ID
			}
			approvedBy[voter] = true
		case "rejected":
			voter := st.ActedByID
			if voter == "" {
				voter = st.Assignee.ID
			}
			rejectedBy[voter] = true
		case "pending":
			pendingCount++
		}
	}

	outcome := "pending"
	if len(approvedBy) >= req.QuorumRequired && (req.QuorumMode != QuorumAll || (pendingCount == 0 && len(rejectedBy) == 0)) {
		outcome = "approved"
	} else if len(approvedBy)+pendingCount < req.QuorumRequired || (req.QuorumMode == QuorumAll && len(rejectedBy) > 0) {
		outcome = "rejected"
	}

	if outcome != "pending" {
		if err := s.store.UpdateRequestStatus(ctx, req.ID, outcome, req.Version, now); err != nil {
			return Request{}, err
		}
		if err := s.store.CancelPendingTasks(ctx, req.ID, task.Stage, now); err != nil {
			return Request{}, err
		}
		req.Status = outcome
		req.Version++
		req.UpdatedAt = now
		if s.hasAudit {
			rec := s.auditRec
			rec.Clock = s.clock
			if err := rec.Record(ctx, audit.Record{
				Action:   "approval." + outcome,
				Resource: req.ResourceType + ":" + req.ResourceID,
				Result:   outcome,
				Trace:    req.ID,
			}); err != nil {
				return Request{}, errors.Join(ErrConflict, err)
			}
		}
		if s.wf != nil && req.WorkflowInstanceID != "" {
			if _, err := s.wf.PublishEvent(ctx, "approval."+outcome, req.ID, map[string]string{
				"request_id": req.ID,
				"outcome":    outcome,
			}); err != nil {
				return Request{}, err
			}
		}
	}
	return req, nil
}

// AddSigner dynamically appends an approver task to an active pending stage.
// Requires either PermissionSignerManage or being a current pending assignee
// (or active non-maker delegatee thereof), updates QuorumAll thresholds
// atomically, and records an audit entry when configured.
func (s *Service) AddSigner(ctx context.Context, requestID string, assignee scope.PrincipalRef) (Task, error) {
	if assignee.ID == "" {
		return Task{}, ErrInvalid
	}
	b, ok := scope.Current(ctx)
	if !ok {
		return Task{}, scope.ErrDenied
	}
	if err := uow.Check(ctx, true); err != nil {
		return Task{}, err
	}
	req, found, err := s.store.GetRequest(ctx, requestID)
	if err != nil || !found || req.Status != "pending" {
		return Task{}, ErrNotFound
	}
	currentTasks, err := s.listCurrentRoundTasks(ctx, req)
	if err != nil {
		return Task{}, err
	}
	authorized := s.authz != nil && policy.Require(ctx, s.authz, PermissionSignerManage, nil) == nil
	if !authorized && b.Principal.ID != req.Maker.ID {
		for _, st := range currentTasks {
			if st.State == "pending" && st.Assignee == b.Principal {
				authorized = true
				break
			}
		}
		if !authorized {
			active, dErr := s.store.ListActiveDelegations(ctx, s.now())
			if dErr != nil {
				return Task{}, dErr
			}
			for _, st := range currentTasks {
				if st.State == "pending" && st.Assignee.ID != req.Maker.ID && isDelegatedFor(active, st.Assignee.ID, b.Principal.ID) {
					authorized = true
					break
				}
			}
		}
	}
	if !authorized {
		return Task{}, scope.ErrDenied
	}
	if assignee.ID == req.Maker.ID {
		return Task{}, ErrSelfApproval
	}
	activeCount := 0
	for _, st := range currentTasks {
		if st.State == "cancelled" {
			continue
		}
		if st.Assignee == assignee {
			return Task{}, ErrConflict
		}
		activeCount++
	}
	round := req.CurrentStageRound
	if round <= 0 {
		round = 1
	}
	now := s.now()
	t := Task{
		ID:         "apt_" + rand.Text(),
		TenantID:   b.Ref.TenantID,
		ScopeKind:  b.Ref.Kind,
		ScopeID:    b.Ref.ID,
		RequestID:  req.ID,
		Stage:      req.CurrentStage,
		StageRound: round,
		Assignee:   assignee,
		State:      "pending",
		CreatedAt:  now,
	}
	if req.QuorumMode == QuorumAll {
		if srs, ok := s.store.(StageRoundStore); ok {
			if err := srs.UpdateRequestQuorum(ctx, req.ID, activeCount+1, req.Version, now); err != nil {
				return Task{}, err
			}
		}
	}
	if err := s.store.InsertTask(ctx, t); err != nil {
		return Task{}, err
	}
	if s.hasAudit {
		rec := s.auditRec
		rec.Clock = s.clock
		if err := rec.Record(ctx, audit.Record{
			Action:   "approval.signer_added",
			Resource: req.ResourceType + ":" + req.ResourceID,
			Result:   "added",
			Trace:    req.ID,
		}); err != nil {
			return Task{}, errors.Join(ErrConflict, err)
		}
	}
	return t, nil
}

func (s *Service) ListInbox(ctx context.Context, assignee scope.PrincipalRef, limit int) ([]Task, error) {
	return s.store.ListPendingTasksForAssignee(ctx, assignee, limit)
}

// Reassign moves a pending task to another assignee while preserving Maker != Checker.
func (s *Service) Reassign(ctx context.Context, taskID string, newAssignee scope.PrincipalRef, comment string) (Task, error) {
	if strings.TrimSpace(taskID) == "" || newAssignee.ID == "" {
		return Task{}, ErrInvalid
	}
	b, ok := scope.Current(ctx)
	if !ok {
		return Task{}, scope.ErrDenied
	}
	if err := uow.Check(ctx, true); err != nil {
		return Task{}, err
	}
	ts, ok := s.store.(TaskAdminStore)
	if !ok {
		return Task{}, ErrInvalid
	}
	task, found, err := s.store.GetTask(ctx, taskID)
	if err != nil || !found {
		return Task{}, ErrNotFound
	}
	if task.State != "pending" {
		return Task{}, ErrConflict
	}
	req, found, err := s.store.GetRequest(ctx, task.RequestID)
	if err != nil || !found {
		return Task{}, ErrNotFound
	}
	if req.Status != "pending" {
		return Task{}, ErrConflict
	}
	if task.Stage != req.CurrentStage || (req.CurrentStageRound > 0 && task.StageRound > 0 && task.StageRound != req.CurrentStageRound) {
		return Task{}, ErrConflict
	}
	if b.Principal != task.Assignee {
		active, err := s.store.ListActiveDelegations(ctx, s.now())
		if err != nil {
			return Task{}, err
		}
		if !isDelegatedFor(active, task.Assignee.ID, b.Principal.ID) {
			return Task{}, scope.ErrDenied
		}
	}
	if b.Principal.ID == req.Maker.ID || task.Assignee.ID == req.Maker.ID || newAssignee.ID == req.Maker.ID {
		return Task{}, ErrSelfApproval
	}
	currentTasks, err := s.listCurrentRoundTasks(ctx, req)
	if err != nil {
		return Task{}, err
	}
	for _, st := range currentTasks {
		if st.ID != task.ID && st.State != "cancelled" && st.Assignee.ID == newAssignee.ID {
			return Task{}, ErrConflict
		}
	}
	if err := ts.ReassignTask(ctx, task.ID, newAssignee, comment); err != nil {
		return Task{}, err
	}
	task.Assignee = newAssignee
	task.Comment = comment
	if s.hasAudit {
		rec := s.auditRec
		rec.Clock = s.clock
		if err := rec.Record(ctx, audit.Record{
			Action:   "approval.reassigned",
			Resource: req.ResourceType + ":" + req.ResourceID,
			Result:   "reassigned",
			Trace:    req.ID,
		}); err != nil {
			return Task{}, errors.Join(ErrConflict, err)
		}
	}
	return task, nil
}

// ReturnToStage cancels pending tasks in the current stage, moves the request
// back to targetStage, and creates deduplicated pending tasks for assignees.
func (s *Service) ReturnToStage(ctx context.Context, taskID, targetStage string, assignees []scope.PrincipalRef, comment string) (Request, []Task, error) {
	targetStage = strings.TrimSpace(targetStage)
	if strings.TrimSpace(taskID) == "" || targetStage == "" || len(assignees) == 0 {
		return Request{}, nil, ErrInvalid
	}
	b, ok := scope.Current(ctx)
	if !ok {
		return Request{}, nil, scope.ErrDenied
	}
	if err := uow.Check(ctx, true); err != nil {
		return Request{}, nil, err
	}
	ts, ok := s.store.(TaskAdminStore)
	if !ok {
		return Request{}, nil, ErrInvalid
	}
	task, found, err := s.store.GetTask(ctx, taskID)
	if err != nil || !found {
		return Request{}, nil, ErrNotFound
	}
	if task.State != "pending" {
		return Request{}, nil, ErrConflict
	}
	req, found, err := s.store.GetRequest(ctx, task.RequestID)
	if err != nil || !found {
		return Request{}, nil, ErrNotFound
	}
	if req.Status != "pending" {
		return Request{}, nil, ErrConflict
	}
	if task.Stage != req.CurrentStage || (req.CurrentStageRound > 0 && task.StageRound > 0 && task.StageRound != req.CurrentStageRound) {
		return Request{}, nil, ErrConflict
	}
	if b.Principal != task.Assignee {
		active, err := s.store.ListActiveDelegations(ctx, s.now())
		if err != nil {
			return Request{}, nil, err
		}
		if !isDelegatedFor(active, task.Assignee.ID, b.Principal.ID) {
			return Request{}, nil, scope.ErrDenied
		}
	}
	if b.Principal.ID == req.Maker.ID || task.Assignee.ID == req.Maker.ID {
		return Request{}, nil, ErrSelfApproval
	}
	seen := map[scope.PrincipalRef]bool{}
	var validAssignees []scope.PrincipalRef
	for _, a := range assignees {
		if a.ID == "" || seen[a] {
			continue
		}
		seen[a] = true
		validAssignees = append(validAssignees, a)
	}
	if len(validAssignees) == 0 {
		return Request{}, nil, ErrInvalid
	}
	nextRound := req.CurrentStageRound + 1
	if req.CurrentStageRound <= 0 {
		nextRound = 2
	}
	nextQuorum := req.QuorumRequired
	switch req.QuorumMode {
	case QuorumAny:
		nextQuorum = 1
	case QuorumAll:
		nextQuorum = len(validAssignees)
	case QuorumCustom:
		if len(validAssignees) < req.QuorumRequired {
			return Request{}, nil, ErrInvalid
		}
	}
	now := s.now()
	if srs, ok := s.store.(StageRoundStore); ok {
		if err := srs.UpdateRequestStageRound(ctx, req.ID, targetStage, nextRound, nextQuorum, req.Version, now); err != nil {
			return Request{}, nil, err
		}
	} else if err := ts.UpdateRequestStage(ctx, req.ID, targetStage, req.Version, now); err != nil {
		return Request{}, nil, err
	}
	if err := s.store.CancelPendingTasks(ctx, req.ID, task.Stage, now); err != nil {
		return Request{}, nil, err
	}
	req.CurrentStage = targetStage
	req.CurrentStageRound = nextRound
	req.QuorumRequired = nextQuorum
	req.Version++
	req.UpdatedAt = now
	newTasks := make([]Task, 0, len(validAssignees))
	for _, a := range validAssignees {
		nt := Task{
			ID:         "apt_" + rand.Text(),
			TenantID:   b.Ref.TenantID,
			ScopeKind:  b.Ref.Kind,
			ScopeID:    b.Ref.ID,
			RequestID:  req.ID,
			Stage:      targetStage,
			StageRound: nextRound,
			Assignee:   a,
			State:      "pending",
			Comment:    comment,
			CreatedAt:  now,
		}
		if err := s.store.InsertTask(ctx, nt); err != nil {
			return Request{}, nil, err
		}
		newTasks = append(newTasks, nt)
	}
	if s.hasAudit {
		rec := s.auditRec
		rec.Clock = s.clock
		if err := rec.Record(ctx, audit.Record{
			Action:   "approval.returned",
			Resource: req.ResourceType + ":" + req.ResourceID,
			Result:   "returned",
			Trace:    req.ID,
		}); err != nil {
			return Request{}, nil, errors.Join(ErrConflict, err)
		}
	}
	if s.wf != nil && req.WorkflowInstanceID != "" {
		if _, err := s.wf.PublishEvent(ctx, "approval.returned", req.ID, map[string]string{
			"request_id": req.ID,
			"stage":      targetStage,
		}); err != nil {
			return Request{}, nil, err
		}
	}
	return req, newTasks, nil
}

func isDelegatedFor(active []Delegation, delegatorID, targetDelegateeID string) bool {
	visited := map[string]bool{}
	queue := []string{delegatorID}
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		if visited[cur] {
			continue
		}
		visited[cur] = true
		for _, d := range active {
			if d.DelegatorID == cur {
				if d.DelegateeID == targetDelegateeID {
					return true
				}
				queue = append(queue, d.DelegateeID)
			}
		}
	}
	return false
}
