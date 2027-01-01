# `security/policy/database`

Driver-neutral persistent `policy.GrantStore` supporting PostgreSQL, MySQL, and SQLite via `persistence/database.Dialect`.

- **Migrations**: `MigrationsFor(engine)` provides `4300001_permissions.sql` creating `roles`, `role_assignments`, and `permission_grants`.
- **Isolation**: Every role, assignment, and non-system grant is keyed by exact `(tenant_id, scope_kind, scope_id)`.
- **Safety**: Static roles cannot be renamed or deleted; roles with active assignments cannot be deleted (`policy.ErrRoleInUse`).
- **Standalone operations**: Every read and write may run outside a business UOW, as a transport entry policy (`PrincipalRoleIDs`, `SnapshotRules` behind `policy.GrantAuthorizer`) or a `policy.Manager` / `security/policy/http` adapter mounted without a UOW does. Inside a UOW the store joins the UOW executor. Outside one, on PostgreSQL with a trusted binding (`scope.Current`), each call runs in a short store-owned transaction (read-only for reads) carrying the bound scope as the transaction-local RLS settings, so `FORCE RLS` follows the binding, never the target argument. Without a binding nothing tenant-scoped is visible or writable for the application role (fail closed). Standalone writes always run in one transaction on every engine, so multi-statement operations (`UpdateRole`, `AssignRole`, role deletion, `SyncOriginRoles`) commit atomically. Use a business UOW when several Manager calls must commit together.

The SQL template store checks `policy.CheckTemplateAccess` before every operation, including snapshot reads. A bound tenant may read system defaults and manage only its own templates. Use a privileged deployment context to seed system defaults. Verify with `TestSQLiteTemplateTenantIsolation` and `ExternalAuthzPortability`.
