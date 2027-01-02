# modules/mail

Layer 2 mail management and delivery module integrating:

- **Permissions** (`RegisterPermissions`): `mail.send`, `mail.settings.read`, `mail.settings.write`, `mail.logs.read`, `mail.test.send`.
- **Encrypted runtime settings** (`SettingDefinitions`): 12 `mail.*` keys (`mail.smtp.password` encrypted at rest with AES-256-GCM; all `DisallowUserLayer: true`).
- **Strict SMTP factory contract**: delivery uses `platform/mail.TransportFactory` (wired to `platform/mail/gomail`) or an explicit `StaticMailer` for tests; fails closed with `mail.ErrTransportUnavailable` when unconfigured (never falls back to legacy `net/smtp`).
- **Transactional background queue**: `Enqueue` persists a metadata-only `DeliveryRecord` and enqueues a `platform/jobs` job (`mail.send` v1) atomically inside the caller's writable UOW; `JobDefinition` executes SMTP network I/O outside any DB transaction.
- **Sub-packages**: [`database`](database/README.md) (`4990001_mail.sql`, PG/MySQL/SQLite) and [`http`](http/README.md) (`/mail/*`).

## Verification

```powershell
go test -count=1 -cover -race ./modules/mail/...
```
