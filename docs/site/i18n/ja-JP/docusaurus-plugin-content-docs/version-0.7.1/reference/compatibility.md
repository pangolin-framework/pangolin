---
title: 機能互換性とサポート境界
description: panGOlin v0.7.1 で検証済み・提供済みの全機能、3 DB プラットフォーム中立化範囲、ツールチェーンバージョン、および未対応の明確な境界を一覧化します。
---

本ページは **panGOlin Framework v0.7.1** 正式リリースに対応しています（リリース済みの `v0.6.0`・`v0.5.1`・`v0.4.0`・`v0.3.0`・`v0.2.0`・`v0.1.0` 互換性マトリクスは上部バージョンメニューの **`v0.6.0`**／**`v0.5.1`**／**`v0.4.0`**／**`v0.3.0`**／**`v0.2.0`**／**`v0.1.0`** に凍結保存されています。`v0.7.0` は `retract` され `v0.7.1` に置き換えられました）。本番プロジェクトへ各機能を導入する前に、下表で実際のサポート境界をご確認ください。

---

## 1. コアおよびプラットフォーム機能マトリクス

| 機能モジュール | v0.7.1 提供・検証済み ✅ | 導入前に必ず確認すべき明確な境界 ⚠️ |
|---|---|---|
| **モジュールとライフサイクル** | ルート型依存 DAG、安定トポロジカルソート、3 段階 Configure、グレースフルシャットダウン Drain、`kernel/vfs` リソースオーバーレイ | 実行時の動的モジュールホットスワップは意図的に非対応 |
| **依存性注入（DI）とクロック（Clock DI）** | コンストラクタ自動解決、`AddSingleton`／`AddTransient`／`AddOperation`、ジェネリック `Resolve[T]`、`rt.OpenScope`、モジュール間 `Export` と明示的 `Replace` 記録；`kernel/clock` 2 層インターフェース（`Clock`／`TimerClock`／`System()`／`*Fake`／`NewSentinelFake()`）を Runtime 組み込み Singleton として自動注入 | Singleton は Operation スコープのサービスを保持不可。コンストラクタは具象型を返す必要あり。業務コードおよび SQL DML での直接 `time.Now()`／`time.Sleep()`／`NOW()` は禁止 |
| **起動設定（Config）** | `defaults < file < environment < cli` マージ、`EnvSource` 命名スタイル、必須／URL バリデーション | ファイルと環境変数の読み込みはアプリのエントリポイントで明示的にマッピング |
| **ユニットオブワーク（UOW）** | `application.CommandResult`／`QueryResult`、`Required`／`RequiresNew`、3 種類の分離レベル、Deadline、`UOW_COMMIT_UNKNOWN`、完了コールバック | 非トランザクション書き込み、Savepoint、Suppress、クロス DB アトミックコミット、暗黙リトライは非対応 |
| **Entity-First と中立データアクセス** | `domain` 能力インターフェース、ジェネリック `persistence/datafilter`、`EntityMeta[T]`、`DialectFromConfig`、`persistence/seed`、`persistence/database` が **PostgreSQL・MySQL・SQLite** を完全サポート | エンジン差は組み立て時に `database.Admit` で誠実に検査（MySQL / SQLite にネイティブ `FORCE RLS` は無く、SQLite はトランザクション単位 ReadOnly 非対応）。`pangolin new` 雛形は既定で PostgreSQL 構成 |
| **Application／HTTP** | 統一された Command／Query ポリシー、コミット確認後の 2xx 応答、`StreamOperation` 短命トランザクション、Problem Details、信頼プロキシ `ClientResolver`、`SecurityHeaders`、組み込み `SPAHandler`、`VersionedRouter`（RFC 9745/8594） | HTTP `Command` は外側 UOW への参加を拒否。ストリーミング接続を 1 本の長期トランザクションで囲むことは不可 |
| **認証・キーリング・組み込みモジュール** | プロトコル中立 `identity.Verifier`／`Pipeline`、RS256 JWKS、`security/authn.KeyRingJWT`（`HS256`/`EdDSA`/`ES256`/`RS256`）、`security/keyring`（UOW 対応 3DB 自動初期化 + AES-256-GCM）、`modules/identity`（Argon2id・任意 Email・動的 TTL／アイドルタイムアウト・Session・Refresh ローテーション＆リプレイ検知・承認キュー・TOTP・なりすまし・UOW 統一）、独立 `modules/identity/oidc`（社内閉域網／自己署名 CA TLS・グループ許可リスト・差し替え可能 `StateStore`・UOW 統一）、`modules/apikey`（標準 Base62 プレフィックス設定連動・失効理由・UOW 統一）、および **`modules/pubkeyauth`**（RFC 10027 公開鍵アウトオブバンド認証・手動インポート・3 ヘッダー使い捨てチャレンジ Ed25519 検証・失効メタデータ・Base64 互換・UOW 統一；旧 `modules/deviceauth` は v0.6.0 で非推奨化） | Cookie 書き込み時は CSRF 対策が必須。`modules/identity/oidc` は独立 Go サブモジュールとして提供。`modules/pubkeyauth` は OAuth 2.0 Device Flow（RFC 8628）ではありません |
| **マルチテナント・単一テナントと認可** | リアルタイム資格 Authority（`tenancy/database` 3DB 対応）、単一テナント Preset（`tenancy.NewSingleTenant`）、新規ルート UOW での revision 再検証、ABP 風 `policy.Registry`、3DB `security/policy/database` ロール／Grant（`GetRoleByName`・`RoleHolderCounts`・`RoleHolders`・`ListRoleAssignments`・`DeleteRoleCascade` 含む）、`security/policy/http`、`archguard` 未定義権限コード検査 | Authority 障害時は Fail-closed で拒否。DTO 自己申告の Tenant／Scope は信頼禁止。MySQL / SQLite はアプリ層の Owner 強制と `database.Admit` で担保 |
| **組織ガバナンス（オプション）** | `modules/organization`（`AuthorityDB` + `Dialect` + `MigrationsFor` で **PostgreSQL / MySQL / SQLite** 対応、全 3 エンジンに永続 `ownerless` 失効 DB トリガーを実装、`AuthorityPool` PG 後方互換・HTTP Handler・Ownerless リカバリ・Bundle v1 Provider 置換を維持） | 親層は子層データの和集合ではない。非 Tenant データ存在時は直接 `tenant-only` へダウングレード不可。`log_bin=ON` の MySQL 8.4 で `4800017` トリガーを適用する場合は `SUPER` または `log_bin_trust_function_creators = 1` が必要 |
| **監査と冪等性** | `platform/audit`（`NewRecorder`、SHA-256 ハッシュチェーン `v2`/`v3`、プラガブル `WithEntryHasher`/`WithGenesisHash`/`WithLegacyVerifyHashers`、`domain.ExtraProperties` + 機密キー防御、`WithEnricher`、`WithWriteHook`、3DB 共通 B-Tree `record_attributes`、`Actions[]`/`Attributes`/Keyset `Cursor`、`ExportWithCursor`、`WithCSVExtraColumns`、`VerifyChain`、`PreviewArchiveBefore`、検証後削除アーカイブ `ArchiveBefore`、オフライン `VerifyArchiveChain`、自己監査重複抑止、`platform/audit/http` カスタムオプション）と `persistence/idempotency` が **PostgreSQL / MySQL / SQLite** を完全サポート | 結果プロテクタ（暗号化／エンコーディング）と保持ウィンドウはデプロイごとに明示設定が必要。SQLite 書き込み側は `_txlock=immediate` が必要。`record_attributes` は `WithIndexedProperties` で明示宣言されたキーのみ索引化 |
| **DB マイグレーション** | `migration.New(db, dialect, ...)` + Goose で **PostgreSQL（Advisory Lock）・MySQL（`GET_LOCK`）・SQLite** を完全サポート。全 29 永続プラットフォームモジュールの `MigrationsFor(engine)`（`v0.7.0` 追加マイグレーション `4910001`–`4910004` 含む）と API 起動時読み取り専用互換性チェックを提供 | デプロイ用ロールと API ロールは最小権限で分離必須。API 起動時に DDL を自動実行することは厳禁 |
| **イベントとリアルタイム通信** | バージョン管理 Registry、Local FIFO Bus、中立 `events/database`（**PostgreSQL / MySQL / SQLite** Outbox / Inbox）と `events/postgres`（PG GUC 許可スロット付）、リース fencing、NATS JetStream、オプション SignalR リアルタイム通信 | At-least-once 配信のため外部副作用には安定した冪等キーが必要。`--realtime` プロジェクトは別途 Outbox Worker が必須。DB Trigger 許可スロットは `events/postgres` 専用。他ブローカーアダプタは未提供 |
| **永続的バックグラウンドジョブと Cron** | 中立 `platform/jobs/database`（**PostgreSQL / MySQL / SQLite**）と `platform/jobs/postgres`。単発／遅延 Job、純粋 stdlib 5 フィールド Cron（タイムゾーン／DST／Misfire／Per-Tenant 分離／リーダー選出重複防止）、バージョン Registry、リース、キャンセル、有界リトライ、同一トランザクション Audit リプレイ | At-least-once 実行（Handler の冪等化が必須）。秒単位 6 フィールドや非標準方言は意図的に非対応 |
| **可観測性と運用** | OpenTelemetry 明示注入、マスク済み JSON Logs、`/livez`／`/readyz`、DB レベル有界バックプレッシャーと `QUEUE_PRESSURE` アラート、`tools/archguard` 静的ガードレール（`PERMISSION_UNDEFINED`・`I18N_KEY_MISSING` および 5 つのクロック迂回防止ルールを含む） | Exporter／Sampling／Retention はアプリ側で設定。Metrics に無界の Tenant／Org Labels を付与することは禁止 |
| **設定・Editions・キャッシュ・分散ロック** | 5〜7 層 Settings（3DB 暗号化／ロック／解決チェーン／クロスノード再読込）、`platform/features` Editions／Plans + HTTP API、`platform/cache`（`Typed[T]`・`HostResource`・`GetMany`/`SetMany`・`EphemeralStore`）、独立 `platform/cache/redis`（Lua 原子スクリプト + Cluster ハッシュタグ）、`platform/lock`（Memory／PostgreSQL Advisory Lock／Redis Lua + Fencing Token） | `Memory` バックエンドは単一プロセス専用。複数インスタンス構成では `platform/cache/redis` または `platform/lock/postgres` を注入 |
| **レート制限・i18n・Blob・Webhooks・共有リンク** | `platform/ratelimit`（4 アルゴリズム + テナント TZ カレンダー窓 + 3 次元ログイン総当たり防御、Memory／Redis Lua 両対応）、`platform/i18n`（VFS JSON マージ + 3DB 上書き + テナントタイムゾーン）、`platform/blob`（Local + 独立 `platform/blob/s3` + 3DB クォータ＆孤立 GC）、`modules/webhook`（3DB + SSRF 防御 + 二重鍵ローテーション）、`modules/sharelink`（3DB ハッシュ共有リンク） | マルチノードのレート制限では NTP 時刻同期を推奨。`platform/blob/s3` と `platform/cache/redis` は独立 Go サブモジュール |
| **ステートマシン・発番・タグ・バージョン管理** | `platform/statemachine`（+ 3DB 履歴 `4800001`）、`platform/sequence`（3DB アトミック採番 `4800002`／`4800009` + `CodeGenerator`）、`modules/serialnumber`（混合基数オドメーター + `OverflowTiers` + HTTP）、`modules/objecttags`（3DB `4800003` + HTTP + 独立 `modules/objecttags/sharelink` ブリッジ）、`modules/objectversioning`（3DB `4800004`／`4800010` + 正規化重複排除 + Diff/Reconcile + 独立 `modules/objectversioning/blob` ブリッジ） | オプションモジュール間連携は独立ブリッジパッケージに限定（`archguard` の `MODULE_BRIDGE_ISOLATION` で強制）。`ObjectVersioning` は明示的な `Commit`/`Publish`/`Restore` 時のみスナップショットを作成 |
| **ワークフロー・Saga・マルチサービス展開** | `modules/workflow`（3DB `4800005`／`4800011` DB 駆動エンジン）、`modules/processmanager`（3DB `4800006`／`4800012` イベント駆動 Saga + `timeout_token`）、`transport/http/propagation`（署名付き `X-Pangolin-Context`、既定 fail-closed）、`platform/definitions`（3DB `4800007`／`4800013` サービス名前空間定義）、`persistence/tenantdb`（3DB `4800008`／`4800014` エンベロープ暗号化ハイブリッドルーティング + `PoolCache` + 重複排除マイグレーション）、および `domain.ExtraProperties` | Temporal 等の外部ワークフローエンジンは中立契約の後ろに独立サブモジュールとして隔離。`tenantdb` は複数物理 DB にまたがる単一アトミックトランザクションを保証しません |
| **panGOlin CLI** | `new`（`tenant-only`／`organization`／`--realtime`）、`module add --preset service`、`migrate`、`seed`、`doctor --live`、`generate openapi`、`upgrade` | `--preset crud` は明示的に非対応。複数バージョン OpenAPI は実登録ルートの `VersionedRouter.OpenAPIHandler`／`WriteOpenAPIFiles` から出力します。生成プロジェクトには同一バージョンの管理対象 `framework/` バンドルを同梱（`pangolin upgrade` で検証・更新） |

---

## 2. 実機検証済みのツールチェーンと外部依存バージョン

- **Go**: `1.27.4`
- **3 データベース完全プラットフォーム検証環境**: PostgreSQL `18.7`、MySQL `8.4`、組み込み純粋 Go SQLite（`modernc.org/sqlite`、CGO や外部 DB プロセス不要）、および NATS `2.15.3`（JetStream FileStorage）
- **基本チュートリアル要件**: 外部サービス不要、Go のみ（リポジトリの完全サンプル実行時は Git も必要）。

> **2 種類の Bookstore に関する注意**: CLI 生成プロジェクト（HTTP 200、`id`/`title`）とリポジトリ内の `examples/bookstore`（HTTP 201、`id`/`title`/`version`）は独立した 2 つのデモです。詳細は [CLI 生成チュートリアル](../tutorials/generated-bookstore.md) および [Bookstore API リファレンス](bookstore-api.md) をご覧ください。
