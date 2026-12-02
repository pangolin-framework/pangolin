# `persistence/seed`

Ordered, idempotent data seeding across modules and multi-tenant scopes.

- Contributors are ordered deterministically by Module DAG topological order (`kernel/module.Plan`), then `Order`, then `Name`.
- Each target detaches from any outer UOW (`uow.Detach`), binds a trusted `security/scope.ScopeRef` through `ScopeBinder`, and optionally runs each contributor in an independent ReadWrite UOW.
- Supports `DryRun` planning and integrates with `pangolin seed`.
