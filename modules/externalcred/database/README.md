# modules/externalcred/database

Driver-neutral SQL persistence store and migrations (`4980002_externalcred.sql`)
for PostgreSQL (`FORCE RLS` + deployment/`pangolin_host` policies, compatible
with `rls_mode=app_only`), MySQL 8.4 (`utf8mb4_bin`), and SQLite.

A bound scope must match the requested tenant on reads and writes. Only `uow.ErrRequired` permits standalone access. A closed unit or failed executor lookup propagates its error without a retry. Run `TestSQLiteExternalCredStoreAndUOW` and the three-engine `ExternalAuthzPortability` integration cases against disposable databases.

Apply `4980003_oauth_generations.sql` after `4980002`. The generation rows for a deleted connection or revoked principal must survive deletion, including when no token existed. The final OAuth write locks the principal and checks the current connection in a short standalone transaction. Account revocation increments its generation inside the calling transaction, so rollback preserves the pending flow. Use the same database for all replicas and retire old writers during rollout.
