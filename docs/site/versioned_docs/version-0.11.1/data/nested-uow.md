---
title: 用 Nested 撤銷選用步驟
sidebar_label: 巢狀交易（Nested）
description: 以套用優惠券為例，區分局部回滾、整筆只能回滾，以及提交結果未知。
---

:::tip[New in v0.9.0]

一張過期的優惠券可以作廢，訂單仍然成立。反過來，訂單若沒成立，就不能扣掉一張有效的券。`Nested` 讓這兩條規則共用一筆資料庫交易。

:::

## 選擇提交邊界

| 需求 | 傳播模式 | 內層成功後外層回滾 |
|---|---|---|
| 保留庫存是下單的必要條件 | `Required` | 庫存一起復原 |
| 優惠券失效時允許原價結帳 | `Nested` | 已套用的優惠也復原 |
| 獨立記錄一次嘗試 | `RequiresNew` | 已提交的紀錄保留 |

## 結帳時只放行已知的錯誤

請先依[工作單元](unit-of-work.md)組裝 Manager。將以下程式放在應用層，傳入已授權並綁定 Scope 的 `ctx`。三個函式都必須使用收到的 context 呼叫 Repository。若入口已開啟可寫 Command，外層 `Within` 會加入該交易，由入口決定最終結果。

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

`redeem` 回傳 `ErrCouponExpired` 時，成功撤銷後才執行 `save`。如果 `redeem` 成功但 `save` 失敗，庫存與優惠券會一起復原。資料庫回滾不會復原 Go 指標指向的物件，請讓 `save` 從已確認的資料計算金額，或使用[不可變快照](value-objects.md)。

## 讓呼叫端知道只能回滾


- `scope.SetRollbackOnly(cause)` 標記最近的 Nested，沒有 Nested 時標記根。`Required` 的一般業務錯誤遵循相同規則。檢查 `uow.RollbackStatus(ctx)` 時，`ErrNestedRollbackOnly` 表示這個分支已無法成功。離開後用父 context 檢查父層。
- 需要取消整張訂單時，檢查 `uow.ForceRootRollback(ctx, cause)` 的回傳值。`nil` 表示已接受要求，完成中會收到 `ErrBusy`，已結束則為 `ErrClosed`。一旦根受阻，`ErrRollbackOnly` 可用 `errors.Is` 辨識，原情境無法再進入任何傳播模式。
- HTTP 回應的 `transactionCode` 若為 `UOW_ROLLBACK_ONLY`，介面應停止送出，提示「本次訂單無法提交」。若 `outcome` 或任何 `relatedTransactions` 項目為 `unknown`，顯示「結果待確認」，依各自的 `operationId` 和[原冪等鍵](idempotency.md)對帳。獨立交易結果未知時，父交易仍可能已確認回滾，整體回應為 HTTP 503。

## 事件與回呼何時執行

成功分支的 Local Event 與 Outbox 項目按順序併入父層。已撤銷的分支不配送事件，根結束後仍依序收到 `OnFailed` 與 `OnDisposed`。可用 `ScopeID` 找到登記分支，用 `OperationID` 追蹤根。`SaveChanges` 只寫入目前交易。Handler 可同步呼叫 `Required`，返回前要完成所有工作並關閉 Rows。

## 限制與排錯

- `Nested` 使用可寫父交易的同一條連線。缺少父層會收到 `ErrRequired`，Adapter 缺少儲存點能力會收到 `ErrNestedUnsupported`。禁止並行使用父子視圖、執行 DDL 或手寫交易控制 SQL。
- `uow.DefaultOptions` 的 `MaxNestedDepth` 預設 8，`MaxNestedCount` 每根預設 128，已撤銷分支仍計次。超限回傳 `ErrDepthExceeded`，該次 callback 不會執行。把錯誤傳出根 callback 仍會讓根回滾。
