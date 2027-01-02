---
title: 信頼性の高いイベント配送の組み立て（Local Event・Outbox・Inbox）
sidebar_label: 信頼イベント配信
description: Local Event Bus、有界 Outbox／Inbox Store、PostgreSQL UOW を一体化して接続する完全な実装例と、リーストークン・行ロック処理・デッドレター手動再送の仕組みを詳しく解説します。
---

> **アーキテクチャ上の位置づけ**：`Application トランザクション内` **`[ Local Bus + Outbox Publisher ]`** `→ UOW Completion（同一トランザクション永続化）→` **`[ Outbox Worker（短時間 tx クレーム + tx 外 Broker 送信）]`** `→` **`[ Inbox Receiver（署名検証・永続化・重複排除）+ Inbox Worker（同一 tx 行ロック処理）]`**
>
> **前提条件**：先に[イベント形式サンプル](integration-events.mdx)をお読みください。本ページは PostgreSQL / NATS アプリケーションを対象としており、信頼済み Scope、適用済みの `events/postgres.Migrations`（キャパシティマイグレーション含む）、および権限分離された `appPool` / `queuePool` が必要です。

## なぜ「2 つの DB Pool」と「Bus/Publisher の UOW Resource 接続」が必要なのか？

panGOlin のイベント組み立てに初めて触れる開発者からよく寄せられる 2 つの疑問にお答えします：
1. **なぜ `outbox.Publisher` を作って直接呼び出すだけではダメで、わざわざ `eventpg.Resource` でラップして `uow.NewManager` に渡すのか？**
   `Local Bus` と `Outbox Publisher` を UOW Resource に接続して初めて、フレームワークが**単一のトランザクション完了フェーズ**内で「Flush → Local Events の排出 → 検証と同一トランザクションでの Outbox 書き込み → 唯一の Commit」を実行できるためです。この配線なしに `publisher.Publish` を呼ぶと、フレームワークは即座に拒否し、信頼性のない直接 Broker 送信へフォールバックすることは決してありません。
2. **なぜ `appPool` と `queuePool` を分けるのか？**
   - **`appPool`（業務最小権限アカウント）**：完全な owner RLS によって保護され、通常の業務トランザクションと同一トランザクションでの Outbox 書き込みを実行します。
   - **`queuePool`（キュー運用アカウント）**：バックグラウンドの Outbox クレーム、Inbox 受信、リトライ、キャパシティ管理を担当します（**一般の業務 Repository には絶対に渡さないでください**）。両者は同一の業務データベースを指しており、DB 間をまたぐ原子性は保証しません。

---

## 1. 完全な組み立てファイル：`setup/events.go`

以下の完全なファイルはそのまま Go module に配置できます（`go build ./...` を実行するだけで組み立てを検証できます）：

```go
package setup

import (
	"time"

	"github.com/pangolin-framework/pangolin/events/distributed"
	"github.com/pangolin-framework/pangolin/events/local"
	"github.com/pangolin-framework/pangolin/events/outbox"
	eventpg "github.com/pangolin-framework/pangolin/events/postgres"
	"github.com/pangolin-framework/pangolin/persistence/postgres"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/jackc/pgx/v5/pgxpool"
)

// EventServices は PostgreSQL UOW、ローカルイベントバス（Local Bus）、および有界 Outbox/Inbox Store を一体化して接続します。
// 呼び出し元は事前に events/postgres.Migrations と CapacityMigrations をデプロイし、registry に全イベント Schema を登録しておく必要があります。
func EventServices(
	appPool, queuePool *pgxpool.Pool,
	registry *distributed.Registry,
	bus *local.Bus,
	retry outbox.Policy,
	capacity eventpg.Capacity,
) (uow.UnitOfWorkManager, *outbox.Publisher, *eventpg.Store, error) {
	// ステップ 1：容量上限（Bounded Capacity）で保護された Outbox/Inbox Store を構築。
	// 滞留が上限に達すると新規書き込みを拒否（429 を返却）して業務トランザクションをロールバックし、無制限なキュー増大による DB パンクを防ぐ。
	store, err := eventpg.NewBoundedStore(queuePool, retry, capacity)
	if err != nil {
		return nil, nil, nil, err
	}
	// ステップ 2：Outbox Publisher を構築し、イベント Schema Registry と Store にバインド。
	publisher, err := outbox.NewPublisher(registry, store)
	if err != nil {
		return nil, nil, nil, err
	}
	// ステップ 3：基本の postgres.Resource を eventpg.Resource でラップし、
	// Local Bus と Outbox Publisher を UOW の完了フェーズ（Completion）へ正式に接続。
	resource := &eventpg.Resource{
		Base:      &postgres.Resource{Pool: appPool},
		Local:     bus,
		Publisher: publisher,
	}
	// ステップ 4：Application Service で使用する統合済み UOW Manager を構築。
	manager, err := uow.NewManager(resource, uow.DefaultOptions{
		DefaultTimeout:      5 * time.Second,
		CleanupTimeout:      time.Second,
		HookTimeout:         time.Second,
		MaxRequiresNewDepth: 2,
	})
	if err != nil {
		return nil, nil, nil, err
	}
	return manager, publisher, store, nil
}
```

### パラメータ設定のチェックポイント
- **`capacity`（有界バックプレッシャー）**：Outbox と Inbox の上限はいずれも正の整数である必要があり、デプロイ時に `eventpg.CapacityMigrations`（サブディレクトリ `capacity_migrations`）を併せて適用する必要があります。キューが満杯になると `429` を返し、該当の業務トランザクションをロールバックします。
- **`registry`（イベント契約登録）**：すべての `distributed.Schema{Type, Version, Required, Validate}` を明示的に登録してください。公開済みの `(Type, Version)` を後から書き換えてはなりません。
- **`retry`（リトライポリシー）**：`Lease`、`SendTimeout`、`RetryInitial`、`RetryMax`、`MaxAttempts` はすべて正の値であり、かつ **`SendTimeout < Lease` を厳密に満たす必要**があります（送信タイムアウト前にリース期限が切れて二重取得されるのを防ぐため）。`JitterFraction` は `0–1` の範囲である必要があります。
- **業務ロジック内での呼び出し方法（1 行での簡潔な発行）**：書き込み可能な UOW コールバック内で業務データを書き込んだ後、デフォルト Producer をバインドした context 対応ヘルパーから JSON イベントを直接発行します：

```go
if err := publisher.ForProducer("bookstore").PublishJSON(workCtx, "bookstore.book.created", 1, book); err != nil {
	return err
}
```

`PublishJSON`（および内部の `distributed.NewEnvelope`）は `scope.Current(workCtx)` から信頼済み Tenant / Scope を、`uow.Current(workCtx)` から現在の OperationID をデフォルトの `CorrelationID` / `CausationID` として自動設定し、イベント ID と UTC 時刻を生成して `payload` を JSON シリアライズした上で `publisher.Publish` に渡し、完全な Registry Schema 検証・owner 照合・W3C `traceparent` 注入を実行します。有効な UOW または Scope が欠落している場合は一律 fail-closed で拒否されます。フィールドを手動で上書きしたい場合は `distributed.WithCorrelationID(...)`、`WithCausationID(...)`、`WithEventID(...)` などのオプションを渡すか、`distributed.Envelope` を直接組み立てて `publisher.Publish(workCtx, envelope)` を呼び出してください。

---

## 2. ローカルイベント（Local Event）：同一プロセス・同一トランザクションでのモジュール連携

「**メインの業務処理と同一トランザクションで成功またはロールバックさせなければならない**」同一プロセス内の後続処理（例：注文作成時に同じモノリス内の統計集計を同期更新するなど）に適しています：

- `local.NewBus(Limits, handlers...)` で登録を封止します。各ハンドラーは具体的な Go イベント型にバインドされ、`Priority` 値が小さいものから先に実行されます（同値の場合は登録順）。
- 業務コールバック内で `bus.Enqueue(workCtx, evt)` を呼び出してキューに入れます。**`SaveChanges` では Local Events は配送されず**、UOW 完了フェーズに入ったときにのみ FIFO 順で反復排出・フラッシュされます。
- `MaxEventsPerUOW` / `MaxDispatchDepth` の超過、またはいずれかのハンドラーがエラーを返した場合、トランザクション全体が失敗してロールバックされます。
- **❌ Local Event Handler 内でロールバックできない外部副作用を実行してはなりません**（実際のメール送信や外部決済 API 呼び出しなど）——それらは Outbox Integration Event として発行してください！

---

## 3. Outbox Worker と Inbox Consumer：なぜ両者のトランザクション設計は「真逆」なのか？

これは分散システムで最も重要なアーキテクチャ概念の 1 つです。両者の違いを確実に押さえてください：

```text
[ Outbox Worker（送信側）：短時間 tx でクレーム ──▶ ロック解放・tx 外で Broker へ送信 ──▶ lease_token を検証して sent 更新 ]
  理由：NATS へのネットワーク I/O を挟みながら DB トランザクションや行ロックを長時間握り続けてはならないため！

[ Inbox Consumer（受信側）：Receiver が署名検証・永続化後に ACK ──▶ Worker が「同一業務 tx 内で行ロックを保持」して業務処理 + processed 記録 ]
  理由：業務データの更新と「このイベントを処理済みにする」記録は原子的に一致させる必要があり、処理完了後にマーク漏れすると二重課金などが起きるため！
```

### Outbox Worker の要点
- `outbox.NewWorker(store, broker, retry, workerName, authorize)`：クレームのたびに一意の **`lease_token`** を生成し、**トランザクション外**で Broker に送信します。Broker が永続化とルーティングの成功を確認した場合にのみ、同じ `lease_token` を使って `sent` に更新します。万が一ある Worker がタイムアウトで停止しても、その古い token で別 Worker が引き継いだ新しいリースを上書きすることはできません。
- NATS Stream では `FileStorage` を有効にし、`subject` / `stream` / `durable consumer` の設定を一致させる必要があります。シャットダウン時は先にクレームを停止し、Drain 完了後に Pool と NATS 接続を最後に閉じます。

### Inbox Receiver & Worker の要点
- **Receiver（受信重複排除）**：`inbox.NewReceiver(store, registry, group, verify, alert)` は完全な Envelope と信頼済み producer を検証し、Inbox テーブルへ永続化してから ACK を呼び出します。`verify` は Broker の ACL / session / route などの信頼できる情報に基づいて判定する必要があり、**`Envelope.Producer` をそのまま鵜呑みにしてはいけません**。同一の `(group, event_id)` は自動で重複排除され、同じ ID なのに内容が異なる場合は隔離して `alert` を発火します。
- **Worker（同一トランザクション処理）**：`inbox.NewWorker(store, manager, group, bind, handler, maxAttempts, retry)` は実行のたびに `bind` を通じて新しいサービス context を生成し、現在の Scope を再検証します（終了済みの HTTP context は再利用しません）。認可拒否や確定済みロールバックの場合は有界のバックオフまたは隔離を行い、1 件のポイズンメッセージでキュー全体が詰まるのを防ぎます。`Commit Unknown` が発生した場合は、安易に失敗扱いしたり状態をリセットしたりしません。
- イベントおよびバックグラウンドジョブでは `distributed.Execution.Run` を使用してサービス ID と Scope を統一的に再バインドし、新しいルート UOW のアドミッション後にアクションを再検証できます（ユーザー委任型ジョブではユーザーの現在の資格も追加で検証します）。

---

## 4. At-Least-Once 配送・デッドレター再送・保持ポリシー

1. **外部副作用における冪等性の責任**：Outbox / Inbox が保証するのは **at-least-once（少なくとも 1 回）** の配送であり、エンドツーエンドの exactly-once は主張しません。Consumer が外部決済やメール送信を呼び出す場合は、`inbox.ExternalKey(group, event, operation)` で安定した外部冪等キーを生成して冪等性対応プロバイダーに渡すか、再度 Outbox 経由で配送してください。
2. **デッドレターの手動再送（ReplayDead）**：`eventpg.NewMaintenance(...).ReplayDead` を通じて独立した運用 UOW（`queuePool` を使用）で実行し、信頼済み owner、専用 Permission、および同一トランザクション Audit が必要です。再送時は元の `EventID`、バージョン、完全な Envelope が保持され、すでに `processed` となったイベントはリセットできません。
3. **削除と保持ウィンドウ（Purge）**：`Purge` は保持期限を超過した `sent` / `processed` レコードのみを削除し、`pending` / `dead` は一律保持します。**Inbox の保持期間は「Broker 保持期間 + 手動再送ウィンドウ」より長く**設定してください。Inbox レコードを早く消しすぎると、再送されたメッセージが新規イベントと誤認される恐れがあります。

:::tip[New in v0.9.0]

`outbox.NewPublisherWithAdmission` に `broker.CheckPayload` を渡し、コミット前に Envelope 全体とメッセージ ID、期待する Stream のヘッダーを含むサイズを検査します。オフラインの送信元では `nats.PayloadAdmission(stream, limit)` にサーバーと Stream の上限の小さい方を指定します。超過するとコミットできません。[取り消した Nested](../data/nested-uow.md) の Outbox は残りません。

[Domain Event の SQLite 例](../domain/domain-event.md)でコミット前の処理順序を追い、成功時と失敗時の注文と領収書を比較できます。

:::

> **Docker 不要のエンドツーエンドサンプル（`v0.12.0-dev`）**：`examples/basics` で `go run ./outbox-inbox` を実行すると、実 SQLite 上で `events/database.NewBoundedStore`、`outbox.Worker` のリース配送、`inbox.Receiver` の重複排除・内容衝突アラート、`inbox.Worker` の同一トランザクション投影（M1 手書き `examples/bookstore/infrastructure/replication.go` の代替）を通しで検証できます。

## 次のステップ

- Command の重複送信防止をまだ確認していない場合は、**[Command 冪等性と結果突合](../data/idempotency.md)** へお進みください。
- バックエンドでコミット完了したイベントをブラウザへリアルタイムにプッシュしたい場合は、**[SignalR リアルタイム通知](../platform/realtime.md)** をお読みください。
- スケジュール実行やイベント駆動以外のバックグラウンドタスクが必要な場合は、**[永続バックグラウンドジョブ](../platform/jobs.md)** をお読みください。
