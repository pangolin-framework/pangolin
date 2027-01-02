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
| チーム拡大や AI コーディングエージェント活用に伴うアーキテクチャ逸脱、UOW／権限の迂回、シャドーパッケージ乱立 | **静的アーキテクチャガードレールと AI コンテキスト供給**：`tools/archguard` と外部ゲート `pangolin check`（`archguard_test.go` 改ざん検知・ゼロエスケープ予算を含む）がテスト／コミット前に設計・データ境界違反を遮断。`pangolin new` は 4 種の AI ルールファイル（`AGENTS.md`／`CLAUDE.md`／Copilot／Cursor）を同梱し、`llms.txt` と `pangolintest` で修正ループを形成 | [ArchGuard とアンチパターン](reference/archguard-and-anti-patterns.md) → [機能・パッケージ選定ガイド](getting-started/capability-catalog.md) |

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

1. **[インストールとプロジェクト作成](getting-started/installation.md)**：独立した `hello-pangolin` Go プロジェクトを作成し、`panGOlin v0.11.1` パッケージを導入します。
2. **[最初のアプリケーション](getting-started/quickstart.mdx)**：最初のモジュールを記述し、`app.Run` で起動とグレースフルシャットダウンを確認します。
3. **[アプリケーションの構成（アーキテクチャ概要）](concepts/architecture.md)**：レイヤ責務、起動ライフサイクル、単一リクエストパイプラインの全体像を把握します。v0.9.0 からは[エンティティ](domain/entity.md)と[値オブジェクト](domain/value-objects.md)から始め、[集約ルート](domain/aggregate-root.md)によるルールの管理、[ドメインサービス](domain/domain-service.md)による割引計算、[リポジトリ](domain/repository.md)による注文の保存、[ドメインイベント](domain/domain-event.md)による結果の伝達を学べます。最後に[書店の会計](domain/checkout.mdx)で六つの概念を HTTP API にまとめます。
4. **[設定可能な挨拶サービスの構築](tutorials/greeting-application.mdx)**：コンストラクタ DI 登録、設定デフォルト値、環境変数での上書きを組み合わせます。
5. **[Bookstore チュートリアル](tutorials/bookstore.md)**：実際の PostgreSQL、NATS、デモ IdP を起動し、トランザクション、クロステナント 403 ブロック、バックグラウンドイベント投影を体験します。
6. **[CLI で自分の Bookstore を作る](tutorials/generated-bookstore.md)**：`pangolin` CLI を使ってそのまま開発できる独立プロジェクトのスケルトンを生成します。
7. **[ArchGuard とアンチパターン](reference/archguard-and-anti-patterns.md)／[機能・パッケージ選定ガイド](getting-started/capability-catalog.md)**：`tools/archguard`、`pangolin check`、同梱の AI ルールファイルがレイヤ・UOW・権限境界をどう保護するかを確認します。AI エージェントと開発する際はサイトルートの `llms.txt`（または `llms-full.txt`）をコンテキストとして渡せます。

> **2 種類の Bookstore サンプルの違いについて**：チュートリアルを進める際は以下の違いにご注意ください——
> - **リポジトリ同梱サンプル**（`examples/bookstore`、[Bookstore チュートリアル](tutorials/bookstore.md)）：書籍作成時に **HTTP 201** を返し、レスポンス JSON に `version` フィールドが含まれ、独立したイベント Worker が付属します。
> - **CLI 生成の独立プロジェクト**（[CLI で自分の Bookstore を作る](tutorials/generated-bookstore.md)）：作成・取得ともに **HTTP 200** を返し、レスポンス項目は `id` と `title` のみのシンプルな構成で、新規プロジェクトのクリーンな出発点に適しています。

基礎をすでに把握しており、特定機能のサンプルだけをすぐ実行したい場合は **[パッケージサンプル一覧](samples/index.md)** に直接お進みください。

---

## バージョン履歴と現在のサポート状況（v0.12.0-dev）

このブランチは現在開発中の **`panGOlin Framework v0.12.0-dev`** に対応しています。最新の公開済み正式リリースは **`v0.11.1`** です。リリース済み（`v0.11.1`、`v0.11.0`、`v0.10.0`、`v0.9.2`、`v0.9.1`、`v0.8.5`、`v0.8.3`、`v0.8.2`、`v0.8.1`、`v0.7.1`、`v0.6.0`、`v0.5.1`、`v0.4.0`、`v0.3.0`、`v0.2.0`、`v0.1.0`）のドキュメントは上部バージョンメニューに凍結保存されており、`v0.7.0` と `v0.9.0` は `retract` されそれぞれ `v0.7.1` と `v0.9.1` 以降に置換されました。

- **v0.1.0** — コア基盤
  - モジュールと UOW：Root 組み立て・コンストラクタ DI・階層設定・グレースフル停止・UOW（`Required`／`RequiresNew`）・`CommandResult`／`QueryResult`
  - データとセキュリティ：PostgreSQL／MySQL／SQLite 中立アクセス・拡張可能認証・マルチテナント・任意組織ガバナンス
  - イベントとツール：Local Event／Outbox／Inbox・永続 Jobs・OpenTelemetry・階層 Settings／Features／Cache・任意 SignalR・`pangolin` CLI
- **v0.2.0** — クロス DB 基盤と 3 言語ドキュメント
  - データと設定：[モジュールリソースオーバーレイ（`kernel/vfs`）](fundamentals/vfs.md)・[`EnvSource` 命名スタイル](fundamentals/configuration.mdx)・[Entity-First](data/entity-first.md)・[DataFilter](data/data-filtering-and-queries.md)・[`persistence/bob`](data/bob-adapter.md)・[シーディング](data/seeding.md)
  - 品質と文書：[アーキテクチャガードレール（`tools/archguard`）](reference/archguard-and-anti-patterns.md)と 3 言語ドキュメント（`zh-Hant`／`en`／`ja-JP`）
- **v0.3.0** — 組み込み認証・KeyRing・HTTP セキュリティ（`v0.2.0` の 18 件修正含む）
  - 認証と認可：[組み込み認証モジュール概要](security/auth-modules/overview.md)（[アカウント](security/auth-modules/accounts.md)・[OIDC](security/auth-modules/oidc.md)・[API Key](security/auth-modules/api-keys.md)・[デバイス鍵](security/auth-modules/device-login.md)）・[KeyRing](security/keyring.md)・[シングルテナント](security/single-tenant.md)・[権限定義／カスタムロール](security/authorization.mdx)
  - Web と設定：[暗号化永続設定とロック](platform/settings.mdx)・[HTTP セキュリティ強化](security/http-hardening.md)・[組み込み SPA](security/spa-hosting.md)・[API バージョニング／OpenAPI](security/api-versioning.md)
  - 不具合修正：[18 件の監査修正（`PGL-001`–`PGL-018`）とアップグレード手順](reference/upgrading.md)
- **v0.4.0** — 分散インフラと SaaS 運用
  - キャッシュ・ロック・制限：[Typed／Batch キャッシュ](platform/cache.md)と [`platform/cache/redis`](platform/redis-adapter.md)・[分散ロック](platform/distributed-locks-and-redis.md)・[多次元レート制限](platform/rate-limiting.md)
  - プラットフォーム：[実行時 i18n とタイムゾーン](platform/i18n-and-timezones.md)・[エディション／クォータ](platform/editions-and-quotas.md)・[Blob ストレージ／`platform/blob/s3`](platform/blob-storage.md)
  - 監査と連携：[ハッシュチェーン監査とアーカイブ](platform/audit-logging.md)・[5 フィールド Cron](platform/jobs.md)・[Outgoing Webhooks](platform/webhooks-and-sharelinks.md)・[共有リンク](security/share-links.md)
- **v0.5.0** — 業務ドキュメント・ワークフロー・マルチサービス展開
  - 文書と採番：[ステートマシン（`platform/statemachine`）](platform/state-machine.md)・[アトミック採番／オドメーター発番](platform/serial-numbers.md)・[オブジェクトタグ](modules/object-tags.md)・[バージョン管理](modules/object-versioning.md)
  - 処理連携：[DB 駆動ワークフロー（`modules/workflow`）](modules/workflow-and-saga.md)・[イベント駆動 Saga](modules/process-manager-saga.md)
  - 拡張機能：[署名付き Context 伝播](security/http-propagation.md)・[動的定義ストア](platform/dynamic-definitions.md)・[Per-Tenant DB ルーティング](platform/multi-service-and-tenant-db.md)・[`ExtraProperties`](domain/extra-properties.md)
- **v0.6.0** — 公開鍵アウトオブバンド認証の標準化と監査 4 層拡張
  - 認証標準化：[`modules/pubkeyauth`（RFC 10027、旧 `modules/deviceauth` の後継）](security/auth-modules/pubkey-auth.md)
  - 監査拡張：[`platform/audit` 4 層拡張（`ExtraProperties`・機密キー防御・`record_attributes`・Keyset カーソル）](platform/audit-logging.md)
- **v0.7.x** — 全ストア UOW 統一と統一 DI クロック（`v0.7.0` は `retract`・`v0.7.1` で置換）
  - `v0.7.0`：6 ストアの UOW 統一、および [アカウントライフサイクル](security/auth-modules/accounts.md)・[閉域網／自己署名 CA OIDC](security/auth-modules/oidc.md)・[ロール検索／カスケード削除](security/authorization.mdx)・[Base62 API Key](security/auth-modules/api-keys.md)・[オフライン監査検証](platform/audit-logging.md) の強化
  - `v0.7.1`：依存ゼロの [`kernel/clock` 統一 DI クロック](fundamentals/clock.md)・[5 つのクロック迂回防止ルール](reference/archguard-and-anti-patterns.md)・2 段階リリースロック
- **v0.8.x** — セキュリティフェンス・導入フィードバック修正・行ロック
  - `v0.8.0`：[Creator-bound API Key（`4920001`）](security/auth-modules/api-keys.md)・[OIDC 世代／`LinkID` フェンス](security/auth-modules/oidc.md)・[Blob ハードクォータリース](platform/blob-storage.md)・PostgreSQL `FORCE RLS` 全面適用
  - `v0.8.1–v0.8.2`：[アイドルタイムアウト／`IssuerURL` 修正](security/auth-modules/accounts.md)・[順不同マイグレーション補完](data/migrations.md)・[`AuthzTimingInUOW`](security/authorization.mdx)・[`RowLock`／`AdvisoryXactLock`](data/database.md)・[API Key ページング（`4930001`）](security/auth-modules/api-keys.md)
  - `v0.8.3–v0.8.5`：MySQL Organization／Jobs 外部キーおよび PG 読み取りロール修正、[有効な権限一覧](security/authorization.mdx)の修正
- **v0.9.x** — Nested UOW・Web／MVC・OIDC Server・AI／MCP（`v0.9.0` は `retract`・`v0.9.1` で置換）
  - `v0.9.0–v0.9.1`：[Nested UOW と値オブジェクト](data/value-objects.md)・[`modules/oidcserver`](security/auth-modules/oidcserver.md)・[HTTP ミドルウェア](security/http-middleware.md)・[MVC／Pages／Web リソース](security/web-resources-mvc-pages.md)・[AI／Workspace／MCP](ai/index.md)・[`persistence/ent`](data/ent-adapter.md)・実 `go get` CI ゲート
  - `v0.9.2`：[`modules/pubkeyauth` 所有者アカウント活性チェック](security/auth-modules/pubkey-auth.md)（fail-closed `Config.Accounts`）
- **v0.10.0** — AI ガードレール・`pangolintest`・Scope DAG・PG RLS 2 モード
  - 開発体験：[機能・パッケージ選定ガイド](getting-started/capability-catalog.md)（`llms.txt` 先頭組み込み）・[公開テストハーネス（`pangolintest`）](reference/testing-harness.md)・[`--preset crud`／`modules/books/`](reference/cli.md)
  - 分離とデータ：[任意の `kernel/uid`](fundamentals/uid.md)・[PostgreSQL RLS 2 モードと `reconcile-rls`](data/postgresql.md)・[カスタム／並列 Scope DAG SPI](security/resource-scopes.md)
  - 境界と保護：[`CORS`／`CSRF`／`SSE`／ストリーミング](security/http-middleware.md)・[全モード API バージョニング](security/api-versioning.md)・[`platform/httpclient` と RFC 8693 交換](security/http-propagation.md)・[`pangolin check` ガードレール](reference/archguard-and-anti-patterns.md)
- **v0.11.0** — エンタープライズコンプライアンス・業務協業・分散キャッシュ・運用コントロールプレーン
  - Scope と準拠：[`security/scope/hierarchy`・`persistence/scopecatalog`・`--preset scope`](security/resource-scopes.md)・[PII フィールド暗号化／ブラインドインデックス／監査差分](security/pii-and-audit-diff.md)
  - 協業とファイル：[オブジェクトメタデータ・編集ロック・共有リンク v2](modules/object-collaboration.md)・[メールとアプリ内通知](modules/notifications-and-mail.md)・[ファイル管理・CSV・分離サブモジュール `platform/tabular/excel`](modules/file-management-and-tabular.md)
  - 承認・キャッシュ・運用：[承認ワークフローと動的定義](modules/approvals-and-dynamic-workflow.md)・[`kernel/cache` 統一キャッシュポートと 12 ホットパス（ADR27）](platform/cache.md)・[テナント管理および Events／Jobs HTTP コントロールプレーン](platform/tenant-management-and-ops.md)
- **v0.11.1** — 不具合修正（Hotfix）
  - 権威読み取りスナップショット再利用：[`security/scope/hierarchy`](security/custom-scope-hierarchy.md) が UOW 外での解決時に `internal/readsnapshot` を通じて `modules/organization` および `tenancy/database.Authority.Check` へ単一の読み取り専用 `*sql.Tx` を引き継ぎ、接続プール枯渇デッドロックとスナップショット不整合を解消
  - シングルテナントキャッシュ互換性：[`kernel/cache.Key`](platform/cache.md) で非公開の `host` フラグをパーティション名から分離し、既定シングルテナントの `tenancy.DefaultHostTenantID`（`"host"`）を `HostKey`（`:h:`）と構造的に分離したまま利用可能に修正
- **v0.12.0-dev** — 決定・ルール・パスワードレス・SCIM 2.0・マルチソースシークレット・外部認可・ページング DTO（開発中）
  - 決定・ルールエンジン：[`modules/decisions`・`cel`・`stateful`・`ai` および `modules/workflow/cel`](modules/decisions-and-rules.md)（`4970001`–`4970003`）と[条件分岐付き動的ワークフロー](modules/approvals-and-dynamic-workflow.md)
  - パスワードレスとディレクトリ：[WebAuthn / Passkeys（`modules/identity/webauthn`・`4970004`・`4970006`）](security/auth-modules/webauthn.md)と [SCIM 2.0（`modules/scim`・`4970005`）](security/auth-modules/scim.md)
  - 設定とシークレット：[並べ替え可能な `config.Builder`・マルチソース `SecretStore`・`kernel/config/oskeyring`](fundamentals/secrets.md)と [`pangolin secrets` CLI](reference/cli-secrets.md)
  - 動的・外部認可（Mode C / ADR-28）：[`security/scope/external`・`RoleTemplateStore`（`4980001`）・`modules/externalcred`（`4980002`–`4980003`）・`modules/decisions/policy`](security/dynamic-and-external-authorization.md)・`--authority external`・非ブロック `CheckAuthzDesign`
  - 統一ページングと Query DTO（ADR-29）：[`application/paging`・Keyset SQL・`DecodeQuery`・`TypedQueryEndpoint`・OpenAPI 3.1 自動 DTO スキーマ・5 モジュール `Paged*Store`](data/paging-and-dto.md)

> **利用境界**：公開ドキュメントでは現バージョンで実際に動作し検証済みの機能のみを案内しています。本番プロジェクトへ導入する前に、必ず **[機能互換性とサポート境界](reference/compatibility.md)** で各データベースやモジュールの対応範囲をご確認ください。

---

## 設計上の着想と謝辞

panGOlin Framework は独立してメンテナンスされている Go モジュラーアプリケーションフレームワークです。モジュラーモノリスのレイヤ分割、Unit of Work、マルチテナントおよびリソース Scope 分離、階層化設定・機能フラグ、ならびにドキュメント構成などの設計において、[ABP Framework](https://abp.io/) をはじめとするオープンソースのエンタープライズフレームワークの設計思想から多くを学んでおり、ここに謝意を表します。

## ライセンス

panGOlin Framework は **Apache License, Version 2.0** のもとで公開されています（詳細はリポジトリルートの `LICENSE` および `NOTICE` を参照してください）。`pangolin` CLI で生成された業務アプリケーションコードのライセンスはユーザーが自由に決定できますが、同梱される `framework/` パッケージのソースコードには引き続き Apache-2.0 とその帰属表示が適用されます。
