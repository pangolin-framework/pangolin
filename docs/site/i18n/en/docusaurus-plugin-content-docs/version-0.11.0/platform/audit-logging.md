---
title: Audit Logging, Hash-Chain, and Archival (platform/audit)
sidebar_label: Audit & Archival
description: Separate transactional audit records from standalone security rejection logs, and configure SHA-256 hash chaining, verify-before-delete archival, indexed ExtraProperties, keyset cursors, and offline chain verification.
---

> **Where You Are in the Architecture**: `HTTP Pipeline / Application Use Case →` **`[ platform/audit ]`** `+` **`[ platform/audit/http ]`**
>
> **Related Topics**: For the HTTP request pipeline and `Rejected` hook, see [HTTP Request Pipeline and Endpoints](../security/http-and-audit.md). For entity extension definitions, see [Entity Extra Properties](../domain/extra-properties.md).

## 1. Why Are Audit Records Split Into Two Channels?

Many systems write "operation audits" and "login/permission denial logs" to the same transactional store—so whenever a `Rollback` happens, the attack log gets rolled back too! panGOlin explicitly separates the two channels:

| Record Type | API Used | Timing & Transaction Relationship | Typical Scenarios |
|---|---|---|---|
| **Required Business Audit (`Audit`)** | `platform/audit.Recorder.Record` | **Written inside the same writable UOW transaction as business writes/Outbox** (requires `audit.Migrations`). If writing the audit record fails, it **must return an error to roll back the entire transaction**, ensuring no sensitive action succeeds without an audit trail. | Creating/modifying critical resources, role/authorization changes, manual dead-letter replays |
| **Security Rejection Log (`Security Log`)** | `audit.NewSecurityLog(writer, authn.Identity)` (wired to Pipeline `Rejected`) | **Completely independent of business transactions**; rejection events are safely preserved even when no transaction was opened or a transaction rolled back. | Login failures (401), cross-tenant attempts (403), permission denials (403) |

### Audit Minimization and Redaction Principles

- `audit.Record` accepts only controlled structured fields: `Action`, `Resource`, `Result`, `Trace`, and a non-negative `Duration` (identifier fields are limited to 1–160 characters containing only alphanumerics and `_ . : -`).
- **Actor and full Owner are automatically populated from the trusted context**—never accept arbitrary request bodies, raw tokens, SQL statements, or unredacted internal error messages.
- When a request is rejected before a Scope is bound, Security Log records only the verified Actor and never logs forged/unauthorized owner hints sent by an attacker as authoritative ownership.

---

## 2. SHA-256 Hash-Chain, Retention Archival & Query/Export API

:::tip[New in v0.4.0]
`v0.4.0` extends `platform/audit` with optional SHA-256 hash chaining (migration `4700004_audit_chain.sql`), tamper verification, verify-before-delete archival, deduplicated read self-auditing, and `platform/audit/http` endpoints.
:::

- **`audit.Manager`**: with `audit.WithHashChain(true)`, atomically links every audit record per tenant into a deterministic SHA-256 chain across PostgreSQL, MySQL 8.4, and SQLite (`_txlock=immediate`); `VerifyChain` detects any row tampering or sequence gap.
- **Verify-Before-Delete Archival (`ArchiveBefore`)**: exports records to `ArchiveSink`, reads them back to verify row-by-row SHA-256 integrity, and only then deletes archived rows and writes a chained boundary anchor in a single transaction.
- **Query, Export & Self-Auditing**: `Query`, `Export` (`jsonl`/`csv`), and `platform/audit/http` record audit reads with short-window deduplication.

---

## 3. Structured ExtraProperties, Indexed Attributes, Cursor Pagination & Pluggable Hashers

:::tip[New in v0.6.0]
`v0.6.0` adds four orthogonal extension layers to `platform/audit` and `platform/audit/http` via additive migration **`4900002_audit_v060.sql`** (bundled in `audit.ChainMigrationsFor(engine)` across PostgreSQL, MySQL 8.4, and SQLite) without hardcoding domain-specific columns into core audit tables:
:::

1. **Core Layer (`Record.Extra` + `domain.ExtraProperties` + Sensitive-Key Guard)**:
   - `audit.Record` and `audit.StoredRecord` implement `domain.HasExtraProperties`, integrating directly with panGOlin's `domain.ExtraProperties` and `domain.ExtensionManager` (`audit.ExtensionEntityType = "audit.record"` via `audit.WithExtensionManager`).
   - Built-in **fail-closed sensitive-key guard** rejects keys/values shaped like `password`, `secret`, `token`, `authorization`, `cookie`, `private_key`, `api_key`, or `bearer ` prefixes (`audit.ErrSensitiveExtraKey`). Customize via `WithSensitiveKeys`, switch to redaction/dropping via `WithExtraRedactor`, and bound payload size via `WithMaxExtraBytes` (default 64 KiB) and nesting depth limits.
   - Register context-aware `WithEnricher` hooks (run before validation and hashing) and same-transaction `WithWriteHook` sidecar writers (any error rolls back the entire audit transaction).
2. **Indexing, Query & Export Layer (Cross-3-DB `record_attributes` + Keyset Cursors)**:
   - Declare queryable top-level extra keys with `audit.WithIndexedProperties("credential_id", "target_type", ...)`. Scalar values are indexed in the same transaction into the cross-DB B-Tree table `pangolin_audit_record_attributes` (and cleaned automatically during `ArchiveBefore` with zero orphan rows).
   - `QueryFilter` adds multi-action `Actions []string`, exact attribute filtering `Attributes map[string]string`, monotonic `seq` keyset `Cursor`, and `Order` (`audit.OrderDesc` / `audit.OrderAsc`), mutually exclusive with `Offset`.
   - Use `ExportWithCursor` for stable paginated exports and `WithCSVExtraColumns(...)` to append formula-sanitized extra columns to CSV output.
3. **Pluggable Hash-Chain Layer (`pangolin-audit-v3` & Legacy Chain Interop)**:
   - When `Record.Extra` is empty, `ComputeEntryHash` stays bit-for-bit identical to `v0.5.1` (`pangolin-audit-v2`); when non-empty, it upgrades to `pangolin-audit-v3` committing to canonical key-sorted JSON.
   - Deployments migrating pre-existing hash chains can plug in `WithEntryHasher`, `WithGenesisHash` (including `""`), and `WithLegacyVerifyHashers`.
4. **HTTP Customization Layer (`platform/audit/http`)**:
   - `audithttp.NewHandler(mgr, authz, ...)` supports `WithNextCursorHeader` (default `X-Audit-Next-Cursor`), `WithActionQueryParam` (e.g., `event_type`), `WithFilterParser` (mapping query parameters into `filter.Attributes`), and `WithRecordProjector` (custom JSON/JSONL response views).

```go title="v0.6.0: Configure Audit Manager with ExtraProperties, Indexed Attributes, Cursor & HTTP Options ✅"
package main

import (
	"context"
	"database/sql"
	"net/http"
	"strings"

	"github.com/pangolin-framework/pangolin/domain"
	dbport "github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/platform/audit"
	audithttp "github.com/pangolin-framework/pangolin/platform/audit/http"
	"github.com/pangolin-framework/pangolin/security/policy"
)

func setupExtendedAudit(db *sql.DB, dialect dbport.Dialect, authz policy.Authorizer) (*audit.Manager, http.Handler, error) {
	extMgr := domain.NewExtensionManager()
	extMgr.Define(audit.ExtensionEntityType, domain.PropertyDef{
		Name: "credential_id",
		Type: domain.PropString,
	})

	mgr, err := audit.NewManager(db, dialect,
		audit.WithHashChain(true),
		audit.WithExtensionManager(extMgr),
		audit.WithIndexedProperties("credential_id", "client_kind"),
		audit.WithEnricher(func(_ context.Context, r *audit.Record) error {
			if _, ok := r.Extra.Get("client_kind"); !ok {
				r.Extra.Set("client_kind", "cli")
			}
			return nil
		}),
		audit.WithCSVExtraColumns("credential_id", "client_kind"),
	)
	if err != nil {
		return nil, nil, err
	}

	handler, err := audithttp.NewHandler(mgr, authz,
		audithttp.WithNextCursorHeader("X-Audit-Next-Cursor"),
		audithttp.WithActionQueryParam("action", "event_type"),
		audithttp.WithFilterParser(func(r *http.Request, f *audit.QueryFilter) error {
			if cid := strings.TrimSpace(r.URL.Query().Get("credential_id")); cid != "" {
				if f.Attributes == nil {
					f.Attributes = map[string]string{}
				}
				f.Attributes["credential_id"] = cid
			}
			return nil
		}),
	)
	if err != nil {
		return nil, nil, err
	}
	return mgr, handler, nil
}
```

---

## 4. v0.7.0 Additions: Archival Dry-Run Preview & End-to-End Offline Archive Chain Verification

:::tip[New in v0.7.0]
`v0.7.0` extends `platform/audit.Manager` with zero database migrations for archival governance and offline compliance verification:
:::

- **Archival dry-run preview (`PreviewArchiveBefore`)**: Runs inside a read-only transaction (with PG RLS) and returns the exact contiguous prefix count that `ArchiveBefore` would export and delete for `cutoff` without mutating rows or touching `ArchiveSink`.
- **`ChainReport` archive anchor fields**: `VerifyChain` populates `ArchivedThroughSeq` and `ArchivedArchiveID` directly from `pangolin_audit_archives` so operators can inspect the archive anchor alongside the live chain range.
- **End-to-end archive + live chain verification (`VerifyArchiveChain`)**: Verifies JSONL bundles from `ArchiveSink`, DB receipt SHA-256 and sequence bounds, tenant isolation, continuous `seq` / `prev_hash` linkage from genesis across files, every `entry_hash` (including custom and legacy hashers), and seamless continuity into live `chain_links`; also works purely offline with `DB == nil` and explicit `archiveIDs`.
