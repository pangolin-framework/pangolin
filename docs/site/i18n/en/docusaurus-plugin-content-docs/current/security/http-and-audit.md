---
title: HTTP Request Pipeline and Endpoints (transport/http)
sidebar_label: Pipeline & Endpoints
description: Standardize authentication, tenant scope, permissions, decoding, transactions, and error masking with transport/http.NewPipeline and NewEndpoints.
---

> **Split into focused pages**: Security auditing, SHA-256 hash chaining, retention archival, and `platform/audit/http` now live in [Audit Logging, Hash-Chain, and Archival (`platform/audit`)](../platform/audit-logging.md).
>
> **Where You Are in the Architecture**: `HTTP Request →` **`[ transport/http.NewPipeline (Auth → Tenant/Scope → Entry Policy → Decode → UOW → Commit → Serialize) ]`**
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

Constructing `PipelineOptions` requires `Timeout`, `MaxBodyBytes`, `Manager`, `Authenticate` (or `AuthenticateCredential` + `Credentials`), `ResolveTenant`, `ResolveScope`, `Entry`, `Decode`, and `Work` (missing any required field fails immediately at construction time). By default it runs a write `Command`; setting `ReadOnly: true` switches to a read-only `Query`. `ResourcePolicy` and `Rejected` (which can wire into the [standalone Security Log](../platform/audit-logging.md)) are optional.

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

## 2. Post-Commit Failures and Cross-Tenant Host Operations

- **Problem Details Error Masking**: All errors returned to external clients mask internal stack traces and SQL details.
- **Post-Commit Serialization or Disconnects**: If the database commit succeeded but writing the HTTP response failed, response metadata preserves the operation identifier and `Committed` outcome. If `UOW_COMMIT_UNKNOWN` occurs, clients must keep the original `Idempotency-Key` and query via [Result Reconciliation](../data/idempotency.md)—never retry with a new key.
- **Host-Level Cross-Tenant Control Plane**: In the rare case where a platform administrator needs cross-tenant access, **never** open an "empty Tenant" or "wildcard Scope" on normal business Repositories. Instead, use the dedicated, audited `policy.Host.Run` control plane, explicitly specifying the target Tenant, action, Host Policy, and required Audit.

## Next Steps

Your HTTP request pipeline is now in place! To configure audit logging and tamper-evident archival, read **[Audit Logging, Hash-Chain, and Archival](../platform/audit-logging.md)**. Next, move into event-driven architecture: start with **[Using Integration Events](../events/integration-events.mdx)**, then learn **[Assembling Reliable Event Delivery](../events/reliable-delivery.md)**.
