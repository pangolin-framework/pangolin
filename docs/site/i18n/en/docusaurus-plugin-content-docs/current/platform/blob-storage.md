---
title: Blob Containers, Usage & Quotas
description: Typed Blob Containers, default fallback providers, two-phase Stage/Commit uploads, orphan GC, usage tracking, edition quotas, and the isolated S3 sub-module.
---

:::tip[New in v0.4.0 · Hardened in v0.8.0]
`v0.4.0` introduces `platform/blob`, `platform/blob/local`, cross-3-DB `platform/blob/database` (migration `4700003_blob.sql`), and the independent Go sub-module `platform/blob/s3`. `v0.8.0` adds hard-quota ledger migration `4920002_blob_quota.sql`, `DefaultMaxObjectBytes` (64 MiB default per-object cap), and metadata-first staging to eliminate concurrent quota TOCTOU overruns and untracked orphan writes.
:::

## Typed Blob Containers & Two-Phase Uploads

Each Blob Container binds its own storage Provider (Local, S3, or fallback default), multi-tenant isolation mode, per-object size limit (defaulting to `blob.DefaultMaxObjectBytes = 64 MiB`), and optional Edition quota feature:

1. **`Stage` (Phase 1)**: validates scope and per-object size limit while computing SHA-256, atomically reserves tenant quota (`committed + staged + size <= limit`) in `pangolin_blob.quotas` / `pangolin_blob_quotas` and writes the `staged` metadata record with `StagingTTL` first, then writes bytes to physical storage. On physical write failure, best-effort cleanup deletes the staged record and releases the reservation so crashes never leave untracked orphans.
2. **`Commit` (Phase 2)**: runs inside `uow.Within`, joining the active DB transaction to transition `staged → committed`; rolled-back transactions never expose staged files.
3. **`CollectOrphans` (Background GC)**: removes expired staged uploads and `MarkDeleting` blobs from physical storage and metadata, reclaiming quota cleanly.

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

`platform/blob/s3` isolates `aws-sdk-go-v2/service/s3` in its own `go.mod`, supporting AWS S3 and S3-compatible stores (RustFS, MinIO, Cloudflare R2, Garage via custom `Endpoint` and `UsePathStyle: true`).
