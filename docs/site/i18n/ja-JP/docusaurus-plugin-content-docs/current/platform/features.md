---
title: 機能フラグ（Feature Flags / features.Service）
sidebar_label: 機能フラグ
description: panGOlin の「権限優先」不変条件を押さえ、Settings 連携 Feature Flags（features.Service）・Ceiling 上限収束・ScopeKinds 制御で動的な機能フラグと階層上限を扱います。
---

> **アーキテクチャ上の位置づけ**：`Permission 検査通過 →` **`[ platform/features（Settings 連携 Feature Flags と Ceiling 上限収束）]`**
>
> **事前準備**：先に[階層型設定（Settings）](settings.mdx)（`go run ./platform-services`）と[権限と認可の概要](../security/authorization.mdx)をお読みください。
>
> **関連ページ**：モデル B **SaaS Editions / Plans**（`PlanEvaluator`・3DB `platform/features/database`・管理用 8 HTTP エンドポイント）は **[エディションとクオータ](editions-and-quotas.md)** へ分離されました。

---

## 1. コアアーキテクチャ：Permission と Feature の厳格な分離

マルチテナント SaaS 開発では、次の 2 つの概念を混同してはなりません：
- **Permission（権限）**：「**このユーザー**にこの操作を実行する資格があるか」を決める（セキュリティ境界）。
- **Feature / Edition（機能フラグ／プラン・クオータ）**：「**この顧客の契約プラン**で機能が有効か、利用上限はいくつか」を決める（ビジネス境界）。

`platform/features` は 2 つの厳格な安全保護を強制します：
1. **Permission を先に検証し、失敗時は設定／プランを一切読まない**：定義に `Permission` が指定されている場合、`Evaluate` や `PlanEvaluator.Resolve` は必ず最初に `policy.Require(ctx, authz, perm, nil)` を実行します。権限不足や権威ソース障害時は Feature が `true` でも即座に拒否します。
2. **Feature は通常の Permission へ逆流しない**：機能フラグが無効であっても該当 Feature が使えないだけであり、ユーザー本来の Permission 判定を書き換えることはありません。

### 2 つのモデル：どちらを選ぶべきか？

`platform/features` には性質の異なる 2 つのモデルが用意されており、要件に応じて単独または併用できます：

```text
                         ┌─► モデル A：features.Service（Settings 連携 Feature Flags）
                         │     platform/settings を参照（5〜7 層 + ScopeKinds + Ceiling 収束）
業務サービス / Middleware ┤     用途：組織階層での上限収束、ユーザー／組織設定と連動するフラグ
                         │
                         └─► モデル B：features.PlanEvaluator（SaaS Editions / Plans）
                               EditionStore を参照（Default < Edition < Tenant の 3 層）
                               用途：Free / Pro / Enterprise 等のプラン課金表・テナント個別上書き・管理 API
```

| 比較項目 | モデル A：`features.Service`（Settings 連携） | モデル B：`features.PlanEvaluator`（Editions / Plans） |
|---|---|---|
| **データソース** | `platform/settings`（5〜7 層継承・バージョン整合キャッシュ） | `features.EditionStore`（`MemoryEditionStore` または 3DB `features/database`） |
| **サポート型** | `features.Boolean`・`features.Quota`（`>= 0`）・`features.Enum` | `features.Toggle`・`features.Numeric`（負数＝無制限）・`features.Selection` |
| **階層解決** | User / Org / Enterprise / Tenant / Global / Config / Default + `Ceiling: true` 収束 | 固定 3 層：`Default < Edition < Tenant` 上書き |
| **Scope 制御** | `Definition.ScopeKinds` で許可種別を制限可能 | テナント単位のプラン・クオータ解決（現在の `ScopeBinding.Ref.TenantID`） |
| **ガード／HTTP** | `Service.Evaluate(ctx, key)` で型付き `Value` を返却 | `RequireFeature`・`RequireQuota`・`RequireFeatureMiddleware`・管理用 8 HTTP ルートを内蔵 |

> 本ページは**モデル A（`features.Service`）**を解説します。標準的な SaaS 料金プラン・テナント個別上書き・管理 API は **[エディションとクオータ（モデル B）](editions-and-quotas.md)** を参照してください。

---

## 2. モデル A：Settings 連携 Feature Flags（`features.Service`）

### 強型付け定義と検証

`features.New(settingsResolver, authorizer, definitions)` で機能一覧を登録します。各 `features.Definition` には以下を指定します：
- `Setting`：`platform/settings` 上の対応設定キー。
- `Permission`：前提となる必須権限コード。
- `Kind`：厳格な 3 種類の型（型不一致または未定義キーは `features.ErrInvalid` / `FEATURE_INVALID`）。
- `ScopeKinds`（任意）：許可する Scope 種別のホワイトリスト（空なら任意の認可済み Scope を許可、不一致時は `scope.ErrDenied`）。

| `Kind` | 有効な JSON 値 | 拒否される不正値 | 結果フィールド |
|---|---|---|---|
| `features.Boolean` | `true` / `false` | `null`、数値、文字列 | `val.Boolean` |
| `features.Quota` | 非負整数（`>= 0`） | 負数、小数、`null` | `val.Quota` |
| `features.Enum` | `Definition.Options` 内の文字列 | 選択肢外の文字列 | `val.Enum` |

### 通常の上書き vs 上限収束（`Ceiling: true`）

- **通常設定（`Ceiling: false`、既定）**：`settings.Result.Value`（最優先層の値）をそのまま採用します。
- **課金／セキュリティ上限（`Ceiling: true`）**：`settings.Result.Candidates` の全候補層（**`Default` を含む**）を最も厳しい値へ収束させ、下位層が上位プラン上限を突破するのを防ぎます：

| 型 | `Ceiling: true` の収束ルール | 運用上の注意点 |
|---|---|---|
| **Boolean** | すべての候補層が **`true`** の場合のみ有効 | `Default` は `true`（最大許可）にしておかないと全テナントが無効になります |
| **Quota** | 全候補層の**最小値**を採用（例：Tenant=10、User=50 → `10`） | `Default` には製品として許可する最大クオータを設定してください |
| **Enum** | `Options` の低→高順に従い**最も低いレベル**を採用（例：`["basic", "pro"]`） | `Options` は必ず低いグレードから高いグレードの順に並べてください |

:::warning[`Ceiling: true` をドメイン有効範囲や調整可能な管理ポリシーに誤用しないこと]
- **ドメイン有効範囲（Domain know-how）**：パーセント `0〜100` や TCP Port `0〜65535` は `settings.Definition.Validate`（またはモデル B の `FeatureDefinition.Min` / `Max`）で検証し、`Ceiling` には使いません。
- **調整可能な管理ポリシー**：アップロード容量 `50 MiB` やスキャンタイムアウト `120 秒` は管理者が**上下どちらにも**変更できる必要があります。`50 MiB` や `120 秒` を `settings.Definition.Default` に置いて `Ceiling: true` を付けると、全テナントが永久にその値以下へロックされます。通常の `platform/settings`（`Ceiling: false`・`DisallowUserLayer: true`・`Validate` は `> 0` のみ）またはモデル B の **`PlanEvaluator`**（`Default < Edition < Tenant` で双方向に上書き可能）を使ってください。
- **`Ceiling: true` の対象**は、「下位層は厳格化のみ可・緩和不可」かつ `Default` が本来の最大値（例：ブール全体スイッチは `true`、パーセント上限は `100`）である単調上限のみです。
:::

### サンプル：Settings 連携 Feature Flags の定義と評価

```go
package example

import (
	"context"
	"fmt"

	"github.com/pangolin-framework/pangolin/platform/features"
	"github.com/pangolin-framework/pangolin/security/policy"
)

func evaluateSettingsBackedFeatures(
	ctx context.Context,
	resolver features.Resolver,
	authz policy.Authorizer,
) error {
	svc, err := features.New(resolver, authz, map[string]features.Definition{
		"books.limit": {
			Setting:    "books.max_count",
			Permission: "books.read",
			Kind:       features.Quota,
			Ceiling:    true,
			ScopeKinds: []string{"tenant", "org.organization"},
		},
		"books.export": {
			Setting:    "books.export_enabled",
			Permission: "books.export",
			Kind:       features.Boolean,
			Ceiling:    true,
		},
		"books.plan_tier": {
			Setting:    "books.tier",
			Permission: "books.read",
			Kind:       features.Enum,
			Ceiling:    true,
			Options:    []string{"basic", "pro", "enterprise"},
		},
	})
	if err != nil {
		return err
	}

	limit, err := svc.Evaluate(ctx, "books.limit")
	if err != nil {
		return err
	}
	exportFlag, err := svc.Evaluate(ctx, "books.export")
	if err != nil {
		return err
	}
	tier, err := svc.Evaluate(ctx, "books.plan_tier")
	if err != nil {
		return err
	}
	fmt.Printf("quota=%d export=%v tier=%s (ver=%d)\n", limit.Quota, exportFlag.Boolean, tier.Enum, limit.Version)
	return nil
}
```

---

## 3. エラー一覧とライフサイクルの責務

| エラー変数 | コード文字列 | HTTP ステータス | 主な原因 |
|---|---|---|---|
| `features.ErrInvalid` | `"FEATURE_INVALID"` | `400` | 未知の Feature、型不一致、または `Options` 外の値 |
| `scope.ErrDenied` | `"PERMISSION_DENIED"` | `403` | 前提 `Permission` 不足または `ScopeKinds` 不一致 |

> モデル B（`PlanEvaluator`）のエラーコード（`ErrNotFound`・`ErrFeatureDisabled`・`ErrQuotaExceeded`）および `*sql.DB` の所有権は **[エディションとクオータ](editions-and-quotas.md)** を参照してください。

- **ライフサイクル**：`features.Service` 自体はバックグラウンド goroutine やクローズ対象リソースを持たず、Settings の永続化は下層の Settings Provider に委譲されます。

---

## 次のステップ

- **[エディションとクオータ（Editions & Quotas）](editions-and-quotas.md)** へ進み、`PlanEvaluator`・`platform/features/database`・管理用 8 HTTP エンドポイントで Free / Pro / Enterprise プランを管理します。
- **[キャッシュと短期状態](cache.md)** へ進み、業務データキャッシュにも完全な Scope 分離と並列スタンピード防止（Singleflight）を導入しましょう。
- ユースケースにおける権限と機能の連携確認は **[権限と認可の概要](../security/authorization.mdx)** もあわせてご覧ください。
