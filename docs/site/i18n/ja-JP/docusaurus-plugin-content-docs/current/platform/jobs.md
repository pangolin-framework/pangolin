---
title: 永続化バックグラウンドジョブ（Jobs）
sidebar_label: ジョブと Cron
description: 遅延実行や長時間かかるタスクを業務データと同一トランザクションで PostgreSQL キューに書き込み、独立したサービス資格とリーストークンで確実に実行し、リトライ・キャンセル・リプレイを安全に管理する方法を学びます。
---

> **アーキテクチャ上の位置づけ**：`API 書き込みトランザクション内（store.Enqueue が業務データと同一トランザクションでコミット）→` **`[ PostgreSQL Jobs Queue → 独立 jobs.Worker（短リース取得 + サービス権限再検証 + 有界リトライ）]`**
>
> **事前の推奨事項**：先に [PostgreSQL の組み立て](../data/postgresql.md)と[リソース Scope](../security/resource-scopes.md)を完了してください。

## なぜ単に `go sendReceipt()` を書くだけではダメなのか？

Go では goroutine を簡単に起動できるため、領収書メールの送信、レポート生成、外部 Webhook 呼び出しを `go func() { ... }()` と書いてしまいがちです。しかし本番環境では、これによって 4 つの致命的な問題が発生します。
1. **プロセス再起動で消滅する**：Pod のローリングアップデートや OOM 再起動が起きると、メモリ上の goroutine は痕跡を残さずすべて消失します。
2. **バックプレッシャー制御不能**：瞬間的に 10 万件のリクエストが来ると 10 万個の goroutine が生成され、外部サービスと自社の DB を直撃してダウンさせます。
3. **終了済みの HTTP Context の再利用**：HTTP レスポンス `200` を返した瞬間に `r.Context()` がキャンセルされるため、バックグラウンド goroutine は実行直後に失敗します。
4. **業務処理がロールバックされても実行される**：データベースのトランザクションが後からロールバックされたのに、起動済みの goroutine がすでに顧客へ領収書を送信してしまいます！

panGOlin の `platform/jobs` は「**業務と同一トランザクションでの永続受付 + リース制 Worker + 独立した再認可**」によってこれら 4 つの問題を根絶します（**at-least-once 少なくとも 1 回実行**を採用しているため、外部呼び出しには必ず `job.ID` を安定した冪等キーとして渡す必要があります）。

---

## 1. ジョブ用テーブルのデプロイ

デプロイ手順では、`platform/jobs/postgres.Migrations` の `migrations` サブディレクトリを、Tenant・Scope Catalog・Audit とともに[データベースマイグレーション](../data/migrations.md)の単一 Goose Runner へ渡し、`jobs` が `scope` に依存することを宣言します。API と Worker の DB 接続アカウントはいずれも table owner や superuser であってはなりません。

---

## 2. 完全な組み立て例：`setup/jobs.go`

以下の完全なファイルをご自身のプロジェクトの `setup/jobs.go` に配置できます（`go build ./...` でそのまま検証可能です）。渡された `sendReceipt` は、冪等性をサポートする外部サービスに対して `job.ID` を `idempotencyKey` として渡す必要があります。

```go
package setup

import (
	"bytes"
	"context"
	"encoding/json"

	"github.com/pangolin-framework/pangolin/platform/jobs"
	jobpg "github.com/pangolin-framework/pangolin/platform/jobs/postgres"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Receipt はバックグラウンドジョブ payload のバージョン付きデータ構造です（業務パラメータのみを含め、資格情報や権限は含めません）。
type Receipt struct {
	ReceiptID string `json:"receipt_id"`
}

// ReceiptWorker は永続化 Job Store とバックグラウンド Worker を組み立てます。
// 注意：この関数は組み立てのみを行い、DB 接続、マイグレーション実行、Worker 起動は行いません。
// queuePool は所属するデータベースモジュールが所有し、停止 Drain 後にクローズされます。
func ReceiptWorker(
	queuePool *pgxpool.Pool,
	config jobs.Policy,
	bind jobs.Bind,
	checkActor jobs.CheckActor,
	authorize func(context.Context, string) error,
	sendReceipt func(context.Context, string, string) error,
) (*jobpg.Store, *jobs.Worker, error) {
	if sendReceipt == nil {
		return nil, nil, jobs.ErrInvalid
	}

	// ステップ 1：厳格な Payload デコーダ（未知フィールドおよび空値を拒否）を定義し、受付検証と実行時デコードの両方に使用する。
	decode := func(raw json.RawMessage) (Receipt, error) {
		var receipt Receipt
		decoder := json.NewDecoder(bytes.NewReader(raw))
		decoder.DisallowUnknownFields()
		if decoder.Decode(&receipt) != nil || receipt.ReceiptID == "" {
			return receipt, jobs.ErrInvalid
		}
		return receipt, nil
	}

	// ステップ 2：バージョン付き Job Registry を作成する（1 件あたりの payload 上限を 64 KiB に設定）。
	registry, err := jobs.NewRegistry(64*1024, jobs.Definition{
		Type:     "receipt.send",
		Version:  1,
		Validate: func(raw json.RawMessage) error { _, err := decode(raw); return err },
		Handle: func(ctx context.Context, job jobs.Job) error {
			receipt, err := decode(job.Payload)
			if err != nil {
				return err
			}
			// 安定した job.ID を外部冪等キーとして渡し、少なくとも 1 回実行（at-least-once）による重複送信を防ぐ。
			return sendReceipt(ctx, receipt.ReceiptID, job.ID)
		},
	})
	if err != nil {
		return nil, nil, err
	}

	// ステップ 3：PostgreSQL Job Store と Worker を作成する。
	store, err := jobpg.NewStore(queuePool, registry, config, authorize)
	if err != nil {
		return nil, nil, err
	}
	worker, err := jobs.NewWorker(store, registry, config, "receipts", bind, checkActor, nil)
	if err != nil {
		return nil, nil, err
	}
	return store, worker, nil
}
```

### 押さえておくべき 2 つのセキュリティコールバック：`bind` と `authorize`

- **`bind`（実行側の再認可）**：Worker が Job を 1 件取得するたびに、**信頼されたサービス資格情報**から新しい context を作成し、現在の Tenant／組織資格に基づいて `Bind(job.Owner)` をやり直して `jobs.execute` 権限を検査します。組織レベルの Job の場合は、現在有効な組織サービス grant が必須です（tenant scope へフォールバックしてはなりません）。
- **`authorize` と `checkActor`**：`authorize` は `jobs.enqueue`、`jobs.cancel`、`jobs.replay` を検査します。ある Job がユーザー代理実行（`Delegated: true`）の場合、`checkActor` がそのユーザーに現在も資格があるか追加で照合します（退職済みユーザーのスケジュールジョブが動き続けるのを防ぎます）。

---

## 3. 有界上限の設定（`jobs.Policy` の推奨初期値）

panGOlin は無制限なキューを拒否するため、すべてのパラメータに正の値を明示する必要があります（`JitterFraction` は `0–1`）。次の初期値から始めて、実測負荷に応じて調整してください。

| パラメータ種別 | 推奨初期値 | 設計上の理由と制約 |
|---|---|---|
| `Lease`／`ExecutionTimeout`／`CleanupTimeout` | `30s`／`20s`／`5s` | **`Lease` は必ず `ExecutionTimeout + CleanupTimeout` より厳密に大きくする**必要があります。そうしないと Handler のクリーンアップ完了前にリースが切れ、別 Worker に引き継がれてしまいます。 |
| `PollInterval` | `100ms` | ジョブがない場合のポーリング間隔 |
| `Concurrency`／`BatchSize` | `4`／`32` | 並列度を厳格に制御し、テーブル全体を一度にメモリへ読み込まない |
| `MaxAttempts`／`RetryInitial`–`RetryMax`／`JitterFraction` | `8`／`250ms`–`30s`／`0.2` | 指数バックオフ＋ランダムジッターでリトライ雪崩を防止 |
| `MaxPending`／`Retention` | `100000`／`720h` | `MaxPending` には保持期間中の全レコードが含まれます。上限到達時は即座に `JOB_CAPACITY_EXCEEDED`（HTTP 429）を返し、データベースを保護します。 |

---

## 4. 業務トランザクションでの受付・起動・安全な終了処理

### 受付（業務データと同一トランザクション）
認可済みの書き込み可能な UOW コールバック内で `store.Enqueue(work, job)` を呼び出します。
- `job.Owner` と `job.Actor` は `scope.Current(work)` の `Ref` と `Principal` と一致している必要があります。`DueAt` は最短実行時刻であり、`Deadline` は `DueAt` より後でなければなりません。
- 業務データの書き込みと Job の書き込みは**同一トランザクションでコミット／ロールバック**されます。トランザクションが失敗した場合、ゴースト Job が残ることは決してありません。
- API リクエストとバックグラウンド実行を 1 本の分散トレースとして繋ぎたい場合は、受付時に `observability.OperationID(work)` と `observability.TraceParent(work)` を `job.OperationID`／`job.TraceParent` に設定してください（トレース相関専用であり、認可の根拠には使用しません）。

### 起動とグレースフルシャットダウン
- Worker プロセスの `Module.Start` で `worker.Start()` を呼び出し、`worker` を Runtime のシャットダウン Participant として登録します。
- Handler 内部でデータベースの読み書きが必要な場合は、Handler 内で明示的に新しい `application.Command`／`Query` を開始してください（Job 状態と業務トランザクションは分離されており、プロセスを跨いだアトミックコミットは主張しません）。
- 停止順序：Ready 取り下げ → 新規取得停止 → Drain（実行中 Handler の完了待ち）→ タイムアウト時キャンセルおよび有界クリーンアップ完了待ち → 有効な lease token で未完了リースを返却 → 最後に DB をクローズ。

### キャンセル・デッドレター再送・クリーンアップ
- 現在の owner の認可済み書き込み UOW 内で `store.Cancel(ctx, id, trace)` または `store.Replay(ctx, id, trace)` を呼び出します。必須の Audit 記録と状態更新は同一トランザクションでコミットされます。
- `Replay` は **`Deadline` 内の `dead` ジョブのみ**を受け付けます（元の ID／owner／schema を維持）。すでに Deadline を過ぎている場合は、古い期限を密かに延長するのではなく、先に突合（Reconcile）を行ってから新規操作として作成してください。
- `Purge` は `Retention` を過ぎた成功／キャンセル終端状態のみを削除し、`dead` レコードは人手による調査と監査のため常に保持されます。

## 5 フィールド Cron・タイムゾーン／DST・テナント別展開

:::tip[New in v0.4.0]
`v0.4.0` では `platform/jobs` に純標準ライブラリ製 5 フィールド Cron パーサ（`robfig/cron` 不使用）と `CronScheduler`、および 3 データベース対応 `CronStore`（マイグレーション `4700005_jobs_cron.sql`）を追加しました。
:::

- **IANA タイムゾーンと DST 対応**：`jobs.ParseCron` と `CronSchedule.Next(after, loc)` は夏時間のスキップ・重複を正確に処理し、`@hourly`／`@daily`／`@weekly`／`@monthly`／`@yearly` にも対応します。
- **Misfire とマルチインスタンス重複防止**：`MisfireSkip`・`MisfireFireOnce`・有界 `MisfireFireAll` に加え、`platform/lock.Locker` リーダー選出と冪等な `dispatch_key` で重複発火を防ぎます。
- **テナント別障害分離ファンアウト**：`PerTenant: true` により各テナントのタイムゾーンと正確な `ScopeRef` で個別展開し、1 テナントの障害が他へ波及しません。

## 次のステップ

- **[オブザーバビリティとヘルスチェック](observability.mdx)** へ進み、バックグラウンドジョブと API 間の完全なトレース追跡とキュー滞留アラートの監視方法を学びましょう。
- 容量上限 429 や Broker 切断が発生した際の緊急対応は **[容量・停止・復旧](operations.md)** を参照してください。
