# modules/tenantmanagement

Host-only SaaS tenant master lifecycle management (`pangolin_tenantmanagement.tenants`, migration `4960011_tenantmanagement.sql` across PostgreSQL `FORCE RLS`, MySQL `utf8mb4_bin`, SQLite).

- Fail-closed `403 HOST_ONLY` guard on non-Host callers.
- Immutable `ID`, renameable non-UUID `Name`, and soft-delete tombstones keeping `normalized_name` reserved against hijacking.
- Dual-key cache (`id` + `normalized_name`) with bounded negative cache and post-commit `uow.OnCompleted` active invalidation.
- `security/keyring` AES-256-GCM encrypted per-tenant DSNs and secret-free provisioning Outbox events.
