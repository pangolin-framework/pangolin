---
title: Multi-Org Single-Install MCP Server & Client (modules/mcp)
sidebar_label: Multi-Org MCP Server & Client
description: Follow Alice (Admin in Org A, Viewer in Org B) to install one MCP endpoint and sign in once across multiple organizations, with real JSON examples, OIDC grant_id bridging, and SSRF protection.
---

> **Where you are**　IDE / Claude / Cursor → **`oidcserver.ProtectMCP`** → **`modules/mcp` (`TokenBridge` + `ScopeSelector`)** → `aitools.Executor`
>
> **Prerequisites**　[AI Models & Tools](overview-and-tools.md) · [Organizations](../security/organizations.md) · [SSO, Extensions & Ops](../security/auth-modules/oidcserver/operations.md)

:::tip[New in v0.9.0]
`modules/mcp` is an optional nested Go sub-module wrapping `github.com/modelcontextprotocol/go-sdk v1.9.1` with zero new third-party packages in the root `go.mod`; install with `go get github.com/pangolin-framework/pangolin/modules/mcp@v0.10.0`.
:::

Suppose **Alice** belongs to two organizations: she is **Admin** in Taipei HQ (`org-a`, can search and refund) and **Viewer** in Kaohsiung Branch (`org-b`, search only, no refunds).

**No user can install two separate MCP servers and maintain two logins.** `modules/mcp` therefore defaults to `ScopeModeMultiOrg`, letting Alice **install once and sign in once via OIDC** while enforcing her live panGOlin permissions per organization on every single call:

```text
  Alice's IDE (one MCP install + one OIDC login)
        │  Authorization: Bearer <access_token (client_id, grant_id, scopes)>
        ▼
  oidcserver.ProtectMCP        ── Verifies JWT signature, resource/aud & grant_id
        ▼
  mcp.TokenBridge              ── Bridges into security/identity.Pipeline (leaves KeyDelegation intact)
        ▼
  mcp.ScopeSelector            ── Reconciles Header / _meta / _pangolin_scope
        │                         • Conflicting hints → immediate SCOPE_HINT_CONFLICT
        │                         • Strips _pangolin_scope before entering business handler
        ▼
  mcp.OAuthCeilingAuthorizer   ── Effective = OAuth Scopes ∩ live panGOlin org permission
        ▼
  aitools.Executor             ── org-a Admin allowed (or approval pause) / org-b Viewer denied
```

---

## Step 1: Add the Sub-Module & Wire `oidcserver`

Add `modules/mcp` via `go work` during local development:

```sh
go work init . ../pangolin ../pangolin/modules/mcp ../pangolin/modules/oidcserver
```

Create `TokenBridge` and `Server`, wrap `StreamableHTTPHandler` with `opServer.ProtectMCP`, and build a `GrantRevalidator` so delayed approvals re-check live grant revocation:

```go title="mcp_server.go"
package example

import (
	"net/http"

	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/modules/aitools"
	pmcp "github.com/pangolin-framework/pangolin/modules/mcp"
	op "github.com/pangolin-framework/pangolin/modules/oidcserver"
	"github.com/pangolin-framework/pangolin/security/policy"
	"github.com/pangolin-framework/pangolin/security/scope"
)

func MountMultiOrgMCP(
	resourceURL string,
	opServer *op.Server,
	cat *aitools.Catalog,
	exec *aitools.Executor,
	scopeReg *scope.Registry,
	authz policy.Authorizer,
	clk clock.Clock,
) (http.Handler, pmcp.GrantRevalidator, error) {
	bridge, err := pmcp.NewTokenBridge(resourceURL)
	if err != nil {
		return nil, pmcp.GrantRevalidator{}, err
	}
	srv, err := pmcp.NewServer(pmcp.ServerConfig{
		Name:       "pangolin-mcp",
		Version:    "1.0.0",
		Catalog:    cat,
		Executor:   exec,
		Registry:   scopeReg,
		Bridge:     bridge,
		Authorizer: authz,
		Selector:   pmcp.ScopeSelector{Mode: pmcp.ScopeModeMultiOrg},
		Clock:      clk,
	})
	if err != nil {
		return nil, pmcp.GrantRevalidator{}, err
	}
	protected, err := opServer.ProtectMCP(srv.StreamableHTTPHandler(nil), "read", "write")
	if err != nil {
		return nil, pmcp.GrantRevalidator{}, err
	}
	revalidator := pmcp.GrantRevalidator{
		Resource: resourceURL,
		Check:    opServer.CheckMCPGrant,
	}
	return protected, revalidator, nil
}
```

> **Tip**: For local CLI/stdio MCP hosting, call `srv.ServeStdio(ctx, transport)` with `ServerConfig.StdioIdentity`; logs default to `os.Stderr` so JSON-RPC `stdout` stays clean.

## Step 2: Pick a Scope Mode & Enable Capability Discovery

| Mode | Best For | Target Scope Source |
|---|---|---|
| `ScopeModeMultiOrg` (default) | Organization-enabled apps with users in 1 to N orgs | Per-call Header / `_meta` / `_pangolin_scope` |
| `ScopeModeTenantOnly` | Simple multi-tenant apps without organizations | Auto-bound to caller's tenant scope |
| `ScopeModeFixedOwner` | Dedicated bots or single-org OAuth clients | Strictly locked to token `Extra["owner"]` |

To let clients ask "which tools can Alice run in `org-a`, and which require approval?", register `mcp.capabilities` before sealing your `Catalog`:

```go
capDef := pmcp.NewCapabilityDiscoveryDef(cat, authz, policyStore, []string{"org.organization"})
// Pass capDef to aitools.RegisterQuery(reg, capDef) before calling reg.Seal()
```

## Step 3: Wire Walkthrough (Real Request & Response JSON)

Using the same single connection and token:

### Case A: Missing target org → `SCOPE_REQUIRED`

```json
// Calling docs.search without any scope hint
{ "keyword": "SLA" }

// Response (isError: true)
{ "code": "SCOPE_REQUIRED", "message": "target organization scope required; call organization discovery tool first" }
```

### Case B: Targeting Taipei HQ `org-a` (Admin) → Allowed or Paused for Approval

```json
// Calling refund.issue with _pangolin_scope (stripped before entering business handler)
{
  "order_id": "ORD-1001",
  "amount": 500,
  "_pangolin_scope": { "kind": "org.organization", "id": "org-a" }
}

// High-risk write response (isError: true)
{
  "code": "APPROVAL_REQUIRED",
  "message": "tool execution paused pending human approval; not executed yet",
  "approval_id": "ap-01J..."
}
```

### Case C: Same Connection Targeting Kaohsiung Branch `org-b` (Viewer) → `PERMISSION_DENIED`

```json
{
  "order_id": "ORD-2002",
  "amount": 300,
  "_pangolin_scope": { "kind": "org.organization", "id": "org-b" }
}

// Response (isError: true)
{ "code": "PERMISSION_DENIED", "message": "permission denied for target scope" }
```

### Case D: Conflicting Header vs Argument → `SCOPE_HINT_CONFLICT`

If HTTP header `X-Scope-ID` says `org-a` while `_pangolin_scope.id` says `org-b`, the call is rejected immediately—panGOlin never guesses which organization to mutate.

## Step 4: Connect to External MCP Servers Safely (Client Side)

When acting as an MCP client against third-party servers, always use the built-in hardening helpers:

- **HTTPS & SSRF protection**: Call `pmcp.ValidateTargetURL(rawURL, false, false)` and `pmcp.NewSSRFProtectedHTTPClient(timeout, false)` to pin resolved IPs at dial time and block private/reserved ranges, internal hosts, userinfo, IPv6 zone IDs, DNS rebinding, and cross-origin redirects.
- **Stdio isolation**: Use `pmcp.BuildStdioCommand(ctx, cfg)` with `AllowedBinaries`, `EnvAllowlist`, and automatic child process-tree cleanup on cancellation.
- **Schema drift rejection**: `pmcp.NewExternalToolAdapter(sourceID, clientSession)` fails closed if a remote tool's description or schema changes unexpectedly.

## Troubleshooting

| Symptom | Check & Fix |
|---|---|
| Streamable HTTP drops after ~6 seconds | Host `http.Server.WriteTimeout` killed SSE; ensure requests pass through `srv.StreamableHTTPHandler(...)` (clears write deadline via `http.ResponseController`) |
| Stdio JSON-RPC parsing fails | Something wrote logs to `os.Stdout`; keep logs on `os.Stderr` (`NewServer` default) |
| Approved delayed command still rejected | Confirm `GrantRevalidator` calls `opServer.CheckMCPGrant` and verify the user did not revoke the OIDC grant while approval was pending |
| `SCOPE_HINT_CONFLICT` | Check for mismatched `X-Scope-Kind`/`X-Scope-ID`, `_meta["pangolin/scope"]`, and `_pangolin_scope` values |

## Next Steps

- **[AI Agent Runtime & SSE Streaming](agent-runtime.md)**: Embed a multi-turn streaming assistant with approval pause/resume.
- **[AI Workspaces & Policies](workspaces-and-policies.md)**: Manage `ai.mcp.enabled` kill-switches and per-tool policies across organizations.
