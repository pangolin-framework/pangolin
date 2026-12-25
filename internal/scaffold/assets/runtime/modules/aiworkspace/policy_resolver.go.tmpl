package aiworkspace

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"

	"github.com/pangolin-framework/pangolin/modules/aitools"
	"github.com/pangolin-framework/pangolin/platform/features"
	"github.com/pangolin-framework/pangolin/platform/settings"
	"github.com/pangolin-framework/pangolin/security/scope"
)

// SettingsResolver matches the subset of *settings.Service used to evaluate
// coarse AI switches and locked configuration keys.
type SettingsResolver interface {
	Resolve(ctx context.Context, key string) (settings.Result, error)
	IsLocked(key string) bool
}

// FeatureEvaluator matches *features.Service for Ceiling:true gating.
type FeatureEvaluator interface {
	Evaluate(ctx context.Context, key string) (features.Value, error)
}

// PolicyResolver implements aitools.ToolPolicyStore using batch per-tool reads
// and strict ceiling precedence:
//  1. platform/features (Ceiling: true)
//  2. platform/settings locked configuration (IsLocked(key) == true)
//  3. Code ceilings via aitools.ResolveEffectivePolicy (AllowAutoApprove==false, OriginExternal)
//  4. Workspace > Current Scope > Parent Enterprise > Tenant > Global > unlocked Settings/Code defaults
type PolicyResolver struct {
	Store     Store
	Templates *TemplateRegistry
	Catalog   *aitools.Catalog
	Settings      SettingsResolver
	Features      FeatureEvaluator
	Ancestry      settings.Ancestry
	ScopeAncestry scope.Ancestry
}

type resolvedCeilings struct {
	aiHardDisabled          bool
	mcpHardDisabled         bool
	approvalHardLocked      bool
	defaultAIEnabled        bool
	defaultMCPEnabled       bool
	defaultAutoApproveLow   bool
	settingsVersion         uint64
}

// ResolveBatch implements aitools.ToolPolicyStore for static and dynamic tools.
func (r *PolicyResolver) ResolveBatch(ctx context.Context, owner scope.ScopeRef, workspaceID string, toolNames []string) (map[string]aitools.ToolPolicyOverride, string, error) {
	if r == nil || r.Store == nil {
		return nil, "", ErrInvalid
	}
	if scope.Validate(owner) != nil {
		return nil, "", scope.ErrDenied
	}
	var activeBinding scope.ScopeBinding
	if b, ok := scope.Current(ctx); ok {
		if b.Ref != owner {
			return nil, "", scope.ErrDenied
		}
		activeBinding = b
	} else {
		activeBinding = scope.ScopeBinding{Ref: owner}
	}

	var (
		wsRev        int64
		allowedTools map[string]struct{}
	)
	if workspaceID != "" {
		ws, err := r.Store.GetWorkspace(ctx, owner, workspaceID)
		if err != nil {
			return nil, "", err
		}
		if !ws.Enabled {
			return nil, "", ErrDisabled
		}
		wsRev = ws.Revision
		if r.Templates != nil {
			if tpl, ok := r.Templates.Get(ws.TemplateID, ws.TemplateVersion); ok && len(tpl.AllowedTools) > 0 {
				allowedTools = make(map[string]struct{}, len(tpl.AllowedTools))
				for _, tn := range tpl.AllowedTools {
					allowedTools[tn] = struct{}{}
				}
			}
		}
	}

	ceilings, err := r.evaluateCeilings(ctx)
	if err != nil {
		return nil, "", err
	}

	scopes, err := r.buildScopeChain(ctx, activeBinding)
	if err != nil {
		return nil, "", err
	}

	namesWithWildcard := make([]string, 0, len(toolNames)+1)
	seen := make(map[string]struct{}, len(toolNames)+1)
	for _, tn := range toolNames {
		if _, dup := seen[tn]; !dup {
			seen[tn] = struct{}{}
			namesWithWildcard = append(namesWithWildcard, tn)
		}
	}
	if _, hasWild := seen[WildcardToolName]; !hasWild {
		namesWithWildcard = append(namesWithWildcard, WildcardToolName)
	}

	records, storeVer, err := r.Store.ReadToolPoliciesBatch(ctx, scopes, workspaceID, namesWithWildcard)
	if err != nil {
		return nil, "", err
	}

	idx := make(map[policyKey]ToolPolicyRecord, len(records))
	for _, rec := range records {
		idx[policyKey{owner: rec.Scope, workspaceID: rec.WorkspaceID, toolName: rec.ToolName}] = rec
	}

	overrides := make(map[string]aitools.ToolPolicyOverride, len(toolNames))
	for _, name := range toolNames {
		var desc *aitools.ToolDescriptor
		if r.Catalog != nil {
			if d, ok := r.Catalog.Lookup(name); ok {
				cp := d
				desc = &cp
			}
		}
		overrides[name] = resolveOneTool(owner, workspaceID, scopes, name, desc, idx, allowedTools, ceilings)
	}

	version := fmt.Sprintf("ws:%d:store:%d:set:%d", wsRev, storeVer, ceilings.settingsVersion)
	return overrides, version, nil
}

// ResolveDescriptors resolves effective policies for explicit ToolDescriptors
// (including dynamic external MCP tools not registered in the static Catalog).
func (r *PolicyResolver) ResolveDescriptors(ctx context.Context, owner scope.ScopeRef, workspaceID string, descs []aitools.ToolDescriptor) (map[string]aitools.EffectiveToolPolicy, string, error) {
	names := make([]string, len(descs))
	byName := make(map[string]aitools.ToolDescriptor, len(descs))
	for i, d := range descs {
		names[i] = d.Name
		byName[d.Name] = d
	}
	overrides, version, err := r.ResolveBatch(ctx, owner, workspaceID, names)
	if err != nil {
		return nil, "", err
	}
	ceilings, err := r.evaluateCeilings(ctx)
	if err != nil {
		return nil, "", err
	}
	out := make(map[string]aitools.EffectiveToolPolicy, len(descs))
	for _, d := range descs {
		ov := overrides[d.Name]
		if ceilings.mcpHardDisabled && d.Origin == aitools.OriginExternal {
			f := false
			ov.Enabled = &f
		} else if !ceilings.defaultMCPEnabled && d.Origin == aitools.OriginExternal && ov.Enabled == nil {
			f := false
			ov.Enabled = &f
		}
		if ceilings.approvalHardLocked && (d.Kind == aitools.KindCommand || d.Origin == aitools.OriginExternal) {
			t := true
			ov.RequiresApproval = &t
		}
		out[d.Name] = aitools.ResolveEffectivePolicy(byName[d.Name], ov, version)
	}
	return out, version, nil
}

func (r *PolicyResolver) evaluateCeilings(ctx context.Context) (resolvedCeilings, error) {
	c := resolvedCeilings{
		defaultAIEnabled:      true,
		defaultMCPEnabled:     true,
		defaultAutoApproveLow: false,
	}
	if r.Features != nil {
		aiFeat, err := r.Features.Evaluate(ctx, FeatureAIEnabled)
		if err != nil {
			return resolvedCeilings{}, err
		}
		if !aiFeat.Boolean {
			c.aiHardDisabled = true
		}
		mcpFeat, err := r.Features.Evaluate(ctx, FeatureMCPEnabled)
		if err != nil {
			return resolvedCeilings{}, err
		}
		if !mcpFeat.Boolean {
			c.mcpHardDisabled = true
		}
		c.settingsVersion = max(c.settingsVersion, max(aiFeat.Version, mcpFeat.Version))
	}
	if r.Settings != nil {
		aiVal, aiVer, err := resolveBoolSetting(ctx, r.Settings, SettingAIEnabled)
		if err != nil {
			return resolvedCeilings{}, err
		}
		c.defaultAIEnabled = aiVal
		if r.Settings.IsLocked(SettingAIEnabled) && !aiVal {
			c.aiHardDisabled = true
		}

		mcpVal, mcpVer, err := resolveBoolSetting(ctx, r.Settings, SettingMCPEnabled)
		if err != nil {
			return resolvedCeilings{}, err
		}
		c.defaultMCPEnabled = mcpVal
		if r.Settings.IsLocked(SettingMCPEnabled) && !mcpVal {
			c.mcpHardDisabled = true
		}

		autoVal, autoVer, err := resolveBoolSetting(ctx, r.Settings, SettingDefaultAutoApproveLowRisk)
		if err != nil {
			return resolvedCeilings{}, err
		}
		c.defaultAutoApproveLow = autoVal
		if r.Settings.IsLocked(SettingDefaultAutoApproveLowRisk) && !autoVal {
			c.approvalHardLocked = true
		}
		c.settingsVersion = max(c.settingsVersion, max(aiVer, max(mcpVer, autoVer)))
	}
	return c, nil
}

func resolveBoolSetting(ctx context.Context, sr SettingsResolver, key string) (bool, uint64, error) {
	res, err := sr.Resolve(ctx, key)
	if err != nil {
		return false, 0, err
	}
	var val bool
	if err := json.Unmarshal(res.Value, &val); err != nil {
		return false, 0, fmt.Errorf("%w: setting %s is not a boolean", ErrInvalid, key)
	}
	return val, res.Version, nil
}

func (r *PolicyResolver) buildScopeChain(ctx context.Context, b scope.ScopeBinding) ([]scope.ScopeRef, error) {
	owner := b.Ref
	sa := r.ScopeAncestry
	if sa == nil && r.Ancestry != nil {
		if cast, ok := r.Ancestry.(scope.Ancestry); ok {
			sa = cast
		}
	}
	if sa != nil {
		ancestors, err := sa.Ancestors(ctx, b)
		if err != nil {
			return nil, err
		}
		chain := []scope.ScopeRef{owner}
		seen := map[scope.ScopeRef]bool{owner: true}
		for _, anc := range ancestors {
			if scope.Validate(anc.Ref) != nil || anc.Ref.TenantID != owner.TenantID {
				return nil, scope.ErrDenied
			}
			if !seen[anc.Ref] {
				seen[anc.Ref] = true
				chain = append(chain, anc.Ref)
			}
		}
		tenantRef := scope.ScopeRef{TenantID: owner.TenantID, Kind: "tenant", ID: owner.TenantID}
		if !seen[tenantRef] {
			chain = append(chain, tenantRef)
		}
		chain = append(chain, scope.ScopeRef{})
		return chain, nil
	}
	chain := []scope.ScopeRef{owner}
	switch owner.Kind {
	case "org.organization":
		if r.Ancestry == nil {
			return nil, scope.ErrAuthorityUnavailable
		}
		parent, ok, err := r.Ancestry.Parent(ctx, b)
		if err != nil {
			return nil, err
		}
		if ok {
			if scope.Validate(parent) != nil || parent.TenantID != owner.TenantID || parent.Kind != "org.enterprise" {
				return nil, scope.ErrDenied
			}
			chain = append(chain, parent)
		}
	case "org.enterprise", "tenant":
	default:
		return nil, scope.ErrKindUnsupported
	}
	if owner.Kind != "tenant" {
		chain = append(chain, scope.ScopeRef{TenantID: owner.TenantID, Kind: "tenant", ID: owner.TenantID})
	}
	// Zero ScopeRef represents the Global layer.
	chain = append(chain, scope.ScopeRef{})
	return chain, nil
}

func resolveOneTool(
	owner scope.ScopeRef,
	workspaceID string,
	scopes []scope.ScopeRef,
	toolName string,
	desc *aitools.ToolDescriptor,
	idx map[policyKey]ToolPolicyRecord,
	allowedTools map[string]struct{},
	ceilings resolvedCeilings,
) aitools.ToolPolicyOverride {
	var (
		enabled  *bool
		reqAppr  *bool
		takeFrom = func(rec ToolPolicyRecord) {
			if enabled == nil && rec.Enabled != nil {
				v := *rec.Enabled
				enabled = &v
			}
			if reqAppr == nil && rec.RequiresApproval != nil {
				v := *rec.RequiresApproval
				reqAppr = &v
			}
		}
	)

	// Priority 1: Workspace exact -> Workspace wildcard.
	if workspaceID != "" {
		if rec, ok := idx[policyKey{owner: owner, workspaceID: workspaceID, toolName: toolName}]; ok {
			takeFrom(rec)
		}
		if rec, ok := idx[policyKey{owner: owner, workspaceID: workspaceID, toolName: WildcardToolName}]; ok {
			takeFrom(rec)
		}
	}

	// Priorities 2-5: Current Scope -> Parent Enterprise -> Tenant -> Global.
	for _, sc := range scopes {
		if rec, ok := idx[policyKey{owner: sc, workspaceID: "", toolName: toolName}]; ok {
			takeFrom(rec)
		}
		if rec, ok := idx[policyKey{owner: sc, workspaceID: "", toolName: WildcardToolName}]; ok {
			takeFrom(rec)
		}
	}

	// Layer 5 fallback from unlocked coarse Settings & Code defaults.
	if enabled == nil {
		v := ceilings.defaultAIEnabled
		if desc != nil && desc.Origin == aitools.OriginExternal {
			v = v && ceilings.defaultMCPEnabled
		}
		enabled = &v
	}
	if reqAppr == nil && desc != nil {
		var v bool
		switch {
		case desc.Origin == aitools.OriginExternal:
			v = true
		case desc.Kind == aitools.KindCommand:
			if desc.AllowAutoApprove && ceilings.defaultAutoApproveLow && desc.RiskLevel == aitools.RiskLowWrite {
				v = false
			} else {
				v = true
			}
		default:
			v = false
		}
		reqAppr = &v
	}

	// Enforce template AllowedTools restriction.
	if len(allowedTools) > 0 {
		if _, ok := allowedTools[toolName]; !ok {
			f := false
			enabled = &f
		}
	}

	// Enforce hard un-overridable ceilings (features + settings.IsLocked).
	if ceilings.aiHardDisabled {
		f := false
		enabled = &f
	}
	if ceilings.mcpHardDisabled && desc != nil && desc.Origin == aitools.OriginExternal {
		f := false
		enabled = &f
	}
	if ceilings.approvalHardLocked {
		if desc == nil || desc.Kind == aitools.KindCommand || desc.Origin == aitools.OriginExternal {
			t := true
			reqAppr = &t
		}
	}

	// Enforce code-level AllowAutoApprove==false & OriginExternal ceilings when known.
	if desc != nil {
		eff := aitools.ResolveEffectivePolicy(*desc, aitools.ToolPolicyOverride{
			Enabled:          enabled,
			RequiresApproval: reqAppr,
		}, "")
		e := eff.Enabled
		r := eff.RequiresApproval
		enabled = &e
		reqAppr = &r
	}

	// Ensure unused import safety for slices if needed.
	_ = slices.Clone[[]string]
	return aitools.ToolPolicyOverride{
		Enabled:          enabled,
		RequiresApproval: reqAppr,
	}
}
