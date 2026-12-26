# modules/objectmetadata

`modules/objectmetadata` attaches non-owner external metadata (`namespace + key -> string(<=500)`) to polymorphic `string` object IDs (`VARCHAR(128)`) without foreign keys or touching target aggregate versions/events.

- Migration `4960004_objectmetadata.sql` across PostgreSQL (`FORCE RLS` + `pangolin_worker`), MySQL 8.4 (`utf8mb4_bin`, with `ascii_bin` for the validated ASCII namespace to fit both indexes within the 3072-byte InnoDB limit), and SQLite.
- Declarative `Registry` with `DottedName` checks, `AppliesTo`, `AllowUndeclaredKeys`, type normalization (`string`/`int`/`bool`/`rfc3339`/`enum`), `MaxKeysPerObject`, and `MaxBatchSize`.
- Dialect-neutral single-SQL `ExistsSubquery`, N+1-free `BatchLookup`, mandatory-namespace `ListByNamespace`, `GetUsage` (flags undeclared leftover keys), and `PurgeOrphans`.
- No generic public HTTP controller is exposed.
