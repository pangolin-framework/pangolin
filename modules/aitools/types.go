// Package aitools provides Operation-First typed tool definitions, sealed
// catalogs, dual execution modes (managed/self-managed), pure domain approval
// state transitions, neutral persistence/policy/reconciliation ports, and a
// fail-closed execution pipeline without importing transport/http, modules/ai,
// or modules/mcp.
package aitools

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/di"
	"github.com/pangolin-framework/pangolin/kernel/module"
	"github.com/pangolin-framework/pangolin/modules/aitools/schema"
	"github.com/pangolin-framework/pangolin/security/policy"
	"github.com/pangolin-framework/pangolin/security/scope"
)

// PermissionApprovalDecide authorizes approving, rejecting, or cancelling
// pending tool approvals inside the target owner scope.
const PermissionApprovalDecide = "aitools.approval.decide"

var (
	ErrInvalid                   = errors.New("AITOOLS_INVALID")
	ErrNotFound                  = errors.New("AITOOLS_NOT_FOUND")
	ErrConflict                  = errors.New("AITOOLS_CONFLICT")
	ErrApprovalRequired          = errors.New("APPROVAL_REQUIRED")
	ErrApprovalInvalidTransition = errors.New("AITOOLS_APPROVAL_INVALID_TRANSITION")
	ErrApprovalClaimConflict     = errors.New("AITOOLS_APPROVAL_CLAIM_CONFLICT")
	ErrApprovalExpired           = errors.New("AITOOLS_APPROVAL_EXPIRED")
	ErrApprovalInvalidated       = errors.New("AITOOLS_APPROVAL_INVALIDATED")
	ErrPolicyDenied              = errors.New("AITOOLS_POLICY_DENIED")
	ErrReconciliationRequired    = errors.New("AITOOLS_RECONCILIATION_REQUIRED")
	ErrDurableStoreRequired      = errors.New("AITOOLS_DURABLE_STORE_REQUIRED")
	ErrExposureDenied            = errors.New("AITOOLS_EXPOSURE_DENIED")
)

// ApprovalRequiredError wraps ErrApprovalRequired with non-authoritative tracking
// metadata returned when a tool execution pauses pending human approval.
type ApprovalRequiredError struct {
	ApprovalID string
	ToolName   string
	Owner      scope.ScopeRef
}

func (e *ApprovalRequiredError) Error() string {
	if e == nil {
		return ErrApprovalRequired.Error()
	}
	return fmt.Sprintf("%s: tool %q requires approval (%s)", ErrApprovalRequired.Error(), e.ToolName, e.ApprovalID)
}

func (e *ApprovalRequiredError) Unwrap() error { return ErrApprovalRequired }

// OperationKind identifies whether an operation is read-only or state-changing.
type OperationKind uint8

const (
	KindQuery OperationKind = iota + 1
	KindCommand
)

func (k OperationKind) String() string {
	switch k {
	case KindQuery:
		return "query"
	case KindCommand:
		return "command"
	default:
		return "unknown"
	}
}

// ExecutionMode selects whether aitools manages the outer unit of work or lets
// the underlying use case manage its own transaction/idempotency boundary.
type ExecutionMode uint8

const (
	ExecutionManaged ExecutionMode = iota
	ExecutionSelfManaged
)

func (m ExecutionMode) Valid() bool {
	return m == ExecutionManaged || m == ExecutionSelfManaged
}

// RiskLevel classifies the default approval posture of a tool.
type RiskLevel uint8

const (
	RiskReadOnly RiskLevel = iota
	RiskLowWrite
	RiskStandardWrite
	RiskHighWrite
)

func (r RiskLevel) Valid() bool {
	return r <= RiskHighWrite
}

// Exposure declares which surfaces may discover and invoke a tool.
type Exposure uint8

const (
	ExposeAgent Exposure = 1 << iota
	ExposeMCP
)

// Allows reports whether e includes target.
func (e Exposure) Allows(target Exposure) bool {
	return target != 0 && e&target == target
}

// ToolOrigin distinguishes locally compiled tools from external MCP tools.
type ToolOrigin uint8

const (
	OriginLocal ToolOrigin = iota
	OriginExternal
)

func (o ToolOrigin) String() string {
	switch o {
	case OriginLocal:
		return "local"
	case OriginExternal:
		return "external"
	default:
		return "unknown"
	}
}

// RegisterPermissions declares aitools' permission codes in a policy registry.
func RegisterPermissions(b *policy.DefinitionBuilder) error {
	if b == nil {
		return ErrInvalid
	}
	b.AddGroup(policy.PermissionGroup{
		Name:        "aitools",
		DisplayName: "AI Tools & Approvals",
		Description: "Manage human approval decisions for AI and MCP tool invocations.",
	})
	b.Add(policy.PermissionDefinition{
		Code:        PermissionApprovalDecide,
		Group:       "aitools",
		DisplayName: "Decide Tool Approvals",
		Description: "Approve, reject, or cancel pending tool execution requests in the current scope.",
	})
	return nil
}

// QueryDef declares a single Operation-First read operation reusable across
// aitools (Agent/MCP) and toolhttp (transport/http projection).
type QueryDef[In, Out any] struct {
	Name              string
	Version           string
	Description       string
	Permission        string
	AllowedScopeKinds []string
	OAuthScopes       []string
	HideWithoutScope  bool
	ExecutionMode     ExecutionMode
	RiskLevel         RiskLevel
	Exposure          Exposure
	EntryCheck        func(context.Context) error
	ResourcePolicy    func(context.Context, In) error
	Handler           func(context.Context, In) (Out, error)
}

// CommandDef declares a single Operation-First write operation reusable across
// aitools (Agent/MCP) and toolhttp (transport/http projection).
type CommandDef[In, Out any] struct {
	Name              string
	Version           string
	Description       string
	Permission        string
	IdempotencyOp     string
	AllowedScopeKinds []string
	OAuthScopes       []string
	HideWithoutScope  bool
	ExecutionMode     ExecutionMode
	RiskLevel         RiskLevel
	AllowAutoApprove  bool
	Exposure          Exposure
	EntryCheck        func(context.Context) error
	ResourcePolicy    func(context.Context, In) error
	Handler           func(context.Context, In) (Out, error)
}

const defaultScopeCleanupTimeout = 5 * time.Second

// ScopedQuery adapts a method on an operation-scoped service Svc into a QueryDef
// Handler. Each invocation opens an isolated DI scope, resolves Svc, invokes fn,
// and closes the scope with a bounded non-cancelled context without masking the
// primary error.
func ScopedQuery[Svc, In, Out any](openScope func(context.Context) (di.Scope, error), fn func(Svc, context.Context, In) (Out, error)) func(context.Context, In) (Out, error) {
	return scopedInvoke(openScope, fn)
}

// ScopedCommand adapts a method on an operation-scoped service Svc into a
// CommandDef Handler.
func ScopedCommand[Svc, In, Out any](openScope func(context.Context) (di.Scope, error), fn func(Svc, context.Context, In) (Out, error)) func(context.Context, In) (Out, error) {
	return scopedInvoke(openScope, fn)
}

func scopedInvoke[Svc, In, Out any](openScope func(context.Context) (di.Scope, error), fn func(Svc, context.Context, In) (Out, error)) func(context.Context, In) (Out, error) {
	return func(ctx context.Context, in In) (out Out, retErr error) {
		var zero Out
		if openScope == nil || fn == nil || isNilInterface(ctx) {
			return zero, ErrInvalid
		}
		sc, err := openScope(ctx)
		if err != nil || isNilInterface(sc) {
			if err != nil {
				return zero, fmt.Errorf("%w: open operation scope: %w", ErrInvalid, err)
			}
			return zero, fmt.Errorf("%w: open operation scope returned nil", ErrInvalid)
		}
		defer func() {
			closeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), defaultScopeCleanupTimeout)
			defer cancel()
			if closeErr := sc.Close(closeCtx); closeErr != nil && retErr == nil {
				retErr = fmt.Errorf("aitools: close operation scope: %w", closeErr)
			}
		}()
		svc, err := module.Resolve[Svc](ctx, sc)
		if err != nil {
			return zero, err
		}
		return fn(svc, ctx, in)
	}
}

// ToolDescriptor is the immutable metadata snapshot published by a sealed Catalog.
type ToolDescriptor struct {
	Name              string
	Version           string
	Description       string
	Kind              OperationKind
	Origin            ToolOrigin
	SourceID          string
	RemoteToolName    string
	Permission        string
	IdempotencyOp     string
	AllowedScopeKinds []string
	OAuthScopes       []string
	HideWithoutScope  bool
	ExecutionMode     ExecutionMode
	RiskLevel         RiskLevel
	AllowAutoApprove  bool
	Exposure          Exposure
	InputSchema       schema.CompiledSchema
	OutputSchema      schema.CompiledSchema
	SchemaHash        string
}

// Clone returns an isolated copy of ToolDescriptor.
func (d ToolDescriptor) Clone() ToolDescriptor {
	out := d
	out.AllowedScopeKinds = slices.Clone(d.AllowedScopeKinds)
	out.OAuthScopes = slices.Clone(d.OAuthScopes)
	out.InputSchema = d.InputSchema.Clone()
	out.OutputSchema = d.OutputSchema.Clone()
	return out
}

// ExternalToolSource represents an optional external source (such as an MCP
// client) that contributes read-only descriptors and out-of-transaction dispatch.
type ExternalToolSource interface {
	SourceID() string
	ListTools(ctx context.Context) ([]ToolDescriptor, error)
	CallTool(ctx context.Context, remoteName string, canonicalArgs []byte) ([]byte, error)
}

var (
	toolNamePattern = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.:-]{0,127}$`)
	semverPattern   = regexp.MustCompile(`^(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)(?:-[0-9A-Za-z.-]+)?(?:\+[0-9A-Za-z.-]+)?$`)
)

func validToolName(name string) bool {
	return toolNamePattern.MatchString(name)
}

func validSemVer(v string) bool {
	return semverPattern.MatchString(v)
}

func newToken() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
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

func normalizeScopeKinds(kinds []string) ([]string, error) {
	if len(kinds) == 0 {
		return nil, nil
	}
	seen := make(map[string]struct{}, len(kinds))
	out := make([]string, 0, len(kinds))
	for _, k := range kinds {
		k = strings.TrimSpace(k)
		if k == "" || k == "*" {
			return nil, fmt.Errorf("%w: invalid allowed scope kind %q", ErrInvalid, k)
		}
		if _, dup := seen[k]; !dup {
			seen[k] = struct{}{}
			out = append(out, k)
		}
	}
	slices.Sort(out)
	return out, nil
}
