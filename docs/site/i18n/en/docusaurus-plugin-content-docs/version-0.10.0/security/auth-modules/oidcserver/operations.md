---
title: SSO, extensions and troubleshooting
sidebar_label: SSO, Extensions & Ops
description: Configure claims, external sign-in, MCP, DCR and multiple nodes.
---

:::tip[New in v0.9.0]
This guide targets **v0.10.0**. Install the OIDC Server Go sub-module via `go get github.com/pangolin-framework/pangolin/modules/oidcserver@v0.10.0`.
:::

## SSO, logout and claims

- Non-MCP interactive clients can set `reuseConsent: true`. Reuse requires a matching session, account, client revision, ownership, MFA, callback and ordered scopes. Confirm logout in the same session. Without `id_token_hint` omit `post_logout_redirect_uri`. Local JSON logout returns 204.
- To include `tenant_id` in an ID token, enable `includeTenantID` on a non-MCP interactive client. For names set `userInfoClaims` to `["name"]`, implement `UserInfoClaimsProvider` and request `{"userinfo":{"name":{"essential":true}}}` in `claims`. After consent use Bearer authorization or a POST form with `access_token` for UserInfo. Never mix methods or put tokens in URLs.
- Confidential clients default to `client_secret_basic`. Register `client_secret_post` for form authentication at the token endpoint. Introspection and revocation still use Basic. S256 is required for public and MCP clients and recommended for other confidential clients. Use introspection for immediate status checks.

## External providers, MCP and operations

- For [external sign-in](../oidc.md), add `upstreamoidc.Method` through `AuthenticationProvider`, register `{issuer}/external/callback` and link local accounts. For multiple nodes set upstream `Config.StateStore` to `upstreamoidc.NewStateStore(tenant, manager, store)`. Each node owns its UOW manager.
- MCP and DCR are independently opt-in. Set resource and scopes on `Config.MCP`, route discovery to the same handler and wrap tools with `ProtectMCP`. Limit admission, capacity and scopes in `Config.DCR`. Keep the resource URL identical across registration, authorization and exchange. See [Multi-Org Single-Install MCP Server & Client](../../../ai/mcp.md) for `TokenBridge` and `CheckMCPGrant` integration.
- For `GET audit?action=oidc.login` configure `Config.AuditReader` and grant `audit.read`. Use `Config.SecurityLog` for denials and replays. Run `Server.RunCleanup` or call `Server.Cleanup` with an empty `Cursor` and follow `Next` until `Next.Kind` is empty. Invalidate verifier JWKS caches when revoking a key urgently.

## Troubleshooting

| Symptom | Check |
|---|---|
| Discovery 404 | HTTPS, Host and the proxy's handling of `/t/acme/` |
| Registration 401 or 403 | Current admin session, Origin and client permissions |
| Registration 409 | The ID exists. Run `login` |
| `invalid_grant` | Start again with a fresh code, matching `code_verifier` and identical callback |
| MFA fails across nodes | Shared challenge store, database, tenant keys and challenge expiration |
