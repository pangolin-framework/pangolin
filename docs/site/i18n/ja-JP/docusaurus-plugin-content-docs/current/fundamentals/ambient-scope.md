---
title: Ambient Scope（明示的環境スコープ）
sidebar_label: Ambient Scope
description: panGOlin が kernel/ambient の不変 Copy-on-Write ネストチェーンによって GLS を置き換え、並行分離、明示的コンテキスト伝播、および改ざん防止セキュリティ境界を両立する仕組みを理解します。
---

> **アーキテクチャ上の位置づけ**：`HTTP / Worker エントリ →` **`[ kernel/ambient：context.Context で不変の Ambient Scope チェーンを運ぶ ]`** `→ Identity / Tenant / ScopeBinding / UOW / Executor / Telemetry`
>
> **前提知識**：先に[アプリケーションの構成](../concepts/architecture.md)と[依存性注入](dependency-injection.mdx)を読むことを推奨します。

## なぜ Ambient Scope が必要なのか？

エンタープライズ向けのモジュラーアプリケーションでは、単一のリクエストやバックグラウンド処理のコールチェーンに沿って、多くの横断的関心事（Cross-cutting State）が各レイヤーを自然に流れる必要があります：

- 認証済みアイデンティティ（`security/identity`）とテナント資格（`tenancy`）
- 不変のリソース所有権バインディング（`security/scope` の `ScopeBinding`）
- 現在の Unit of Work ビュー（`persistence/uow`）と制御された DB エグゼキュータ（`persistence/database`、`persistence/postgres`）
- トランザクションに紐づくローカルイベント／Outbox キュー（`events/local`、`events/outbox`）とトレース識別子（`observability`）

これらを通常の業務引数として各メソッドに手書きで引き回すと、あらゆる Domain／Application インターフェースが `*sql.Tx`、`TenantID`、`OutboxQueue` といったインフラのノイズで埋め尽くされてしまいます。反対に、手軽だからといってグローバル変数やスレッドローカルストレージに置くと、即座にリクエスト間の汚染、テストの不安定化、並行データ競合を引き起こします。

panGOlin は **`kernel/ambient`** に統一された基盤プリミティブ **`ambient.Var[T]`**（Go 標準ライブラリ `context` のみに依存し、フレームワーク内部依存はゼロ）を提供し、すべての横断的な環境状態を一貫した検証可能な不変モデルへと集約しています。

---

## 実行時暗黙伝播モデル（`AsyncLocal<T>` など）との構造比較

実行時の環境伝播機構を備える多くの言語やフレームワーク（たとえば `AsyncLocal<T>` を使ってテナント、Unit of Work、ユーザー身分を管理する設計）では、「各非同期論理フローが互いに干渉しない独立した Copy-on-Write 状態チェーンを保持する」ことが核心的価値です。`kernel/ambient` の `ambient.Var[T]` は構造的に同じ不変分離特性を備えつつ、Go 言語の明示的受け渡しの慣習を厳格に守ります：

| 設計観点 | 暗黙的実行フローモデル（`AsyncLocal<T>` など） | panGOlin（`kernel/ambient` — `ambient.Var[T]`） |
|---|---|---|
| **伝播キャリア** | 言語ランタイムにより非同期フローに沿って暗黙的に伝播 | Go 標準の `context.Context` で明示的に受け渡し |
| **ネスト上書きモデル** | 変更時に実行コンテキストを複製（Copy-on-Write）し、スコープ脱出時に外側の値を復元 | 不変な単方向リンクリスト `frame[T]{value, present, outer, depth}`（Copy-on-Write）。関数から戻ると呼び出し元の `ctx` は無傷のまま保たれる |
| **並行分岐の分離** | 複数の非同期分岐が同一の親スコープから独立した子スコープを開き、親に干渉しない | 複数の goroutine が同一の親 `ctx` から同時に `With`／`Clear`／`RequiresNew` を呼んでも、**共有可変状態ゼロ・カウンタゼロ**でロック競合が起きない |
| **解除／スコープ分離** | 現在の論理フローのスロットをクリアしてクリーンな分岐を作る | `v.Clear(ctx)` がクリア済みセンチネル frame（`Current=false`、`Depth=0`）を挿入し、親 `ctx` には一切影響しない |
| **改ざん防止境界** | 内部アクセサによって書き込み権限を制限 | 各 `Var[T]` が固有かつ非ゼロサイズの非公開ポインタキーを保持。各パッケージが `Var[T]` を **package-private** に保つため外部からの偽造が不可能 |

---

## なぜ panGOlin は GLS（Goroutine-Local Storage）を断固として採用しないのか？

Go 言語は意図的に Java の `ThreadLocal` や .NET の `AsyncLocal` に相当する組み込み GLS を提供していません。`runtime.Stack` をパースして goroutine ID を取得しグローバルな `sync.Map` を引くことで GLS を模倣する手法も見られますが、panGOlin ではこうした手法を明確に禁止しています：

1. **脆弱であり Go の互換性保証に反する**：非公開のランタイム内部レイアウトやスタック出力文字列に依存するため Go のバージョンアップで壊れる可能性があり、参照ごとにロック競合や性能劣化を伴います。
2. **データフローの隠蔽とライフサイクルリーク**：新しい goroutine を起動すると暗黙的 GLS は自動的に継承されずキャンセル信号とも連動しないため、「解放忘れによるメモリリーク」や「空テナントのサイレント読み取り」が容易に発生します。
3. **Go の慣例は明示的な `context.Context`**：`context.Context` 自体がキャンセル（Cancellation）、期限（Deadline）、不変値チェーンを統合しています。`context.Context` 上に Ambient Scope を構築することで、すべての権限・テナント・トランザクションの受け渡しがコードレビューや静的解析で完全に透明になります。

---

## 改ざん防止セキュリティ：Package-Private `ambient.Var[T]` と閉じた `ambient.Slot`

多くの Go プロジェクトでは `context.WithValue(ctx, "tenant_id", ...)` をそのまま使いがちですが、これには **文字列キー衝突** と **外部コードによるセキュリティ状態の任意上書き** という 2 つのリスクがあります。

`kernel/ambient` は 2 つの仕組みでこの 2 種類の問題を根絶します：

1. **固有ポインタキー ＋ パッケージプライベート宣言**：`ambient.New[T]()` を呼ぶたびに非ゼロサイズの非公開 `slotKey[T]` ポインタが確保されます（Go ランタイムがゼロサイズオブジェクトのアドレスを統合するのを防ぎます）。各所有パッケージは `var bindingVar = ambient.New[ScopeBinding]()` を非公開変数として宣言し、検証済みの公開 API（例：`scope.Registry.Bind`）経由でのみ書き込みます。外部コードや DTO が認可を回避して値を偽造することは不可能です。
2. **閉じた `ambient.Slot` クリア契約**：ライフサイクル境界（`uow.Detach` や `uow.RequiresNew` など）がトランザクション関連のリソーススロット（`database`／`postgres` Executor、Local／Outbox キュー）をクリアする必要がある場合、各リソースパッケージは `uow.AttachSlot(ctx, executorVar)` で自身の `*ambient.Var[T]` を登録します。`ambient.Slot` インターフェースは非公開マーカーメソッドを含むため、**本物の `*ambient.Var[T]` しか実装できません**。そのため `uow.Detach` は制御された `Clear` のみを実行でき、任意のコンテキスト書き換えコールバックを受け入れることは決してありません。

---

## `kernel/ambient` API クイックリファレンスとサンプル

```go
package myfeature

import (
	"context"

	"github.com/pangolin-framework/pangolin/kernel/ambient"
)

// package-private として宣言し、このパッケージの制御された API からのみ読み書きさせる。
var correlationVar = ambient.New[string]()

func WithCorrelation(ctx context.Context, id string) context.Context {
	return correlationVar.With(ctx, id)
}

func CurrentCorrelation(ctx context.Context) (string, bool) {
	return correlationVar.Current(ctx)
}

func RunWithOverride(ctx context.Context, subID string) (int, error) {
	// ScopeResult はコールバック用に新しい ctx を派生させる；ctx は不変なため、関数復帰や panic 時も外側の値は保持される。
	return ambient.ScopeResult(correlationVar, ctx, subID, func(inner context.Context) (int, error) {
		cur, _ := correlationVar.Current(inner) // subID
		outer, _ := correlationVar.Outer(inner) // 呼び出し前の元の値（存在する場合）
		depth := correlationVar.Depth(inner)    // ネスト深度
		_, _ = cur, outer
		return depth, nil
	})
}

func DetachCorrelation(ctx context.Context) context.Context {
	// Clear はクリア済み frame（Current=false、Depth=0）を作成し、親 ctx には一切影響を与えない。
	return correlationVar.Clear(ctx)
}
```

### API 動作のポイント

| メソッド | 動作説明 | `ctx == nil` 境界動作 |
|---|---|---|
| `ambient.New[T]()` | 固有の非公開ポインタキーを持つ `*Var[T]` を生成 | — |
| `v.Current(ctx)` | 現在の有効値と存在フラグを取得（「明示的に格納されたゼロ値」と「未設定／クリア済み」を区別可能） | `(zero, false)` を返す |
| `v.Outer(ctx)` | 現在の frame のすぐ外側の有効値を取得 | `(zero, false)` を返す |
| `v.Depth(ctx)` | 現在の有効ネスト深度を取得（未設定またはクリア済み時は `0`） | `0` を返す |
| `v.With(ctx, val)` | Copy-on-Write で新しい不変 frame をプッシュ（親 `ctx` は変更しない） | `context.Background()` を親として新しいチェーンを作成 |
| `v.Clear(ctx)` | クリア哨兵を挿入して外側の値を隠蔽（親 `ctx` は変更しない）；以降の `With` は深度 `1` から再計算 | `context.Background()` を返す |
| `v.Scope(ctx, val, fn)` | `v.With(ctx, val)` で `fn` を実行 | `With` と同様；`fn == nil` の場合は `nil` を返す |
| `ambient.ScopeResult(v, ctx, val, fn)` | ジェネリクス版 `Scope`、`(R, error)` を直接返す | `With` と同様；`fn == nil` の場合は `(zero, nil)` を返す |

---

## フレームワーク組み込みの `kernel/ambient` コアスロット

panGOlin の以下のコアパッケージは統一して package-private な `ambient.Var[T]` を採用しています：

- `security/identity`：認証済み Principal と認証方式メタデータ
- `tenancy`：現在の資格が確認された Tenant アイデンティティ
- `security/scope`：`ScopeBinding` と `ScopeAdmitter`
- `persistence/uow`：現在の UOW ビュー（`*view`）、制御された完了マーカー、およびアタッチ済みリソーススロット一覧
- `persistence/database` と `persistence/postgres`：制御された DB Executor（`uow.AttachSlot` で紐づけられ、`uow.Detach` および `RequiresNew` 時に自動クリア・分離）
- `events/local` と `events/outbox`：トランザクションに紐づくローカルイベントキュー／ディスパッチ深度と Outbox キュー（同様に自動分離）
- `observability`：`Telemetry`、Operation ID、Message メタデータ、および SQL クエリトレース終了処理関数
- `modules/organization`：プライベートスキーマ名オーバーライド

## 次のステップ

- `kernel/ambient` がどのように **[トランザクションと Unit of Work（UOW）](../data/unit-of-work.md)** でマルチスレッド並行の `RequiresNew` と `uow.Detach` を安全に支えているかを確認してください。
- **[認証](../security/authentication.md)** と **[リソース Scope](../security/resource-scopes.md)** がどのように層を重ねて偽造不可能な操作コンテキストを構築するかを学びましょう。
