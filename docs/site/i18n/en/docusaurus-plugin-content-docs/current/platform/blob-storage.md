---
title: Blob Containers, Usage & Quotas
sidebar_label: Blob Storage
description: Typed Blob Containers, default fallback providers, two-phase Stage/Commit uploads, orphan GC, usage tracking, edition quotas, and the isolated S3 sub-module.
---

:::tip[New in v0.4.0 · Hardened in v0.8.0]
`v0.4.0` introduces `platform/blob`, `platform/blob/local`, cross-3-DB `platform/blob/database` (migration `4700003_blob.sql`), and the independent Go sub-module `platform/blob/s3`. `v0.8.0` adds hard-quota ledger migration `4920002_blob_quota.sql`, upload-lease migration `4920003_blob_upload_lease.sql`, `DefaultMaxObjectBytes` (64 MiB default per-object cap), `StateUploading` lease fencing, active-UOW fail-closed guards on `Stage`/`Overwrite`, and transactional `OverwriteFromStaged`.
:::

## Typed Blob Containers & Two-Phase Uploads

Each Blob Container binds its own storage Provider (Local, S3, or fallback default), multi-tenant isolation mode, per-object size limit (defaulting to `blob.DefaultMaxObjectBytes = 64 MiB`), and optional Edition quota feature (declaring `QuotaFeature` requires `WithQuotaChecker` on `NewRegistry`):

1. **`Stage` (Phase 1 — MUST run outside `uow.Within`)**: validates scope and per-object size limit while computing SHA-256, atomically reserves tenant quota (`committed + staged + uploading + size <= limit`) in `pangolin_blob.quotas` / `pangolin_blob_quotas` and writes a leased `uploading` row first, uploads bytes to physical storage, and atomically CAS-promotes `uploading → staged` under `UploadToken` fencing (the lease is a hard lease: an expired upload can never be promoted, and cleanup always verifies `UploadToken` ownership through `AbandonUpload` before calling `Provider.Delete` so already-committed bytes are never removed on ambiguous outcomes). `Stage` cancels `Provider.Put` once it can no longer confirm its lease; failed, cancelled and GC-reclaimed uploads keep a late-write fence tombstone one `UploadLease` long, and GC deletes the key again after the fence and finalizes the tombstone via `FinalizeOrphan` only if the fence was not concurrently extended (`MarkDeleting` also rejects active `uploading` leases). Calling `Stage` or `Overwrite` inside an active UOW fails closed; use `Stage` outside the UOW followed by `OverwriteFromStaged` inside the UOW.
2. **`Commit` (Phase 2)**: runs inside `uow.Within`, joining the active DB transaction to transition `staged → committed`; rolled-back transactions never expose staged files.
3. **`CollectOrphans` (Background GC)**: removes expired `uploading` (past `UploadLease`), expired `staged` (past `StagingTTL`), and `MarkDeleting` blobs from physical storage and metadata, reclaiming quota cleanly.

```go
package example

import (
	"bytes"
	"context"
	"time"

	"github.com/pangolin-framework/pangolin/platform/blob"
	"github.com/pangolin-framework/pangolin/platform/blob/local"
)

type Invoices struct{}

func uploadInvoice(ctx context.Context, meta blob.MetadataStore, quota blob.QuotaChecker) (blob.Object, error) {
	prov, err := local.New("./var/blobs")
	if err != nil {
		return blob.Object{}, err
	}
	reg, err := blob.NewRegistry(prov, meta, blob.WithQuotaChecker(quota))
	if err != nil {
		return blob.Object{}, err
	}
	if err := reg.Register(blob.ContainerConfig{
		Name:           "invoices",
		QuotaFeature:   "storage.max_bytes",
		MaxObjectBytes: 25 << 20,
		StagingTTL:     time.Hour,
	}); err != nil {
		return blob.Object{}, err
	}
	c, err := blob.ContainerFor[Invoices](reg, "invoices")
	if err != nil {
		return blob.Object{}, err
	}
	staged, err := c.Stage(ctx, "inv-2026.pdf", "application/pdf", bytes.NewReader([]byte("%PDF")))
	if err != nil {
		return blob.Object{}, err
	}
	return c.Commit(ctx, staged.ID)
}
```

## Isolated `platform/blob/s3` Sub-Module

`platform/blob/s3` isolates `aws-sdk-go-v2/service/s3` in its own `go.mod`, supporting AWS S3 and S3-compatible stores (RustFS, MinIO, Cloudflare R2, Garage via custom `Endpoint` and `UsePathStyle: true`):

```bash
go get github.com/pangolin-framework/pangolin/platform/blob/s3@v0.10.0
```
