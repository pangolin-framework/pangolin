# platform/sequence

Dialect-neutral atomic SQL sequence counter (`Store`, migration `4800002_sequence.sql` across PostgreSQL with `FORCE RLS`, MySQL 8.4, and SQLite) with `Next`/`NextBatch` inside UOW transactions, plus static template `CodeGenerator` (`M-{yyyy}-{seq:4}`) with tenant timezone period derivation and `OverflowWiden`/`OverflowReject`.
