---
title: Sequences & Odometer Serial Numbers
description: Three-database atomic sequence counters, code-defined static formatters, and tenant-configurable mixed-radix odometer dispensers with OverflowTiers and zero-downtime capacity expansion.
---

:::tip[New in v0.5.0]
`v0.5.0` adds `platform/sequence` (migration `4800002_sequence.sql`), `modules/serialnumber`, and `modules/serialnumber/http` with zero new third-party dependencies across PostgreSQL, MySQL 8.4, and SQLite.
:::

## Layer 1: Atomic 3-DB Counters & Static Codes (`platform/sequence`)

`platform/sequence` delivers monotonic counters bound to the caller's UOW transaction:

- **Three-Database Atomicity**: PostgreSQL and SQLite execute single-statement `INSERT ... ON CONFLICT DO UPDATE ... RETURNING`; MySQL 8.4 runs row-locked transactional `INSERT IGNORE` + `UPDATE` + `SELECT`. Rollbacks automatically reclaim unallocated numbers.
- **Single & Batch Allocation**: Provides `Next`, `NextBatch` (tenant-scoped), and `NextBatchHost` (host-level batch).
- **Code-Defined Formatter (`CodeGenerator`)**: Templates such as `M-{yyyy}-{seq:4}` automatically derive the reset period from the finest date token (`{yyyy}`/`{MM}`/`{dd}`), resolve tenant timezones via `platform/i18n.Manager.ResolveTenantTimezone`, and enforce `OverflowWiden` or `OverflowReject`.

```go
package example

import (
	"context"

	"github.com/pangolin-framework/pangolin/platform/sequence"
)

func nextMemberCode(ctx context.Context, store *sequence.Store) (string, error) {
	gen, err := sequence.NewCodeGenerator(store, sequence.CodeSpec{
		Key:      "member.code",
		Template: "M-{yyyy}-{seq:4}",
		Overflow: sequence.OverflowReject,
	})
	if err != nil {
		return "", err
	}
	return gen.Next(ctx)
}
```

## Layer 2: Tenant-Configurable Odometer Dispenser (`modules/serialnumber`)

`modules/serialnumber` lets tenants compose document numbering templates stored as flattened `platform/settings` entries (whole-tree Host/Tenant replacement with zero extra tables):

- **Structured Segments (`Segment`)**: Supports `const`, `date`, `source` (`CodeSet` enums and `ContextValue` inputs), and `wheel` (numeric, alphabetic, or custom symbol wheels) with order-independent, case-insensitive camelCase JSON unmarshaling.
- **Mixed-Radix Odometer Engine**: Multiple symbol wheels (even separated by dividers) map bijectively to a single `int64` counter, paired with the D7 date-hierarchy guard.
- **Multi-Tier `OverflowTiers` with Static Disjointness Proof**: Seamlessly advances to overflow tiers (same-width or different-width) once the primary wheel space fills. Construction runs an `O(m * |Σ|)` proof guaranteeing pairwise disjoint output sets across tiers. `StructureHash` + `TierEpoch` let operators append overflow tiers live without resetting counters.
- **Capacity Warnings & HTTP API**: Emits `CapacityWarningEvent` local events when utilization crosses thresholds, and exposes `/serial-numbers/catalog`, `/serial-numbers/sources/{source}/values`, `/serial-numbers/validate`, and `/serial-numbers/dispensers[/{name}]` via `modules/serialnumber/http`.

```go
package example

import (
	"context"

	"github.com/pangolin-framework/pangolin/modules/serialnumber"
	snhttp "github.com/pangolin-framework/pangolin/modules/serialnumber/http"
)

func dispenseOrderNumber(ctx context.Context, svc *serialnumber.Service, values map[string]string) (string, error) {
	res, err := svc.Dispense(ctx, "sales.order", values)
	if err != nil {
		return "", err
	}
	return res.Code, nil
}

func mountSerialNumberRoutes(svc *serialnumber.Service) *snhttp.Handler {
	return snhttp.NewHandler(svc)
}
```
