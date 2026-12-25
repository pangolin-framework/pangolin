---
title: AI・ツール・MCP 概要
sidebar_label: AI・ツール・MCP 概要
description: 実際の開発シナリオから、panGOlin v0.10.0 の 4 層オプション AI 構成（構造化判断、Operation-First ツール、単一インストール複数組織 MCP、Agent ランタイム、Workspace ポリシー）を案内します。
---

> **アーキテクチャ上の位置**　既存の panGOlin モノリス → **`modules/ai` / `modules/aitools` / `modules/mcp` / `modules/aiagent` / `modules/aiworkspace`**（すべて任意・必要な層だけ導入）
>
> **前提知識**　[Unit of Work](../data/unit-of-work.md) · [権限と認可](../security/authorization.mdx) · [企業と組織の管理](../security/organizations.md) · [OIDC サーバー](../security/auth-modules/oidcserver.md)

:::tip[New in v0.9.0]
本セクションのパッケージはすべて `v0.9.0` のオプション機能です。ルート `go.mod` への**新規サードパーティパッケージ追加はゼロ**（既存の `filippo.io/edwards25519 v1.2.0` を indirect から直接依存へ昇格）で、`transport/http/endpoints.go` も変更しません。`modules/ai/openai` と `modules/mcp` は独立したネスト Go サブモジュールで、`go get github.com/pangolin-framework/pangolin/modules/ai/openai@v0.10.0` および `go get github.com/pangolin-framework/pangolin/modules/mcp@v0.10.0` でインストールできます。
:::

すでに運用中の panGOlin マルチテナントアプリへ AI を組み込む場面を想像してください。**LLM の出力を必ず正しい型で受け取るには？既存 API を権限チェックを飛ばさずに AI や IDE へ公開するには？同じ社員が組織 A と組織 B で異なる権限を持つ場合、MCP サーバーを 2 つ入れる必要があるのでしょうか？**

panGOlin はこれらを独立した 4 つのオプション層に分け、使わない SDK やテーブルがバイナリへ混入しない設計にしています。

## 解決したい課題から始める

| やりたいこと | 導入するモジュール | 読むガイド |
|---|---|---|
| 業務ロジック内で**分類・要約・リスク判定**を型安全に実行し、失敗をサイレントに握りつぶさない | `modules/ai`（任意で `modules/ai/openai`） | [構造化判断とツールガバナンス](overview-and-tools.md) |
| Query/Command を **1 度だけ定義**し、HTTP・Agent・MCP で共有して**人間承認**を付ける | `modules/aitools`（`toolhttp`、`database`） | [構造化判断とツールガバナンス](overview-and-tools.md) |
| ユーザーが **MCP を 1 つだけ導入し 1 回ログイン**するだけで、1〜N 組織へリアルタイム権限で自動対応する | `modules/mcp` + `modules/oidcserver` | [マルチ組織 MCP](mcp.md) |
| **SSE ストリーミング**・承認一時停止／再開対応のチャット助理を組み込み、LLM 待機中に **DB 接続を握らない** | `modules/aiagent`（`database`、`http`） | [AI Agent ランタイム](agent-runtime.md) |
| 全体キルスイッチや承認ロックを保ちつつ、企業／組織ごとの**テンプレート**と**参照専用外部 MCP** を管理する | `modules/aiworkspace`（`database`） | [AI ワークスペースとポリシー](workspaces-and-policies.md) |

## 全体像：すべての入口が 1 つのガバナンス経路へ収束する

HTTP API・IDE の MCP・アプリ内 Agent のどれから呼ばれても、業務処理は必ず同じシール済み `Catalog` と `Executor` を通ります。

```text
  HTTP API            IDE / Claude / Cursor          アプリ内 Agent (SSE)
 (toolhttp)               (modules/mcp)              (modules/aiagent)
      │                         │                            │
      │             OIDC JWT + grant_id                      │ (LLM I/O 中は
      │             TokenBridge + ScopeSelector              │  UOW を保持しない)
      │             (Header / _meta / _pangolin_scope)       │
      ▼                         ▼                            ▼
 ┌──────────────────────────────────────────────────────────────────────┐
 │              modules/aitools  (シール済み Catalog + Executor)         │
 │   厳格スキーマ検証 · リアルタイム Scope/権限 · ポリシー上限チェック    │
 │   人間承認状態機械 (4950001) · IdempotencyOp · UOW と監査ログ          │
 └──────────────────────────────────────────────────────────────────────┘
                                 │
                                 ▼
               業務 Query / Command ハンドラとデータベース
```

## 早見表：ルート／サブモジュールとマイグレーション

| レイヤー | パッケージ | Go モジュール | マイグレーション（任意） |
|---|---|---|---|
| スキーマ核 | `internal/jsonschema` | ルート（外部依存ゼロ） | なし |
| モデル抽象 | `modules/ai` | ルート（外部依存ゼロ） | なし |
| OpenAI アダプタ | `modules/ai/openai` | **ネストサブモジュール** | なし |
| ツールと承認 | `modules/aitools`（`schema`、`toolhttp`、`database`） | ルート | `4950001_aitools_approvals.sql` |
| マルチ組織 MCP | `modules/mcp` | **ネストサブモジュール** | なし（`oidcserver` の `grant_id` を利用） |
| Agent ランタイム | `modules/aiagent`（`database`、`http`） | ルート | `4950002_aiagent.sql`（`ScopeAware` 5 表） |
| Workspace とポリシー | `modules/aiworkspace`（`database`） | ルート | `4950003_aiworkspace.sql`（`ScopeAware` 3 表） |

ローカル開発では、必要なネストサブモジュールだけ `go.work` に追加します。

```sh
go work init . ../pangolin ../pangolin/modules/ai/openai ../pangolin/modules/mcp
```

単方向依存の境界は `tools/archguard` の `AI_MODULE_ISOLATION` ルールで自動検証されます（[アーキテクチャガードレールとアンチパターン](../reference/archguard-and-anti-patterns.md)）。

## 次に読むガイド

- **[構造化判断とツールガバナンス（ai / aitools）](overview-and-tools.md)**：型付き LLM 判断から始め、1 つの Query/Command を HTTP とツールカタログ・永続承認へ接続します。
- **[マルチ組織単一インストール MCP（modules/mcp）](mcp.md)**：台北組織 Admin・高雄組織 Viewer の Alice を例に、単一インストール・単一ログイン・JSON 送受信例・SSRF 防御まで通して確認します。
- **[AI Agent ランタイムと SSE ストリーミング（modules/aiagent）](agent-runtime.md)**：UOW を保持しない助理を組み立て、`POST /agent/stream` の SSE イベント列から承認再開までを追います。
- **[AI ワークスペースとポリシーガバナンス（modules/aiworkspace）](workspaces-and-policies.md)**：ハード上限の衝突解決例・権限境界表・参照専用シークレット管理を解説します。
