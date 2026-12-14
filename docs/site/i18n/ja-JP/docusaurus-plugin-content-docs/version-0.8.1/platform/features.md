---
title: Features とクォータ（Feature Flags & Quotas）
description: Permission 認可が通過した前提で、Boolean 機能フラグ、Quota クォータ、順序付き Enum プラン階層を管理し、Ceiling によって上位制限が下位層に上書き突破されないようにします。
---

> **アーキテクチャ上の位置づけ**：`Permission チェック通過 →` **`[ platform/features（顧客プランで機能有効化／クォータ上限を判定）]`**
>
> **事前の推奨事項**：まず[階層型設定の完全サンプル](settings.mdx)（`go run ./platform-services`）を実行し、`books.limit` と `books.edit` の出力内容を確認してください。

## なぜ Feature と Permission を厳格に分離する必要があるのか？

マルチテナント製品の開発では、次の 2 つの概念が最も混同されがちです。
- **Permission（権限）**：「**このユーザー**にこの操作を実行する資格があるか」を決める（セキュリティ境界）。
- **Feature（製品機能／プランクォータ）**：「**この顧客が契約しているプラン**でその機能が有効か、最大何件作成できるか」を決める（ビジネス境界）。

panGOlin は `platform/features` において次の 2 つの保護を強制します。
1. **Permission を先に検証し、失敗時は Settings を一切読まない**：ユーザーが対応する Permission を持っていない（または権威ソースに障害がある）場合、`Evaluate` は即座に拒否し、Feature が `true` に設定されていることを理由に通過させることは決してありません。
2. **Feature は通常の Permission へ逆流しない**：ある機能フラグがオフであっても、その Feature が利用できないというだけであり、ユーザー本来の Permission 判定を書き換えることはありません。

---

## 1. Features の定義と評価

`features.New(settingsResolver, authorizer, definitions)` を使って機能一覧を登録します。各 `features.Definition` では `Setting`（対応する設定キー）、`Permission`（前提となる必須権限）、`Kind`（型）を明示し、必要に応じて `ScopeKinds` で許可する Scope 種別を制限できます（空の場合は認可された任意の Scope を受け付けます）。

厳格な強型付けの 3 種類をサポートしています（型不一致や未知の機能はすべて `FEATURE_INVALID` を返します）。

| `Kind` | 有効な値 | 即座に拒否される不正値 | 読み取り結果フィールド |
|---|---|---|---|
| `features.Boolean` | `true`／`false` | `null`、数値、文字列 | `val.Boolean` |
| `features.Quota` | 非負整数（`>= 0`） | 負数、小数、`null` | `val.Quota` |
| `features.Enum` | `Definition.Options` 内に列挙された文字列 | 選択肢リスト外の値 | `val.Enum` |

---

## 2. 通常の上書き vs 上限収束（`Ceiling: true`）

ここは SaaS のクォータ実装で最もバグを埋め込みやすい箇所です。たとえば次の 2 つのケースを考えてみましょう。
- **ケース A（一般的な設定フラグ、例：「ヒントを表示するか」）**：企業（Tenant）のデフォルトは `false`、社員が自分で `true` に変更 → 社員の優先値を採用すべきです（`Ceiling: false`、デフォルト）。
- **ケース B（セキュリティまたは課金クォータ上限、例：「作成可能な書籍数の上限」）**：企業が契約しているプランの上限が `10` 冊（Tenant = `10`）のとき、社員が User 層で `50` と設定しても、**社員の上書きによって企業のプラン上限を突破させてはなりません**！この場合は必ず **`Ceiling: true`** を明示する必要があります。

`Ceiling: true` を有効にすると、エンジンはすべての候補階層（**`Default` を含む**）を対象として最も厳しい制約へ収束させます。

| 型 | `Ceiling: true` の収束ルール | 運用上の注意 |
|---|---|---|
| **Boolean** | すべての候補階層が **`true`** の場合のみ有効（いずれかの上位層が `false` なら無効） | `Default` は `true`（最大上限を許可）にしておく必要があります。そうしないと全下位層が意図せず無効になります。 |
| **Quota** | 全候補階層の**最小値**を採用（例：Tenant=10、User=50 → 有効クォータ `10`） | `Default` には製品として許可する最大上限値を設定します。 |
| **Enum** | `Options` 配列の低位から高位への順に従い、**最も低いレベル**を採用（例：`["basic", "pro"]` では親層の `basic` が子層の `pro` を制限） | `Options` は順序付きのグレード階段であり、任意の文字列積集合ではありません。 |

---

## 3. ライフサイクルと責務の帰属

`features` サービス自体はバックグラウンド goroutine やクローズすべきリソースを持たず、永続化はすべて下層の Settings Provider に委譲されます。

## 次のステップ

**[Scoped Memory Cache](cache.md)** へ進み、業務データのキャッシュにも同様の完全な Scope 分離と並列スタンピード防止（Singleflight）保護を適用する方法を学びましょう。


## プラン・クォータ管理（Editions / Plans）

:::tip[New in v0.4.0]
`v0.4.0` では `platform/features` を拡張し、3 データベース対応の `platform/features/database`（マイグレーション `4700002_editions.sql`）と `platform/features/http` 管理エンドポイントを追加しました。
:::

- 各モジュールは `features.NewDefinitionBuilder()` で `Group` と型付き `FeatureDefinition`（`Toggle`・`Numeric`・`Selection`・バリデータ・多言語キー・必須 `Permission`）を宣言できます。
- `features.PlanEvaluator` はセキュリティ権限を常に先に検証したうえで `Default < Edition < Tenant` の順に解決し、`RequireFeature`・`RequireQuota`・`RequireFeatureMiddleware` を提供します。
