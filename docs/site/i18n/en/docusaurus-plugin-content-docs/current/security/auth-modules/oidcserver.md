---
title: OIDC Server (modules/oidcserver)
sidebar_label: OIDC Server
description: Connect a reports app to Identity, register a client, exchange a code with PKCE, verify an ID token, and mount the provider in your Go application.
---

> **Where this fits**   Reports app (RP) → **`modules/oidcserver` (OP)** → `modules/identity` authenticates the employee → the RP receives a code
>
> **Prerequisites**   [Accounts and sign-in](accounts.md) · [KeyRing](../keyring.md) · [Authorization](../authorization.mdx)

:::tip[New in v0.9.0]
This guide targets **v0.10.0**. Install the OIDC Server Go sub-module via `go get github.com/pangolin-framework/pangolin/modules/oidcserver@v0.10.0`.
:::

Your employees already have accounts. How can a new reports app sign them in without collecting their passwords?

Employees sign in at panGOlin. The reports app exchanges a one-time authorization code for tokens and verifies the ID token's signature, issuer and audience. It identifies the employee by `(iss, sub)` and sends the access token to the reports API. Local Identity accounts are sufficient.

| Goal | Start here |
|---|---|
| Share your sign-in service with other applications | Follow this guide to issue tokens |
| Sign users in with Google or an enterprise provider | [External sign-in](oidc.md) |
| Keep a local JWT API or deploy offline | [Identity](accounts.md) supports `Service.Login`, `Refresh` and `AccessTokenVerifier()` without this module |

## Choose a task

The OIDC Server exposes protocol endpoints and a headless API. The host owns presentation.

- **[Local sign-in and code exchange](oidcserver/quickstart.md)**　Start with SQLite and HTTPS, register the reports app and verify the result.
- **[Integrate with a Go application](oidcserver/host.md)**　Connect migrations, keys, Identity, authorization, admin APIs and Root DI.
- **[Minimal sign-in UI](oidcserver/login.md)**　Handle sign-in, MFA, consent and logout in your host while keeping JSON clients.
- **[SSO, extensions and troubleshooting](oidcserver/operations.md)**　Configure claims, external sign-in, MCP, DCR and multiple nodes.
