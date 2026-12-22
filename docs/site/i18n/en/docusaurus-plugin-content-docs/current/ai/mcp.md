---
title: Multi-Org Single-Install MCP Server & Client (modules/mcp)
sidebar_label: Multi-Org MCP Server & Client
description: Install one MCP endpoint and sign in once to operate across multiple organizations with heterogeneous live permissions, OIDC grant_id bridging, SSRF protection, and isolated stdio clients.
---

:::tip[New in v0.9.0]
`modules/mcp` is an optional nested Go sub-module encapsulating `github.com/modelcontextprotocol/go-sdk v1.9.1` without touching the root `go.mod` (no published `go get` tag yet).
:::

## 1. One Install, One Login, Automatic Multi-Org Support

Real users cannot install separate MCP servers or juggle multiple logins for each organization they belong to. `modules/mcp` therefore defaults to **`ScopeModeMultiOrg`**:

- **Single installation and sign-in**: Configure one MCP endpoint in the IDE or client and authenticate once via OIDC.
- **Live per-call authorization**: If a user is Admin in Org A and Viewer in Org B, every tool call resolves the target organization through `security/scope` and intersects permissions via `OAuthCeilingAuthorizer`: **effective permission = OAuth scopes intersected with live panGOlin organization permissions**.
- **Three scope modes**:
  - `ScopeModeMultiOrg`: Default when organization mode is enabled; seamlessly switches across 1 to N organizations.
  - `ScopeModeTenantOnly`: Locks every call to the caller's tenant scope.
  - `ScopeModeFixedOwner`: Locks specialized OAuth clients strictly to token `Extra["owner"]`.

## 2. Three Scope-Hint Channels & Conflict Rejection

`ScopeSelector` reconciles three candidate scope-hint sources and immediately rejects contradictory hints (or conflicts against `FixedOwner`) with `SCOPE_HINT_CONFLICT`:

1. HTTP headers: `X-Scope-Kind` and `X-Scope-ID`
2. MCP `_meta`: `pangolin/scope`
3. Argument envelope: `_pangolin_scope` (validated, bound, and stripped before entering the business handler)

Optionally register `NewCapabilityDiscoveryDef` to expose `mcp.capabilities`, letting a single connection inspect effective enabled tools and approval requirements inside any bound organization.

## 3. OIDC Integration & Grant Revalidation

Pair `modules/mcp` with `modules/oidcserver` (see [SSO, Extensions & Ops](../security/auth-modules/oidcserver/operations.md)):

- `oidcserver.ProtectMCP` attaches `grant_id` and exposes `CheckMCPGrant` to verify live grant validity.
- `mcp.TokenBridge` maps verified tokens into the canonical `security/identity.Pipeline` without altering API-key `security/identity.KeyDelegation`.
- `mcp.GrantRevalidator` re-checks grant revocation before executing deferred approved commands.

## 4. Transports & External MCP Client Hardening

- **Streamable HTTP (`StreamableHTTPHandler`)**: Clears response write deadlines via `http.ResponseController` so host `WriteTimeout` defaults do not sever SSE streams.
- **Stdio server (`ServeStdio`)**: Writes structured logs to `os.Stderr` to keep `stdout` strictly clean for JSON-RPC frames.
- **External MCP client (`NewExternalToolAdapter`)**:
  - `ValidateTargetURL` and `NewSSRFProtectedHTTPClient` block private/reserved IPs, internal hostnames, URL userinfo, IPv6 zone IDs, DNS rebinding, and cross-origin redirects.
  - `BuildStdioCommand` enforces binary and environment allowlists and cleans up child process trees on cancellation.
  - Unexpected remote schema or description drift fails closed.

```go
package example

import (
	"net/http"

	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/modules/aitools"
	pmcp "github.com/pangolin-framework/pangolin/modules/mcp"
	"github.com/pangolin-framework/pangolin/security/policy"
	"github.com/pangolin-framework/pangolin/security/scope"
)

func NewMultiOrgMCPHandler(
	resourceURL string,
	cat *aitools.Catalog,
	exec *aitools.Executor,
	scopeReg *scope.Registry,
	authz policy.Authorizer,
	clk clock.Clock,
) (http.Handler, error) {
	bridge, err := pmcp.NewTokenBridge(resourceURL)
	if err != nil {
		return nil, err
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
		return nil, err
	}
	return srv.StreamableHTTPHandler(nil), nil
}
```

## Next Steps

- [AI Model Abstraction & Tool Governance](overview-and-tools.md)
- [AI Workspaces, Policy Resolution & Governance](workspaces-and-policies.md)
- [SSO, Extensions & Ops (OIDC Server MCP setup)](../security/auth-modules/oidcserver/operations.md)
