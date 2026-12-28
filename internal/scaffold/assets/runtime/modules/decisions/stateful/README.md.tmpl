# modules/decisions/stateful

Cross-time stateful condition engine built on `modules/decisions`, `platform/lock`, `persistence/uow`, `events/local`, and `events/outbox`.

Supports all 8 rule types: state-based, event-based, duration (`for`), absence (`absentFor`), sliding/fixed window count, group correlation (`groupBy` + `minSubjects`), clear hysteresis (`clear` / `clearFor`), and composites. Uses two-stage partition-locked recomputation (`subj -> grp` lock order, `SELECT COUNT(*)` from DB — zero `+=1/-1` drift) and preserves state on `Undetermined` or out-of-order `EventTime` inputs. Provides pure in-memory `Simulate(...)`.

When a determined observation moves an active subject, the engine recomputes affected groups in sorted key order. An undetermined observation leaves group membership unchanged.

Ingest and ScanDue acquire the subject lease inside the write scope. Local event handlers in that root unit of work reuse the lease after renewal, whether the caller or the engine opened the transaction. A lost lease marks the transaction for rollback. The root releases its leases on disposal. Run `go test ./modules/decisions/stateful`.
