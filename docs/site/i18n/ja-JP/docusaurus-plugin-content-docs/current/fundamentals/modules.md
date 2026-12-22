---
title: 機能モジュール（Module）
sidebar_label: モジュール
description: panGOlin がコンパイル時の Module struct と型付き依存グラフ（DAG）を使って業務境界を定義し、起動・停止順序を自動計画する仕組みを理解します。
---

> **アーキテクチャ上の位置づけ**：**`[ モジュール境界と依存グラフ（Module DAG）]`** `→ 設定と DI 登録 → 順次 Start → Ready → 逆順 Stop`
>
> **前提知識**：先に[最初のアプリケーション](../getting-started/quickstart.mdx)を完了し、[アーキテクチャ概要](../concepts/architecture.md)に目を通しておくことを推奨します。

## なぜ機能モジュール（Module）が必要なのか？

モジュールの概念がない Go プロジェクトでは、業務ロジックが増えるにつれて初期化処理がすべて `cmd/api/main.go` に集中しがちです：

- `main.go` が数千行に肥大化し、「まず DB 接続、次に Repo、次に Service A、Service B、最後に HTTP」という順序を手動で管理することになり、1 箇所でも間違えると nil pointer panic が発生します。
- シャットダウン時の逆順クローズを忘れやすく（たとえば HTTP がまだリクエストを処理しているのに、下位の DB コネクションプールが `defer pool.Close()` で先に閉じられてしまう）、障害の原因になります。
- チームメンバーがパッケージをまたいで互いの内部構造体を自由に `import` できるため、やがてモノリス全体が密結合した巨大な泥団子（Big Ball of Mud）になってしまいます。

panGOlin の **Module** は、最小限の記述コストでこの 3 つの課題を解決します：
1. **明確な所有権**：各業務ドメイン（`books`、`orders`、`billing` など）が独自の Module struct を持ち、デフォルト設定・DI サービス・起動／停止処理を宣言します。
2. **コンパイル時依存グラフ（DAG）**：モジュールは Go のジェネリクス型参照 `module.Of[T]()` を使って依存先を宣言します。起動前に自動でトポロジカルソートが行われ、名前の重複、循環、依存先の欠落、バージョン不整合を拒否します。
3. **モジュール間の可視性分離**：各モジュールが参照できるのは「自身が登録したサービス」と「直接依存するモジュールが明示的に `Export` したコントラクト」のみであり、暗黙的なグローバルアクセスはありません。

---

## コアメンタルモデル：ルートモジュールからの自動グラフ閉包

Root 構成（`app.Run(ctx, root)`）を使う場合、巨大なモジュール配列を手動で管理する**必要はありません**。最上位のルートモジュールを `app.Run` に渡すだけで、ローダーが `DependsOn()` をたどって有向非巡回グラフ（DAG）全体を展開します：

```text
                [ app (ルートモジュール) ]
                 /                    \
                ▼                      ▼
          [ catalog ]              [ pricing ]
                 \                    /
                  ▼                  ▼
                 [       store        ]    ◀── 2つのモジュールから共有されるが、計画・起動・停止は1回だけ！

起動順序（ボトムアップ）：Layer 0 [store] ──▶ Layer 1 [catalog, pricing] ──▶ Layer 2 [app]
停止順序（トップダウン）：app ──▶ pricing ──▶ catalog ──▶ store
```

同じレイヤー内のモジュールはモジュール名で安定ソートされるため、Windows、Linux、CI、本番環境のいずれでも起動順序が完全に予測可能になります。

---

## 1. 標準モジュールの定義

モジュールは通常の Go struct であり、提供が必須なのは識別情報（名前とバージョン）だけです。それ以外のライフサイクルメソッドはすべて**オプション**です（不要なものは書かなくて構いません）：

```go title="internal/books/module.go"
package books

import (
	"context"
	"fmt"

	"github.com/pangolin-framework/pangolin/kernel/module"
)

type Module struct{}

// ステップ 1：モジュールの一意な名前とセマンティックバージョンを提供します（重複排除、トポロジカルソート、バージョン互換性検査に使用）。
func (m *Module) ModuleMetadata() module.Metadata {
	return module.Metadata{Name: "books", Version: "0.1.0"}
}

// ステップ 2（オプション）：Configure フェーズでデフォルト設定の宣言とサービスコンストラクタの登録を行います。
func (m *Module) Configure(b module.RootBuilder) error {
	return b.SetDefault("books.page_size", "20")
}

// ステップ 3（オプション）：全モジュールの設定と DI シール完了後に起動ロジックを実行します。
func (m *Module) Start(ctx context.Context, rt module.Runtime) error {
	fmt.Println("Books module is ready")
	return nil
}

// ステップ 4（オプション）：グレースフルシャットダウン時にモジュール自身が所有する処理を停止します（逆順で実行）。
func (m *Module) Stop(ctx context.Context, rt module.Runtime) error {
	fmt.Println("Books module stopped")
	return nil
}
```

> **省略記法のヒント**：メタデータを動的に計算するカスタムメソッドが不要な場合は、`module.Base` を直接埋め込むことで（[最初のアプリケーション](../getting-started/quickstart.mdx)の `&helloModule{Base: module.Base{Name: "hello", Version: "0.1.0"}}` を参照）、`ModuleMetadata()` を手書きせずに済みます。

---

## 2. モジュール依存関係とバージョン制約の宣言

`books` が下位の `storage` モジュールの設定・起動完了を待ってから動作する必要がある場合は、`DependsOn() []module.Ref` を実装します：

```go title="型付き依存関係とバージョン制約の宣言"
func (m *Module) DependsOn() []module.Ref {
	return []module.Ref{
		// module.Of[T]() は Go の型で対象モジュールを直接参照します：
		// - 名前のスペルミスは実行時ではなくコンパイル時に検出されます
		// - Requires("=0.1.0") でバージョン互換性制約を任意に宣言できます
		module.Of[storage.Module]().Requires("=0.1.0"),
	}
}
```

起動前にローダーは以下の 4 種類のエラーを厳格に検査し、1 つでも該当すれば即座に起動を拒否します（どのモジュールの `Configure` や `Start` も実行されません）：
- **モジュール名の重複**：異なる 2 つのモジュールが同じ `Name` を宣言している。
- **依存先の欠落**：宣言された依存モジュールが存在しない、またはグラフに含まれていない。
- **循環依存**：たとえば A が B に依存し、B も A に依存している（共通コントラクトを別モジュール C として切り出す必要があります）。
- **バージョン不整合**：対象モジュールの `Version` が `Requires(...)` の制約を満たしていない。

複数モジュールの起動・停止の完全なサンプルは **[アプリケーションの起動と停止](application-startup.mdx)** を参照してください。モジュール間のインターフェースコントラクトを含む完全なデモは、フレームワーク内の `examples/moduleapp` をそのまま実行できます（詳細は **[依存性注入（DI）](dependency-injection.mdx)** を参照）。

---

## 3. 5 つのライフサイクルフェーズ：どのコードをどこに書くか？

panGOlin の**全モジュール一括フェーズ進行ルール**に注意してください。Runtime はまず**すべて**のモジュールの `PreConfigure` を完了してから全モジュールの `Configure` を実行し、次にすべての `PostConfigure` を実行し、DI をシールしてから依存順に `Start` を実行します。1 モジュールずつ最初から最後まで実行することは**決してありません**。

| ライフサイクルフェーズ | 実行タイミングと順序 | やるべきこと ✅ | やってはいけないこと ❌ |
|---|---|---|---|
| `PreConfigure(b)` | 全モジュールで最初に実行（`Configure` より前） | 他モジュールが `Configure` で参照または上書きするための基盤デフォルト値や事前登録を宣言する | シール前のサービスを解決しない |
| `Configure(b)` | 全モジュールのメイン登録フェーズ | **登録の 90% はここに書く**：`b.SetDefault(...)`、`module.AddSingleton`／`AddTransient`／`AddOperation`、`b.Services().Export(...)` | ネットワーク接続を開かない、goroutine を起動しない、`b.Services()` を保持して後で使わない |
| `PostConfigure(b)` | すべての `Configure` 完了後 | 先行モジュールの登録結果を上書き・バインドする最終調整（例：`Replace`、`Bind`） | 日常的な業務サービス登録をここに書かない |
| `Start(ctx, rt)` | DI シールと `StartupChecks` 通過後、**依存順**（下位から） | `module.Resolve[T]` でサービスを取得し、HTTP リスナーやバックグラウンドワーカーを起動する | `Start` 内で設定を変更したり新規サービスを登録したりしない |
| `Stop(ctx, rt)` | 停止シグナル受信および Drain 完了後、**逆順**（上位から） | モジュール自身が `Start` で起動した goroutine やリスナーを停止する | サービスコンストラクタが `Cleanup` 関数を返している場合、コンテナが自動解放するため**同じリソースを二重クローズしない** |

---

## 4. よくある落とし穴

- **落とし穴 1：小さなディレクトリごとに Module を作ってしまう**
  Module が表すのは**業務ドメインまたは独立したインフラ境界**（`books`、`orders`、`organization`、`postgres` など）であり、Go パッケージごとに作るものではありません。1 つの業務モジュール内の `domain`、`application`、`infrastructure`、`transport` は同じ Module を共有します。
- **落とし穴 2：動的プラグインのホットスワップを期待する**
  panGOlin は意図的に**コンパイル時の明示的な登録**のみをサポートし、実行時の動的モジュールロードは提供しません。これにより、すべての依存グラフ・型コントラクト・権限ケイパビリティを起動 0 秒時点で完全に静的検証できます。
- **落とし穴 3：`RequiredScopeKinds` の宣言漏れ**
  業務モジュールで組織レベルの分離（`org.organization` など）が必要な場合は、モジュールで必要な Scope Kind を宣言し、対応する Scope Provider が組み込まれていることを Runtime が起動前に検証できるようにしてください（詳細は [リソース Scope と組織拡張](../security/resource-scopes.md) を参照）。

---

## 次のステップ

システムをモジュールに分割する方法を理解したら、次は **[依存性注入（DI）](dependency-injection.mdx)** を読み、モジュール内のコンストラクタがどのように引数を自動注入するか、そしてモジュール間で `contracts` と `Export` を使って安全にサービスを共有する方法を学びましょう。

[書店の会計](../domain/checkout.mdx)では `DependsOn` で HTTP モジュールと会計モジュールを接続し、公開するインターフェースを限定します。
