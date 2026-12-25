---
title: Object Tags & ShareLink Bridge (ObjectTags)
sidebar_label: Object Tags
description: FK-free two-table polymorphic object tags, decoupled tag permissions vs. resource visibility, batch N+1-free reads, forward filtering, reverse lookup, and the isolated ObjectTags x ShareLinks bridge.
---

:::tip[New in v0.5.0 · Updated in v0.5.1]
`v0.5.0` adds `modules/objecttags`, `modules/objecttags/database` (migration `4800003_objecttags.sql`), `modules/objecttags/http`, and the dedicated bridge package `modules/objecttags/sharelink` across PostgreSQL (with `FORCE RLS`), MySQL 8.4, and SQLite. `v0.5.1` enforces `VisibleFilter` on single-object HTTP tag routes, fails closed on UOW boundary errors, escapes SQL `LIKE` wildcards, and validates grant owner/action in the `sharelink` bridge.
:::

## FK-Free Two-Table Design & Security Decoupling

`modules/objecttags` stores a tenant-scoped tag catalog and polymorphic tag assignments in two FK-free tables:

- **Decoupled Tag Permission vs. Data Visibility**: Having `objecttags.view` or `objecttags.manage` never bypasses resource visibility—callers must still satisfy the business layer's `DataAccessScope` and `TaggableSpec.VisibleFilter`.
- **N+1-Free Batch Reads & Querying**: Provides `BatchTagsForObjects` to load tags for an entire page in batched SQL queries, plus `Search` and `PredicateSQL` (`MatchAny` / `MatchAll`) for forward filtering and cross-type reverse lookups.
- **Orphan Cleanup**: Exposes `PurgeOrphans` to remove stale assignments for deleted business records.

## Isolated Bridge Package: `modules/objecttags/sharelink`

Following panGOlin's bridge-module isolation rule (enforced by `tools/archguard`'s `MODULE_BRIDGE_ISOLATION` check), `modules/objecttags` and `modules/sharelink` have zero direct dependency on one another. Applications using both simply wire `modules/objecttags/sharelink` via `NewBridge`, `WithReadSourceResolver`, and `WrapVisibleFilter` to translate a validated share token into a `CrossBoundaryAccessScope`, exposing tags only for the shared resource without leaking tenant-wide catalogs.

```go
package example

import (
	"context"

	"github.com/pangolin-framework/pangolin/modules/objecttags"
	otdb "github.com/pangolin-framework/pangolin/modules/objecttags/database"
	othttp "github.com/pangolin-framework/pangolin/modules/objecttags/http"
	otshare "github.com/pangolin-framework/pangolin/modules/objecttags/sharelink"
	"github.com/pangolin-framework/pangolin/modules/sharelink"
	"github.com/pangolin-framework/pangolin/security/policy"
)

func wireObjectTags(
	store *otdb.Store,
	shareSvc *sharelink.Service,
	auth policy.Authorizer,
) (*objecttags.Service, *othttp.Handler, error) {
	bridge, err := otshare.NewBridge(shareSvc, "document")
	if err != nil {
		return nil, nil, err
	}
	svc, err := objecttags.NewService(store, objecttags.WithReadSourceResolver(bridge))
	if err != nil {
		return nil, nil, err
	}
	handler, err := othttp.NewHandler(svc, auth)
	if err != nil {
		return nil, nil, err
	}
	return svc, handler, nil
}

func tagDocument(ctx context.Context, svc *objecttags.Service, docID string, tagIDs []string) error {
	return svc.AssignTags(ctx, "document", docID, tagIDs)
}
```
