// Package aiagent implements a provider-neutral multi-turn AI agent runtime
// with three-layer storage separation (ConversationStore, RunStore,
// ProviderContextStore), revocation-safe compaction invalidation, bounded event
// streaming, and zero-UOW external I/O discipline.
package aiagent

import (
	"errors"
	"reflect"
	"time"

	"github.com/pangolin-framework/pangolin/modules/ai"
	"github.com/pangolin-framework/pangolin/security/scope"
)

var (
	ErrInvalid                = errors.New("AIAGENT_INVALID")
	ErrNotFound               = errors.New("AIAGENT_NOT_FOUND")
	ErrConflict               = errors.New("AIAGENT_CONFLICT")
	ErrDurableStoreRequired   = errors.New("AIAGENT_DURABLE_STORE_REQUIRED")
	ErrMaxStepsExceeded       = errors.New("AIAGENT_MAX_STEPS_EXCEEDED")
	ErrMaxToolCallsExceeded   = errors.New("AIAGENT_MAX_TOOL_CALLS_EXCEEDED")
	ErrTokenBudgetExceeded    = errors.New("AIAGENT_TOKEN_BUDGET_EXCEEDED")
	ErrToolOutputTooLarge     = errors.New("AIAGENT_TOOL_OUTPUT_TOO_LARGE")
	ErrUnknownTool            = errors.New("AIAGENT_UNKNOWN_TOOL")
	ErrPendingReconciliation  = errors.New("AIAGENT_PENDING_RECONCILIATION")
	ErrContextInvalidated     = errors.New("AIAGENT_CONTEXT_INVALIDATED")
	ErrApprovalResumeMismatch = errors.New("AIAGENT_APPROVAL_RESUME_MISMATCH")
)

// RunStatus captures the lifecycle state of one agent run.
type RunStatus string

const (
	RunCreated               RunStatus = "Created"
	RunRunning               RunStatus = "Running"
	RunWaitingForApproval    RunStatus = "WaitingForApproval"
	RunPendingReconciliation RunStatus = "PendingReconciliation"
	RunCompleted             RunStatus = "Completed"
	RunFailed                RunStatus = "Failed"
	RunCancelled             RunStatus = "Cancelled"
)

// ToolCallStatus captures the execution state of one planned tool call.
type ToolCallStatus string

const (
	ToolCallPlanned         ToolCallStatus = "Planned"
	ToolCallWaitingApproval ToolCallStatus = "WaitingApproval"
	ToolCallSucceeded       ToolCallStatus = "Succeeded"
	ToolCallFailed          ToolCallStatus = "Failed"
	ToolCallUnknown         ToolCallStatus = "Unknown"
)

// ConversationKey partitions neutral history strictly by owner, principal,
// optional workspace, and conversation ID (never split by RunID).
type ConversationKey struct {
	Owner          scope.ScopeRef
	Principal      scope.PrincipalRef
	WorkspaceID    string
	ConversationID string
}

// Valid reports whether k identifies a complete conversation partition.
func (k ConversationKey) Valid() bool {
	return scope.Validate(k.Owner) == nil && k.Principal.ID != "" && k.Principal.Kind != "" && k.ConversationID != ""
}

// ConversationRecord holds provider-neutral readable conversation history.
type ConversationRecord struct {
	Key       ConversationKey
	Messages  []ai.Message
	Revision  int64
	CreatedAt time.Time
	UpdatedAt time.Time
}

// ToolCallRecord persists one tool call's plan, arguments, approval link, and result.
type ToolCallRecord struct {
	CallID     string
	Seq        int
	ToolName   string
	Arguments  []byte
	Status     ToolCallStatus
	ApprovalID string
	Result     string
	IsError    bool
	CreatedAt  time.Time
	UpdatedAt  time.Time
}

// RunRecord stores durable execution state for one multi-turn agent run.
type RunRecord struct {
	RunID          string
	ConversationID string
	WorkspaceID    string
	Owner          scope.ScopeRef
	Principal      scope.PrincipalRef
	Provider       string
	Model          string
	AuthRevision   string
	PolicyVersion  string
	Status         RunStatus
	StepCount      int
	ToolCallCount  int
	Usage          ai.Usage
	ClaimToken     string
	ToolCalls      []ToolCallRecord
	FinalText      string
	LastErrorCode  string
	Revision       int64
	CreatedAt      time.Time
	UpdatedAt      time.Time
}

// ContextBinding binds a ProviderContextSnapshot to exact authorization,
// policy, provider, and model coordinates so any change invalidates it.
type ContextBinding struct {
	Provider      string
	Model         string
	AuthRevision  string
	PolicyVersion string
}

// ProviderContextKey uniquely identifies a provider context cache slot.
type ProviderContextKey struct {
	Owner          scope.ScopeRef
	Principal      scope.PrincipalRef
	WorkspaceID    string
	ConversationID string
}

// ProviderContextSnapshot stores an invalidatable provider-specific context window.
type ProviderContextSnapshot struct {
	Key             ProviderContextKey
	Provider        string
	Model           string
	AuthRevision    string
	PolicyVersion   string
	ContextRevision int64
	OpaqueContext   []byte
	CompactedAt     time.Time
	UpdatedAt       time.Time
	Revision        int64
}

func isNilInterface(v any) bool {
	if v == nil {
		return true
	}
	rv := reflect.ValueOf(v)
	switch rv.Kind() {
	case reflect.Chan, reflect.Func, reflect.Interface, reflect.Map, reflect.Ptr, reflect.Slice:
		return rv.IsNil()
	default:
		return false
	}
}
