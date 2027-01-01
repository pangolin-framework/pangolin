---
title: Enterprise と Organization の管理（組織ガバナンス）
sidebar_label: 企業・組織ガバナンス
description: オプションの modules/organization モジュールについて、構成依存関係、メンバーシップとライフサイクルルール、Ownerless リカバリ手順、管理 HTTP ルート、および業務ロジック無変更での永続化 Provider 差し替え方法を詳しく解説します。
---

> **アーキテクチャ上の位置づけ**：`オプション業務基盤モジュール` **`[ modules/organization：Authority + contracts.Management + 管理用 HTTP Handler ]`**
>
> **事前準備**：先に[リソース Scope と組織拡張](resource-scopes.md)をお読みください。プロジェクトが単純なマルチテナンシー（`tenant-only`）のみを必要とする場合、**本モジュールを導入する必要は一切ありません**。

## なぜ組織ガバナンスにはこれほど厳格な状態ルールがあるのか？

マルチチーム対応のエンタープライズアプリケーションにおいて、組織管理で最も深刻な障害を招くのは「境界状態」です：
- 管理者が誤って組織の最後の Owner を削除してしまい、誰も組織を管理できなくなる（あるいは誰かに無断で乗っ取られる）。
- 未決済の注文、未送信イベント、配下の子組織が残っているチームをアーカイブ（Archive）してしまい、孤立データやバックグラウンド Worker の無限エラーを引き起こす。
- 将来、組織データをローカルの PostgreSQL から社内既存の人事／組織システムへ移行しようとした際、業務テーブルが旧組織テーブルへの外部キーに縛り付けられていて移行できない。

`modules/organization` はこれらのガバナンス不変条件を単一のオプションモジュールに集約し、`modules/organization/contracts` を通じて安定した管理インターフェースを公開します。

---

## 1. `organization.Store` と `OrganizationModule` の組み立て

`organization.NewStore(StoreOptions)` は `organization.Authority` と公開契約 `contracts.Management` の両方を実装しています。生成後、前章の `OrganizationModule(store)` にそのまま渡すことで `org.enterprise` と `org.organization` の 2 種類の Kind を登録できます。

起動時の組み立てでは、以下の 7 つの依存関係を明示的に注入する必要があります（デプロイ前に[マイグレーションのデプロイ](../data/migrations.md)で Tenant projection、中立カタログ、Audit、Organization、Events、Idempotency を適用しておいてください）：

| `StoreOptions` フィールド | 責務とセキュリティ境界 |
|---|---|
| `AuthorityPool` / `AuthorityDB` | PostgreSQL では pgx または `Dialect` を指定した `*sql.DB` を使用し、読み取り専用の接続を分離します。 |
| `Manager` | エンジンに合わせた UOW Manager を選択し、同じトランザクションの Outbox にイベントを保存します。 |
| `Identity` / `Tenants` | 信頼済み ID と現在の Tenant 資格（例：`tenancy.Identity` および `tenancy/postgres.Authority`） |
| `Permissions` | 信頼済みスナップショットの role / revision と上位レイヤー制限に基づき操作を評価（デフォルト拒否） |
| `Effects` | 渡された同一 UOW 内で必須 Audit とガバナンス Outbox を保存（記録失敗時はエラーを返しトランザクションをロールバックさせる） |
| `UseChecker` | 対象 Scope に業務データ・未完了イベント・未完了 Job が残っていないか検査（確認不能時はアーカイブを拒否） |
| `Idempotency` | 結果保護と保持期間が構成された `idempotency.Store` |

**PostgreSQL**　既存の Tenant マイグレーションの提供元を維持し、`3100005` を含む組織マイグレーションを適用します。専用ログインには `pangolin_scope_authority` のみを付与します。App、Worker、SUPERUSER、BYPASSRLS は付与しません。テナントをまたいでメンバー資格の投影と組織メタデータを読み取れます。カタログの対象は `org.enterprise` と `org.organization` に限られます。投影の更新には別のアカウントを使います。

**SQLite**　書き込み接続が 1 本の場合や `_txlock=immediate` を使う場合は WAL を有効にし、同じファイルを `sql.Open("sqlite", "file:org.db?mode=ro")` で開いて専用の `AuthorityDB` に渡します。`Dialect` を指定し、読み取り側には `immediate` を付けず、所有モジュールでプールを閉じます。書き込み接続を増やしても `SQLITE_BUSY` が起こり得ます。

> **セキュリティ設定**：コネクションプールと HTTP Server は常にそれらを注入したモジュールが所有しクローズします。`PrivateSchema` は信頼された起動設定からのみ指定可能であり、外部リクエスト DTO からの指定は絶対に受け付けません。

---

## 2. 主要なビジネスルールとライフサイクルステートマシン

```text
作成 (Active) ◀──▶ Suspend（一時停止） ──▶ Archive（アーカイブ墓碑・不可逆！）
      │
      └── 最後の有効な Owner が Tenant レイヤーで失効された場合 ──▶ Ownerless（永続的無効化）
                                                                   └─ tenant.scope.recover 権限者による Recover でのみ復旧可能！
```

### 押さえておくべき 5 つのガバナンスルール

1. **楽観的ロックと冪等性の徹底**：すべての変更操作では完全な `Target`、`ExpectedVersion > 0`、および空でない `IdempotencyKey` を渡す必要があります。ページネーションクエリの `Limit` は `1–100` で、返却された `cursor` を使ってページ送りします。
2. **マルチ組織所属と権限分離**：1 人の User は複数の Organization に同時に所属でき、各組織でのロールは互いに独立しています。Enterprise Owner のガバナンス権限には配下 Organization へのコンテンツアクセス権は**自動的には含まれません**。コンテンツメンバーになるには、監査記録を伴う明示的な `JoinAsOwner` を実行する必要があります。
3. **移管（Transfer）しても業務 Owner は変わらない**：Organization を別の Enterprise へ移管（または独立化）する際は、転出・移管元からの detach・移管先への attach 権限が同時に必要です。移管後も Organization ID およびそれが所有する業務データの owner は変わりません。
4. **Ownerless 保護と復旧**：通常の管理 API では最後の有効な Owner の削除を禁止しています。ただし、より外側の Tenant レイヤーでその Owner の権限が剥奪された場合、組織は自動的に永続無効状態である **Ownerless** へ遷移します。この状態では Tenant 復権や `Resume`、`JoinAsOwner` だけでは**自動解除されず**、`tenant.scope.recover` 権限を持つ管理者が `Recover` を実行して新しい Owner を指定する必要があります。すでに `Archived` となった組織は永久的な墓碑であり復旧できません。
5. **カスケード削除の禁止と明確な HTTP ステータスコード**：子 Organization、業務データ、または未完了イベント／Job が残っている Scope は**アーカイブ禁止**です（`CASCADE DELETE` は提供しません）。バージョン競合、最終 Owner 保護、非空アーカイブ試行は一律 **409** を返し、存在しない、またはクロステナントの照会は一律 **404** を返します（他テナントの ID が存在するかを漏洩しないため）。

---

## 3. 組み込み管理用 HTTP Handler のマウント

`modules/organization/transport/http.NewHandler(Options)` は `organization-enabled` アプリケーションでのみ登録してください（`Store`、`Manager`、`Timeout`、`MaxBodyBytes`、`Authenticate`、`ResolveTenant`、`ResolveScope`、`Authorize`、および任意の `Rejected` を渡します）：

| 機能カテゴリ | HTTP ルート |
|---|---|
| 組織／企業の作成 | `POST /enterprises`、`POST /organizations` |
| ページネーション一覧照会 | `GET /organizations?limit=20`、`GET /enterprises/{id}/organizations?limit=20` |
| メンバーシップとロール管理 | `PUT` / `DELETE /organizations/{id}/memberships`、`PUT /enterprises/{id}/roles` |
| 移管と明示的参加 | `PUT /organizations/{id}/enterprise`、`POST /organizations/{id}/join-as-owner` |
| ライフサイクル制御 | `POST /scopes/{kind}/{id}/{suspend,resume,archive,recover}` |

- すべての書き込みリクエストの Header には `Idempotency-Key` が必須であり、更新 JSON には `expected_version` が必須です。
- メンバーおよび復旧操作の Principal 形式は `{"id": "alice", "kind": "user"}` です。
- Tenant と対象は常に信頼済み Binding／ルートから決定され、DTO は未知のフィールドや自己申告の owner を拒否します。

---

## 4. 組織永続化 Provider の安全な差し替え（業務コード変更ゼロ）

将来的に基盤の組織ストレージ実装を差し替える必要が生じた場合（既存の Scope ID、メンバーシップ、状態、および公開契約をすべて維持したまま）、以下の標準手順に従って実施します：

1. API の受け付けと Worker のクレームを停止し、処理中の作業を Drain 完了させます。
2. `tenant.organization.export` 権限を持つエントリーから `Export` を呼び出し、整合性のある **Bundle v1** スナップショット（ID、親レイヤー、membership、role、state、revision、grant、restriction、owners、および catalog を含む）を取得します。
3. プライベートスキーマが空の代替 Store を用意し、`tenant.organization.import` 権限で `Import` を実行（データと必須 Effects をアトミックにインポートし、既存の中立 `resource_scopes` カタログと完全一致することを検証）した上で、`Reconcile` による全量突合を行います。
4. 代替スキーマは Tenant qualification hook および ownerless / revision 契約を維持する必要があります。既存のイベントと Job は完全な owner を保持したまま、新しい Provider の現在の認可に基づいて実行されます。
5. **直接のダウングレードは不可**：データベースに非 Tenant の業務データや未完了タスクが 1 つでも残っている限り、組織モジュールを外して `tenant-only` に戻すことはできません——起動時の完全な Inventory チェックが即座に起動を阻止します。

## 次のステップ

**[HTTP リクエストパイプラインと Endpoints](http-and-audit.md)** および **[監査ログとハッシュチェーン](../platform/audit-logging.md)** へ進み、一連のセキュリティチェックをすべての HTTP API へ標準的に組み込み、否認防止可能な監査ログを記録する方法を学びましょう。
