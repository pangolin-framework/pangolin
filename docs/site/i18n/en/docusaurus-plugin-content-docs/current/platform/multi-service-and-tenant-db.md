---
title: Multi-Service Deployment, Dynamic Definitions & Per-Tenant Databases
description: Signed cross-service context propagation, service-namespaced dynamic definitions, hybrid per-tenant database routing, and non-invasive entity ExtraProperties.
---

:::tip[New in v0.5.0]
`v0.5.0` adds `transport/http/propagation`, `platform/definitions` (migration `4800007_dynamic_definitions.sql`), `persistence/tenantdb` (migration `4800008_tenant_databases.sql`), and `domain.ExtraProperties` / `ExtensionManager` to support smooth evolution from modular monoliths to multi-service and per-tenant DB architectures.
:::

## 1. Signed Cross-Service Context Propagation (`transport/http/propagation`)

When splitting services, upstream callers wrap their HTTP client with `propagation.NewRoundTripper` to sign current `identity` (including `Actor` impersonation), `scope`, `i18n`, and `observability` trace state into the `X-Pangolin-Context` header using `security/keyring` (`HS256`/`EdDSA`). Downstream services attach `propagation.Middleware` to enforce signature verification, 60-second TTL + clock skew bounds, and caller allowlists before restoring trusted context.

```go
package example

import (
	"net/http"

	"github.com/pangolin-framework/pangolin/security/keyring"
	"github.com/pangolin-framework/pangolin/transport/http/propagation"
)

func newInternalClient(ring keyring.KeyRing) *http.Client {
	return &http.Client{
		Transport: propagation.NewRoundTripper(http.DefaultTransport, propagation.Config{
			KeyRing:    ring,
			ServiceID:  "orders-api",
			KeyPurpose: "internal-context",
		}),
	}
}
```

## 2. Dynamic Definition Store (`platform/definitions`)

When multiple services share a platform database or central administration UI, `platform/definitions` persists each service's permissions, settings, features, and localization definitions under its own `ServiceName` namespace—preventing cross-service overwrites while skipping unchanged snapshots via content hashing.

```go
package example

import (
	"context"

	"github.com/pangolin-framework/pangolin/platform/definitions"
	defdb "github.com/pangolin-framework/pangolin/platform/definitions/database"
)

func syncDefinitions(ctx context.Context, store *defdb.Store, snap definitions.Snapshot) error {
	return definitions.NewSyncer(store).Sync(ctx, snap)
}
```

## 3. Hybrid Per-Tenant Database Routing (`persistence/tenantdb`)

Enterprise SaaS deployments often mix a shared database with dedicated databases for key tenants. `persistence/uow` introduces backward-compatible `ResourceResolver` and `NewRoutingManager`, paired with `persistence/tenantdb`:

- **Envelope-Encrypted DSN Registry**: Dedicated tenant DSNs are envelope-encrypted with `security/keyring` in `4800008_tenant_databases.sql` and never leaked in logs or API responses.
- **Bounded Pool Cache (`PoolCache`)**: Enforces LRU capacity and `IdleTTL` eviction while protecting active transactions from premature pool closure.
- **Deduplicated Migrations & Seeding**: `MigrateAll` and `SeedAll` deduplicate shared DSNs so every physical database is migrated and seeded cleanly in one pass.

```go
package example

import (
	"github.com/pangolin-framework/pangolin/persistence/tenantdb"
	tdbstore "github.com/pangolin-framework/pangolin/persistence/tenantdb/database"
	"github.com/pangolin-framework/pangolin/persistence/uow"
)

func wireTenantRouter(store *tdbstore.Store, shared uow.Resource, cache *tenantdb.PoolCache) *uow.Manager {
	router := tenantdb.NewRouter(store, shared, cache)
	return uow.NewRoutingManager(router)
}
```

## 4. Entity Extra Properties (`domain.ExtraProperties`)

The zero-dependency `domain` package provides `ExtraProperties`, `HasExtraProperties`, and `ExtensionManager` so host applications can declaratively extend module entities with validated custom fields without editing module source code.

```go
package example

import "github.com/pangolin-framework/pangolin/domain"

func registerCustomerFields(mgr *domain.ExtensionManager) error {
	return mgr.Register("customer", domain.PropertySpec{
		Name:     "tax_id",
		Required: true,
	})
}
```
