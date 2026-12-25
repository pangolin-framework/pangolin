---
title: 既存の Go アプリに組み込む
sidebar_label: 既存プロジェクト接続
description: マイグレーション、鍵、Identity、認可、管理 API、Root DI を設定します。
---

:::tip[New in v0.9.0]
本ガイドは **v0.10.0** を対象としています。OIDC Server サブモジュールは `go get github.com/pangolin-framework/pangolin/modules/oidcserver@v0.10.0` でインストールできます。
:::

次のファイルを同じ `package main` に置きます。最初の 3 関数は `docs/site/static/examples/oidcserver.go` からの抜粋です。既存の Identity と UOW を再利用できます。

## 手順 1　サブモジュールとマイグレーションを追加する

アプリと `pangolin` のディレクトリが隣り合っている場合、アプリの `go.mod` がある場所で実行します。既存の `go.work` があれば `go work init` を `go work use` に変更します。

```sh
go work init . ../pangolin ../pangolin/modules/oidcserver ../pangolin/modules/identity/oidc
```

デプロイ時にマイグレーション用のアカウントで `migrate` を実行します。Identity と Audit を導入済みの場合は `oidcserver` のソースと項目だけを追加してください。`d.Engine` に応じて PostgreSQL、MySQL、SQLite 用の `4940001_oidc_records.sql` が選択されます。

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

## 手順 2　Identity、鍵、認可ポリシーを接続する

`acme` の[鍵ストア](../../keyring.md)に以下の用途を一度だけ作成し、永続化して全ノードで共有します。サンプルのメモリ上の鍵は一時的なものです。

| 用途 | アルゴリズム | 処理 |
|---|---|---|
| `oidc.acme` | RS256 | トークン署名と JWKS による検証鍵の公開 |
| `oidc.records.acme` | AES-256-GCM | 認可、同意、チャレンジの暗号化 |

`users` の生成に使った `KeyRing` と `Encryptor` を含む `identity.Config` を渡します。MFA チャレンジを共有すると別ノードでも第 2 段階を完了できます。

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

`authorize` をホストの権限判定に接続します。本人確認後に `reports` への認可を許可できるかを判定します。

| 操作 | `op.Access.Action` | 確認項目 |
|---|---|---|
| 公開クライアントの作成 | `admin.access`、`client.create`、`client.policy` | 管理者、テナント、対象、管理権限 |
| 同意、発行、利用 | `grant.consent`、`grant.issue`、`grant.use` | `Subject`、`ClientID`、`Scopes`、所有者 |
| クレームの開示 | `claim.issue` | 同意と現在の開示ポリシー |

認可元が利用できない場合や判定できない場合はエラーを返します。既存 API にはローカル JWT の検証器を残します。レポート API は設定した発行者と対象者を使ってアクセストークンを検証します。

## 手順 3　プロトコルと管理 API を登録する

`origin` が `https://login.example.org`、テナントが `acme` のとき、発行者は `https://login.example.org/t/acme` です。パスを保持し、UOW の管理を OP に任せます。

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

`adminSession` が `nil` なら管理 API は無効です。有効にするときは管理セッション、必要な MFA、書き込み時の CSRF をホストで確認し、当該テナントとユーザーをバインドした context を返します。書き込みには管理元と一致する `Origin` と `Content-Type: application/json` が必要です。API 定義は `op.AdminOpenAPI()` で取得できます。

## 手順 4　直接生成または Root DI を選ぶ

サンプルは `op.New(ctx, cfg)` の後に `mount` を呼びます。既存の Root があれば、現在の `runtime.StartRoot` 呼び出しに `root` を加え、起動成功後にテナントの Server を取得します。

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

Root DI ではホストの `PostConfigure` で `ReplaceContract` を使い、対応する設定欄は空にします。

| 役割 | 契約 | `op.New` の場合 |
|---|---|---|
| 検証済みセッションの再利用 | `SessionResolver` | `Config.Sessions` |
| ローカルおよび外部ログイン | `AuthenticationProvider` | `Config.Authentication` |
| 検証済みの認証強度 | `ACRProvider` | `Config.ACR` |
| UserInfo の名前 | `UserInfoClaimsProvider` | `Config.UserInfo` |
従来の表示モジュールの登録とブランド設定を外し、ホストで HTTP 応答を処理します。認可は `Config.Authorize` に残します。`AuthenticationProvider` が返す `LoginMethods.MFA` に独自の `MFAAuthenticator` を指定できます。

次へ　[最小限のログイン UI](login.md)
