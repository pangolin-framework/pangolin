# platform/blob

Typed Blob Containers with per-container Provider binding, default fallback provider, multi-tenant isolation, two-phase `Stage` → `Commit` uploads, background orphan GC (`CollectOrphans`), usage tracking, and Edition/Feature quota enforcement.

- `platform/blob/local`: pure-stdlib local filesystem provider with path-traversal protection and atomic writes.
- `platform/blob/database`: cross-3-DB metadata & usage store (`4700003_blob.sql`).
- `platform/blob/s3`: independent Go sub-module using `aws-sdk-go-v2/service/s3`.

`CollectOrphans` runs outside business UOWs and rejects an active UOW before deleting physical bytes. Standalone overwrite requires a metadata store with atomic `Replace`; built-in stores update both records and quota together. Failed late-upload cleanup retains a durable deleting record for the next GC. See [ADR17](../../docs/adr/ADR17-review-regression-boundaries.md).

The upload lease is a hard lease: `CompleteUpload(ctx, id, token, now, stagedExpiresAt)` promotes only while `UploadLeaseUntil > now`, the exact complement of `ClaimExpiredOrphan`. `Stage` cancels `Provider.Put` once it can no longer confirm its lease, and a failed or cancelled Put becomes a `StateDeleting` tombstone through `AbandonUpload` (quota released at once). When GC reclaims an expired upload, or an upload is abandoned with an unknown outcome, the tombstone keeps a late-write fence (`UploadLeaseUntil`, one `UploadLease` long): GC deletes the key immediately, hides the tombstone until the fence passes (`GCReport.Fenced`), then deletes the key again and removes the record. Providers must stop applying a cancelled or failed Put within `UploadLease/2`. A writer that stalls beyond the fence and then crashes can still leave bytes; the `Provider` interface cannot list keys, so pair it with storage-side lifecycle rules. Run caller-facing stores on the application database role and `CollectOrphans` on the worker role. See [ADR18](../../docs/adr/ADR18-review-5a4ca2e-fences.md).
