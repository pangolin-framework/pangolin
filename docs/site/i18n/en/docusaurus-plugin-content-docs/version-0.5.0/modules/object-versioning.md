---
title: Object Versioning & Blob Overwrite Retention
description: Explicit-action linear snapshots, CollectionKey canonical SHA-256 deduplication, RFC 6902 key-aligned diffs, generic Reconcile restores, labels, pins, As-Of queries, protected pruning, and Blob bridge.
---

:::tip[New in v0.5.0]
`v0.5.0` adds `modules/objectversioning`, `modules/objectversioning/database` (migration `4800004_objectversioning.sql`), `modules/objectversioning/http`, the bridge package `modules/objectversioning/blob`, and optional `OverwritePolicy` support in `platform/blob`.
:::

## Explicit Versioning & Canonical Deduplication

`modules/objectversioning` uses three FK-free tables (version snapshots, named labels, and case pins) and creates versions only on explicit business operations (`Commit`, `Publish`, `Restore`):

- **CollectionKey Canonical JSON & SHA-256 Dedup**: Sorts nested collections by declared `CollectionKey` fields before hashing, skipping redundant version writes when semantic content has not changed.
- **RFC 6902 Key-Aligned Diff & Generic `Reconcile[T, K]`**: Produces stable key-aligned JSON patches between versions and supplies generic `Reconcile[T, K]` helpers to restore child collections cleanly.
- **Labels, Pins & As-Of Queries**: Supports mutable labels (such as `published`), reference pins (`/object-versions/versions/{versionId}/pins/{holder}`), and `GetAsOf` point-in-time lookups using `EffectiveFrom`.
- **Protected Pruning (`Prune`)**: Supports `KeepAll`, `KeepLast`, and `Tiered` retention policies while automatically protecting the latest version, labeled versions, pinned versions, and future-effective versions, with `OnPrunedHook` callbacks for external resource cleanup.

## Isolated Bridge Package: `modules/objectversioning/blob`

`platform/blob` adds an optional `OverwritePolicy` (defaulting to backward-compatible in-place overwrite when nil). Applications combining Blob storage with versioning attach `modules/objectversioning/blob`'s `OverwriteHook` and `PruneCleanup` so file overwrites retain historical versions and pruned versions safely reclaim unreferenced blobs.

```go
package example

import (
	"context"

	"github.com/pangolin-framework/pangolin/modules/objectversioning"
	ovblob "github.com/pangolin-framework/pangolin/modules/objectversioning/blob"
	ovdb "github.com/pangolin-framework/pangolin/modules/objectversioning/database"
	ovhttp "github.com/pangolin-framework/pangolin/modules/objectversioning/http"
	"github.com/pangolin-framework/pangolin/platform/blob"
)

func wireVersioning(store *ovdb.Store, reg *blob.Registry) (*objectversioning.Service, *ovhttp.Handler) {
	cleanup := ovblob.NewPruneCleanup(reg)
	svc := objectversioning.NewService(store, objectversioning.WithOnPruned(cleanup.OnPruned))
	return svc, ovhttp.NewHandler(svc)
}

func commitPolicy(ctx context.Context, svc *objectversioning.Service, payload []byte) (objectversioning.Version, error) {
	return svc.Commit(ctx, objectversioning.CommitRequest{
		ResourceType: "policy",
		ResourceID:   "pol-1",
		Payload:      payload,
	})
}
```
