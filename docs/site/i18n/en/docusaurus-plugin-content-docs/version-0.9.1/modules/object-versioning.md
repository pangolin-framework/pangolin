---
title: Object Versioning & Blob Overwrite Retention
sidebar_label: Object Versioning
description: Explicit-action linear snapshots, CollectionKey canonical SHA-256 deduplication, RFC 6902 key-aligned diffs, generic Reconcile restores, labels, pins, As-Of queries, protected pruning, and Blob bridge.
---

:::tip[New in v0.5.0 · Updated in v0.8.0]
`v0.5.0` adds `modules/objectversioning`, `modules/objectversioning/database` (migration `4800004_objectversioning.sql`), `modules/objectversioning/http`, the bridge package `modules/objectversioning/blob`, and optional `OverwritePolicy` support in `platform/blob`. `v0.5.1` adds patch migration `4800010_objectversioning_v051.sql` for full `(tenant_id, scope_kind, scope_id)` owner isolation and native atomic upserts. `v0.8.0` hardens `modules/objectversioning/blob` so both `BeforeOverwrite` and `PruneCleanup` require an active writable UOW and use shared-reference checks plus transactional `StateDeleting` tombstones instead of pre-commit physical deletes (see below and ADR20).
:::

## Explicit Versioning & Canonical Deduplication

`modules/objectversioning` uses three FK-free tables (version snapshots, named labels, and case pins) and creates versions only on explicit business operations (`Commit`, `Publish`, `Restore`):

- **CollectionKey Canonical JSON & SHA-256 Dedup**: Sorts nested collections by declared `CollectionKey` fields and normalizes JSON numbers before hashing, skipping redundant version writes when semantic content has not changed.
- **RFC 6902 Key-Aligned Diff & Generic `Reconcile[T, K]`**: Produces stable key-aligned JSON patches between versions and supplies generic `Reconcile[T, K]` helpers to restore child collections cleanly.
- **Labels, Pins & As-Of Queries**: Supports mutable labels (such as `published`), reference pins (`/object-versions/versions/{versionId}/pins/{holder}`), and `GetAsOf` point-in-time lookups using `EffectiveFrom`.
- **Protected Pruning (`Prune`)**: Supports `KeepAll`, `KeepLast`, and `Tiered` retention policies while atomically protecting the latest version, labeled versions, pinned versions, and future-effective versions in SQL, with `OnPrunedHook` callbacks for external resource cleanup.

## Isolated Bridge Package: `modules/objectversioning/blob`

`platform/blob` adds an optional `OverwritePolicy` (defaulting to backward-compatible in-place overwrite when nil). Applications combining Blob storage with versioning attach `modules/objectversioning/blob`'s `NewOverwriteHook` and `PruneCleanup` so file overwrites retain historical versions and pruned versions safely reclaim unreferenced blobs and quota metadata.

When an overwrite keeps history, the version snapshot and the blob replacement must commit in one transaction: call `Stage` outside the UOW to upload the new content, then call `OverwriteFromStaged` inside a writable UOW. Calling `Overwrite` outside a UOW returns `UOW_REQUIRED` before anything is written. Likewise, `PruneCleanup` must run alongside `Service.Prune` inside an active writable UOW: it checks remaining/restored versions of the same object in that transaction to protect shared blob references, marks unreferenced archived blobs `StateDeleting` atomically (releasing quota on commit without performing irreversible physical deletes before commit, and calling `uow.Fail` on any error), and relies on post-commit `Registry.CollectOrphans` on the worker role to remove physical bytes and finalize tombstones. If `reg` does not carry an `*OverwriteHook`, pass `ovblob.PruneCleanup(reg, svc)` explicitly.

```go
package example

import (
	"context"

	"github.com/pangolin-framework/pangolin/modules/objectversioning"
	ovblob "github.com/pangolin-framework/pangolin/modules/objectversioning/blob"
	ovdb "github.com/pangolin-framework/pangolin/modules/objectversioning/database"
	ovhttp "github.com/pangolin-framework/pangolin/modules/objectversioning/http"
	"github.com/pangolin-framework/pangolin/platform/blob"
	"github.com/pangolin-framework/pangolin/security/policy"
)

func wireVersioning(
	store *ovdb.Store,
	auth policy.Authorizer,
) (*objectversioning.Service, *ovhttp.Handler, *ovblob.OverwriteHook, error) {
	svc, err := objectversioning.NewService(store)
	if err != nil {
		return nil, nil, nil, err
	}
	handler, err := ovhttp.NewHandler(svc, auth)
	if err != nil {
		return nil, nil, nil, err
	}
	hook, err := ovblob.NewOverwriteHook(svc)
	if err != nil {
		return nil, nil, nil, err
	}
	return svc, handler, hook, nil
}

func commitAndPrunePolicy(
	ctx context.Context,
	svc *objectversioning.Service,
	reg *blob.Registry,
	state any,
) (objectversioning.Version, bool, error) {
	ver, created, err := svc.Commit(ctx, objectversioning.CommitRequest{
		ObjectType: "policy",
		ObjectID:   "pol-1",
		State:      state,
	})
	if err != nil {
		return objectversioning.Version{}, false, err
	}
	_, _ = svc.Prune(ctx, ovblob.ObjectTypeBlob, "docs:pol-1.pdf", objectversioning.KeepLast(5), ovblob.PruneCleanup(reg))
	return ver, created, nil
}
```
