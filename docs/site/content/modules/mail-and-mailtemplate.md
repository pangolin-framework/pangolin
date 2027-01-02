---
title: 雙層郵件寄送與郵件樣板模組
sidebar_label: 雙層郵件與樣板
description: 使用 panGOlin 中立型別、獨立 gomail SMTP 子模組（wneessen/go-mail）、mailtemplate 引擎與第二層管理／佇列模組建置安全的多租戶寄信功能。
---

# 雙層郵件寄送與郵件樣板模組

:::tip[New in v0.12.0]
本頁介紹 `v0.12.0` 新增的雙層郵件與郵件樣板模組（ADR30，跨三庫附加遷移 `4990001`–`4990002`），根 `go.mod` **零新增外部相依**。
:::

## 1. 雙層架構總覽

panGOlin 將寄信與樣板拆成明確的兩層，兼顧函式庫輕量化與企業級管理能力：

| 層級 | 套件 | 責任 | 資料庫遷移 |
|---|---|---|---|
| **第一層（Platform）** | `platform/mail` | 中立 `Message`、`Attachment`、`InlineAttachment`、`Priority`、`TransportOptions`、`TransportFactory`、`NullMailer`、`MemoryMailer` | 無 |
| **第一層（獨立子模組）** | `platform/mail/gomail` | 以中立型別封裝 `github.com/wneessen/go-mail`，零第三方型別外洩，隔離根 `go.mod` | 無 |
| **第一層（Platform）** | `platform/mailtemplate` | 原生 `Subject`、自動跳脫 HTML（`html/template`）、Text（`text/template`）、可重用 Layout（含內建 `standard.layout`）、`kernel/vfs`＋`platform/i18n` 與 AST 指令防護 | 無 |
| **第二層（Module）** | `modules/mail`（含 `database`、`http`） | 5 項權限、12 項 `mail.*` 加密與非使用者層設定、僅存中繼資料之 `DeliveryRecord`、`platform/jobs` 交易式佇列與 `/mail/*` HTTP 管理介面 | `4990001_mail.sql` |
| **第二層（Module）** | `modules/mailtemplate`（含 `database`、`http`） | 4 項權限、跨 Scope 覆寫、`kernel/cache` 版本戳失效、CAS 樂觀鎖與試算驗證、窄介面 `MailSender`、預覽／試寄與 `/mail-templates/*` HTTP 管理介面 | `4990002_mailtemplate.sql` |

- **向後相容與 Fail-Closed**：`v0.11.0` 的 `platform/mail.SMTPMailer`（純標準庫 `net/smtp`）與 `platform/mail.Renderer` 保留並標註 `Deprecated`。第二層 `modules/mail` **只接受** `mail.TransportFactory`（或測試用 `StaticMailer`），未設定時直接以 `mail.ErrTransportUnavailable` 失敗關閉，絕不靜默退回 `net/smtp`。

---

## 2. 第一層：中立郵件契約與 `platform/mail/gomail` 子模組

`platform/mail` 定義與供應商無關的郵件契約：

- **`mail.Message`**：支援 `FromName`、`Attachments`、`InlineAttachments`（行內 CID）、`Priority`（`PriorityLow` / `PriorityNormal` / `PriorityHigh`）與 `IdempotencyKey`。
- **`mail.TransportOptions`**：未設定 `Security` 時預設為 `SecuritySTARTTLS`（另支援 `SecurityImplicitTLS`、`SecurityNone`）；未顯式設定 `AllowInsecureAuth: true` 時拒絕明文認證；`String()` 與 `LogValue()` 永遠遮蔽 `Password`；嚴格阻擋 `\r`、`\n`、`\x00` 標頭注入。
- **`TransportFactory`、`NullMailer`、`MemoryMailer`**：便於 DI 組裝與深拷貝隔離測試。

### 安裝獨立 SMTP 子模組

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
			Security: mail.SecurityNone, // 僅限本機 Mailpit 等無 TLS 測試環境
			Auth:     mail.AuthNone,
			Timeout:  10 * time.Second,
		},
	}
}
```

---

## 3. 第一層：郵件樣板引擎（`platform/mailtemplate`）

`platform/mailtemplate` 原生建模郵件的 `Subject`、HTML 與純文字內容：

- **三層解析順序**：`ContentProvider` 覆寫（例如第二層資料庫）→ `kernel/vfs` 檔案（搭配 `platform/i18n` 語系回退與 `L(...)` 輔助函式）→ 程式碼 `Definition` 內建預設值。
- **預設安全版型**：`NewRegistry` 會自動註冊 `StandardLayoutName`（`"standard.layout"`），亦可使用 `NewBuilder().WithoutStandardLayout()` 關閉。
- **防禦邊界**：HTML 一律使用 `html/template` 自動跳脫；AST 靜態驗證封鎖 `define`、`block`、`template` 指令（回傳 `ErrUnsafeTemplate`）；支援 `DefaultMaxTemplateBytes`（256 KiB）、`DefaultMaxRenderBytes`（1 MiB）、`DefaultMaxSubjectBytes`（998 bytes）與 `StrictMissingKey`；渲染結果透過 `RenderedMail.ToMessage` 轉回中立 `mail.Message`。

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
		DefaultLocale:  "zh-Hant",
		DefaultSubject: "歡迎加入，{{.Name}}",
		DefaultHTML:    "<p>你好，{{.Name}}。</p>",
		DefaultText:    "你好，{{.Name}}。",
		SampleData:     map[string]any{"Name": "Alice"},
	})
	if err != nil {
		return mail.Message{}, err
	}
	engine, err := mailtemplate.NewEngine(mailtemplate.EngineConfig{
		Registry:      reg,
		DefaultLocale: "zh-Hant",
	})
	if err != nil {
		return mail.Message{}, err
	}
	rendered, err := engine.Render(ctx, mailtemplate.RenderRequest{
		Name:   "welcome",
		Locale: "zh-Hant",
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

## 4. 第二層：郵件管理與交易式佇列（`modules/mail`）

`modules/mail`（遷移 `4990001_mail.sql`，支援 PostgreSQL `FORCE RLS`、MySQL `utf8mb4_bin` 與 SQLite）僅保存中繼資料 `DeliveryRecord`（絕不將信件內文或附件落盤於寄送紀錄表）。

### 權限碼（`RegisterPermissions`）

| 權限碼 | 說明 |
|---|---|
| `mail.send` | 寄送或排入交易式郵件佇列 |
| `mail.settings.read` | 檢視遮蔽密碼後的 SMTP 與預設寄件者設定 |
| `mail.settings.write` | 更新 SMTP 與預設寄件者設定（父權限 `mail.settings.read`） |
| `mail.logs.read` | 查詢寄送紀錄清單與明細 |
| `mail.test.send` | 觸發測試寄信（父權限 `mail.send`） |

### 12 項執行期設定（`SettingDefinitions()`）

所有設定皆啟用 `DisallowUserLayer: true`，防止一般使用者覆寫租戶或 Scope 的 SMTP 政策：

- 連線與認證：`mail.smtp.host`、`mail.smtp.port`、`mail.smtp.security`、`mail.smtp.auth_type`、`mail.smtp.username`、`mail.smtp.password`（透過 `security/keyring` AES-256-GCM 靜態加密，絕不出現在 `SettingsView`）、`mail.smtp.allow_insecure_auth`、`mail.smtp.timeout_seconds`。
- 寄件預設與限制：`mail.default_from_address`、`mail.default_from_name`、`mail.default_reply_to`、`mail.max_attachment_bytes`。

### 交易式背景佇列與 HTTP 端點

- **`Enqueue` 與 `JobDefinition()`**：在呼叫端的可寫 UOW 內原子建立 `DeliveryRecord` 與 `platform/jobs` 任務（`mail.send` v1），並以 `(tenant_id, scope_kind, scope_id, idempotency_key)` 去重；Worker 執行 SMTP 網路 I/O 時**嚴格位於資料庫交易之外**。
- **`modules/mail/http`（預設 `/mail/*`）**：`GET /mail/settings`、`PUT /mail/settings`、`POST /mail/test`、`GET /mail/deliveries`、`GET /mail/deliveries/{id}`，皆套用管理端安全標頭與嚴格 JSON body 上限（`DisallowUnknownFields`）。

---

## 5. 第二層：Scoped 樣板覆寫、快取與預覽（`modules/mailtemplate`）

`modules/mailtemplate`（遷移 `4990002_mailtemplate.sql`）在第一層引擎上疊加管理能力，並透過窄介面 `MailSender` 觸發試寄，與 `modules/mail` 維持解耦。

- **權限碼（`RegisterPermissions`）**：`mailtemplate.read`、`mailtemplate.write`、`mailtemplate.preview`、`mailtemplate.test.send`。
- **快取一致性**：使用 `kernel/cache` epoch 版本戳搭配 `uow.CacheReadStamped` 與 `uow.CacheInvalidateAfterCommit`，寫入或刪除覆寫提交後立即失效舊快取。
- **Fail-Closed 寫入**：`UpsertOverride` 強制要求可寫 UOW、執行 AST 指令檢查、以 `SampleData` 進行有界試渲染，並透過 `ExpectedVersion` 執行樂觀鎖（CAS）。
- **`modules/mailtemplate/http`（預設 `/mail-templates/*`）**：
  - 查詢：`GET /mail-templates`、`GET /mail-templates/layouts`、`GET /mail-templates/{name}`
  - 覆寫：`PUT`/`DELETE /mail-templates/{name}/overrides/{locale}`、`PUT`/`DELETE /mail-templates/layouts/{name}/overrides/{locale}`
  - 預覽與試寄：`POST /mail-templates/{name}/preview`、`POST /mail-templates/{name}/test-send`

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

## 6. 架構護欄與本機 Mailpit 實測

- **`MAIL_MODULE_ISOLATION`**：`tools/archguard` 強制核心層不可 import `modules/mail*`、僅 `platform/mail/gomail` 可 import `github.com/wneessen/go-mail`、`modules/mail` 與 `modules/mailtemplate` 保持解耦，且僅 `*/http` 子套件可 import `transport/http`。
- **真實 SMTP 端到端測試**：預設離線單元測試使用環回 SMTP 伺服器；若本機執行 Mailpit（例如 `127.0.0.1:1025`），可透過環境變數執行選配實測：

```powershell
$env:PANGOLIN_MAILPIT_TEST="1"
$env:PANGOLIN_MAILPIT_SMTP="127.0.0.1:1025"
$env:PANGOLIN_MAILPIT_API="http://127.0.0.1:8025"
go -C platform/mail/gomail test -count=1 -v -run TestMailpitRealSMTPDelivery
```

## 下一步

- 站內收件匣與通知偏好：**[通知中心與純標準庫寄信](notifications-and-mail.md)**
- SMTP 加密設定機制：**[動態設定系統（Settings）](../platform/settings.mdx)**
- 背景寄送任務與重試：**[背景工作與排程（Jobs & Cron）](../platform/jobs.md)**
- 靜態隔離規則：**[架構護欄（archguard）與反模式](../reference/archguard-and-anti-patterns.md)**
