# modules/mailtemplate/database

Cross-database SQL persistence adapter (PostgreSQL `FORCE RLS`, MySQL `utf8mb4_bin`, SQLite) and migration `4990002_mailtemplate.sql` for `modules/mailtemplate.OverrideStore`. Automatically joins an active UOW executor via `persistence/database.Current(ctx)` and falls back to a scoped standalone transaction when invoked outside a UOW.
