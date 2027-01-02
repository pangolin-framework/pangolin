# modules/mailtemplate

Layer 2 mail template management module integrating:

- **Permissions** (`RegisterPermissions`): `mailtemplate.read`, `mailtemplate.write`, `mailtemplate.preview`, `mailtemplate.test.send`.
- **Scoped overrides & cache invalidation**: wraps `platform/mailtemplate.Engine` with a `kernel/cache` epoch-stamped `ContentProvider` (`uow.CacheReadStamped` + `uow.CacheInvalidateAfterCommit`).
- **Fail-closed validation**: `UpsertOverride` enforces `uow.Check(ctx, true)`, `ValidateTemplateSource`/`ValidateLayoutSource`, bounded trial rendering against `SampleData`, and optimistic CAS (`ExpectedVersion`).
- **Decoupled test sends**: `SendTest` uses a narrow `MailSender` interface (zero direct dependency on `modules/mail`).
- **Sub-packages**: [`database`](database/README.md) (`4990002_mailtemplate.sql`, PG/MySQL/SQLite) and [`http`](http/README.md) (`/mail-templates/*`).

## Verification

```powershell
go test -count=1 -cover -race ./modules/mailtemplate/...
```
