---
title: Multi-Service Deployment, Dynamic Definitions & Per-Tenant Databases
description: Signed cross-service context propagation, service-namespaced dynamic definitions, hybrid per-tenant database routing, and non-invasive entity ExtraProperties.
---

:::tip[New in v0.5.0 · Updated in v0.5.1]
`v0.5.0` adds `transport/http/propagation`, `platform/definitions` (migration `4800007_dynamic_definitions.sql`), `persistence/tenantdb` (migration `4800008_tenant_databases.sql`), and `domain.ExtraProperties` / `ExtensionManager` to support smooth evolution from modular monoliths to multi-service and per-tenant DB architectures. `v0.5.1` adds patch migrations `4800013_definitions_v051.sql` and `4800014_tenantdb_v051.sql` (case-sensitive MySQL collations), enforces fail-closed `propagation.Middleware` defaults, fixes nested `uow.Required` under `NewRoutingManager` and `leasedTx` forwarding/deadlocks, switches `definitions` to native atomic upserts, and hardens `ExtraProperties` numeric/`NaN` validation.
:::

## 1. Signed Cross-Service Context Propagation (`transport/http/propagation`)

When splitting services, upstream callers construct a `propagation.NewSigner` and wrap their HTTP client with `&propagation.RoundTripper{Base, Signer}` to sign current `identity` (including `Actor` impersonation), `scope`, `i18n`, and `observability` trace state into the `X-Pangolin-Context` header using `security/keyring` (`HS256`/`EdDSA`). Downstream services attach `propagation.Middleware` (fail-closed by default against missing or duplicate headers, stripping the raw header after verification) to enforce signature verification, 60-second TTL + clock skew bounds, and caller allowlists before restoring trusted context.

```go
package example

import (
	"net/http"

	"github.com/pangolin-framework/pangolin/security/keyring"
	"github.com/pangolin-framework/pangolin/transport/http/propagation"
)

func newInternalClient(ring keyring.KeyRing) (*http.Client, error) {
	signer, err := propagation.NewSigner(
		ring,
		"orders-api",
		propagation.WithPurpose(propagation.PurposePropagation),
	)
	if err != nil {
		return nil, err
	}
	return &http.Client{
		Transport: &propagation.RoundTripper{
			Base:   http.DefaultTransport,
			Signer: signer,
		},
	}, nil
}
```

## 2. Dynamic Definition Store (`platform/definitions`)

When multiple services share a platform database or central administration UI, `platform/definitions` persists each service's permissions, settings, features, and localization definitions via `Publisher.PublishNamespace` under its own `ServiceName` namespace—preventing cross-service overwrites while skipping unchanged snapshots via content hashing and aggregating across services with `CompositeDefinitionReader`.

```go
package example

import (
	"context"

	"github.com/pangolin-framework/pangolin/platform/definitions"
	defdb "github.com/pangolin-framework/pangolin/platform/definitions/database"
)

func syncDefinitions(ctx context.Context, store *defdb.Store, bundle definitions.Bundle) (definitions.PublishResult, error) {
	pub, err := definitions.NewPublisher(store, nil)
	if err != nil {
		return definitions.PublishResult{}, err
	}
	return pub.PublishNamespace(ctx, "orders-api", bundle)
}
```

## 3. Hybrid Per-Tenant Database Routing (`persistence/tenantdb`)

Enterprise SaaS deployments often mix a shared database with dedicated databases for key tenants. `persistence/uow` introduces backward-compatible `ResourceResolver` and `NewRoutingManager`, paired with `persistence/tenantdb`:

- **Envelope-Encrypted DSN Registry**: Dedicated tenant DSNs are envelope-encrypted with `security/keyring` in `4800008_tenant_databases.sql` / `4800014_tenantdb_v051.sql` and never leaked in logs or API responses.
- **Bounded Pool Cache (`PoolCache`)**: Enforces LRU capacity and `IdleTTL` eviction while protecting active transactions from premature pool closure.
- **Deduplicated Migrations, Seeding & Strict Dedicated Mode**: `MigrateAll` and `SeedAll` deduplicate shared DSNs so every physical database is migrated and seeded cleanly in one pass; since `v0.8.0`, set `RouterConfig.RequireDedicated: true` to fail closed whenever a tenant lacks a dedicated database entry instead of falling back to the shared pool.

```go
package example

import (
	"time"

	dbport "github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/tenantdb"
	tdbstore "github.com/pangolin-framework/pangolin/persistence/tenantdb/database"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/security/keyring"
)

func wireTenantRouter(
	store *tdbstore.Store,
	shared dbport.Resource,
	enc keyring.EnvelopeEncryptor,
	cache *tenantdb.PoolCache,
) (uow.UnitOfWorkManager, error) {
	router, err := tenantdb.NewTenantResourceRouter(tenantdb.RouterConfig{
		DefaultResource: shared,
		DefaultDriver:   dbport.EnginePostgres,
		Store:           store,
		Encryptor:       enc,
		Cache:           cache,
	})
	if err != nil {
		return nil, err
	}
	return uow.NewRoutingManager(router, uow.DefaultOptions{
		DefaultTimeout:      5 * time.Second,
		CleanupTimeout:      2 * time.Second,
		HookTimeout:         2 * time.Second,
		MaxRequiresNewDepth: 4,
	})
}
```

## 4. Entity Extra Properties (`domain.ExtraProperties`)

The zero-dependency `domain` package provides `ExtraProperties`, `HasExtraProperties`, and `ExtensionManager` so host applications can declaratively extend module entities with validated custom fields without editing module source code.

```go
package example

import "github.com/pangolin-framework/pangolin/domain"

func registerCustomerFields(mgr *domain.ExtensionManager) error {
	return mgr.Register("customer", domain.PropertyDefinition{
		Name:        "tax_id",
		Type:        domain.PropString,
		Required:    true,
		ExposeInAPI: true,
	})
}
```
