---
title: panGOlin ユーザーガイド
slug: /
description: Go エンジニア向けのモジュラーアプリケーションフレームワーク入門ガイド：メンタルモデルの構築、境界設計の理解、そしてプロジェクトへの段階的な導入を解説します。
---

**panGOlin** は、中〜大規模な **Go アプリケーション** 向けに設計されたモジュラーアプリケーションフレームワークです。まずは「**モジュラーモノリス（Modular Monolith）**」として堅牢にリリースしつつ、明確なインターフェース契約、トランザクション境界、マルチテナント分離、そして信頼性の高いイベント機構によって、将来のサービス分割に向けた柔軟性を維持できます。

基本的な Go（struct、interface、`context.Context`、`error` ハンドリング）は書けるものの、機能の増加とともにプロジェクトがグローバル変数、いたるところに引き回される `*sql.Tx`、無秩序な import の絡み合ったコードベースへ肥大化するのを防ぎたい——このガイドはまさにそんな開発者のために書かれています。

---

## panGOlin はどのような課題を解決するのか？

フレームワークによる制約のない Go プロジェクトでは、チーム規模や業務要件の拡大に伴って共通の課題が表面化しがちです。panGOlin は明確かつ検証可能な仕組みでそれぞれを解決します：

| プロジェクト成長に伴う課題 | panGOlin のアプローチ | 学習の入口 |
|---|---|---|
| `main.go` が肥大化し、モジュール同士が循環 import し、起動・停止順序が破綻する | **Module DAG とライフサイクル**：コンパイル時にモジュール依存関係を宣言し、自動トポロジカルソートで起動、逆順でグレースフルシャットダウン | [最初のアプリケーション](getting-started/quickstart.mdx) → [機能モジュール](fundamentals/modules.md) |
| サービス同士が直接 `New` し合ってテスト困難になり、グローバル変数に状態が混入する | **コンストラクタ DI と可視性境界**：未 Export のサービスは他モジュールから不可視。Singleton / Transient / Operation の各ライフタイムに対応 | [依存性注入 (DI)](fundamentals/dependency-injection.mdx) |
| ローカル・テスト・本番設定が散在し、起動後に環境変数の不足に気づく | **階層化設定と起動時バリデーション**：`デフォルト < ファイル < 環境変数 < CLI` の優先順位で、必須設定が欠けていれば起動前に即時失敗 | [アプリケーション設定](fundamentals/configuration.mdx) |
| サービス間呼び出しで `*sql.Tx` を引き回し、子サービスのエラー握りつぶしで中途半端なコミットが起きる | **Unit of Work (UOW) と高レベル Façade**：`application.CommandResult` / `Within` がトランザクションのライフサイクルを排他管理し、`Required` / `RequiresNew` に対応 | [トランザクションと UOW](data/unit-of-work.md) |
| ビジネスロジックが特定の DB ドライバに密結合し、DB 変更やテストのコストが高騰する | **中立データアクセス Port**：`persistence/database` に統一し、PostgreSQL / MySQL / SQLite アダプタを選択可能 | [中立データアクセスと DB 選択](data/database.md) |
| マルチテナント SaaS で `WHERE tenant_id = ?` の書き漏れやリクエストヘッダによるなりすましが起きる | **信頼できる Context + 認可 + DB RLS の二重防御**：認証検証、Tenant / Scope 解決、明示的 Deny 優先、および PostgreSQL RLS | [拡張可能な認証](security/authentication.md) → [マルチテナント](security/multi-tenancy.md) |
| DB 書き込み後に直接メッセージ送信し、「DB はロールバックされたのにイベントだけ送信済み」になる | **Local Event + Outbox / Inbox**：イベントを業務書き込みと同一トランザクションで保存し、バックグラウンド Worker が確実に配信・重複排除 | [イベント形式](events/integration-events.mdx) → [信頼性の高い配信](events/reliable-delivery.md) |
| 顧客・組織・ユーザー単位で設定やクォータ、キャッシュを切り替えたいが、テナント間汚染が怖い | **階層化 Settings・Features・Scoped Cache**：5〜7 層の継承解決、Feature による権限昇格の禁止、キャッシュキーへの完全な Scope 付与 | [階層化設定と Features](platform/settings.mdx) → [キャッシュ](platform/cache.md) |
| 新規プロジェクトのたびに数百行の起動ワイヤリングや設定ファイルを手動コピーしている | **pangolin CLI**：認証・DB・テナント分離を備えた独立プロジェクトを一発生成し、モジュール雛形追加や診断もサポート | [CLI で自分の Bookstore を作る](tutorials/generated-bookstore.md) |

---

## はじめて導入する方向けの推奨学習ルート

以下の 4 段階に沿って進めることをおすすめします。**ステップ 1〜3 は Go と Git のみで動作し、Docker やデータベースは不要です**：

```text
[ステージ 1：外部サービスなしでスタート（約 20 分）]
  1. インストールとプロジェクト作成 ──▶ 2. 最初のアプリ (hello) ──▶ 3. アーキテクチャ概要の把握
          │
          ▼
[ステージ 2：コアの組み立てを習得（約 30 分）]
  4. 設定可能な挨拶サービス ──▶ 5. 機能モジュールと DI（マルチモジュール Contract 例含む）
          │
          ▼
[ステージ 3：実データベースとセキュリティフローを体験（要 Docker）]
  6. Bookstore フル API ──▶ 7. トランザクション伝播の実験 (Required vs RequiresNew)
          │
          ▼
[ステージ 4：実プロジェクトへの導入]
  8. CLI で独立プロジェクトを生成 ──▶ 9. 必要に応じてデータアクセス、マルチテナント、イベント、ジョブを深掘り
```

1. **[インストールとプロジェクト作成](getting-started/installation.md)**：独立した `hello-pangolin` Go プロジェクトを作成し、`panGOlin v0.10.0` パッケージを導入します。
2. **[最初のアプリケーション](getting-started/quickstart.mdx)**：最初のモジュールを記述し、`app.Run` で起動とグレースフルシャットダウンを確認します。
3. **[アプリケーションの構成（アーキテクチャ概要）](concepts/architecture.md)**：レイヤ責務、起動ライフサイクル、単一リクエストパイプラインの全体像を把握します。v0.9.0 からは[エンティティ](domain/entity.md)と[値オブジェクト](domain/value-objects.md)から始め、[集約ルート](domain/aggregate-root.md)によるルールの管理、[ドメインサービス](domain/domain-service.md)による割引計算、[リポジトリ](domain/repository.md)による注文の保存、[ドメインイベント](domain/domain-event.md)による結果の伝達を学べます。最後に[書店の会計](domain/checkout.mdx)で六つの概念を HTTP API にまとめます。
4. **[設定可能な挨拶サービスの構築](tutorials/greeting-application.mdx)**：コンストラクタ DI 登録、設定デフォルト値、環境変数での上書きを組み合わせます。
5. **[Bookstore チュートリアル](tutorials/bookstore.md)**：実際の PostgreSQL、NATS、デモ IdP を起動し、トランザクション、クロステナント 403 ブロック、バックグラウンドイベント投影を体験します。
6. **[CLI で自分の Bookstore を作る](tutorials/generated-bookstore.md)**：`pangolin` CLI を使ってそのまま開発できる独立プロジェクトのスケルトンを生成します。

> **2 種類の Bookstore サンプルの違いについて**：チュートリアルを進める際は以下の違いにご注意ください——
> - **リポジトリ同梱サンプル**（`examples/bookstore`、[Bookstore チュートリアル](tutorials/bookstore.md)）：書籍作成時に **HTTP 201** を返し、レスポンス JSON に `version` フィールドが含まれ、独立したイベント Worker が付属します。
> - **CLI 生成の独立プロジェクト**（[CLI で自分の Bookstore を作る](tutorials/generated-bookstore.md)）：作成・取得ともに **HTTP 200** を返し、レスポンス項目は `id` と `title` のみのシンプルな構成で、新規プロジェクトのクリーンな出発点に適しています。

基礎をすでに把握しており、特定機能のサンプルだけをすぐ実行したい場合は **[パッケージサンプル一覧](samples/index.md)** に直接お進みください。

---

## 本バージョン（v0.10.0）のサポート状況

このドキュメントは **panGOlin Framework v0.10.0** 正式リリースに対応しています（リリース済みの `v0.9.2`、`v0.9.1`、`v0.8.5`、`v0.8.3`、`v0.8.2`、`v0.8.1`、`v0.7.1`、`v0.6.0`、`v0.5.1`、`v0.4.0`、`v0.3.0`、`v0.2.0`、`v0.1.0` ドキュメントは上部バージョンメニューの **`v0.9.2`**／**`v0.9.1`**／**`v0.8.5`**／**`v0.8.3`**／**`v0.8.2`**／**`v0.8.1`**／**`v0.7.1`**／**`v0.6.0`**／**`v0.5.1`**／**`v0.4.0`**／**`v0.3.0`**／**`v0.2.0`**／**`v0.1.0`** に凍結保存されています。`v0.7.0` と `v0.9.0` は `retract` され、それぞれ `v0.7.1` と `v0.9.1` 以降のリリースに置き換えられました）。

- **v0.1.0 基盤機能**：Root モジュール組み立てとコンストラクタ DI、階層化設定とグレースフルシャットダウン、UOW（`Required` / `RequiresNew`）および高レベル `CommandResult` / `QueryResult`、PostgreSQL / MySQL / SQLite 中立データアクセス、拡張可能な認証とマルチテナント / オプションの組織ガバナンス、Local Event と Outbox / Inbox 信頼配信、永続バックグラウンドジョブ（Jobs）とキャパシティバックプレッシャー、OpenTelemetry 可観測性とヘルスチェック、階層化 Settings / Features / Scoped Cache、オプションの SignalR リアルタイム通信、および `pangolin` CLI。
- **v0.2.0 の新機能**：[モジュールリソースオーバーレイ（`kernel/vfs`）](fundamentals/vfs.md)、[`kernel/config` 環境変数命名スタイル（`EnvSource`）](fundamentals/configuration.mdx)、[Entity-First と設定駆動の DB 可搬性](data/entity-first.md)、[型安全な DataFilter とクエリ構築](data/data-filtering-and-queries.md)、[オプションの `persistence/bob` Adapter](data/bob-adapter.md)、[データシーディング（`persistence/seed`）と `pangolin seed`](data/seeding.md)、[アーキテクチャガードレール（`tools/archguard`）とアンチパターン](reference/archguard-and-anti-patterns.md)、および多言語ドキュメント（`zh-Hant` / `en` / `ja-JP`）。
- **v0.3.0 の新機能と `v0.2.0` 不具合修正**：[組み込み認証モジュール概要](security/auth-modules/overview.md)（[アカウントとログイン](security/auth-modules/accounts.md)、[OIDC](security/auth-modules/oidc.md)、[API Key](security/auth-modules/api-keys.md)、[デバイス鍵](security/auth-modules/device-login.md)）、[永続キーリング（`security/keyring`）](security/keyring.md)、[シングルテナント設定](security/single-tenant.md)、[権限定義レジストリとカスタムロール](security/authorization.mdx)、[暗号化永続設定と設定ロック](platform/settings.mdx)、[HTTP セキュリティ強化](security/http-hardening.md)と[組み込み SPA](security/spa-hosting.md)、[API バージョニングと OpenAPI](security/api-versioning.md)、および [18 件の `v0.2.0` 監査不具合修正（`PGL-001`–`PGL-018`）とアップグレードガイド](reference/upgrading.md)。
- **v0.4.0 の新機能（分散インフラと SaaS 運用）**：[Typed / Batch / Ephemeral キャッシュ](platform/cache.md)と[独立 `platform/cache/redis` サブモジュール](platform/redis-adapter.md)、[分散ロック（Memory / PG Advisory Lock / Redis Lua + Fencing Token）](platform/distributed-locks-and-redis.md)、[多次元レート制限とログイン総当たり防御](platform/rate-limiting.md)、[実行時 i18n（VFS + DB 上書き + `archguard` 静的キー検査）とテナントタイムゾーン](platform/i18n-and-timezones.md)、[エディション／プラン管理](platform/editions-and-quotas.md)、[Blob コンテナストレージ（Local + 独立 `platform/blob/s3` + クォータと孤立ファイル GC）](platform/blob-storage.md)、[監査 SHA-256 ハッシュチェーン／検証後アーカイブ／クエリエクスポート](platform/audit-logging.md)と[標準ライブラリ 5 フィールド Cron](platform/jobs.md)、および [Outgoing Webhooks（SSRF 防御／署名鍵ローテーション）](platform/webhooks-and-sharelinks.md)と[制限付き共有リンク（Share Links）](security/share-links.md)。
- **v0.5.0 の新機能（業務ドキュメント・ワークフロー・マルチサービス展開）**：[宣言的ステートマシンと 3 DB 遷移履歴（`platform/statemachine`）](platform/state-machine.md)、[3 DB アトミック採番とオドメーター発番（`platform/sequence` + `modules/serialnumber`、`OverflowTiers` 対応）](platform/serial-numbers.md)、[オブジェクトタグと独立 ShareLink ブリッジ（`modules/objecttags`）](modules/object-tags.md)、[オブジェクトバージョン管理・正規化重複排除・Blob 上書き保持ブリッジ（`modules/objectversioning`）](modules/object-versioning.md)、[DB 駆動ワークフローエンジン（`modules/workflow`）](modules/workflow-and-saga.md)と[イベント駆動 Saga（`modules/processmanager`）](modules/process-manager-saga.md)、および [署名付き Context 伝播](security/http-propagation.md)・[動的定義ストア](platform/dynamic-definitions.md)・[Per-Tenant DB ルーティング](platform/multi-service-and-tenant-db.md)・[エンティティ拡張（`ExtraProperties`）](domain/extra-properties.md)。
- **v0.6.0 の新機能（公開鍵アウトオブバンド認証の標準化と監査 4 層拡張）**：[公開鍵アウトオブバンド登録とチャレンジ・レスポンス認証（`modules/pubkeyauth`、RFC 10027 Section 6.1.16 準拠・非推奨化された `modules/deviceauth` の後継）](security/auth-modules/pubkey-auth.md)、および [`platform/audit`・`platform/audit/http` の 4 層直交拡張（`domain.ExtraProperties`・機密キー防御・3DB 共通 B-Tree `record_attributes`・複数アクション／Keyset カーソル・プラガブルハッシュチェーン）](platform/audit-logging.md)。
- **v0.7.0 の新機能と修正（全ストア UOW 統一、エンタープライズ認証・認可・API Key とオフライン監査検証）**：OIDC `RequireApproval` 時の `ExternalLink` 未保存修正、パスワード変更時の保持セッション版数同期修正、6 つの DB ストア（`identity`／`oidc`／`pubkeyauth`／`apikey`／`keyring`／`settings`）の `persistence/uow` 統一を実施。さらに [任意 Email・アカウントライフサイクル・動的 TTL／アイドルタイムアウト](security/auth-modules/accounts.md)、[社内閉域網／自己署名 CA OIDC・差し替え可能 `StateStore`](security/auth-modules/oidc.md)、[ロール名逆引き・一括集計・カスケード削除](security/authorization.mdx)、[公開鍵失効メタデータ・Base64 互換](security/auth-modules/pubkey-auth.md)、[標準 Base62 API Key プレフィックス設定連動・失効理由](security/auth-modules/api-keys.md)、および [監査アーカイブドライランとオフラインハッシュチェーン端対端検証](platform/audit-logging.md) を追加。
- **v0.7.1 統一 DI クロックと静的迂回防止ガードレール（`v0.7.0` を `retract`・置換）**：依存ゼロの [`kernel/clock` 統一 DI クロックとホスト組み込み自動注入](fundamentals/clock.md)（全 47 コンポーネント移行＋23 箇所の SQL `now()` パラメータ化）、[`tools/archguard` の 5 つのクロック迂回防止ルールとネストサブモジュール自動検出](reference/archguard-and-anti-patterns.md)、および [ルート／サブモジュールの `retract v0.7.0` と 2 段階リリース pre-push ハードロック](reference/upgrading.md) を追加（新規 DB マイグレーションなし）。
- **v0.8.0 セキュリティ・並行フェンス・回帰防止の全面強化**：[Creator-bound API Key と安定した Policy 合成・ワーカー再検証（`4920001`）](security/auth-modules/api-keys.md)、[OIDC 信頼世代／設定 Revision／Incarnation／インスタンス単位 `LinkID` フェンスと多ソースロール所有権（`4920004`–`4920006`、`4920008`–`4920009`）](security/auth-modules/oidc.md)、[Blob ハードクォータ台帳／ハードアップロードリース／遅延書き込み tombstone と ObjectVersioning のトランザクション tombstone 削除（`4920002`–`4920003`）](platform/blob-storage.md)、`security/policy/database` 全操作の PostgreSQL `FORCE RLS` 対応と `postgres.ValidateAppRole` 起動時ロール検査（`4920007`）、および [アップグレード・破壊的変更ガイド](reference/upgrading.md) を提供。
- **v0.8.1 パッチリリース（新規依存・新規マイグレーションなし）**：[`modules/identity` のスライディングアイドルタイムアウト排他期限（`now >= LastSeenAt + IdleTimeout`）および全検証通過後のみの `TouchSession` 実行を修正](security/auth-modules/accounts.md)、[`modules/identity/oidc` の `IssuerURL` 末尾スラッシュ保持（OpenID Connect Discovery 1.0 §4.3 厳密一致）を修正](security/auth-modules/oidc.md)、および `pangolin new` 雛形 `README.md` への CLI バージョン出力と 3 言語ドキュメント同期を実施。
- **v0.8.2 実プロダクト導入フィードバック対応・行ロック／ページング強化リリース（新規依存なし・追加インデックス `4930001`）**：[`persistence/migration` の名前空間を跨ぐバックフィル既定有効化（`WithAllowOutOfOrder(true)`）と `CheckModulesCompatibility` 完全性検査](data/migrations.md)、[`application.Runner` の UOW 内認可タイミング既定化（`AuthzTimingInUOW`）](security/authorization.mdx)、[3DB 中立の行ロック `RowLock`・誠実な機能フラグ・PostgreSQL トランザクション `AdvisoryXactLock`](data/database.md)、[`modules/apikey` のカーソル／Offset ページング（`ListPage`／`ListByCreatorPage`＋`4930001` 複合インデックス）](security/auth-modules/api-keys.md)、および [`modules/identity/oidc` の厳密な `ValidateSubject` 検証（暗黙 `TrimSpace` 廃止）](security/auth-modules/oidc.md) を追加。
- **v0.8.3 組織モジュールの修正**　既存の MySQL 環境に Organization または Jobs を追加する際の外部キーエラーと、PostgreSQL の読み取り専用ロールの権限不足を修正しました。[アップグレード手順](reference/upgrading.md)をご確認ください。
- **v0.8.5** では[有効な権限一覧](security/authorization.mdx)に組織の制限が反映されるようになりました。
- **v0.9.0 の新機能**：[Nested UOW と不変値オブジェクト（ADR22）](data/value-objects.md)、[オプションのヘッドレス OIDC Server サブモジュール（`modules/oidcserver`、`4940001`）](security/auth-modules/oidcserver.md)、[オプションの `kernel/options` と `transport/http.Application` ミドルウェア（ADR24）](security/http-middleware.md)、[オプションの MVC／Pages／静的ファイル／分離テンプレート／Web リソース（ADR25）](security/web-resources-mvc-pages.md)、[4 層分離 AI Agent／ツール／Workspace／マルチ組織 MCP（`4950001`–`4950003`）](ai/index.md)、`persistence/ent` サブモジュール、および `modules/identity` 大文字小文字区別ユーザー名ポリシー（`4930002`）・原子的ログイン Session／Refresh・`modules/accountimport`・委任 API Key 上限監査・HTTP Quiesce 503／`BeforeCancel` を提供します。
- **v0.9.1 モジュール取得修正と実 `go get` CI ゲート（`v0.9.0` を `retract`・置換）**：Go モジュール zip 生成で許可されない読点（`、`）を含んでいた `design/` 配下 2 ファイルを改名して `go get @v0.9.0` が失敗する不具合を修正し、ルートおよび全 8 公開サブモジュールで `retract v0.9.0` を宣言するとともに、CI・pre-push・リリースワークフローに実際の `go get` によるエンドツーエンド検証ゲートを追加しました（新規依存・新規 DB マイグレーションなし。[アップグレードガイド](reference/upgrading.md)を参照）。
- **v0.9.2 公開鍵認証の所有者アカウント活性チェック修正（新規依存・新規マイグレーションなし）**：停止・非アクティブアカウントが `modules/pubkeyauth` のデバイス鍵で認証やチャレンジ／登録／ローテーションを通過できてしまう不具合を修正しました（非推奨化された `modules/deviceauth` は対象外）。`Config.Accounts` を fail-closed 必須化（`*identity.Service` をそのまま指定でき、任意の `Config.Membership` と明示的な `WithoutAccountCheck()` も提供）し、`RevokeOwnerKeys` と `authorizeUserScope` 厳格化を追加しています（[公開鍵認証ガイド](security/auth-modules/pubkey-auth.md)・[アップグレードガイド](reference/upgrading.md)を参照）。
- **v0.10.0 AI ガードレール・公開テストハーネス・カスタム Scope DAG・PG RLS 2 モード・ネットワーク境界強化（新規依存・新規マイグレーションなし）**：[機能・パッケージ選定ガイド](getting-started/capability-catalog.md)（`llms.txt` 先頭に組み込み）、[任意の DI UUID（`kernel/uid`）](fundamentals/uid.md)、[PostgreSQL RLS 2 モード（`enforced`/`app_only`）と双方向 `reconcile-rls`](data/postgresql.md)、[カスタム／並列 DAG Scope 階層 SPI と脱ハードコード](security/resource-scopes.md)、[公開統合テストハーネス（`pangolintest`）](reference/testing-harness.md)、[`CORS`／`CSRF`／`SSEEndpoint`／ストリーミング送受信](security/http-middleware.md)、[全モード API バージョニング（`Path`/`Query`/`Header`）](security/api-versioning.md)、[`platform/httpclient` SSRF／サーキットブレーカーと RFC 8693 トークン交換](security/http-propagation.md)、[`tools/archguard` アプリ鉄籠モードと `pangolin check`](reference/archguard-and-anti-patterns.md)、および [`pangolin module add --preset crud`・`modules/books/` 雛形](reference/cli.md) を追加しました（`v0.9.2` 修正をすべて包含。[アップグレードガイド](reference/upgrading.md)を参照）。
- **利用境界**：公開ドキュメントでは現バージョンで実際に動作し検証済みの機能のみを案内しています。本番プロジェクトへ導入する前に、必ず **[機能互換性とサポート境界](reference/compatibility.md)** で各データベースやモジュールの対応範囲をご確認ください。

---

## 設計上の着想と謝辞

panGOlin Framework は独立してメンテナンスされている Go モジュラーアプリケーションフレームワークです。モジュラーモノリスのレイヤ分割、Unit of Work、マルチテナントおよびリソース Scope 分離、階層化設定・機能フラグ、ならびにドキュメント構成などの設計において、[ABP Framework](https://abp.io/) をはじめとするオープンソースのエンタープライズフレームワークの設計思想から多くを学んでおり、ここに謝意を表します。

## ライセンス

panGOlin Framework は **Apache License, Version 2.0** のもとで公開されています（詳細はリポジトリルートの `LICENSE` および `NOTICE` を参照してください）。`pangolin` CLI で生成された業務アプリケーションコードのライセンスはユーザーが自由に決定できますが、同梱される `framework/` パッケージのソースコードには引き続き Apache-2.0 とその帰属表示が適用されます。
