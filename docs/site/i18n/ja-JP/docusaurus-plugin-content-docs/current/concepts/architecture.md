---
title: アプリケーションの構成（アーキテクチャ概要）
sidebar_label: アーキテクチャ
description: "panGOlin のコアメンタルモデルを構築します：4 層アーキテクチャの責務、モジュール起動ライフサイクル、書き込みリクエストパイプライン、および新規業務モジュール追加手順を解説します。"
---

panGOlin を学び始めたときに最も迷いやすいのは、個々の API 引数ではなく「**モジュール、DI、Scope、UOW、Outbox は互いにどう関係しているのか？**」という全体像です。

このページではサイト全体で共有する**アーキテクチャのメンタルマップ**を示します。以降の各機能ガイドでも、このマップ上のどこに位置するかを確認しながら読み進められます。

---

## なぜ panGOlin は「明確な境界」を重視するのか？

小規模な Go プログラムなら、`main.go` にすべてを書いても問題ありません。しかし会員・商品・注文・請求・マルチテナントを同時に扱うシステムへ成長すると、境界ルールがないまま開発を続けることで次の 3 つの破綻が起きがちです：

1. **暗黙の依存と循環参照**：A モジュールが B モジュールのテーブルを直接参照し、1 カ所のカラム変更が全体に波及する。
2. **横断的関心事の散在**：各 Handler がそれぞれ JWT 解析・テナント検証・`db.Begin()`・監査ログ記録を書き、1 箇所の漏れがそのままセキュリティホールになる。
3. **グローバル状態によるテスト困難と分割不能**：`*pgxpool.Pool` や「現在のユーザー」をグローバル変数に置くとテストが相互干渉し、将来のサービス分割も不可能になる。

panGOlin の解決策は次の 3 点に集約されます：
- **まず「機能モジュール（所有者）」単位で分割し、モジュール内部で「レイヤ」に分割する**。
- **依存関係はすべてコンストラクタから明示的に渡し、リクエスト単位の状態は [`kernel/ambient`](../fundamentals/ambient-scope.md) が構築するイミュータブルな `context.Context` チェーン上で制御して伝播させる**（グローバルな Current、ゴルーチンローカル記憶、リフレクションインターセプタは使わない）。
- **モジュール間連携は公開インターフェース契約（Contracts）またはバージョン管理されたイベントのみを経由し**、他モジュールのプライベートテーブルや内部パッケージの直接読み書きを禁止する。

---

## メンタルマップ 1：プロジェクト構成と 5 つの責務レイヤ

アプリケーションが単一ファイルからマルチモジュール構成へ成長したら、次のディレクトリ構成を推奨します（panGOlin パッケージは Go の `import` で直接参照し、`src/` は作りません）：

```text
my-app/
  cmd/
    api/main.go             ← [エントリーと組み立て層] 環境読込、DB/Broker 構築、ルートモジュールを app.Run へ渡す
    worker/main.go          ← [バックグラウンド入口] Outbox/Inbox/Jobs Worker を独立起動
  modules/
    registry.go             ← [モジュールレジストリ] ルートモジュールへ業務モジュールを集約
    books/                  ← [機能モジュール A：書籍]（まず所有者単位で分割）
      contracts/            ← 他モジュールから呼ばれる安定した公開インターフェースと DTO（必要時のみ作成）
      domain/               ← ドメインエンティティ、値オブジェクト、不変条件（DB/HTTP/Runtime 非依存）
      application/          ← ユースケース制御、認可チェック、UOW トランザクション境界
      infrastructure/       ← Repository Port 実装、パラメータ化 SQL、イベントアダプタ
      transport/http/       ← HTTP ルーティング、デコード、Application 呼び出し、ステータスコード変換
      module.go             ← ModuleMetadata、DependsOn、Configure（DI 登録）、Start/Stop を宣言
    orders/                 ← [機能モジュール B：注文]（books/contracts またはイベント経由でのみ books と連携）
  go.mod
```

### 各レイヤが「やるべきこと」と「やってはいけないこと」

「書籍を 1 冊作成する」処理を例に、各レイヤの責務と厳格な境界を示します：

| レイヤ | 担当する責務（やるべきこと ✅） | 厳格な境界（禁止事項 ❌） |
|---|---|---|
| **Transport（HTTP / Worker）** | JSON デコード、形式バリデーション、パイプライン経由での認証と Tenant / Scope 解決、Application 呼び出し、結果やエラーの HTTP ステータス変換 | Handler 内に SQL を書かない、業務テーブルを直接操作しない、Commit 確定前に 2xx を返さない |
| **Application（ユースケース）** | 業務フローの調整、操作権限の検証（`policy.Require`）、`application.CommandResult` / `QueryResult` による UOW 開始、Domain と Repository Port 呼び出し、イベント発行 | 具体的な DB ドライバ（`pgx` / `database/sql`）を `import` しない、HTTP パッケージ（`net/http`）を `import` しない |
| **Domain（ドメインモデル）** | Entity、Value Object、および業務不変条件（例：書名の空文字禁止、状態遷移ルール）の維持 | Go 標準ライブラリとごく薄い共通プリミティブのみに依存；DB・ネットワーク・設定・フレームワーク Runtime に触れない |
| **Infrastructure（インフラ）** | Domain / Application が定義した Repository Port の実装（`database.Current(ctx)` 経由でパラメータ化 SQL を実行）、外部サービスクライアント実装 | UOW を迂回して独自に `pool.Begin()` を呼ばない、`work` context をスコープ外へ保持しない |
| **Composition Root（`cmd/` + `module.go`）** | 具体的な DB / 認証実装の選択、モジュール依存グラフ（`DependsOn`）宣言、DI コンストラクタ登録、タイムアウト・起動チェック設定 | 起動組み立てコードの中に業務判断ロジックを混ぜない |

> **小規模プロジェクトでの始め方**：最初から 5 つのフォルダをすべて作る必要はありません。[挨拶サービスのチュートリアル](../tutorials/greeting-application.mdx) のようにまずは単一の `main.go` から始め、業務ルールやデータベース、2 つ目のモジュールが必要になった段階で自然に分割してください。

---

## メンタルマップ 2：起動とグレースフルシャットダウンのライフサイクル

`main.go` で `app.Run(ctx, rootModule, opts...)` を呼ぶと、Runtime は「1 モジュールずつ全工程を進める」のではなく、**全モジュールを段階ごとに同期して前進**させます：

```text
app.Run(ctx, rootModule, opts...)
  │
  ├─ [1. 依存グラフ計画]    DependsOn() を辿って全モジュールを収集し、重複・循環・依存欠落・バージョン不整合を拒否
  │                         トポロジカルソートで起動レベルを決定（同レベル内は名前順で安定ソート）
  │
  ├─ [2. 設定 3 フェーズ]   全モジュール PreConfigure ──▶ 全モジュール Configure ──▶ 全モジュール PostConfigure
  │                         （この段階ではデフォルト設定宣言と DI コンストラクタ登録のみ行い、まだサービス解決しない）
  │
  ├─ [3. 封印と検証]        設定をマージ（デフォルト < ファイル < 環境 < CLI）して必須項目を検証
  │                         DI コンテナを Seal（依存欠落・循環・Singleton による Operation 誤捕捉を静的検出）
  │                         StartupChecks を実行（DB スキーマ互換性や Scope Provider の検証など）
  │
  ├─ [4. 順次起動]          依存順（被依存側が先）に各モジュールの Start(ctx, rt) を呼び出し
  │                         すべて成功すると Ready 状態へ移行し、外部からの受付を開始
  │
  ▼  Ctrl+C / SIGTERM を受信（ctx がキャンセル）
  │
  ├─ [5. グレースフル停止]  Quiesce（新規リクエスト受付・新規ジョブ取得を停止）
  │                         ──▶ Drain（DrainTimeout 内で処理中リクエストの完了を待機）
  │                         ──▶ 起動の逆順で各モジュールの Stop を呼び出し（業務モジュール先、DB/Broker は最後）
  │                         ──▶ 逆順で DI Cleanup を実行しリソースを解放
```

**なぜ「すべてを Configure してから一括 Seal し、その後に Start」するのか？**
ポートを開いたり DB 接続を張ったりする**前**に、設定漏れ・DI 循環依存・モジュール間可視性違反を一網打尽にできるためです——**中途半端に動く不完全なサービスを起動せず、起動 0 秒目でクリーンに失敗させます**。

---

## メンタルマップ 3：書き込みリクエストの完全な実行パイプライン

モジュールの起動後、実際の HTTP 書き込みリクエスト（例：`POST /books`）が panGOlin の各防御層を通過する流れは次のとおりです：

```text
外部からの HTTP 書き込みリクエスト（例：POST /books）
  │
  ▼
[1. Trace / Timeout]        OpenTelemetry Span とリクエスト全体のタイムアウトを設定
  ▼
[2. Authenticate]           CredentialExtractor + identity.Pipeline で JWT / Session を検証
                            （失敗時は 401；ここでは「あなたは誰か」のみ確定）
  ▼
[3. Resolve Tenant]         トークン主張と候補ヘッダを照合し、現在の資格 Authority に照会して失効していないか確認
                            （クロステナントや停止済みは 403；ヘッダは常にただの候補ヒント！）
  ▼
[4. Resolve / Bind Scope]   イミュータブルな ScopeRef (TenantID, Kind, ID) を context にバインド
  ▼
[5. Entry Policy]           入口レベルの Permission を検証（デフォルト拒否、User の明示 Deny が最優先）
  ▼
[6. Decode / Validate]      リクエスト DTO をデコードして形式検証（不正なら DB 接続を消費せず即 400）
  ▼
[7. UOW 開始 (Command)]     Authority に revision を再検証 ──▶ 書き込み可能トランザクション開始 ──▶ transaction-local RLS 設定
  │   ├─ [7a. Resource Policy] データ内容に基づく認可（例：「著者本人のみ変更可」）が必要なら取得して検査
  │   ├─ [7b. Domain & Repo]   ドメインロジックを実行し、database.Current(work) 経由で書き込み
  │   └─ [7c. Local / Outbox]  ローカルイベントをキューイング；信頼性が必要なプロセス間イベントは同一 tx で Outbox 表に書き込み
  ▼
[8. Completion & Commit]    Flush ──▶ Local Events を排出 ──▶ ただ 1 回の Commit
                            （Commit 成功確定後のみ先へ進む！結果不明時は UOW_COMMIT_UNKNOWN）
  ▼
[9. シリアライズと 2xx 応答] HTTP レスポンス返却（バックグラウンド Worker が別途 Outbox を非同期配信）
```

> **アーキテクチャ上の鉄則**：このパイプラインのどの段階も省略したり順序を入れ替えたりしてはいけません。リクエストボディが自己申告した `tenant_id` をそのまま DB に書き込んではならず、Commit 前に `201 Created` を返してはならず、トランザクション成功前に直接 NATS へ送信してもいけません。

---

## 自分のプロジェクトに業務モジュールを追加する 6 ステップ

panGOlin で最初の本格的な業務機能（例：「注文 `orders`」）を開発する際は、次の順序で進めると迷いません：

1. **まず Domain と不変条件を書く**（`modules/orders/domain/`）：データ構造、コンストラクタの検証ルール、および自身の `Repository` インターフェース（Port）を定義します。フレームワークの DB パッケージは import しません。
2. **Application ユースケースを書く**（`modules/orders/application/`）：コンストラクタで `uow.UnitOfWorkManager` と `domain.Repository` を受け取り、`application.CommandResult`（書き込み）と `application.QueryResult`（参照）でトランザクション境界を囲み、重要操作に `policy.Require` を配置します。
3. **Infrastructure Repository を実装する**（`modules/orders/infrastructure/`）：`domain.Repository` を実装し、コールバックから渡される `work` context 経由で `database.Current(work)` と `database.CurrentOwner(work)` を呼んでパラメータ化 SQL を実行します。あわせて SQL マイグレーション（テナント / Owner 条件と一意制約を含む）を作成します。
4. **Transport エントリーポイントを接続する**（`modules/orders/transport/http/`）：`transport/http` パイプラインを使って認証・テナント解決・デコードを行い、Application サービスを呼び出します。
5. **panGOlin Module としてパッケージ化する**（`modules/orders/module.go`）：`ModuleMetadata()`、`DependsOn()` を宣言し、`Configure` でコンストラクタを登録します。他モジュールが注文サービスを呼ぶ必要がある場合のみ、インターフェースを `modules/orders/contracts/` に切り出して `b.Services().Export(...)` します。
6. **ルートモジュールへ組み込み検証する**：`modules/registry.go`（CLI 生成プロジェクトでは `pangolin module add` が自動更新）経由でルートモジュールの `DependsOn()` に `module.Of[orders.Module]()` を追加し、`go test ./...` と起動チェックを実行します。

---

## 動作する実例コードの参照順

上記の 5 層が実際の Go コードでどのように形になるかをすぐ確認したい場合は、リポジトリ同梱の `examples/bookstore` を**次の順番で**読んでみてください：

1. `examples/bookstore/domain/book.go` — 純粋なドメインルールの書き方。
2. `examples/bookstore/application/books.go` — `CommandResult` / `QueryResult` で Repository と Outbox イベントをどう繋ぐか。
3. `examples/bookstore/infrastructure/` — Repository が UOW から制御された Executor を取得する仕組み。
4. `examples/bookstore/transport/http/books.go` — HTTP リクエストが認証とテナント分離を経て Application に届く流れ。
5. `examples/bookstore/bootstrap/` — 最終的にすべてのコンポーネントを Module と Host に組み立てる方法。

## 次のステップ

- 最初のアプリを動かしたばかりなら、**[設定可能な挨拶サービスの構築](../tutorials/greeting-application.mdx)** でモジュール・DI・設定を実際に書いてみましょう。
- コア機構を体系的に深掘りしたい場合は、**[機能モジュール](../fundamentals/modules.md)** → **[依存性注入](../fundamentals/dependency-injection.mdx)** → **[Ambient Scope](../fundamentals/ambient-scope.md)** → **[トランザクションと Unit of Work](../data/unit-of-work.md)** の順に読み進めてください。

[書店の会計](../domain/checkout.mdx)では HTTP リクエストからユースケースとドメインルールを経てレシートを保存するまでを追えます。
