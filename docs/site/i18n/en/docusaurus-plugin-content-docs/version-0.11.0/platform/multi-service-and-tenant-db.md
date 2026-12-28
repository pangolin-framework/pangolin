---
title: Per-Tenant Databases and Hybrid Routing (persistence/tenantdb)
sidebar_label: Per-Tenant Databases
description: Envelope-encrypted tenant DSN registry, bounded PoolCache, deduplicated migrations and seeding, and hybrid routing with strict dedicated mode.
---

> **Split into focused pages**: The other three topics formerly on this page now live at [Context Propagation (`transport/http/propagation`)](../security/http-propagation.md), [Dynamic Definitions (`platform/definitions`)](dynamic-definitions.md), and [Extra Properties (`domain.ExtraProperties`)](../domain/extra-properties.md).

:::tip[New in v0.5.0 · Updated in v0.5.1 · v0.8.0]
`v0.5.0` adds `persistence/tenantdb` (migration `4800008_tenant_databases.sql`) to support smooth evolution from modular monoliths to per-tenant database architectures. `v0.5.1` adds patch migration `4800014_tenantdb_v051.sql` (case-sensitive MySQL collations) and fixes nested `uow.Required` under `NewRoutingManager` and `leasedTx` forwarding/deadlocks. Since `v0.8.0`, `RouterConfig.RequireDedicated: true` enables strict dedicated-database enforcement.
:::

## Hybrid Per-Tenant Database Routing (`persistence/tenantdb`)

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
