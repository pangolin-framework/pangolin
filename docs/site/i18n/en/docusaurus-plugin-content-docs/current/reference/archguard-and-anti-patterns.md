---
title: Architecture Guardrails (archguard) & AI Anti-Patterns
description: Enforce layer boundaries, UOW discipline, and SoftDelete SQL checks automatically with tools/archguard and generated project AGENTS.md.
---

:::tip[New in v0.2.0]
This page documents a feature introduced in **v0.2.0** (not available in `v0.1.0`).
:::

`v0.2.0` ships three engineering guardrails designed for growing teams and AI coding agents:

1. **`tools/archguard`**: Pure `go/ast` test guardrail checking `LAYER_DOMAIN_PURITY`, `LAYER_APPLICATION_BOUNDARY`, `LAYER_NO_EXAMPLES_IMPORT`, `UOW_NO_RAW_DB_OPEN`, `UOW_NO_BYPASS`, `DATAFILTER_SOFT_DELETE_ESCAPE`, `SEED_NO_DIALECT_SQL`, and (`v0.3.0`) `PERMISSION_UNDEFINED` via `Config.DefinedPermissions` with actionable remediation hints.
2. **Actionable Startup/Runtime Errors**: Clear cause-and-fix messages while keeping HTTP responses free of internal details.
3. **Built-in `AGENTS.md`**: `pangolin new` automatically scaffolds a project-level `AGENTS.md` documenting UOW, owner binding, optimistic locks, and `archguard` rules.

:::tip[New in v0.3.0]
`v0.3.0` hardens `tools/archguard` against `v0.2.0` bypass vectors (aliased imports, function values like `open := sql.Open`, SQL comment injection, and `SELECT deleted_at` projection spoofing), enforces non-empty `reason=...` on every escape directive, and adds `PERMISSION_UNDEFINED` checking (`Config.DefinedPermissions`, escape `//archguard:allow-dynamic-permission reason=...`).
:::
