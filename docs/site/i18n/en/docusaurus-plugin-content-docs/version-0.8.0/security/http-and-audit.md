---
title: HTTP Entrypoints and Security Audit (Pipeline & Audit)
description: Standardize authentication, tenant scope, permissions, decoding, and transactions with transport/http.NewPipeline, and separate transactional audit records from standalone security rejection logs.
---

> **Where You Are in the Architecture**: `HTTP Request →` **`[ transport/http.NewPipeline (Auth → Tenant/Scope → Entry Policy → Decode → UOW → Commit → Serialize) ]`** `+` **`[ platform/audit ]`**
>
> **Recommended Prerequisite**: Complete [Authorization and Resource Policies](authorization.mdx) and have a UOW Manager ready.

## Why Use a Shared HTTP Pipeline?

If every HTTP handler manually implements "verify token → decode JSON → check permission → open transaction → write response," it is easy to introduce mistakes such as:
- "**Decoding a huge JSON body before checking authorization**" (allowing unauthenticated traffic to exhaust memory),
- "**Opening a transaction before checking permissions**," or
- "**Returning 201 before confirming database commit, or leaking raw SQL error strings to clients**."

`transport/http.NewPipeline(PipelineOptions)` locks in this standard execution order and enforces shared security guardrails across every API via explicit function dependencies.

---

## 1. Fixed Execution Pipeline of `PipelineOptions`

Constructing `PipelineOptions` requires `Timeout`, `MaxBodyBytes`, `Manager`, `Authenticate` (or `AuthenticateCredential` + `Credentials`), `ResolveTenant`, `ResolveScope`, `Entry`, `Decode`, and `Work` (missing any required field fails immediately at construction time). By default it runs a write `Command`; setting `ReadOnly: true` switches to a read-only `Query`. `ResourcePolicy` and `Rejected` are optional.

```text
1. Timeout & Trace  ──▶ Sets the deadline for the entire request
2. Authenticate     ──▶ Verifies Bearer JWT / Session Cookie (failure → 401 + SecurityLog)
3. ResolveTenant    ──▶ Matches candidate tenant against the current Authority (failure → 403 + SecurityLog)
4. ResolveScope     ──▶ Installs immutable ScopeBinding (failure → 403 + SecurityLog)
5. Entry Policy     ──▶ Checks action Permission (failure → 403 + SecurityLog — Body has NOT been decoded yet!)
6. Decode           ──▶ Decodes and validates DTO within MaxBodyBytes (failure → 400)
7. UOW + Work       ──▶ Opens transaction → runs optional ResourcePolicy → runs your Work Use Case
8. Commit & Respond ──▶ Serializes and writes 2xx only after Commit succeeds; errors map uniformly to Problem Details
```

### Streamlined Multi-Route Assembly: `NewEndpoints`, `ProblemError`, and `ServerParticipant`

When a single service exposes multiple HTTP routes, you do not need to repeat `PipelineOptions` assembly or perform `any` type assertions on every route. Construct `transport/http.NewEndpoints(EndpointConfig)` once at startup, then build `http.Handler` instances directly using generic constructors:

```go
endpoints, err := transport.NewEndpoints(transport.EndpointConfig{
	Timeout:                5 * time.Second,
	MaxBodyBytes:           1 << 20,
	Manager:                manager,
	AuthenticateCredential: validator.AuthenticateCredential,
	Credentials:            transport.BearerCredentials(),
	ResolveTenant:          resolveTenant,
	ResolveScope:           resolveScope,
	Authorize:              scopes.Authorize,
	Rejected:               onRejected,
})

createBook, err := transport.CommandEndpoint(endpoints, func(ctx context.Context, in transport.Input[domain.Book]) (domain.Book, error) {
	created, createErr := books.Create(ctx, in.Body, in.IdempotencyKey)
	if database.IsConflict(createErr) {
		return domain.Book{}, transport.NewProblemError(http.StatusConflict, "CONFLICT", createErr)
	}
	return created, createErr
}, transport.WithPermission("books.write"), transport.WithIdempotencyHeader("Idempotency-Key", true))

getBook, err := transport.QueryEndpoint(endpoints, func(ctx context.Context, in transport.QueryInput) (domain.Book, error) {
	book, getErr := books.Get(ctx, in.Request.PathValue("id"))
	if database.IsNotFound(getErr) {
		return domain.Book{}, transport.NewProblemError(http.StatusNotFound, "NOT_FOUND", getErr)
	}
	return book, getErr
}, transport.WithPermission("books.read"))
```

- **Strict JSON Decoding & Automatic Validation**: `CommandEndpoint` enables `DisallowUnknownFields`, rejects trailing tokens, and automatically invokes an optional `Validate() error` method on the request type (returning `422 VALIDATION_FAILED` on failure). `WithStatus` customizes the `2xx` status code (e.g., `201 Created`), and `WithResourcePolicy[Req]` / `WithResourceCheck` executes resource checks inside the transaction.
- **Standard Error Mapping**: Use `transport.NewProblemError(status, code, cause)` to integrate directly with `WriteError`, avoiding duplicate error structs in the application layer while keeping the underlying `cause` hidden from external clients.
- **Built-in Shutdown Coordination**: Pair `transport.NewServerParticipant(runtime.NewWorkGroup())` with `Attach(server)`, `Add(extra...)`, and `Wrap(mux)`, then hand it to `runtime.New(...)` for graceful shutdown and draining.

### Important Usage Boundaries
- **Single Non-Streaming Requests Only**: This pipeline is built for standard REST/JSON APIs. For **long-lived SSE or WebSocket connections**, use `StreamOperation` as described in [Unit of Work](../data/unit-of-work.md) to open a short transaction per interaction—never wrap an entire long-lived connection in one transaction.
- **Route/Header Candidate Conflict Protection**: Use `scope.Select` to reject requests whose route and header candidates conflict. If a resource DTO carries an owner field, always verify it against the trusted binding with `scope.MatchOwner`—never let a DTO overwrite the owner.
- **Defense in Depth for Sensitive Use Cases**: Even when the `Entry` policy already checks permission at the HTTP layer, high-sensitivity Application Use Cases should still enforce `policy.Require` or `application.AuthorizedCommand` internally so background jobs or other callers cannot bypass authorization.

---

## 2. Why Are Audit Records Split Into Two Channels?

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

## 3. Post-Commit Failures and Cross-Tenant Host Operations

- **Problem Details Error Masking**: All errors returned to external clients mask internal stack traces and SQL details.
- **Post-Commit Serialization or Disconnects**: If the database commit succeeded but writing the HTTP response failed, response metadata preserves the operation identifier and `Committed` outcome. If `UOW_COMMIT_UNKNOWN` occurs, clients must keep the original `Idempotency-Key` and query via [Result Reconciliation](../data/idempotency.md)—never retry with a new key.
- **Host-Level Cross-Tenant Control Plane**: In the rare case where a platform administrator needs cross-tenant access, **never** open an "empty Tenant" or "wildcard Scope" on normal business Repositories. Instead, use the dedicated, audited `policy.Host.Run` control plane, explicitly specifying the target Tenant, action, Host Policy, and required Audit.

## Next Steps

Your security and entrypoint defenses are now in place! Next, move into event-driven architecture: start with **[Using Integration Events](../events/integration-events.mdx)**, then learn **[Assembling Reliable Event Delivery](../events/reliable-delivery.md)**.


## SHA-256 Hash-Chain, Retention Archival & Query/Export API

:::tip[New in v0.4.0]
`v0.4.0` extends `platform/audit` with optional SHA-256 hash chaining (migration `4700004_audit_chain.sql`), tamper verification, verify-before-delete archival, deduplicated read self-auditing, and `platform/audit/http` endpoints.
:::

- **`audit.Manager`**: with `audit.WithHashChain(true)`, atomically links every audit record per tenant into a deterministic SHA-256 chain across PostgreSQL, MySQL 8.4, and SQLite (`_txlock=immediate`); `VerifyChain` detects any row tampering or sequence gap.
- **Verify-Before-Delete Archival (`ArchiveBefore`)**: exports records to `ArchiveSink`, reads them back to verify row-by-row SHA-256 integrity, and only then deletes archived rows and writes a chained boundary anchor in a single transaction.
- **Query, Export & Self-Auditing**: `Query`, `Export` (`jsonl`/`csv`), and `platform/audit/http` record audit reads with short-window deduplication.

---

## Structured ExtraProperties, Indexed Attributes, Cursor Pagination & Pluggable Hashers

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

## v0.7.0 Additions: Archival Dry-Run Preview & End-to-End Offline Archive Chain Verification

:::tip[New in v0.7.0]
`v0.7.0` extends `platform/audit.Manager` with zero database migrations for archival governance and offline compliance verification:
:::

- **Archival dry-run preview (`PreviewArchiveBefore`)**: Runs inside a read-only transaction (with PG RLS) and returns the exact contiguous prefix count that `ArchiveBefore` would export and delete for `cutoff` without mutating rows or touching `ArchiveSink`.
- **`ChainReport` archive anchor fields**: `VerifyChain` populates `ArchivedThroughSeq` and `ArchivedArchiveID` directly from `pangolin_audit_archives` so operators can inspect the archive anchor alongside the live chain range.
- **End-to-end archive + live chain verification (`VerifyArchiveChain`)**: Verifies JSONL bundles from `ArchiveSink`, DB receipt SHA-256 and sequence bounds, tenant isolation, continuous `seq` / `prev_hash` linkage from genesis across files, every `entry_hash` (including custom and legacy hashers), and seamless continuity into live `chain_links`; also works purely offline with `DB == nil` and explicit `archiveIDs`.
