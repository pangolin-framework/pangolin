---
title: Dynamic Definition Store (platform/definitions)
sidebar_label: Dynamic Definitions
description: Persist permissions, settings, feature flags, and localization definitions isolated by ServiceName namespace when multiple services share a platform database.
---

> **Related topic**: Extracted from the multi-service guide. For per-tenant database routing, see [Per-Tenant Databases and Hybrid Routing](multi-service-and-tenant-db.md).

:::tip[New in v0.5.0 · Updated in v0.5.1]
`v0.5.0` adds `platform/definitions` (migration `4800007_dynamic_definitions.sql`). `v0.5.1` adds patch migration `4800013_definitions_v051.sql` (case-sensitive MySQL collations) and switches `definitions` to native atomic upserts.
:::

## Dynamic Definition Store (`platform/definitions`)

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
