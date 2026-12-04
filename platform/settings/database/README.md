# `platform/settings/database`

Driver-neutral persistent `settings.DetailedProvider` and `settings.DeleteProvider` supporting PostgreSQL, MySQL, and SQLite via `persistence/database.Dialect`.

- **Migrations**: `MigrationsFor(engine)` provides `4300002_settings.sql` creating `meta` (atomic global monotonic version) and `entries`.
- **Encryption**: Pair with `settings.WithEncryptor(keyring.NewAESGCMEncryptor(mgr, true), "")` so `Definition.Encrypted` values are sealed with AES-256-GCM bound to `(layer, key)` before persistence.
