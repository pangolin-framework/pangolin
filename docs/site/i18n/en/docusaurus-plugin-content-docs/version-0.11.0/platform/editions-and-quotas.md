---
title: SaaS Editions & Quotas
sidebar_label: Editions & Quotas
description: Manage SaaS pricing tiers, tenant assignments, and per-tenant overrides with features.PlanEvaluator, cross-3-DB platform/features/database, and 8 admin HTTP endpoints in platform/features/http.
---

> **Where You Are in the Architecture**: `Passed Permission Check →` **`[ platform/features (Model B: SaaS Editions / Plans & Quotas) ]`**
>
> **Recommended Prerequisite**: Read **[Feature Flags (features.Service)](features.md)** first for the shared permission-before-feature invariant and the Model A vs. Model B comparison table, alongside [Layered Settings (Settings)](settings.mdx) and [Permissions and Authorization Overview](../security/authorization.mdx).

:::tip[New in v0.4.0]
`platform/features` includes a complete SaaS Editions & Plans subsystem backed by cross-3-DB `platform/features/database` (migration `4700002_editions.sql`) and `platform/features/http` management endpoints.
:::

---

## 1. Declaring Feature Definitions (`DefinitionBuilder` & `Registry`)

Modules register `Group` and `FeatureDefinition` entries with `features.NewDefinitionBuilder()`, validating unique names, group references, allowed options, and default values in `Build()`:

| `ValueKind` Constant | Format & Validation | Semantics |
|---|---|---|
| `features.Toggle` | `"true"` or `"false"` | Boolean feature flag |
| `features.Numeric` | Signed 64-bit integer string; supports `Min` / `Max` and custom `Validator` | Numeric quota; in `RequireQuota`, **negative limits (`< 0`) mean unlimited quota** |
| `features.Selection` | Must match an entry in `Options` | Plan tier or mode selection (e.g., `"free"`, `"pro"`, `"enterprise"`) |

:::note[`Min` / `Max` / `Validator` encode domain validity bounds, not adjustable management policy]
Put intrinsic domain invariants such as percentage `0–100`, TCP port `0–65535` (or `>= -1` when negative limits mean unlimited in `RequireQuota`) in `Min`, `Max`, or `Validator`. Keep **adjustable management policies** (such as upload size `50 MiB` or scan timeout `120s`) in `DefaultValue` and Edition/Tenant overrides—never hardcode them as `Max` caps that block future tuning.
:::

`FeatureDefinition` also supports `DisplayNameKey` / `DescriptionKey` for i18n keys and an optional `Permission` prerequisite checked automatically during request-scoped evaluation.

---

## 2. Three-Layer Resolution and Evaluation Methods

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

## 3. Cross-3-DB Persistence & Management HTTP API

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

## 4. Error Reference & Lifecycle Ownership

| Error Sentinel | Code String | HTTP Status | Typical Cause |
|---|---|---|---|
| `features.ErrInvalid` | `"FEATURE_INVALID"` | `400` | Unknown feature, kind mismatch, out-of-bounds value, or failed `Validator` |
| `features.ErrNotFound` | `"EDITION_NOT_FOUND"` | `404` | Assigning a non-existent `edition_id` |
| `features.ErrFeatureDisabled` | `"FEATURE_DISABLED"` | `403` | `RequireFeature` / middleware found toggle disabled |
| `features.ErrQuotaExceeded` | `"FEATURE_QUOTA_EXCEEDED"` | `403` | `RequireQuota` found `projectedUsage > limit` |
| `scope.ErrDenied` | `"PERMISSION_DENIED"` | `403` | Missing prerequisite `Permission` or unauthorized cross-tenant / non-Host scope |

- **Lifecycle**: `features.PlanEvaluator` runs no background goroutines and holds no closable handles; your composition root owns closing `*sql.DB`.

---

## Next Steps

- Return to **[Feature Flags (features.Service)](features.md)** for Settings-backed hierarchical flags and `Ceiling: true` convergence.
- Head to **[Cache & Ephemeral Store](cache.md)** to add full scope isolation and concurrent request coalescing (Singleflight) to your business data caches.
- Review **[Permissions and Authorization Overview](../security/authorization.mdx)** for how permissions and features work together across use cases.
