---
title: Run an OIDC Server
sidebar_label: OIDC Server
description: Test a tenant-specific OpenID Provider, enable its management API and replace the login UI through dependency injection.
---

:::tip[New in v0.9.0]
This module is in development on `0.9.0-dev`. Its release version is undecided.
:::

Use `modules/oidcserver` to let other applications sign in through your accounts. To accept sign-ins from another provider, see [External login](oidc.md).

## Run a local login flow

Check out a revision containing this module, install the project's Go toolchain and run this command from the repository root.

```sh
go -C modules/oidcserver test -count=1 -v ./...
```

`TestUC_OP_01_ProviderLifecycle/sqlite` starts a temporary database and HTTPS service, signs in using the authorization code flow with PKCE and verifies the ID token. External databases are skipped by default. See the module README for the three-engine setup. Keep the test administrator header confined to tests.

## Mount the provider and customize login

1. Configure [Identity](accounts.md), KeyRing, audit and the unit of work. Apply the module migrations. Assign each tenant a fixed `https://host/t/{tenant}` issuer and enforce permissions through `Config.Authorize`.
2. Register `oidcserver.Module` and `interactionui.Module` together. After startup, mount `Server(tenant)` under its tenant path. Check the issuer at `/t/{tenant}/.well-known/openid-configuration`.
3. To customize the login form, supply `login.html` through `interactionui.Module.Overrides`. To replace all pages, call `ReplaceContract` for `InteractionUI` in `PostConfigure`. Preserve the form action and `csrf` field supplied by the server. See `interactionui/ui_test.go` for a runnable example.
4. Optionally mount `Server.Admin` at `/t/{tenant}/api/v1/oidc-admin/`. The host must verify a separate administrator session, MFA and CSRF for writes. Start with `GET capabilities` to check permissions. No administration pages are included.

## Reuse sign-in and protect MCP tools

Use `SessionResolver` to supply an existing Identity session. The OP checks the tenant, authentication time and MFA policy before proceeding to consent. An `AuthenticationProvider` can offer both passwords and `upstreamoidc.Method`. Register `{issuer}/external/callback` upstream and link the local account first. See `bridge_test.go` for the wiring.

MCP and DCR are independently opt-in. Configure the resource URL and scopes in `Config.MCP`, wrap the tool service with `ProtectMCP` and route resource and authorization server discovery requests to that handler. To register public clients dynamically, set admission, capacity and scopes in `Config.DCR`. Use the same MCP resource URL for the registration policy, authorization and code exchange. See `mcp_test.go` for a runnable example.
