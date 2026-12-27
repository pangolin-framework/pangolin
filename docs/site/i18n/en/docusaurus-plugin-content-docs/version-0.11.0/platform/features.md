---
title: Feature Flags (features.Service)
sidebar_label: Feature Flags
description: Enforce panGOlin's permission-before-feature invariant with Settings-backed Feature Flags (features.Service), Ceiling convergence, and ScopeKinds filtering.
---

> **Where You Are in the Architecture**: `Passed Permission Check →` **`[ platform/features (Settings-backed Feature Flags & Ceiling Caps) ]`**
>
> **Recommended Prerequisite**: Read [Layered Settings (Settings)](settings.mdx) (`go run ./platform-services`) and [Permissions and Authorization Overview](../security/authorization.mdx) first.
>
> **Related Page**: Model B **SaaS Editions / Plans** (`PlanEvaluator`, cross-3-DB `platform/features/database`, and 8 admin HTTP endpoints) now lives on **[Editions & Quotas](editions-and-quotas.md)**.

---

## 1. Core Architecture: Separating Permissions from Features

In multi-tenant SaaS development, two distinct concerns are often conflated:
- **Permission**: Answers "is **this user** authorized to perform this action?" (security boundary).
- **Feature / Edition**: Answers "does **this customer's plan** include this capability, and what is their usage quota?" (commercial boundary).

`platform/features` enforces two non-negotiable protections:
1. **Permission first; skip Settings/Plans on failure**: Whenever a feature declares a `Permission`, `Evaluate` and `PlanEvaluator.Resolve` invoke `policy.Require(ctx, authz, perm, nil)` first. If the caller lacks the permission or the authority fails, access is denied immediately regardless of whether the feature is enabled.
2. **Features never weaken or grant Permissions**: Turning a feature off only disables that capability or quota; it never alters ordinary permission decisions.

### Choosing Between the Two Models in `platform/features`

The package provides two complementary models for different SaaS needs:

```text
                        ┌─► Model A: features.Service (Settings-backed Feature Flags)
                        │     Reads platform/settings (5-7 layers + ScopeKinds + Ceiling caps)
Your Service / Handler ─┤     Best for: Org/user hierarchical caps and settings-coupled flags
                        │
                        └─► Model B: features.PlanEvaluator (SaaS Editions / Plans)
                              Reads EditionStore (Default < Edition < Tenant)
                              Best for: Pricing tiers (Free / Pro / Enterprise), per-tenant overrides & admin API
```

| Dimension | Model A: `features.Service` (Settings-backed) | Model B: `features.PlanEvaluator` (Editions / Plans) |
|---|---|---|
| **Backing Store** | `platform/settings` (5-7 layer inheritance & versioned cache) | `features.EditionStore` (`MemoryEditionStore` or cross-3-DB `features/database`) |
| **Supported Types** | `features.Boolean`, `features.Quota` (`>= 0`), `features.Enum` | `features.Toggle`, `features.Numeric` (negative = unlimited), `features.Selection` |
| **Layering Model** | User / Org / Enterprise / Tenant / Global / Config / Default with optional `Ceiling: true` | Fixed 3 layers: `Default < Edition < Tenant` override |
| **Scope Control** | Optional `Definition.ScopeKinds` allowlist | Tenant-scoped plan & quota resolution (`ScopeBinding.Ref.TenantID`) |
| **Guards & HTTP** | Typed `Value` returned from `Service.Evaluate(ctx, key)` | Built-in `RequireFeature`, `RequireQuota`, `RequireFeatureMiddleware`, and 8 admin HTTP routes |

> This page covers **Model A (`features.Service`)**. For standard SaaS pricing tiers, tenant overrides, and management APIs, head to **[Editions & Quotas (Model B)](editions-and-quotas.md)**.

---

## 2. Model A: Settings-Backed Feature Flags (`features.Service`)

### Strict Typing and Validation

Register flags via `features.New(settingsResolver, authorizer, definitions)`. Each `features.Definition` declares:
- `Setting`: Corresponding setting key in `platform/settings`.
- `Permission`: Mandatory prerequisite permission code.
- `Kind`: Strictly typed value kind (mismatched types or unknown keys always return `features.ErrInvalid` / `FEATURE_INVALID`).
- `ScopeKinds` (optional): Allowlist of authorized scope kinds (empty allows any trusted scope; mismatches return `scope.ErrDenied`).

| `Kind` | Valid JSON Values | Rejected Invalid Values | Result Field |
|---|---|---|---|
| `features.Boolean` | `true` / `false` | `null`, numbers, strings | `val.Boolean` |
| `features.Quota` | Non-negative integer (`>= 0`) | Negative integers, floats, `null` | `val.Quota` |
| `features.Enum` | Strings listed in `Definition.Options` | Any string outside `Options` | `val.Enum` |

### Standard Override vs. Ceiling Convergence (`Ceiling: true`)

- **Preference flag (`Ceiling: false`, default)**: Uses `settings.Result.Value` (highest-priority layer wins).
- **Commercial / security limit (`Ceiling: true`)**: Evaluates all `settings.Result.Candidates` (**including `Default`**) to converge to the strictest bound so lower layers can never exceed a parent/plan cap:

| Type | Convergence Rule (`Ceiling: true`) | Practical Pitfall Warning |
|---|---|---|
| **Boolean** | Enabled only when **every** candidate layer is `true` | Set `Default` to `true` (maximum capability), or it will disable all tenants |
| **Quota** | Picks the **minimum** across all candidate layers (e.g., Tenant=10, User=50 → `10`) | Set `Default` to the product's maximum allowed quota |
| **Enum** | Picks the **lowest tier** according to `Options` order (e.g., `["basic", "pro"]`) | Order `Options` strictly from lowest tier to highest tier |

:::warning[Do NOT misuse `Ceiling: true` for domain ranges or adjustable management policies]
- **Domain validity ranges (domain know-how)**: Values such as percentage `0–100` or TCP port `0–65535` belong in `settings.Definition.Validate` (or `FeatureDefinition.Min` / `Max` in Model B), **not** `Ceiling`.
- **Adjustable management policies**: Operational defaults such as upload size `50 MiB` or scan timeout `120s` must remain adjustable both **up and down** by admins. If you store `50 MiB` or `120s` as `settings.Definition.Default` and enable `Ceiling: true`, lower layers will be permanently capped at `50 MiB` / `120s` and unable to raise it. Use regular `platform/settings` (`Ceiling: false`, `DisallowUserLayer: true`, domain-only `Validate > 0`) or Model B **`PlanEvaluator`** (`Default < Edition < Tenant`, overridable in both directions).
- **Use `Ceiling: true` only** for strict monotonic limits where lower layers may tighten further and never loosen, with `Default` set to the true domain/system maximum (e.g., `true` for a boolean kill-switch or `100` for a percentage cap).
:::

### Example: Defining and Evaluating Settings-Backed Feature Flags

```go
package example

import (
	"context"
	"fmt"

	"github.com/pangolin-framework/pangolin/platform/features"
	"github.com/pangolin-framework/pangolin/security/policy"
)

func evaluateSettingsBackedFeatures(
	ctx context.Context,
	resolver features.Resolver,
	authz policy.Authorizer,
) error {
	svc, err := features.New(resolver, authz, map[string]features.Definition{
		"books.limit": {
			Setting:    "books.max_count",
			Permission: "books.read",
			Kind:       features.Quota,
			Ceiling:    true,
			ScopeKinds: []string{"tenant", "org.organization"},
		},
		"books.export": {
			Setting:    "books.export_enabled",
			Permission: "books.export",
			Kind:       features.Boolean,
			Ceiling:    true,
		},
		"books.plan_tier": {
			Setting:    "books.tier",
			Permission: "books.read",
			Kind:       features.Enum,
			Ceiling:    true,
			Options:    []string{"basic", "pro", "enterprise"},
		},
	})
	if err != nil {
		return err
	}

	limit, err := svc.Evaluate(ctx, "books.limit")
	if err != nil {
		return err
	}
	exportFlag, err := svc.Evaluate(ctx, "books.export")
	if err != nil {
		return err
	}
	tier, err := svc.Evaluate(ctx, "books.plan_tier")
	if err != nil {
		return err
	}
	fmt.Printf("quota=%d export=%v tier=%s (ver=%d)\n", limit.Quota, exportFlag.Boolean, tier.Enum, limit.Version)
	return nil
}
```

---

## 3. Error Reference & Lifecycle Ownership

| Error Sentinel | Code String | HTTP Status | Typical Cause |
|---|---|---|---|
| `features.ErrInvalid` | `"FEATURE_INVALID"` | `400` | Unknown feature, kind mismatch, or enum value outside `Options` |
| `scope.ErrDenied` | `"PERMISSION_DENIED"` | `403` | Missing prerequisite `Permission` or disallowed `ScopeKinds` |

> Model B (`PlanEvaluator`) error sentinels (`ErrNotFound`, `ErrFeatureDisabled`, `ErrQuotaExceeded`) and `*sql.DB` ownership are documented on **[Editions & Quotas](editions-and-quotas.md)**.

- **Lifecycle**: `features.Service` runs no background goroutines and holds no closable handles; Settings persistence belongs to the underlying Settings Provider.

---

## Next Steps

- Head to **[Editions & Quotas](editions-and-quotas.md)** to manage Free / Pro / Enterprise plans with `PlanEvaluator`, `platform/features/database`, and 8 admin HTTP endpoints.
- Head to **[Cache & Ephemeral Store](cache.md)** to add full scope isolation and concurrent request coalescing (Singleflight) to your business data caches.
- Review **[Permissions and Authorization Overview](../security/authorization.mdx)** for how permissions and features work together across use cases.
