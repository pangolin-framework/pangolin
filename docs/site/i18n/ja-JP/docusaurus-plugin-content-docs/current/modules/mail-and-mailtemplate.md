---
title: 2 層メール送信・メールテンプレートモジュール
sidebar_label: メールとテンプレート
description: 中立な platform/mail 契約、独立 gomail SMTP サブモジュール（wneessen/go-mail）、platform/mailtemplate、第 2 層管理モジュールで安全なマルチテナントメール基盤を構築します。
---

# 2 層メール送信・メールテンプレートモジュール

:::tip[New in v0.12.0]
本ページでは `v0.12.0` の 2 層メール送信およびメールテンプレートモジュール（ADR30、3 DB 追加マイグレーション `4990001`–`4990002`）を紹介します。ルート `go.mod` への**新規外部依存はゼロ**です。
:::

## 1. 2 層アーキテクチャ概要

panGOlin はメール送信とテンプレートを明確な 2 層に分離し、コアを軽量に保ちながらマルチテナント運用機能を任意導入できるようにしています。

| 層 | パッケージ | 責務 | マイグレーション |
|---|---|---|---|
| **第 1 層（Platform）** | `platform/mail` | 中立な `Message`・`Attachment`・`InlineAttachment`・`Priority`・`TransportOptions`・`TransportFactory`・`NullMailer`・`MemoryMailer` | なし |
| **第 1 層（独立サブモジュール）** | `platform/mail/gomail` | `github.com/wneessen/go-mail` を中立型のみでラップし、サードパーティ型を一切漏洩させずルート `go.mod` から隔離 | なし |
| **第 1 層（Platform）** | `platform/mailtemplate` | ネイティブ `Subject`・自動エスケープ HTML（`html/template`）・Text（`text/template`）・再利用レイアウト（内蔵 `standard.layout`）・`kernel/vfs`＋`platform/i18n`・AST 検証 | なし |
| **第 2 層（Module）** | `modules/mail`（`database`・`http`） | 5 権限・12 件の暗号化／非ユーザー層 `mail.*` 設定・メタデータ専用 `DeliveryRecord`・`platform/jobs` トランザクションキュー・`/mail/*` 管理 HTTP API | `4990001_mail.sql` |
| **第 2 層（Module）** | `modules/mailtemplate`（`database`・`http`） | 4 権限・スコープ別 DB 上書き・`kernel/cache` エポック無効化・CAS 楽観ロックと試描画検証・疎結合 `MailSender`・プレビュー／テスト送信・`/mail-templates/*` 管理 HTTP API | `4990002_mailtemplate.sql` |

- **後方互換と Fail-Closed**：`v0.11.0` の `platform/mail.SMTPMailer`（標準 `net/smtp`）および `platform/mail.Renderer` は互換維持のため残し `Deprecated` としています。第 2 層 `modules/mail` は `mail.TransportFactory`（またはテスト用 `StaticMailer`）**のみ**を受け入れ、未設定時は `net/smtp` へフォールバックせず `mail.ErrTransportUnavailable` で fail-closed します。

---

## 2. 第 1 層：中立メール契約と `platform/mail/gomail`

`platform/mail` はプロバイダ中立の送信契約を提供します。

- **`mail.Message`**：`FromName`・`Attachments`・`InlineAttachments`（インライン CID）・`Priority`（`PriorityLow` / `PriorityNormal` / `PriorityHigh`）・`IdempotencyKey` に対応。
- **`mail.TransportOptions`**：`Security` 未指定時は `SecuritySTARTTLS` を既定値とし（`SecurityImplicitTLS`・`SecurityNone` も選択可能）、`AllowInsecureAuth: true` なしの平文認証を拒否、`String()` / `LogValue()` で `Password` をマスクし、`\r`・`\n`・`\x00` ヘッダインジェクションを遮断します。
- **`TransportFactory`・`NullMailer`・`MemoryMailer`**：DI 構築およびディープコピー隔離テストを簡潔に行えます。

### 独立 SMTP サブモジュールのインストール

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
			Security: mail.SecurityNone, // ローカル Mailpit 開発リレー専用
			Auth:     mail.AuthNone,
			Timeout:  10 * time.Second,
		},
	}
}
```

---

## 3. 第 1 層：メールテンプレートエンジン（`platform/mailtemplate`）

`platform/mailtemplate` はメール固有の `Subject`・HTML・プレーンテキストをネイティブに扱います。

- **3 層解決順序**：`ContentProvider` 上書き（第 2 層 DB など）→ `kernel/vfs` ファイル（`platform/i18n` ロケールフォールバックと `L(...)` ヘルパー対応）→ `Definition` の内蔵既定値。
- **標準レイアウト**：`NewRegistry` は `StandardLayoutName`（`"standard.layout"`）を自動登録します（`NewBuilder().WithoutStandardLayout()` で無効化可）。
- **安全性の上限**：HTML は常に自動エスケープの `html/template` で描画し、AST 検証で `define`・`block`・`template` ディレクティブを禁止（`ErrUnsafeTemplate`）。`DefaultMaxTemplateBytes`（256 KiB）・`DefaultMaxRenderBytes`（1 MiB）・`DefaultMaxSubjectBytes`（998 bytes）・`StrictMissingKey` を備え、`RenderedMail.ToMessage` で中立 `mail.Message` へ変換できます。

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
		DefaultLocale:  "ja-JP",
		DefaultSubject: "ようこそ {{.Name}} さん",
		DefaultHTML:    "<p>こんにちは、{{.Name}} さん。</p>",
		DefaultText:    "こんにちは、{{.Name}} さん。",
		SampleData:     map[string]any{"Name": "Alice"},
	})
	if err != nil {
		return mail.Message{}, err
	}
	engine, err := mailtemplate.NewEngine(mailtemplate.EngineConfig{
		Registry:      reg,
		DefaultLocale: "ja-JP",
	})
	if err != nil {
		return mail.Message{}, err
	}
	rendered, err := engine.Render(ctx, mailtemplate.RenderRequest{
		Name:   "welcome",
		Locale: "ja-JP",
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

## 4. 第 2 層：メール管理とトランザクションキュー（`modules/mail`）

`modules/mail`（マイグレーション `4990001_mail.sql`、PostgreSQL `FORCE RLS`・MySQL `utf8mb4_bin`・SQLite 対応）はメタデータ専用の `DeliveryRecord` のみを保存し、本文や添付ファイルは配信ログ表に保存しません。

### 権限コード（`RegisterPermissions`）

| 権限コード | 説明 |
|---|---|
| `mail.send` | メール送信またはトランザクションキューへの投入 |
| `mail.settings.read` | パスワードマスク済み SMTP・既定送信者設定の参照 |
| `mail.settings.write` | SMTP・既定送信者設定の更新（親：`mail.settings.read`） |
| `mail.logs.read` | 配信ログメタデータの一覧・詳細参照 |
| `mail.test.send` | 診断用テストメールの送信（親：`mail.send`） |

### 12 件の実行時設定（`SettingDefinitions()`）

全項目に `DisallowUserLayer: true` を設定し、一般ユーザーによるテナント／スコープ SMTP ポリシーの上書きを防止しています。

- 接続・認証：`mail.smtp.host`・`mail.smtp.port`・`mail.smtp.security`・`mail.smtp.auth_type`・`mail.smtp.username`・`mail.smtp.password`（`security/keyring` の AES-256-GCM で暗号化保存し `SettingsView` から除外）・`mail.smtp.allow_insecure_auth`・`mail.smtp.timeout_seconds`。
- 既定値・制限：`mail.default_from_address`・`mail.default_from_name`・`mail.default_reply_to`・`mail.max_attachment_bytes`。

### トランザクションキューと HTTP 管理 API

- **`Enqueue` と `JobDefinition()`**：呼び出し元の書込可能 UOW 内で `DeliveryRecord` と `platform/jobs` タスク（`mail.send` v1）を原子的に作成し、`(tenant_id, scope_kind, scope_id, idempotency_key)` で重複排除します。SMTP ネットワーク I/O は DB トランザクションの**外側**で実行されます。
- **`modules/mail/http`（既定 `/mail/*`）**：`GET /mail/settings`・`PUT /mail/settings`・`POST /mail/test`・`GET /mail/deliveries`・`GET /mail/deliveries/{id}` を提供し、管理画面向けセキュリティヘッダ・厳格な JSON 上限・`DisallowUnknownFields` を適用します。

---

## 5. 第 2 層：スコープ別テンプレート上書きとプレビュー（`modules/mailtemplate`）

`modules/mailtemplate`（マイグレーション `4990002_mailtemplate.sql`）は第 1 層エンジンの上に管理機能を追加し、狭い `MailSender` インターフェース経由で `modules/mail` と疎結合を保ちます。

- **権限コード（`RegisterPermissions`）**：`mailtemplate.read`・`mailtemplate.write`・`mailtemplate.preview`・`mailtemplate.test.send`。
- **キャッシュ無効化**：`kernel/cache` エポックキーと `uow.CacheReadStamped`・`uow.CacheInvalidateAfterCommit` を組み合わせ、コミット後に古いキャッシュを即時無効化します。
- **Fail-Closed 書き込み**：`UpsertOverride` は書込可能 UOW・AST 検証・`SampleData` による有界試描画・`ExpectedVersion` による楽観ロック（CAS）を強制します。
- **`modules/mailtemplate/http`（既定 `/mail-templates/*`）**：
  - 参照：`GET /mail-templates`・`GET /mail-templates/layouts`・`GET /mail-templates/{name}`
  - 上書き：`PUT`/`DELETE /mail-templates/{name}/overrides/{locale}`・`PUT`/`DELETE /mail-templates/layouts/{name}/overrides/{locale}`
  - プレビュー・テスト送信：`POST /mail-templates/{name}/preview`・`POST /mail-templates/{name}/test-send`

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

## 6. アーキテクチャガードとローカル Mailpit 検証

- **`MAIL_MODULE_ISOLATION`**：`tools/archguard` により、コア層からの `modules/mail*` 参照禁止、`github.com/wneessen/go-mail` の `platform/mail/gomail` への完全隔離、`modules/mail` と `modules/mailtemplate` の非結合、`*/http` 以外からの `transport/http` 参照禁止を強制します。
- **実 SMTP E2E 検証**：既定テストはインプロセス SMTP サーバーを使用します。ローカル Mailpit（例：`127.0.0.1:1025`）では以下で任意実行できます。

```powershell
$env:PANGOLIN_MAILPIT_TEST="1"
$env:PANGOLIN_MAILPIT_SMTP="127.0.0.1:1025"
$env:PANGOLIN_MAILPIT_API="http://127.0.0.1:8025"
go -C platform/mail/gomail test -count=1 -v -run TestMailpitRealSMTPDelivery
```

## 次のステップ

- 受信トレイと通知設定：**[通知センターと標準ライブラリメール送信](notifications-and-mail.md)**
- SMTP 暗号化設定：**[動的設定システム（Settings）](../platform/settings.mdx)**
- バックグラウンドキューとリトライ：**[バックグラウンドジョブとスケジュール](../platform/jobs.md)**
- 静的分離ルール：**[アーキテクチャガードとアンチパターン](../reference/archguard-and-anti-patterns.md)**
