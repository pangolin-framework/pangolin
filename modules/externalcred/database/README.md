# modules/externalcred/database

Driver-neutral SQL persistence store and migrations (`4980002_externalcred.sql`)
for PostgreSQL (`FORCE RLS` + deployment/`pangolin_host` policies, compatible
with `rls_mode=app_only`), MySQL 8.4 (`utf8mb4_bin`), and SQLite.
