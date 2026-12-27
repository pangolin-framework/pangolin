---
title: Multi-Tenancy and Data Isolation
sidebar_label: Multi-Tenancy
description: Learn how panGOlin treats external tenant hints as untrusted candidates, verifies current qualification against an authority, and prevents cross-tenant leaks with Scope Binding and PostgreSQL RLS.
---

> **Where You Are in the Architecture**: `Authenticate (Verified Identity) →` **`[ Resolve Tenant (Verify Current Qualification) → Bind ScopeRef ]`** `→ Permission → UOW (Set RLS) → Repository`
>
> **Recommended Prerequisite**: Read [Extensible Login and Authentication](authentication.md) first.

## Why Can't a Multi-Tenant System "Just Trust `tenant_id` in a JWT or `X-Tenant-ID`"?

When building multi-tenant SaaS applications, the two most common critical security vulnerabilities are:
1. **Blindly trusting a request header (`X-Tenant-ID`)**: An attacker takes a valid token from Company A, changes the header to `X-Tenant-ID: company-b`, and reads Company B's data.
2. **Trusting static JWTs without checking real-time revocation**: After an employee leaves or a customer is suspended, an old JWT can still read and write confidential company data until it expires (e.g., for another 15 minutes).

panGOlin closes both vulnerabilities with four consecutive gates:

```text
[1. Authentication]    Obtains the verified Principal (e.g., alice) and the token's tenant hint
      │
      ▼
[2. Tenant Resolver]   Treats route parameters/headers as "candidates" and matches them against the verified identity;
      │                also queries the "Current Qualification Authority" in real time to verify (alice, tenant-a) is still active + retrieves revision
      ▼
[3. Scope Registry]    Once approved, installs an immutable ScopeBinding (TenantID, Kind="tenant", ID=TenantID) via a private context key
      │
      ▼
[4. UOW + RLS]         Re-verifies revision before opening a top-level UOW, sets transaction-local RLS inside the transaction,
                       and Repository SQL enforces database.CurrentOwner(ctx) conditions
```

---

## 1. Establishing a Trusted Tenant Scope Context

The snippet below runs right after the [Authentication](authentication.md) step succeeds (producing an `authenticated` context) and imports `security/scope` and `tenancy`:

```go title="Resolving and Binding a Trusted Tenant Scope at the HTTP Entrypoint ✅"
// Step 1: Create the Tenant Resolver.
// - authn.Identity (or identity.Identity): reads the authenticated principal
// - currentAuthority: constructor-injected current qualification source implementing Check(ctx, principal, tenant) (revision, error)
tenantResolver, err := tenancy.NewResolver(authn.Identity, currentAuthority)
if err != nil {
	return
}

// Step 2: Pass in candidate hints (routeTenant, headerTenant; pass empty strings if absent).
// The Resolver rejects cross-tenant spoofing, rejects conflicting candidates, and verifies against currentAuthority that access is not revoked.
tenantCtx, err := tenantResolver.Resolve(authenticated, routeTenant, headerTenant)
if err != nil {
	return
}

// Step 3: Create the Scope Registry and register the built-in tenancy.Provider (injecting the permission check function).
registry, err := scope.NewRegistry(tenancy.Identity, tenancy.Provider{
	Authority:  currentAuthority,
	Permission: checkPermission,
})
if err != nil {
	return
}

// Step 4: Read the sole trusted tenantID from the approved tenantCtx and bind an immutable ScopeBinding.
// Note: For a tenant scope, Ref's TenantID and ID are always identical, and Kind is "tenant".
_, tenantID, ok := tenancy.Identity(tenantCtx)
if !ok {
	return
}
bound, err := registry.Bind(tenantCtx, scope.ScopeRef{
	TenantID: tenantID,
	Kind:     "tenant",
	ID:       tenantID,
})
if err != nil {
	return
}

// Step 5: Pass the bound context into the Application Service (which then opens the UOW).
```

> Want to run a complete standalone `main.go`? Run `go run ./authorization` in the next chapter, **[Authorization and Resource Policies](authorization.mdx)**.

---

## 2. What Is `currentAuthority`?

- **Built-in PostgreSQL Implementation**: `tenancy/postgres.Authority{Pool: authorityPool}`. Before deployment, install `tenancy/postgres.Migrations` via [Deploying Migrations](../data/migrations.md) and update member `state` and `revision` through trusted synchronization entrypoints.
- **Why can't role claims in an external IdP token or stale caches serve as the Authority?**
  Because an IdP-issued JWT is a point-in-time snapshot from the past—it cannot immediately reflect that an admin removed the user from the tenant five seconds ago.
- **Difference from the basic Bookstore example**: The basic Bookstore demo in the repository uses a simplified `NewTenantResolver` to keep onboarding easy. For any production application requiring **real-time revocation**, always assemble `tenancy.NewResolver` + `tenancy/postgres.Authority` as shown on this page.

---

## 3. Header Handling and Cross-Tenant Defense in Action

If you allow clients to pass `X-Tenant-ID` or use routes like `/tenants/{tenantId}/...`, remember:
- **All tenant information from HTTP is always just a "candidate hint"**—never pass it directly to database queries.
- Whenever a candidate conflicts with the verified identity (or the user lacks access to that tenant), the framework rejects the request with **HTTP 403**.
- You can test this directly in Step 6 of the [Bookstore Tutorial](../tutorials/bookstore.md) by sending `alice`'s token with `X-Tenant-ID: tenant-b` and observing that the request is blocked with `403`.

---

## 4. Common Pitfalls

- **❌ Pitfall: Creating fake default Organizations in a `tenant-only` project "just in case"**
  Completely unnecessary! panGOlin defaults to a clean `tenant-only` mode. When you actually need to partition a single customer (Tenant) into multiple isolated teams or subsidiaries, you can smoothly adopt them following [Resource Scopes & Organization Extension](resource-scopes.md) and [Organization Governance](organizations.md).
- **❌ Pitfall: Constructing a `scope.ScopeBinding{...}` struct manually to skip verification**
  `ScopeBinding` is installed under strict control via a private context key. Manually constructing a struct grants no authorization and will not pass UOW or Repository checks.

## Next Steps

Once you know "who is operating on which tenant," continue to **[Authorization and Resource Policies](authorization.mdx)** to determine "whether they are allowed to perform this action right now."
