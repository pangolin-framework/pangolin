---
title: Custom Scope Hierarchies and Scoped Robots
sidebar_label: Custom Scope Hierarchy
description: Mount multi-hop and diamond-DAG parallel isolation hierarchies using persistence/scopecatalog, security/scope/hierarchy, and CLI --preset scope with zero ALTER TABLE changes.
---

# Custom Scope Hierarchies and Scoped Robots

panGOlin Framework v0.11.0 introduces `persistence/scopecatalog`, `security/scope/hierarchy`, and the CLI `--preset scope` generator so applications can mount arbitrary multi-hop (up to 8 levels) and diamond-DAG parallel isolation hierarchies with **zero `ALTER TABLE` changes** on existing `ScopeAware` tables.

## Two Integration Modes

- **Mode A (Domain-Owned)**: Use `hierarchy.NewProvider` with your domain tables and a `LoadNode` callback. The provider signs full Kahn-linearized ancestry snapshots, checks parent lifecycle state, prefers active `database.Current(ctx)` executors to avoid SQLite deadlocks, enforces `Private`/`Internal`/`Public` visibility, and supports zero-glue Project Robot admission. Starting in **`v0.11.1`**, resolving outside an active UOW propagates the active read-only `*sql.Tx` snapshot (keyed by `(*sql.DB, tenantID)`) via `internal/readsnapshot` across ancestor `Parents` (including `modules/organization`) and `tenancy/database.Authority.Check`, preventing concurrent `AuthorityDB` pool exhaustion / `MaxOpen=1` deadlocks and keeping ancestor and tenant checks on one repeatable-read snapshot.
- **Mode B (Declarative)**: Use `hierarchy.NewDeclarativeStore` / `hierarchy.NewDeclarativeModule` backed by dialect-neutral `pangolin_scopes.*` tables (migration `4960003_declarative_scopes.sql`).
- **Mode C (External Authority)**: Use `security/scope/external` (zero DB transaction coupling, HMAC snapshots, and `RoleResolver` / `RoleTemplateStore`); see [Dynamic & External Authorization](dynamic-and-external-authorization.md).

## CLI Scaffolding

```bash
pangolin module add project --preset scope --kind harbor.project --parent org.organization
pangolin module add artifact --preset crud
pangolin check
```

## Compilable Wiring Example

```go
package main

import (
	"context"

	"github.com/pangolin-framework/pangolin/security/scope"
	"github.com/pangolin-framework/pangolin/security/scope/hierarchy"
)

func buildRegistry(idFn scope.IdentityReader, load hierarchy.LoadNodeFunc) (*scope.Registry, error) {
	prov, err := hierarchy.NewProvider(hierarchy.ProviderConfig{
		Kind: "harbor.project",
		Parents: []scope.ParentEdge{
			{ParentKind: "org.organization", Mode: scope.InheritPermissions, Optional: true},
			{ParentKind: "tenant", Mode: scope.GovernanceOnly},
		},
		Identity: idFn,
		LoadNode: load,
	})
	if err != nil {
		return nil, err
	}
	rb, err := scope.NewRegistryBuilder(idFn)
	if err != nil {
		return nil, err
	}
	if err := rb.RegisterKind(scope.KindRegistration{Kind: "tenant", Provider: scope.TenantScopeProvider{Identity: idFn}}); err != nil {
		return nil, err
	}
	if err := prov.RegisterWithBuilder(rb); err != nil {
		return nil, err
	}
	reg, err := rb.Build()
	if err != nil {
		return nil, err
	}
	prov.SetRegistry(reg)
	_ = context.Background()
	return reg, nil
}
```
