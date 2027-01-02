---
title: 通知中心與純標準庫寄信
sidebar_label: 通知與寄信
description: 使用 platform/mail 寄送防 CRLF 注入郵件，並透過 modules/notification 管理站內收件匣與強制安全分類訂閱偏好。
---

# 通知中心與純標準庫寄信

:::tip[New in v0.12.0]
`v0.12.0` 新增雙層郵件與郵件樣板模組（`platform/mail/gomail`、`platform/mailtemplate`、`modules/mail`、`modules/mailtemplate`，ADR30）。既有 `v0.11.0` 的 `platform/mail.SMTPMailer` 與 `platform/mail.Renderer` 保持向後相容並標註 `Deprecated`；新專案請參閱 **[雙層郵件寄送與郵件樣板模組](./mail-and-mailtemplate.md)**。
:::

v0.11.0 提供零額外第三方依賴的 `platform/mail` SMTP／模板配接層，以及跨三庫的 `modules/notification`（遷移 `4960007`）。

## 1. 純標準庫郵件傳輸（`platform/mail`）

- 支援隱式 TLS（465）、STARTTLS（587）與內部 relay，並在 `mail.Validate` 中嚴格阻擋 `\r`、`\n`、`\x00` 標頭注入與附件容量超限（預設 `DefaultMaxAttachmentBytes` 為 10 MiB）。
- 內建測試用 `MemoryMailer` 與結合 `kernel/vfs`／`platform/i18n` 的多部件（text + HTML）模板渲染器。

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

## 2. 站內通知與多通路分派（`modules/notification`）

- 提供站內收件匣（`ListInbox`、`UnreadCount`、`MarkRead`、`MarkAllRead`）與每使用者、每分類、每通路偏好設定（`ChannelInApp`、`ChannelEmail`、`ChannelWebhookIM`）。
- 標記為 `Mandatory: true` 的安全通知分類不可被使用者關閉。
- 外部通路（Email／Webhook IM）透過 `ExternalDispatcher` 嚴格在呼叫端的可寫 UOW 內排入 Outbox 或 Jobs，並可搭配 `modules/notification/realtime` 橋接即時推播。
