package aitools

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/persistence/idempotency"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/platform/audit"
	"github.com/pangolin-framework/pangolin/security/keyring"
	"github.com/pangolin-framework/pangolin/security/policy"
	"github.com/pangolin-framework/pangolin/security/scope"
)

// ApprovalStatus represents the lifecycle state of a tool approval record.
type ApprovalStatus string

const (
	ApprovalPending     ApprovalStatus = "Pending"
	ApprovalApproved    ApprovalStatus = "Approved"
	ApprovalRejected    ApprovalStatus = "Rejected"
	ApprovalCancelled   ApprovalStatus = "Cancelled"
	ApprovalExpired     ApprovalStatus = "Expired"
	ApprovalExecuting   ApprovalStatus = "Executing"
	ApprovalSucceeded   ApprovalStatus = "Succeeded"
	ApprovalFailed      ApprovalStatus = "Failed"
	ApprovalUnknown     ApprovalStatus = "Unknown"
	ApprovalInvalidated ApprovalStatus = "Invalidated"
)

// IsTerminal reports whether status cannot transition to any other state.
func (s ApprovalStatus) IsTerminal() bool {
	switch s {
	case ApprovalRejected, ApprovalCancelled, ApprovalExpired, ApprovalInvalidated, ApprovalSucceeded, ApprovalFailed:
		return true
	default:
		return false
	}
}

// ApprovalEvent represents an allowed state-machine stimulus.
type ApprovalEvent string

const (
	EventApprove         ApprovalEvent = "approve"
	EventReject          ApprovalEvent = "reject"
	EventCancel          ApprovalEvent = "cancel"
	EventExpire          ApprovalEvent = "expire"
	EventClaim           ApprovalEvent = "claim"
	EventInvalidate      ApprovalEvent = "invalidate"
	EventCompleteSuccess ApprovalEvent = "complete_success"
	EventCompleteFailure ApprovalEvent = "complete_failure"
	EventMarkUnknown     ApprovalEvent = "mark_unknown"
	EventReconcileOK     ApprovalEvent = "reconcile_succeeded"
	EventReconcileFailed ApprovalEvent = "reconcile_failed"
)

// TransitionApproval is a pure domain state transition function (zero DB, zero I/O).
func TransitionApproval(current ApprovalStatus, event ApprovalEvent, expiresAt, now time.Time) (ApprovalStatus, error) {
	if current.IsTerminal() {
		return "", fmt.Errorf("%w: %s cannot accept %s", ErrApprovalInvalidTransition, current, event)
	}
	expired := !expiresAt.IsZero() && !now.Before(expiresAt)
	switch current {
	case ApprovalPending:
		switch event {
		case EventExpire:
			return ApprovalExpired, nil
		case EventCancel:
			return ApprovalCancelled, nil
		case EventReject:
			return ApprovalRejected, nil
		case EventApprove:
			if expired {
				return "", fmt.Errorf("%w: approval expired before decision", ErrApprovalExpired)
			}
			return ApprovalApproved, nil
		}
	case ApprovalApproved:
		switch event {
		case EventExpire:
			return ApprovalExpired, nil
		case EventInvalidate:
			return ApprovalInvalidated, nil
		case EventClaim:
			if expired {
				return "", fmt.Errorf("%w: approval expired before claim", ErrApprovalExpired)
			}
			return ApprovalExecuting, nil
		}
	case ApprovalExecuting:
		switch event {
		case EventCompleteSuccess:
			return ApprovalSucceeded, nil
		case EventCompleteFailure:
			return ApprovalFailed, nil
		case EventMarkUnknown:
			return ApprovalUnknown, nil
		}
	case ApprovalUnknown:
		switch event {
		case EventReconcileOK:
			return ApprovalSucceeded, nil
		case EventReconcileFailed:
			return ApprovalFailed, nil
		}
	}
	return "", fmt.Errorf("%w: %s -> %s", ErrApprovalInvalidTransition, current, event)
}

// AuthSourceRef stores non-secret provenance identifying how the original call
// was authenticated so deferred approval resumes can verify liveness.
type AuthSourceRef struct {
	Method       string `json:"method,omitempty"`
	ClientID     string `json:"client_id,omitempty"`
	GrantID      string `json:"grant_id,omitempty"`
	CredentialID string `json:"credential_id,omitempty"`
}

// ApprovalRecord stores all immutable bindings and fencing state for one approval.
type ApprovalRecord struct {
	ApprovalID       string
	ParentApprovalID string
	Owner            scope.ScopeRef
	Initiator        scope.PrincipalRef
	Actor            *scope.PrincipalRef
	AuthSource       AuthSourceRef
	WorkspaceID      string
	RunID            string
	CallID           string
	ToolSource       string
	ToolName         string
	ToolVersion      string
	SchemaHash       string
	ArgsDigest       string
	EncryptedArgs    []byte
	IdempotencyOp    string
	IdempotencyKey   string
	Status           ApprovalStatus
	ExpiresAt        time.Time
	DecidedBy        *scope.PrincipalRef
	DecidedAt        *time.Time
	DecisionReason   string
	ClaimToken       string
	Revision         int64
	CreatedAt        time.Time
	UpdatedAt        time.Time
}

// ApprovalAAD returns the deterministic GCM associated data binding an
// encrypted tool argument payload to its tenant, owner, approval ID, and tool.
func ApprovalAAD(owner scope.ScopeRef, approvalID, toolName string) []byte {
	return []byte(owner.TenantID + "|" + owner.Kind + "|" + owner.ID + "|" + approvalID + "|" + toolName)
}

// DigestArgs returns the SHA-256 hex digest of canonical JSON tool arguments.
func DigestArgs(canonicalArgs []byte) string {
	sum := sha256.Sum256(canonicalArgs)
	return hex.EncodeToString(sum[:])
}

// ApprovalStore is the neutral persistence port for durable or test approvals.
// Official 3-DB implementations live in modules/aitools/database.
type ApprovalStore interface {
	Durable() bool
	Create(ctx context.Context, rec ApprovalRecord) (ApprovalRecord, error)
	Get(ctx context.Context, owner scope.ScopeRef, approvalID string) (ApprovalRecord, error)
	Transition(ctx context.Context, owner scope.ScopeRef, approvalID string, expectedRevision int64, update ApprovalTransitionUpdate) (ApprovalRecord, error)
}

// ApprovalTransitionUpdate carries the CAS mutation validated by ApprovalStore.
type ApprovalTransitionUpdate struct {
	Status         ApprovalStatus
	DecidedBy      *scope.PrincipalRef
	DecidedAt      *time.Time
	DecisionReason string
	ClaimToken     string
	RequireClaim   string
	UpdatedAt      time.Time
}

// AuthSourceRevalidator verifies that the initiating auth provenance (such as
// an OAuth grant_id or API key credential_id) remains active before resuming an
// approved tool invocation.
type AuthSourceRevalidator interface {
	RevalidateAuthSource(ctx context.Context, rec ApprovalRecord) error
}

// ReconcileResult reports the read-only reconciliation state of an idempotent operation.
type ReconcileResult struct {
	State   string
	Payload []byte
}

// ResultReconciler abstracts read-only idempotency result inspection without
// coupling aitools callers to concrete database adapters.
type ResultReconciler interface {
	Query(ctx context.Context, operation, key string) (ReconcileResult, error)
}

type idempotencyReconciler struct {
	manager uow.UnitOfWorkManager
	store   *idempotency.Store
}

// NewIdempotencyReconciler adapts persistence/idempotency.Store to ResultReconciler,
// always executing Store.Query inside a fresh authorized ReadOnly UOW.
func NewIdempotencyReconciler(manager uow.UnitOfWorkManager, store *idempotency.Store) (ResultReconciler, error) {
	if isNilInterface(manager) || store == nil {
		return nil, ErrInvalid
	}
	return &idempotencyReconciler{manager: manager, store: store}, nil
}

func (r *idempotencyReconciler) Query(ctx context.Context, operation, key string) (ReconcileResult, error) {
	var out ReconcileResult
	err := r.manager.Within(ctx, uow.Options{Mode: uow.ReadOnly}, func(work context.Context) error {
		res, qErr := r.store.Query(work, operation, key)
		if qErr != nil {
			return qErr
		}
		out = ReconcileResult{State: res.State, Payload: res.Payload}
		return nil
	})
	return out, err
}

// Auditor records mandatory transactional audit events inside the active UOW.
// Matches platform/audit.Recorder.
type Auditor interface {
	Record(ctx context.Context, r audit.Record) error
}

// ApprovalServiceConfig wires ApprovalService dependencies.
type ApprovalServiceConfig struct {
	Manager    uow.UnitOfWorkManager
	Store      ApprovalStore
	Authorizer policy.Authorizer
	Audit      Auditor
	Encryptor  keyring.EnvelopeEncryptor
	KeyPurpose string
	Reconciler ResultReconciler
	Clock      clock.Clock
}

// ApprovalService manages human approval decisions and unknown reconciliation
// inside ReadWrite transactional units of work with mandatory in-UOW audit.
type ApprovalService struct {
	cfg ApprovalServiceConfig
}

// NewApprovalService validates cfg and returns an ApprovalService.
func NewApprovalService(cfg ApprovalServiceConfig) (*ApprovalService, error) {
	if isNilInterface(cfg.Manager) || isNilInterface(cfg.Store) || isNilInterface(cfg.Authorizer) || isNilInterface(cfg.Audit) {
		return nil, ErrInvalid
	}
	if strings.TrimSpace(cfg.KeyPurpose) == "" {
		cfg.KeyPurpose = "aitools.approval"
	}
	cfg.Clock = clock.Effective(cfg.Clock)
	return &ApprovalService{cfg: cfg}, nil
}

// Decide approves, rejects, or cancels a pending approval in the current scope.
func (s *ApprovalService) Decide(ctx context.Context, approvalID string, expectedRevision int64, event ApprovalEvent, reason string) (ApprovalRecord, error) {
	if event != EventApprove && event != EventReject && event != EventCancel {
		return ApprovalRecord{}, fmt.Errorf("%w: invalid decision event %q", ErrInvalid, event)
	}
	b, ok := scope.Current(ctx)
	if !ok {
		return ApprovalRecord{}, scope.ErrDenied
	}
	var updated ApprovalRecord
	err := s.cfg.Manager.Within(ctx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(work context.Context) error {
		if err := policy.Require(work, s.cfg.Authorizer, PermissionApprovalDecide, nil); err != nil {
			return err
		}
		cur, err := s.cfg.Store.Get(work, b.Ref, approvalID)
		if err != nil {
			return err
		}
		if cur.Owner != b.Ref {
			return scope.ErrDenied
		}
		if cur.Revision != expectedRevision {
			return ErrApprovalClaimConflict
		}
		now := s.cfg.Clock.Now().UTC()
		next, err := TransitionApproval(cur.Status, event, cur.ExpiresAt, now)
		if err != nil {
			return err
		}
		decider := b.Principal
		updated, err = s.cfg.Store.Transition(work, b.Ref, approvalID, expectedRevision, ApprovalTransitionUpdate{
			Status:         next,
			DecidedBy:      &decider,
			DecidedAt:      &now,
			DecisionReason: strings.TrimSpace(reason),
			UpdatedAt:      now,
		})
		if err != nil {
			return err
		}
		return s.cfg.Audit.Record(work, auditRecord(work, "aitools.approval."+string(event), approvalID, string(next)))
	})
	return updated, err
}

// Expire marks a Pending or Approved record as Expired once past ExpiresAt.
func (s *ApprovalService) Expire(ctx context.Context, approvalID string, expectedRevision int64) (ApprovalRecord, error) {
	b, ok := scope.Current(ctx)
	if !ok {
		return ApprovalRecord{}, scope.ErrDenied
	}
	var updated ApprovalRecord
	err := s.cfg.Manager.Within(ctx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(work context.Context) error {
		cur, err := s.cfg.Store.Get(work, b.Ref, approvalID)
		if err != nil {
			return err
		}
		if cur.Owner != b.Ref {
			return scope.ErrDenied
		}
		now := s.cfg.Clock.Now().UTC()
		if !cur.ExpiresAt.IsZero() && now.Before(cur.ExpiresAt) {
			return ErrInvalid
		}
		next, err := TransitionApproval(cur.Status, EventExpire, cur.ExpiresAt, now)
		if err != nil {
			return err
		}
		updated, err = s.cfg.Store.Transition(work, b.Ref, approvalID, expectedRevision, ApprovalTransitionUpdate{
			Status:    next,
			UpdatedAt: now,
		})
		if err != nil {
			return err
		}
		return s.cfg.Audit.Record(work, auditRecord(work, "aitools.approval.expire", approvalID, string(next)))
	})
	return updated, err
}

// ReconcileUnknown queries the read-only ResultReconciler for an Unknown record
// and transitions it to Succeeded only when the reconciler proves success.
// Missing/in_progress/expired results remain Unknown (never presumed rolled back).
func (s *ApprovalService) ReconcileUnknown(ctx context.Context, approvalID string, expectedRevision int64) (ApprovalRecord, error) {
	if isNilInterface(s.cfg.Reconciler) {
		return ApprovalRecord{}, ErrReconciliationRequired
	}
	b, ok := scope.Current(ctx)
	if !ok {
		return ApprovalRecord{}, scope.ErrDenied
	}
	var cur ApprovalRecord
	err := s.cfg.Manager.Within(ctx, uow.Options{Mode: uow.ReadOnly}, func(work context.Context) error {
		if err := policy.Require(work, s.cfg.Authorizer, PermissionApprovalDecide, nil); err != nil {
			return err
		}
		var getErr error
		cur, getErr = s.cfg.Store.Get(work, b.Ref, approvalID)
		return getErr
	})
	if err != nil {
		return ApprovalRecord{}, err
	}
	if cur.Status != ApprovalUnknown {
		return ApprovalRecord{}, ErrApprovalInvalidTransition
	}
	if cur.IdempotencyOp == "" || cur.IdempotencyKey == "" {
		return cur, ErrReconciliationRequired
	}
	res, err := s.cfg.Reconciler.Query(uow.Detach(ctx), cur.IdempotencyOp, cur.IdempotencyKey)
	if err != nil {
		return cur, err
	}
	if res.State != "succeeded" {
		return cur, ErrReconciliationRequired
	}
	var updated ApprovalRecord
	err = s.cfg.Manager.Within(ctx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(work context.Context) error {
		if err := policy.Require(work, s.cfg.Authorizer, PermissionApprovalDecide, nil); err != nil {
			return err
		}
		now := s.cfg.Clock.Now().UTC()
		next, tErr := TransitionApproval(cur.Status, EventReconcileOK, cur.ExpiresAt, now)
		if tErr != nil {
			return tErr
		}
		var uErr error
		updated, uErr = s.cfg.Store.Transition(work, b.Ref, approvalID, expectedRevision, ApprovalTransitionUpdate{
			Status:    next,
			UpdatedAt: now,
		})
		if uErr != nil {
			return uErr
		}
		return s.cfg.Audit.Record(work, auditRecord(work, "aitools.approval.reconcile", approvalID, string(next)))
	})
	return updated, err
}

// DecryptArgs decrypts an approval record's encrypted canonical arguments when
// an Encryptor is configured.
func (s *ApprovalService) DecryptArgs(ctx context.Context, rec ApprovalRecord) ([]byte, error) {
	if isNilInterface(s.cfg.Encryptor) {
		return append([]byte(nil), rec.EncryptedArgs...), nil
	}
	aad := ApprovalAAD(rec.Owner, rec.ApprovalID, rec.ToolName)
	return s.cfg.Encryptor.Decrypt(ctx, s.cfg.KeyPurpose, rec.EncryptedArgs, aad)
}

func auditRecord(ctx context.Context, action, resource, result string) audit.Record {
	trace := "aitools"
	if sc, ok := uow.Current(ctx); ok && sc.ID() != "" {
		trace = sc.ID()
	}
	return audit.Record{
		Action:   sanitizeAuditField(action),
		Resource: sanitizeAuditField(resource),
		Result:   sanitizeAuditField(result),
		Trace:    sanitizeAuditField(trace),
	}
}

func sanitizeAuditField(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return "unknown"
	}
	var b strings.Builder
	for i := 0; i < len(s) && b.Len() < 160; i++ {
		c := s[i]
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') ||
			c == '_' || c == '.' || c == ':' || c == '-' {
			b.WriteByte(c)
		} else {
			b.WriteByte('_')
		}
	}
	if b.Len() == 0 {
		return "unknown"
	}
	return b.String()
}

// Keep errors import explicit for clarity.
var _ = errors.Is
