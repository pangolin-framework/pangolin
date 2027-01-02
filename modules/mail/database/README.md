# modules/mail/database

Cross-database SQL persistence adapter (PostgreSQL `FORCE RLS`, MySQL `utf8mb4_bin`, SQLite) and migration `4990001_mail.sql` for `modules/mail.DeliveryStore`. Automatically joins an active UOW executor via `persistence/database.Current(ctx)` and falls back to a scoped standalone transaction when invoked outside a UOW.
