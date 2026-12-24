---
title: Nested で任意の処理だけを取り消す
sidebar_label: ネスト UOW
description: クーポン適用を例に、部分ロールバック、注文全体のロールバック、コミット結果不明を判別します。
---

:::tip[New in v0.9.0]

期限切れのクーポンは破棄して注文を続けます。注文自体が失敗した場合は、有効なクーポンも未使用に戻します。`Nested` を使えば、どちらも 1 つの DB トランザクションで扱えます。

:::

## コミットの範囲を選ぶ

| 要件 | 伝播モード | 内側の成功後に外側がロールバックした場合 |
|---|---|---|
| 注文には在庫確保が必須 | `Required` | 在庫確保も取り消す |
| 期限切れでも通常価格で購入可能 | `Nested` | 適用済みの割引も取り消す |
| 試行を独立して記録する | `RequiresNew` | コミット済みの記録は残る |

## 想定した失敗のときだけ続行する

[作業単位](unit-of-work.md)に従って Manager を構成し、認可済みの Scope を持つ `ctx` をアプリケーション層の次の関数に渡します。各処理は受け取った context で Repository を呼び出します。書き込み用 Command がすでにあれば、外側の `Within` はそのトランザクションに参加し、最終結果は呼び出し元で確定します。

```go
package example

import (
    "context"
    "errors"

    "github.com/pangolin-framework/pangolin/persistence/uow"
)

var ErrCouponExpired = errors.New("coupon expired")

type Step func(context.Context) error

func Checkout(ctx context.Context, m uow.UnitOfWorkManager,
    reserve, redeem, save Step) error {
    return m.Within(ctx, uow.Options{Mode: uow.ReadWrite}, func(order context.Context) error {
        if err := reserve(order); err != nil {
            return err
        }
        err := m.Within(order, uow.Options{Propagation: uow.Nested}, redeem)
        if stop := uow.RollbackStatus(order); stop != nil {
            return errors.Join(stop, err)
        }
        if err != nil {
            var undone *uow.NestedRollbackError
            if !errors.As(err, &undone) || !errors.Is(undone.Cause, ErrCouponExpired) {
                return err
            }
        }
        return save(order)
    })
}
```

`redeem` が `ErrCouponExpired` を返した場合は、取り消しを確認してから `save` を呼びます。`redeem` の成功後に `save` が失敗すると、在庫確保とクーポン使用の両方を取り消します。DB をロールバックしても Go オブジェクトへの変更は残るので、確定した状態か[不変のスナップショット](value-objects.md)から合計を計算します。

## ロールバックが必須の状態を伝える


- `scope.SetRollbackOnly(cause)` は最も近い Nested を、なければルートをマークします。`Required` の通常の業務エラーも同じです。`uow.RollbackStatus(ctx)` が `ErrNestedRollbackOnly` に一致した時点で、その分岐は成功できません。終了後は親の context で親の状態を確認します。
- 注文全体を取り消す場合は `uow.ForceRootRollback(ctx, cause)` の戻り値を確認します。受理時は `nil`、完了処理中は `ErrBusy`、終了後は `ErrClosed` です。ルートが `ErrRollbackOnly` になると、同じ context からはどの伝播モードにも入れません。
- HTTP の `transactionCode` が `UOW_ROLLBACK_ONLY` なら送信を止め、「この注文は確定できません」と表示します。`outcome` または `relatedTransactions` のいずれかが `unknown` なら「結果を確認中」と表示し、各 `operationId` と[元の冪等キー](idempotency.md)で照合します。親がロールバック済みでも独立した処理の結果が不明なら HTTP 503 になります。

## イベントとコールバックの実行時点

成功した分岐の Local Event と Outbox は順番を保って親に合流します。取り消した分岐のイベントは配信されませんが、ルート終了後に `OnFailed` と `OnDisposed` が順に呼ばれます。`ScopeID` で登録元、`OperationID` でルートを追跡できます。`SaveChanges` は現在のトランザクションへの書き出しだけを行います。Handler 内の `Required` は同期で呼び出し、戻る前に処理を終えて Rows を閉じてください。

## 制限とトラブル対処

- `Nested` は書き込み可能な親の接続を使用します。親がない場合は `ErrRequired`、アダプターが未対応なら `ErrNestedUnsupported` です。親子の並行利用、DDL、手動のトランザクション制御は禁止です。
- `uow.DefaultOptions` の既定値は `MaxNestedDepth` が 8、ルートごとの `MaxNestedCount` が 128 です。取り消した分岐も数えます。超過時は該当の処理に入らず `ErrDepthExceeded` を返します。ルートからこのエラーを返せば全体がロールバックします。
