# persistence/tenantdb

Hybrid per-tenant dedicated database routing (`TenantResourceRouter`, bounded LRU/IdleTTL `PoolCache` with active-transaction protection, `security/keyring` envelope-encrypted DSNs, `uow.ResourceResolver` integration, and DSN-deduplicated `MigrateAll`/`SeedAll`).
