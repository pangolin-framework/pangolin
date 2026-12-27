---
title: Scoped Share Links (modules/sharelink)
sidebar_label: Share Links
description: Hash-only, single-resource share links bound to AllowedActions with AllowAnonymous, TTL, atomic MaxUses caps, instant Revoke, and AuditSink logging.
---

> **Related pages**: Tenant outbound webhooks (`modules/webhook`) are documented on **[Outbound Webhooks](../platform/webhooks-and-sharelinks.md)**. For migration deployment, see **[Database Migrations](../data/migrations.md)**.

:::tip[New in v0.4.0]
`v0.4.0` adds `modules/sharelink` (migration `4700007_sharelink.sql`) across PostgreSQL (`FORCE RLS`), MySQL 8.4, and SQLite.
:::

## Scoped Share Links (`modules/sharelink`)

Owners issue restricted links bound to `(TenantID, ScopeKind, ScopeID, ResourceType, ResourceID, AllowedActions)`:

- **Hash-Only Persistence**: only SHA-256 `TokenHash` is stored; the raw token is returned once at issuance.
- **Strict Controls**: configurable `AllowAnonymous`, `TTL`, atomic database `MaxUses` cap (`used_count < max_uses`), instant `Revoke`, and `AuditSink` logging.

```go
package example

import (
	"context"
	"time"

	"github.com/pangolin-framework/pangolin/modules/sharelink"
)

func issueLink(ctx context.Context, svc *sharelink.Service) (string, error) {
	_, rawToken, err := svc.Create(ctx, sharelink.CreateRequest{
		ResourceType:   "invoice",
		ResourceID:     "inv-42",
		AllowedActions: []string{"read", "download"},
		AllowAnonymous: true,
		MaxUses:        5,
		TTL:            48 * time.Hour,
	})
	return rawToken, err
}
```

## Next Steps

- **[Outbound Webhooks](../platform/webhooks-and-sharelinks.md)**: Configure tenant outbound webhook subscriptions, dual-secret rotation, and dial-time SSRF defense.
- **[Database Migrations](../data/migrations.md)**: Learn how `4700007_sharelink.sql` integrates into cross-3-DB migrations.
