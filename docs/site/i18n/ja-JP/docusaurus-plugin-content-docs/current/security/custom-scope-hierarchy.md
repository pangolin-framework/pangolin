---
title: カスタム権限分離階層とプロジェクトロボット
sidebar_label: カスタム Scope 階層
description: persistence/scopecatalog・security/scope/hierarchy・CLI --preset scope を用いて、既存業務テーブルの ALTER TABLE なしで多段・並列ダイヤモンド DAG 分離階層を構築します。
---

# カスタム権限分離階層とプロジェクトロボット

panGOlin Framework v0.11.0 は `persistence/scopecatalog`、`security/scope/hierarchy`、および CLI `--preset scope` を提供し、既存の `ScopeAware` 業務テーブルへの **`ALTER TABLE` なし**で、最大 8 階層の多段・並列ダイヤモンド DAG 分離階層を構築できます。

## 2 つの統合モード

- **モード A（ドメイン自己管理型）**：`hierarchy.NewProvider` と `LoadNode` コールバックで独自テーブルに接続します。祖先スナップショットの HMAC 署名、親ノード状態検証、`database.Current(ctx)` の優先再利用、`Private`/`Internal`/`Public` 可視性、Project Robot の自動受け入れをエンジンが担います。**`v0.11.1`** からは UOW 外での解決時に `internal/readsnapshot` を通じて進行中の読み取り専用 `*sql.Tx`（`(*sql.DB, tenantID)` 単位）を祖先 `Parents`（`modules/organization` 含む）および `tenancy/database.Authority.Check` へ引き継ぎ、接続プール枯渇／SQLite `MaxOpen=1` デッドロックを防ぎつつ同一スナップショットで検証します。
- **モード B（宣言型）**：`hierarchy.NewDeclarativeStore` / `hierarchy.NewDeclarativeModule`（マイグレーション `4960003_declarative_scopes.sql`、`pangolin_scopes.*` 共用）。
- **モード C（外部権威）**：`security/scope/external`（DB トランザクション非結合・HMAC スナップショット・`RoleResolver` / `RoleTemplateStore`）を使用します。[動的・外部権限認可](dynamic-and-external-authorization.md)を参照してください。

## CLI スキャフォールド

```bash
pangolin module add project --preset scope --kind harbor.project --parent org.organization
pangolin module add artifact --preset crud
pangolin check
```

## コンパイル可能なサンプル

```go
package main

import (
	"context"

	"github.com/pangolin-framework/pangolin/security/scope"
	"github.com/pangolin-framework/pangolin/security/scope/hierarchy"
)

func buildRegistry(idFn scope.IdentityReader, load hierarchy.LoadNodeFunc) (*scope.Registry, error) {
	prov, err := hierarchy.NewProvider(hierarchy.ProviderConfig{
		Kind: "harbor.project",
		Parents: []scope.ParentEdge{
			{ParentKind: "org.organization", Mode: scope.InheritPermissions, Optional: true},
			{ParentKind: "tenant", Mode: scope.GovernanceOnly},
		},
		Identity: idFn,
		LoadNode: load,
	})
	if err != nil {
		return nil, err
	}
	rb, err := scope.NewRegistryBuilder(idFn)
	if err != nil {
		return nil, err
	}
	if err := rb.RegisterKind(scope.KindRegistration{Kind: "tenant", Provider: scope.TenantScopeProvider{Identity: idFn}}); err != nil {
		return nil, err
	}
	if err := prov.RegisterWithBuilder(rb); err != nil {
		return nil, err
	}
	reg, err := rb.Build()
	if err != nil {
		return nil, err
	}
	prov.SetRegistry(reg)
	_ = context.Background()
	return reg, nil
}
```
