package aitools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/pangolin-framework/pangolin/application"
	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/modules/aitools/schema"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/security/keyring"
	"github.com/pangolin-framework/pangolin/security/policy"
	"github.com/pangolin-framework/pangolin/security/scope"
)

// CallRequest describes one tool invocation from an Agent, MCP server, or test.
type CallRequest struct {
	ToolName       string
	Args           []byte
	Surface        Exposure
	WorkspaceID    string
	RunID          string
	CallID         string
	ApprovalID     string
	IdempotencyKey string
	AuthSource     AuthSourceRef
	Actor          *scope.PrincipalRef
}

// CallResult returns the JSON-encoded output and descriptor snapshot of a call.
type CallResult struct {
	ToolName   string
	Version    string
	SchemaHash string
	Output     []byte
}

// ExecutorConfig wires the fail-closed tool execution pipeline.
type ExecutorConfig struct {
	Catalog                 *Catalog
	Runner                  *application.Runner
	Manager                 uow.UnitOfWorkManager
	Authorizer              policy.Authorizer
	ApprovalStore           ApprovalStore
	Audit                   Auditor
	PolicyStore             ToolPolicyStore
	Encryptor               keyring.EnvelopeEncryptor
	KeyPurpose              string
	AuthSourceRevalidator   AuthSourceRevalidator
	Clock                   clock.Clock
	MaxInputBytes           int64
	MaxOutputBytes          int64
	DefaultApprovalTTL      time.Duration
	RequireDurableApprovals bool
}

// Executor executes sealed tools with live authorization, strict JSON decoding,
// policy ceilings, human approvals, idempotent canonical fingerprints, and
// managed/self-managed UOW boundaries.
type Executor struct {
	cfg ExecutorConfig
}

// NewExecutor validates cfg and returns an Executor.
func NewExecutor(cfg ExecutorConfig) (*Executor, error) {
	if cfg.Catalog == nil || cfg.Runner == nil || isNilInterface(cfg.Manager) || isNilInterface(cfg.Authorizer) {
		return nil, ErrInvalid
	}
	if cfg.RequireDurableApprovals && (isNilInterface(cfg.ApprovalStore) || !cfg.ApprovalStore.Durable()) {
		return nil, ErrDurableStoreRequired
	}
	if cfg.MaxInputBytes <= 0 {
		cfg.MaxInputBytes = 1 << 20
	}
	if cfg.MaxOutputBytes <= 0 {
		cfg.MaxOutputBytes = 4 << 20
	}
	if cfg.DefaultApprovalTTL <= 0 {
		cfg.DefaultApprovalTTL = 24 * time.Hour
	}
	if strings.TrimSpace(cfg.KeyPurpose) == "" {
		cfg.KeyPurpose = "aitools.approval"
	}
	cfg.Clock = clock.Effective(cfg.Clock)
	return &Executor{cfg: cfg}, nil
}

// Execute runs one tool call under the active trusted scope.
func (e *Executor) Execute(ctx context.Context, req CallRequest) (CallResult, error) {
	if isNilInterface(ctx) || req.ToolName == "" {
		return CallResult{}, ErrInvalid
	}
	b, ok := scope.Current(ctx)
	if !ok {
		return CallResult{}, scope.ErrDenied
	}
	entry, found := e.cfg.Catalog.entries[req.ToolName]
	if !found {
		return CallResult{}, ErrNotFound
	}
	desc := entry.descriptor
	if req.Surface != 0 && !desc.Exposure.Allows(req.Surface) {
		return CallResult{}, ErrExposureDenied
	}
	if len(desc.AllowedScopeKinds) > 0 && !slices.Contains(desc.AllowedScopeKinds, b.Ref.Kind) {
		return CallResult{}, scope.ErrKindUnsupported
	}
	if err := policy.Require(ctx, e.cfg.Authorizer, desc.Permission, nil); err != nil {
		return CallResult{}, err
	}
	if entry.entryCheck != nil {
		if err := entry.entryCheck(ctx); err != nil {
			return CallResult{}, err
		}
	}
	canonicalArgs, err := entry.decodeAndDigest(req.Args, e.cfg.MaxInputBytes)
	if err != nil {
		return CallResult{}, err
	}
	argsDigest := DigestArgs(canonicalArgs)

	override := ToolPolicyOverride{}
	policyVersion := "default"
	if !isNilInterface(e.cfg.PolicyStore) {
		batch, ver, pErr := e.cfg.PolicyStore.ResolveBatch(ctx, b.Ref, req.WorkspaceID, []string{desc.Name})
		if pErr != nil {
			return CallResult{}, pErr
		}
		override = batch[desc.Name]
		policyVersion = ver
	}
	effPolicy := ResolveEffectivePolicy(desc, override, policyVersion)
	if !effPolicy.Enabled {
		return CallResult{}, ErrPolicyDenied
	}

	var claimed ApprovalRecord
	hasClaim := false
	if effPolicy.RequiresApproval {
		if isNilInterface(e.cfg.ApprovalStore) || isNilInterface(e.cfg.Audit) {
			return CallResult{}, ErrDurableStoreRequired
		}
		if e.cfg.RequireDurableApprovals && !e.cfg.ApprovalStore.Durable() {
			return CallResult{}, ErrDurableStoreRequired
		}
		if req.ApprovalID == "" {
			approvalID, pErr := e.createPendingApproval(ctx, b, desc, req, canonicalArgs, argsDigest)
			if pErr != nil {
				return CallResult{}, pErr
			}
			return CallResult{}, &ApprovalRequiredError{
				ApprovalID: approvalID,
				ToolName:   desc.Name,
				Owner:      b.Ref,
			}
		}
		claimed, err = e.claimApproval(ctx, b, desc, req, argsDigest)
		if err != nil {
			return CallResult{}, err
		}
		hasClaim = true
	}

	// Execute tool business operation.
	var rawResult any
	var execErr error
	switch desc.ExecutionMode {
	case ExecutionManaged:
		rawResult, execErr = e.executeManaged(ctx, entry, b, req, canonicalArgs)
	case ExecutionSelfManaged:
		if _, busy := e.cfg.Manager.Current(ctx); busy {
			execErr = uow.ErrBusy
		} else {
			rawResult, execErr = entry.invokeSelf(ctx, req.Args, e.cfg.MaxInputBytes)
		}
	default:
		execErr = ErrInvalid
	}

	var outBytes []byte
	if execErr == nil {
		outBytes, execErr = schema.CanonicalJSON(rawResult)
		if execErr == nil && int64(len(outBytes)) > e.cfg.MaxOutputBytes {
			execErr = fmt.Errorf("%w: tool output exceeds limit", schema.ErrBodyTooLarge)
		}
		if execErr == nil {
			execErr = schema.ValidateOutput(desc.OutputSchema, outBytes)
		}
	}

	if hasClaim {
		finishErr := e.finishClaim(ctx, b, claimed, execErr)
		if finishErr != nil && execErr == nil {
			return CallResult{}, finishErr
		}
	}
	if execErr != nil {
		return CallResult{}, execErr
	}
	return CallResult{
		ToolName:   desc.Name,
		Version:    desc.Version,
		SchemaHash: desc.SchemaHash,
		Output:     outBytes,
	}, nil
}

func (e *Executor) executeManaged(ctx context.Context, entry registeredEntry, b scope.ScopeBinding, req CallRequest, canonicalArgs []byte) (any, error) {
	desc := entry.descriptor
	fnAny, resPolicy, err := entry.invokeManaged(ctx, req.Args, e.cfg.MaxInputBytes)
	if err != nil {
		return nil, err
	}
	fn := fnAny.(func(context.Context) (any, error))
	if desc.Kind == KindQuery {
		return application.RunQuery[any](ctx, e.cfg.Runner, application.QuerySpec{
			Permission:     desc.Permission,
			ResourcePolicy: resPolicy,
			AuthzTiming:    application.AuthzTimingBeforeAndInUOW,
		}, fn)
	}
	spec := application.CommandSpec{
		Permission:     desc.Permission,
		ResourcePolicy: resPolicy,
		AuthzTiming:    application.AuthzTimingBeforeAndInUOW,
	}
	if desc.IdempotencyOp != "" {
		if req.IdempotencyKey == "" {
			return nil, fmt.Errorf("%w: idempotency key required for command %q", ErrInvalid, desc.Name)
		}
		fp, fpErr := buildCommandFingerprint(desc, b.Ref, canonicalArgs)
		if fpErr != nil {
			return nil, fpErr
		}
		spec.IdempotencyOp = desc.IdempotencyOp
		spec.IdempotencyKey = req.IdempotencyKey
		spec.Fingerprint = fp
	}
	return application.RunCommand[any](ctx, e.cfg.Runner, spec, fn)
}

func buildCommandFingerprint(desc ToolDescriptor, owner scope.ScopeRef, canonicalArgs []byte) ([]byte, error) {
	return schema.CanonicalJSON(struct {
		ToolName    string          `json:"tool_name"`
		ToolVersion string          `json:"tool_version"`
		SchemaHash  string          `json:"schema_hash"`
		Owner       scope.ScopeRef  `json:"owner"`
		Input       json.RawMessage `json:"input"`
	}{
		ToolName:    desc.Name,
		ToolVersion: desc.Version,
		SchemaHash:  desc.SchemaHash,
		Owner:       owner,
		Input:       json.RawMessage(canonicalArgs),
	})
}

func (e *Executor) createPendingApproval(ctx context.Context, b scope.ScopeBinding, desc ToolDescriptor, req CallRequest, canonicalArgs []byte, argsDigest string) (string, error) {
	approvalID := "apr_" + newToken()
	encArgs := canonicalArgs
	if !isNilInterface(e.cfg.Encryptor) {
		aad := ApprovalAAD(b.Ref, approvalID, desc.Name)
		var encErr error
		encArgs, encErr = e.cfg.Encryptor.Encrypt(ctx, e.cfg.KeyPurpose, canonicalArgs, aad)
		if encErr != nil {
			return "", encErr
		}
	}
	now := e.cfg.Clock.Now().UTC()
	rec := ApprovalRecord{
		ApprovalID:     approvalID,
		Owner:          b.Ref,
		Initiator:      b.Principal,
		Actor:          req.Actor,
		AuthSource:     req.AuthSource,
		WorkspaceID:    req.WorkspaceID,
		RunID:          req.RunID,
		CallID:         req.CallID,
		ToolSource:     desc.Origin.String(),
		ToolName:       desc.Name,
		ToolVersion:    desc.Version,
		SchemaHash:     desc.SchemaHash,
		ArgsDigest:     argsDigest,
		EncryptedArgs:  encArgs,
		IdempotencyOp:  desc.IdempotencyOp,
		IdempotencyKey: req.IdempotencyKey,
		Status:         ApprovalPending,
		ExpiresAt:      now.Add(e.cfg.DefaultApprovalTTL),
		Revision:       1,
		CreatedAt:      now,
		UpdatedAt:      now,
	}
	err := e.cfg.Manager.Within(ctx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(work context.Context) error {
		if _, err := e.cfg.ApprovalStore.Create(work, rec); err != nil {
			return err
		}
		return e.cfg.Audit.Record(work, auditRecord(work, "aitools.approval.request", approvalID, string(ApprovalPending)))
	})
	if err != nil {
		return "", err
	}
	return approvalID, nil
}

func (e *Executor) claimApproval(ctx context.Context, b scope.ScopeBinding, desc ToolDescriptor, req CallRequest, argsDigest string) (ApprovalRecord, error) {
	var claimed ApprovalRecord
	claimToken := "clm_" + newToken()
	err := e.cfg.Manager.Within(ctx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(work context.Context) error {
		cur, err := e.cfg.ApprovalStore.Get(work, b.Ref, req.ApprovalID)
		if err != nil {
			return err
		}
		if cur.Owner != b.Ref || cur.Initiator != b.Principal ||
			cur.ToolName != desc.Name || cur.ToolVersion != desc.Version ||
			cur.SchemaHash != desc.SchemaHash || cur.ArgsDigest != argsDigest {
			return ErrApprovalInvalidated
		}
		if !isNilInterface(e.cfg.AuthSourceRevalidator) {
			if rErr := e.cfg.AuthSourceRevalidator.RevalidateAuthSource(work, cur); rErr != nil {
				return errors.Join(ErrApprovalInvalidated, rErr)
			}
		}
		now := e.cfg.Clock.Now().UTC()
		next, tErr := TransitionApproval(cur.Status, EventClaim, cur.ExpiresAt, now)
		if tErr != nil {
			return tErr
		}
		var uErr error
		claimed, uErr = e.cfg.ApprovalStore.Transition(work, b.Ref, req.ApprovalID, cur.Revision, ApprovalTransitionUpdate{
			Status:     next,
			ClaimToken: claimToken,
			UpdatedAt:  now,
		})
		if uErr != nil {
			return uErr
		}
		return e.cfg.Audit.Record(work, auditRecord(work, "aitools.approval.claim", req.ApprovalID, string(next)))
	})
	return claimed, err
}

func (e *Executor) finishClaim(ctx context.Context, b scope.ScopeBinding, claimed ApprovalRecord, execErr error) error {
	event := EventCompleteSuccess
	if execErr != nil {
		if errors.Is(execErr, uow.ErrCommitUnknown) {
			event = EventMarkUnknown
		} else {
			event = EventCompleteFailure
		}
	}
	now := e.cfg.Clock.Now().UTC()
	next, tErr := TransitionApproval(ApprovalExecuting, event, claimed.ExpiresAt, now)
	if tErr != nil {
		return tErr
	}
	// Run completion write in a detached short transactional UOW so a cancelled
	// parent request never leaves an Executing record without updating status.
	cleanCtx, cancel := context.WithTimeout(uow.Detach(context.WithoutCancel(ctx)), 5*time.Second)
	defer cancel()
	return e.cfg.Manager.Within(cleanCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(work context.Context) error {
		_, err := e.cfg.ApprovalStore.Transition(work, b.Ref, claimed.ApprovalID, claimed.Revision, ApprovalTransitionUpdate{
			Status:       next,
			RequireClaim: claimed.ClaimToken,
			UpdatedAt:    now,
		})
		if err != nil {
			return err
		}
		return e.cfg.Audit.Record(work, auditRecord(work, "aitools.approval.finish", claimed.ApprovalID, string(next)))
	})
}
