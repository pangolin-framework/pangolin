---
title: SSO、拡張とトラブルシューティング
sidebar_label: SSO・拡張・運用
description: クレーム、外部ログイン、MCP、DCR、複数ノードの設定を確認します。
---

:::tip[New in v0.9.0]
本ガイドは **v0.10.0** を対象としています。OIDC Server サブモジュールは `go get github.com/pangolin-framework/pangolin/modules/oidcserver@v0.10.0` でインストールできます。
:::

## SSO、ログアウトとクレーム

- MCP 以外の対話型クライアントは `reuseConsent: true` を使えます。セッション、アカウント、クライアントの版、所有者権限、MFA、コールバック、スコープの順序が一致すると同意を再利用できます。同じセッションでログアウトを確認します。`id_token_hint` がない場合は `post_logout_redirect_uri` を省略します。ローカルの JSON ログアウトは 204 を返します。
- ID トークンの `tenant_id` は既定で省略されます。MCP 以外の対話型クライアントで `includeTenantID` を有効にできます。名前を取得するには `userInfoClaims` を `["name"]` に設定し、`UserInfoClaimsProvider` と `claims` の `{"userinfo":{"name":{"essential":true}}}` を使います。同意後に Bearer または POST フォームの `access_token` で UserInfo を呼びます。併用や URL への記載は避けます。
- 機密クライアントは既定で `client_secret_basic` です。トークンエンドポイントでフォーム認証を使うには `client_secret_post` を登録します。イントロスペクションと失効は Basic を使います。S256 は公開クライアントと MCP で必須、ほかの機密クライアントでも推奨です。即時の状態確認にはイントロスペクションを使います。

## 外部ログイン、MCP と運用

- [外部ログイン](../oidc.md)では `AuthenticationProvider` で `upstreamoidc.Method` を追加し、`{issuer}/external/callback` を登録してローカルアカウントと連携します。複数ノードでは上流の `Config.StateStore` に `upstreamoidc.NewStateStore(tenant, manager, store)` を渡し、ノードごとに UOW Manager を用意します。
- MCP と DCR は個別に有効化します。`Config.MCP` にリソースとスコープを設定し、同じ Handler に探索リクエストを渡して `ProtectMCP` でツールを保護します。`Config.DCR` で登録条件、件数、スコープを制限します。登録、認可、交換のリソース URL は統一します。`TokenBridge` と `CheckMCPGrant` を使ったマルチ組織 MCP 連携は [マルチ組織単一インストール MCP サーバー＆クライアント](../../../ai/mcp.md) を参照してください。
- `GET audit?action=oidc.login` には `Config.AuditReader` と `audit.read` が必要です。拒否や再利用は `Config.SecurityLog` に記録します。`Server.RunCleanup` を使用するか、空の `Cursor` から `Server.Cleanup` を呼び、`Next.Kind` が空になるまで `Next` を渡します。緊急の鍵失効では検証側の JWKS キャッシュも無効にします。

## トラブルシューティング

| 現象 | 確認項目 |
|---|---|
| Discovery が 404 | HTTPS、Host、プロキシが `/t/acme/` を保持しているか |
| 登録が 401 または 403 | 管理セッション、Origin、作成権限 |
| 登録が 409 | 登録済みです。`login` を実行します |
| `invalid_grant` | 新しい認可コード、対応する `code_verifier`、同じコールバックを使用 |
| 別ノードで MFA に失敗 | チャレンジの共有、DB、テナント鍵、有効期限 |
