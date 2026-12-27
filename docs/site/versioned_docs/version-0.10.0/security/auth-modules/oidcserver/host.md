---
title: 接入既有 Go 專案
sidebar_label: 接入既有專案
description: 設定資料庫、金鑰、Identity、授權政策、管理 API 和 Root DI。
---

:::tip[New in v0.9.0]
本篇對應 **v0.10.0**。OIDC Server 為獨立 Go 子模組，可透過 `go get github.com/pangolin-framework/pangolin/modules/oidcserver@v0.10.0` 安裝。
:::

下列 Go 片段可放在同一個 `package main`。前三個函式來自 `docs/site/static/examples/oidcserver.go`。已有 Identity 和 UOW 的專案可直接沿用現有服務。

## 步驟 1　加入子模組與資料庫遷移

開發期間，若你的應用與 `pangolin` 原始碼目錄並列，可在應用的 `go.mod` 所在目錄使用本機工作區。已有 `go.work` 時，將下列 `go work init` 改為 `go work use`。

```sh
go work init . ../pangolin ../pangolin/modules/oidcserver ../pangolin/modules/identity/oidc
```

部署階段使用遷移帳號執行 `migrate`。既有系統已管理 Identity 與 Audit 時，只需把 `oidcserver` 的來源和項目加進原清單。`4940001_oidc_records.sql` 由 `d.Engine` 選取 PostgreSQL、MySQL 或 SQLite 版本。

```go title="schema.go"
package main

import (
	"context"
	"database/sql"
	"io/fs"

	iddb "github.com/pangolin-framework/pangolin/modules/identity/database"
	opdb "github.com/pangolin-framework/pangolin/modules/oidcserver/database"
	"github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/migration"
	"github.com/pangolin-framework/pangolin/platform/audit"
)

func migrate(ctx context.Context, db *sql.DB, d database.Dialect) error {
	sources := migration.JoinFS(map[string]fs.FS{
		"identity":    iddb.MigrationsFor(d.Engine),
		"audit":       audit.MigrationsFor(d.Engine),
		"audit_chain": audit.ChainMigrationsFor(d.Engine),
		"oidcserver":  opdb.MigrationsFor(d.Engine),
	})
	runner, err := migration.New(db, d, sources, 4400001, 5000000)
	if err != nil {
		return err
	}
	return runner.Apply(ctx, []migration.ModuleMigrations{
		{Module: "identity", Directory: "identity"},
		{Module: "audit", Directory: "audit"},
		{Module: "audit_chain", Directory: "audit_chain", DependsOn: []string{"audit"}},
		{Module: "oidcserver", Directory: "oidcserver"},
	})
}
```

## 步驟 2　接入 Identity、金鑰和授權政策

以 `acme` 為例，先在[金鑰庫](../../keyring.md)準備兩個用途。初始化一次後保存金鑰，所有節點共用。範例的記憶體金鑰只適合短期操作。

| 用途 | 演算法 | 誰使用 |
|---|---|---|
| `oidc.acme` | RS256 | OP 簽章，報表系統透過 JWKS 取得公鑰 |
| `oidc.records.acme` | AES-256-GCM | OP 加密授權、同意與待續驗證資料 |

傳入建立 `users` 時的同一份 `identity.Config`，其中要有 `KeyRing` 與 `Encryptor`。下例將 MFA Challenge 放進共用儲存區，讓另一個節點能接手第二步。

```go title="provider.go"
package main

import (
	"context"

	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/modules/identity"
	op "github.com/pangolin-framework/pangolin/modules/oidcserver"
	opdb "github.com/pangolin-framework/pangolin/modules/oidcserver/database"
	"github.com/pangolin-framework/pangolin/modules/oidcserver/identityadapter"
	"github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/platform/audit"
)

func providerConfig(origin, tenant string, users *identity.Service,
	id identity.Config, d database.Dialect, manager uow.UnitOfWorkManager,
	authorize func(context.Context, op.Access) error,
) (op.Config, error) {
	records, err := opdb.New(d, id.Encryptor)
	if err != nil {
		return op.Config{}, err
	}
	adapter := identityadapter.NewWithChallenges(users, id,
		identityadapter.ChallengeStore{Store: records})
	return op.Config{
		Tenant: tenant, Issuer: origin + "/t/" + tenant, Product: "Acme",
		UserAudience: "reports-api", ServiceAudience: "reports-jobs",
		Scopes: []string{"reports.read"},
		Clock:  clock.Effective(id.Clock), Keys: id.KeyRing, Identity: adapter,
		Store: records, UOW: manager, Audit: audit.NewRecorder(d),
		Authorize: authorize,
	}, nil
}
```

`authorize` 由宿主接到自己的權限系統。帳號登入成功只代表已驗證身分，是否能授權給 `reports` 仍須逐筆判斷。

| 操作 | `op.Access.Action` | 要核對的資料 |
|---|---|---|
| 管理員新增公開 Client | `admin.access`、`client.create`、`client.policy` | 已驗證的管理員、租戶、目標 Client 與管理權限 |
| 同意、發行、使用授權 | `grant.consent`、`grant.issue`、`grant.use` | `Subject`、`ClientID`、`Scopes` 與資源歸屬 |
| 揭露額外資料 | `claim.issue` | 使用者同意及目前仍允許揭露的欄位 |

授權來源故障或無法判定時回傳錯誤。若原 API 已接受本機 JWT，保留原路由和驗證器。讓報表 API 依自己的 Issuer 和 Audience 驗證 Access Token。

## 步驟 3　掛載協定端點與選配的管理 API

`origin` 填 HTTPS 來源，例如 `https://login.example.org`。將 `tenant` 設為 `acme`，完整 Issuer 就是 `https://login.example.org/t/acme`。保持原始路徑，讓 OP 管理自己的工作單元。

```go title="routes.go"
package main

import (
	"net/http"

	op "github.com/pangolin-framework/pangolin/modules/oidcserver"
)

func mount(mux *http.ServeMux, server *op.Server, origin, tenant string,
	adminSession op.AdminSession,
) error {
	prefix := "/t/" + tenant + "/"
	if adminSession != nil {
		admin, err := server.Admin(origin, adminSession)
		if err != nil {
			return err
		}
		mux.Handle(prefix+"api/v1/oidc-admin/", admin)
	}
	mux.Handle(prefix, server)
	return nil
}
```

`adminSession` 傳 `nil` 即關閉管理 API。開啟時，宿主驗證管理 Session、所需的 MFA 與寫入請求的 CSRF，回傳已綁定本租戶使用者的 context。寫入請求要帶符合管理來源的 `Origin` 及 `Content-Type: application/json`。可用 `op.AdminOpenAPI()` 取得完整端點定義。

## 步驟 4　選擇直接建立或 Root DI

單一服務可如範例以 `op.New(ctx, cfg)` 建立 Server，再呼叫 `mount`。已有 Root 的應用，把 `root` 加入原本那次 `runtime.StartRoot`，啟動成功後才能取得租戶的 Server。

```go title="bootstrap.go"
package main

import (
	"context"
	"fmt"
	"net/http"

	"github.com/pangolin-framework/pangolin/kernel/runtime"
	op "github.com/pangolin-framework/pangolin/modules/oidcserver"
)

func startProvider(ctx context.Context, host runtime.Host, mux *http.ServeMux,
	origin string, cfg op.Config, admin op.AdminSession,
) error {
	root := &op.Module{Tenants: []op.Config{cfg}}
	if err := runtime.StartRoot(ctx, host, root); err != nil {
		return err
	}
	server, ok := root.Server(cfg.Tenant)
	if !ok {
		return fmt.Errorf("OIDC tenant %q unavailable", cfg.Tenant)
	}
	return mount(mux, server, origin, cfg.Tenant, admin)
}
```

使用 Root DI 時，在宿主模組的 `PostConfigure` 透過 `ReplaceContract` 替換下列契約。這些相依由 Root 注入，同一份 `Config` 中相應欄位要留空。

| 需要改變的行為 | DI 契約 | 直接使用 `op.New` 時 |
|---|---|---|
| 沿用宿主已驗證的 Session | `SessionResolver` | `Config.Sessions` |
| 提供本機或外部登入方式 | `AuthenticationProvider` | `Config.Authentication` |
| 宣告已驗證的登入強度 | `ACRProvider` | `Config.ACR` |
| 提供 UserInfo 姓名 | `UserInfoClaimsProvider` | `Config.UserInfo` |
已有應用使用舊的 UI DI 時，移除呈現模組註冊與品牌設定，改在宿主處理 HTTP 回應。`Config.Authorize` 仍由宿主決定資源存取；`AuthenticationProvider` 可透過 `LoginMethods.MFA` 提供自己的 `MFAAuthenticator`。

下一篇　[最小登入 UI](login.md)
