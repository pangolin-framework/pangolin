---
title: Sequences & Odometer Serial Numbers
sidebar_label: Serial Numbers
description: Three-database atomic sequence counters, code-defined static formatters, and tenant-configurable mixed-radix odometer dispensers with OverflowTiers and zero-downtime capacity expansion.
---

:::tip[New in v0.5.0 · Updated in v0.5.1]
`v0.5.0` adds `platform/sequence` (migration `4800002_sequence.sql`), `modules/serialnumber`, and `modules/serialnumber/http` with zero new third-party dependencies across PostgreSQL, MySQL 8.4, and SQLite. `v0.5.1` adds patch migration `4800009_sequence_v051.sql` (PostgreSQL Host-scope RLS & case-sensitive MySQL collation) and hardens within-tier custom disk injectivity proofs, backtracking `Start` parsing, length-prefixed `CounterKey` hashing, 96-bit `StructureHash`, cross-DB `int64` overflow guards, deadlock-free MySQL single-statement upserts, `PermissionManageGlobal`, and pagination overflow bounds.
:::

## Layer 1: Atomic 3-DB Counters & Static Codes (`platform/sequence`)

`platform/sequence` delivers monotonic counters bound to the caller's UOW transaction:

- **Three-Database Atomicity & Overflow Guard**: PostgreSQL and SQLite execute single-statement `INSERT ... ON CONFLICT DO UPDATE ... WHERE value <= ? RETURNING` (SQLite also enforces `typeof(value) = 'integer'` to prevent float promotion); MySQL 8.4 executes single-statement `INSERT ... ON DUPLICATE KEY UPDATE value = IF(value <= ?, LAST_INSERT_ID(value + ?), ...)` followed by connection-scoped `SELECT CAST(LAST_INSERT_ID() AS SIGNED)` on the same UOW transaction connection, preventing InnoDB 1213 deadlocks. Rollbacks reclaim allocated numbers and `int64` exhaustion returns `sequence.ErrOverflow` uniformly.
- **Single & Batch Allocation**: Provides `Next`, `NextBatch` (tenant-scoped), and `NextBatchHost` (host-level batch).
- **Code-Defined Formatter (`CodeGenerator`)**: Register rules via `Define` with templates such as `M-{yyyy}-{seq:4}`; reset periods derive automatically from the finest date token (`{yyyy}`/`{MM}`/`{dd}`), tenant timezones resolve via `platform/i18n.Manager.ResolveTenantTimezone`, and overflow policies enforce `OverflowWiden` or `OverflowReject`.

```go
package example

import (
	"context"

	"github.com/pangolin-framework/pangolin/platform/sequence"
)

func nextMemberCode(ctx context.Context, store *sequence.Store) (string, error) {
	gen, err := sequence.NewCodeGenerator(store)
	if err != nil {
		return "", err
	}
	if err := gen.Define(
		"member-code",
		"M-{yyyy}-{seq:4}",
		sequence.WithOverflow(sequence.OverflowReject),
	); err != nil {
		return "", err
	}
	return gen.Next(ctx, "member-code")
}
```

## Layer 2: Tenant-Configurable Odometer Dispenser (`modules/serialnumber`)

`modules/serialnumber` lets tenants compose document numbering templates stored as flattened `platform/settings` entries (whole-tree Host/Tenant replacement with zero extra tables):

- **Structured Segments (`Segment`)**: Supports `literal`, `date`, `field` (`CodeSet` enums and `ContextValue` inputs), and `disk` (`digit`, `alpha`, or `custom` symbol wheels) with order-independent, case-insensitive camelCase JSON unmarshaling.
- **Mixed-Radix Odometer Engine**: Multiple symbol wheels (even separated by dividers) map bijectively to a single `int64` counter, validated at compile time for within-tier injectivity (preventing variable-width custom symbol concatenation duplicates), exact dynamic-programming `Start` offset parsing, and the D7 date-hierarchy guard.
- **Multi-Tier `OverflowTiers` with Static Disjointness Proof**: Seamlessly advances to overflow tiers (same-width or different-width) once the primary wheel space fills. Compilation proves pairwise disjointness across tiers, while 24-hex-char (96-bit) `StructureHash` + `TierEpoch` and length-prefixed `CounterKey` hashing let operators append overflow tiers live without resetting counters (mutating or shrinking existing `OverflowTiers` bumps `TierEpoch` into a fresh sequence space; perform such edits at period boundaries and enforce a DB `UNIQUE` constraint on the business table).
- **Uniqueness Scope & `v0.5.0` Upgrades**: Injectivity holds strictly within each `(tenant, dispenser, period, counter-key)` space; if human-readable strings must be globally unique across distinct `ContextValue.Key` values, enforce a 1-to-1 `Key <-> Text` mapping and a business-table `UNIQUE` constraint. Databases upgraded directly from `v0.5.0` should run `serialnumber.DetectLegacyV050Counters` and `serialnumber.MigrateV050CountersStrict` (added in `v0.8.0` with `V050MigrationOptions{DryRun: true, Strict: true}` and PostgreSQL `BYPASSRLS` preflight checks; `MigrateV050Counters` remains available) during a paused-writer maintenance window to carry legacy 8-hex high-water marks forward.
- **Capacity Warnings & HTTP API**: Emits `CapacityWarningEvent` local events when utilization crosses thresholds, and exposes `/serial-numbers/catalog`, `/serial-numbers/sources/{source}/values`, `/serial-numbers/validate`, and `/serial-numbers/dispensers[/{name}]` via `modules/serialnumber/http`.

```go
package example

import (
	"context"

	"github.com/pangolin-framework/pangolin/modules/serialnumber"
	snhttp "github.com/pangolin-framework/pangolin/modules/serialnumber/http"
	"github.com/pangolin-framework/pangolin/security/policy"
)

func dispenseOrderNumber(ctx context.Context, svc *serialnumber.Service, inputs map[string]string) (string, error) {
	return svc.Next(ctx, "sales-order", inputs)
}

func mountSerialNumberRoutes(svc *serialnumber.Service, auth policy.Authorizer) (*snhttp.Handler, error) {
	return snhttp.NewHandler(svc, auth)
}
```
