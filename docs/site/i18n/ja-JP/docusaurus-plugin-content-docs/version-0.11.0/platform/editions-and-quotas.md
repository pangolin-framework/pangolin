---
title: SaaS エディションとクオータ（Editions & Quotas）
sidebar_label: エディションとクオータ
description: features.PlanEvaluator・3DB 対応 platform/features/database・platform/features/http の管理用 8 エンドポイントを使い、SaaS 料金プラン・テナント割当・個別上書きを管理します。
---

> **アーキテクチャ上の位置づけ**：`Permission 検査通過 →` **`[ platform/features（モデル B：SaaS Editions / Plans とクオータ管理）]`**
>
> **事前準備**：先に **[機能フラグ（features.Service）](features.md)** で共通の「権限優先」不変条件とモデル A／B の比較表を確認し、[階層型設定（Settings）](settings.mdx)と[権限と認可の概要](../security/authorization.mdx)もあわせてお読みください。

:::tip[New in v0.4.0]
`platform/features` には完全な SaaS Editions / Plans サブシステムが搭載されており、3DB 対応 `platform/features/database`（マイグレーション `4700002_editions.sql`）および `platform/features/http` 管理 API と統合されています。
:::

---

## 1. 機能定義カタログの宣言（`DefinitionBuilder` & `Registry`）

各モジュールは `features.NewDefinitionBuilder()` で `Group` と `FeatureDefinition` を登録し、`Build()` で一意性・選択肢・デフォルト値を一括検証します：

| `ValueKind` 定数 | 値形式と検証ルール | 意味 |
|---|---|---|
| `features.Toggle` | `"true"` または `"false"` | ブール型機能トグル |
| `features.Numeric` | 64 ビット整数文字列；`Min` / `Max` およびカスタム `Validator` をサポート | 数値クオータ；`RequireQuota` では **負数（`< 0`）を無制限（unlimited）** として扱います |
| `features.Selection` | `Options` に含まれる文字列が必須 | プラン階層や動作モードの選択（例：`"free"` / `"pro"` / `"enterprise"`） |

:::note[`Min` / `Max` / `Validator` はドメイン有効範囲専用（調整可能な管理ポリシーは入れない）]
パーセント `0〜100` や TCP Port `0〜65535`（`RequireQuota` で負数を無制限扱いするなら `>= -1`）のような本質的不変条件を `Min` / `Max` / `Validator` に置きます。**アップロード容量 `50 MiB` やスキャンタイムアウト `120 秒`**のような調整可能な管理ポリシーは `DefaultValue` や各 Edition・Tenant の上書きで表現し、`Max` で固定しないでください。
:::

`FeatureDefinition` には多言語キー用の `DisplayNameKey` / `DescriptionKey` と、リクエスト評価時に先行検証される任意の `Permission` も設定できます。

---

## 2. 3 層解決順序と評価 API

`features.PlanEvaluator` は **`Default < Edition < Tenant`**（テナント個別上書きが割り当て済みプランに優先し、さらに定義デフォルトに優先）の順で値を解決し、`Value`・`Source`（`"default"` / `"edition"` / `"tenant"`）・`EditionID` を持つ `features.ResolvedFeature` を返します：

| メソッド | 前提条件 | 動作とエラー仕様 |
|---|---|---|
| `Resolve(ctx, name)` | `scope.Current(ctx)` が必須；`def.Permission != ""` なら先に権限検査 | `ResolvedFeature` を返却 |
| `IsEnabled` / `GetNumeric` / `GetSelection` | `Resolve` を呼び出し `Kind` を照合 | 型不一致時は `ErrInvalid` |
| `RequireFeature(ctx, name)` | `Toggle` が `true` であることを強制 | 無効時は `features.ErrFeatureDisabled`（`403 FEATURE_DISABLED`） |
| `RequireQuota(ctx, name, projectedUsage)` | `projectedUsage >= 0`；`Numeric` 上限を検証 | `limit >= 0 && projectedUsage > limit` なら `features.ErrQuotaExceeded`（`403 FEATURE_QUOTA_EXCEEDED`）；`limit < 0` は無制限 |
| `ResolveForTenant` / `GetNumericForTenant` | 明示的 `tenantID` を指定（**`def.Permission` 検証をスキップ**） | 認可済みのバックグラウンドジョブ・内部ゲート・管理画面向け |
| `features.RequireFeatureMiddleware(eval, name)` | HTTP ハンドラーを保護する標準ミドルウェア | RFC 9457 `application/problem+json` `403`（`ACCESS_DENIED` または `FEATURE_DISABLED`）を返却 |

### サンプル：Editions 定義・テナント割当・クオータ／Middleware 保護

```go
package example

import (
	"context"
	"net/http"

	"github.com/pangolin-framework/pangolin/platform/features"
	"github.com/pangolin-framework/pangolin/security/policy"
)

func setupAndUsePlans(ctx context.Context, authz policy.Authorizer, nextHandler http.Handler) (http.Handler, error) {
	// 1. SaaS 機能定義カタログを宣言（既定値・上下限・前提権限）
	minSeats := int64(1)
	maxSeats := int64(10000)
	reg, err := features.NewDefinitionBuilder().
		AddGroup(features.Group{
			Name:           "billing",
			DisplayNameKey: "features.billing.title",
		}).
		Add(features.FeatureDefinition{
			Name:         "billing.export",
			Group:        "billing",
			Kind:         features.Toggle,
			DefaultValue: "false",
			Permission:   "billing.export",
		}).
		Add(features.FeatureDefinition{
			Name:         "billing.seats",
			Group:        "billing",
			Kind:         features.Numeric,
			DefaultValue: "5",
			Min:          &minSeats,
			Max:          &maxSeats,
		}).
		Add(features.FeatureDefinition{
			Name:         "billing.tier",
			Group:        "billing",
			Kind:         features.Selection,
			DefaultValue: "free",
			Options:      []string{"free", "pro", "enterprise"},
		}).
		Build()
	if err != nil {
		return nil, err
	}

	// 2. EditionStore を構成（本番環境では platform/features/database.NewStore を使用）
	store := features.NewMemoryEditionStore()
	if err := store.UpsertEdition(ctx, features.Edition{
		ID:          "ed-pro",
		Code:        "pro",
		DisplayName: "Pro Plan",
		Features: map[string]string{
			"billing.export": "true",
			"billing.seats":  "50",
			"billing.tier":   "pro",
		},
	}); err != nil {
		return nil, err
	}
	if err := store.AssignTenantEdition(ctx, "tenant-a", "ed-pro"); err != nil {
		return nil, err
	}
	// 特定テナント向けの個別上書き（最優先）
	if err := store.SetTenantOverride(ctx, "tenant-a", "billing.seats", "100"); err != nil {
		return nil, err
	}

	// 3. PlanEvaluator で機能とクオータを強制
	eval, err := features.NewPlanEvaluator(reg, store, authz)
	if err != nil {
		return nil, err
	}
	if err := eval.RequireFeature(ctx, "billing.export"); err != nil {
		return nil, err
	}
	if err := eval.RequireQuota(ctx, "billing.seats", 42); err != nil {
		return nil, err
	}
	if _, err := eval.GetSelection(ctx, "billing.tier"); err != nil {
		return nil, err
	}

	// 4. HTTP ハンドラー全体を RequireFeatureMiddleware で保護
	return features.RequireFeatureMiddleware(eval, "billing.export")(nextHandler), nil
}
```

---

## 3. 3DB 永続化と管理 HTTP API

### マイグレーションと `EditionStore`（`platform/features/database`）

`featuresdb.MigrationsFor(engine)` で対象エンジンの SQL マイグレーション（`4700002_editions.sql`・`4800032_editions_v051.sql`、詳細は[デプロイマイグレーション](../data/migrations.md)）を取得できます。スキーマ `pangolin_features` 配下に次の 4 テーブルが作成されます：
- `editions`（プラン本体：`id`・一意 `code`・`display_name`・`description`・`updated_at`）
- `edition_features`（プラン別機能値：`edition_id`・`feature_name`・`feature_value`）
- `tenant_editions`（テナントとプランの紐付け：`tenant_id`・`edition_id`・`assigned_at`）
- `tenant_overrides`（テナント別個別上書き：`tenant_id`・`feature_name`・`feature_value`・`updated_at`）

### 管理権限と HTTP ルート（`platform/features/http`）

`policy.NewRegistry` に `policy.DefinitionProviderFunc(features.RegisterPermissions)` を渡すと、次の管理権限が登録されます：
- `features.PermissionEditionsRead`（`"features.editions.read"`）
- `features.PermissionEditionsManage`（`"features.editions.manage"`）

`featureshttp.NewHandler(reg, store, eval, authz)` は `transport.AdminSecurityHeadersConfig()`・64 KiB ボディ上限・後続トークン拒否・RFC 9457 `application/problem+json` エラー形式を適用し、**Host 管理者**（`tenancy.DefaultHostTenantID` `"host"` テナント Scope）と**一般テナント**を厳格に区別します：

| メソッド・ルート | 必須権限 | アクセス境界 | 機能とステータス |
|---|---|---|---|
| `GET /editions/definitions` | `features.editions.read` | 認可済みの任意 Scope | 宣言済み `groups` と `definitions` を返却（`200`） |
| `GET /editions` | `features.editions.read` | 認可済みの任意 Scope | ページネーション付きプラン一覧（`?limit=100&offset=0`、上限 `500`）（`200`） |
| `PUT /editions/{id}` | `features.editions.manage` | **Host 管理者のみ** | プラン作成／更新および全 Feature 値の検証（`200`） |
| `DELETE /editions/{id}` | `features.editions.manage` | **Host 管理者のみ** | プランと関連紐付けを削除（`204`） |
| `PUT /tenants/{tenantID}/edition` | `features.editions.manage` | **Host または該当テナント** | `{"edition_id":"..."}` でプラン割当（`204`、存在しないプランは `404`） |
| `GET /tenants/{tenantID}/features` | `features.editions.read` | **Host または該当テナント** | 該当テナントの全機能を `Default < Edition < Tenant` で解決（`200`） |
| `PUT /tenants/{tenantID}/features/{name}` | `features.editions.manage` | **Host または該当テナント** | `{"value":"..."}` で個別上書きを設定・検証（`204`） |
| `DELETE /tenants/{tenantID}/features/{name}` | `features.editions.manage` | **Host または該当テナント** | テナント個別上書きを削除（`204`） |

### 完全サンプル：3DB `EditionStore`・`PlanEvaluator`・管理 HTTP API

```go
package example

import (
	"database/sql"
	"net/http"

	dbport "github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/platform/features"
	featuresdb "github.com/pangolin-framework/pangolin/platform/features/database"
	featureshttp "github.com/pangolin-framework/pangolin/platform/features/http"
	"github.com/pangolin-framework/pangolin/security/policy"
)

func setupPersistentEditionsHTTP(
	db *sql.DB,
	dialect dbport.Dialect,
	authz policy.Authorizer,
) (*features.Registry, *features.PlanEvaluator, http.Handler, error) {
	// 1. 管理権限コードを登録（本番ではアプリ全体の policy.NewRegistry へ統合）
	if _, err := policy.NewRegistry(policy.DefinitionProviderFunc(features.RegisterPermissions)); err != nil {
		return nil, nil, nil, err
	}

	// 2. SaaS 機能定義カタログを構築
	reg, err := features.NewDefinitionBuilder().
		AddGroup(features.Group{Name: "catalog", DisplayNameKey: "features.catalog.title"}).
		Add(features.FeatureDefinition{
			Name:         "catalog.bulk_import",
			Group:        "catalog",
			Kind:         features.Toggle,
			DefaultValue: "false",
			Permission:   "books.write",
		}).
		Build()
	if err != nil {
		return nil, nil, nil, err
	}

	// 3. エンジン別マイグレーション FS を取得し、3DB 対応 EditionStore を生成
	_ = featuresdb.MigrationsFor(dialect.Effective().Engine)
	store, err := featuresdb.NewStore(db, dialect)
	if err != nil {
		return nil, nil, nil, err
	}

	// 4. PlanEvaluator と管理 HTTP ハンドラーを組み立てる
	eval, err := features.NewPlanEvaluator(reg, store, authz)
	if err != nil {
		return nil, nil, nil, err
	}
	handler, err := featureshttp.NewHandler(reg, store, eval, authz)
	if err != nil {
		return nil, nil, nil, err
	}
	return reg, eval, handler, nil
}
```

---

## 4. エラー一覧とライフサイクルの責務

| エラー変数 | コード文字列 | HTTP ステータス | 主な原因 |
|---|---|---|---|
| `features.ErrInvalid` | `"FEATURE_INVALID"` | `400` | 未知の Feature、型不一致、範囲外、または `Validator` 失敗 |
| `features.ErrNotFound` | `"EDITION_NOT_FOUND"` | `404` | 存在しない `edition_id` の割当試行 |
| `features.ErrFeatureDisabled` | `"FEATURE_DISABLED"` | `403` | `RequireFeature` / ミドルウェアでトグルが無効 |
| `features.ErrQuotaExceeded` | `"FEATURE_QUOTA_EXCEEDED"` | `403` | `RequireQuota` で `projectedUsage > limit` |
| `scope.ErrDenied` | `"PERMISSION_DENIED"` | `403` | 前提 `Permission` 不足、または権限外のクロステナント／非 Host スコープ操作 |

- **ライフサイクル**：`features.PlanEvaluator` 自体はバックグラウンド goroutine やクローズ対象リソースを持たず、`*sql.DB` のクローズは Composition Root が所有します。

---

## 次のステップ

- **[機能フラグ（features.Service）](features.md)** に戻り、Settings 階層継承と `Ceiling: true` 上限収束の使い方を確認します。
- **[キャッシュと短期状態](cache.md)** へ進み、業務データキャッシュにも完全な Scope 分離と並列スタンピード防止（Singleflight）を導入しましょう。
- ユースケースにおける権限と機能の連携確認は **[権限と認可の概要](../security/authorization.mdx)** もあわせてご覧ください。
