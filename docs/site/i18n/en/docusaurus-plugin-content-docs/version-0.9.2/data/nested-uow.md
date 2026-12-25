---
title: Undo an optional step with Nested
sidebar_label: Nested UOW
description: Handle a rejected coupon, a rollback-only order, and an unknown commit outcome.
---

:::tip[New in v0.9.0]

An expired coupon can be discarded while the order goes through. If the order fails, even a valid coupon must remain unused. `Nested` enforces both rules in one database transaction.

:::

## Choose what commits together

| Requirement | Propagation | Outer rollback after inner success |
|---|---|---|
| The order requires a stock reservation | `Required` | The reservation is undone |
| An expired coupon allows checkout at full price | `Nested` | The redemption is undone |
| Record an attempt independently | `RequiresNew` | A committed record survives |

## Continue only for a known rejection

Set up a manager as described in [Unit of work](unit-of-work.md). Put this code in the application layer and pass an authorized, scope-bound `ctx`. Each function must call its repository with the context it receives. If a writable command already exists, the outer `Within` joins it and the entry point owns the final outcome.

```go
package example

import (
    "context"
    "errors"

    "github.com/pangolin-framework/pangolin/persistence/uow"
)

var ErrCouponExpired = errors.New("coupon expired")

type Step func(context.Context) error

func Checkout(ctx context.Context, m uow.UnitOfWorkManager,
    reserve, redeem, save Step) error {
    return m.Within(ctx, uow.Options{Mode: uow.ReadWrite}, func(order context.Context) error {
        if err := reserve(order); err != nil {
            return err
        }
        err := m.Within(order, uow.Options{Propagation: uow.Nested}, redeem)
        if stop := uow.RollbackStatus(order); stop != nil {
            return errors.Join(stop, err)
        }
        if err != nil {
            var undone *uow.NestedRollbackError
            if !errors.As(err, &undone) || !errors.Is(undone.Cause, ErrCouponExpired) {
                return err
            }
        }
        return save(order)
    })
}
```

When `redeem` returns `ErrCouponExpired`, `save` runs only after a confirmed rollback to the savepoint. If `redeem` succeeds and `save` fails, the reservation and coupon both roll back. SQL rollback leaves changes to Go objects in memory. Calculate the total from confirmed state or use an [immutable snapshot](value-objects.md).

## Tell the caller when rollback is mandatory


- `scope.SetRollbackOnly(cause)` marks the nearest Nested scope, or the root if none exists. Ordinary business errors from `Required` follow the same rule. If `uow.RollbackStatus(ctx)` matches `ErrNestedRollbackOnly`, this branch cannot succeed. Check the parent with its own context after returning.
- To cancel the whole order, check the return value of `uow.ForceRootRollback(ctx, cause)`. A nil result means the request was accepted. Completion returns `ErrBusy` and a closed scope returns `ErrClosed`. Once `errors.Is(err, uow.ErrRollbackOnly)` holds for the root, all new entries through that context are blocked.
- For HTTP `transactionCode` equal to `UOW_ROLLBACK_ONLY`, stop submitting and tell the customer the order cannot commit. If `outcome` or any entry in `relatedTransactions` is `unknown`, show “Awaiting confirmation” and reconcile each `operationId` with its [original idempotency key](idempotency.md). An unknown independent outcome can produce HTTP 503 even when the parent has rolled back.

## When events and callbacks run

A successful branch merges its local events and Outbox entries into the parent in order. A discarded branch delivers no events. Its `OnFailed` and `OnDisposed` observers still run in that order after the root finishes. Track the registering branch by `ScopeID` and the root by `OperationID`. `SaveChanges` only flushes to the current transaction. A handler may use synchronous `Required` calls. Finish work and close rows before returning.

## Limits and troubleshooting

- `Nested` uses the writable parent's connection. A missing parent returns `ErrRequired`. An adapter without savepoints returns `ErrNestedUnsupported`. Avoid concurrent use of parent and child views, DDL and manual transaction control.
- `uow.DefaultOptions` defaults to `MaxNestedDepth` 8 and `MaxNestedCount` 128 per root, including rolled-back branches. Exceeding a limit returns `ErrDepthExceeded` without entering that callback. Returning the error from the root callback still rolls back the transaction.
