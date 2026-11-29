# `persistence/datafilter`

Context-scoped business data filters built on `kernel/ambient` immutable Copy-on-Write frames.

- `SoftDelete` (`"soft_delete"`) and custom business filters default to enabled and can be scoped with `Disable`/`Enable` or `WithDisabled`/`WithEnabled`.
- Tenant and resource Scope isolation (`tenant`, `scope`, `owner`, `rls`) are security boundaries enforced by `database.CurrentOwner` and PostgreSQL `FORCE RLS` and cannot be disabled via `datafilter`.
