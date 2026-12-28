---
title: 意思決定コア・CEL / DMN ルール・時間条件エンジン
description: panGOlin v0.12.0 のエンジン中立意思決定コア（modules/decisions）、純標準ライブラリ静的型 CEL / DMN / DAG、AI / Workflow 連携、8 種の状態付き時間条件エンジンガイド。
---

# 意思決定コア・CEL / DMN ルール・時間条件エンジン

panGOlin `v0.12.0` は 100% 純 Go 標準ライブラリ・CGO ゼロで PostgreSQL / MySQL 8.4 / SQLite に可搬な意思決定スタックを提供します。

- `github.com/pangolin-framework/pangolin/modules/decisions`（`4970001_decisions.sql`）
- `github.com/pangolin-framework/pangolin/modules/decisions/cel`（`4970002_decisions_cel.sql`）
- `github.com/pangolin-framework/pangolin/modules/decisions/ai`
- `github.com/pangolin-framework/pangolin/modules/decisions/stateful`（`4970003_decisions_stateful.sql`）
- `github.com/pangolin-framework/pangolin/modules/workflow/cel`

## 1. エンジン中立意思決定コア（`modules/decisions`）

- `Define[In, Out]` と厳格な `DottedName`（150 文字以下）で型付き意思決定を宣言し、JSON Schema を自動結合します。
- **三態セマンティクス**：`Result[T]` は `Determined` と `Undetermined`（9 種の標準 `UndeterminedCode`）を明確に区別し、タイムアウト・欠損・`MinConfidence` 未満を `false` へ黙って丸めません。
- **マルチテナント優先順位**：`ModelResolver` → テナント公開版 → Host テンプレート（`__host__`）→ コード定義 Fallback。
- **マスク済み・デッドロック回避ログ**：機密項目を `"***"` に、`[]byte` を `{sha256, length}` 要約へ変換し、`uow.OnRootDisposed` により外層トランザクション解放後に独立短 UOW で永続化します（SQLite 単一書込デッドロックを回避しつつ外層ロールバックでも証跡を保持）。

## 2. 静的型 CEL・DMN デシジョンテーブル・並列 DAG（`modules/decisions/cel`）

- **純標準ライブラリ**：Pratt パーサー、静的型検査、`CostLimits` コスト上限、線形時間 RE2 の `matches` を内蔵。
- **DMN デシジョンテーブル**：単項テスト、`Unique` / `Any` / `First` / `RuleOrder` / `Collect`、コンパイル時の重複・ギャップ静的解析に対応。
- **並列 DAG グラフ**：Kahn トポロジカル層で独立ノードを並列評価し、保存・起動・実行の 3 段階で循環参照を遮断。
- **不変バージョンと必須テストゲート**：`Publish` と `Rollback` の両方で登録済みテストケース全件合格を強制。
- **3 DB 等価 SQL 変換**：`CompilePredicateSQL` / `CompileTablePredicateSQL` は許可リスト列のみ変換し、SQL の 3 値 `NULL` 論理と `LIKE ... ESCAPE` を厳密に再現します。

## 3. AI・Workflow ブリッジ

- **`modules/decisions/ai`**：`AI_MODULE_ISOLATION` に従い固定モデルバージョンを強制し、`binary` / `choice` / `score` を一括構造化出力します。
- **`modules/workflow/cel`**：`modules/workflow` の動的 `"branch"` ノードへ検証済み CEL 条件を連携します。

## 4. 状態付き時間条件エンジン（`modules/decisions/stateful`）

- 即時状態・単発イベント・継続 `for`・途絶 `absentFor`・窓カウント `window`・グループ相関 `groupBy`・復帰ヒステリシス `clearFor`・複合ルールの全 8 種に対応。
- `Undetermined` 時は既存状態を保持し、`EventTime` では `WatermarkLag` により遅延イベントを遮断。
- **2 段階パーティションロック再計算**：対象ロック更新後に `events/local`（`Engine.LocalHandler()` / `HandleLocalEvent`）経由でグループロック内 `SELECT COUNT(*)` を実行し、`+1 / -1` ドリフトを根絶。公開前確認用の副作用ゼロ `Simulate` を提供します。

決定ログでは宣言された型に従って入出力をマスクし、バイナリはダイジェストを保存します。CEL の前方一致、後方一致、部分一致では 3 種の DB すべてで大文字と小文字を区別します。アクティブなメンバーが移動すると移動元と移動先の両方を再計算します。

ログでは埋め込みフィールドを展開する前にマスクを適用します。数値テーブルの `not(...)` の解析では開区間の端点と整数の範囲を考慮します。同じルート作業単位では同一パーティションのリースを更新して再利用し、失効時にはロールバックします。

数値項目が欠落している場合、否定した数値条件にも一致しません。ワイルドカードには一致します。エンジンが開始したトランザクションでもローカルハンドラーは同じ対象のリースを再利用します。
