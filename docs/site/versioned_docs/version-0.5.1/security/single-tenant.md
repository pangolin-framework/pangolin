---
title: 單租戶模式預設（Single-Tenant Preset）
sidebar_label: 單租戶模式預設
description: 學習如何使用 tenancy.NewSingleTenant 與 transport.WithSingleTenant 快速組裝單一客戶或內部系統，省略多租戶樣板程式碼，同時保留與多租戶 100% 一致的資料庫 Schema 與安全邊界。
---

> **你在架構中的位置**：`HTTP 入口（無須 X-Tenant-ID 解析）→` **`[ tenancy.NewSingleTenant + transport.WithSingleTenant ]`** `→ 固定 ScopeRef(host) 進入 UOW 與業務層`
>
> **前置建議**：先閱讀[多租戶與資料隔離](multi-tenancy.md)了解 `Tenant` 與 `ScopeRef` 的基本模型。

:::tip[New in v0.3.0]
`tenancy.NewSingleTenant`、`tenancy.StaticHostAuthority` 與 `transport/http.WithSingleTenant` 是 **v0.3.0** 新增的單租戶開箱即用預設。
:::

## 什麼時候該用單租戶模式？

如果你的應用是**公司內部管理系統、單一企業自架部署（Self-Hosted）或單一客戶專用服務**，你並不需要讓每個 HTTP 請求都帶 `X-Tenant-ID` 或做子網域路由。

但同時，**不建議為此刪掉資料表裡的 `tenant_id` 欄位**：
- `tenancy.NewSingleTenant` 會把所有請求穩定綁定到固定 `ScopeRef{TenantID: "host", Kind: "tenant", ID: "host"}`（或你指定的自訂 `TenantID`）。
- 你的資料庫 Schema、Repository 與 UOW 與多租戶模式 **100% 相同**——如果未來產品需要轉型成多租戶 SaaS，只需替換入口 Resolver，不必重寫資料表與業務邏輯。
- **依然維持 fail-closed 安全邊界**：若請求憑證或標頭夾帶了非 `host` 的外來租戶 ID，仍會直接拒絕。

---

## 1. 組裝 `SingleTenant` 與 `transport.NewEndpoints`

使用 `tenancy.NewSingleTenant` 搭配 `transport.WithSingleTenant`，即可省去手動撰寫 `ResolveTenant`、`ResolveScope` 與 `Authorize` 的重複組裝程式碼：

```go title="啟用單租戶模式並組裝 HTTP Endpoints ✅"
package main

import (
	"context"
	"time"

	"github.com/pangolin-framework/pangolin/persistence/uow"
	secid "github.com/pangolin-framework/pangolin/security/identity"
	"github.com/pangolin-framework/pangolin/security/policy"
	"github.com/pangolin-framework/pangolin/security/scope"
	"github.com/pangolin-framework/pangolin/tenancy"
	transport "github.com/pangolin-framework/pangolin/transport/http"
)

func buildSingleTenantEndpoints(
	mgr uow.UnitOfWorkManager,
	pipe *secid.Pipeline,
	authz policy.Authorizer,
) (*transport.Endpoints, error) {
	// 1. 建立單租戶 Preset：
	//    - TenantID 留空預設為 "host"
	//    - Authority 留空預設使用內建 StaticHostAuthority（支援單機／SQLite，不需查詢租戶表）
	preset, err := tenancy.NewSingleTenant(tenancy.SingleTenantOptions{
		Identity: secid.Identity,
		Permission: func(ctx context.Context, _ scope.ScopeBinding, perm string) error {
			return authz.Authorize(ctx, perm)
		},
	})
	if err != nil {
		return nil, err
	}

	// 2. 用 transport.WithSingleTenant 套用至 EndpointConfig
	cfg := transport.WithSingleTenant(transport.EndpointConfig{
		Timeout:                5 * time.Second,
		MaxBodyBytes:           1 << 20,
		Manager:                mgr,
		AuthenticateCredential: pipe.AuthenticateCredential,
		Credentials:            transport.BearerCredentials(),
	}, preset)
	return transport.NewEndpoints(cfg)
}
```

---

## 2. 與 `modules/identity`、背景工作及資料庫的搭配

- **搭配 `modules/identity`**：註冊與登入時的 `tenant_id` 一律使用同一個固定值（預設 `"host"`），並可將 `Uniqueness` 設為 `modid.UniquenessGlobal`。
- **搭配資料庫**：PostgreSQL RLS、MySQL 與 SQLite 業務表的 `tenant_id` 都會自動寫入 `"host"`；`database.CurrentOwner(ctx)` 與 `EntityMeta[T]` 完全照常運作，無須任何特例處理。
- **搭配自訂 `Authority`**：如果單租戶應用仍需要支援即時撤權檢查（例如每次開啟頂層 UOW 驗證使用者帳號最新狀態），可在 `SingleTenantOptions.Authority` 注入自訂 `scope.Authority` 取代預設的 `StaticHostAuthority`。

---

## 3. 常見誤區

- **❌ 誤區：以為開了單租戶模式就不用做權限檢查**
  單租戶只是固定了 Tenant 邊界，不代表所有登入使用者都擁有管理員權限。請務必像上方範例一樣把 `policy.Authorizer` 接進 `SingleTenantOptions.Permission`。
- **❌ 誤區：單租戶下為了圖方便直接在 Repository 硬寫 `WHERE tenant_id = 'host'`**
  請一律透過 `database.CurrentOwner(ctx)` 或 `EntityMeta[T]` 取得 Owner，才能確保未來切換自訂 `TenantID` 或升級多租戶時零痛點。

## 下一步

- 接下來前往 **[權限與資源政策](authorization.mdx)** 設定角色與權限定義，或前往 **[HTTP 安全強化與 SPA](http-hardening.md)** 強化對外 HTTP 邊界。
