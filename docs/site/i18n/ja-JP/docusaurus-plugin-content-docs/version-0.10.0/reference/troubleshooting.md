---
title: トラブルシューティング（Troubleshooting）
sidebar_label: トラブルシューティング
description: 「環境・インストール -> モジュール・DI -> トランザクション・UOW -> セキュリティ・マルチテナント -> イベント・ジョブ」別に整理した迅速な診断ガイド：症状、根本原因、修正方法。
---

import Tabs from '@theme/Tabs';
import TabItem from '@theme/TabItem';

本ガイドでは、panGOlin 導入時によく遭遇するエラーメッセージと詰まりやすいポイントを整理しています。右上の検索バーにエラーコード（例：`UOW_BUSY`、`SCOPE_KIND_UNSUPPORTED`、`missing provider`）を入力して直接ジャンプすることもできます。

---

## 1. インストール・初期環境の問題

### `go get` または `go mod tidy` でパッケージをダウンロードできない
- **原因**: 現在のターミナルが `hello-pangolin` プロジェクトディレクトリにいない、Go バージョンが `1.27.4` 未満、またはローカルネットワーク／`GOPROXY` がモジュールプロキシや GitHub に到達できない。
- **修正**: `go version` と `go env GOPROXY` で環境を確認し、[インストールページ](../getting-started/installation.md) に従ってプロジェクトディレクトリ内で `go get github.com/pangolin-framework/pangolin@v0.10.0` を実行してください。

### `no Go files` エラー、または `go mod tidy` 実行後に依存関係が消える
- **原因**: `.go` ファイルを 1 つも作成する前に `go mod tidy` を実行すると、Go が未参照の `require` 行を削除してしまいます。
- **修正**: 先に [最初のアプリケーション](../getting-started/quickstart.mdx) に従って `main.go` を作成してから `go mod tidy` を実行してください。

### `APP_NAME` を設定してもプログラム出力が変わらない
- **原因**: 環境変数はそれを設定したターミナルセッション内でのみ有効であるか、実行ディレクトリが誤っています（既存パッケージサンプルを実行する場合は `examples/basics` ディレクトリにいる必要があります）。
- **修正**: **同じターミナルセッション内**で変数を設定して実行してください。

<Tabs groupId="os">
<TabItem value="powershell" label="Windows PowerShell">

```powershell
$env:APP_NAME = 'Reader'
go run .
Remove-Item Env:APP_NAME
```

</TabItem>
<TabItem value="bash" label="Linux / macOS (Bash)">

```bash
APP_NAME=Reader go run .
```

</TabItem>
</Tabs>

---

## 2. モジュール組み立てと依存性注入（DI）エラー

### 起動時に `missing provider X` が発生する
- **原因**: 可視範囲内のどのモジュールも型 `X` を提供していません。主に次の 2 パターンがあります。
  1. 具象型の所属モジュールの `Configure` で `module.AddSingleton`／`AddTransient`／`AddOperation` を呼び忘れている。
  2. モジュール間インターフェース契約について、**契約の所有者**が `b.Services().Export(...)` を呼び忘れているか、消費側モジュールの `DependsOn()` がその所有者に**直接**依存していない。
- **修正**: 契約所有者の `Export` と消費側の `DependsOn()` を確認してください（[依存性注入](../fundamentals/dependency-injection.mdx) 参照）。

### 起動時に `constructors must return concrete values` が発生する
- **原因**: `Add`／`AddSingleton` に渡したコンストラクタが具象型ではなくインターフェース（例：`func New() contracts.Catalog`）を返しています。
- **修正**: コンストラクタの戻り値を具象型（例：`*Service`）に変更してください。契約を公開する場合は所有モジュールで `Export` を呼ぶか、他モジュールから `module.As(contract)` で明示的に提供します。

---

## 3. トランザクションとユニットオブワーク（UOW）エラー

### 内側のサービスが失敗し、`if err != nil` で握りつぶしたのに外側のトランザクションまでコミットできないのはなぜですか？
- **原因**: デフォルトの `Required` は単一のルートトランザクションを共有します。内側で一度でも失敗すると、半端なデータの永続化を防ぐためルートトランザクションは不可逆的に **rollback-only** としてマークされます。
- **修正**: 同一のアトミック業務に属する場合はそのままエラーを返して全体をロールバックさせてください。そのサブステップを主処理と独立してコミットする必要がある場合は、`Propagation: uow.RequiresNew` を使用してください（[トランザクションとユニットオブワーク](../data/unit-of-work.md) 参照）。

### `UOW_COMMIT_UNKNOWN` を受け取った
- **原因**: Commit 応答の受け取り時にデータベース接続が切断またはタイムアウトし、実際に永続化されたかどうか確認できない状態です。
- **修正**: **絶対に新しいキーに変えて書き込みを再送しないでください！** 元の冪等キー／操作識別子を保持したまま、新しく認可された読み取り専用 UOW を開いて [Command の冪等性と結果突合](../data/idempotency.md) に従って結果を照会してください（注意：1 回照会して見つからなくても未コミットとは断定できません）。

### `RequiresNew` がタイムアウト・ハングする、または親トランザクションが書いた直後のデータを参照できない
- **原因**: `RequiresNew` は独立した接続と独立したトランザクションを取得します（`kernel/ambient` の Copy-on-Write チェーンで構築され、親ビューをロックも変更もしません）。これは **Savepoint ではない**ため、親トランザクションの未コミットデータは参照できません。接続プール容量が不足している場合（例：`MaxOpen < 2`、または並列 `RequiresNew` がプール上限を超過）や親と同じ行ロックを奪い合う場合は、タイムアウトまで待機することになります。また、子 `child` context を親の Executor オブジェクトへ混用して渡すことは禁止されています（`UOW_SCOPE_MISMATCH` が返ります）。
- **修正**: 接続プールに十分な余裕を確保し、親子で同一ロック行を更新しないようにし、各実行フローで必ず自身の `work` context を使用して適切な短い Timeout を設定してください。

### `UOW_BUSY`、`UOW_CLOSED`、または `UOW_RESOURCE_MISMATCH` を受け取った
- **`UOW_BUSY`**: **同一 UOW（同一接続）**内で新しい Scope を開かずに複数 goroutine から並列に SQL を発行した、または前回の `Query` で `rows.Close()`／`QueryRow` で `Scan` を呼び忘れた。 -> 同一 UOW 内では直列実行してすべてのカーソルを確実に閉じてください。複数 goroutine で並列に DB 操作を行う場合は、各 goroutine 内で `RequiresNew`（親コールバック終了前に完了を待機）または `uow.Detach(work)` を使って独立した UOW と接続を開いてください。
- **`UOW_CLOSED`**: コールバックの `work` context が `Within` の外へ持ち出された（例：親コールバック終了後もバックグラウンド goroutine が使い続けた）。 -> リクエスト内の並列処理であれば `WaitGroup` で完了を待ち、リクエストを超えるバックグラウンド実行であれば `uow.Detach` による独立フロー、または Outbox／Jobs 経由での実行に切り替えてください。
- **`UOW_RESOURCE_MISMATCH`**: 単一のルートトランザクション内で 2 つの異なるデータベース resource key を混用した。 -> panGOlin はクロス DB アトミックコミットを保証しないため、独立した操作に分割するか Outbox で連携してください。

---

## 4. Bookstore 環境・認証・マルチテナントエラー

### Bookstore デモ環境が起動しない、またはテーブルが見つからない
- **原因**: Docker Engine が起動していない、ローカルポート（`15542`／`14322`／`18180`／`18181`）が他プロセスに使用されている、または初期化手順が未実行です。
- **修正**: まずデモコンテナの状態を確認し、自身の API／Worker を停止したうえで [Bookstore チュートリアル](../tutorials/bookstore.md#1-デモサービスの準備) に従って再起動してください（既存の書籍データは保持されます。Docker Engine 全体のリセットは不要です）。

<Tabs groupId="os">
<TabItem value="powershell" label="Windows PowerShell">

```powershell
pwsh ./examples/bookstore/scripts/demo.ps1 status
```

</TabItem>
<TabItem value="bash" label="Linux / macOS (Bash)">

```bash
docker compose -p pangolin-bookstore-demo -f deploy/compose/ci.yaml ps
```

</TabItem>
</Tabs>

### API が `400`、`401`、または `403` を返す
- **`400 SCOPE_KIND_UNSUPPORTED`**: デフォルトの `tenant-only` Bookstore は `tenant` Kind のみを受け付け、他の Kind を暗黙に `tenant` へダウングレードしません。
- **`401 UNAUTHENTICATED`**: `Authorization: Bearer ...` ヘッダーが欠落している、またはローカルチュートリアル用トークンの 5 分の有効期限が切れています -> 再ログインして新しいトークンを取得してください。
- **`403 PERMISSION_DENIED`**: `X-Tenant-ID` 候補ヘッダーがログイン ID と一致しない（クロステナント試行）、または該当アクションの Permission が不足しています（User による明示的 Deny を含む）。

---

## 5. イベント・バックグラウンドジョブ・容量バックプレッシャーエラー

### 書籍作成が 201 を返したのにバックグラウンドデータが更新されない（または SignalR にプッシュが届かない）
- **原因**: バックグラウンド Worker が起動していない、NATS の `stream`／`subject`／`worker tenants` 設定が一致していない、または `--realtime` 生成プロジェクトで別途 Outbox Worker を起動し忘れています。
- **修正**: Worker ターミナルが稼働中かつ設定が一致していることを確認してください（ブローカーの ACK はコンシューマー完了を意味しません）。SignalR プロジェクトでは `jetstream.Route` を注入した `outbox.NewWorker` が起動していることを確認してください（[SignalR リアルタイム通知](../platform/realtime.md) 参照）。

### `JOB_CAPACITY_EXCEEDED` または `EVENT_CAPACITY_EXCEEDED`（HTTP 429）を受け取った
- **原因**: データベースレベルの有界キューがハード上限（保持期間内の終端レコードを含む）に達し、データベース保護のため Fail-closed バックプレッシャーが作動しました。
- **修正**: 呼び出し側は元の冪等キーを保持したままバックオフ付きでリトライしてください。運用側は `pending`/`dead` 件数・DB プール・`Retention` を確認し、下流のボトルネックを解消して滞留を排出させてください（再送重複排除ウィンドウ内のレコードを早期削除しないでください。詳細は [容量・シャットダウンとリカバリ](../platform/operations.md) 参照）。

### Job が `pending` のまま進まない、または失敗を繰り返して `dead` に入る
- **原因**: `DueAt` に達していない、`Deadline` を過ぎている、Payload スキーマ不一致、現在のサービス grant／Scope Provider 障害、または委任型 Job の元ユーザーが権限剥奪された可能性があります。
- **修正**: 上記条件を解消したうえで、`Deadline` 内の `dead` ジョブのみを対象に現在 owner の認可された UOW 内で手動 `Replay` を実行してください（同一トランザクションで Audit を記録）。`Deadline` を過ぎている場合は先に突合してから新しい操作を作成してください（[永続的バックグラウンドジョブ](../platform/jobs.md) 参照）。
