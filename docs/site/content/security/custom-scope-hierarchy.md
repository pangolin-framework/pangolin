---
title: 自訂權限隔離階層與專案機器人
description: 透過 persistence/scopecatalog、security/scope/hierarchy 與 CLI --preset scope，在不修改既有業務表的前提下掛載多層與平行菱形 DAG 權限隔離階層。
---

# 自訂權限隔離階層與專案機器人

panGOlin Framework v0.11.0 透過 `persistence/scopecatalog`、`security/scope/hierarchy` 與 CLI `--preset scope`，讓下游專案能在**不修改既有業務表（零 `ALTER TABLE`、無 `CHECK(scope_kind='tenant')`）**的前提下，掛載任意深度（最多 8 層）與平行菱形 DAG 之權限隔離階層。

## 兩種建立模式

- **模式 A（領域自管型）**：使用 `hierarchy.NewProvider` 搭配自有業務表與 `LoadNode` 回呼，引擎負責 HMAC 祖先快照簽章、父鏈活躍檢查、UOW 複用（優先使用 `database.Current(ctx)`）、`Private`/`Internal`/`Public` 可見性與 Project Robot 自動准入。
- **模式 B（宣告式純隔離層）**：使用 `hierarchy.NewDeclarativeStore` / `hierarchy.NewDeclarativeModule`（遷移 `4960003_declarative_scopes.sql`，共用 `pangolin_scopes.*`）。

## CLI 腳手架

```bash
pangolin module add project --preset scope --kind harbor.project --parent org.organization
pangolin module add artifact --preset crud
pangolin check
```

## 可編譯整合範例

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
