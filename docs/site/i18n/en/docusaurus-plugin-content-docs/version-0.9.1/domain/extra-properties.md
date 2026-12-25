---
title: Entity Extra Properties (domain.ExtraProperties)
sidebar_label: Extra Properties
description: Declaratively extend module entities with validated custom fields and defaults without modifying module source code using zero-dependency ExtraProperties and ExtensionManager.
---

> **Related topic**: Extracted from the multi-service guide. For per-tenant database routing, see [Per-Tenant Databases and Hybrid Routing](../platform/multi-service-and-tenant-db.md).

:::tip[New in v0.5.0 · Updated in v0.5.1]
`v0.5.0` adds `domain.ExtraProperties` / `ExtensionManager`. `v0.5.1` hardens `ExtraProperties` numeric and `NaN` validation.
:::

## Entity Extra Properties (`domain.ExtraProperties`)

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
