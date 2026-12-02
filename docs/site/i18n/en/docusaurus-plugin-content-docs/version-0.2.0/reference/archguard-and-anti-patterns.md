---
title: Architecture Guardrails (archguard) & AI Anti-Patterns
description: Enforce layer boundaries, UOW discipline, and SoftDelete SQL checks automatically with tools/archguard and generated project AGENTS.md.
---

:::tip[New in v0.2.0]
This page documents a feature introduced in **v0.2.0** (not available in `v0.1.0`).
:::

`v0.2.0` ships three engineering guardrails designed for growing teams and AI coding agents:

1. **`tools/archguard`**: Pure `go/ast` test guardrail checking `LAYER_DOMAIN_PURITY`, `LAYER_APPLICATION_BOUNDARY`, `LAYER_NO_EXAMPLES_IMPORT`, `UOW_NO_RAW_DB_OPEN`, `UOW_NO_BYPASS`, `DATAFILTER_SOFT_DELETE_ESCAPE`, and `SEED_NO_DIALECT_SQL` with actionable remediation hints.
2. **Actionable Startup/Runtime Errors**: Clear cause-and-fix messages while keeping HTTP responses free of internal details.
3. **Built-in `AGENTS.md`**: `pangolin new` automatically scaffolds a project-level `AGENTS.md` documenting UOW, owner binding, optimistic locks, and `archguard` rules.
