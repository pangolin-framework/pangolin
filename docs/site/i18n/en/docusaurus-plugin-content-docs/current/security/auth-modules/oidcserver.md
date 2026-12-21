---
title: Run an OIDC Server
sidebar_label: OIDC Server
description: Test a tenant-specific OpenID Provider, enable its management API and replace the login UI through dependency injection.
---

:::tip[New in v0.9.0]
This module is in development on `0.9.0-dev`. Its release version is undecided.
:::

Use `modules/oidcserver` to let other applications sign in through your accounts. To accept sign-ins from another provider, see [External login](oidc.md).

## Keep using local JWTs

For a standalone or isolated deployment, keep [Identity](accounts.md), its signing keys, issuer, audience and session store. Use `Service.Login` and `Service.Refresh` to obtain local JWTs and `Service.AccessTokenVerifier()` to verify them. Only Identity migrations are needed. You can omit the OIDC Server, upstream provider, OAuth clients and discovery endpoints.

When both modes run together, keep the existing JWT verifier on your API routes. Give the OP its own `oidc.<tenant>` signing purpose, issuer and audience. Select the verifier by route and reject mismatched credentials.

## Run a local login flow

Check out a revision containing this module, install the project's Go toolchain and run this command from the repository root.

```sh
go -C modules/oidcserver test -count=1 -v ./...
```

`TestUC_OP_01_ProviderLifecycle/sqlite` starts a temporary database and HTTPS service, signs in using the authorization code flow with PKCE and verifies the ID token. External databases are skipped by default. See the module README for the three-engine setup. Keep the test administrator header confined to tests.

## Mount the provider and customize login

Set `Config.Identity` to `identityadapter.New(svc, cfg)` using the existing Identity service and the same configuration used to create it. A custom provider can implement `oidcserver.Identity` directly. External-only providers can omit `PasswordAuthenticator`. For the built-in Organization provider, use `database.CatalogMembership` across nodes.

1. Configure [Identity](accounts.md), KeyRing, audit and the unit of work. Apply the module migrations. Assign each tenant a fixed `https://host/t/{tenant}` issuer and enforce permissions through `Config.Authorize`.
2. Register `oidcserver.Module` alone for JSON interactions. For HTML pages, also register `oidcui.Module` from the separate `pangolin-ui/modules/oidcserver` project. After startup, mount `Server(tenant)` under its tenant path. Check the issuer at `/t/{tenant}/.well-known/openid-configuration`.
3. To customize the login form, supply `login.html` through `oidcui.Module.Overrides`. To replace all pages, call `ReplaceContract` for `InteractionUI` in `PostConfigure`. Preserve the form action and `csrf` field supplied by the server. See `pangolin-ui/modules/oidcserver/ui_test.go` for a runnable example.
4. Optionally mount `Server.Admin` at `/t/{tenant}/api/v1/oidc-admin/`. The host must verify a separate administrator session, MFA and CSRF for writes. Start with `GET capabilities` to check permissions. No administration pages are included.

## Configure client authentication, consent and logout

Public and MCP clients must use PKCE. Other confidential clients should use it. For PKCE, send `code_challenge_method=S256` and a matching `code_challenge` at authorization. Send the original `code_verifier` at exchange. Interactive confidential clients default to `client_secret_basic`. For form credentials at the token endpoint, set `tokenEndpointAuthMethod` to `client_secret_post`. Use only the registered method. Introspection and revocation still use Basic. Keep secrets out of form logs.

Consent is interactive by default. Interactive clients outside MCP can enable `reuseConsent`. With `prompt=none`, an active approval must match the session, account, client revision, owner permissions, MFA status, redirect URI and ordered scopes. Restart interactively on `login_required` or `consent_required`. Revoking the original consent invalidates derived grants at the OP. Use introspection when resource servers need immediate revocation.

Logout always requires confirmation in the same session. Omit `post_logout_redirect_uri` when no `id_token_hint` is available. Local completion renders the form-free `signed-out` step in HTML or returns HTTP 204 for JSON clients. Support this step in custom `InteractionUI` implementations.

## Control ID token and UserInfo disclosures

Before upgrading, check whether existing RPs read `tenant_id` from ID tokens. It is omitted by default. Interactive clients outside MCP can set `includeTenantID: true`. Access tokens retain tenant binding. A policy edit changes the client revision and requires fresh authorization.

In Root DI, replace `ACRProvider` and `UserInfoClaimsProvider` independently with `ReplaceContract` in `PostConfigure`. When calling `New` directly, set `Config.ACR` and `Config.UserInfo` instead. Both default to no additional data.

- Derive ACR from a verified session. Deploy consistent supported values across nodes. Never echo `acr_values` or guess upstream assurance. An unmet essential `acr` fails authorization.
- For a name, enable `["name"]` in the client's `userInfoClaims`. Send `{"userinfo":{"name":{"essential":true}}}` in the authorization request's `claims` parameter. After consent, use the `Authorization: Bearer` header at UserInfo. The OP rechecks the grant and `claim.issue`. You can also send `access_token` in an `application/x-www-form-urlencoded` POST body. Use one method per request and keep tokens out of URLs.

Custom consent pages should describe disclosures from `View.IncludeTenantID` and `View.UserInfoClaims`. Use `View.LogoutError` to select a fixed message without exposing tokens or redirect URIs.

## Reuse sign-in and protect MCP tools

Use `SessionResolver` to supply an existing Identity session. The OP checks the tenant, authentication time and MFA policy before proceeding to consent. An `AuthenticationProvider` can offer both passwords and `upstreamoidc.Method`. Register `{issuer}/external/callback` upstream and link the local account first. See `bridge_test.go` for the wiring.

MCP and DCR are independently opt-in. Configure the resource URL and scopes in `Config.MCP`, wrap the tool service with `ProtectMCP` and route resource and authorization server discovery requests to that handler. To register public clients dynamically, set admission, capacity and scopes in `Config.DCR`. Use the same MCP resource URL for the registration policy, authorization and code exchange. See `mcp_test.go` for a runnable example.

## Configure the sign-in page, audit access and cleanup

The default pages use the Dawn palette (`dawn`) and the `mist` background. Set `Language` (`zh-Hant`, `en`, `ja`), `Palette` (`dawn`) and `Background` (`plain`, `mist`) in `Config.Brand` for each tenant. If `Logo` is `portal`, serve `/oidc-brand/portal.svg` on the same origin. Keep the `{issuer}/login.css` route available.

`oidcserver.AdminOpenAPI()` returns the management API contract as OpenAPI 3.0.3 JSON. To query audit events, apply `audit.MigrationsFor` followed by `audit.ChainMigrationsFor`. Pass the manager from `audit.NewManager` to `Config.AuditReader`. Use an admin session with `audit.read` to call `GET audit?action=oidc.login`. Without a reader, this endpoint returns 404.

`Config.Lifetimes` uses seconds. Leave the struct empty for defaults. Schedule `Server.Cleanup` with an empty `Cursor`. After each successful batch, pass `Next` to the next call until `Next.Kind` is empty. Alternatively, run `Server.RunCleanup` in a host worker and cancel its context to stop it.

For multiple replicas, pass the store returned by `upstreamoidc.NewStateStore(tenant, manager, store)` to the Identity OIDC client's `Config.StateStore`. Share the tenant database, record encryption keys and signing keys. Give each instance its own UOW manager. Access upstream state only with the bound OP service context outside a transaction. See `keycloak_test.go` for an example.

Pass the service returned by `audit.NewSecurityLog` to `Config.SecurityLog` to log failed logins, denied consent and refresh token replay after the request transaction ends. Configure durable log storage and alerts.

For emergency rotation, revoke the affected key, verify the public keys in JWKS and invalidate verifier caches. A verifier with a cached key can still accept an old token. Routes requiring immediate enforcement should fetch keys for every request and deny access if the fetch fails.
