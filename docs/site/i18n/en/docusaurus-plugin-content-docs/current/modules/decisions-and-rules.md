---
title: Decisions Core, CEL / DMN Rules & Stateful Engine
sidebar_label: Decisions & Rules
description: Guide to panGOlin v0.12.0 engine-neutral decisions (modules/decisions), pure-stdlib statically typed CEL / DMN / DAG rules, AI & workflow bridges, and stateful temporal conditions.
---

# Decisions Core, CEL / DMN Rules & Stateful Engine

:::tip[New in v0.12.0]
This page introduces the `v0.12.0` engine-neutral decisions core, pure-stdlib CEL / DMN / DAG rules, AI & workflow bridges, and stateful temporal conditions (migrations `4970001`–`4970003`).
:::

panGOlin `v0.12.0` delivers a 100% pure Go stdlib, zero-CGO decision stack portable across PostgreSQL, MySQL 8.4, and SQLite:

- `github.com/pangolin-framework/pangolin/modules/decisions` (`4970001_decisions.sql`)
- `github.com/pangolin-framework/pangolin/modules/decisions/cel` (`4970002_decisions_cel.sql`)
- `github.com/pangolin-framework/pangolin/modules/decisions/ai`
- `github.com/pangolin-framework/pangolin/modules/decisions/stateful` (`4970003_decisions_stateful.sql`)
- `github.com/pangolin-framework/pangolin/modules/workflow/cel`

## 1. Engine-Neutral Decision Core (`modules/decisions`)

- Declare typed named decisions via `Define[In, Out]` with strict `DottedName` validation (`<= 150` chars) and automatic JSON Schema binding.
- **Tri-state semantics**: `Result[T]` distinguishes `Determined` from `Undetermined` with 9 standard `UndeterminedCode`s. Missing data, timeouts, or confidence below `MinConfidence` **never silently degrade to `false`**.
- **Tenant precedence chain**: `ModelResolver` → tenant published version → host template (`__host__`) → compiled fallback.
- **Redacted, deadlock-free logging**: Sensitive fields are masked as `"***"` and `[]byte` values become `{sha256, length}` digests, redacting inputs and outputs by declared type (embedded fields apply redaction tags before expansion). Inside writable UOWs, `uow.OnRootDisposed` defers the detached short log write until root commit or rollback releases DB locks—preserving logs on outer rollbacks without deadlocking SQLite.

## 2. Statically Typed CEL, DMN Tables & Parallel Graphs (`modules/decisions/cel`)

- **Pure stdlib**: Pratt parser, static type checker, cost budget (`CostLimits`), and linear-time RE2 `matches`.
- **DMN decision tables**: Supports unary tests, `Unique` / `Any` / `First` / `RuleOrder` / `Collect` hit policies, and static overlap/gap analysis at compile time (numeric tables account for open endpoints and integer domains when analyzing `not(...)`; missing numeric fields do not match negated numeric rules, while wildcards still match).
- **Parallel DAG graphs**: Evaluates independent nodes concurrently via Kahn topological levels with triple-layer cycle guards.
- **Immutable versioning & mandatory test gate**: Both `Publish` and `Rollback` run all stored test cases and block release on any mismatch.
- **Strict 3-DB SQL transpilation**: `CompilePredicateSQL` and `CompileTablePredicateSQL` enforce column allowlists, SQL 3-valued `NULL` equivalence, and `LIKE ... ESCAPE`, rejecting non-equivalent rules with `ErrNotSQLTranspilable`. CEL prefix, suffix, and substring predicates are case-sensitive across all three engines.

## 3. AI, Policy & Workflow Bridges

- **`modules/decisions/ai`**: Follows `AI_MODULE_ISOLATION`, rejects floating model aliases, batches `binary`/`choice`/`score` sub-questions in one structured request, and provides an SSRF-guarded `HTTPProvider`.
- **`modules/decisions/policy`**: One-way bridge to `policy.BatchRuleEvaluator` (`RestrictOnly: true`, `Undetermined` fails closed); see **[Dynamic & External Authorization](../security/dynamic-and-external-authorization.md)**.
- **`modules/workflow/cel`**: Bridges validated CEL conditions into `modules/workflow` dynamic `"branch"` nodes without coupling workflow core to decisions.

## 4. Stateful Temporal Conditions (`modules/decisions/stateful`)

- Supports all 8 rule classes: state-based, event-based, `for` duration, `absentFor` heartbeat, `window` + `minOccurrences`, `groupBy` + `minSubjects`, `clearFor` hysteresis, and composite rules.
- Preserves state on `Undetermined` results and guards out-of-order `EventTime` inputs with `WatermarkLag`.
- **Two-stage partition-locked recomputation**: Subject lock updates row state, then emits `SubjectActiveChanged` via `events/local` (`Engine.LocalHandler()` / `HandleLocalEvent`) so Stage 2 executes `SELECT COUNT(*)` under the group lock—eliminating `+1 / -1` counter drift (moving an active subject recomputes both groups). Repeated operations in a root unit of work renew the same partition lease (including local handlers inside engine-opened transactions), and losing the lease forces rollback.
- Includes side-effect-free in-memory `Simulate` for pre-publish timeline previews.

## Next Steps

- Pair with conditional dynamic workflow branches: **[Approvals, Maker-Checker & Dynamic Workflows](approvals-and-dynamic-workflow.md)**.
- Wire dynamic rules into authorization via `modules/decisions/policy`: **[Dynamic & External Authorization](../security/dynamic-and-external-authorization.md)**.
