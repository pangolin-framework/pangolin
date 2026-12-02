# security/keyring/database

Driver-neutral persistent `keyring.Store` backed by PostgreSQL, MySQL, or SQLite.

- Provides `MigrationsFor(engine)` (`4200001_keyring.sql`) across PostgreSQL, MySQL, and SQLite.
- Enforces at most one active key per purpose across all three engines via a unique `active_purpose` column constraint so concurrent auto-initialization (`PutIfNoActive`) converges deterministically without race corruption.
- Supports optional master key-encryption-key (`Wrapper keyring.EnvelopeEncryptor`) wrapping at rest, as well as zero-config single-binary / SQLite self-hosted startup when `Wrapper` is nil.
