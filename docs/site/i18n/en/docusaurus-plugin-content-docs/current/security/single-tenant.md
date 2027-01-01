---
title: Single-Tenant Preset (Host-Only Mode)
sidebar_label: Single-Tenant Mode
description: Learn how to use tenancy.NewSingleTenant and transport.WithSingleTenant to wire internal tools or single-customer self-hosted apps without multi-tenant boilerplate while preserving a 100% compatible schema and security boundary.
---

> **Where You Are in the Architecture**: `HTTP Entry (No X-Tenant-ID Resolution Needed) →` **`[ tenancy.NewSingleTenant + transport.WithSingleTenant ]`** `→ Fixed ScopeRef(host) into UOW & Business Layer`
>
> **Recommended Prerequisite**: Read [Multi-Tenancy & Data Isolation](multi-tenancy.md) first to understand `Tenant` and `ScopeRef`.

:::tip[New in v0.3.0]
`tenancy.NewSingleTenant`, `tenancy.StaticHostAuthority`, and `transport/http.WithSingleTenant` are added in **v0.3.0** as a ready-to-use single-tenant preset.
:::

## When Should You Use Single-Tenant Mode?

If your application is an **internal company tool, single-organization self-hosted deployment, or dedicated single-customer service**, you do not want every HTTP request to send `X-Tenant-ID` or resolve subdomains.

At the same time, **do not delete `tenant_id` columns from your schema**:
- `tenancy.NewSingleTenant` consistently binds every request to `ScopeRef{TenantID: "host", Kind: "tenant", ID: "host"}` (or your custom `TenantID`).
- Your database schema, repositories, and UOW remain **100% identical** to multi-tenant mode—if your internal app ever evolves into a multi-tenant SaaS, you only swap the entry resolver without rewriting tables or business logic.
- **Still fail-closed**: Any request credential or header carrying a foreign tenant ID other than `host` is rejected immediately.

---

## 1. Wire `SingleTenant` with `transport.NewEndpoints`

Pair `tenancy.NewSingleTenant` with `transport.WithSingleTenant` to eliminate boilerplate `ResolveTenant`, `ResolveScope`, and `Authorize` wiring:

```go title="Enable Single-Tenant mode and assemble HTTP Endpoints ✅"
package main

import (
	"context"
	"time"

	"github.com/pangolin-framework/pangolin/persistence/uow"
	secid "github.com/pangolin-framework/pangolin/security/identity"
	"github.com/pangolin-framework/pangolin/security/policy"
	"github.com/pangolin-framework/pangolin/security/scope"
	"github.com/pangolin-framework/pangolin/tenancy"
	transport "github.com/pangolin-framework/pangolin/transport/http"
)

func buildSingleTenantEndpoints(
	mgr uow.UnitOfWorkManager,
	pipe *secid.Pipeline,
	authz policy.Authorizer,
) (*transport.Endpoints, error) {
	// 1. Create the Single-Tenant Preset:
	//    - Empty TenantID defaults to "host"
	//    - Empty Authority defaults to StaticHostAuthority (no tenant table lookup needed; works cleanly with SQLite)
	preset, err := tenancy.NewSingleTenant(tenancy.SingleTenantOptions{
		Identity: secid.Identity,
		Permission: func(ctx context.Context, _ scope.ScopeBinding, perm string) error {
			return authz.Authorize(ctx, perm)
		},
	})
	if err != nil {
		return nil, err
	}

	// 2. Apply transport.WithSingleTenant onto EndpointConfig
	cfg := transport.WithSingleTenant(transport.EndpointConfig{
		Timeout:                5 * time.Second,
		MaxBodyBytes:           1 << 20,
		Manager:                mgr,
		AuthenticateCredential: pipe.AuthenticateCredential,
		Credentials:            transport.BearerCredentials(),
	}, preset)
	return transport.NewEndpoints(cfg)
}
```

---

## 2. Working Alongside `modules/identity`, Jobs, and Databases

- **With `modules/identity`**: Pass the same fixed `tenant_id` (default `"host"`) for signup/login, and optionally set `Uniqueness: modid.UniquenessGlobal`.
- **With Databases**: PostgreSQL RLS, MySQL, and SQLite tables automatically receive `"host"` as `tenant_id`; `database.CurrentOwner(ctx)` and `EntityMeta[T]` work identically with zero special cases.
- **With a Custom `Authority`**: If your single-tenant app needs real-time revocation checks on every top-level UOW admission, inject a custom `scope.Authority` via `SingleTenantOptions.Authority` in place of `StaticHostAuthority`.

---

## 3. Common Pitfalls

- **❌ Pitfall: Assuming single-tenant mode skips permission checks**
  Single-tenant mode fixes the tenant boundary—it does not make every user an admin. Always connect your `policy.Authorizer` inside `SingleTenantOptions.Permission`.
- **❌ Pitfall: Hardcoding `WHERE tenant_id = 'host'` inside repositories**
  Always read the owner from `database.CurrentOwner(ctx)` or `EntityMeta[T]` so switching to a custom `TenantID` or multi-tenancy later requires zero repository rewrites.

## Next Steps

- Continue to **[Authorization & Resource Policies](authorization.mdx)** to configure roles and permissions, or **[Reverse-Proxy Trust & Security Headers](http-hardening.md)** to secure your external HTTP boundary.
