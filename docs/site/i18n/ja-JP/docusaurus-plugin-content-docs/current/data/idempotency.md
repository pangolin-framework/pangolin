---
title: Command の冪等性と結果突合（Idempotency）
sidebar_label: Command べき等性
description: データベースの一意制約と同一トランザクション内での結果保存により、決済や注文作成などの重要な書き込みを安全にリトライ可能にし、UOW_COMMIT_UNKNOWN 発生時にも確実に突合します。
---

> **アーキテクチャ上の位置づけ**：`HTTP エントリ（Idempotency-Key 付き）→ 権限検証 →` **`[ UOW 書き込み TX：冪等キー予約 + 業務書き込み + 保護済み結果の保存 ]`** `→ 同一 TX で Commit`
>
> **前提条件**：PostgreSQL UOW、信頼できる Scope、現在の action 認可チェック、および `persistence/idempotency.Migrations` のデプロイが必要です。

## なぜ Command の冪等性が必要なのか？

実際の本番障害を想像してみてください。顧客が「決済確定／注文確定」を押し、バックエンドは PostgreSQL で **Commit に成功** しましたが、フロントエンドへ HTTP 200 を返すまさにその瞬間にネットワークが切断（または Load Balancer がタイムアウト）しました。

このときクライアントには「接続タイムアウト」とだけ見えます。もしクライアントが同じリクエストを自動リトライすると：
- **冪等機構がない場合**：バックエンドがまったく同じ注文をもう 1 件作成し、二重決済が発生します！
- **「先に照会してから書く（Check-then-Act）」だけの場合**：2 つのリトライリクエストが同時に到達すると、双方が「まだ未処理」と照会してしまい、やはり二重決済が起きます！

panGOlin の `persistence/idempotency` は、**データベースの一意制約 + 同一トランザクション内での結果保存**によってこの問題を根本解決します。

```text
Command を受信 (operation, key, body)
  │
  ▼
[1. TX 内で DB 一意制約により key を先に予約]（キーは Tenant + Scope + Principal + operation + key を含む）
  ├─ 新規 key ──▶ 業務処理 work(workCtx) を実行 ──▶ 保護済み JSON 結果と業務／Outbox を「同一 TX で Commit」
  ├─ 同一 key かつ body フィンガープリントが完全一致：
  │     ├─ 完了済み ──▶ 現在の権限を再検証 ──▶ 元の成功結果をそのままリプレイ（replayed = true）、業務は再実行しない！
  │     └─ 並行実行中 ──▶ 先行保持者の Commit または Rollback を待機
  └─ 同一 key だが body 内容が異なる ──▶ 拒否して IDEMPOTENCY_CONFLICT を返却（古い key での別パラメータ悪用を防止）
```

---

## 1. `idempotency.Store` の組み立てと完全なサービスサンプル

### Store 組み立ての必須設定
`idempotency.New(cfg, authorize)` を呼び出す際は、以下を設定する必要があります。
- `MaxKeyBytes`、`MaxBodyBytes`：キーとリクエストボディのサイズ上限を制限し、悪意あるストレージ圧迫を防ぎます。
- `RetryWindow`、`Retention`：リトライウィンドウと保持期間（**`Retention` は `RetryWindow` より短くできません**）。
- `Protect` / `Unprotect`：結果保護関数——レスポンスに機密データが含まれる場合はデプロイ環境の暗号化器を接続します。非機密結果であっても明示的なエンコード戦略の指定が必要です。
- `authorize`：実行時および結果照会時の毎回、現在の操作権限を再確認します（古いキャッシュを使った権限剥奪の回避を防止）。

### 完全なサンプル：`orders/service.go`

以下の完全なファイルはプロジェクトの `orders/service.go` にそのまま配置してコンパイルできます。`application.CommandResult` と `CreateResult` 構造体を組み合わせることで、**トランザクションの Commit 成功が確定した後にのみ**上位へ結果を返却します。

```go
package orders

import (
	"context"

	"github.com/pangolin-framework/pangolin/application"
	"github.com/pangolin-framework/pangolin/persistence/idempotency"
	"github.com/pangolin-framework/pangolin/persistence/uow"
)

// CreateResult は冪等実行の戻り値をラップし、結果が「新規作成」か「安全なリプレイ」かを呼び出し元に伝えます。
type CreateResult struct {
	Payload  []byte // 安全にリプレイ可能な正規化 JSON レスポンス内容
	Replayed bool   // true はこの key がすでに成功済みで、業務を再実行せず元の結果をそのまま返したことを示す
}

// Service は注文アプリケーションサービスであり、UOW Manager と冪等 Store をコンストラクタ経由で明示注入します。
type Service struct {
	manager uow.UnitOfWorkManager
	keys    *idempotency.Store
}

func New(manager uow.UnitOfWorkManager, keys *idempotency.Store) *Service {
	return &Service{manager: manager, keys: keys}
}

// Create は単一のアトミックトランザクションで注文作成フローを保護します：
// 1. application.CommandResult が書き込み可能トランザクション（ReadWrite + Transactional）を開始します。
// 2. keys.Execute が業務実行前に DB 一意制約で key を予約します。
//    業務 work は渡されたトランザクションコンテキストのみを使用し、リプレイ可能な JSON payload を返します。
// 3. work が失敗した場合、トランザクション全体が Rollback され、詰まった pending key が残ることはありません。
func (s *Service) Create(
	ctx context.Context,
	key string,
	body []byte,
	work func(context.Context) ([]byte, error),
) (CreateResult, error) {
	return application.CommandResult(ctx, s.manager, func(workCtx context.Context) (CreateResult, error) {
		payload, replayed, err := s.keys.Execute(workCtx, "orders.create", key, body, work)
		if err != nil {
			return CreateResult{}, err
		}
		return CreateResult{Payload: payload, Replayed: replayed}, nil
	})
}
```

> `Service.Create` を呼び出す前に、エントリポイント側で[HTTP リクエストパイプラインと Endpoints](../security/http-and-audit.md)に従い認証と Tenant／Scope バインディングを完了している必要があります。

---

## 2. 冪等キーのスコープとフィンガープリント規則

1. **複合一意キーが完全なアイデンティティ境界を網羅**：データベースの一意キーには **`(TenantID, ScopeKind, ScopeID, PrincipalKind, PrincipalID, operation, key)`** が含まれます。異なるテナント、異なる Scope、あるいは異なるユーザーが偶然同じ文字列 key を使っても完全に隔離され、他者のレスポンス結果が見えてしまうことは決してありません。
2. **リクエスト `body` は有効な JSON である必要がある**：
   - JSON オブジェクトのフィールド順序はフィンガープリントに影響しませんが、数値はリテラル表現が保持されます（例：`10` と `10.0` は異なります）。初回 `Execute` に入る前に自前の DTO 正規化を済ませてください。
   - 同じ key で 2 回目に異なる内容を送った場合、即座に `IDEMPOTENCY_CONFLICT` が返されます。
3. **失敗時は自動で Rollback-only にマーク**：`Execute` のどのステップで失敗してもルートトランザクションは rollback-only に設定されます。外側がエラーを捕捉しても、中途半端な pending key が DB にコミットされることはありません。

---

## 3. `UOW_COMMIT_UNKNOWN` 受信時の突合方法

書き込み呼び出しが `uow.ErrCommitUnknown` を返した場合、トランザクションは成功している可能性も失敗している可能性もあります。このときは**元の `key` を保持したまま**、新たに認可済みの**読み取り専用 UOW** を開き、`Store.Query(ctx, operation, key)` を呼んで突合します。

| 返却状態（`State`） | 意味 | アプリケーション側の対処 ✅ |
|---|---|---|
| `succeeded` | 元のトランザクションは実際に Commit 成功していた | `Payload` が復号／デコード済みの元の成功結果です。安全にクライアントへ返し、**再実行しないでください**。 |
| `in_progress` | 元のトランザクションがまだ実行中または終了処理中 | 短いバックオフを挟んで待機し、同じ `key` で有界回数の再照会を行います。 |
| `unknown` | データベース上にレコードが見つからない | **重要**：レコードが見つからなくても元の操作が永続化されていない 100% の証明にはなりません（レプリケーション遅延やネットワーク分断など）。「未発生」と決めつけず業務上の突合フローへ進んでください。 |
| `expired` | `Retention` 保持期限を超過している | システムは同じ key による重複防止を保証できなくなったため、自動リトライを停止し手動または業務ルールで対処します。 |

> **実行可能サンプル（`v0.12.0-dev`）**：`examples/basics` で `go run ./commit-unknown` を実行すると、Docker 不要の SQLite で `uow.ErrCommitUnknown`、`transport/http.WriteError` の HTTP `503` Problem Details、`idempotency.Store.Query` による突合（`succeeded` / `unknown`）を実測できます。

---

## 4. セキュリティと外部副作用の注意点

- **リプレイ時も現在の権限を再検証しなければならない**：`Execute` のリプレイおよび `Query` 照会の双方で `authorize` が再呼び出しされます。ユーザーが送信成功した直後に管理者から権限剥奪された場合、コミット済みデータは削除されませんが、そのユーザーが古い冪等キーを使って結果を再度読み出すことはできなくなります。
- **外部決済／メール送信には引き続き外部冪等キーが必要**：この仕組みが保護するのは自社の業務 DB と Outbox です。サードパーティの決済 API やメール API を呼ぶ場合は、「同一トランザクションで Outbox に書き込み + バックグラウンド Worker が安定した外部冪等キー付きで送信」という 2 段階パターンを採用してください。詳細は[高信頼イベント配送の組み立て](../events/reliable-delivery.md)をご覧ください。

## 次のステップ

**[データベースマイグレーションのデプロイ](migrations.md)** へ進み、Goose とグローバルデプロイロックを使って `idempotency.Migrations` を含むすべての Schema を安全に適用する方法を学びましょう。
