---
title: AI Workspaces, Policy Resolution & Governance (modules/aiworkspace)
sidebar_label: AI Workspaces & Policies
description: Precedence conflict matrix, complete wiring code, reference-only MCP credentials, and permission boundaries for multi-tenant AI governance.
---

> **Where you are**　Platform Ops (`features` / `settings`) → Enterprise / Org Admin → **`modules/aiworkspace`** → implements `aitools.ToolPolicyStore`
>
> **Prerequisites**　[AI Models & Tools](overview-and-tools.md) · [Settings](../platform/settings.mdx) · [Feature Flags](../platform/features.md)

:::tip[New in v0.9.0]
`modules/aiworkspace` and `modules/aiworkspace/database` (migration `4950003_aiworkspace.sql`, 3 `ScopeAware` tables) support PostgreSQL `ENABLE` / `FORCE RLS`, MySQL 8.4, and SQLite.
:::

In any multi-tenant SaaS, requirements collide: **Platform Ops needs an instant kill-switch for all AI/MCP traffic plus mandatory approval locks, while Org A wants a read-only support bot and Org B wants to connect an external MCP server without ever storing plaintext API keys in SQL.**

`modules/aiworkspace` resolves every conflict with one **non-overridable hard-ceiling chain**:

```text
  [1] platform/features (Ceiling: true)         ← Highest hard ceiling (ai.enabled / ai.mcp.enabled)
  [2] platform/settings (IsLocked == true)      ← Locked operator config; cannot be relaxed below
  [3] Code safety ceilings                      ← AllowAutoApprove: false / OriginExternal
  ─────────────────────────────────────────────── (Top 3 layers can never be overridden)
  [4] Workspace > Current Scope > Parent Enterprise > Tenant > Global > unlocked defaults
```

### How Real Conflicts Evaluate

| Scenario | Upper / Code Constraint | Workspace / Org Attempt | Effective Outcome |
|---|---|---|---|
| Platform kills MCP | `settings.IsLocked("ai.mcp.enabled") = true` (`false`) | Org A sets `enabled: true` | **Rejected (`AIWORKSPACE_POLICY_LOCKED`)**; stays disabled |
| High-risk refund tool | `refund.issue` has `AllowAutoApprove: false` | Workspace sets `requires_approval: false` | **Rejected (`AIWORKSPACE_POLICY_LOCKED`)**; approval required |
| Low-risk tool override | Unlocked and auto-approve allowed | Enterprise disables `docs.export`; Org A unset | Inherits Enterprise: **`docs.export` disabled** |
| Field-by-field inheritance | Enterprise sets `enabled: true`, `requires_approval: true` | Workspace sets only `enabled: false` | `enabled` is `false`; `requires_approval` stays `true` |

---

## Step 1: Apply Migration `4950003` & Register Definitions

Add `aiworkspacedb.MigrationsFor(d.Engine)` to your migrations, then register:

- Permissions: `aiworkspace.RegisterPermissions(policyBuilder)`
- Coarse settings: `aiworkspace.SettingDefinitions()` (`ai.enabled`, `ai.mcp.enabled`, `ai.tools.default_auto_approve_low_risk`)
- Ceiling feature flags: `aiworkspace.FeatureDefinitions()` (`ai.enabled`, `ai.mcp.enabled`, both marked `Ceiling: true`)

## Step 2: Declare Immutable Templates & Plug `PolicyResolver` into `Executor`

`TemplateRegistry` stores code-declared `(ID, Version)` blueprints (strict SemVer), frozen via `Seal()`. `PolicyResolver` implements `aitools.ToolPolicyStore` using a single batch read (`ReadToolPoliciesBatch`) and plugs straight into `aitools.ExecutorConfig.PolicyStore` or `mcp.ServerConfig.PolicyStore`:

```go title="workspace_governance.go"
package example

import (
	"context"
	"database/sql"
	"io/fs"

	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/modules/aitools"
	"github.com/pangolin-framework/pangolin/modules/aiworkspace"
	aiworkspacedb "github.com/pangolin-framework/pangolin/modules/aiworkspace/database"
	"github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/migration"
	"github.com/pangolin-framework/pangolin/security/policy"
)

func MigrateWorkspace(ctx context.Context, db *sql.DB, d database.Dialect) error {
	sources := migration.JoinFS(map[string]fs.FS{
		"aiworkspace": aiworkspacedb.MigrationsFor(d.Engine),
	})
	runner, err := migration.New(db, d, sources, 4950003, 5000000)
	if err != nil {
		return err
	}
	return runner.Apply(ctx, []migration.ModuleMigrations{
		{Module: "aiworkspace", Directory: "aiworkspace"},
	})
}

func WireWorkspaceGovernance(
	db *sql.DB,
	d database.Dialect,
	cat *aitools.Catalog,
	authz policy.Authorizer,
	settingsRes aiworkspace.SettingsResolver,
	featEval aiworkspace.FeatureEvaluator,
	clk clock.Clock,
) (*aiworkspace.Service, *aiworkspace.PolicyResolver, error) {
	store, err := aiworkspacedb.NewStore(db, d)
	if err != nil {
		return nil, nil, err
	}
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

## Step 3: Day-2 Operations: Workspaces, Policies & Reference-Only MCP Links

```go title="workspace_ops.go"
package example

import (
	"context"

	"github.com/pangolin-framework/pangolin/modules/aiworkspace"
)

func SetupSupportWorkspace(ctx context.Context, svc *aiworkspace.Service) error {
	_, err := svc.CreateWorkspace(ctx, aiworkspace.CreateWorkspaceInput{
		ID:              "support-bot",
		TemplateID:      "support-assistant",
		TemplateVersion: "1.0.0",
		Name:            "Customer Support Bot",
	})
	if err != nil {
		return err
	}
	enabled := true
	if _, err := svc.SetToolPolicy(ctx, aiworkspace.ToolPolicyRecord{
		WorkspaceID: "support-bot",
		ToolName:    "docs.search",
		Enabled:     &enabled,
	}, 0); err != nil {
		return err
	}
	// Only keyring://, env://, or vault:// references are accepted; never plaintext secrets
	_, err = svc.CreateMCPConnection(ctx, aiworkspace.MCPConnection{
		ID:          "partner-docs",
		WorkspaceID: "support-bot",
		Name:        "Partner Docs MCP",
		Transport:   "http",
		EndpointURL: "https://mcp.partner.example/mcp",
		SecretRef:   "vault://mcp/partner-docs/token",
		Enabled:     true,
	})
	return err
}
```

External MCP connection guardrails:
- **Allowed credential references**: `keyring://...`, `env://...`, `vault://...`
- **Immediately rejected**: tokens matching `sk-`, `ghp_`, `xox`, `bearer`, `@`, or spaces (`AIWORKSPACE_SECRET_PLAINTEXT_FORBIDDEN`); private or non-HTTPS URLs (`AIWORKSPACE_ENDPOINT_DENIED`); stdio commands containing shell metacharacters.

## Permission Boundary Matrix

| Permission | Grants | **Never** Grants |
|---|---|---|
| `aiworkspace.use` | Interact with enabled workspaces in the current scope | Modifying templates, policies, or connections |
| `aiworkspace.manage` | Create, update, and disable workspaces and tool policies | **Never** reads other users' conversations or plaintext secrets |
| `aiworkspace.connections.manage` | Manage reference-only external MCP connections | **Never** bypasses SSRF or plaintext-secret checks |
| `aitools.approval.decide` | Approve, reject, or cancel pending tool approvals in scope | **Never** relaxes platform locks or code ceilings |

## Troubleshooting

| Error Code | Cause & Fix |
|---|---|
| `AIWORKSPACE_POLICY_LOCKED` | Attempted to relax a rule locked by `platform/settings` or code ceiling (`AllowAutoApprove: false` / `OriginExternal`) |
| `AIWORKSPACE_SECRET_PLAINTEXT_FORBIDDEN` | `SecretRef` looks like inline credential material; switch to `keyring://`, `env://`, or `vault://` |
| `AIWORKSPACE_ENDPOINT_DENIED` | Endpoint points to a private/reserved IP or uses plain HTTP |
| `AIWORKSPACE_CONFLICT` | Stale CAS `expectedRevision`; reload latest `Revision` and retry |
| `AIWORKSPACE_DISABLED` | Workspace was disabled via `DisableWorkspace`; new calls and resumed runs are denied immediately |

## Next Steps

- **[AI, Tools & MCP Overview](index.md)**: Return to the architecture map and `go.work` setup table.
- **[Multi-Org Single-Install MCP Server & Client](mcp.md)**: Plug `PolicyResolver` into `mcp.ServerConfig.PolicyStore` so each organization sees its exact effective tool list.
