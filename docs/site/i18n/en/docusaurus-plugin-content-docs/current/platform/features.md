---
title: Features, Editions, and Quotas
description: Enforce panGOlin's permission-before-feature invariant and choose between Settings-backed Feature Flags (with Ceiling convergence) and SaaS Editions / Plans (PlanEvaluator, middleware, 3-DB store, and admin HTTP API).
---

> **Where You Are in the Architecture**: `Passed Permission Check →` **`[ platform/features (Feature Availability, Ceiling Quotas & SaaS Editions) ]`**
>
> **Recommended Prerequisite**: Read [Layered Settings (Settings)](settings.mdx) (`go run ./platform-services`) and [Permissions and Authorization Overview](../security/authorization.mdx) first.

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

## 3. Model B: SaaS Editions & Plans (`PlanEvaluator`)

:::tip[New in v0.4.0]
`platform/features` includes a complete SaaS Editions & Plans subsystem backed by cross-3-DB `platform/features/database` (migration `4700002_editions.sql`) and `platform/features/http` management endpoints.
:::

### Declaring Feature Definitions (`DefinitionBuilder` & `Registry`)

Modules register `Group` and `FeatureDefinition` entries with `features.NewDefinitionBuilder()`, validating unique names, group references, allowed options, and default values in `Build()`:

| `ValueKind` Constant | Format & Validation | Semantics |
|---|---|---|
| `features.Toggle` | `"true"` or `"false"` | Boolean feature flag |
| `features.Numeric` | Signed 64-bit integer string; supports `Min` / `Max` and custom `Validator` | Numeric quota; in `RequireQuota`, **negative limits (`< 0`) mean unlimited quota** |
| `features.Selection` | Must match an entry in `Options` | Plan tier or mode selection (e.g., `"free"`, `"pro"`, `"enterprise"`) |

`FeatureDefinition` also supports `DisplayNameKey` / `DescriptionKey` for i18n keys and an optional `Permission` prerequisite checked automatically during request-scoped evaluation.

### Three-Layer Resolution and Evaluation Methods

`features.PlanEvaluator` resolves values in **`Default < Edition < Tenant`** order (per-tenant overrides win over the assigned edition, which wins over the definition default) and returns a `features.ResolvedFeature` with `Value`, `Source` (`"default"`, `"edition"`, or `"tenant"`), and `EditionID`:

| Method | Preconditions | Behavior & Error Semantics |
|---|---|---|
| `Resolve(ctx, name)` | Requires `scope.Current(ctx)`; checks `def.Permission` if non-empty | Returns `ResolvedFeature` |
| `IsEnabled` / `GetNumeric` / `GetSelection` | Calls `Resolve` and verifies `Kind` | Returns `ErrInvalid` on kind mismatch |
| `RequireFeature(ctx, name)` | Evaluates a `Toggle` feature | Returns `features.ErrFeatureDisabled` (`403 FEATURE_DISABLED`) when false |
| `RequireQuota(ctx, name, projectedUsage)` | `projectedUsage >= 0`; evaluates `Numeric` limit | Returns `features.ErrQuotaExceeded` (`403 FEATURE_QUOTA_EXCEEDED`) if `limit >= 0 && projectedUsage > limit`; negative `limit` is unlimited |
| `ResolveForTenant` / `GetNumericForTenant` | Accepts explicit `tenantID` (**bypasses `def.Permission` check**) | Reserved for already-authorized background jobs, internal gates, and admin views |
| `features.RequireFeatureMiddleware(eval, name)` | HTTP middleware wrapping protected handlers | Returns RFC 9457 `application/problem+json` `403` (`ACCESS_DENIED` or `FEATURE_DISABLED`) |

### Example: Editions, Tenant Assignments, Quota Gates, and Middleware

```go
package example

import (
	"context"
	"net/http"

	"github.com/pangolin-framework/pangolin/platform/features"
	"github.com/pangolin-framework/pangolin/security/policy"
)

func setupAndUsePlans(ctx context.Context, authz policy.Authorizer, nextHandler http.Handler) (http.Handler, error) {
	// 1. Declare SaaS feature catalog (defaults, bounds, and prerequisite permission)
	minSeats := int64(1)
	maxSeats := int64(10000)
	reg, err := features.NewDefinitionBuilder().
		AddGroup(features.Group{
			Name:           "billing",
			DisplayNameKey: "features.billing.title",
		}).
		Add(features.FeatureDefinition{
			Name:         "billing.export",
			Group:        "billing",
			Kind:         features.Toggle,
			DefaultValue: "false",
			Permission:   "billing.export",
		}).
		Add(features.FeatureDefinition{
			Name:         "billing.seats",
			Group:        "billing",
			Kind:         features.Numeric,
			DefaultValue: "5",
			Min:          &minSeats,
			Max:          &maxSeats,
		}).
		Add(features.FeatureDefinition{
			Name:         "billing.tier",
			Group:        "billing",
			Kind:         features.Selection,
			DefaultValue: "free",
			Options:      []string{"free", "pro", "enterprise"},
		}).
		Build()
	if err != nil {
		return nil, err
	}

	// 2. Configure EditionStore (use platform/features/database.NewStore in production)
	store := features.NewMemoryEditionStore()
	if err := store.UpsertEdition(ctx, features.Edition{
		ID:          "ed-pro",
		Code:        "pro",
		DisplayName: "Pro Plan",
		Features: map[string]string{
			"billing.export": "true",
			"billing.seats":  "50",
			"billing.tier":   "pro",
		},
	}); err != nil {
		return nil, err
	}
	if err := store.AssignTenantEdition(ctx, "tenant-a", "ed-pro"); err != nil {
		return nil, err
	}
	// Per-tenant override (highest precedence)
	if err := store.SetTenantOverride(ctx, "tenant-a", "billing.seats", "100"); err != nil {
		return nil, err
	}

	// 3. Build PlanEvaluator and enforce capabilities & quotas
	eval, err := features.NewPlanEvaluator(reg, store, authz)
	if err != nil {
		return nil, err
	}
	if err := eval.RequireFeature(ctx, "billing.export"); err != nil {
		return nil, err
	}
	if err := eval.RequireQuota(ctx, "billing.seats", 42); err != nil {
		return nil, err
	}
	if _, err := eval.GetSelection(ctx, "billing.tier"); err != nil {
		return nil, err
	}

	// 4. Or wrap HTTP handlers directly with RequireFeatureMiddleware
	return features.RequireFeatureMiddleware(eval, "billing.export")(nextHandler), nil
}
```

---

## 4. Cross-3-DB Persistence & Management HTTP API

### Migrations and `EditionStore` (`platform/features/database`)

Use `featuresdb.MigrationsFor(engine)` to obtain the SQL migrations (`4700002_editions.sql`, `4800032_editions_v051.sql`; see [Database Migrations](../data/migrations.md)). Four tables are created in `pangolin_features`:
- `editions` (`id`, unique `code`, `display_name`, `description`, `updated_at`)
- `edition_features` (`edition_id`, `feature_name`, `feature_value`)
- `tenant_editions` (`tenant_id`, `edition_id`, `assigned_at`)
- `tenant_overrides` (`tenant_id`, `feature_name`, `feature_value`, `updated_at`)

### Management Permissions & HTTP Endpoints (`platform/features/http`)

Include `policy.DefinitionProviderFunc(features.RegisterPermissions)` in your `policy.NewRegistry` to register the management permissions:
- `features.PermissionEditionsRead` (`"features.editions.read"`)
- `features.PermissionEditionsManage` (`"features.editions.manage"`)

`featureshttp.NewHandler(reg, store, eval, authz)` wraps all routes with `transport.AdminSecurityHeadersConfig()`, a 64 KiB JSON body limit, trailing-token rejection, and RFC 9457 `application/problem+json` error payloads. It strictly distinguishes **Host admins** (scoped to `tenancy.DefaultHostTenantID` `"host"`) from **Tenant callers**:

| Method & Route | Permission | Access Scope | Behavior & Status |
|---|---|---|---|
| `GET /editions/definitions` | `features.editions.read` | Any authorized scope | Lists declared `groups` and `definitions` (`200`) |
| `GET /editions` | `features.editions.read` | Any authorized scope | Paginated edition list (`?limit=100&offset=0`, max `limit=500`) (`200`) |
| `PUT /editions/{id}` | `features.editions.manage` | **Host admin only** | Upserts edition & validates all feature values (`200`) |
| `DELETE /editions/{id}` | `features.editions.manage` | **Host admin only** | Deletes edition and links (`204`) |
| `PUT /tenants/{tenantID}/edition` | `features.editions.manage` | **Host or matching Tenant** | Assigns edition via `{"edition_id":"..."}` (`204`, or `404` if edition missing) |
| `GET /tenants/{tenantID}/features` | `features.editions.read` | **Host or matching Tenant** | Resolves all features for `tenantID` (`Default < Edition < Tenant`) (`200`) |
| `PUT /tenants/{tenantID}/features/{name}` | `features.editions.manage` | **Host or matching Tenant** | Sets validated override via `{"value":"..."}` (`204`) |
| `DELETE /tenants/{tenantID}/features/{name}` | `features.editions.manage` | **Host or matching Tenant** | Removes tenant override (`204`) |

### Complete Example: Persistent `EditionStore`, `PlanEvaluator`, and Admin HTTP API

```go
package example

import (
	"database/sql"
	"net/http"

	dbport "github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/platform/features"
	featuresdb "github.com/pangolin-framework/pangolin/platform/features/database"
	featureshttp "github.com/pangolin-framework/pangolin/platform/features/http"
	"github.com/pangolin-framework/pangolin/security/policy"
)

func setupPersistentEditionsHTTP(
	db *sql.DB,
	dialect dbport.Dialect,
	authz policy.Authorizer,
) (*features.Registry, *features.PlanEvaluator, http.Handler, error) {
	// 1. Register management permissions (or combine with your main policy.NewRegistry)
	if _, err := policy.NewRegistry(policy.DefinitionProviderFunc(features.RegisterPermissions)); err != nil {
		return nil, nil, nil, err
	}

	// 2. Declare SaaS feature definitions
	reg, err := features.NewDefinitionBuilder().
		AddGroup(features.Group{Name: "catalog", DisplayNameKey: "features.catalog.title"}).
		Add(features.FeatureDefinition{
			Name:         "catalog.bulk_import",
			Group:        "catalog",
			Kind:         features.Toggle,
			DefaultValue: "false",
			Permission:   "books.write",
		}).
		Build()
	if err != nil {
		return nil, nil, nil, err
	}

	// 3. Obtain engine-specific migrations and create cross-3-DB EditionStore
	_ = featuresdb.MigrationsFor(dialect.Effective().Engine)
	store, err := featuresdb.NewStore(db, dialect)
	if err != nil {
		return nil, nil, nil, err
	}

	// 4. Construct PlanEvaluator and mount management HTTP handler
	eval, err := features.NewPlanEvaluator(reg, store, authz)
	if err != nil {
		return nil, nil, nil, err
	}
	handler, err := featureshttp.NewHandler(reg, store, eval, authz)
	if err != nil {
		return nil, nil, nil, err
	}
	return reg, eval, handler, nil
}
```

---

## 5. Error Reference & Lifecycle Ownership

| Error Sentinel | Code String | HTTP Status | Typical Cause |
|---|---|---|---|
| `features.ErrInvalid` | `"FEATURE_INVALID"` | `400` | Unknown feature, kind mismatch, out-of-bounds value, or failed `Validator` |
| `features.ErrNotFound` | `"EDITION_NOT_FOUND"` | `404` | Assigning a non-existent `edition_id` |
| `features.ErrFeatureDisabled` | `"FEATURE_DISABLED"` | `403` | `RequireFeature` / middleware found toggle disabled |
| `features.ErrQuotaExceeded` | `"FEATURE_QUOTA_EXCEEDED"` | `403` | `RequireQuota` found `projectedUsage > limit` |
| `scope.ErrDenied` | `"PERMISSION_DENIED"` | `403` | Missing prerequisite `Permission`, disallowed `ScopeKinds`, or unauthorized scope |

- **Lifecycle**: `features.Service` and `features.PlanEvaluator` run no background goroutines and hold no closable handles; your composition root owns closing `*sql.DB`, and Settings persistence belongs to the underlying Settings Provider.

---

## Next Steps

- Head to **[Scoped Memory Cache](cache.md)** to add full scope isolation and concurrent request coalescing (Singleflight) to your business data caches.
- Review **[Permissions and Authorization Overview](../security/authorization.mdx)** for how permissions and features work together across use cases.
