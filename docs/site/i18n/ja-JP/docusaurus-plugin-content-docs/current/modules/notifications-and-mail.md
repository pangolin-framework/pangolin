---
title: 通知センターと標準ライブラリメール送信
sidebar_label: 通知とメール
description: platform/mail による CRLF 対策済みメール送信と、modules/notification による受信トレイ・必須カテゴリ配信制御。
---

# 通知センターと標準ライブラリメール送信

:::tip[New in v0.12.0]
`v0.12.0` では 2 層メール送信およびメールテンプレートモジュール（`platform/mail/gomail`・`platform/mailtemplate`・`modules/mail`・`modules/mailtemplate`、ADR30）を追加しました。従来の `v0.11.0` `platform/mail.SMTPMailer` および `platform/mail.Renderer` は後方互換のまま `Deprecated` となっています。新規開発では **[2 層メール送信・メールテンプレートモジュール](./mail-and-mailtemplate.md)** を参照してください。
:::

v0.11.0 では、外部依存ゼロの `platform/mail` と 3 DB 可搬な `modules/notification`（マイグレーション `4960007`）を提供します。

## 1. 純標準ライブラリメール送信（`platform/mail`）

- 暗黙的 TLS（465）・STARTTLS（587）・平文リレーに対応し、`mail.Validate` で `\r`・`\n`・`\x00` によるヘッダインジェクションと添付サイズ超過（既定 `DefaultMaxAttachmentBytes` = 10 MiB）を拒否します。
- テスト用 `MemoryMailer` と `kernel/vfs`・`platform/i18n` 連携のマルチパートテンプレート描画を内蔵しています。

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

## 2. 受信トレイとマルチチャネル配信（`modules/notification`）

- 受信トレイ（`ListInbox`・`UnreadCount`・`MarkRead`・`MarkAllRead`）およびカテゴリ×チャネル別購読設定（`ChannelInApp`・`ChannelEmail`・`ChannelWebhookIM`）を提供します。
- `Mandatory: true` の必須セキュリティ通知はユーザーによる無効化を禁止します。
- 外部配送は `ExternalDispatcher` を通じて呼び出し元の書込可能 UOW 内で Outbox／Jobs に積み込み、任意で `modules/notification/realtime` と連携できます。
