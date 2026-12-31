---
title: リソース Scope と組織拡張（Resource Scopes）
sidebar_label: リソース Scope
description: ScopeRef (TenantID, Kind, ID) による厳密な owner 分離モデルと、中立 Port を通じてオプションの modules/organization モジュールをオンデマンドで組み込む方法を解説します。
---

> **アーキテクチャ上の位置づけ**：`Tenant（最外層の顧客境界）→` **`[ ScopeRef = (TenantID, Kind, ID) 厳密なリソース所有者 ]`** `→ UOW + Repository + RLS`
>
> **事前準備**：先に[マルチテナンシーとデータ分離](multi-tenancy.md)と[認可とリソースポリシー](authorization.mdx)をお読みください。

## なぜ Tenant 以外にも「リソース Scope」が必要なのか？

多くの B2B SaaS では、1 つの顧客（Tenant）の内部にさらに細かい分離要件が存在します。たとえば、1 つのグループ企業（Enterprise）配下に複数の独立した子会社（Organization）があり、各子会社は自社の業務データのみにアクセスでき、相互に混ざってはならないケースです。

一方で、**すべてのプロジェクトに組織階層が必要なわけではありません**。Organization をフレームワークのコアにハードコードしてしまうと、シンプルな `tenant-only` アプリケーションまで不要なテーブルやダミー組織を抱え込むことになります。

panGOlin の解決策は **中立の `ScopeRef` モデル + オプションの `modules/organization` モジュール** です：
- **フレームワークコア（UOW、Repository、Events、Jobs）は中立の `security/scope.ScopeRef` のみを認識**し、組織実装を一切 `import` しません。
- **`ScopeRef = (TenantID, Kind, ID)`** によって「単一のデータ所有者」を厳密に指定します：

| Scope `Kind` | `ID` が表すもの | アクセス可能な業務データ範囲 |
|---|---|---|
| `tenant` | `TenantID` と等しい | 当該 Tenant 自身が所有するデータのみ |
| `org.enterprise` | 安定した Enterprise UUID | 当該 Enterprise 自身が所有するデータのみ |
| `org.organization` | 安定した Organization UUID | 当該 Organization 自身が所有するデータのみ |

### 厳密な Owner 分離（最も誤解されやすいコアルール！）

```text
Tenant A
 ├── Tenant A 自身のデータ              ◀── tenant/A のみアクセス可能
 ├── Enterprise E1 のデータ             ◀── org.enterprise/E1 のみアクセス可能（❌ Org 1/2 のデータは自動閲覧不可！）
 │     ├── Organization 1 のデータ      ◀── org.organization/Org1 のみアクセス可能
 │     └── Organization 2 のデータ      ◀── org.organization/Org2 のみアクセス可能
 └── 独立した Organization 3 のデータ   ◀── org.organization/Org3 のみアクセス可能（所属 Enterprise なし）
```

- **親レイヤーは決して子レイヤーデータの和集合ではない**：Enterprise のガバナンスロールを持っていても、配下の Organization の業務データを自動的に閲覧することはできません。
- **同一 UOW 内での Owner 切り替え不可**：ユーザーが Org 1 と Org 2 の両方に所属していても、双方のデータを操作するにはそれぞれ認可されたトップレベル操作を個別に開始する必要があり、同じ UOW 内でこっそり Scope を切り替えることはできません。

---

## 1. 2 つのデプロイ構成モードの選び方

1. **`tenant-only`（デフォルト・最もシンプル）**：ダミーの Organization を作る必要はなく、[マルチテナンシーガイド](multi-tenancy.md)の Tenant Resolver をそのまま利用できます。
2. **`organization-enabled`（高度な多層組織）**：`modules/organization` と ScopeAware スキーマを同時に組み込み、`scope.NewRegistry(identity, providers...)` で 3 種類の Kind を登録します。
   - システム全体で 1 つの Kind につき登録できる Provider は 1 つのみです（重複登録は起動前に拒否されます）。
   - `Bind` は認証済み ID、Tenant、Provider が返却する完全な Scope、および revision を完全に照合します。**未登録の Kind は一律 `SCOPE_KIND_UNSUPPORTED` を返し、黙って `tenant` にフォールバックすることは決してありません**。

---

## 2. オプションの組織モジュールを組み込む：`setup/organization.go`

`modules/organization` は Enterprise、Organization、Membership、およびガバナンス機能を単一のオプションモジュールにカプセル化します。以下はアプリケーションでそのままコンパイル可能な `setup/organization.go` です：

```go
package setup

import (
	"github.com/pangolin-framework/pangolin/kernel/module"
	"github.com/pangolin-framework/pangolin/modules/organization"
	"github.com/pangolin-framework/pangolin/security/authn"
)

// OrganizationModule はオプションの組織ガバナンスモジュールを構築します。
// authority には起動側から信頼できる現在データソース（例：organization.NewStore）を明示的に注入する必要があります。
// このモジュール自身が org.enterprise と org.organization の 2 つの Scope Kind を登録します。
func OrganizationModule(authority organization.Authority) (module.Module, error) {
	return organization.NewModule(authn.Identity, authority)
}
```

### 起動前の能力ゲート：`RequiredScopeKinds`

ある業務モジュール（例：`billing`）が必ず `org.organization` Scope 配下で動作する必要がある場合は、そのモジュールで `RequiredScopeKinds` を宣言してください。Host は全モジュールの `Start` 前に `scope.Registry` を検査するため、組み立て側で組織モジュールの組み込みを忘れていても本番リクエストを受けてからクラッシュするのではなく、起動前に `Ready` への移行を拒否します。

---

## 3. Repository と Schema は必ずセットで切り替える

特に注意すべき点として、**従来の TenantOnly Repository に `org.organization` の ID をそのまま渡して使うことはできません！**

- **TenantOnly モード**：`tenant` binding のみを検証する通常の Repository（デフォルト Bookstore の `NewBooks` など）を使用します。
- **ScopeAware モード**：
  - 業務テーブルに完全な `(tenant_id, owner_scope_kind, owner_scope_id)` カラムを持たせ、完全な owner を含む複合一意キーおよび外部キーを作成し、中立の `resource_scopes` カタログを参照します（**組織モジュールのプライベートテーブルに直接結合せず**、将来的な組織 Provider の差し替え柔軟性を維持します）。
  - ScopeAware な Repository とサービス（Bookstore サンプルの `ScopedRepository` + `NewScopedBooks` など）を組み合わせ、SQL と PostgreSQL RLS の双方で 3 カラムの完全な owner を一致させます。
  - スキーマは[データベースマイグレーションのデプロイ](../data/migrations.md)で適用し、API 起動前に互換性チェックと完全な Scope Inventory チェックを実行します。

---

## 4. 新しいトップレベル UOW と失効防御

**新しいトップレベル UOW** を開くたび、フレームワークは権威ソースに対して現在の `revision` を再照合します：
- ユーザーが Binding 取得後・UOW 進入前に管理者によって組織から除外された場合、UOW のアドミッション段階で即座に遮断・拒否されます。
- すでにアドミッションを通過した短時間 UOW はその時点のスナップショットで完了し、`Required` と `RequiresNew` はいずれも親 binding と期限を保持します。

## 次のステップ

組織の作成・メンバー管理・移管・Ownerless リカバリ・Provider 差し替えの完全な機能が必要ですか？引き続き **[Enterprise と Organization の管理](organizations.md)** をお読みください。


---

## カスタム／並列 DAG Scope 階層 SPI

`v0.10.0` で `security/scope` に複数モジュール登録・複数親（ダイヤモンド DAG）対応の階層 SPI を追加しました：

- **`RegistryBuilder` と `KindRegistration`**：起動時に循環・最大深度（`MaxScopeDepth = 8`）・並列 `Priority` 同率曖昧さ（`ErrAmbiguousPrecedence`）を検証します。`GovernanceOnly` は上位ロールの正向伝播を遮断しつつ明示的 `Deny` を下位へ伝え、`InheritPermissions` は直接ユーザー Grant および `Inheritable: true` のロールを下位へ伝播します。
- **Kahn トポロジカル優先度線形化（`Ancestry`）**：共通祖先が子分岐を追い越さない順序を保証し、`PositiveReachable` と `HardRestriction` の和集合を算出します。
- **並列衝突戦略と拡張**：`security/policy.GrantAuthorizer` が既定 `ParallelDenyWins` と明示 `ParallelPrecedenceOverride` をサポートし、`DefinitionBuilder.ExtendScopeKinds` で既存権限の適用階層を拡張できます。
- **Slug 解決と匿名読取**：`transport/http.RouteScopeResolver` は可変 Slug を不変 `ScopeRef` に解決し、`WithAnonymousAllowed` は読取専用端点のみ許可します（`uow` は匿名書込を拒否）。

:::note[`Role.Inheritable` の永続化状況]
`policy.Role.Inheritable` は現在 `policy.MemoryGrantStore` のメモリ内でのみ保持され、3DB SQL 実装 `security/policy/database`（`pangolin_security.roles`）にはまだ `inheritable` カラムがありません。永続化 SQL ストアで `InheritPermissions` エッジを利用する場合は、`GrantAuthorizer.InheritableRoles` に継承を許可するロール ID またはロール名を明示設定してください。
:::
