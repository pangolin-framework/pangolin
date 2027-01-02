---
title: Two-Layer Mail & Mail Template Modules
sidebar_label: Mail & Templates
description: Build secure multi-tenant email delivery and localized templates using neutral platform/mail contracts, the isolated platform/mail/gomail sub-module, platform/mailtemplate, and Layer 2 modules.
---

# Two-Layer Mail & Mail Template Modules

:::tip[New in v0.12.0]
This page introduces the `v0.12.0` two-layer mail and mail template modules (ADR30, additive 3-DB migrations `4990001`–`4990002`) with **zero new root `go.mod` dependencies**.
:::

## 1. Two-Layer Architecture Overview

panGOlin splits outbound email and templating into two explicit layers so core services stay lightweight while full multi-tenant management remains opt-in:

| Layer | Package | Responsibility | Migration |
|---|---|---|---|
| **Layer 1 (Platform)** | `platform/mail` | Neutral `Message`, `Attachment`, `InlineAttachment`, `Priority`, `TransportOptions`, `TransportFactory`, `NullMailer`, `MemoryMailer` | None |
| **Layer 1 (Sub-module)** | `platform/mail/gomail` | Wraps `github.com/wneessen/go-mail` strictly behind neutral types with zero third-party type leakage | None |
| **Layer 1 (Platform)** | `platform/mailtemplate` | Native `Subject`, auto-escaped HTML (`html/template`), Text (`text/template`), reusable layouts (incl. `standard.layout`), `kernel/vfs` + `platform/i18n`, AST safety validation | None |
| **Layer 2 (Module)** | `modules/mail` (`database`, `http`) | 5 permissions, 12 encrypted/non-user `mail.*` settings, metadata-only `DeliveryRecord`, `platform/jobs` transactional queue, and `/mail/*` HTTP endpoints | `4990001_mail.sql` |
| **Layer 2 (Module)** | `modules/mailtemplate` (`database`, `http`) | 4 permissions, scoped DB overrides, `kernel/cache` epoch invalidation, CAS + trial-render validation, narrow `MailSender` interface, preview/test-send, and `/mail-templates/*` HTTP endpoints | `4990002_mailtemplate.sql` |

- **Backward Compatibility & Fail-Closed Delivery**: Legacy `v0.11.0` `platform/mail.SMTPMailer` (`net/smtp`) and `platform/mail.Renderer` remain compatible and are marked `Deprecated`. Layer 2 `modules/mail` **strictly** resolves SMTP mailers via `mail.TransportFactory` (or explicit `StaticMailer` for tests) and fails closed with `mail.ErrTransportUnavailable` rather than falling back to `net/smtp`.

---

## 2. Layer 1: Neutral Mail Contracts & `platform/mail/gomail`

`platform/mail` defines provider-neutral outbound email contracts:

- **`mail.Message`**: Carries `FromName`, `Attachments`, `InlineAttachments` (CID embeds), `Priority` (`PriorityLow` / `PriorityNormal` / `PriorityHigh`), and `IdempotencyKey`.
- **`mail.TransportOptions`**: Defaults unset `Security` to `SecuritySTARTTLS` (also supports `SecurityImplicitTLS` and `SecurityNone`), rejects plaintext SMTP auth without `AllowInsecureAuth: true`, redacts `Password` in `String()`/`LogValue()`, and rejects `\r`, `\n`, and `\x00` header injection.
- **`TransportFactory`, `NullMailer`, `MemoryMailer`**: Clean DI composition and deep-cloning test doubles.

### Installing the Isolated SMTP Sub-Module

```bash
go get github.com/pangolin-framework/pangolin/platform/mail/gomail
```

```go
package mailsetup

import (
	"time"

	"github.com/pangolin-framework/pangolin/platform/mail"
	"github.com/pangolin-framework/pangolin/platform/mail/gomail"
)

func newSMTPFactory() mail.TransportFactory {
	return gomail.NewFactory()
}

func localMailpitModule() *gomail.Module {
	return &gomail.Module{
		Options: &mail.TransportOptions{
			Host:     "127.0.0.1",
			Port:     1025,
			Security: mail.SecurityNone, // Local Mailpit dev relay only
			Auth:     mail.AuthNone,
			Timeout:  10 * time.Second,
		},
	}
}
```

---

## 3. Layer 1: Mail Template Engine (`platform/mailtemplate`)

`platform/mailtemplate` natively models email `Subject`, HTML, and plain-text parts:

- **Three-tier resolution**: `ContentProvider` overrides (such as Layer 2 DB rows) -> `kernel/vfs` files (with `platform/i18n` locale fallback and the `L(...)` helper) -> inline `Definition` defaults.
- **Built-in layout**: `NewRegistry` registers `StandardLayoutName` (`"standard.layout"`) automatically; opt out via `NewBuilder().WithoutStandardLayout()`.
- **Safety bounds**: HTML always renders through auto-escaped `html/template`; AST inspection rejects `define`, `block`, and `template` directives (`ErrUnsafeTemplate`); defaults cap source/output/subject sizes (`DefaultMaxTemplateBytes` = 256 KiB, `DefaultMaxRenderBytes` = 1 MiB, `DefaultMaxSubjectBytes` = 998 bytes) with optional `StrictMissingKey`. Convert outputs to neutral `mail.Message` via `RenderedMail.ToMessage`.

```go
package example

import (
	"context"

	"github.com/pangolin-framework/pangolin/platform/mail"
	"github.com/pangolin-framework/pangolin/platform/mailtemplate"
)

func renderWelcome(ctx context.Context, to, name string) (mail.Message, error) {
	reg, err := mailtemplate.NewRegistry(mailtemplate.Definition{
		Name:           "welcome",
		DisplayName:    "Welcome",
		Layout:         mailtemplate.StandardLayoutName,
		DefaultLocale:  "en",
		DefaultSubject: "Welcome aboard, {{.Name}}",
		DefaultHTML:    "<p>Hello, {{.Name}}.</p>",
		DefaultText:    "Hello, {{.Name}}.",
		SampleData:     map[string]any{"Name": "Alice"},
	})
	if err != nil {
		return mail.Message{}, err
	}
	engine, err := mailtemplate.NewEngine(mailtemplate.EngineConfig{
		Registry:      reg,
		DefaultLocale: "en",
	})
	if err != nil {
		return mail.Message{}, err
	}
	rendered, err := engine.Render(ctx, mailtemplate.RenderRequest{
		Name:   "welcome",
		Locale: "en",
		Data:   map[string]any{"Name": name},
	})
	if err != nil {
		return mail.Message{}, err
	}
	return rendered.ToMessage(mail.Message{
		From: "noreply@example.com",
		To:   []string{to},
	}), nil
}
```

---

## 4. Layer 2: Mail Management & Transactional Queue (`modules/mail`)

`modules/mail` (migration `4990001_mail.sql` for PostgreSQL `FORCE RLS`, MySQL `utf8mb4_bin`, and SQLite) persists metadata-only `DeliveryRecord` rows and never stores email bodies or attachments in the delivery log table.

### Permissions (`RegisterPermissions`)

| Permission | Description |
|---|---|
| `mail.send` | Send or enqueue outbound transactional emails |
| `mail.settings.read` | Inspect redacted SMTP and default sender settings |
| `mail.settings.write` | Update SMTP and default sender settings (parent: `mail.settings.read`) |
| `mail.logs.read` | List and inspect delivery metadata records |
| `mail.test.send` | Send a diagnostic test email (parent: `mail.send`) |

### 12 Runtime Settings (`SettingDefinitions()`)

All 12 keys enforce `DisallowUserLayer: true` so regular users cannot alter tenant or scope SMTP policies:

- Transport & auth: `mail.smtp.host`, `mail.smtp.port`, `mail.smtp.security`, `mail.smtp.auth_type`, `mail.smtp.username`, `mail.smtp.password` (encrypted at rest via `security/keyring` AES-256-GCM and redacted from `SettingsView`), `mail.smtp.allow_insecure_auth`, `mail.smtp.timeout_seconds`.
- Defaults & limits: `mail.default_from_address`, `mail.default_from_name`, `mail.default_reply_to`, `mail.max_attachment_bytes`.

### Transactional Queue & HTTP Management

- **`Enqueue` & `JobDefinition()`**: Atomically inserts `DeliveryRecord` and a `platform/jobs` task (`mail.send` v1) inside the caller's writable UOW, deduplicating by `(tenant_id, scope_kind, scope_id, idempotency_key)`. SMTP network I/O runs **strictly outside** DB transactions.
- **`modules/mail/http` (default `/mail/*`)**: `GET /mail/settings`, `PUT /mail/settings`, `POST /mail/test`, `GET /mail/deliveries`, and `GET /mail/deliveries/{id}`, guarded by admin security headers, bounded JSON bodies, and `DisallowUnknownFields`.

---

## 5. Layer 2: Scoped Template Overrides & Preview (`modules/mailtemplate`)

`modules/mailtemplate` (migration `4990002_mailtemplate.sql`) layers governance on top of `platform/mailtemplate` and stays decoupled from `modules/mail` via a narrow `MailSender` interface.

- **Permissions (`RegisterPermissions`)**: `mailtemplate.read`, `mailtemplate.write`, `mailtemplate.preview`, `mailtemplate.test.send`.
- **Cache invalidation**: Uses `kernel/cache` epoch keys with `uow.CacheReadStamped` and `uow.CacheInvalidateAfterCommit` so committed edits and deletes immediately evict stale entries.
- **Fail-closed writes**: `UpsertOverride` requires a writable UOW, runs AST directive validation, performs a bounded trial render against `SampleData`, and enforces optimistic CAS (`ExpectedVersion`).
- **`modules/mailtemplate/http` (default `/mail-templates/*`)**:
  - Read: `GET /mail-templates`, `GET /mail-templates/layouts`, `GET /mail-templates/{name}`
  - Overrides: `PUT`/`DELETE /mail-templates/{name}/overrides/{locale}`, `PUT`/`DELETE /mail-templates/layouts/{name}/overrides/{locale}`
  - Preview & test send: `POST /mail-templates/{name}/preview`, `POST /mail-templates/{name}/test-send`

```go
package example

import (
	mmail "github.com/pangolin-framework/pangolin/modules/mail"
	mmt "github.com/pangolin-framework/pangolin/modules/mailtemplate"
	"github.com/pangolin-framework/pangolin/platform/mail"
	"github.com/pangolin-framework/pangolin/platform/settings"
	"github.com/pangolin-framework/pangolin/security/policy"
)

func registerMailModules(pb *policy.DefinitionBuilder, factory mail.TransportFactory) ([]settings.Definition, *mmail.Module, *mmt.Module, error) {
	if err := mmail.RegisterPermissions(pb); err != nil {
		return nil, nil, nil, err
	}
	if err := mmt.RegisterPermissions(pb); err != nil {
		return nil, nil, nil, err
	}
	return mmail.SettingDefinitions(),
		&mmail.Module{Config: mmail.Config{TransportFactory: factory}},
		&mmt.Module{},
		nil
}
```

---

## 6. Architecture Guardrail & Local Mailpit Verification

- **`MAIL_MODULE_ISOLATION`**: `tools/archguard` enforces that core layers never import `modules/mail*`, only `platform/mail/gomail` imports `github.com/wneessen/go-mail`, `modules/mail` and `modules/mailtemplate` stay decoupled, and only `*/http` packages import `transport/http`.
- **Real SMTP E2E**: Default tests run against an in-process loopback SMTP server. When running a local Mailpit instance (for example `127.0.0.1:1025`), opt in explicitly:

```powershell
$env:PANGOLIN_MAILPIT_TEST="1"
$env:PANGOLIN_MAILPIT_SMTP="127.0.0.1:1025"
$env:PANGOLIN_MAILPIT_API="http://127.0.0.1:8025"
go -C platform/mail/gomail test -count=1 -v -run TestMailpitRealSMTPDelivery
```

## Next Steps

- In-app inbox & notification preferences: **[Notification Center & Stdlib Mail](notifications-and-mail.md)**
- Encrypted runtime SMTP settings: **[Dynamic Settings](../platform/settings.mdx)**
- Background queue & retries: **[Jobs & Cron Scheduling](../platform/jobs.md)**
- Static isolation rules: **[ArchGuard & Anti-Patterns](../reference/archguard-and-anti-patterns.md)**
