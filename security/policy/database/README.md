# `security/policy/database`

Driver-neutral persistent `policy.GrantStore` supporting PostgreSQL, MySQL, and SQLite via `persistence/database.Dialect`.

- **Migrations**: `MigrationsFor(engine)` provides `4300001_permissions.sql` creating `roles`, `role_assignments`, and `permission_grants`.
- **Isolation**: Every role, assignment, and non-system grant is keyed by exact `(tenant_id, scope_kind, scope_id)`.
- **Safety**: Static roles cannot be renamed or deleted; roles with active assignments cannot be deleted (`policy.ErrRoleInUse`).
- **Standalone authorization reads**: `PrincipalRoleIDs` and `SnapshotRules` (the reads behind `policy.GrantAuthorizer`) may run before a UOW, as a transport entry policy does. On PostgreSQL they then open a short read-only transaction carrying the bound scope (`scope.Current`) as the transaction-local RLS settings, so `FORCE RLS` returns exactly the caller's tenant; without a binding nothing tenant-scoped is visible and the check fails closed. Writes (`SetGrant`, role management) still belong in a business UOW.
