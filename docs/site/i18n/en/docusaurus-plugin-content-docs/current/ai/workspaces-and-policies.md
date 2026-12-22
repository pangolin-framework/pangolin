---
title: AI Workspaces, Policy Resolution & Governance (modules/aiworkspace)
sidebar_label: AI Workspaces & Policies
description: Immutable SemVer workspace templates, reference-only MCP credentials, hard-ceiling batch policy resolution, and three-database persistence.
---

:::tip[New in v0.9.0]
`0.9.0-dev` adds `modules/aiworkspace` and `modules/aiworkspace/database` (migration `4950003_aiworkspace.sql`, 3 `ScopeAware` tables supporting PostgreSQL `ENABLE` / `FORCE RLS`, MySQL 8.4, and SQLite).
:::

## 1. Immutable Templates & Reference-Only MCP Connections

- **`TemplateRegistry`**: Code-declared immutable blueprints keyed by `(ID, Version)` (strict SemVer) and locked via `Seal()`. Workspaces pin an exact template version and `AllowedTools` allowlist.
- **`Service`**: Provides optimistic-lock CAS CRUD/disable operations for Workspaces, per-tool policies, and external MCP connections.
- **Reference-only credentials (zero plaintext secrets)**: `MCPConnection` accepts only `keyring://`, `env://`, or `vault://` references. Plaintext secrets, SSRF-prone endpoints, and unsafe stdio shell metacharacters are rejected (`ErrSecretPlaintextForbidden`, `ErrEndpointDenied`).

## 2. Permissions & Hard-Ceiling Policy Resolution

`RegisterPermissions` declares 4 governance permissions (`aiworkspace.use`, `aiworkspace.manage`, `aiworkspace.connections.manage`, and `aitools.approval.decide`). `PolicyResolver` implements `aitools.ToolPolicyStore` using a single batch read (`ReadToolPoliciesBatch`) with strict precedence:

1. **`platform/features` hard ceilings** (`Ceiling: true`: `ai.enabled`, `ai.mcp.enabled`; see [Feature Flags](../platform/features.md))
2. **Locked `platform/settings` keys** (`IsLocked(key) == true`: `ai.enabled`, `ai.mcp.enabled`, `ai.tools.default_auto_approve_low_risk`; see [Settings](../platform/settings.mdx))
3. **Code ceilings** (`AllowAutoApprove == false` and `OriginExternal` remain immutable hard constraints)
4. **Per-field independent inheritance**: `Workspace > Current Scope > Parent Enterprise > Tenant > Global > unlocked Settings / code default`

Mutable workspace or scope rules can **never** override the top three hard ceilings.

```go
package example

import (
	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/modules/aitools"
	"github.com/pangolin-framework/pangolin/modules/aiworkspace"
	"github.com/pangolin-framework/pangolin/security/policy"
)

func WireWorkspaceGovernance(
	store aiworkspace.Store,
	cat *aitools.Catalog,
	authz policy.Authorizer,
	settingsRes aiworkspace.SettingsResolver,
	featEval aiworkspace.FeatureEvaluator,
	clk clock.Clock,
) (*aiworkspace.Service, *aiworkspace.PolicyResolver, error) {
	tpls := aiworkspace.NewTemplateRegistry()
	if err := tpls.Register(aiworkspace.Template{
		ID:           "support-assistant",
		Version:      "1.0.0",
		DisplayName:  "Support Assistant",
		DefaultModel: "gpt-4.1-mini",
		Instructions: "Answer questions using only authorized tools.",
		AllowedTools: []string{"docs.search"},
	}); err != nil {
		return nil, nil, err
	}
	tpls.Seal()

	svc, err := aiworkspace.NewService(aiworkspace.ServiceConfig{
		Store:      store,
		Templates:  tpls,
		Catalog:    cat,
		Authorizer: authz,
		Settings:   settingsRes,
		Clock:      clk,
	})
	if err != nil {
		return nil, nil, err
	}
	resolver := &aiworkspace.PolicyResolver{
		Store:     store,
		Templates: tpls,
		Catalog:   cat,
		Settings:  settingsRes,
		Features:  featEval,
	}
	return svc, resolver, nil
}
```

## Next Steps

- [AI Model Abstraction & Tool Governance](overview-and-tools.md)
- [Multi-Org Single-Install MCP Server & Client](mcp.md)
- [AI Agent Runtime & SSE Streaming](agent-runtime.md)
