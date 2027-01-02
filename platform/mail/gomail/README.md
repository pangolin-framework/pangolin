# platform/mail/gomail

Independent publishable Go sub-module implementing `platform/mail.Mailer` and `platform/mail.TransportFactory` on top of [`github.com/wneessen/go-mail`](https://github.com/wneessen/go-mail) (MIT) — keeping the core panGOlin `go.mod` free of extra dependencies and leaking zero third-party types across the package boundary.

## Usage

```go
factory := gomail.NewFactory()
mailer, err := factory.NewMailer(mail.TransportOptions{
    Host:     "127.0.0.1",
    Port:     1025,
    Security: mail.SecurityNone, // Local Mailpit dev relay (no TLS, no auth)
    Auth:     mail.AuthNone,
})
```

For production SMTP (STARTTLS 587 or implicit TLS 465), leave `Security` unset (defaults to `mail.SecuritySTARTTLS`) or set `mail.SecurityImplicitTLS`. Plaintext SMTP authentication (`SecurityNone` + `Auth != AuthNone`) is rejected unless `AllowInsecureAuth: true`.

## Root DI

Register `&gomail.Module{}` to export `platform/mail.TransportFactory` (and set `Options` to also export a singleton `platform/mail.Mailer`).

## Verification

```powershell
go -C platform/mail/gomail test -count=1 -cover -race ./...
# Real Runestone Mailpit test (localhost:1025 + https://mailpit.local.developers-homelab.net):
$env:PANGOLIN_MAILPIT_TEST="1"; go -C platform/mail/gomail test -count=1 -v -run TestMailpit
```
