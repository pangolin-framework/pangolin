# platform/blob/database

Cross-database persistent `blob.MetadataStore` across PostgreSQL (with `FORCE RLS`), MySQL 8.4, and SQLite (`4700003_blob.sql`). Automatically joins the active UOW transaction on `Commit` and `MarkDeleting`.
