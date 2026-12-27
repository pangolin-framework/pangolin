---
title: Extensible Login and Authentication
sidebar_label: Authentication
description: Learn how panGOlin separates credential extraction, login verification, and trusted identity installation to support JWT, sessions, or custom authentication modules seamlessly.
---

> **Where You Are in the Architecture**: `HTTP Entry → Trace/Timeout →` **`[ Authenticate (Extract Credentials → Verifier → Pipeline Installs Trusted Identity) ]`** `→ Resolve Tenant → Resolve Scope → Permission`
>
> **Recommended Prerequisite**: Read the [Architecture Overview](../concepts/architecture.md) first to understand the full request pipeline.

## Why Doesn't panGOlin Hardcode JWT for Authentication?

Many frameworks assume "every API only uses Bearer JWT." When a team later needs to support:
- **Cookie Sessions** for a browser admin console,
- **API Keys** for external system integrations, or
- **MFA, OIDC, or Device Login** in the future,

they are forced to rewrite the entire HTTP middleware stack and downstream services.

panGOlin splits authentication into **"pluggable `Verifier` + unified trusted `Pipeline`”**:

```text
HTTP Request
  │
  ▼  1. transport/http.CredentialExtractor
  │     Extracts credentials from explicit locations (e.g., Authorization: Bearer ... or Cookie)
  │     (Note: requests carrying two credentials at once are rejected, and failures never fall back to another method!)
  ▼  2. identity.Verifier (Pluggable: JWT Adapter / Session / API Key / Custom)
  │     Verifies signature, expiration, or session state and returns identity.Result
  ▼  3. identity.Pipeline
  │     Validates result status → checks cancellation → installs unforgeable trusted identity via a private context key
  ▼  4. Downstream Tenant / Scope Resolvers & Permission Checks
        Only reads identity.Identity(ctx) — completely agnostic to whether the user logged in via JWT or Session!
```

> **Core Security Principle**: **Authentication only answers "who are you?"** Successful authentication **does not** grant access to any tenant or business data—the request must still pass [Multi-Tenancy Qualification](multi-tenancy.md) and [Authorization Checks](authorization.mdx).

---

## 1. Responsibilities of the Five Core Contracts

| Stage | Responsibility | Public Framework Contract |
|---|---|---|
| **HTTP Credential Extraction** | Extracts credentials from headers, cookies, or other explicit locations (never reads the request body) | `transport/http.CredentialExtractor` |
| **Credential Verification** | Verifies RSA signatures, queries a Session Store, or runs a login protocol | `identity.Verifier` |
| **Verification Result Status** | Expresses authenticated, requires further verification (Challenge), or awaiting approval (Pending) | `identity.Result` |
| **Trusted Identity Installation** | Uniformly checks status and cancellation, then writes to context with a private key (raw credentials are never stored) | `identity.Pipeline` |
| **Downstream Access Qualification** | Confirms current tenant qualification, binds Scope, and checks Permissions | `tenancy.Resolver` / `scope.Registry` / `policy` |

---

## 2. Hands-On Example: Plugging In Your Own Session Module (`authentication/session.go`)

The complete file below demonstrates how to implement a Session Verifier that plugs into `identity.Pipeline`. `SessionStore` is implemented by your own login module and must verify session expiration, revocation status, and the associated user against persistent storage (never use a toy in-memory map as a production Session Store):

```go
package authentication

import (
	"context"

	"github.com/pangolin-framework/pangolin/security/identity"
	"github.com/pangolin-framework/pangolin/security/scope"
	transport "github.com/pangolin-framework/pangolin/transport/http"
)

// SessionStore is your login module's interface for verifying against persistent storage
// that a session is still valid and has not been revoked.
type SessionStore interface {
	Resolve(ctx context.Context, sessionID string) (principal scope.PrincipalRef, tenant string, err error)
}

// Sessions implements the framework's identity.Verifier interface so session logins integrate seamlessly into the shared Pipeline.
type Sessions struct {
	Store SessionStore
}

// Kind declares that this Verifier handles the session credential type.
func (Sessions) Kind() string { return identity.SessionKind }

// Verify validates the incoming credential and returns a standard identity.Result.
func (s Sessions) Verify(ctx context.Context, credential identity.Credential) (identity.Result, error) {
	// Step 1: Defensively check the Store and credential kind.
	if s.Store == nil || credential.Kind != identity.SessionKind {
		return identity.Result{}, identity.ErrUnauthenticated
	}
	// Step 2: Query the authoritative SessionStore for the active user and tenant hint.
	principal, tenant, err := s.Store.Resolve(ctx, credential.Value)
	if err != nil {
		return identity.Result{}, err
	}
	// Step 3: Allow only explicit user principals (PrincipalUser) to prevent service accounts from being treated as user sessions.
	if principal.Kind != identity.PrincipalUser {
		return identity.Result{}, identity.ErrUnauthenticated
	}
	return identity.Result{
		Status:    identity.StatusAuthenticated,
		Principal: principal,
		Tenant:    tenant,
		Method:    "session",
	}, nil
}

// NewSessionAuthentication wires the shared identity.Pipeline with a Cookie credential extractor for HTTP entrypoints.
func NewSessionAuthentication(store SessionStore) (*identity.Pipeline, transport.CredentialExtractor, error) {
	if store == nil {
		return nil, nil, identity.ErrUnauthenticated
	}
	pipeline, err := identity.NewPipeline(Sessions{Store: store})
	if err != nil {
		return nil, nil, err
	}
	return pipeline, transport.CookieCredentials("pangolin_session"), nil
}
```

### How to Wire It into the HTTP Pipeline

In your HTTP assembly:
- Pass `pipeline.AuthenticateCredential` to `transport.EndpointConfig.AuthenticateCredential` (or `transport.PipelineOptions.AuthenticateCredential`).
- Pass the returned `extractor` to `EndpointConfig.Credentials` (or `PipelineOptions.Credentials`; in the Bookstore handler, the corresponding fields are `CredentialAuth` and `Credentials`).
- If an endpoint only needs simple Bearer token verification, you can also use the shorthand `Authenticate` field (set **either** `Authenticate` **or** `AuthenticateCredential`, not both).

> **Cookie CSRF Protection**: The built-in `transport.CookieCredentials(...)` **only permits safe methods (`GET` / `HEAD` / `OPTIONS`)**. Any `POST`/`PUT`/`DELETE` request carrying a cookie is immediately rejected with `COOKIE_UNSAFE_METHOD`. If you need to support cookie-authenticated writes, your session module must provide a custom `CredentialExtractor` that performs CSRF validation and properly configures `HttpOnly`, `Secure`, `SameSite`, expiration, and revocation policies—**never bypass the method check directly**.

---

## 3. Supporting Both JWT (RS256) and Sessions Simultaneously

The built-in RS256 JWT Adapter also implements `identity.Verifier`:

```go title="Mounting JWT and Session Verifiers Together ✅"
jwtVerifier, err := authn.NewValidator(issuer, audience, jwksURL, httpClient)
// Register multiple Verifiers into the same identity.Pipeline
pipeline, err := identity.NewPipeline(jwtVerifier, Sessions{Store: sessionStore})
// HTTP entrypoint uses OneCredential: a single request may carry at most one credential
extractor := transport.OneCredential(
	transport.BearerCredentials(),
	transport.CookieCredentials("pangolin_session"),
)
```

### Hard Security Rules for JWT and Multiple Credentials

1. **No Mixed Credentials and No Fallback on Failure**: `OneCredential` rejects any request that includes both a Bearer header and a Session cookie; if one credential is malformed or fails signature verification, it **never** falls back to trying another credential.
2. **Trusted Configuration Sources**: `issuer`, `audience`, and `jwksURL` must come from startup configuration—**never fetch keys dynamically from request headers or unverified token claims**. In production, always use HTTPS and an `http.Client` with a bounded timeout.
3. **Validated Claims**: The RS256 Adapter thoroughly verifies the RSA signature, `iss`, `aud`, expiration, `sub`, and `tenant_id` (you can test this live in the [Bookstore Tutorial](../tutorials/bookstore.md)).

---

## 4. State Boundaries for MFA, OIDC, and Device Login Extensions

panGOlin defines the underlying state contracts for multi-step login protocols and ships ready-to-use [Built-in Auth Modules](auth-modules/overview.md) (`modules/identity` TOTP, `modules/identity/oidc`, `modules/apikey`, `modules/pubkeyauth` added in `v0.6.0` for public-key challenge-response auth with out-of-band enrollment, and the legacy `modules/deviceauth` deprecated in `v0.6.0`). When authoring custom external protocols, follow these state rules:
- When secondary verification (such as an OTP) is needed, return `identity.StatusChallenge` → the Pipeline returns `ChallengeError`.
- When waiting for external approval (such as Device Login polling), return `identity.StatusPending` → the Pipeline returns `PendingError`.
- **Neither state installs an authorizable identity**; a trusted identity is installed only after the entire protocol completes and returns `StatusAuthenticated`.

Once authenticated, downstream code can retrieve the identity via `identity.Identity(ctx)` and the login method and assurance via `identity.Method(ctx)`. **Raw token or session strings are never stored in the context.**

> **Runtime Tenant Policies (`platform/settings`)**: `modules/identity` exports `SettingDefinitions` / `SettingConverters` for 7 tenant-adjustable policies (`identity.access_ttl`, `identity.refresh_ttl`, `identity.session_ttl`, `identity.idle_timeout`, `identity.session_touch_interval`, `identity.impersonation_ttl`, and `identity.require_approval`, all with `DisallowUserLayer: true`), and `modules/apikey` exposes `apikeys.last_used_touch_interval`. Both resolve dynamically via `settings.Service.ResolveTenant` (`identity` precedence: `Config < Settings < TTLResolver`, failing closed on settings store errors or corrupt JSON during issuance, verification, registration, and impersonation).

## Next Steps

Now that you have verified "who you are," head over to **[Multi-Tenancy & Data Isolation](multi-tenancy.md)** to learn how to verify current tenant qualification and install an unforgeable `ScopeRef`.
