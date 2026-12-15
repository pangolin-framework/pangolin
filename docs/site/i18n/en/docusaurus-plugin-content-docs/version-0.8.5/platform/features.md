---
title: Features and Quotas (Feature Flags & Quotas)
description: After Permission authorization succeeds, manage Boolean feature flags, Quota limits, and ordered Enum plan tiers, using Ceiling to prevent lower layers from overriding upper limits.
---

> **Where you are in the architecture**: `Passed Permission Check →` **`[ platform/features (evaluate whether customer plan enables feature / quota cap) ]`**
>
> **Recommended prerequisites**: Run the [Layered Settings complete example](settings.mdx) (`go run ./platform-services`) first and review the `books.limit` and `books.edit` output.

## Why Must Features and Permissions Be Strictly Separated?

In multi-tenant product development, two concepts are frequently conflated:
- **Permission**: Determines whether "**this user** is authorized to perform this action" (security boundary).
- **Feature (Product Capability / Plan Quota)**: Determines whether "**the plan this customer purchased** includes this capability and how many records they can create" (commercial boundary).

panGOlin enforces two safeguards in `platform/features`:
1. **Check Permission first; skip Settings entirely on failure**: If the user lacks the required Permission (or the authoritative source fails), `Evaluate` denies immediately and never lets a Feature set to `true` grant access.
2. **Features never back-propagate into normal Permissions**: Turning off a feature flag simply makes that Feature unavailable; it does not alter the user's underlying Permission evaluation.

---

## 1. Defining and Evaluating Features

Register a list of capabilities using `features.New(settingsResolver, authorizer, definitions)`. Each `features.Definition` must explicitly specify `Setting` (the corresponding setting key), `Permission` (the required prerequisite permission), and `Kind` (value type), and may optionally set `ScopeKinds` to restrict allowed Scope kinds (leaving it empty accepts any authorized Scope).

Three strictly typed kinds are supported (mismatched types or unknown features always return `FEATURE_INVALID`):

| `Kind` | Valid Values | Rejected Invalid Values | Result Field |
|---|---|---|---|
| `features.Boolean` | `true` / `false` | `null`, numbers, strings | `val.Boolean` |
| `features.Quota` | Non-negative integer (`>= 0`) | Negative numbers, floats, `null` | `val.Quota` |
| `features.Enum` | Strings listed in `Definition.Options` | Values outside the option list | `val.Enum` |

---

## 2. Standard Override vs. Ceiling Convergence (`Ceiling: true`)

This is the easiest place to get SaaS quota logic wrong. Consider two examples:
- **Scenario A (Standard preference flag, e.g. "Show tips")**: The company (Tenant) defaults to `false`, and an employee sets `true` -> use the employee's highest-priority override (`Ceiling: false`, the default).
- **Scenario B (Security or paid quota cap, e.g. "Max books allowed")**: The company's plan allows at most `10` books (Tenant = `10`). If an employee sets `50` at the User layer, **the employee must never override and exceed the company's plan limit**! In this case you must explicitly set **`Ceiling: true`**.

When `Ceiling: true` is enabled, the engine converges all candidate layers (**including `Default`**) to the strictest bound:

| Type | Convergence Rule with `Ceiling: true` | Practical Tip |
|---|---|---|
| **Boolean** | Enabled only when **every** candidate layer is `true` (any upper `false` disables it) | `Default` must be `true` (allowing the highest ceiling), otherwise you will accidentally disable all lower layers! |
| **Quota** | Takes the **minimum** across all candidate layers (e.g., Tenant=10, User=50 -> effective quota `10`) | `Default` must be set to the product's maximum allowed cap. |
| **Enum** | Follows the low-to-high order of `Options` and picks the **lowest tier** (e.g., in `["basic", "pro"]`, a parent `basic` caps a child's `pro`) | `Options` is an ordered tier ladder, not an arbitrary string intersection. |

---

## 3. Lifecycle and Ownership

The `features` service itself holds no background goroutines or resources requiring shutdown; persistence is delegated entirely to the underlying Settings Provider.

## Next Steps

Head to **[Scoped Memory Cache](cache.md)** to learn how business data caches can benefit from the same full Scope isolation and concurrent stampede protection (Singleflight).


## Editions & Plans

:::tip[New in v0.4.0]
`v0.4.0` extends `platform/features` with cross-3-DB `platform/features/database` (migration `4700002_editions.sql`) and `platform/features/http` management endpoints.
:::

- Modules declare `Group` and typed `FeatureDefinition` (`Toggle`, `Numeric`, `Selection`, bounds/custom `Validator`, i18n keys, and optional required `Permission`) via `features.NewDefinitionBuilder()`.
- `features.PlanEvaluator` resolves values in `Default < Edition < Tenant` order while always evaluating security permissions first, and exposes `RequireFeature`, `RequireQuota`, and `RequireFeatureMiddleware`.
