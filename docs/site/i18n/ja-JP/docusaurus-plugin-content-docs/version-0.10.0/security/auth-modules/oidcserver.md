---
title: OIDC サーバー（modules/oidcserver）
sidebar_label: OIDC サーバー
description: Identity のアカウントでレポートアプリにログインします。クライアント登録、PKCE、ID トークン検証、Go アプリへの組み込みを順に説明します。
---

> **構成**　レポートアプリ（RP）→ **`modules/oidcserver`（OP）** → `modules/identity` で社員を認証 → RP が認可コードを受領
>
> **事前に読む記事**　[アカウントとログイン](accounts.md) · [KeyRing](../keyring.md) · [権限とリソースポリシー](../authorization.mdx)

:::tip[New in v0.9.0]
本ガイドは **v0.10.0** を対象としています。OIDC Server サブモジュールは `go get github.com/pangolin-framework/pangolin/modules/oidcserver@v0.10.0` でインストールできます。
:::

社員のアカウントはすでにあります。新しいレポートアプリが社員のパスワードを預からずに本人を確認するには、どうすればよいでしょうか。

社員は panGOlin でログインします。レポートアプリは一度だけ使える認可コードをトークンに交換し、ID トークンの署名、発行者、対象者を検証します。社員の識別には `(iss, sub)`、レポート API の呼び出しにはアクセストークンを使います。ローカルの Identity アカウントだけで利用できます。

| 目的 | 読む記事 |
|---|---|
| 複数のアプリにログイン機能を提供する | この記事でトークンの発行方法を説明します |
| Google や社内の IdP を使ってログインする | [外部ログイン](oidc.md) |
| 既存の JWT 認証を維持する、またはオフラインで運用する | [Identity](accounts.md) の `Service.Login`、`Refresh`、`AccessTokenVerifier()` をそのまま使えます |

## 目的に合わせて選ぶ

OIDC Server はプロトコルとヘッドレス API を提供します。表示はホスト側で実装します。

- **[ローカルログインとコード交換](oidcserver/quickstart.md)**　SQLite と HTTPS を使ってアプリを登録し、同意、拒否、トークン検証を確認します。
- **[既存の Go アプリに組み込む](oidcserver/host.md)**　マイグレーション、鍵、Identity、認可、管理 API、Root DI を設定します。
- **[最小限のログイン UI](oidcserver/login.md)**　JSON クライアントを維持しながら、ホストでログイン、MFA、同意、ログアウトを処理します。
- **[SSO、拡張とトラブルシューティング](oidcserver/operations.md)**　クレーム、外部ログイン、MCP、DCR、複数ノードの設定を確認します。
