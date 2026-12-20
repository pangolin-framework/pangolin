---
title: OIDC Server を構成する
sidebar_label: OIDC Server
description: テナントごとの OpenID Provider を試し、管理 API の有効化と DI によるログイン画面の差し替えを行います。
---

:::tip[New in v0.9.0]
`0.9.0-dev` で開発中のモジュールです。リリースするバージョンは未定です。
:::

自分のサービスのアカウントで他のアプリにもログインできるようにするには、`modules/oidcserver` を使います。外部プロバイダーで自分のアプリにログインする場合は[外部ログイン](oidc.md)をご覧ください。

## ローカルでログインを試す

このモジュールを含むソースコードと指定の Go ツールチェーンを用意し、リポジトリのルートで次のコマンドを実行します。

```sh
go -C modules/oidcserver test -count=1 -v ./...
```

`TestUC_OP_01_ProviderLifecycle/sqlite` は一時データベースと HTTPS サービスを起動し、PKCE 付きの認可コードフローでログインして ID トークンを検証します。既定では外部データベースをスキップします。3 種類のデータベースの設定はモジュールの README を参照してください。テスト用管理者ヘッダーはテスト内でのみ使用します。

## サービスの登録とログイン画面の変更

1. [Identity](accounts.md)、KeyRing、監査、UOW を構成し、マイグレーションを適用します。テナントごとに `https://host/t/{tenant}` 形式の固定 issuer を設定し、`Config.Authorize` で権限を確認します。
2. `oidcserver.Module` と `interactionui.Module` を登録します。起動後、`Server(tenant)` をテナントのパスに割り当てます。`/t/{tenant}/.well-known/openid-configuration` で issuer を確認できます。
3. ログインフォームだけを変更する場合は `interactionui.Module.Overrides` に `login.html` を渡します。すべての画面を変更する場合は `PostConfigure` で `ReplaceContract` を呼び、`InteractionUI` を差し替えます。サーバーが渡すフォームの送信先と `csrf` フィールドを維持してください。実行例は `interactionui/ui_test.go` にあります。
4. 管理 API が必要な場合は `Server.Admin` を `/t/{tenant}/api/v1/oidc-admin/` に登録します。ホスト側で独立した管理セッションと MFA を確認し、書き込み時には CSRF も検証します。権限は `GET capabilities` で確認できます。管理画面は含まれていません。

## ログイン状態の再利用と MCP サービスの保護

`SessionResolver` でホストの Identity セッションを渡せます。OP はテナント、認証時刻、MFA ポリシーを確認してから同意画面に進みます。`AuthenticationProvider` でパスワードと `upstreamoidc.Method` を併用できます。外部プロバイダーには `{issuer}/external/callback` を登録し、ローカルアカウントを事前に連携します。構成例は `bridge_test.go` を参照してください。

MCP と DCR は個別に有効化します。`Config.MCP` にリソース URL とスコープを設定し、`ProtectMCP` でツールサービスを保護します。リソースと認可サーバーの検出リクエストもこのハンドラーに転送します。公開クライアントを動的に登録するには、`Config.DCR` で受付条件、件数上限、スコープを設定します。登録ポリシー、認可、コード交換には同じリソース URL を使用します。実行例は `mcp_test.go` にあります。
