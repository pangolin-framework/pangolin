---
title: Built-in Auth Modules Overview
sidebar_label: Built-in Auth Modules
description: Choose the right panGOlin built-in auth module by caller type (Accounts, OIDC, API Key, Device Login) and see how all four share one unified security/identity.Pipeline.
---

> **Where You Are in the Architecture**: `HTTP / CLI / S2S Entry →` **`[ modules/identity | modules/identity/oidc | modules/apikey | modules/deviceauth ]`** `→ security/identity.Pipeline → Resolve Tenant / Scope`
>
> **Recommended Prerequisites**: Read [Extensible Login & Authentication](../authentication.md) and [Persistent KeyRing](../keyring.md) first.

:::tip[New in v0.3.0]
**v0.3.0** ships four opt-in authentication modules covering **humans, devices, and services**, all verified live across **PostgreSQL 18.7, MySQL 8.4, and SQLite**.
:::

## 1. Pick the Right Module by Caller Type

You do **not** need to install all four modules at once. Pick only the module(s) matching who calls your API:

| Who Is Calling? | Module | Principal Kind Issued | Migration File | Full Integration Guide |
|---|---|---|---|---|
| **Human users (password / browser / app)** | `modules/identity` + `security/authn.KeyRingJWT` | `PrincipalUser` | `4400001_identity.sql` | [Accounts & Login](accounts.md) |
| **Users signing in with Google / corporate SSO** | `modules/identity/oidc` (isolated Go sub-module) | `PrincipalUser` | `4400002_identity_oidc.sql` | [OIDC External Login](oidc.md) |
| **External services / CI / cron jobs (S2S)** | `modules/apikey` | `PrincipalService` | `4500001_apikey.sql` | [API Key Auth](api-keys.md) |
| **Developer CLI / desktop / edge devices** | `modules/deviceauth` | `PrincipalUser` | `4600001_deviceauth.sql` | [Device Key Login](device-login.md) |

---

## 2. How All Four Modules Share One HTTP Pipeline

Every auth module implements **`security/identity.Verifier`** and plugs into a single **`security/identity.Pipeline`** at your composition root:

```text
Incoming HTTP Request
  │
  ▼  transport.OneCredential(...) (strictly AT MOST ONE credential source per request)
  ├─ Authorization: Bearer <jwt>         ──► idSvc.AccessTokenVerifier()  (BearerKind)
  ├─ Cookie: pangolin_sid=<session>      ──► idSvc.SessionVerifier()      (SessionKind)
  ├─ X-API-Key: pgak_...                 ──► apiKeySvc                    (APIKeyKind)
  └─ X-Device-Challenge: <id>.<sig>      ──► devSvc                       (DeviceKind)
  │
  ▼  security/identity.Pipeline.AuthenticateCredential(...)
  └─ Installs an immutable Principal into context.Context
     ➜ Downstream Tenant Resolvers, Scope Registries, Permissions, and UOWs never care how the caller logged in!
```

### Wiring Multiple Auth Modules into One `Pipeline`

```go title="Combine multiple auth modules into one unified Pipeline at startup ✅"
package main

import (
	"net/http"
	"strings"
	"time"

	"github.com/pangolin-framework/pangolin/modules/apikey"
	"github.com/pangolin-framework/pangolin/modules/deviceauth"
	modid "github.com/pangolin-framework/pangolin/modules/identity"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	secid "github.com/pangolin-framework/pangolin/security/identity"
	"github.com/pangolin-framework/pangolin/security/policy"
	transport "github.com/pangolin-framework/pangolin/transport/http"
)

func buildUnifiedAuthPipeline(
	idSvc *modid.Service,
	apiKeySvc *apikey.Service,
	devSvc *deviceauth.Service,
	baseAuthz policy.Authorizer,
	mgr uow.UnitOfWorkManager,
) (*secid.Pipeline, policy.Authorizer, transport.CredentialExtractor, error) {
	// 1. Register all four verifiers on one Pipeline (each owns a distinct Kind).
	pipe, err := secid.NewPipeline(
		idSvc.AccessTokenVerifier(), // Kind: BearerKind
		idSvc.SessionVerifier(),     // Kind: SessionKind
		apiKeySvc,                   // Kind: APIKeyKind (*apikey.Service implements Verifier directly)
		devSvc,                      // Kind: DeviceKind (*deviceauth.Service implements Verifier directly)
	)
	if err != nil {
		return nil, nil, nil, err
	}

	// 2. Wrap your base authorizer with apiKeySvc.Authorizer:
	//    - API key callers (PrincipalService) are strictly bounded to their granted permissions;
	//    - Human callers (PrincipalUser) delegate to baseAuthz as usual.
	unifiedAuthz := apiKeySvc.Authorizer(baseAuthz)

	// 3. Combine credential extractors: OneCredential fails closed if a request carries >1 credential.
	extractAPIKey := func(r *http.Request) (secid.Credential, bool, error) {
		v := strings.TrimSpace(r.Header.Get("X-API-Key"))
		if v == "" {
			return secid.Credential{}, false, nil
		}
		return secid.Credential{Kind: secid.APIKeyKind, Value: v}, true, nil
	}
	credentials := transport.OneCredential(
		transport.BearerCredentials(),
		transport.CookieCredentials("pangolin_sid"),
		extractAPIKey,
	)

	// Pass pipe.AuthenticateCredential and credentials into transport.EndpointConfig.
	_ = mgr
	_ = time.Second
	return pipe, unifiedAuthz, credentials, nil
}
```

---

## 3. Module-by-Module Implementation Guides

Jump directly to the module you need—each page walks through **migrations, Store wiring, Service configuration, HTTP mounting, and usage code**:

1. **[Accounts & Login (`modules/identity`)](accounts.md)** — Signup approval queue, Argon2id passwords, short-lived JWT + stateful sessions, refresh replay family revocation, TOTP 2FA, audited admin impersonation, and ready-to-mount HTTP endpoints.
2. **[OIDC External Login (`modules/identity/oidc`)](oidc.md)** — Isolated Go sub-module setup, Auth-Code + PKCE, dynamic encrypted providers, unbound `create`/`bind` HTTP handlers, and group-to-role sync.
3. **[API Key Auth (`modules/apikey`)](api-keys.md)** — Creator permission ceiling, zero-downtime rotation grace periods, `OnRevoked` hooks, expiry reminder jobs, and `Pipeline`/`Authorizer` wiring.
4. **[Device Key Login (`modules/deviceauth`)](device-login.md)** — Local Ed25519 keypairs, browser approval URL + fingerprint confirmation, Challenge-Response, signed HTTP request middleware, and dual-proof key rotation.
