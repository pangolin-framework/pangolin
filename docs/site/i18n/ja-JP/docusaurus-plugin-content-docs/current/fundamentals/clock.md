---
title: クロックと決定論的時間制御（Clock DI）
sidebar_label: クロックと時刻制御
description: 依存ゼロの kernel/clock インターフェース、Runtime 組み込み Singleton 自動注入、および決定論的 *clock.Fake によって実時間依存と不安定なテストを根絶します。
---

:::tip[New in v0.7.1]
このページでは **v0.7.1** で導入された統一 DI 注入クロック（`kernel/clock`）、ホスト組み込み Singleton 注入、および `tools/archguard` の迂回防止ルールを解説します。
:::

> **アーキテクチャ上の現在地**: `kernel/runtime（ホスト組み込み Clock Singleton を自動登録）->` **`[ kernel/clock: Clock / TimerClock / System() / *Fake ]`** `-> 全フレームワーク・業務モジュールのコンストラクタ -> tools/archguard（静的迂回検出）`
>
> **事前推奨**: [依存性注入（DI）](dependency-injection.mdx) および [アーキテクチャガードレール（archguard）](../reference/archguard-and-anti-patterns.md) を先にご覧ください。

## なぜ統一的な `kernel/clock` が必要なのか？

エンタープライズアプリケーションでは、JWT 有効期限、ジョブリース、Outbox リトライバックオフ、Cron スケジュール、レート制限、キャッシュ TTL、監査タイムスタンプ、API Key 期限などあらゆる箇所が時間に依存します。各モジュールが独自に `time.Now()`・`time.Sleep()`・SQL `NOW()` を呼び出すと次の問題が生じます。

1. **テストが遅く不安定になる**：`time.Sleep(50ms)` や短いタイムアウトに依存したテストは、CI の負荷変動でランダムに失敗します。
2. **境界条件を検証できない**：30 日後の失効やサマータイム（DST）切替点の再現が困難になります。
3. **DI で一元置換できない**：散在する `func() time.Time` はコンテナから統一的に注入・監査置換できません。

panGOlin は外部依存ゼロの **`kernel/clock`**（標準ライブラリ `context`・`sync`・`time` のみ）、Runtime 組み込み Singleton 自動注入、および **`tools/archguard`** の静的検査によってこの問題を根本解決します。

---

## 2 層インターフェース：`Clock` と `TimerClock`

```go
package clock

import (
	"context"
	"time"
)

// Clock は現在時刻のみを必要とするコンポーネント向けの最小単一メソッドインターフェースです。
type Clock interface {
	Now() time.Time
}

// TimerClock は Clock を埋め込み、制御可能なタイマー・ティッカー・キャンセル可能待機を提供します。
type TimerClock interface {
	Clock
	NewTimer(d time.Duration) Timer
	NewTicker(d time.Duration) Ticker
	AfterFunc(d time.Duration, fn func()) Timer
	Sleep(ctx context.Context, d time.Duration) error
}
```

| シンボル | 用途 | 説明 |
|---|---|---|
| `clock.System()` | 本番既定実装 | ゼロアロケーション単例。`Clock` と `TimerClock` の両方を実装 |
| `clock.NewFake(start)` | 決定論的フェイククロック | スレッドセーフ。`Set`・時系列順 `Advance`・`WaitForWaiters`・DST ジャンプ補助を提供 |
| `clock.NewSentinelFake()` | 実時間リーク検出 | `clock.SentinelTime`（`2099-01-01T00:00:00Z`）で初期化。暗黙の `time.Now()` 呼び出しがあれば 70 年以上の乖離で即座に検知 |
| `clock.Func(fn)` | 関数アダプタ | 既存の `func() time.Time` を `clock.Clock` へ変換 |
| `clock.Effective(clk)` / `clock.EffectiveTimer(clk)` | nil 安全フォールバック | 任意クロック引数を受け取るコンストラクタ用（typed-nil 防御込み） |
| `clock.Since(clk, t)` / `clock.Until(clk, t)` | 経過・残り時間 | 直接の `time.Since`／`time.Until` の代替 |

---

## Runtime DI による自動注入（`DependsOn` の定型記述不要）

`kernel/runtime` は `Start` および `StartRoot` 起動時に `clock.Clock` と `clock.TimerClock` を **ホスト組み込み Singleton**（既定値 `clock.System()`）として自動登録します。

**すべての業務モジュールのコンストラクタは、`DependsOn()` に余計な依存を書かずに `clock.Clock` または `clock.TimerClock` を直接注入できます**：

```go
package orders

import (
	"time"

	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/kernel/module"
)

type Service struct {
	clk clock.Clock
}

// コンストラクタで clock.Clock を直接注入（Runtime が組み込み Singleton を自動解決）
func NewService(clk clock.Clock) *Service {
	return &Service{clk: clock.Effective(clk)}
}

func (s *Service) ExpiresAt(ttl time.Duration) time.Time {
	return s.clk.Now().UTC().Add(ttl)
}

type Module struct{}

func (*Module) ModuleMetadata() module.Metadata {
	return module.Metadata{Name: "orders", Version: "1.0.0"}
}

func (*Module) Configure(b module.RootBuilder) error {
	return module.AddSingleton(b.Services(), NewService)
}
```

### 構成時やテストでのクロック差し替え

- **Root App 構成**：`app.WithClock(clk)` と `app.OnReady(...)`（内部では `runtime.Options{Clock: clk}`）を使用します。
  ```go
  package orders_test

  import (
  	"context"
  	"testing"
  	"time"

  	"github.com/pangolin-framework/pangolin/kernel/app"
  	"github.com/pangolin-framework/pangolin/kernel/clock"
  	"github.com/pangolin-framework/pangolin/kernel/module"
  )

  type emptyRoot struct{}

  func (*emptyRoot) ModuleMetadata() module.Metadata {
  	return module.Metadata{Name: "root", Version: "0.1.0"}
  }

  func TestOrderExpiry(t *testing.T) {
  	fake := clock.NewSentinelFake() // 2099-01-01T00:00:00Z
  	ctx, cancel := context.WithCancel(t.Context())
  	defer cancel()
  	if err := app.Run(ctx, &emptyRoot{}, app.WithClock(fake), app.OnReady(cancel)); err != nil {
  		t.Fatalf("app.Run: %v", err)
  	}
  	fake.Advance(15 * time.Minute)
  }
  ```
- **監査付きモジュール差し替え**：モジュールから組み込みクロックを再 `Provide`／`Export` することは禁止されています。明示的な上書きには `b.Services().ReplaceContract(module.Contract[clock.Clock](), ..., "reason")` または `di.ReplaceClock(reg, clk, "reason")` を使用し、`ReplacementLog()` に記録されます。

---

## `*clock.Fake` による `time.Sleep` ゼロの決定論的テスト

`fake.Advance(d)` は待機中のすべての `Timer`・`Ticker`・`AfterFunc`・`Sleep` を厳密な時系列順で発火させます：

```go
package orders_test

import (
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/clock"
)

func TestDeterministicWait(t *testing.T) {
	fake := clock.NewSentinelFake()
	done := make(chan error, 1)
	go func() {
		done <- fake.Sleep(t.Context(), 10*time.Minute)
	}()
	// バックグラウンド goroutine がタイマーを登録するまで同期（実時間 sleep ゼロ）
	if err := fake.WaitForWaiters(t.Context(), 1); err != nil {
		t.Fatalf("expected waiter: %v", err)
	}
	// 10 分を一瞬で進める（ミリ秒未満で完了）
	fake.Advance(10 * time.Minute)
	if err := <-done; err != nil {
		t.Fatalf("unexpected sleep error: %v", err)
	}
}
```

- **なぜ `clock.NewSentinelFake()`（2099 年）を推奨するのか？**
  いずれかのコード経路や SQL クエリ（`NOW()`）が誤って OS 実時間にフォールバックすると、生成された時刻が 2099 年ではなく現在年に落ちるため、有効期限や順序のアサーションが即座に検知します。

---

## 静的迂回防止：`tools/archguard` クロックルール

`tools/archguard` は `EnforceClockDiscipline: true`（本番コード）と `EnforceTestClockDiscipline: true`（テストコード）を備え、`go test ./...` 実行時に `time` 別名 import・関数値エイリアス・インライン `clock.System()`・SQL の `NOW()`／`CURRENT_TIMESTAMP`・テスト内 `time.Sleep` を機械的に遮断します。全ルール一覧とエスケープコメント仕様は [アーキテクチャガードレール（archguard）](../reference/archguard-and-anti-patterns.md) を参照してください。
