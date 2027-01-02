# platform/mail

Provider-neutral transactional email port (`Mailer`), message model (`Message`, `Attachment`, `InlineAttachment`, `Priority`), SMTP transport contract (`TransportOptions`, `SecurityMode`, `AuthType`, `TransportFactory`), strict CRLF/NUL header-injection defense, attachment/inline CID size caps, `MemoryMailer`, and `NullMailer`.

- **SMTP implementation**: Production SMTP delivery is isolated in the independent Go sub-module [`platform/mail/gomail`](gomail/README.md) (wrapping `github.com/wneessen/go-mail` with zero third-party type leakage and keeping root `go.mod` free of extra dependencies).
- **Deprecated v0.11 symbols**: `SMTPConfig`, `SMTPMailer`, `NewSMTPMailer` (use `platform/mail/gomail`), and `Renderer` (use `platform/mailtemplate`) remain for backward compatibility only.
- **Security**: `TransportOptions.Validate()` defaults unset `Security` to `SecuritySTARTTLS`, refuses plaintext authentication unless `AllowInsecureAuth: true`, and rejects CRLF/NUL characters; `String()` and `LogValue()` always redact `Password`.

## Verification

```powershell
go test -count=1 -cover ./platform/mail
```
