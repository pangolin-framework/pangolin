---
title: Object Tags & ShareLink Bridge (ObjectTags)
description: FK-free two-table polymorphic object tags, decoupled tag permissions vs. resource visibility, batch N+1-free reads, forward filtering, reverse lookup, and the isolated ObjectTags x ShareLinks bridge.
---

:::tip[New in v0.5.0]
`v0.5.0` adds `modules/objecttags`, `modules/objecttags/database` (migration `4800003_objecttags.sql`), `modules/objecttags/http`, and the dedicated bridge package `modules/objecttags/sharelink` across PostgreSQL (with `FORCE RLS`), MySQL 8.4, and SQLite.
:::

## FK-Free Two-Table Design & Security Decoupling

`modules/objecttags` stores a tenant-scoped tag catalog and polymorphic tag assignments in two FK-free tables:

- **Decoupled Tag Permission vs. Data Visibility**: Having `objecttags.view` or `objecttags.manage` never bypasses resource visibility—callers must still satisfy the business layer's `DataAccessScope`.
- **N+1-Free Batch Reads & Querying**: Provides `ListTagsForResources` to load tags for an entire page in one SQL query, plus `FindResourceIDsByTags` (`MatchAny` / `MatchAll`) for forward filtering and cross-type reverse lookups.
- **Orphan Cleanup**: Exposes `PurgeOrphans` to remove stale assignments for deleted business records.

## Isolated Bridge Package: `modules/objecttags/sharelink`

Following panGOlin's bridge-module isolation rule (enforced by `tools/archguard`'s `MODULE_BRIDGE_ISOLATION` check), `modules/objecttags` and `modules/sharelink` have zero direct dependency on one another. Applications using both simply wire `modules/objecttags/sharelink` to translate a validated share token into a `CrossBoundaryAccessScope`, exposing tags only for the shared resource without leaking tenant-wide catalogs.

```go
package example

import (
	"context"

	"github.com/pangolin-framework/pangolin/modules/objecttags"
	otdb "github.com/pangolin-framework/pangolin/modules/objecttags/database"
	othttp "github.com/pangolin-framework/pangolin/modules/objecttags/http"
	otshare "github.com/pangolin-framework/pangolin/modules/objecttags/sharelink"
	"github.com/pangolin-framework/pangolin/modules/sharelink"
)

func wireObjectTags(store *otdb.Store, shareSvc *sharelink.Service) (*objecttags.Service, *othttp.Handler) {
	bridge := otshare.NewCrossBoundaryResolver(shareSvc)
	svc := objecttags.NewService(store, objecttags.WithCrossBoundaryResolver(bridge))
	return svc, othttp.NewHandler(svc)
}

func tagDocument(ctx context.Context, svc *objecttags.Service, docID string, tagIDs []string) error {
	return svc.Assign(ctx, objecttags.ResourceRef{Type: "document", ID: docID}, tagIDs)
}
```
