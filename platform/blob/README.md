# platform/blob

Typed Blob Containers with per-container Provider binding, default fallback provider, multi-tenant isolation, two-phase `Stage` → `Commit` uploads, background orphan GC (`CollectOrphans`), usage tracking, and Edition/Feature quota enforcement.

- `platform/blob/local`: pure-stdlib local filesystem provider with path-traversal protection and atomic writes.
- `platform/blob/database`: cross-3-DB metadata & usage store (`4700003_blob.sql`).
- `platform/blob/s3`: independent Go sub-module using `aws-sdk-go-v2/service/s3`.
