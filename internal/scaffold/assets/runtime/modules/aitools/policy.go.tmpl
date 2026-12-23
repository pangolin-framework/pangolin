package aitools

import (
	"context"

	"github.com/pangolin-framework/pangolin/security/scope"
)

// ToolPolicyOverride represents optional per-field overrides returned by a
// ToolPolicyStore for one tool name. Nil pointers mean "inherit from parent/default".
type ToolPolicyOverride struct {
	Enabled          *bool
	RequiresApproval *bool
}

// EffectiveToolPolicy holds the final resolved policy after enforcing hard
// code/origin ceilings that no mutable layer may override.
type EffectiveToolPolicy struct {
	Enabled          bool
	RequiresApproval bool
	PolicyVersion    string
}

// ToolPolicyStore resolves batch per-tool policy overrides for both static local
// and dynamic external tools without static platform/settings key explosion.
type ToolPolicyStore interface {
	ResolveBatch(ctx context.Context, owner scope.ScopeRef, workspaceID string, toolNames []string) (map[string]ToolPolicyOverride, string, error)
}

// ResolveEffectivePolicy merges one ToolPolicyOverride against hard code and
// origin invariants:
//   - External tools always require approval (remote readOnlyHint never bypasses).
//   - Local write commands with AllowAutoApprove == false always require approval.
//   - Queries default to auto-approved unless a policy layer sets RequiresApproval=true.
func ResolveEffectivePolicy(desc ToolDescriptor, override ToolPolicyOverride, policyVersion string) EffectiveToolPolicy {
	enabled := true
	if override.Enabled != nil {
		enabled = *override.Enabled
	}
	requiresApproval := desc.Kind == KindCommand
	if override.RequiresApproval != nil {
		requiresApproval = *override.RequiresApproval
	}
	// Hard un-overridable ceilings:
	if desc.Origin == OriginExternal {
		requiresApproval = true
	} else if desc.Kind == KindCommand && !desc.AllowAutoApprove {
		requiresApproval = true
	}
	return EffectiveToolPolicy{
		Enabled:          enabled,
		RequiresApproval: requiresApproval,
		PolicyVersion:    policyVersion,
	}
}
