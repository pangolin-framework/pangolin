---
title: Architecture Guardrails (archguard) & AI Anti-Patterns
sidebar_label: ArchGuard & Anti-Patterns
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
		RootDir:                    ".",
		ModulePath:                 "example.com/myshop",
		SoftDeleteTables:           []string{"books", "orders"},
		DefinedPermissions:         []string{"books.read", "books.write"}, // v0.3.0: pass policyRegistry.Codes()
		EnforceModuleContracts:     true,                                   // v0.5.0
		EnforceClockDiscipline:     true,                                   // v0.7.1: block production clock bypasses
		EnforceTestClockDiscipline: true,                                   // v0.7.1: block wall-clock time.Sleep in tests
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
| `PAGING_CONTRACT_PURITY` | Restricts `application/paging` to Go stdlib only (no internal packages, third-party modules, `database/sql`, `database/sql/driver`, or `net/http`) | None |
| `PERSISTENCE_NO_APPLICATION_IMPORT` | Forbids `persistence/*` from importing `application` or `application/paging` | None |
| `LAYER_NO_EXAMPLES_IMPORT` | Forbids production packages from importing `examples/` | None |
| `UOW_NO_RAW_DB_OPEN` / `UOW_NO_BYPASS` | Forbids business packages from calling `sql.Open`, `pgxpool.New`, `pgx.Connect*`, `.Begin()`, `.BeginTx()`, `.Conn()`, `.Acquire()`, `.Pool()`, or raw `QueryRowContext` bypasses directly (expanded in `v0.8.0`) | `//archguard:allow-raw-sql reason=...` |
| `DATAFILTER_SOFT_DELETE_ESCAPE` | Scans raw SQL `SELECT`/`UPDATE` against `SoftDeleteTables` for missing `deleted_at` conditions in `WHERE`/`ON` (strips SQL comments, blocks `SELECT deleted_at` spoofing, and since `v0.8.0` flags `WHERE ... OR` tautologies and unfiltered `UNION` branches) | `//archguard:allow-soft-delete-escape reason=...` |
| `SEED_NO_DIALECT_SQL` | Forbids hardcoding dialect-specific SQL (`$1` + `ON CONFLICT`, `INSERT IGNORE`, `INSERT OR IGNORE`) inside seed files | `//archguard:allow-dialect-sql reason=...` |
| `PERMISSION_UNDEFINED` | (New in `v0.3.0`) When `Config.DefinedPermissions` is set (e.g., `policyRegistry.Codes()`), flags undeclared permission strings in `policy.Require` and `.Authorize` calls | `//archguard:allow-dynamic-permission reason=...` |
| `I18N_KEY_MISSING` | (New in `v0.4.0`) When `Config.DefinedI18nKeys` is set, statically flags missing localization keys | `//archguard:allow-dynamic-i18n reason=...` |
| `MODULE_BRIDGE_ISOLATION` | (New in `v0.5.0`) Keeps optional modules (`objecttags`, `objectversioning`) decoupled from sibling optional modules outside dedicated bridge packages | None |
| `MODULE_CONTRACT_MISSING` | (New in `v0.5.0`, `EnforceModuleContracts: true`) Flags any `modules/<name>/` directory containing Go code with no type implementing `ModuleMetadata() module.Metadata` | None |
| `MODULE_UNREGISTERED` | (New in `v0.5.0`, `EnforceModuleContracts: true`) Flags modules defining `ModuleMetadata()` that are never wired via `module.Of[...]` nor instantiated as a root module (`&m.Module{}` in `StartRoot` or a `ForRoot` `[]any`) outside their own package | `//archguard:allow-unregistered-module reason=...` (intentionally optional/conditional modules only) |
| `MODULE_PRIVATE_IMPORT` | (New in `v0.5.0`, `EnforceModuleContracts: true`) Forbids sibling modules from importing private subpackages (only `contracts` allowed) and forbids external packages from importing a module's `infrastructure/` or `database/` directly | None |
| `MODULE_PRIVATE_PORT_EXPORT` | (New in `v0.5.0`, `EnforceModuleContracts: true`) Forbids `Export(...)` of adapter types from `infrastructure/`, `database/`, or `internal/`, and of `*Repository` / `*DAO` persistence ports; public interfaces in `contracts/` (e.g. `contracts.ObjectStore`) stay exportable | None |
| `CLOCK_NO_DIRECT_WALL_CLOCK` | (New in `v0.7.1`, `EnforceClockDiscipline: true`) Forbids direct `time.Now`, `time.Since`, and `time.Until` in production code (including aliased imports and function-value indirection) | `//archguard:allow-wall-clock reason=...` |
| `CLOCK_NO_DIRECT_SLEEP_OR_TIMER` | (New in `v0.7.1`, `EnforceClockDiscipline: true`) Forbids direct `time.Sleep`, `time.After`, `time.AfterFunc`, `time.NewTimer`, `time.NewTicker`, and `time.Tick` in production code | `//archguard:allow-wall-clock reason=...` |
| `CLOCK_NO_INLINE_SYSTEM_CLOCK` | (New in `v0.7.1`, `EnforceClockDiscipline: true`) Forbids inline `clock.System()` or literal `nil` passed to `clock.Effective(nil)` / `clock.EffectiveTimer(nil)` / `clock.Func(nil)` inside business code (composition roots `cmd/` / `bootstrap/` and `kernel/clock` exempt) | `//archguard:allow-wall-clock reason=...` |
| `CLOCK_NO_SQL_WALL_CLOCK` | (New in `v0.7.1`, `EnforceClockDiscipline: true`) Scans Go SQL DML strings for database wall-clock calls (`NOW()`, `CURRENT_TIMESTAMP`, `DATETIME('now')`, `UNIXEPOCH()`), excluding DDL `DEFAULT` clauses | `//archguard:allow-sql-wall-clock reason=...` |
| `TEST_NO_WALL_CLOCK_WAIT` | (New in `v0.7.1`, `EnforceTestClockDiscipline: true`) Forbids unannotated `time.Sleep` / `time.After` in `*_test.go`, requiring `*clock.Fake` or channel synchronization | `//archguard:allow-test-wait reason=...` (genuine OS timeouts or live external broker waits only) |
| `AI_MODULE_ISOLATION` | (New in `v0.9.0`) Enforces unidirectional isolation across `modules/ai`, `modules/aitools`, `modules/aiagent`, `modules/aiworkspace`, `modules/mcp`, and `transport/http` so SDKs and core transports never couple backwards | None |
| `MAIL_MODULE_ISOLATION` | (New in `v0.12.0`) Forbids core layers from importing `modules/mail*`, restricts `github.com/wneessen/go-mail` to `platform/mail/gomail`, keeps `modules/mail` and `modules/mailtemplate` decoupled, and limits `transport/http` imports to `*/http` packages | None |

:::tip[New in v0.7.1]
Projects scaffolded with `pangolin new` now ship `archguard_test.go` with `EnforceModuleContracts: true`, `EnforceClockDiscipline: true`, and `EnforceTestClockDiscipline: true` enabled by default, plus clock-injection rules in `AGENTS.md` and `.github/copilot-instructions.md`. See [Clock & Deterministic Time](../fundamentals/clock.md).
:::

## 2. Common Anti-Patterns Quick Reference

- **Anti-Pattern #0 — Treating panGOlin as plain Go utility packages (splitting folders without implementing the Module Contract)**: Never drop new business domains into `internal/` or wire `NewRepo`/`NewService` manually in `main.go`. Always create `modules/<name>/module.go` (prefer `pangolin module add <name> --preset service`) implementing `ModuleMetadata()`, `DependsOn()`, and `Configure()`, register it in `modules/registry.go`, and never `Export` private repositories.
- **Bypassing UOW to touch the DB pool/transaction directly**: Use `UnitOfWorkManager.Within` + `database.Current(ctx)` instead.
- **Trusting `tenant_id` from a request DTO as the Owner**: Use `database.CurrentOwner(ctx)` or `database.ResolveOwner(ctx, hint)`.
- **Trying to disable Tenant/Scope isolation with `datafilter.Disable`**: Tenant/Scope is a security boundary and cannot be disabled; cross-tenant work must use an independently authorized top-level operation and `ScopeBinder`.
- **Passing `expectedVersion == 0` to optimistic locks**: Use `domain.Versioned` (1-based) and `EntityMeta[T].BuildOptimisticUpdate`.
- **Forgetting soft-delete filters in raw SQL**: Prefer `database.EntityMeta[T]` or `persistence/bob.ContextualSoftDeleteMod`.
- **Hardcoding `time.Now()`, `time.Sleep()`, or SQL `NOW()`**: Always inject `clock.Clock` / `clock.TimerClock` via constructors (see [Clock & Deterministic Time](../fundamentals/clock.md)), and test with `*clock.Fake` (prefer `clock.NewSentinelFake()`) plus `Advance(...)`.

:::tip[New in v0.9.0]
During development, you can run the non-blocking static middleware ordering analyzer via `pangolin middleware-check -dir .` (or `tools/archguard.CheckMiddlewareOrder`). It is separate from `archguard.Check` `Violation`s, exits `0` when only advisory warnings are reported, never rewrites source code, and does not run at startup or request time. Initial rules are `MW_ORDER_RATELIMIT_BEFORE_CLIENT` and `MW_ORDER_FEATURE_BEFORE_PROPAGATION`; packages that cannot be parsed or type-checked are listed under `Unanalyzed` rather than producing false positives. See [HTTP Middleware & DI Binding](../security/http-middleware.md) for the full ordering guide.
:::


---

## 3. AI Iron Cage Mode & External Gate (`EnforceAppArchitecture` & `pangolin check`)

`v0.10.0` adds application-level iron-cage rules enforced externally by **`pangolin check [--json]`** (integrated into `pangolin doctor` and `.githooks/pre-commit`):

- `APP_NO_SHADOW_PACKAGES`: Allows only `cmd/*`, `foundation`, `internal/app`, `internal/devidp`, `contracts`, and `modules/*`. The starter `books` domain now lives under `modules/books/`.
- `APP_ENTRYPOINT_INTEGRITY`: Forbids DB imports/calls in `cmd/` and requires `cmd/api/main.go` to invoke `app.Run` or `runtime.StartRoot`.
- `HTTP_NO_UNBOUNDED_MUX_OR_SERVE`: Forbids `http.ListenAndServe*`, `http.DefaultServeMux`, and `http.Handle*` outside host assembly.
- `GOMOD_NO_COMPETING_STACK`: Blocks competing ORMs, routers, and config libraries unless allowlisted in `pangolin.json`.
- `DIRECTIVE_BUDGET_LOCK`: Enforces zero unapproved `//archguard:allow-*` directives by default.
- `AUTHZ_NO_RBAC_BYPASS` & `AUTHZ_ENDPOINT_REQUIRES_POLICY`: Blocks `IsAdmin`/`HasRole` and role-string comparisons, requiring `WithPermission`, `WithPublicEntry`, or `WithEntry` on all `transport/*Endpoint` constructors (including `CommandEndpoint`, `QueryEndpoint`, `TypedQueryEndpoint`, HTML, SSE, and stream endpoints).
- `CheckArchguardTestIntegrity`: Emits `ARCHGUARD_TAMPERED` if `archguard_test.go` is deleted, build-constrained, skipped, or weakened.

:::tip[Non-Blocking Authorization Design Advisory (`CheckAuthzDesign`)]
`pangolin check` and `pangolin doctor` also run `archguard.CheckAuthzDesign`. Custom `ScopeProvider.Authorize` methods that do not delegate to `policy`, as well as `hierarchy.ProviderConfig.AuthorizeFunc` and `external.ProviderConfig.CustomAuthorizeEscapeHatch`, emit `[ADVISORY][AUTHZ_CUSTOM_SCOPE_AUTHORIZE_ADVISORY]` (listed under `"advisories"` in `--json`). **Exit code remains `0` by default** and never consumes `DIRECTIVE_BUDGET_LOCK`. Teams may opt into failing CI by setting `"strictAuthzDesign": true` under `archguard` in `pangolin.json`.
:::
