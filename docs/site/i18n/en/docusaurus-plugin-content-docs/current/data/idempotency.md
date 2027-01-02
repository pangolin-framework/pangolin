---
title: Command Idempotency & Reconciliation
sidebar_label: Idempotency
description: Use database unique constraints and same-transaction result persistence so critical writes like payments and order creation can be safely retried and reliably reconciled on UOW_COMMIT_UNKNOWN.
---

> **Where You Are in the Architecture**: `HTTP Entry (with Idempotency-Key) → Permission Check →` **`[ UOW Write TX: Reserve Idempotency Key + Business Writes + Save Protected Result ]`** `→ Same-TX Commit`
>
> **Prerequisites**: Requires a PostgreSQL UOW, trusted Scope, current action authorization check, and `persistence/idempotency.Migrations` deployed.

## Why Command Idempotency?

Picture a real production incident: a customer clicks "Confirm Payment / Place Order", your backend **successfully commits** in PostgreSQL, and at the exact moment of returning HTTP 200 to the frontend, the network drops (or the Load Balancer times out).

The client only sees "connection timed out". If it automatically retries the same request:
- **Without idempotency**: The backend creates another identical order and charges the customer twice!
- **Relying only on "Check-then-Act"**: When two retry requests arrive concurrently, both check and see "not processed yet", and both still double-charge!

panGOlin's `persistence/idempotency` solves this completely using **database unique constraints + same-transaction result persistence**:

```text
Receive Command (operation, key, body)
  │
  ▼
[1. Reserve key inside TX via DB unique constraint] (key includes Tenant + Scope + Principal + operation + key)
  ├─ Brand-new key ──▶ Execute business work(workCtx) ──▶ Commit protected JSON result together with business/Outbox writes in same TX
  ├─ Same key AND identical body fingerprint:
  │     ├─ Succeeded ──▶ Re-verify current permissions ──▶ Replay original success result directly (replayed = true) without re-running business logic!
  │     └─ Concurrent in progress ──▶ Wait for previous holder to Commit or Rollback
  └─ Same key BUT different body content ──▶ Reject with IDEMPOTENCY_CONFLICT (prevents reusing an old key with new parameters)
```

---

## 1. Wiring `idempotency.Store` & Complete Service Example

### Required Store Configuration
When calling `idempotency.New(cfg, authorize)`, you must configure:
- `MaxKeyBytes`, `MaxBodyBytes`: Cap key and request body sizes to prevent storage abuse.
- `RetryWindow`, `Retention`: Retry window and retention duration (**`Retention` must not be shorter than `RetryWindow`**).
- `Protect` / `Unprotect`: Result protection functions—wire your deployment's encryptor if responses contain sensitive data; even for non-sensitive results, an explicit encoding strategy is required.
- `authorize`: Re-checks current operation permissions on every execution and result query (prevents using stale cache to bypass revocation).

### Complete Example: `orders/service.go`

The complete file below can be dropped directly into your project's `orders/service.go` and compiled. It pairs `application.CommandResult` with `CreateResult` so the result is returned upstream **only after the transaction is confirmed committed**:

```go
package orders

import (
	"context"

	"github.com/pangolin-framework/pangolin/application"
	"github.com/pangolin-framework/pangolin/persistence/idempotency"
	"github.com/pangolin-framework/pangolin/persistence/uow"
)

// CreateResult wraps the idempotent execution return value so callers know whether the result was newly created or safely replayed.
type CreateResult struct {
	Payload  []byte // Canonical JSON response payload safe to replay
	Replayed bool   // true indicates this key already succeeded previously and the original result was replayed without re-running business logic
}

// Service represents the order application service, explicitly injecting UOW Manager and idempotency Store via constructor.
type Service struct {
	manager uow.UnitOfWorkManager
	keys    *idempotency.Store
}

func New(manager uow.UnitOfWorkManager, keys *idempotency.Store) *Service {
	return &Service{manager: manager, keys: keys}
}

// Create protects order creation inside a single atomic transaction:
// 1. application.CommandResult opens a writable transaction (ReadWrite + Transactional).
// 2. keys.Execute reserves the key via DB unique constraint before running business logic;
//    business work uses only the passed transaction context and returns a replayable JSON payload.
// 3. If work fails, the entire transaction rolls back, leaving no stuck pending key behind.
func (s *Service) Create(
	ctx context.Context,
	key string,
	body []byte,
	work func(context.Context) ([]byte, error),
) (CreateResult, error) {
	return application.CommandResult(ctx, s.manager, func(workCtx context.Context) (CreateResult, error) {
		payload, replayed, err := s.keys.Execute(workCtx, "orders.create", key, body, work)
		if err != nil {
			return CreateResult{}, err
		}
		return CreateResult{Payload: payload, Replayed: replayed}, nil
	})
}
```

> Before calling `Service.Create`, the entry point must still complete authentication and Tenant/Scope binding as described in [HTTP Request Pipeline & Endpoints](../security/http-and-audit.md).

---

## 2. Idempotency Key Scoping & Fingerprinting Rules

1. **Composite unique key spans the full identity boundary**: The database unique key includes **`(TenantID, ScopeKind, ScopeID, PrincipalKind, PrincipalID, operation, key)`**. Different tenants, Scopes, or users who happen to pick the same string key are completely isolated and never see each other's responses.
2. **Request `body` must be valid JSON**:
   - Object field order does not affect the fingerprint, but numbers preserve their literal format (for example, `10` differs from `10.0`). Canonicalize your DTOs before entering `Execute` the first time.
   - Sending the same key a second time with different content returns `IDEMPOTENCY_CONFLICT` immediately.
3. **Failure automatically marks Rollback-only**: Whenever any step of `Execute` fails, the root transaction is marked rollback-only—even if outer code catches the error, a stray pending key can never be committed to the database.

---

## 3. How to Reconcile When Receiving `UOW_COMMIT_UNKNOWN`

When a write returns `uow.ErrCommitUnknown`, the transaction may have succeeded or failed. Keep the **original `key`**, open a new authorized **read-only UOW**, and call `Store.Query(ctx, operation, key)` to reconcile:

| Returned State (`State`) | Meaning | How Your Application Should Handle It ✅ |
|---|---|---|
| `succeeded` | The original transaction actually committed | `Payload` is the decrypted/decoded original success result; return it safely to the client and **do not re-run**. |
| `in_progress` | The original transaction is still running or finishing | Perform bounded retries with short backoff using the same `key`. |
| `unknown` | No record found in the database | **Important**: No record found still does NOT 100% prove the operation never persisted (e.g., replication lag or network partition); continue business reconciliation rather than assuming it never happened. |
| `expired` | Past the `Retention` period | The system no longer guarantees deduplication with this key; stop automatic retries and handle via manual or business rules. |

> **Runnable sample (`v0.12.0-dev`)**: Run `go run ./commit-unknown` from `examples/basics` for a Docker-free SQLite walkthrough of `uow.ErrCommitUnknown`, `transport/http.WriteError` HTTP `503` Problem Details, and `idempotency.Store.Query` reconciliation (`succeeded` and `unknown`).

---

## 4. Security & External Side-Effect Reminders

- **Replays must re-verify current permissions**: Both `Execute` replays and `Query` lookups invoke `authorize` again. If a user's permissions are revoked by an administrator after a successful submission, committed data is not deleted, but the user cannot extract the result again using the old idempotency key.
- **External payments/emails still need external idempotency keys**: This mechanism protects your own business database and Outbox. When calling third-party payment or email APIs, use the two-phase pattern of "write Outbox in the same transaction + background Worker sending with a stable external idempotency key". See [Assembling Reliable Event Delivery](../events/reliable-delivery.md).

## Next Steps

Proceed to **[Deploying Database Migrations](migrations.md)** to learn how to safely apply all schemas—including `idempotency.Migrations`—using Goose and global deployment locks.
