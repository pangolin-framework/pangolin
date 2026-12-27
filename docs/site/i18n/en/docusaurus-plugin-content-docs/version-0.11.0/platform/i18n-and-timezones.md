---
title: Runtime Localization & Tenant Timezones
sidebar_label: i18n & Timezones
description: VFS-layered modular localization, resource inheritance, BCP-47 Accept-Language negotiation, DB dynamic overrides, tenant timezones, and archguard missing-key verification.
---

:::tip[New in v0.4.0]
`v0.4.0` introduces `platform/i18n`, cross-3-DB `platform/i18n/database` (migration `4700001_i18n.sql`), and build-time missing translation key checking (`I18N_KEY_MISSING`) in `tools/archguard`.
:::

## Modular VFS Layer Merging & Resource Inheritance

Modules mount JSON bundles into `kernel/vfs.Overlay`. Downstream modules override individual keys at the same virtual path while `i18n.Manager` merges layers in Module DAG topological order via `overlay.ReadAll`. Lookup precedence is:

`Tenant DB Override` → `System DB Override` → `VFS Merged Resource` → `Inherited BaseResources`, applying the BCP-47 fallback chain (e.g. `zh-Hant-TW → zh-Hant → en`) at each layer.

```go
package example

import (
	"context"

	"github.com/pangolin-framework/pangolin/kernel/vfs"
	"github.com/pangolin-framework/pangolin/platform/i18n"
)

func initI18n(overlay *vfs.Overlay, store i18n.OverrideStore) (*i18n.Manager, error) {
	return i18n.NewManager(overlay, "en", []string{"en", "zh-Hant", "ja"}, []i18n.Resource{
		{Name: "common", VirtualPath: "locales/common"},
		{Name: "orders", VirtualPath: "locales/orders", BaseResources: []string{"common"}},
	}, i18n.WithOverrideStore(store))
}

func greet(ctx context.Context, mgr *i18n.Manager) string {
	return mgr.T(ctx, "orders", "greeting", map[string]any{"name": "Ada"})
}
```

## HTTP Negotiation, Tenant Timezones & ArchGuard

- **`i18n.Middleware(mgr)`**: negotiates `?lang=` / `Accept-Language` via `golang.org/x/text/language` and binds the tenant's IANA timezone (stdlib `time/tzdata`) into `context.Context` (`i18n.LocaleFromContext`, `i18n.TimezoneFromContext`).
- **Versioned Cache Invalidation**: dynamic overrides and tenant timezone updates atomically bump a version counter in `platform/i18n/database` so nodes refresh automatically.
- **Build-Time Guard**: pass `mgr.Keys()` to `archguard.Config.DefinedI18nKeys` to flag missing translation keys (`I18N_KEY_MISSING`), and call `mgr.CheckCompleteness()` in CI tests.
