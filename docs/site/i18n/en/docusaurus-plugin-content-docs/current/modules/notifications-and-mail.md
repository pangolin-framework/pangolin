---
title: Notification Center & Stdlib Mail
sidebar_label: Notifications & Mail
description: Send CRLF-safe transactional emails with platform/mail and manage in-app inboxes and mandatory preferences with modules/notification.
---

# Notification Center & Stdlib Mail

:::tip[New in v0.12.0]
`v0.12.0` adds the two-layer mail and mail template modules (`platform/mail/gomail`, `platform/mailtemplate`, `modules/mail`, and `modules/mailtemplate`, ADR30). Legacy `v0.11.0` `platform/mail.SMTPMailer` and `platform/mail.Renderer` remain backward-compatible and marked `Deprecated`; for new applications, see **[Two-Layer Mail & Mail Template Modules](./mail-and-mailtemplate.md)**.
:::

v0.11.0 introduces the zero-dependency `platform/mail` package and the portable `modules/notification` module (migration `4960007`).

## 1. Pure-Stdlib Mail Transport (`platform/mail`)

- Supports implicit TLS (465), STARTTLS (587), and plain relay, rejecting `\r`, `\n`, and `\x00` header injection plus oversized attachments (`DefaultMaxAttachmentBytes` = 10 MiB) in `mail.Validate`.
- Includes `MemoryMailer` for tests and multipart (text + HTML) template rendering with `kernel/vfs` and `platform/i18n`.

```go
package example

import (
	"github.com/pangolin-framework/pangolin/platform/mail"
)

func validateOutbound(from, to, subject, body string) error {
	return mail.Validate(mail.Message{
		From:     from,
		To:       []string{to},
		Subject:  subject,
		TextBody: body,
	}, mail.DefaultMaxAttachmentBytes)
}
```

## 2. Inbox & Multi-Channel Dispatch (`modules/notification`)

- Manages per-recipient in-app inboxes (`ListInbox`, `UnreadCount`, `MarkRead`, `MarkAllRead`) and per-category, per-channel preferences (`ChannelInApp`, `ChannelEmail`, `ChannelWebhookIM`).
- Categories with `Mandatory: true` cannot be disabled by users.
- Dispatches external channels through `ExternalDispatcher` inside the caller's writable UOW (pairing with Outbox or Jobs), with optional realtime push via `modules/notification/realtime`.
