---
title: Architecture Guardrails (archguard) & AI Anti-Patterns
description: Use the zero-dependency go/ast tool tools/archguard to automatically enforce layer boundaries, UOW discipline, SoftDelete SQL filters, and defined permission codes, plus review common anti-patterns and generated AGENTS.md.
---

:::tip[New in v0.2.0]
This page documents a feature introduced in **v0.2.0** (not available in `v0.1.0`) and hardened in **v0.3.0**.
:::

As teams scale and AI coding agents contribute heavily, documentation conventions alone cannot prevent architecture drift. panGOlin provides three layers of engineering guardrails:

1. **Automated static test guardrails (`tools/archguard`)**
2. **Actionable startup/runtime error messages** (pointing directly to cause and fix while keeping HTTP responses free of internal details)
3. **Project-level `AGENTS.md` scaffolded by default** (`pangolin new` automatically includes project-level AI agent instructions)

## 1. Add `tools/archguard` to Your Test Suite

`tools/archguard` uses only Go's standard `go/ast` with zero external dependencies. Drop it into your project's `archguard_test.go` so `go test ./...` enforces your boundaries automatically:

```go
package app_test

import (
	"testing"

	"github.com/pangolin-framework/pangolin/tools/archguard"
)

func TestArchitectureGuardrails(t *testing.T) {
	violations, err := archguard.Check(archguard.Config{
		RootDir:            ".",
		ModulePath:         "example.com/myshop",
		SoftDeleteTables:   []string{"books", "orders"},
		DefinedPermissions: []string{"books.read", "books.write"}, // v0.3.0: pass policyRegistry.Codes()
	})
	if err != nil {
		t.Fatalf("archguard failed: %v", err)
	}
	for _, v := range violations {
		t.Error(v.String())
	}
}
```

### Built-in Rules

| Rule Code | What It Checks | Explicit Escape Directive (Non-Empty Reason Required) |
|---|---|---|
| `LAYER_DOMAIN_PURITY` | Forbids `domain/` from importing `database/sql`, `net/http`, DB drivers, `persistence/`, or `transport/` | None (strictly pure) |
| `LAYER_APPLICATION_BOUNDARY` | Forbids `application/` from importing concrete DB drivers or `transport/http` | None |
| `LAYER_NO_EXAMPLES_IMPORT` | Forbids production packages from importing `examples/` | None |
| `UOW_NO_RAW_DB_OPEN` / `UOW_NO_BYPASS` | Forbids business packages from calling `sql.Open`, `pgxpool.New`, `.BeginTx()`, or `.Pool()` directly | `//archguard:allow-raw-sql reason=...` |
| `DATAFILTER_SOFT_DELETE_ESCAPE` | Scans raw SQL `SELECT`/`UPDATE` against `SoftDeleteTables` for missing `deleted_at` conditions in `WHERE`/`ON` (strips SQL comments and blocks `SELECT deleted_at` spoofing) | `//archguard:allow-soft-delete-escape reason=...` |
| `SEED_NO_DIALECT_SQL` | Forbids hardcoding dialect-specific SQL (`$1` + `ON CONFLICT`, `INSERT IGNORE`, `INSERT OR IGNORE`) inside seed files | `//archguard:allow-dialect-sql reason=...` |
| `PERMISSION_UNDEFINED` | (New in `v0.3.0`) When `Config.DefinedPermissions` is set (e.g., `policyRegistry.Codes()`), flags undeclared permission strings in `policy.Require` and `.Authorize` calls | `//archguard:allow-dynamic-permission reason=...` |

:::tip[New in v0.3.0]
`v0.3.0` closes `v0.2.0` audit bypasses (aliased imports, function values such as `open := sql.Open`, SQL comment injection, and `SELECT deleted_at` projection spoofing), requires non-empty `reason=...` on every escape directive, and adds `PERMISSION_UNDEFINED` static permission-code checking.
:::

## 2. Common Anti-Patterns Quick Reference

- **Bypassing UOW to touch the DB pool/transaction directly**: Use `UnitOfWorkManager.Within` + `database.Current(ctx)` instead.
- **Trusting `tenant_id` from a request DTO as the Owner**: Use `database.CurrentOwner(ctx)` or `database.ResolveOwner(ctx, hint)`.
- **Trying to disable Tenant/Scope isolation with `datafilter.Disable`**: Tenant/Scope is a security boundary and cannot be disabled; cross-tenant work must use an independently authorized top-level operation and `ScopeBinder`.
- **Passing `expectedVersion == 0` to optimistic locks**: Use `domain.Versioned` (1-based) and `EntityMeta[T].BuildOptimisticUpdate`.
- **Forgetting soft-delete filters in raw SQL**: Prefer `database.EntityMeta[T]` or `persistence/bob.ContextualSoftDeleteMod`.
