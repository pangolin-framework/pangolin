---
title: OIDC Server を構成する
sidebar_label: OIDC Server
description: テナントごとの OpenID Provider を試し、管理 API の有効化と DI によるログイン画面の差し替えを行います。
---

:::tip[New in v0.9.0]
`0.9.0-dev` で開発中のモジュールです。リリースするバージョンは未定です。
:::

自分のサービスのアカウントで他のアプリにもログインできるようにするには、`modules/oidcserver` を使います。外部プロバイダーで自分のアプリにログインする場合は[外部ログイン](oidc.md)をご覧ください。

## 既存の JWT を使い続ける場合

単独のアプリや閉域網では [Identity](accounts.md) の署名鍵、Issuer、Audience、セッションストアを引き続き使用できます。`Service.Login` と `Service.Refresh` でローカル JWT を取得し、`Service.AccessTokenVerifier()` で検証します。必要な移行は Identity のみです。OIDC Server、外部 IdP、OAuth クライアント、探索エンドポイントは不要です。

併用時も既存の API では従来の JWT 検証器を使用します。OP には専用の署名用途 `oidc.<tenant>`、Issuer、Audience を設定してください。ルートごとに検証器を指定し、対象外の認証情報は拒否します。

## ローカルでログインを試す

このモジュールを含むソースコードと指定の Go ツールチェーンを用意し、リポジトリのルートで次のコマンドを実行します。

```sh
go -C modules/oidcserver test -count=1 -v ./...
```

`TestUC_OP_01_ProviderLifecycle/sqlite` は一時データベースと HTTPS サービスを起動し、PKCE 付きの認可コードフローでログインして ID トークンを検証します。既定では外部データベースをスキップします。3 種類のデータベースの設定はモジュールの README を参照してください。テスト用管理者ヘッダーはテスト内でのみ使用します。

## サービスの登録とログイン画面の変更

既存の Identity サービスとその作成時の設定を `identityadapter.New(svc, cfg)` に渡し、戻り値を `Config.Identity` に設定します。独自のサービスは `oidcserver.Identity` を直接実装できます。外部ログインのみの場合は `PasswordAuthenticator` を省略できます。組み込みの Organization を複数ノードで使う場合は `database.CatalogMembership` を指定します。

1. [Identity](accounts.md)、KeyRing、監査、UOW を構成し、マイグレーションを適用します。テナントごとに `https://host/t/{tenant}` 形式の固定 issuer を設定し、`Config.Authorize` で権限を確認します。
2. `oidcserver.Module` のみを登録すると JSON で応答します。標準の HTML 画面を使う場合は、別リポジトリの `pangolin-ui/modules/oidcserver` から `oidcui.Module` も登録します。起動後、`Server(tenant)` をテナントのパスに割り当てます。`/t/{tenant}/.well-known/openid-configuration` で issuer を確認できます。
3. ログインフォームだけを変更する場合は `oidcui.Module.Overrides` に `login.html` を渡します。すべての画面を変更する場合は `PostConfigure` で `ReplaceContract` を呼び、`InteractionUI` を差し替えます。サーバーが渡すフォームの送信先と `csrf` フィールドを維持してください。実行例は `pangolin-ui/modules/oidcserver/ui_test.go` にあります。
4. 管理 API が必要な場合は `Server.Admin` を `/t/{tenant}/api/v1/oidc-admin/` に登録します。ホスト側で独立した管理セッションと MFA を確認し、書き込み時には CSRF も検証します。権限は `GET capabilities` で確認できます。管理画面は含まれていません。

## クライアント認証、同意、ログアウトの設定

公開クライアントと MCP クライアントには PKCE が必須です。その他の機密クライアントにも推奨します。PKCE を使う場合は認可時に `code_challenge_method=S256` と対応する `code_challenge` を送り、コード交換時に元の `code_verifier` を渡します。対話型の機密クライアントの既定値は `client_secret_basic` です。トークンエンドポイントでフォームを使う場合は `tokenEndpointAuthMethod` に `client_secret_post` を指定し、登録した方式だけを使います。イントロスペクションと失効には引き続き Basic を使います。フォームの秘密情報はログに残さないでください。

既定では毎回同意を求めます。MCP 以外の対話型クライアントで `reuseConsent` を有効にすると、`prompt=none` でセッション、アカウント、クライアントの版、所有者の権限、MFA 状態、リダイレクト URI、スコープの順序が一致する有効な同意を再利用できます。`login_required` または `consent_required` の場合は対話を再開します。元の同意を取り消すと OP は派生した認可も拒否します。即時失効が必要な場合はイントロスペクションを使います。

ログアウトには同じセッションでの確認が必要です。`id_token_hint` がなければ `post_logout_redirect_uri` は省略します。ローカルで完了すると HTML ではフォームのない `signed-out` を表示し、JSON では HTTP 204 を返します。独自の `InteractionUI` でもこの画面を実装してください。

## ID トークンと UserInfo の開示設定

更新前に既存 RP が ID トークンの `tenant_id` に依存しているか確認します。既定では省略します。MCP 以外の対話型クライアントでは `includeTenantID: true` で有効にできます。アクセストークンにはテナントの情報が残ります。ポリシー変更でクライアントの版が更新され、再認可が必要になります。

Root DI では `PostConfigure` で `ReplaceContract` を使い、`ACRProvider` と `UserInfoClaimsProvider` を個別に置き換えます。`New` を直接呼ぶ場合は `Config.ACR` と `Config.UserInfo` を設定します。既定ではどちらも追加情報を返しません。

- ACR は検証済みセッションから判定し、全ノードで対応値を統一します。`acr_values` の転記や上流の認証強度の推測は避けます。必須の `acr` を満たせない場合は認可を拒否します。
- 氏名が必要な場合は `userInfoClaims` に `["name"]` を設定し、認可リクエストの `claims` に `{"userinfo":{"name":{"essential":true}}}` を指定します。同意後、`Authorization: Bearer` ヘッダーで UserInfo を呼び出します。OP は認可と `claim.issue` を再確認します。`application/x-www-form-urlencoded` の POST 本文で `access_token` を送ることもできます。複数の送信方法を併用したり、URL にトークンを含めたりしないでください。

独自の同意画面には `View.IncludeTenantID` と `View.UserInfoClaims` の開示項目を表示します。ログアウトエラーは `View.LogoutError` から固定文を選び、トークンやリダイレクト URI を表示しません。

## ログイン状態の再利用と MCP サービスの保護

`SessionResolver` でホストの Identity セッションを渡せます。OP はテナント、認証時刻、MFA ポリシーを確認してから同意画面に進みます。`AuthenticationProvider` でパスワードと `upstreamoidc.Method` を併用できます。外部プロバイダーには `{issuer}/external/callback` を登録し、ローカルアカウントを事前に連携します。構成例は `bridge_test.go` を参照してください。

MCP と DCR は個別に有効化します。`Config.MCP` にリソース URL とスコープを設定し、`ProtectMCP` でツールサービスを保護します。リソースと認可サーバーの検出リクエストもこのハンドラーに転送します。公開クライアントを動的に登録するには、`Config.DCR` で受付条件、件数上限、スコープを設定します。登録ポリシー、認可、コード交換には同じリソース URL を使用します。実行例は `mcp_test.go` にあります。

## ログイン画面、監査、データ削除の設定

標準画面では晨光藍砂（`dawn`）と `mist` 背景を使用します。テナントごとに `Config.Brand` の `Language`（`zh-Hant`、`en`、`ja`）、`Palette`（`dawn`）、`Background`（`plain`、`mist`）を設定します。`Logo` が `portal` の場合は、同一オリジンから `/oidc-brand/portal.svg` を配信します。`{issuer}/login.css` のルートを維持してください。

`oidcserver.AdminOpenAPI()` は管理 API の仕様を OpenAPI 3.0.3 の JSON で返します。監査イベントを検索する場合は `audit.MigrationsFor`、`audit.ChainMigrationsFor` の順に適用し、`audit.NewManager` で作成したサービスを `Config.AuditReader` に渡します。`audit.read` 権限のある管理セッションで `GET audit?action=oidc.login` を呼び出します。読み取りサービスが未設定の場合は 404 を返します。

`Config.Lifetimes` は秒単位です。構造体のゼロ値で既定値を使えます。ホストから `Server.Cleanup` を定期的に呼び出す場合、空の `Cursor` で開始します。成功するたびに `Next` を渡し、`Next.Kind` が空になったら終了します。ホストのワーカーで `Server.RunCleanup` を実行する場合は、コンテキストをキャンセルして停止します。

複数ノードで運用する場合は、`upstreamoidc.NewStateStore(tenant, manager, store)` で作成したストアを Identity OIDC クライアントの `Config.StateStore` に渡します。テナントのデータベース、レコード暗号化鍵、署名鍵を共有し、各ノードに専用の UOW マネージャーを設定します。上流の認証状態には、OP サービスにバインドされたコンテキストを使ってトランザクションの外からアクセスします。構成例は `keycloak_test.go` を参照してください。

`audit.NewSecurityLog` で作成したサービスを `Config.SecurityLog` に渡すと、ログイン失敗、同意拒否、リフレッシュトークンの再利用を、リクエストのトランザクション終了後に記録できます。ログの永続化とアラートを設定してください。

緊急時には対象の鍵を失効させ、JWKS の公開鍵を確認し、検証側の鍵キャッシュを無効化します。鍵をキャッシュした検証側では古いトークンが通る場合があります。即時失効が必要な経路ではリクエストごとに鍵を取得し、取得に失敗した場合はアクセスを拒否してください。
