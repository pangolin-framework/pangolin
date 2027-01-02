---
title: 機能・パッケージ選定ガイド
sidebar_label: 機能・パッケージ選定
description: panGOlin Framework の 5 大選定マトリクスと 9 ドメイン完全パッケージ一覧（Go import パス・提供形態・マイグレーション・Scope 挙動）。
---

# 機能・パッケージ選定ガイド（Capability & Package Catalog）

本ページは、panGOlin Framework で開発するエンジニアおよび AI エージェント向けの公式パッケージ選定インデックスです。

## 5 大選定マトリクス

### 1. データアクセス選定

| 用途 | 推奨パッケージ | 備考 |
|---|---|---|
| PostgreSQL / MySQL / SQLite 3 DB 可搬・外部依存ゼロ | `github.com/pangolin-framework/pangolin/persistence/database`（`EntityMeta[T]`、`CurrentWithScope`、`After` Keyset ページング） | UOW・`datafilter`・方言プレースホルダを標準対応 |
| 型安全な SQL QueryMod と複雑な JOIN | `github.com/pangolin-framework/pangolin/persistence/bob` | 独立 Go サブモジュール（別途 `go get`） |
| Ent スキーマ駆動開発 | `github.com/pangolin-framework/pangolin/persistence/ent` | 独立 Go サブモジュール（`uow` と併用） |
| 3 DB マイグレーションと PG RLS 二態制御 | `github.com/pangolin-framework/pangolin/persistence/migration` | `WithPostgresRLS(false)`・`reconcile-rls` 対応 |

### 2. 認証方式選定

| クライアント／アクター | 推奨パッケージ | 備考 |
|---|---|---|
| 人間（パスワード・Session・JWT・2FA） | `github.com/pangolin-framework/pangolin/modules/identity` | Argon2id・短寿命 JWT・Refresh リプレイ防止・TOTP |
| ヘッドレス機器／CLI 公開鍵チャレンジ応答 | `github.com/pangolin-framework/pangolin/modules/pubkeyauth` | 標準ライブラリ Ed25519（非推奨 `modules/deviceauth` の後継） |
| システム間連携／委譲スクリプト | `github.com/pangolin-framework/pangolin/modules/apikey` | 作成者権限上限と `ScopePolicy`（`exact`/`subtree`/`allowlist`） |
| フィッシング耐性 Passkeys / AAL3 MFA | `github.com/pangolin-framework/pangolin/modules/identity/webauthn` | 純標準ライブラリ CBOR/COSE（ES256/EdDSA/RS256）・`signCount=0` 同期互換 |
| 企業ディレクトリ同期と即時失効 | `github.com/pangolin-framework/pangolin/modules/scim` | 純標準ライブラリ RFC 7643/7644・Entra ID/Okta PATCH 互換・同一トランザクション失効 |
| 自前マルチテナント IdP・MCP 保護 | `github.com/pangolin-framework/pangolin/modules/oidcserver` | 組み込み OIDC 認可サーバー |

### 3. HTTP・フロントエンド配信選定

| 構成 | 推奨パッケージ | 備考 |
|---|---|---|
| JSON API とマルチ方式バージョニング | `github.com/pangolin-framework/pangolin/transport/http`（`Endpoints`、`TypedQueryEndpoint`、`DecodeQuery`、`NewVersionedRouterWithConfig`） | `Path`/`Query`/`Header` 単一・併用、OpenAPI 3.1 DTO スキーマ自動生成 |
| 埋め込み SPA と CORS 制御 | `transport/http`（`NewSPAHandler`、`NewCORSMiddleware`） | Fail-closed Origin 許可リスト、`*` と `AllowCredentials` 併用禁止 |
| サーバー描画 HTML と CSRF 保護 | `transport/http/mvc`、`transport/http/pages`、`transport/http/views`、`NewCSRFProtector` | Session ID 紐付き HMAC（`security/keyring`） |
| 単方向ストリーム vs 双方向 Hub | `SSEEndpoint` vs `github.com/pangolin-framework/pangolin/modules/realtime` | SSE は Broker 不要、SignalR は NATS JetStream 連携 |

### 4. 状態・ワークフロー・協調選定

| 用途 | 推奨パッケージ | 備考 |
|---|---|---|
| 単一集約の状態遷移制御 | `github.com/pangolin-framework/pangolin/platform/statemachine` | 軽量ライフサイクル管理 |
| 永続化された多段階イベント待機・SLA | `github.com/pangolin-framework/pangolin/modules/workflow` | 長時間ワークフロー |
| サービス間イベント駆動 Saga | `github.com/pangolin-framework/pangolin/modules/processmanager` | 非同期補償トランザクション |
| 三態意思決定・静的型 CEL / DMN・時間条件ルール | `github.com/pangolin-framework/pangolin/modules/decisions`（`cel`、`ai`、`stateful`） | 純標準ライブラリ CGO ゼロ・3 DB SQL 変換・`modules/workflow/cel` 連携 |

### 5. 認可・外部動的権限選定（4 段階ラダー）

| シナリオ | 推奨パッケージ | 備考 |
|---|---|---|
| 外部システムがロール／権限を決定（Git / K8s / IAM） | `github.com/pangolin-framework/pangolin/security/scope/external` + `policy.RoleResolver` + `RoleTemplateStore` | 最優先。UOW 外プリフェッチ＋HMAC 署名で `*policy.GrantAuthorizer` を維持（`--preset scope --authority external`） |
| 動的属性・時間帯・決定テーブル認可 | `policy.RuleEvaluator`／`BatchRuleEvaluator` または `github.com/pangolin-framework/pangolin/modules/decisions/policy` | CEL/DMN ブリッジ。`Undetermined` は fail-closed |
| 単一行所有権・業務状態 | `policy.ResourcePolicy` | 二重権限 `*.update` / `*.update.any`（UOW 内のみ参照） |
| 外部 OAuth2（`id_token` 不要）とマシントークン | `github.com/pangolin-framework/pangolin/modules/externalcred` | 純標準ライブラリ S256 PKCE・`keyring.PurposeExternalCred`・ロック直列リフレッシュ |
| `policy.Registry` に表現できないレガシープロトコル（最終手段） | `external.ProviderConfig.CustomAuthorizeEscapeHatch` | `CustomAuthorizeReason` 必須。`CheckDelegation` と `Restrictions` を強制 |

---

## 9 ドメイン完全パッケージ一覧

| ドメイン | Go Import パス | 提供形態 | `MigrationsFor` | Scope 挙動 |
|---|---|---|---|---|
| **Kernel** | `github.com/pangolin-framework/pangolin/kernel/ambient` | コア内蔵 | なし | 不変コンテキストチェーン |
| **Kernel** | `github.com/pangolin-framework/pangolin/kernel/app` | コア内蔵 | なし | Host 起動・`WithUID`・`WithCache` |
| **Kernel** | `github.com/pangolin-framework/pangolin/kernel/cache` | コア内蔵 | なし | 統一キャッシュポート・Min-heap・リクエストメモ |
| **Kernel** | `github.com/pangolin-framework/pangolin/kernel/clock` | コア内蔵 | なし | 組み込み DI Singleton |
| **Kernel** | `github.com/pangolin-framework/pangolin/kernel/config` | コア内蔵 | なし | 5 層設定・並べ替え可能 `Builder`・`EnvSource`・マルチソース `SecretStore` |
| **Kernel** | `github.com/pangolin-framework/pangolin/kernel/config/oskeyring` | コア内蔵 | なし | 純 Go・CGO ゼロ OS キーリング `SecretStore` |
| **Kernel** | `github.com/pangolin-framework/pangolin/kernel/di` | コア内蔵 | なし | 明示的可視性 DI |
| **Kernel** | `github.com/pangolin-framework/pangolin/kernel/module` | コア内蔵 | なし | コンパイル時 DAG |
| **Kernel** | `github.com/pangolin-framework/pangolin/kernel/options` | コア内蔵 | なし | 型安全モジュールオプション |
| **Kernel** | `github.com/pangolin-framework/pangolin/kernel/runtime` | コア内蔵 | なし | `StartRoot`・グレースフル停止 |
| **Kernel** | `github.com/pangolin-framework/pangolin/kernel/uid` | コア内蔵 | なし | 任意 DI UUIDv7/v4・Fake |
| **Kernel** | `github.com/pangolin-framework/pangolin/kernel/vfs` | コア内蔵 | なし | リソースオーバーレイ |
| **Domain / App** | `github.com/pangolin-framework/pangolin/domain` | コア内蔵 | なし | 標準ライブラリのみの Mixin |
| **Domain / App** | `github.com/pangolin-framework/pangolin/application` | コア内蔵 | なし | `Runner`・トランザクション規約 |
| **Domain / App** | `github.com/pangolin-framework/pangolin/application/paging` | コア内蔵 | なし | 純標準ライブラリページング契約・束縛 Cursor・ゼロリフレクション DTO 変換 |
| **Persistence** | `github.com/pangolin-framework/pangolin/persistence/uow` | コア内蔵 | なし | `Required`/`RequiresNew`、匿名書込拒否 |
| **Persistence** | `github.com/pangolin-framework/pangolin/persistence/database` | コア内蔵 | なし | 方言中立・`RLSMode` 二態 |
| **Persistence** | `github.com/pangolin-framework/pangolin/persistence/datafilter` | コア内蔵 | なし | 必須 owner・論理削除フィルタ |
| **Persistence** | `github.com/pangolin-framework/pangolin/persistence/postgres` | コア内蔵 | なし | `enforced` / `app_only` 二態 |
| **Persistence** | `github.com/pangolin-framework/pangolin/persistence/mysql` | コア内蔵 | なし | アプリ層強制分離 |
| **Persistence** | `github.com/pangolin-framework/pangolin/persistence/sqlite` | コア内蔵 | なし | 純 Go・直列書込ロック |
| **Persistence** | `github.com/pangolin-framework/pangolin/persistence/migration` | コア内蔵 | あり（`ScopeMigrationsFor`） | Goose フィルタ・`ReconcilePostgresRLS` |
| **Persistence** | `github.com/pangolin-framework/pangolin/persistence/idempotency` | コア内蔵 | あり | 厳密 owner 冪等キー |
| **Persistence** | `github.com/pangolin-framework/pangolin/persistence/seed` | コア内蔵 | なし | 方言中立の冪等シード |
| **Persistence** | `github.com/pangolin-framework/pangolin/persistence/tenantdb` | コア内蔵 | あり | テナント別専用 DB ルーティング |
| **Persistence** | `github.com/pangolin-framework/pangolin/persistence/scopecatalog` | コア内蔵 | あり（PG 追加 `4960001`） | 開放型 `resource_scopes` カタログ操作 |
| **Persistence** | `github.com/pangolin-framework/pangolin/persistence/bob` | 独立サブモジュール | なし | 別途 `go get`（型安全 QueryMod + UOW／Filter 連携） |
| **Persistence** | `github.com/pangolin-framework/pangolin/persistence/ent` | 独立サブモジュール | なし | 別途 `go get`（Ent SQL Driver + UOW 連携） |
| **Security & Tenancy** | `github.com/pangolin-framework/pangolin/security/identity` | コア内蔵 | なし | 認証パイプライン・`KeyScopeConstraint`・匿名読取 |
| **Security & Tenancy** | `github.com/pangolin-framework/pangolin/security/authn` | コア内蔵 | なし | JWT 検証 |
| **Security & Tenancy** | `github.com/pangolin-framework/pangolin/security/keyring` | コア内蔵 | あり（`database` サブパッケージ） | 鍵ローテーション・失効 |
| **Security & Tenancy** | `github.com/pangolin-framework/pangolin/security/pii` | コア内蔵 | なし | AES-256-GCM 項目暗号化・HMAC ブラインドインデックス・監査付き復号 |
| **Security & Tenancy** | `github.com/pangolin-framework/pangolin/security/scope` | コア内蔵 | なし | カスタム／並列 DAG 階層 SPI |
| **Security & Tenancy** | `github.com/pangolin-framework/pangolin/security/scope/hierarchy` | コア内蔵 | あり（`4960003`） | 宣言的複数親／並列 Scope 階層 |
| **Security & Tenancy** | `github.com/pangolin-framework/pangolin/security/scope/external` | コア内蔵 | なし（任意 `RoleTemplateStore` `4980001`） | Mode C 外部権威・DB tx 非結合・HMAC スナップショット |
| **Security & Tenancy** | `github.com/pangolin-framework/pangolin/security/policy` | コア内蔵 | あり（`database` サブパッケージ、`4980001` 含む） | `GrantAuthorizer`・ロールテンプレート・動的 SPI・Deny 優先 |
| **Security & Tenancy** | `github.com/pangolin-framework/pangolin/modules/identity` | 任意モジュール | あり（`database` サブパッケージ、`4400001`–`4970006`） | アカウント・Argon2id・Session・Refresh リプレイ防止・TOTP |
| **Security & Tenancy** | `github.com/pangolin-framework/pangolin/modules/identity/webauthn` | 任意モジュール | あり（`4970004`） | 純標準ライブラリ WebAuthn / Passkeys（AAL3 MFA） |
| **Security & Tenancy** | `github.com/pangolin-framework/pangolin/modules/identity/oidc` | 独立サブモジュール | あり（`4400002`–`4920009`） | 別途 `go get`（OIDC Client・世代／`LinkID` フェンス） |
| **Security & Tenancy** | `github.com/pangolin-framework/pangolin/modules/oidcserver` | 独立サブモジュール | あり（`4940001`） | 別途 `go get`（ヘッドレス OpenID Provider・DCR／MCP） |
| **Security & Tenancy** | `github.com/pangolin-framework/pangolin/modules/apikey` | 任意モジュール | あり（`database` サブパッケージ、`4500001`–`4930001`） | 2 モード API Key・権限上限・ページング照会 |
| **Security & Tenancy** | `github.com/pangolin-framework/pangolin/modules/pubkeyauth` | 任意モジュール | あり（`database` サブパッケージ、`4900001`–`4910003`） | RFC 10027 公開鍵アウトオブバンド認証（`deviceauth` 後継） |
| **Security & Tenancy** | `github.com/pangolin-framework/pangolin/modules/accountimport` | 任意モジュール | なし | オフライン行単位原子的アカウント・資格情報インポート |
| **Security & Tenancy** | `github.com/pangolin-framework/pangolin/modules/scim` | 任意モジュール | あり（`4970005`） | RFC 7643/7644 プロビジョニング（`http` 含む） |
| **Security & Tenancy** | `github.com/pangolin-framework/pangolin/modules/externalcred` | 任意モジュール | あり（`database` サブパッケージ、`4980002`–`4980003`） | `id_token` 不要 S256 PKCE OAuth2・マシントークン・ロックリフレッシュ |
| **Security & Tenancy** | `github.com/pangolin-framework/pangolin/tenancy` | コア内蔵 | あり（`database` サブパッケージ） | テナント解決・単一テナント既定 |
| **Events & Realtime** | `github.com/pangolin-framework/pangolin/events/distributed` | コア内蔵 | なし | バージョン付き `Envelope` |
| **Events & Realtime** | `github.com/pangolin-framework/pangolin/events/local` | コア内蔵 | なし | プロセス内イベント |
| **Events & Realtime** | `github.com/pangolin-framework/pangolin/events/outbox` | コア内蔵 | なし | 信頼配送 Outbox |
| **Events & Realtime** | `github.com/pangolin-framework/pangolin/events/inbox` | コア内蔵 | なし | 冪等 Inbox |
| **Events & Realtime** | `github.com/pangolin-framework/pangolin/events/database` | コア内蔵 | あり | 3 DB Outbox / Inbox |
| **Events & Realtime** | `github.com/pangolin-framework/pangolin/events/http` | コア内蔵 | なし | DLQ 統計／一覧／再送 HTTP（`modules/*` 依存なし） |
| **Events & Realtime** | `github.com/pangolin-framework/pangolin/events/nats` | コア内蔵 | なし | NATS JetStream アダプタ |
| **Events & Realtime** | `github.com/pangolin-framework/pangolin/modules/realtime` | 任意モジュール | なし | SignalR リアルタイム Hub |
| **Transport & Outbound** | `github.com/pangolin-framework/pangolin/transport/http` | コア内蔵 | なし | CORS・CSRF・全モード版管理・SSE・ストリーム |
| **Transport & Outbound** | `github.com/pangolin-framework/pangolin/transport/http/mvc` | コア内蔵 | なし | 任意 MVC ルーティング・HTML Endpoint |
| **Transport & Outbound** | `github.com/pangolin-framework/pangolin/transport/http/pages` | コア内蔵 | なし | 任意ページ型ルーティング |
| **Transport & Outbound** | `github.com/pangolin-framework/pangolin/transport/http/views` | コア内蔵 | なし | 純標準ライブラリ分離 `html/template` エンジン |
| **Transport & Outbound** | `github.com/pangolin-framework/pangolin/transport/http/staticfiles` | コア内蔵 | なし | 純標準ライブラリ静的ファイルミドルウェア |
| **Transport & Outbound** | `github.com/pangolin-framework/pangolin/transport/http/webassets` | コア内蔵 | なし | モジュール Web リソース二層オーバーレイ |
| **Transport & Outbound** | `github.com/pangolin-framework/pangolin/transport/http/propagation` | コア内蔵 | なし | 署名付きコンテキスト伝播 |
| **Transport & Outbound** | `github.com/pangolin-framework/pangolin/transport/http/propagation/tokenexchange` | コア内蔵 | なし | RFC 8693 トークン交換 |
| **Transport & Outbound** | `github.com/pangolin-framework/pangolin/platform/httpclient` | コア内蔵 | なし | SSRF 保護・遮断器・冪等リトライ |
| **Platform Services** | `github.com/pangolin-framework/pangolin/platform/audit` | コア内蔵 | あり | 必須監査・ハッシュチェーン |
| **Platform Services** | `github.com/pangolin-framework/pangolin/platform/settings` | コア内蔵 | あり（`database` サブパッケージ） | 動的 N 階層設定 |
| **Platform Services** | `github.com/pangolin-framework/pangolin/platform/features` | コア内蔵 | あり（`database` サブパッケージ） | エディション・上限交差 |
| **Platform Services** | `github.com/pangolin-framework/pangolin/platform/cache` | コア内蔵 | なし | メモリキャッシュ |
| **Platform Services** | `github.com/pangolin-framework/pangolin/platform/cache/redis` | 独立サブモジュール | なし | 別途 `go get`（`go-redis/v9` Lua キャッシュ／ロック／レート制限隔離） |
| **Platform Services** | `github.com/pangolin-framework/pangolin/platform/lock` | コア内蔵 | なし | 分散ロック・Fencing Token |
| **Platform Services** | `github.com/pangolin-framework/pangolin/platform/ratelimit` | コア内蔵 | なし | `DimensionScope`・親層集計上限 |
| **Platform Services** | `github.com/pangolin-framework/pangolin/platform/i18n` | コア内蔵 | あり（`database` サブパッケージ） | 多言語・テナントタイムゾーン |
| **Platform Services** | `github.com/pangolin-framework/pangolin/platform/blob` | コア内蔵 | あり（`database` サブパッケージ） | オブジェクト保存・孤児 GC |
| **Platform Services** | `github.com/pangolin-framework/pangolin/platform/blob/s3` | 独立サブモジュール | なし | 別途 `go get`（`aws-sdk-go-v2/service/s3` 隔離） |
| **Platform Services** | `github.com/pangolin-framework/pangolin/platform/definitions` | コア内蔵 | あり（`database` サブパッケージ） | 動的定義 |
| **Platform Services** | `github.com/pangolin-framework/pangolin/platform/jobs` | コア内蔵 | あり（`database` サブパッケージ） | 5 フィールド Cron |
| **Platform Services** | `github.com/pangolin-framework/pangolin/platform/jobs/http` | コア内蔵 | なし | Jobs・Cron 制御 HTTP（`uow.ReadWrite` 監査） |
| **Platform Services** | `github.com/pangolin-framework/pangolin/platform/mail` | コア内蔵 | なし | 中立メッセージ／転送契約・`TransportFactory`・`NullMailer`・`MemoryMailer`（旧 `SMTPMailer`／`Renderer` は `Deprecated`） |
| **Platform Services** | `github.com/pangolin-framework/pangolin/platform/mail/gomail` | 独立サブモジュール | なし | 別途 `go get`（`github.com/wneessen/go-mail` 隔離・サードパーティ型非漏洩） |
| **Platform Services** | `github.com/pangolin-framework/pangolin/platform/mailtemplate` | コア内蔵 | なし | `Subject`／自動エスケープ HTML／Text／`standard.layout`・`kernel/vfs`＋`platform/i18n`・AST 検証 |
| **Platform Services** | `github.com/pangolin-framework/pangolin/platform/statemachine` | コア内蔵 | あり（`database` サブパッケージ、`4800001`） | 集約ステートマシンと遷移履歴 |
| **Platform Services** | `github.com/pangolin-framework/pangolin/platform/tabular` | コア内蔵 | なし | 依存ゼロ CSV ストリーム・数式インジェクション防御 |
| **Platform Services** | `github.com/pangolin-framework/pangolin/platform/tabular/excel` | サブモジュール | なし | 別途 `go get`（`excelize/v2` `.xlsx` 隔離） |
| **Platform Services** | `github.com/pangolin-framework/pangolin/platform/sequence` | コア内蔵 | あり | 採番カウンター |
| **Business Modules** | `github.com/pangolin-framework/pangolin/modules/organization` | 任意モジュール | あり | 企業／組織多層ガバナンス |
| **Business Modules** | `github.com/pangolin-framework/pangolin/modules/serialnumber` | 任意モジュール | なし | 混合基数オドメーター発番（`platform/settings` 利用、`http` 含む） |
| **Business Modules** | `github.com/pangolin-framework/pangolin/modules/webhook` | 任意モジュール | あり | Outbound Webhook + SSRF |
| **Business Modules** | `github.com/pangolin-framework/pangolin/modules/sharelink` | 任意モジュール | あり | 期限付き共有リンク（v2 短縮コード `4960006` 含む） |
| **Business Modules** | `github.com/pangolin-framework/pangolin/modules/objecttags` | 任意モジュール | あり | 多相タグ（`object_id` は `string`） |
| **Business Modules** | `github.com/pangolin-framework/pangolin/modules/objectmetadata` | 任意モジュール | あり（`4960004`） | 非侵襲外部メタデータ |
| **Business Modules** | `github.com/pangolin-framework/pangolin/modules/objectlocking` | 任意モジュール | あり（`4960005`） | WebDAV 風チェックアウトロック |
| **Business Modules** | `github.com/pangolin-framework/pangolin/modules/objectversioning` | 任意モジュール | あり | 多相バージョン履歴 |
| **Business Modules** | `github.com/pangolin-framework/pangolin/modules/notification` | 任意モジュール | あり（`4960007`） | 受信トレイ・必須セキュリティ通知 |
| **Business Modules** | `github.com/pangolin-framework/pangolin/modules/mail` | 任意モジュール | あり（`4990001`） | 12 件の暗号化／非ユーザー層 `mail.*` 設定・`platform/jobs` キュー・`/mail/*` HTTP |
| **Business Modules** | `github.com/pangolin-framework/pangolin/modules/mailtemplate` | 任意モジュール | あり（`4990002`） | スコープ別 DB 上書き・`kernel/cache` エポック無効化・CAS 試描画・`/mail-templates/*` HTTP |
| **Business Modules** | `github.com/pangolin-framework/pangolin/modules/filemanagement` | 任意モジュール | あり（`4960008`） | 仮想ディレクトリ・クォータ予約 |
| **Business Modules** | `github.com/pangolin-framework/pangolin/modules/workflow` | 任意モジュール | あり | 永続ワークフロー・動的 JSON 定義（`4960009`） |
| **Business Modules** | `github.com/pangolin-framework/pangolin/modules/approval` | 任意モジュール | あり（`4960010`） | 承認ガバナンス・自己承認防止・スナップショット検証 |
| **Business Modules** | `github.com/pangolin-framework/pangolin/modules/tenantmanagement` | 任意モジュール | あり（`4960011`） | Host 専用テナント管理・暗号化 DSN（`http` 含む） |
| **Business Modules** | `github.com/pangolin-framework/pangolin/modules/processmanager` | 任意モジュール | あり | イベント駆動 Saga |
| **Business Modules** | `github.com/pangolin-framework/pangolin/modules/decisions` | 任意モジュール | あり（`4970001`） | 三態意思決定コア・`MinConfidence`・マスク済みログ |
| **Business Modules** | `github.com/pangolin-framework/pangolin/modules/decisions/cel` | 任意モジュール | あり（`4970002`） | 純標準ライブラリ CEL / DMN / DAG・SQL 変換 |
| **Business Modules** | `github.com/pangolin-framework/pangolin/modules/decisions/stateful` | 任意モジュール | あり（`4970003`） | 8 種時間条件ルール・2 段階グループロック再計算 |
| **Business Modules** | `github.com/pangolin-framework/pangolin/modules/decisions/policy` | ブリッジ | なし | `policy.BatchRuleEvaluator` へのブリッジ（`RestrictOnly`） |
| **Business Modules** | `github.com/pangolin-framework/pangolin/modules/workflow/cel` | ブリッジ | なし | 動的ワークフロー分岐 CEL 条件連携 |
| **AI & MCP** | `github.com/pangolin-framework/pangolin/modules/ai` | 任意モジュール | なし | AI モデル契約 |
| **AI & MCP** | `github.com/pangolin-framework/pangolin/modules/ai/openai` | 独立サブモジュール | なし | 別途 `go get`（OpenAI Responses API アダプタ・SDK 非漏洩） |
| **AI & MCP** | `github.com/pangolin-framework/pangolin/modules/aitools` | 任意モジュール | なし | 認可制御付きツール実行 |
| **AI & MCP** | `github.com/pangolin-framework/pangolin/modules/aiagent` | 任意モジュール | なし | Agent ランタイム |
| **AI & MCP** | `github.com/pangolin-framework/pangolin/modules/aiworkspace` | 任意モジュール | あり | 動的 Scope 祖先チェーン解決 |
| **AI & MCP** | `github.com/pangolin-framework/pangolin/modules/decisions/ai` | ブリッジ | なし | 固定モデル AI 意思決定・一括構造化出力 |
| **AI & MCP** | `github.com/pangolin-framework/pangolin/modules/mcp` | サブモジュール | なし | 別途 `go get`、`ScopeModeMultiScope` |
| **Testing & Guardrails** | `github.com/pangolin-framework/pangolin/pangolintest` | コア内蔵 | なし | 公開統合テストハーネス（SQLite/Goose） |
| **Testing & Guardrails** | `github.com/pangolin-framework/pangolin/tools/archguard` | コア内蔵 | なし | 静的ガードレール・AI 鉄籠 |
| **Testing & Guardrails** | `github.com/pangolin-framework/pangolin/tools/vogen` | コア内蔵 | なし | バージョン付き Value Object コーデック生成器（`pangolin vo`） |
| **Testing & Guardrails** | `github.com/pangolin-framework/pangolin/observability` | コア内蔵 | なし | OpenTelemetry・`TraceParent` |
| **Testing & Guardrails** | `github.com/pangolin-framework/pangolin/cmd/pangolin` | CLI | なし | `new`・`module add --preset service\|crud\|scope`・`check`・`secrets`・`vo`・`middleware-check`・`migrate reconcile-rls` |
