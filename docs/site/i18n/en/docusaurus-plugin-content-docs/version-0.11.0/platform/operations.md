---
title: Capacity, Shutdown, and Recovery (Operations Guide)
sidebar_label: Capacity & Recovery
description: Understand database-level bounded queue backpressure (429), standard Broker outage recovery procedures, graceful shutdown sequencing, and a live incident troubleshooting quick-reference.
---

> **Where you are in the architecture**: `Production Resilience & Operations` **`[ Bounded Capacity Backpressure + Fault Recovery Drills + Graceful Shutdown Drain ]`**
>
> **Recommended prerequisites**: Complete [Assembling Reliable Event Delivery](../events/reliable-delivery.md), [Persistent Background Jobs](jobs.md), and [Observability and Health Checks](observability.mdx) first.

## Why Must Capacity Control Live at the Database Layer Instead of In-Memory Counters?

When a downstream Broker goes offline or consumers slow down, without hard-capped backpressure the Outbox and Jobs tables grow without bound—eventually filling PostgreSQL's disk and taking down normal queries alongside them. Counting only in Go process memory never stays synchronized across multiple replicas (such as 5 Pods).

panGOlin implements capacity quotas (`Capacity` / `MaxPending`) as **cross-process, database-enforced hard limits**:

- **Event queues**: Use `eventpg.NewBoundedStore(pool, retry, eventpg.Capacity{Outbox: 100000, Inbox: 100000})` and apply `CapacityMigrations`.
- **Background jobs**: Explicitly set `MaxPending` in `jobs.Policy`.
- **Full-capacity behavior (Fail-closed backpressure)**: Capacity counts all terminal records still within retention. Once full:
  - New event writes or job enqueues are rejected immediately, **the business transaction rolls back together**, and HTTP returns **`429 Too Many Requests`** (callers should preserve the original idempotency key and retry with backoff).
  - When Inbox cannot persist an incoming message, it **does not send an ACK to the Broker**, leaving the Broker to hold and redeliver it later (already-present duplicate messages still deduplicate and confirm; differing content with the same ID is still rejected).
- **Capacity planning rule**: Size capacity and disk from "peak throughput × Retention"; never buffer an unbounded pending list in memory, and never purge Inbox records early inside the deduplication guarantee window just to free space.

---

## 1. Standard Runbook for Broker Outage and Backlog Recovery

When NATS or an external service experiences an outage and recovers, restore safely in these 5 steps:

1. **Inspect queue levels first**: Check `pending`, `oldest`, `attempts`, `dead`, and DB pool saturation on your observability dashboard. As long as Outbox has not reached capacity, the API continues atomically writing new business operations and events to the database.
2. **Verify bounded backoff is active**: Outbox Workers retry with a short `SendTimeout` and exponential backoff; messages exceeding `MaxAttempts` transition safely to `dead` (without blocking newer messages).
3. **Repair infrastructure**: Restore Broker connectivity, credentials, Routes, FileStorage, and persistence settings; messages still in `pending` resume dispatch automatically.
4. **Review and manually replay `dead`**: After identifying and fixing the root cause (such as an incompatible Schema or changed target organization authorization), run `ReplayDead` / `Replay` through an admin entrypoint holding current permissions and same-transaction Audit, preserving the original `EventID`/`JobID` and full Owner.
   - **Jobs past Deadline**: Reconcile the outcome first and issue a new operation—never use manual replay to silently extend an expired Deadline.
5. **Reconcile independently**: Use an independent connection to verify `pending`/`processing` have drained and reconcile final business state; only run `Purge` on succeeded terminal records after Retention expires (archive `dead` records for audit first).

---

## 2. Graceful Shutdown and Forced Timeout Sequencing

```text
1. Withdraw /readyz (503) and stop accepting new HTTP requests
2. Stop all Outbox / Inbox / Jobs Workers from claiming new work
3. Drain: wait for in-flight HTTP requests and Handlers to finish naturally
4. If Drain times out ──▶ signal cancellation to Handlers ──▶ wait for Handlers to actually exit and finish bounded cleanup
5. Only after Handlers are confirmed exited, return unfinished leases using still-valid lease tokens (never return early and cause double execution!)
6. Call module Stop in reverse order, closing DB Pools and Broker connections last
```

- Handlers must honor the passed `ctx.Done()`; never use a finished HTTP Request context to launch background work.
- If a process crashes abruptly (OOM / power loss), held leases expire and another Worker takes over; because the external service may already have processed the request, the new worker must reuse the same `Job ID` / `Event` idempotency key.

---

## 3. Production Incident Troubleshooting Quick-Reference

| Live Symptom | Immediate Checks | Correct Remediation (and Strict Prohibitions) |
|---|---|---|
| **DB Pool exhaustion** | Check for long transactions, unclosed `Rows`, or excessive Worker `Concurrency` | Shorten transactions, fix `defer rows.Close()`, lower concurrency; **never spawn unbounded goroutines** |
| **Scope authorization failure** | Verify current service grants, membership state, and Scope Provider health | Repair the authorization source or grant; **never downgrade to tenant or reuse stale allow decisions** |
| **Inbox continuously entering `dead`** | Check event Schema version, decoding rules, and target Scope permissions | Fix the issue and run `ReplayDead` under the original owner; **never arbitrarily reset `processed` to re-run** |
| **Migration stuck** | Query PostgreSQL Advisory Lock holder and deployment logs | Investigate the stalled deployment session and preserve logs; **never force-run a second migration tool alongside it** |
| **Misassigned Tenant / Owner** | Immediately halt writes on the affected entrypoint | Remediate via audited admin/repair paths; **never disable RLS or silently rewrite data owners** |

> **RTO / RPO reminder**: Always rehearse Broker outages, capacity saturation recovery, and graceful shutdown in an isolated environment and record recovery curves. **RTO** starts when the incident begins and ends when service and reconciliation are fully restored; **RPO** must be measured from real database backup-restore deltas—never infer zero data loss from a single successful replay.

## Next Steps

- Before performing an upgrade or disaster recovery drill, read **[Backup, Restore, and Upgrade Checks](backup-restore.md)**.
- Looking up a specific error code? Check **[Troubleshooting](../reference/troubleshooting.md)** directly.
